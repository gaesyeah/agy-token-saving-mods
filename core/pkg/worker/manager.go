package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/local/agy-token-saving-mods/core/pkg/catalog"
	"github.com/local/agy-token-saving-mods/core/pkg/commands"
	"github.com/local/agy-token-saving-mods/core/pkg/config"
	"github.com/local/agy-token-saving-mods/core/pkg/helper"
	"github.com/local/agy-token-saving-mods/core/pkg/logx"
	"github.com/local/agy-token-saving-mods/core/pkg/paths"
	"github.com/local/agy-token-saving-mods/core/pkg/screen"
	"github.com/local/agy-token-saving-mods/core/pkg/spend"
	"github.com/local/agy-token-saving-mods/core/pkg/state"
	"github.com/local/agy-token-saving-mods/core/pkg/switches"
	"github.com/local/agy-token-saving-mods/core/pkg/sysutil"
	"github.com/local/agy-token-saving-mods/core/pkg/transcript"
)

// PTYBridge exposes generic PTY primitives to the worker reverse-RPC layer.
type PTYBridge interface {
	IsAvailable() bool
	ReadScreen(knownLevels []string) screen.Snapshot
	Notify(tone, text string, durationMs int)
	Acquire(owner string) (string, bool)
	Release(leaseID string)
	SetInputBuffering(leaseID string, enabled bool) error
	PromptBar(ctx context.Context, leaseID, text string, acceptKeys []string) (string, bool)
	SendKeys(leaseID, data string) error
	WaitReady(ctx context.Context, leaseID string, timeoutMs int) bool
	WaitForScreen(ctx context.Context, leaseID string, contains []string, timeoutMs int) (screen.Snapshot, bool)
}

type DispatchMeta struct {
	LSAddress string `json:"lsAddress,omitempty"`
	CSRFToken string `json:"csrfToken,omitempty"`
}

type metaKey struct{}

func WithMeta(ctx context.Context, meta DispatchMeta) context.Context {
	return context.WithValue(ctx, metaKey{}, meta)
}

func MetaFrom(ctx context.Context) DispatchMeta {
	if ctx == nil {
		return DispatchMeta{}
	}
	if v, ok := ctx.Value(metaKey{}).(DispatchMeta); ok {
		return v
	}
	return DispatchMeta{}
}

type HookResult struct {
	InjectSteps         []map[string]any `json:"injectSteps,omitempty"`
	TerminationBehavior string           `json:"terminationBehavior,omitempty"`
	Decision            string           `json:"decision,omitempty"`
	Reason              string           `json:"reason,omitempty"`
	PermissionOverrides []string         `json:"permissionOverrides,omitempty"`
	Overwrite           map[string]any   `json:"overwrite,omitempty"`
	OverwriteResult     *string          `json:"overwriteResult,omitempty"`
}

// SafeHookResult ensures PreToolUse hooks always fail-open with decision "allow" when unset.
func SafeHookResult(event map[string]any, res HookResult) HookResult {
	if event != nil {
		if evtName, _ := event["hookEventName"].(string); evtName == "PreToolUse" && res.Decision == "" {
			res.Decision = "allow"
		}
	}
	return res
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type Dependencies struct {
	Paths      paths.Paths
	Config     *config.Service
	Logger     logx.Logger
	Repo       *state.Repository
	Switches   *switches.Switchboard
	Spend      *spend.Tracker
	Catalog    *catalog.Service
	Transcript *transcript.Reader
	Helper     *helper.Client
	Sys        *sysutil.SystemService
	PTY        PTYBridge
	ModFiles   []string
	CmdArgs    []string
}

// Manager supervises the persistent TypeScript PluginHost over bidirectional JSON-RPC 2.0.
type Manager struct {
	deps       Dependencies
	router     *commands.Router
	mu         sync.Mutex
	proc       *workerProc
	regCmds    map[string]bool
	closed     bool
	nextID     atomic.Int64
	restarts   atomic.Int64
}

type workerProc struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex

	pendingMu sync.Mutex
	pending   map[string]chan rpcEnvelope
	done      chan struct{}
}

