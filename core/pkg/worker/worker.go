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

	"github.com/local/agy-token-saving-mods/core/pkg/cachealarm"
	"github.com/local/agy-token-saving-mods/core/pkg/catalog"
	"github.com/local/agy-token-saving-mods/core/pkg/config"
	"github.com/local/agy-token-saving-mods/core/pkg/helper"
	"github.com/local/agy-token-saving-mods/core/pkg/logx"
	"github.com/local/agy-token-saving-mods/core/pkg/paths"
	"github.com/local/agy-token-saving-mods/core/pkg/screen"
	"github.com/local/agy-token-saving-mods/core/pkg/spend"
	"github.com/local/agy-token-saving-mods/core/pkg/state"
	"github.com/local/agy-token-saving-mods/core/pkg/switches"
	"github.com/local/agy-token-saving-mods/core/pkg/transcript"
)

type PTYBridge interface {
	IsAvailable() bool
	ScreenStatus() *screen.Status
	RequestEffortSwitch(req EffortSwitchRequest) map[string]any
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

type EffortSwitchRequest struct {
	Mod             string         `json:"mod,omitempty"`
	Mode            string         `json:"mode"`
	StandaloneLevel string         `json:"standaloneLevel,omitempty"`
	Planner         string         `json:"planner,omitempty"`
	Executor        string         `json:"executor,omitempty"`
	Prompt          string         `json:"prompt"`
	ResumePrompt    string         `json:"resumePrompt,omitempty"`
	Why             string         `json:"why,omitempty"`
	Interactive     bool           `json:"interactive,omitempty"`
	CurrentLabel    string         `json:"currentLabel"`
	ConversationID  string         `json:"conversationId"`
	BypassFile      string         `json:"bypassFile,omitempty"`
	BypassHash      string         `json:"bypassHash"`
	AutoPatch       map[string]any `json:"autoPatch,omitempty"`
}

type HookResult struct {
	InjectSteps         []map[string]any `json:"injectSteps,omitempty"`
	TerminationBehavior string           `json:"terminationBehavior,omitempty"`
	Decision            string           `json:"decision,omitempty"`
	Reason              string           `json:"reason,omitempty"`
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

type Options struct {
	Paths    paths.Paths
	PTY      PTYBridge
	ModFiles []string
	CmdArgs  []string
}

type Manager struct {
	paths    paths.Paths
	pty      PTYBridge
	modFiles []string
	cmdArgs  []string

	mu       sync.Mutex
	proc     *workerProc
	closed   bool
	nextID   atomic.Int64
	restarts atomic.Int64
}

type workerProc struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex

	pendingMu sync.Mutex
	pending   map[string]chan rpcEnvelope
	done      chan struct{}
}

func BypassPath(p paths.Paths, mod, conversationID string) string {
	if mod == "" {
		mod = "mods-core"
	}
	if conversationID == "" {
		conversationID = "session"
	}
	return filepath.Join(p.StateDir, "chats", fmt.Sprintf("%s-%s.bypass.json", state.SafeName(mod), state.SafeName(conversationID)))
}

func ConsumeBypass(p paths.Paths, mod, conversationID, promptHash string) (bool, bool) {
	fp := BypassPath(p, mod, conversationID)
	raw, err := os.ReadFile(fp)
	if err != nil {
		return false, false
	}
	_ = os.Remove(fp)
	var data struct {
		Hash      string `json:"hash"`
		DidSwitch bool   `json:"didSwitch"`
		At        int64  `json:"at"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return false, false
	}
	if data.Hash == promptHash && time.Now().UnixMilli()-data.At < 120_000 {
		return true, data.DidSwitch
	}
	return false, false
}

func NewManager(opts Options) *Manager {
	cmdArgs := opts.CmdArgs
	if len(cmdArgs) == 0 {
		nodeBin := strings.TrimSpace(os.Getenv("NODE_BIN"))
		if nodeBin == "" {
			nodeBin = "node"
		}
		hostPath := filepath.Join(opts.Paths.RepoRoot, "plugins", "mods-core", "host", "worker-host.ts")
		cmdArgs = []string{nodeBin, hostPath}
	}
	return &Manager{
		paths:    opts.Paths,
		pty:      opts.PTY,
		modFiles: opts.ModFiles,
		cmdArgs:  cmdArgs,
	}
}

func (m *Manager) Restarts() int64 {
	return m.restarts.Load()
}

func (m *Manager) DiscoverModFiles() []string {
	if len(m.modFiles) > 0 {
		return append([]string(nil), m.modFiles...)
	}
	seen := map[string]bool{}

	regPath := filepath.Join(m.paths.ModsDir, "registry.json")
	if raw, err := os.ReadFile(regPath); err == nil {
		var reg struct {
			Plugins []string `json:"plugins"`
		}
		if json.Unmarshal(raw, &reg) == nil {
			for _, dir := range reg.Plugins {
				seen[filepath.Join(dir, "mod.ts")] = true
			}
		}
	}

	pluginsDir := filepath.Join(m.paths.RepoRoot, "plugins")
	if entries, err := os.ReadDir(pluginsDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() {
				seen[filepath.Join(pluginsDir, ent.Name(), "mod.ts")] = true
			}
		}
	}

	var out []string
	for f := range seen {
		if _, err := os.Stat(f); err == nil {
			out = append(out, f)
		}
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
		"paths":    m.paths,
		"modFiles": m.DiscoverModFiles(),
	}
	var initRes map[string]any
	if err := m.callProc(ctx, wp, "worker.init", initParams, &initRes); err != nil {
		_ = wp.close()
		m.mu.Lock()
		if m.proc == wp {
			m.proc = nil
		}
		m.mu.Unlock()
		return nil, err
	}
	return wp, nil
}

func (m *Manager) startProcess() (*workerProc, error) {
	cmd := exec.Command(m.cmdArgs[0], m.cmdArgs[1:]...)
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

func (m *Manager) Dispatch(ctx context.Context, event map[string]any) (HookResult, error) {
	if os.Getenv("AGY_MODS_HELPER") == "1" {
		return HookResult{}, nil
	}
	if event == nil || event["hookEventName"] == "" {
		return HookResult{}, nil
	}

	wp, err := m.getOrStart(ctx)
	if err != nil {
		logx.Log(m.paths, "mods-core.log", "worker start failed: "+err.Error())
		return HookResult{}, err
	}

	sw := switches.SafeRead(m.paths)
	meta := MetaFrom(ctx)
	var res HookResult
	err = m.callProc(ctx, wp, "hook.dispatch", map[string]any{
		"event":    event,
		"switches": sw,
		"meta":     meta,
	}, &res)
	if err != nil {
		select {
		case <-wp.done:
			if wp2, err2 := m.getOrStart(ctx); err2 == nil {
				if err3 := m.callProc(ctx, wp2, "hook.dispatch", map[string]any{"event": event, "switches": sw, "meta": meta}, &res); err3 == nil {
					return res, nil
				}
			}
		default:
		}
		logx.Log(m.paths, "mods-core.log", "worker dispatch failed: "+err.Error())
		return HookResult{}, err
	}
	return res, nil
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
		return config.Load(m.paths), nil
	case "core.switches":
		return switches.SafeRead(m.paths), nil
	case "core.readSwitches":
		return switches.Read(m.paths)
	case "core.writeSwitches":
		var p struct {
			Set map[string]any `json:"set"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, switches.Write(m.paths, p.Set)
	case "core.log":
		var p struct {
			File string `json:"file"`
			Line string `json:"line"`
		}
		_ = json.Unmarshal(rawParams, &p)
		logx.Log(m.paths, p.File, p.Line)
		return map[string]any{"ok": true}, nil
	case "core.append":
		var p struct {
			Path string `json:"path"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, logx.Append(p.Path, p.Text)
	case "core.ledger":
		var p struct {
			Row map[string]any `json:"row"`
		}
		_ = json.Unmarshal(rawParams, &p)
		logx.Ledger(m.paths, p.Row)
		return map[string]any{"ok": true}, nil
	case "core.store.all", "core.store.get", "core.store.set", "core.store.patch":
		return m.execStore(method, rawParams, false)
	case "core.chatState.all", "core.chatState.get", "core.chatState.set", "core.chatState.patch":
		return m.execStore(method, rawParams, true)
	case "core.spent":
		var p struct {
			Mod   string      `json:"mod"`
			Model string      `json:"model"`
			Usage spend.Usage `json:"usage"`
		}
		_ = json.Unmarshal(rawParams, &p)
		spend.Record(m.paths, p.Mod, p.Model, p.Usage)
		return map[string]any{"ok": true}, nil
	case "core.spend":
		return spend.Summary(m.paths), nil
	case "core.parseTranscript":
		var p struct {
			FilePath  string `json:"filePath"`
			ModelName string `json:"modelName"`
		}
		_ = json.Unmarshal(rawParams, &p)
		cfg := config.Load(m.paths)
		return transcript.ParseSummary(p.FilePath, p.ModelName, cfg.Orchestrator.ExecutorHints), nil
	case "core.modelsCatalog":
		var p struct {
			Refresh           bool `json:"refresh"`
			BackgroundRefresh bool `json:"backgroundRefresh"`
		}
		_ = json.Unmarshal(rawParams, &p)
		return catalog.Get(m.paths, catalog.Options{
			Refresh:           p.Refresh,
			BackgroundRefresh: p.BackgroundRefresh,
		}), nil
	case "core.catalog.clamp":
		var p struct {
			Level   string `json:"level"`
			ModelID string `json:"modelId"`
		}
		_ = json.Unmarshal(rawParams, &p)
		cat := catalog.Get(m.paths, catalog.Options{BackgroundRefresh: true})
		return map[string]any{"level": catalog.ClampEffort(p.Level, p.ModelID, cat.Families)}, nil
	case "core.cacheAlarm.check":
		var p struct {
			Watched         bool  `json:"watched"`
			InputTokens     int64 `json:"inputTokens"`
			CacheReadTokens int64 `json:"cacheReadTokens"`
		}
		_ = json.Unmarshal(rawParams, &p)
		cfg := config.Load(m.paths)
		return cachealarm.Check(p.Watched, p.InputTokens, p.CacheReadTokens, cfg.CacheAlarm.BustTokens), nil
	case "core.modelComplete":
		var p helper.CompleteInput
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return helper.Complete(m.paths, p), nil
	case "core.pty.isAvailable":
		return map[string]any{"available": m.pty != nil && m.pty.IsAvailable()}, nil
	case "core.pty.screenStatus":
		if m.pty == nil || !m.pty.IsAvailable() {
			return map[string]any{"status": nil}, nil
		}
		return map[string]any{"status": m.pty.ScreenStatus()}, nil
	case "core.pty.consumeBypass":
		var p struct {
			Mod            string `json:"mod"`
			ConversationID string `json:"conversationId"`
			Hash           string `json:"hash"`
		}
		_ = json.Unmarshal(rawParams, &p)
		matched, didSwitch := ConsumeBypass(m.paths, p.Mod, p.ConversationID, p.Hash)
		return map[string]any{"matched": matched, "didSwitch": didSwitch}, nil
	case "core.pty.requestEffortSwitch":
		if m.pty == nil || !m.pty.IsAvailable() {
			return map[string]any{"ok": false, "reason": "no supervisor"}, nil
		}
		var req EffortSwitchRequest
		if err := json.Unmarshal(rawParams, &req); err != nil {
			return nil, err
		}
		if req.BypassFile == "" {
			req.BypassFile = BypassPath(m.paths, req.Mod, req.ConversationID)
		}
		return m.pty.RequestEffortSwitch(req), nil
	default:
		return nil, fmt.Errorf("unknown core method %q", method)
	}
}

func (m *Manager) execStore(method string, rawParams json.RawMessage, isChat bool) (any, error) {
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
	if isChat {
		st = state.OpenChatStore(m.paths, p.Mod, p.ConversationID)
	} else {
		st = state.OpenModStore(m.paths, p.Mod)
	}

	switch {
	case strings.HasSuffix(method, ".all"):
		return map[string]any{"data": st.All()}, nil
	case strings.HasSuffix(method, ".get"):
		v, ok := st.Get(p.Key)
		return map[string]any{"value": v, "found": ok}, nil
	case strings.HasSuffix(method, ".set"):
		return map[string]any{"ok": true}, st.Set(p.Key, p.Value)
	case strings.HasSuffix(method, ".patch"):
		next, err := st.Patch(p.Patch)
		return map[string]any{"data": next}, err
	default:
		return nil, fmt.Errorf("invalid store method %q", method)
	}
}
