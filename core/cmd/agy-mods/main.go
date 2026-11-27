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

	"github.com/local/agy-token-saving-mods/core/internal/catalog"
	"github.com/local/agy-token-saving-mods/core/internal/ipc"
	"github.com/local/agy-token-saving-mods/core/internal/logx"
	"github.com/local/agy-token-saving-mods/core/internal/paths"
	"github.com/local/agy-token-saving-mods/core/internal/spend"
	"github.com/local/agy-token-saving-mods/core/internal/supervisor"
	"github.com/local/agy-token-saving-mods/core/internal/switches"
	"github.com/local/agy-token-saving-mods/core/internal/worker"
)

const version = "0.2.0"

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
	if sock := strings.TrimSpace(os.Getenv("AGY_MODS_SOCK")); sock != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var res worker.HookResult
		if err := ipc.Call(ctx, sock, map[string]any{
			"type":  "hook_dispatch",
			"event": event,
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
	ctx, cancel := context.WithTimeout(context.Background(), 28*time.Second)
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
	case cmd == "spend":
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
		case "models":
			os.Exit(runModelsCmd())
		case "--version", "-V":
			fmt.Printf("agy-mods %s (go)\n", version)
			os.Exit(0)
		}
	}
	os.Exit(supervisor.Run(args))
}