func NewManager(deps Dependencies) *Manager {
	if len(deps.CmdArgs) == 0 {
		nodeBin := strings.TrimSpace(os.Getenv("NODE_BIN"))
		if nodeBin == "" {
			nodeBin = "node"
		}
		hostPath := filepath.Join(deps.Paths.RepoRoot, "sdk", "ts", "host.ts")
		deps.CmdArgs = []string{nodeBin, hostPath}
	}
	m := &Manager{
		deps:    deps,
		regCmds: map[string]bool{},
	}
	m.router = commands.NewRouter(deps.Switches, deps.Spend, deps.Logger, m.DiscoverModFiles)
	return m
}

func (m *Manager) Restarts() int64 {
	return m.restarts.Load()
}

// DiscoverModFiles resolves enabled plugin entrypoints deduplicated by canonical realpath and mod name.
func (m *Manager) DiscoverModFiles() []string {
	if len(m.deps.ModFiles) > 0 {
		return append([]string(nil), m.deps.ModFiles...)
	}

	byMod := map[string]string{}
	addCandidate := func(modFile string) {
		st, err := os.Stat(modFile)
		if err != nil || st.IsDir() {
			return
		}
		realPath, err := filepath.EvalSymlinks(modFile)
		if err != nil {
			realPath = filepath.Clean(modFile)
		}
		modName := filepath.Base(filepath.Dir(realPath))
		if _, exists := byMod[modName]; !exists {
			byMod[modName] = realPath
		}
	}

	if raw, err := os.ReadFile(m.deps.Paths.RegistryFile()); err == nil {
		var reg struct {
			Plugins []string `json:"plugins"`
		}
		if json.Unmarshal(raw, &reg) == nil {
			for _, dir := range reg.Plugins {
				addCandidate(filepath.Join(dir, "mod.ts"))
			}
		}
	}

	pluginsDir := filepath.Join(m.deps.Paths.RepoRoot, "plugins")
	if entries, err := os.ReadDir(pluginsDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() {
				addCandidate(filepath.Join(pluginsDir, ent.Name(), "mod.ts"))
			}
		}
	}

	out := make([]string, 0, len(byMod))
	for _, f := range byMod {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

func (m *Manager) EnsureStarted(ctx context.Context) error {
	_, err := m.getOrStart(ctx)
	return err
}

func (m *Manager) getOrStart(ctx context.Context) (*workerProc, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errors.New("worker manager closed")
	}
	if m.proc != nil {
		select {
		case <-m.proc.done:
			m.proc = nil
			m.restarts.Add(1)
		default:
			p := m.proc
			m.mu.Unlock()
			return p, nil
		}
	}

	wp, err := m.startProcess()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	m.proc = wp
	m.mu.Unlock()

	initParams := map[string]any{
		"paths":    m.deps.Paths,
		"modFiles": m.DiscoverModFiles(),
	}
	var initRes struct {
		Ok       bool     `json:"ok"`
		Mods     []string `json:"mods"`
		Commands []string `json:"commands"`
	}
	if err := m.callProc(ctx, wp, "worker.init", initParams, &initRes); err != nil {
		_ = wp.close()
		m.mu.Lock()
		if m.proc == wp {
			m.proc = nil
		}
		m.mu.Unlock()
		return nil, err
	}

	cmds := map[string]bool{}
	for _, c := range initRes.Commands {
		c = strings.ToLower(strings.TrimSpace(c))
		if c != "" {
			cmds[c] = true
		}
	}
	m.mu.Lock()
	m.regCmds = cmds
	m.mu.Unlock()
	m.deps.Logger.Debug("mods-core.log", fmt.Sprintf("worker.init mods=%v commands=%v", initRes.Mods, initRes.Commands))
	return wp, nil
}

