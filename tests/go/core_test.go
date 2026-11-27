package go_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/local/agy-token-saving-mods/core/pkg/cachealarm"
	"github.com/local/agy-token-saving-mods/core/pkg/catalog"
	"github.com/local/agy-token-saving-mods/core/pkg/config"
	"github.com/local/agy-token-saving-mods/core/pkg/effort"
	"github.com/local/agy-token-saving-mods/core/pkg/helper"
	"github.com/local/agy-token-saving-mods/core/pkg/ipc"
	"github.com/local/agy-token-saving-mods/core/pkg/logx"
	"github.com/local/agy-token-saving-mods/core/pkg/paths"
	"github.com/local/agy-token-saving-mods/core/pkg/screen"
	"github.com/local/agy-token-saving-mods/core/pkg/spend"
	"github.com/local/agy-token-saving-mods/core/pkg/state"
	"github.com/local/agy-token-saving-mods/core/pkg/supervisor"
	"github.com/local/agy-token-saving-mods/core/pkg/switches"
	"github.com/local/agy-token-saving-mods/core/pkg/transcript"
	"github.com/local/agy-token-saving-mods/core/pkg/worker"
)

func repoRootDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "../.."))
}

func TestEffortNormalization(t *testing.T) {
	if got := effort.Normalize("Extra high"); got != "xhigh" {
		t.Fatalf("expected xhigh, got %q", got)
	}
	if got := effort.ExtractFromModelID("custom-model-v2-medium"); got != "medium" {
		t.Fatalf("expected medium, got %q", got)
	}
	if got := effort.StripFromModelID("custom-model-v2-medium"); got != "custom-model-v2" {
		t.Fatalf("unexpected strip: %q", got)
	}
}

