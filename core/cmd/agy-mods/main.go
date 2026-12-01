package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/local/agy-token-saving-mods/core/pkg/catalog"
	"github.com/local/agy-token-saving-mods/core/pkg/engine"
	"github.com/local/agy-token-saving-mods/core/pkg/ipc"
	"github.com/local/agy-token-saving-mods/core/pkg/paths"
	"github.com/local/agy-token-saving-mods/core/pkg/state"
	"github.com/local/agy-token-saving-mods/core/pkg/supervisor"
	"github.com/local/agy-token-saving-mods/core/pkg/switches"
	"github.com/local/agy-token-saving-mods/core/pkg/worker"
)

const version = "0.4.0"

func runHook(app *engine.CoreApp) int {
	if os.Getenv("AGY_MODS_HELPER") == "1" {
		_, _ = io.WriteString(os.Stdout, "{}")
		return 0
	}

	raw, err := io.ReadAll(os.Stdin)
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		_, _ = io.WriteString(os.Stdout, "{}")
		return 0
	}

	var event map[string]any
	if err := json.Unmarshal(raw, &event); err != nil {
		_, _ = io.WriteString(os.Stdout, "{}")
		return 0
	}

	lsAddr := strings.TrimSpace(os.Getenv("ANTIGRAVITY_LS_ADDRESS"))
	csrfTok := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CSRF_TOKEN"))

	if sock := strings.TrimSpace(os.Getenv("AGY_MODS_SOCK")); sock != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var res worker.HookResult
		if err := ipc.Call(ctx, sock, map[string]any{
			"type":      "hook_dispatch",
			"event":     event,
			"lsAddress": lsAddr,
			"csrfToken": csrfTok,
		}, &res); err == nil {
			b, _ := json.Marshal(res)
			_, _ = os.Stdout.Write(b)
			return 0
		} else {
			app.Logger.Warn("mods-core.log", "hook IPC failed, falling back to one-shot: "+err.Error())
		}
	}

	mgr := app.NewWorkerManager(nil)
	defer mgr.Close()
	ctx, cancel := context.WithTimeout(worker.WithMeta(context.Background(), worker.DispatchMeta{
		LSAddress: lsAddr,
		CSRFToken: csrfTok,
	}), 28*time.Second)
	defer cancel()

	res, err := mgr.Dispatch(ctx, event)
	if err != nil {
		b, _ := json.Marshal(worker.SafeHookResult(event, worker.HookResult{}))
		_, _ = os.Stdout.Write(b)
		return 0
	}
	b, _ := json.Marshal(worker.SafeHookResult(event, res))
	_, _ = os.Stdout.Write(b)
	return 0
}

func runModsCmd(app *engine.CoreApp, args []string) int {
	cmd := "status"
	target := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	if len(args) > 1 {
		target = args[1]
	}

	switch {
	case cmd == "on" && target != "":
		if err := app.Switches.Write(map[string]any{target: nil}); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		fmt.Printf("Mod %q enabled.\n", target)
	case cmd == "off" && target != "":
		if err := app.Switches.Write(map[string]any{target: false}); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		fmt.Printf("Mod %q disabled.\n", target)
	case cmd == "switches":
		b, _ := json.Marshal(app.Switches.SafeRead())
		fmt.Println(string(b))
	case cmd == "spend":
		if len(args) > 1 && args[1] == "--json" {
			b, _ := json.Marshal(app.Spend.Summary())
			fmt.Println(string(b))
			return 0
		}
		s := app.Spend.Summary()
		fmt.Println("Today:")
		if len(s.Today) == 0 {
			fmt.Println("  (none)")
		}
		for _, r := range s.Today {
			fmt.Printf("  %s | %s: %d calls, %d in / %d out (~$%.4f)\n", r.Mod, r.Model, r.Calls, r.In, r.Out, r.USD)
		}
		fmt.Println("Last 7 days:")
		if len(s.Week) == 0 {
			fmt.Println("  (none)")
		}
		for _, r := range s.Week {
			fmt.Printf("  %s | %s: %d calls, %d in / %d out (~$%.4f)\n", r.Mod, r.Model, r.Calls, r.In, r.Out, r.USD)
		}
	default:
		sw := app.Switches.SafeRead()
		mgr := app.NewWorkerManager(nil)
		mods := mgr.DiscoverModFiles()
		fmt.Printf("Mods (%s):\n", app.Switches.FilePath())
		if len(mods) == 0 {
			fmt.Println("  (no modules found)")
		}
		for _, f := range mods {
			name := filepath.Base(filepath.Dir(f))
			stateStr := "on"
			if switches.IsOff(sw, name) {
				stateStr = "off"
			}
			fmt.Printf("  %s: %s\n", name, stateStr)
		}
	}
	return 0
}