func (m *Manager) startProcess() (*workerProc, error) {
	cmd := exec.Command(m.deps.CmdArgs[0], m.deps.CmdArgs[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	wp := &workerProc{
		cmd:     cmd,
		stdin:   stdin,
		pending: map[string]chan rpcEnvelope{},
		done:    make(chan struct{}),
	}

	go m.readLoop(wp, stdout)
	return wp, nil
}

func (m *Manager) readLoop(wp *workerProc, stdout io.Reader) {
	defer func() {
		_ = wp.cmd.Wait()
		wp.failAllPending("worker exited")
		close(wp.done)
	}()

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var env rpcEnvelope
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			continue
		}
		if env.Method != "" {
			go m.handleReverseRPC(wp, env)
			continue
		}
		if len(env.ID) > 0 {
			wp.resolvePending(string(env.ID), env)
		}
	}
}

func (wp *workerProc) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	wp.writeMu.Lock()
	defer wp.writeMu.Unlock()
	_, err = wp.stdin.Write(b)
	return err
}

func (wp *workerProc) resolvePending(idKey string, env rpcEnvelope) {
	wp.pendingMu.Lock()
	ch := wp.pending[idKey]
	delete(wp.pending, idKey)
	wp.pendingMu.Unlock()
	if ch != nil {
		ch <- env
	}
}

func (wp *workerProc) failAllPending(msg string) {
	wp.pendingMu.Lock()
	defer wp.pendingMu.Unlock()
	for k, ch := range wp.pending {
		ch <- rpcEnvelope{Error: &rpcError{Code: -32000, Message: msg}}
		delete(wp.pending, k)
	}
}

func (wp *workerProc) killGroup() {
	if wp.cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-wp.cmd.Process.Pid, syscall.SIGKILL)
	_ = wp.cmd.Process.Kill()
}

func (wp *workerProc) close() error {
	_ = wp.stdin.Close()
	select {
	case <-wp.done:
	case <-time.After(1200 * time.Millisecond):
		wp.killGroup()
		<-wp.done
	}
	return nil
}

func (m *Manager) callProc(ctx context.Context, wp *workerProc, method string, params any, out any) error {
	id := m.nextID.Add(1)
	idKey := fmt.Sprintf("%d", id)
	ch := make(chan rpcEnvelope, 1)

	wp.pendingMu.Lock()
	wp.pending[idKey] = ch
	wp.pendingMu.Unlock()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	if err := wp.writeJSON(req); err != nil {
		wp.pendingMu.Lock()
		delete(wp.pending, idKey)
		wp.pendingMu.Unlock()
		return err
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return fmt.Errorf("rpc %s: %s", method, resp.Error.Message)
		}
		if out != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, out)
		}
		return nil
	case <-ctx.Done():
		wp.pendingMu.Lock()
		delete(wp.pending, idKey)
		wp.pendingMu.Unlock()
		return ctx.Err()
	}
}

func (m *Manager) callWithRestart(ctx context.Context, method string, params any, out any) error {
	wp, err := m.getOrStart(ctx)
	if err != nil {
		return err
	}
	err = m.callProc(ctx, wp, method, params, out)
	if err != nil {
		select {
		case <-wp.done:
			if wp2, err2 := m.getOrStart(ctx); err2 == nil {
				return m.callProc(ctx, wp2, method, params, out)
			}
		default:
		}
	}
	return err
}

func (m *Manager) RegisteredCommands() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make(map[string]bool, len(m.regCmds))
	for k, v := range m.regCmds {
		cp[k] = v
	}
	return cp
}

// RunCommand executes a local slash command directly (CLI or PreInvocation router).
func (m *Manager) RunCommand(ctx context.Context, rawCommandLine string, event map[string]any) (commands.CommandResult, bool) {
	if _, err := m.getOrStart(ctx); err != nil {
		m.deps.Logger.Warn("mods-core.log", "RunCommand worker start failed: "+err.Error())
	}
	sw := m.deps.Switches.SafeRead()
	meta := MetaFrom(ctx)
	return m.router.TryHandle(ctx, rawCommandLine, event, m.RegisteredCommands(), func(cctx context.Context, cmd string, args []string, rawArgs string, ev map[string]any) (commands.CommandResult, error) {
		var out commands.CommandResult
		err := m.callWithRestart(cctx, "command.dispatch", map[string]any{
			"command":  cmd,
			"args":     args,
			"rawArgs":  rawArgs,
			"event":    ev,
			"switches": sw,
			"meta":     meta,
		}, &out)
		return out, err
	})
}

