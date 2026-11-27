package worker

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/local/agy-token-saving-mods/core/internal/paths"
	"github.com/local/agy-token-saving-mods/core/internal/switches"
)

func TestWorkerJSONRPCDispatchReverseCallsAndRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AGY_MODS_HOME", home)

	// Point RepoRoot to the actual repo so worker-host.ts is loaded from plugins/mods-core/host.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Clean(filepath.Join(wd, "../../.."))
	t.Setenv("AGY_MODS_REPO", repoRoot)

	// Create an isolated test plugin .ts file in temp dir.
	modDir := filepath.Join(home, "test-mod")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	modFile := filepath.Join(modDir, "mod.ts")
	modSrc := `
export async function register(api: any) {
  api.on('PreInvocation', async (ctx: any, event: any) => {
    const st = ctx.store('test-mod');
    const prev = Number((await st.get('count')) || 0);
    await st.set('count', prev + 1);
    await ctx.log({ file: 'test-mod.log', line: 'ran #' + (prev + 1) });
    return {
      injectSteps: [ctx.userMarkdown('hello #' + (prev + 1))],
      terminationBehavior: 'terminate',
    };
  });
}
`
	if err := os.WriteFile(modFile, []byte(modSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	p := paths.Resolve()
	mgr := NewManager(Options{
		Paths:    p,
		ModFiles: []string{modFile},
	})
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. First dispatch starts persistent TS worker and executes reverse RPCs (store + log).
	res1, err := mgr.Dispatch(ctx, map[string]any{"hookEventName": "PreInvocation"})
	if err != nil {
		t.Fatalf("first dispatch failed: %v", err)
	}
	if res1.TerminationBehavior != "terminate" || len(res1.InjectSteps) != 1 {
		t.Fatalf("unexpected res1: %+v", res1)
	}

	// 2. Second dispatch reuses warm worker without restarts.
	res2, err := mgr.Dispatch(ctx, map[string]any{"hookEventName": "PreInvocation"})
	if err != nil {
		t.Fatalf("second dispatch failed: %v", err)
	}
	b2, _ := json.Marshal(res2.InjectSteps[0])
	if mgr.Restarts() != 0 || string(b2) == "" {
		t.Fatalf("expected 0 restarts, got %d; res2=%s", mgr.Restarts(), string(b2))
	}

	// 3. Kill worker process and verify automatic restart on next Dispatch.
	mgr.KillCurrentForTest()
	res3, err := mgr.Dispatch(ctx, map[string]any{"hookEventName": "PreInvocation"})
	if err != nil {
		t.Fatalf("dispatch after crash failed: %v", err)
	}
	if mgr.Restarts() != 1 || res3.TerminationBehavior != "terminate" {
		t.Fatalf("expected 1 restart and valid result, got restarts=%d res3=%+v", mgr.Restarts(), res3)
	}

	// 4. Switch off disables module execution without restarting.
	if err := switches.Write(p, map[string]any{"test-mod": false}); err != nil {
		t.Fatal(err)
	}
	res4, err := mgr.Dispatch(ctx, map[string]any{"hookEventName": "PreInvocation"})
	if err != nil {
		t.Fatal(err)
	}
	if res4.TerminationBehavior != "" || len(res4.InjectSteps) != 0 {
		t.Fatalf("expected empty result when mod is switched off, got %+v", res4)
	}
}
