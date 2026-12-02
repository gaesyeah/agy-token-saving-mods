package go_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/local/agy-token-saving-mods/core/pkg/catalog"
	"github.com/local/agy-token-saving-mods/core/pkg/commands"
	"github.com/local/agy-token-saving-mods/core/pkg/config"
	"github.com/local/agy-token-saving-mods/core/pkg/engine"
	"github.com/local/agy-token-saving-mods/core/pkg/helper"
	"github.com/local/agy-token-saving-mods/core/pkg/ipc"
	"github.com/local/agy-token-saving-mods/core/pkg/logx"
	"github.com/local/agy-token-saving-mods/core/pkg/paths"
	"github.com/local/agy-token-saving-mods/core/pkg/screen"
	"github.com/local/agy-token-saving-mods/core/pkg/spend"
	"github.com/local/agy-token-saving-mods/core/pkg/supervisor"
	"github.com/local/agy-token-saving-mods/core/pkg/switches"
	"github.com/local/agy-token-saving-mods/core/pkg/transcript"
)

func repoRootDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "../.."))
}

func TestConfigAutoInitAndPartialOverride(t *testing.T) {
	t.Setenv("AGY_MODS_HOME", t.TempDir())
	p := paths.Resolve()
	svc := config.NewService(p)

	created, err := svc.EnsureDefault()
	if err != nil || !created {
		t.Fatalf("expected default config creation, created=%v err=%v", created, err)
	}
	created2, err := svc.EnsureDefault()
	if err != nil || created2 {
		t.Fatalf("expected second EnsureDefault to be no-op, created=%v err=%v", created2, err)
	}

	def := svc.Default()
	if len(def.EffortOrder) != 5 || def.EffortOrder[0] != "low" {
		t.Fatalf("expected default effortOrder, got %v", def.EffortOrder)
	}
	hasSonnet := false
	for _, h := range def.Orchestrator.ExecutorHints {
		if h == "sonnet" {
			hasSonnet = true
		}
	}
	if !hasSonnet {
		t.Fatalf("expected sonnet in default executorHints: %v", def.Orchestrator.ExecutorHints)
	}

	if err := os.WriteFile(svc.FilePath(), []byte(`{"cacheAlarm":{"bustTokens":50000},"effortOrder":["low","high","ultra"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := svc.Load()
	if cfg.CacheAlarm.BustTokens != 50000 {
		t.Fatalf("expected override 50000, got %d", cfg.CacheAlarm.BustTokens)
	}
	if !reflect.DeepEqual(cfg.EffortOrder, []string{"low", "high", "ultra"}) {
		t.Fatalf("expected effortOrder override, got %v", cfg.EffortOrder)
	}
	if len(cfg.Roles["judge"].PreferPatterns) == 0 || cfg.Helper.AgentName != "mods-helper" {
		t.Fatalf("expected defaults preserved, got %+v", cfg)
	}
}

func TestSwitchboardAndStructuredLogger(t *testing.T) {
	t.Setenv("AGY_MODS_HOME", t.TempDir())
	p := paths.Resolve()
	swb := switches.NewSwitchboard(p)

	if err := swb.Write(map[string]any{"effort-optimizer": false, "extra": 1}); err != nil {
		t.Fatal(err)
	}
	sw, err := swb.Read()
	if err != nil || !switches.IsOff(sw, "effort-optimizer") {
		t.Fatalf("expected mod off, got %v err=%v", sw, err)
	}
	_ = swb.Write(map[string]any{"effort-optimizer": nil})
	sw, _ = swb.Read()
	if switches.IsOff(sw, "effort-optimizer") {
		t.Fatal("expected mod enabled after null patch")
	}

	logger := logx.NewStructuredLogger(p, "info", 2_000_000, 1_000_000)
	logger.Debug("app.log", "should-be-filtered")
	logger.Info("app.log", "visible-info")
	tail, err := logger.ReadTail("app.log", 10)
	if err != nil || len(tail) != 1 || !strings.Contains(tail[0], "[INFO] visible-info") {
		t.Fatalf("unexpected filtered log tail: %v err=%v", tail, err)
	}

	big := p.LogFile("big.log")
	_ = os.MkdirAll(p.LogsDir, 0o755)
	line := "2026-11-26T00:00:00Z [INFO] " + strings.Repeat("x", 180) + "\n"
	_ = os.WriteFile(big, []byte(strings.Repeat(line, 10500)), 0o644)
	logger.Info("big.log", "after-rotation")
	st, err := os.Stat(big)
	if err != nil || st.Size() >= 1_200_000 {
		t.Fatalf("expected rotated size <1.2MB, got %d err=%v", st.Size(), err)
	}
}

func TestSpendTrackerAndRepositoryBypass(t *testing.T) {
	t.Setenv("AGY_MODS_HOME", t.TempDir())
	p := paths.Resolve()
	_ = os.MkdirAll(p.ModsDir, 0o755)
	_ = os.WriteFile(p.ConfigFile(), []byte(`{
	  "prices": [{"pattern": "my-custom", "name": "My Custom", "input": 10, "output": 20, "cacheRead": 1}]
	}`), 0o644)

	app := engine.NewCoreApp(p)
	app.Spend.Record("effort-optimizer", "my-custom-low", spend.Usage{InputTokens: 1_000_000})
	sum := app.Spend.Summary()
	if len(sum.Today) != 1 || sum.Today[0].Model != "My Custom" || sum.Today[0].USD != 10 {
		t.Fatalf("unexpected custom spend summary: %+v", sum)
	}

	c := app.Repo.ChatStore("effort-optimizer", "conv/1")
	_ = c.Set("frozen", true)
	if v, ok := c.Get("frozen"); !ok || v != true {
		t.Fatalf("expected frozen=true, got %v", v)
	}

	if err := app.Repo.SetBypass("effort-optimizer", "conv/1", "abc123", true); err != nil {
		t.Fatal(err)
	}
	matched, didSwitch := app.Repo.ConsumeBypass("effort-optimizer", "conv/1", "abc123")
	if !matched || !didSwitch {
		t.Fatalf("expected bypass match, got matched=%v didSwitch=%v", matched, didSwitch)
	}
	matched2, _ := app.Repo.ConsumeBypass("effort-optimizer", "conv/1", "abc123")
	if matched2 {
		t.Fatal("expected bypass to be single-use")
	}
}

func TestCatalogDynamicVariantDiscoveryAndRoleResolution(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRootDir(t), "tests/fixtures/agy-models-sample.txt"))
	if err != nil {
		t.Fatal(err)
	}
	fams, order := catalog.ParseOutput(string(raw), config.Default().EffortOrder)
	if len(order) < 5 {
		t.Fatalf("unexpected base effort order: %v", order)
	}
	if !reflect.DeepEqual(fams["gemini-4-neon"], []string{"low", "medium", "high", "xhigh"}) {
		t.Fatalf("unexpected neon levels: %v", fams["gemini-4-neon"])
	}
	if !reflect.DeepEqual(fams["gpt-oss-120b"], []string{"medium"}) {
		t.Fatalf("unexpected gpt-oss levels: %v", fams["gpt-oss-120b"])
	}

	// Dynamic discovery of a brand-new suffix ("ultra") never listed in EffortOrder.
	withUltra := string(raw) + "\ngemini-5-pro-high  Gemini 5 Pro (High)\ngemini-5-pro-ultra Gemini 5 Pro (Ultra)\n"
	fams2, order2 := catalog.ParseOutput(withUltra, config.Default().EffortOrder)
	if !reflect.DeepEqual(fams2["gemini-5-pro"], []string{"high", "ultra"}) {
		t.Fatalf("expected dynamic ultra discovery on gemini-5-pro, got %v", fams2["gemini-5-pro"])
	}
	hasUltra := false
	for _, lvl := range order2 {
		if lvl == "ultra" {
			hasUltra = true
		}
	}
	if !hasUltra {
		t.Fatalf("expected ultra in discovered order: %v", order2)
	}

	t.Setenv("AGY_MODS_HOME", t.TempDir())
	p := paths.Resolve()
	cfgSvc := config.NewService(p)
	catSvc := catalog.NewService(p, cfgSvc)
	cands := catSvc.ResolveRoleCandidates("judge", cfgSvc.Default(), catalog.Catalog{Families: fams})
	if len(cands) == 0 || cands[0] != "gemini-4-hydrogen-low" {
		t.Fatalf("expected dynamic first candidate gemini-4-hydrogen-low, got %v", cands)
	}
}

func TestTranscriptGenericSummary(t *testing.T) {
	l1, _ := json.Marshal(map[string]any{"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "content": "<USER_REQUEST>\noi\n</USER_REQUEST>"})
	l2, _ := json.Marshal(map[string]any{"step_index": 1, "created_at": "2026-12-01T23:05:58Z", "source": "MODEL", "type": "PLANNER_RESPONSE", "model": "claude-opus-5-5-high", "content": "plan"})
	l3, _ := json.Marshal(map[string]any{"step_index": 2, "created_at": "2026-12-01T23:06:10Z", "source": "MODEL", "type": "PLANNER_RESPONSE", "model": "claude-sonnet-5-5-low", "content": "exec"})
	fp := filepath.Join(t.TempDir(), "t.jsonl")
	_ = os.WriteFile(fp, []byte(strings.Join([]string{string(l1), string(l2), string(l3)}, "\n")), 0o644)

	sum := transcript.NewReader().Summarize(fp)
	if sum.LastUser == nil || sum.LastUser.Text != "oi" {
		t.Fatalf("unexpected LastUser: %+v", sum.LastUser)
	}
	if !reflect.DeepEqual(sum.DistinctModels, []string{"claude-opus-5-5-high", "claude-sonnet-5-5-low"}) {
		t.Fatalf("unexpected DistinctModels: %v", sum.DistinctModels)
	}
	if sum.LastModel == nil || sum.LastModel.CreatedAt != "2026-12-01T23:06:10Z" {
		t.Fatalf("expected LastModel.CreatedAt preserved, got %+v", sum.LastModel)
	}
}

func TestVirtualTerminalStatusSurveyAndStaleCache(t *testing.T) {
	known := config.Default().EffortOrder

	// Survey lines above status bar must still keep status bar within 16-line window (Anexo 7).
	surveyLines := []string{
		"How's the CLI experience so far? Help us improve:",
		"[1] Good  [2] Fine  [3] Bad  [0] Skip",
		">",
		"esc to cancel   auto · Orchestrator · Claude Opus 5.5 · low",
	}
	st := screen.ParseStatusFromLines(surveyLines, known)
	if !st.IsOrchestrator || st.PlannerLabel != "Claude Opus 5.5" || st.VariantBadge != "low" {
		t.Fatalf("failed to parse Orchestrator with survey visible: %+v", st)
	}

	customStatus := screen.ParseStatusFromLines([]string{"? for shortcuts   auto · Brand New Model X · medium"}, known)
	if customStatus.IsOrchestrator || customStatus.ModelLabel != "Brand New Model X" || customStatus.VariantBadge != "medium" {
		t.Fatalf("failed to parse custom model status: %+v", customStatus)
	}

	// Giant prompt scrolling status bar off screen retains cached Orchestrator status with Stale=true.
	vt := screen.NewVirtualTerminal(80, 10)
	vt.Feed([]byte("auto · Orchestrator · Claude Opus 5.5 · low\r\n"))
	first := vt.ReadStatus(known)
	if !first.IsOrchestrator || first.Stale {
		t.Fatalf("expected live orchestrator status, got %+v", first)
	}
	vt.Feed([]byte(strings.Repeat("giant prompt line without status\r\n", 15)))
	afterScroll := vt.ReadStatus(known)
	if !afterScroll.IsOrchestrator || !afterScroll.Stale || afterScroll.PlannerLabel != "Claude Opus 5.5" {
		t.Fatalf("expected cached stale orchestrator status after scroll-off, got %+v", afterScroll)
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func (s *syncBuffer) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf.Reset()
}

func TestFooterBannerWidthTruncationAndResize(t *testing.T) {
	var out syncBuffer
	cols, rows := 40, 24
	banner := supervisor.NewFooterBanner(&out, func() (int, int) { return cols, rows })

	banner.Draw("⚡ Effort: Planner high / Executor low (atual: Low/?) · very long explanation [Enter] Trocar [a] Auto [Esc] Manter")
	rendered := out.String()
	if !strings.Contains(rendered, "\x1b[?7l") || !strings.Contains(rendered, "\x1b[?7h") {
		t.Fatalf("expected autowrap disable/restore escapes, got %q", rendered)
	}
	if !strings.Contains(rendered, "\x1b[24;1H") || !strings.Contains(rendered, "…") {
		t.Fatalf("expected truncated banner at row 24, got %q", rendered)
	}

	out.Reset()
	cols, rows = 60, 30
	banner.OnResize(0)
	if !strings.Contains(out.String(), "\x1b[30;1H") {
		t.Fatalf("expected resize redraw at row 30, got %q", out.String())
	}

	out.Reset()
	banner.DrawTone(supervisor.ToneFreeze, "❄ Cache congelado")
	if !strings.Contains(out.String(), "\x1b[48;5;24m\x1b[38;5;159m") {
		t.Fatalf("expected ice-blue freeze ANSI theme, got %q", out.String())
	}

	out.Reset()
	banner.Notify(supervisor.ToneInfo, "ℹ Aviso azul", 15*time.Millisecond)
	if !banner.IsActive() || !strings.Contains(out.String(), "\x1b[48;5;25m") {
		t.Fatalf("expected active info banner, got %q", out.String())
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for banner.IsActive() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if banner.IsActive() {
		t.Fatal("expected Notify duration to clear banner automatically")
	}

	out.Reset()
	clearCount := 0
	banner.SetOnClear(func() { clearCount++ })
	banner.Notify(supervisor.ToneFreeze, "❄ Cache reescrito — chat congelado", 0)
	if !banner.IsActive() || !strings.Contains(out.String(), "\x1b[48;5;24m\x1b[38;5;159m") {
		t.Fatalf("expected persistent blue freeze toast, got %q", out.String())
	}
	// Simulate agy overwriting footer right after Notify, then RepaintAfter restores freeze toast.
	out.Reset()
	banner.RepaintAfter(0)
	if !strings.Contains(out.String(), "\x1b[48;5;24m\x1b[38;5;159m") {
		t.Fatalf("expected RepaintAfter to redraw blue freeze toast, got %q", out.String())
	}

	out.Reset()
	banner.Clear()
	if banner.IsActive() || clearCount != 1 || !strings.Contains(out.String(), "\x1b[30;1H\x1b[2K") {
		t.Fatalf("expected clean clear + onClear once, active=%v clearCount=%d out=%q", banner.IsActive(), clearCount, out.String())
	}
	if banner.IsActive() || !strings.Contains(out.String(), "\x1b[30;1H\x1b[2K") {
		t.Fatalf("expected clean clear, active=%v out=%q", banner.IsActive(), out.String())
	}
}

func TestLocalCommandRouterAndSlashParsing(t *testing.T) {
	m1, ok1 := commands.ParseSlashCommand("/effort-optimizer:effort-optimizer suggest")
	if !ok1 || m1.Name != "effort-optimizer" || !reflect.DeepEqual(m1.Args, []string{"suggest"}) {
		t.Fatalf("unexpected plugin-prefixed command parse: %+v ok=%v", m1, ok1)
	}
	m2, ok2 := commands.ParseSlashCommand("/mods off effort-optimizer")
	if !ok2 || m2.Name != "mods" || !reflect.DeepEqual(m2.Args, []string{"off", "effort-optimizer"}) {
		t.Fatalf("unexpected mods command parse: %+v ok=%v", m2, ok2)
	}
	if _, ok := commands.ParseSlashCommand("/model\nmulti-line"); ok {
		t.Fatal("expected multiline input not to parse as slash command")
	}

	t.Setenv("AGY_MODS_HOME", t.TempDir())
	app := engine.NewCoreApp(paths.Resolve())
	router := commands.NewRouter(app.Switches, app.Spend, app.Logger, func() []string {
		return []string{"/tmp/plugins/effort-optimizer/mod.ts"}
	})

	res, handled := router.TryHandle(context.Background(), "/mods off effort-optimizer", nil, nil, nil)
	if !handled || !strings.Contains(res.Markdown, "disabled") {
		t.Fatalf("unexpected /mods off response: handled=%v res=%+v", handled, res)
	}
	if !switches.IsOff(app.Switches.SafeRead(), "effort-optimizer") {
		t.Fatal("expected effort-optimizer disabled in switches.json")
	}
}

func TestSupervisorLeaseAndInputBuffering(t *testing.T) {
	t.Setenv("AGY_MODS_HOME", t.TempDir())
	sup := supervisor.NewForTest(paths.Resolve(), 80, 24)

	lease1, ok := sup.Acquire("mod-a")
	if !ok || lease1 == "" {
		t.Fatal("expected first lease acquisition to succeed")
	}
	if _, ok2 := sup.Acquire("mod-b"); ok2 {
		t.Fatal("expected second concurrent lease acquisition to be rejected")
	}

	var written []string
	writeFn := func(s string) { written = append(written, s) }

	if err := sup.SetInputBuffering(lease1, true); err != nil {
		t.Fatal(err)
	}
	sup.HandleUserInput([]byte("abc"), writeFn)
	if len(written) != 0 {
		t.Fatalf("keys leaked while buffering: %v", written)
	}
	sup.FlushBufferedInput(writeFn)
	if strings.Join(written, "") != "abc" {
		t.Fatalf("expected buffered abc, got %v", written)
	}
	if err := sup.SetInputBuffering(lease1, false); err != nil {
		t.Fatal(err)
	}

	// Esc aborts buffering immediately and forwards Esc.
	written = nil
	_ = sup.SetInputBuffering(lease1, true)
	sup.HandleUserInput([]byte{0x1b}, writeFn)
	if sup.IsBuffering() || len(written) != 1 || written[0] != "\x1b" {
		t.Fatalf("expected Esc to abort buffering, buffering=%v written=%v", sup.IsBuffering(), written)
	}

	// PromptBar resolves deterministic keypress.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan string, 1)
	go func() {
		key, ok := sup.PromptBar(ctx, lease1, "Escolha [Enter/a/Esc]", []string{"enter", "a", "esc"})
		if ok {
			done <- key
		}
	}()
	// Wait briefly until PromptBar installs interactiveCh by polling HandleUserInput harmlessly on non-matching key or sending directly:
	for range 40 {
		sup.HandleUserInput([]byte{'a'}, writeFn)
		select {
		case k := <-done:
			if k != "a" {
				t.Fatalf("expected key 'a', got %q", k)
			}
			sup.Release(lease1)
			return
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	t.Fatal("PromptBar did not receive key 'a'")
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

	app := engine.NewCoreApp(p)
	res := app.Helper.Complete(context.Background(), helper.CompleteInput{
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

func TestWorkerJSONRPCBaseModCommandsRestartAndSymlinkDedupe(t *testing.T) {
	home := t.TempDir()
	root := repoRootDir(t)
	t.Setenv("AGY_MODS_HOME", home)
	t.Setenv("AGY_MODS_REPO", root)

	modDir := filepath.Join(home, "test-mod")
	_ = os.MkdirAll(modDir, 0o755)
	modFile := filepath.Join(modDir, "mod.ts")
	modSrc := fmt.Sprintf(`
import { BaseMod } from %q
export class TestMod extends BaseMod {
  public readonly name = 'test-mod'
  async register() {
    this.onCommand('hello', async (_ctx, input) => ({
      handled: true,
      title: '⚡ /hello (local)',
      markdown: 'hi ' + (input.args[0] || 'world'),
    }))
    this.onHook('PreInvocation', async (ctx) => {
      const st = ctx.store('test-mod')
      const prev = Number((await st.get('count')) || 0)
      await st.set('count', prev + 1)
      await ctx.modLogger('test-mod').info('ran #' + (prev + 1))
      return {
        injectSteps: [ctx.userMarkdown('hello #' + (prev + 1))],
        terminationBehavior: 'terminate',
      }
    })
  }
}
export default new TestMod()
`, filepath.Join(root, "sdk/ts/base-mod.ts"))
	_ = os.WriteFile(modFile, []byte(modSrc), 0o644)

	p := paths.Resolve()
	// Verify symlink deduplication in DiscoverModFiles.
	linkDir := filepath.Join(home, "test-mod-link")
	_ = os.Symlink(modDir, linkDir)
	_ = os.MkdirAll(p.ModsDir, 0o755)
	regBytes, _ := json.Marshal(map[string]any{"plugins": []string{modDir, linkDir}})
	_ = os.WriteFile(p.RegistryFile(), regBytes, 0o644)

	app := engine.NewCoreApp(p)
	mgr := app.NewWorkerManager(nil, modFile)
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Local command wrapped in <USER_REQUEST>...</USER_REQUEST> + <ADDITIONAL_METADATA> terminates locally without firing PreInvocation LLM hook.
	wrappedCmd := "<USER_REQUEST>\n/test-mod:hello gaes\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\n<SKILL>expanded skill</SKILL>\n</ADDITIONAL_METADATA>"
	cmdRes, err := mgr.Dispatch(ctx, map[string]any{
		"hookEventName": "PreInvocation",
		"lastUserInput": wrappedCmd,
	})
	if err != nil || cmdRes.TerminationBehavior != "terminate" || len(cmdRes.InjectSteps) != 1 {
		t.Fatalf("unexpected local command hook result: %+v err=%v", cmdRes, err)
	}
	errStep, _ := cmdRes.InjectSteps[0]["errorMessage"].(map[string]any)
	if msg, _ := errStep["userMessage"].(string); !strings.Contains(msg, "hi gaes") {
		t.Fatalf("expected command output in errorMessage.userMessage, got %q", msg)
	}
	if _, ok := app.Repo.ModStore("test-mod").Get("count"); ok {
		t.Fatal("expected local command NOT to run PreInvocation LLM hook")
	}

	res1, err := mgr.Dispatch(ctx, map[string]any{"hookEventName": "PreInvocation", "lastUserInput": "normal"})
	if err != nil || res1.TerminationBehavior != "terminate" || len(res1.InjectSteps) != 1 {
		t.Fatalf("unexpected res1: %+v err=%v", res1, err)
	}

	res2, err := mgr.Dispatch(ctx, map[string]any{"hookEventName": "PreInvocation", "lastUserInput": "normal"})
	if err != nil || mgr.Restarts() != 0 || len(res2.InjectSteps) != 1 {
		t.Fatalf("unexpected res2: %+v restarts=%d err=%v", res2, mgr.Restarts(), err)
	}

	mgr.KillCurrentForTest()
	res3, err := mgr.Dispatch(ctx, map[string]any{"hookEventName": "PreInvocation", "lastUserInput": "normal"})
	if err != nil || mgr.Restarts() != 1 || res3.TerminationBehavior != "terminate" {
		t.Fatalf("unexpected res3 after restart: %+v restarts=%d err=%v", res3, mgr.Restarts(), err)
	}

	_ = app.Switches.Write(map[string]any{"test-mod": false})
	res4, err := mgr.Dispatch(ctx, map[string]any{"hookEventName": "PreInvocation", "lastUserInput": "normal"})
	if err != nil || res4.TerminationBehavior != "" || len(res4.InjectSteps) != 0 {
		t.Fatalf("expected disabled mod to emit empty result, got %+v err=%v", res4, err)
	}

	// PreToolUse with no handlers must fail-open with decision="allow" (never empty, which agy rejects).
	preToolRes, err := mgr.Dispatch(ctx, map[string]any{"hookEventName": "PreToolUse", "toolCall": map[string]any{"name": "run_command"}})
	if err != nil || preToolRes.Decision != "allow" {
		t.Fatalf("expected PreToolUse default decision='allow', got %+v err=%v", preToolRes, err)
	}
}