func (m *Manager) Dispatch(ctx context.Context, event map[string]any) (HookResult, error) {
	if os.Getenv("AGY_MODS_HELPER") == "1" {
		return SafeHookResult(event, HookResult{}), nil
	}
	if event == nil || event["hookEventName"] == "" {
		return HookResult{}, nil
	}

	wp, err := m.getOrStart(ctx)
	if err != nil {
		m.deps.Logger.Error("mods-core.log", "worker start failed: "+err.Error())
		return SafeHookResult(event, HookResult{}), err
	}

	// Intercept registered local slash commands before invoking any LLM or normal hook flow.
	if evtName, _ := event["hookEventName"].(string); evtName == "PreInvocation" {
		if lastInput, _ := event["lastUserInput"].(string); lastInput != "" {
			if match, isCmd := commands.ParseSlashCommand(lastInput); isCmd {
				if cmdRes, handled := m.RunCommand(ctx, lastInput, event); handled {
					m.deps.Logger.Info("mods-core.log", fmt.Sprintf("local command executed: /%s %s", match.Name, match.RawArgs))
					msg := strings.TrimSpace(cmdRes.Markdown)
					if cmdRes.Title != "" && msg != "" {
						msg = cmdRes.Title + "\n" + msg
					} else if msg == "" {
						msg = cmdRes.Title
					}
					return HookResult{
						InjectSteps: []map[string]any{
							{
								"errorMessage": map[string]any{
									"userMessage": msg,
								},
							},
						},
						TerminationBehavior: "terminate",
					}, nil
				}
			}
		}
	}

	sw := m.deps.Switches.SafeRead()
	meta := MetaFrom(ctx)
	var res HookResult
	err = m.callWithRestart(ctx, "hook.dispatch", map[string]any{
		"event":    event,
		"switches": sw,
		"meta":     meta,
	}, &res)
	if err != nil {
		_ = wp
		m.deps.Logger.Error("mods-core.log", "worker dispatch failed: "+err.Error())
		return SafeHookResult(event, HookResult{}), err
	}
	return SafeHookResult(event, res), nil
}

func (m *Manager) Close() error {
	m.mu.Lock()
	m.closed = true
	wp := m.proc
	m.proc = nil
	m.mu.Unlock()
	if wp != nil {
		return wp.close()
	}
	return nil
}

func (m *Manager) KillCurrentForTest() {
	m.mu.Lock()
	wp := m.proc
	m.mu.Unlock()
	if wp != nil && wp.cmd.Process != nil {
		wp.killGroup()
		<-wp.done
	}
}

func (m *Manager) handleReverseRPC(wp *workerProc, env rpcEnvelope) {
	res, err := m.execCoreMethod(env.Method, env.Params)
	reply := map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(env.ID),
	}
	if err != nil {
		reply["error"] = map[string]any{"code": -32000, "message": err.Error()}
	} else {
		if res == nil {
			res = map[string]any{}
		}
		reply["result"] = res
	}
	_ = wp.writeJSON(reply)
}