func runConfigCmd(app *engine.CoreApp, args []string) int {
	sub := "show"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "path":
		fmt.Println(app.Config.FilePath())
	case "init":
		created, err := app.Config.EnsureDefault()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		if created {
			fmt.Printf("Created default config: %s\n", app.Config.FilePath())
		} else {
			fmt.Printf("Config already exists: %s\n", app.Config.FilePath())
		}
	default:
		cfg := app.Config.Load()
		b, _ := json.MarshalIndent(cfg, "", "  ")
		fmt.Println(string(b))
	}
	return 0
}

func runStoreCmd(app *engine.CoreApp, args []string, isChat bool) int {
	var st *state.Store
	var rest []string
	if isChat {
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: agy-mods chat-state <mod> <convId> [all|patch <json>]")
			return 2
		}
		st = app.Repo.ChatStore(args[0], args[1])
		rest = args[2:]
	} else {
		if len(args) < 1 {
			fmt.Fprintln(os.Stderr, "usage: agy-mods state <mod> [all|get <k>|set <k> <v>|patch <json>]")
			return 2
		}
		st = app.Repo.ModStore(args[0])
		rest = args[1:]
	}

	op := "all"
	if len(rest) > 0 {
		op = rest[0]
	}
	switch op {
	case "get":
		if len(rest) < 2 {
			return 2
		}
		v, _ := st.Get(rest[1])
		b, _ := json.Marshal(v)
		fmt.Println(string(b))
	case "set":
		if len(rest) < 3 {
			return 2
		}
		var val any
		if json.Unmarshal([]byte(rest[2]), &val) != nil {
			val = rest[2]
		}
		if err := st.Set(rest[1], val); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
	case "patch":
		if len(rest) < 2 {
			return 2
		}
		var patch map[string]any
		if err := json.Unmarshal([]byte(rest[1]), &patch); err != nil {
			fmt.Fprintf(os.Stderr, "invalid json: %v\n", err)
			return 2
		}
		next, err := st.Patch(patch)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		b, _ := json.Marshal(next)
		fmt.Println(string(b))
	default:
		b, _ := json.Marshal(st.All())
		fmt.Println(string(b))
	}
	return 0
}

func runModelsCmd(app *engine.CoreApp) int {
	cat := app.Catalog.Get(catalog.Options{Refresh: true})
	b, _ := json.MarshalIndent(cat, "", "  ")
	fmt.Println(string(b))
	return 0
}

func runLogsCmd(app *engine.CoreApp, args []string) int {
	file := "effort-optimizer.log"
	tailN := 50
	for i := 0; i < len(args); i++ {
		if args[i] == "--tail" && i+1 < len(args) {
			if n, err := strconv.Atoi(args[i+1]); err == nil && n > 0 {
				tailN = n
			}
			i++
		} else if !strings.HasPrefix(args[i], "-") {
			if strings.HasSuffix(args[i], ".log") {
				file = args[i]
			} else {
				file = args[i] + ".log"
			}
		}
	}
	lines, err := app.Logger.ReadTail(file, tailN)
	if err != nil {
		fmt.Fprintf(os.Stderr, "no log entries found in %s (%v)\n", app.Paths.LogFile(file), err)
		return 1
	}
	for _, l := range lines {
		fmt.Println(l)
	}
	return 0
}

func runCmdSubcommand(app *engine.CoreApp, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: agy-mods cmd <name> [args...]")
		return 2
	}
	rawLine := "/" + strings.Join(args, " ")
	mgr := app.NewWorkerManager(nil)
	defer mgr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ev := map[string]any{
		"hookEventName":  "PreInvocation",
		"conversationId": os.Getenv("ANTIGRAVITY_CONVERSATION_ID"),
		"lastUserInput":  rawLine,
	}
	res, ok := mgr.RunCommand(ctx, rawLine, ev)
	if !ok {
		fmt.Fprintf(os.Stderr, "unknown command: /%s\n", args[0])
		return 1
	}
	fmt.Println(res.Markdown)
	return 0
}

func main() {
	app := engine.NewCoreApp(paths.Resolve())
	args := os.Args[1:]
	if len(args) > 0 {
		switch args[0] {
		case "hook":
			os.Exit(runHook(app))
		case "mods":
			os.Exit(runModsCmd(app, args[1:]))
		case "config":
			os.Exit(runConfigCmd(app, args[1:]))
		case "state":
			os.Exit(runStoreCmd(app, args[1:], false))
		case "chat-state":
			os.Exit(runStoreCmd(app, args[1:], true))
		case "models":
			os.Exit(runModelsCmd(app))
		case "logs":
			os.Exit(runLogsCmd(app, args[1:]))
		case "cmd":
			os.Exit(runCmdSubcommand(app, args[1:]))
		case "--version", "-V":
			fmt.Printf("agy-mods %s (go)\n", version)
			os.Exit(0)
		}
	}
	os.Exit(supervisor.Run(
		app.Paths,
		app.Config,
		app.Logger,
		func(pty worker.PTYBridge) *worker.Manager { return app.NewWorkerManager(pty) },
		func() { _ = app.Catalog.Get(catalog.Options{BackgroundRefresh: true}) },
		args,
	))
}