func TestConfigAutoInitAndPartialOverride(t *testing.T) {
	t.Setenv("AGY_MODS_HOME", t.TempDir())
	p := paths.Resolve()

	created, err := config.EnsureDefault(p)
	if err != nil || !created {
		t.Fatalf("expected default config creation, created=%v err=%v", created, err)
	}
	created2, err := config.EnsureDefault(p)
	if err != nil || created2 {
		t.Fatalf("expected second EnsureDefault to be no-op, created=%v err=%v", created2, err)
	}

	// Partial override preserves other defaults.
	if err := os.WriteFile(config.FilePath(p), []byte(`{"cacheAlarm":{"bustTokens":50000}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Load(p)
	if cfg.CacheAlarm.BustTokens != 50000 {
		t.Fatalf("expected override 50000, got %d", cfg.CacheAlarm.BustTokens)
	}
	if len(cfg.Roles["judge"].PreferPatterns) == 0 || cfg.Helper.AgentName != "mods-helper" {
		t.Fatalf("expected defaults preserved, got %+v", cfg)
	}
}

func TestSwitchesAndLogRotation(t *testing.T) {
	t.Setenv("AGY_MODS_HOME", t.TempDir())
	p := paths.Resolve()

	if err := switches.Write(p, map[string]any{"effort-optimizer": false, "extra": 1}); err != nil {
		t.Fatal(err)
	}
	sw, err := switches.Read(p)
	if err != nil || !switches.IsOff(sw, "effort-optimizer") {
		t.Fatalf("expected mod off, got %v err=%v", sw, err)
	}
	_ = switches.Write(p, map[string]any{"effort-optimizer": nil})
	sw, _ = switches.Read(p)
	if switches.IsOff(sw, "effort-optimizer") {
		t.Fatal("expected mod enabled after null patch")
	}

	big := filepath.Join(p.LogsDir, "big.log")
	_ = os.MkdirAll(p.LogsDir, 0o755)
	line := "2026-11-26T00:00:00Z " + strings.Repeat("x", 180) + "\n"
	_ = os.WriteFile(big, []byte(strings.Repeat(line, 10500)), 0o644)
	logx.Log(p, "big.log", "after-rotation")
	st, err := os.Stat(big)
	if err != nil || st.Size() >= 1_200_000 {
		t.Fatalf("expected rotated size <1.2MB, got %d err=%v", st.Size(), err)
	}
}

func TestStoreAndSpendWithCustomPrices(t *testing.T) {
	t.Setenv("AGY_MODS_HOME", t.TempDir())
	p := paths.Resolve()

	_ = os.MkdirAll(p.ModsDir, 0o755)
	_ = os.WriteFile(config.FilePath(p), []byte(`{
	  "prices": [{"pattern": "my-custom", "name": "My Custom", "input": 10, "output": 20, "cacheRead": 1}]
	}`), 0o644)

	spend.Record(p, "effort-optimizer", "my-custom-low", spend.Usage{
		InputTokens:     1_000_000,
		OutputTokens:    0,
		CacheReadTokens: 0,
	})
	sum := spend.Summary(p)
	if len(sum.Today) != 1 || sum.Today[0].Model != "My Custom" || sum.Today[0].USD != 10 {
		t.Fatalf("unexpected custom spend summary: %+v", sum)
	}

	c := state.OpenChatStore(p, "effort-optimizer", "conv/1")
	_ = c.Set("frozen", true)
	if v, ok := c.Get("frozen"); !ok || v != true {
		t.Fatalf("expected frozen=true, got %v", v)
	}
}

func TestCacheAlarm(t *testing.T) {
	bust := cachealarm.Check(true, 71_000, 1_000, 20_000)
	if !bust.Bust || bust.Wrote != 70_000 {
		t.Fatalf("expected bust, got %+v", bust)
	}
	ok := cachealarm.Check(true, 60_800, 60_000, 20_000)
	if ok.Bust {
		t.Fatalf("expected no bust, got %+v", ok)
	}
}

func TestCatalogAndDynamicRoleResolution(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRootDir(t), "tests/fixtures/agy-models-sample.txt"))
	if err != nil {
		t.Fatal(err)
	}
	fams := catalog.ParseAgyModelsOutput(string(raw))
	if !reflect.DeepEqual(fams["gemini-4-neon"], []string{"low", "medium", "high", "xhigh"}) {
		t.Fatalf("unexpected neon levels: %v", fams["gemini-4-neon"])
	}
	if !reflect.DeepEqual(fams["gpt-oss-120b"], []string{"medium"}) {
		t.Fatalf("unexpected gpt-oss levels: %v", fams["gpt-oss-120b"])
	}

	// Notice gemini-3.8-flash is NOT in the sample fixture: resolver dynamically picks gemini-4-hydrogen-low first!
	cfg := config.Default()
	cands := catalog.ResolveRoleCandidates("judge", cfg, catalog.Catalog{Families: fams})
	if len(cands) == 0 || cands[0] != "gemini-4-hydrogen-low" {
		t.Fatalf("expected dynamic first candidate gemini-4-hydrogen-low, got %v", cands)
	}
}

func TestTranscriptDynamicExecutorHints(t *testing.T) {
	l1, _ := json.Marshal(map[string]any{"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "content": "<USER_REQUEST>\noi\n</USER_REQUEST>"})
	l2, _ := json.Marshal(map[string]any{"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "model": "custom-planner-v9-high", "content": "plan"})
	l3, _ := json.Marshal(map[string]any{"step_index": 2, "source": "MODEL", "type": "PLANNER_RESPONSE", "model": "claude-haiku-5-low", "content": "exec"})
	snap := transcript.ParseText(strings.Join([]string{string(l1), string(l2), string(l3)}, "\n"))

	info := snap.DetectCurrentEffort("custom-orchestrator", []string{"haiku"})
	if !info.IsOrchestrator || info.PlannerModel != "custom-planner-v9-high" || info.PlannerEffort != "high" || info.ExecutorModel != "claude-haiku-5-low" || info.ExecutorEffort != "low" {
		t.Fatalf("unexpected dynamic orchestrator detection: %+v", info)
	}
}

func TestScreenFixtureAndUnknownModelStatus(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRootDir(t), "tests/fixtures/model-picker-orchestrator.txt"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	st := screen.ParseStatusFromLines(lines)
	if !st.IsOrchestrator || st.PlannerLabel != "Gemini 4 Neon" || st.EffortBadge != "high" {
		t.Fatalf("unexpected fixture status: %+v", st)
	}

	customStatus := screen.ParseStatusFromLines([]string{"? for shortcuts   auto · Brand New Model X · medium"})
	if customStatus.IsOrchestrator || customStatus.ModelLabel != "Brand New Model X" || customStatus.EffortBadge != "medium" {
		t.Fatalf("failed to parse unknown custom model status line: %+v", customStatus)
	}

	p0 := screen.ParseModelPicker(lines)
	if !p0.Found || !p0.IsSelected || p0.FocusedField != "plannerModel" {
		t.Fatalf("unexpected p0: %+v", p0)
	}

	// Altscreen VT regression test.
	vtModal := screen.New(120, 24)
	vtModal.Feed([]byte("\x1b[?1049h\x1b[H\x1b[2J" +
		"\x1b[2;1HSwitch Model\r\n" +
		"\x1b[5;1H\x1b[1m> Orchestrator\x1b[m          (current)\r\n" +
		"\x1b[6;1H▸ Planner      Gemini 4 Carbon       1 of 4    Effort  ◂ ●━━━━━━━●━━━━━━━◉ ▸ [high]\r\n" +
		"\x1b[7;1H  Executor     Gemini 4 Hydrogen     1 of 2    Effort    ●━━━━━━━●━━━━━━━◉───────○    high\r\n"))
	vtParsed := screen.ParseModelPicker(vtModal.Lines())
	if !vtParsed.Found || vtParsed.FocusedField != "plannerEffort" {
		t.Fatalf("vt altscreen parse failed: %+v", vtParsed)
	}
	if got := screen.NextKeyForOrchestrator(vtParsed, screen.OrchestratorTarget{Planner: "xhigh", Executor: "low"}, map[string]string{"plannerEffort": "high"}); got != "tab" {
		t.Fatalf("expected locked field to advance with tab, got %q", got)
	}
}

func TestIPCServerAndCall(t *testing.T) {
	sock := filepath.Join(os.TempDir(), fmt.Sprintf("agy-mods-ipc-test-%d.sock", os.Getpid()))
	srv, err := ipc.StartServer(sock, func(_ context.Context, raw json.RawMessage) (any, error) {
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		return map[string]any{"ok": true, "echo": m["ping"]}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var reply map[string]any
	if err := ipc.Call(ctx, sock, map[string]any{"ping": "pong"}, &reply); err != nil {
		t.Fatal(err)
	}
	if reply["echo"] != "pong" {
		t.Fatalf("unexpected IPC reply: %v", reply)
	}
}

func TestHelperFailoverOnDeprecatedModelAndDeleteConversation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AGY_MODS_HOME", home)
	p := paths.Resolve()

	deletedCh := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/product.v1.ConversationService/DeleteConversation" && r.Header.Get("x-antigravity-csrf-token") == "tok123" {
			var body struct {
				ConversationID string `json:"conversationId"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			deletedCh <- body.ConversationID
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()

	mockAgy := filepath.Join(home, "mock-agy")
	script := `#!/usr/bin/env bash
model=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--model" ]; then model="$2"; shift 2; continue; fi
  shift
done
if [ "$model" = "deprecated-model-low" ]; then
  echo "error: unknown model deprecated-model-low" >&2
  exit 1
fi
echo '{"conversation_id":"tmp-conv-99","status":"SUCCESS","response":"{\"level\":\"low\",\"why\":\"ok\"}","usage":{"input_tokens":100,"output_tokens":10}}'
`
	_ = os.WriteFile(mockAgy, []byte(script), 0o755)
	t.Setenv("AGY_BIN", mockAgy)

	res := helper.Complete(p, helper.CompleteInput{
		Mod:        "effort-optimizer",
		Candidates: []string{"deprecated-model-low", "gemini-4-hydrogen-low"},
		Prompt:     "test",
		LSAddress:  strings.TrimPrefix(srv.URL, "http://"),
		CSRFToken:  "tok123",
	})
	if !res.Ok || res.Model != "gemini-4-hydrogen-low" {
		t.Fatalf("expected failover to gemini-4-hydrogen-low, got %+v", res)
	}

	select {
	case cid := <-deletedCh:
		if cid != "tmp-conv-99" {
			t.Fatalf("unexpected deleted conversation id: %q", cid)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected DeleteConversation HTTP call to fire")
	}
}

func TestSupervisorInputBufferingDuringSuppress(t *testing.T) {
	t.Setenv("AGY_MODS_HOME", t.TempDir())
	sup := supervisor.NewForTest(paths.Resolve(), 80, 24)

	var written []string
	writeFn := func(s string) { written = append(written, s) }

	sup.SetSuppress(true)
	sup.HandleUserInput([]byte("abc"), writeFn)
	if len(written) != 0 {
		t.Fatalf("keys leaked while suppressed: %v", written)
	}

	sup.SetSuppress(false)
	sup.FlushBufferedInput(writeFn)
	if strings.Join(written, "") != "abc" {
		t.Fatalf("expected buffered abc flushed, got %v", written)
	}

	// Esc aborts suppression immediately and forwards Esc.
	written = nil
	sup.SetSuppress(true)
	sup.HandleUserInput([]byte{0x1b}, writeFn)
	if sup.IsSuppressed() || len(written) != 1 || written[0] != "\x1b" {
		t.Fatalf("expected Esc to abort suppression, suppressed=%v written=%v", sup.IsSuppressed(), written)
	}
}

func TestWorkerJSONRPCDispatchReverseCallsAndRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AGY_MODS_HOME", home)
	t.Setenv("AGY_MODS_REPO", repoRootDir(t))

	modDir := filepath.Join(home, "test-mod")
	_ = os.MkdirAll(modDir, 0o755)
	modFile := filepath.Join(modDir, "mod.ts")
	modSrc := `
export async function register(api: any) {
  api.on('PreInvocation', async (ctx: any) => {
    const st = ctx.store('test-mod');
    const prev = Number((await st.get('count')) || 0);
    await st.set('count', prev + 1);
    const alarm = await ctx.cacheAlarm.check({ watched: true, inputTokens: 30000, cacheReadTokens: 1000 });
    const clamped = await ctx.clampEffort('xhigh', 'brand-new-model');
    await ctx.log({ file: 'test-mod.log', line: 'ran #' + (prev + 1) + ' bust=' + alarm.bust + ' clamped=' + clamped });
    return {
      injectSteps: [ctx.userMarkdown('hello #' + (prev + 1))],
      terminationBehavior: 'terminate',
    };
  });
}
`
	_ = os.WriteFile(modFile, []byte(modSrc), 0o644)

	p := paths.Resolve()
	mgr := worker.NewManager(worker.Options{Paths: p, ModFiles: []string{modFile}})
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	res1, err := mgr.Dispatch(ctx, map[string]any{"hookEventName": "PreInvocation"})
	if err != nil || res1.TerminationBehavior != "terminate" || len(res1.InjectSteps) != 1 {
		t.Fatalf("unexpected res1: %+v err=%v", res1, err)
	}

	res2, err := mgr.Dispatch(ctx, map[string]any{"hookEventName": "PreInvocation"})
	if err != nil || mgr.Restarts() != 0 || len(res2.InjectSteps) != 1 {
		t.Fatalf("unexpected res2: %+v restarts=%d err=%v", res2, mgr.Restarts(), err)
	}

	mgr.KillCurrentForTest()
	res3, err := mgr.Dispatch(ctx, map[string]any{"hookEventName": "PreInvocation"})
	if err != nil || mgr.Restarts() != 1 || res3.TerminationBehavior != "terminate" {
		t.Fatalf("unexpected res3 after restart: %+v restarts=%d err=%v", res3, mgr.Restarts(), err)
	}

	_ = switches.Write(p, map[string]any{"test-mod": false})
	res4, err := mgr.Dispatch(ctx, map[string]any{"hookEventName": "PreInvocation"})
	if err != nil || res4.TerminationBehavior != "" || len(res4.InjectSteps) != 0 {
		t.Fatalf("expected disabled mod to emit empty result, got %+v err=%v", res4, err)
	}
}