func (m *Manager) execCoreMethod(method string, rawParams json.RawMessage) (any, error) {
	switch method {
	case "core.config":
		return m.deps.Config.Load(), nil
	case "core.switches":
		return m.deps.Switches.SafeRead(), nil
	case "core.readSwitches":
		return m.deps.Switches.Read()
	case "core.writeSwitches":
		var p struct {
			Set map[string]any `json:"set"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, m.deps.Switches.Write(p.Set)
	case "core.log":
		var p struct {
			File  string `json:"file"`
			Level string `json:"level"`
			Line  string `json:"line"`
		}
		_ = json.Unmarshal(rawParams, &p)
		lvl := logx.LevelInfo
		if p.Level != "" {
			lvl = logx.ParseLevel(p.Level)
		}
		m.deps.Logger.Log(p.File, lvl, p.Line)
		return map[string]any{"ok": true}, nil
	case "core.append":
		var p struct {
			Path string `json:"path"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, m.deps.Logger.Append(p.Path, p.Text)
	case "core.ledger":
		var p struct {
			Row map[string]any `json:"row"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, m.deps.Logger.Ledger(p.Row)

	case "core.store.all", "core.store.get", "core.store.set", "core.store.patch",
		"core.chatState.all", "core.chatState.get", "core.chatState.set", "core.chatState.patch":
		var p struct {
			Mod            string         `json:"mod"`
			ConversationID string         `json:"conversationId"`
			Key            string         `json:"key"`
			Value          any            `json:"value"`
			Patch          map[string]any `json:"patch"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		var st *state.Store
		if strings.HasPrefix(method, "core.chatState.") {
			st = m.deps.Repo.ChatStore(p.Mod, p.ConversationID)
		} else {
			st = m.deps.Repo.ModStore(p.Mod)
		}
		switch {
		case strings.HasSuffix(method, ".all"):
			return map[string]any{"data": st.All()}, nil
		case strings.HasSuffix(method, ".get"):
			v, ok := st.Get(p.Key)
			return map[string]any{"found": ok, "value": v}, nil
		case strings.HasSuffix(method, ".set"):
			return map[string]any{"ok": true}, st.Set(p.Key, p.Value)
		case strings.HasSuffix(method, ".patch"):
			next, err := st.Patch(p.Patch)
			if err != nil {
				return nil, err
			}
			return map[string]any{"data": next}, nil
		}

	case "core.spent":
		var p struct {
			Mod   string      `json:"mod"`
			Model string      `json:"model"`
			Usage spend.Usage `json:"usage"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		m.deps.Spend.Record(p.Mod, p.Model, p.Usage)
		return map[string]any{"ok": true}, nil
	case "core.spend":
		return m.deps.Spend.Summary(), nil

	case "core.parseTranscript":
		var p struct {
			FilePath string `json:"filePath"`
		}
		_ = json.Unmarshal(rawParams, &p)
		return m.deps.Transcript.Summarize(p.FilePath), nil

	case "core.modelsCatalog":
		var p catalog.Options
		_ = json.Unmarshal(rawParams, &p)
		return m.deps.Catalog.Get(p), nil

	case "core.catalog.clamp":
		var p struct {
			Level   string `json:"level"`
			ModelID string `json:"modelId"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		cat := m.deps.Catalog.Get(catalog.Options{BackgroundRefresh: true})
		return map[string]any{"level": m.deps.Catalog.ClampVariant(p.Level, p.ModelID, cat)}, nil

	case "core.modelComplete":
		var in helper.CompleteInput
		if err := json.Unmarshal(rawParams, &in); err != nil {
			return nil, err
		}
		return m.deps.Helper.Complete(context.Background(), in), nil

	case "core.sys.openUrl":
		var p struct {
			Target string `json:"target"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, m.deps.Sys.OpenURL(p.Target)

	case "core.sys.copyClipboard":
		var p struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, m.deps.Sys.CopyClipboard(p.Text)

	case "core.pty.isAvailable":
		avail := m.deps.PTY != nil && m.deps.PTY.IsAvailable()
		return map[string]any{"available": avail}, nil

	case "core.pty.readScreen":
		if m.deps.PTY == nil || !m.deps.PTY.IsAvailable() {
			return map[string]any{"snapshot": nil}, nil
		}
		cat := m.deps.Catalog.Get(catalog.Options{BackgroundRefresh: true})
		order := m.deps.Catalog.EffectiveOrder(cat)
		return map[string]any{"snapshot": m.deps.PTY.ReadScreen(order)}, nil

	case "core.pty.notify":
		var p struct {
			Tone       string `json:"tone"`
			Text       string `json:"text"`
			DurationMs int    `json:"durationMs"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		if m.deps.PTY != nil && m.deps.PTY.IsAvailable() && strings.TrimSpace(p.Text) != "" {
			m.deps.PTY.Notify(p.Tone, p.Text, p.DurationMs)
		}
		return map[string]any{"ok": true}, nil

	case "core.pty.acquire":
		var p struct {
			Owner string `json:"owner"`
		}
		_ = json.Unmarshal(rawParams, &p)
		if m.deps.PTY == nil || !m.deps.PTY.IsAvailable() {
			return map[string]any{"ok": false, "reason": "no_pty"}, nil
		}
		leaseID, ok := m.deps.PTY.Acquire(p.Owner)
		if !ok {
			return map[string]any{"ok": false, "reason": "busy"}, nil
		}
		return map[string]any{"ok": true, "leaseId": leaseID}, nil

	case "core.pty.release":
		var p struct {
			LeaseID string `json:"leaseId"`
		}
		_ = json.Unmarshal(rawParams, &p)
		if m.deps.PTY != nil {
			m.deps.PTY.Release(p.LeaseID)
		}
		return map[string]any{"ok": true}, nil

	case "core.pty.setInputBuffering":
		var p struct {
			LeaseID string `json:"leaseId"`
			Enabled bool   `json:"enabled"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		if m.deps.PTY == nil {
			return nil, errors.New("no pty")
		}
		return map[string]any{"ok": true}, m.deps.PTY.SetInputBuffering(p.LeaseID, p.Enabled)

	case "core.pty.promptBar":
		var p struct {
			LeaseID    string   `json:"leaseId"`
			Text       string   `json:"text"`
			AcceptKeys []string `json:"acceptKeys"`
			TimeoutMs  int      `json:"timeoutMs"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		if m.deps.PTY == nil {
			return map[string]any{"ok": false}, nil
		}
		ctx := context.Background()
		var cancel context.CancelFunc = func() {}
		if p.TimeoutMs > 0 {
			ctx, cancel = context.WithTimeout(ctx, time.Duration(p.TimeoutMs)*time.Millisecond)
		}
		defer cancel()
		key, ok := m.deps.PTY.PromptBar(ctx, p.LeaseID, p.Text, p.AcceptKeys)
		return map[string]any{"ok": ok, "key": key}, nil

	case "core.pty.sendKeys":
		var p struct {
			LeaseID string `json:"leaseId"`
			Data    string `json:"data"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		if m.deps.PTY == nil {
			return nil, errors.New("no pty")
		}
		return map[string]any{"ok": true}, m.deps.PTY.SendKeys(p.LeaseID, p.Data)

	case "core.pty.waitReady":
		var p struct {
			LeaseID   string `json:"leaseId"`
			TimeoutMs int    `json:"timeoutMs"`
		}
		_ = json.Unmarshal(rawParams, &p)
		if m.deps.PTY == nil {
			return map[string]any{"ready": false}, nil
		}
		return map[string]any{"ready": m.deps.PTY.WaitReady(context.Background(), p.LeaseID, p.TimeoutMs)}, nil

	case "core.pty.waitForScreen":
		var p struct {
			LeaseID   string   `json:"leaseId"`
			Contains  []string `json:"contains"`
			TimeoutMs int      `json:"timeoutMs"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		if m.deps.PTY == nil {
			return map[string]any{"matched": false}, nil
		}
		snap, ok := m.deps.PTY.WaitForScreen(context.Background(), p.LeaseID, p.Contains, p.TimeoutMs)
		return map[string]any{"matched": ok, "snapshot": snap}, nil

	case "core.pty.setBypass":
		var p struct {
			Mod            string `json:"mod"`
			ConversationID string `json:"conversationId"`
			Hash           string `json:"hash"`
			DidSwitch      bool   `json:"didSwitch"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, m.deps.Repo.SetBypass(p.Mod, p.ConversationID, p.Hash, p.DidSwitch)

	case "core.pty.consumeBypass":
		var p struct {
			Mod            string `json:"mod"`
			ConversationID string `json:"conversationId"`
			Hash           string `json:"hash"`
		}
		_ = json.Unmarshal(rawParams, &p)
		matched, didSwitch := m.deps.Repo.ConsumeBypass(p.Mod, p.ConversationID, p.Hash)
		return map[string]any{"matched": matched, "didSwitch": didSwitch}, nil
	}

	return nil, fmt.Errorf("unknown core method %q", method)
}
