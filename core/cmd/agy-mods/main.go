package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/local/agy-token-saving-mods/core/pkg/catalog"
	"github.com/local/agy-token-saving-mods/core/pkg/config"
	"github.com/local/agy-token-saving-mods/core/pkg/ipc"
	"github.com/local/agy-token-saving-mods/core/pkg/logx"
	"github.com/local/agy-token-saving-mods/core/pkg/paths"
	"github.com/local/agy-token-saving-mods/core/pkg/spend"
	"github.com/local/agy-token-saving-mods/core/pkg/state"
	"github.com/local/agy-token-saving-mods/core/pkg/supervisor"
	"github.com/local/agy-token-saving-mods/core/pkg/switches"
	"github.com/local/agy-token-saving-mods/core/pkg/worker"
)

const version = "0.3.0"

func runHook() int {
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

	p := paths.Resolve()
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
			logx.Log(p, "mods-core.log", "hook IPC failed, falling back to one-shot: "+err.Error())
		}
	}

	mgr := worker.NewManager(worker.Options{Paths: p})
	defer mgr.Close()
	ctx, cancel := context.WithTimeout(worker.WithMeta(context.Background(), worker.DispatchMeta{
		LSAddress: lsAddr,
		CSRFToken: csrfTok,
	}), 28*time.Second)
	defer cancel()
	res, err := mgr.Dispatch(ctx, event)
	if err != nil {
		_, _ = io.WriteString(os.Stdout, "{}")
		return 0
	}
	b, _ := json.Marshal(res)
	_, _ = os.Stdout.Write(b)
	return 0
}

func runModsCmd(args []string) int {
	p := paths.Resolve()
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
		if err := switches.Write(p, map[string]any{target: nil}); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		fmt.Printf("Mod %q enabled.\n", target)
	case cmd == "off" && target != "":
		if err := switches.Write(p, map[string]any{target: false}); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		fmt.Printf("Mod %q disabled.\n", target)
	case cmd == "switches":
		b, _ := json.Marshal(switches.SafeRead(p))
		fmt.Println(string(b))
	case cmd == "spend":
		if len(args) > 1 && args[1] == "--json" {
			b, _ := json.Marshal(spend.Summary(p))
			fmt.Println(string(b))
			return 0
		}
		s := spend.Summary(p)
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
		sw := switches.SafeRead(p)
		mgr := worker.NewManager(worker.Options{Paths: p})
		mods := mgr.DiscoverModFiles()
		fmt.Printf("Mods (%s):\n", switches.FilePath(p))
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

func runConfigCmd(args []string) int {
	p := paths.Resolve()
	sub := "show"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "path":
		fmt.Println(config.FilePath(p))
	case "init":
		created, err := config.EnsureDefault(p)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		if created {
			fmt.Printf("Created default config: %s\n", config.FilePath(p))
		} else {
			fmt.Printf("Config already exists: %s\n", config.FilePath(p))
		}
	default:
		cfg := config.Load(p)
		b, _ := json.MarshalIndent(cfg, "", "  ")
		fmt.Println(string(b))
	}
	return 0
}

func runStoreCmd(args []string, isChat bool) int {
	p := paths.Resolve()
	var st *state.Store
	var rest []string
	if isChat {
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: agy-mods chat-state <mod> <convId> [all|patch <json>]")
			return 2
		}
		st = state.OpenChatStore(p, args[0], args[1])
		rest = args[2:]
	} else {
		if len(args) < 1 {
			fmt.Fprintln(os.Stderr, "usage: agy-mods state <mod> [all|get <k>|set <k> <v>|patch <json>]")
			return 2
		}
		st = state.OpenModStore(p, args[0])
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

func runModelsCmd() int {
	p := paths.Resolve()
	cat := catalog.Get(p, catalog.Options{Refresh: true})
	b, _ := json.MarshalIndent(cat, "", "  ")
	fmt.Println(string(b))
	return 0
}

func main() {
	args := os.Args[1:]
	if len(args) > 0 {
		switch args[0] {
		case "hook":
			os.Exit(runHook())
		case "mods":
			os.Exit(runModsCmd(args[1:]))
		case "config":
			os.Exit(runConfigCmd(args[1:]))
		case "state":
			os.Exit(runStoreCmd(args[1:], false))
		case "chat-state":
			os.Exit(runStoreCmd(args[1:], true))
		case "models":
			os.Exit(runModelsCmd())
		case "--version", "-V":
			fmt.Printf("agy-mods %s (go)\n", version)
			os.Exit(0)
		}
	}
	os.Exit(supervisor.Run(args))
}
