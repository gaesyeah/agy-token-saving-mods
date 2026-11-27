package supervisor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/local/agy-token-saving-mods/core/pkg/catalog"
	"github.com/local/agy-token-saving-mods/core/pkg/config"
	"github.com/local/agy-token-saving-mods/core/pkg/ipc"
	"github.com/local/agy-token-saving-mods/core/pkg/logx"
	"github.com/local/agy-token-saving-mods/core/pkg/paths"
	"github.com/local/agy-token-saving-mods/core/pkg/screen"
	"github.com/local/agy-token-saving-mods/core/pkg/state"
	"github.com/local/agy-token-saving-mods/core/pkg/worker"
	"golang.org/x/term"
)

const (
	keyTab   = "\t"
	keyDown  = "\x1b[B"
	keyRight = "\x1b[C"
	keyLeft  = "\x1b[D"
	keyEnter = "\r"
	keyEsc   = "\x1b"
)

var navKeys = map[string]string{
	"tab":   keyTab,
	"down":  keyDown,
	"right": keyRight,
	"left":  keyLeft,
	"enter": keyEnter,
	"esc":   keyEsc,
}

type Supervisor struct {
	paths  paths.Paths
	screen *screen.VirtualScreen
	ptmx   *os.File
	ptyMu  sync.Mutex

	suppressMu     sync.Mutex
	suppressOutput bool
	inputBuf       []byte

	interactiveMu sync.Mutex
	interactiveCh chan byte

	switchMu  sync.Mutex
	switching bool
}

func NewForTest(p paths.Paths, cols, rows int) *Supervisor {
	return &Supervisor{
		paths:  p,
		screen: screen.New(cols, rows),
	}
}

func (s *Supervisor) IsAvailable() bool { return true }

func (s *Supervisor) ScreenStatus() *screen.Status {
	st := s.screen.ReadStatusLine()
	return &st
}

func (s *Supervisor) RequestEffortSwitch(req worker.EffortSwitchRequest) map[string]any {
	s.switchMu.Lock()
	if s.switching {
		s.switchMu.Unlock()
		return map[string]any{"ok": false, "reason": "busy"}
	}
	s.switching = true
	s.switchMu.Unlock()

	go func() {
		defer func() {
			s.switchMu.Lock()
			s.switching = false
			s.switchMu.Unlock()
		}()
		s.handleEffortSwitch(req)
	}()

	return map[string]any{"ok": true, "accepted": true}
}

func (s *Supervisor) writePTY(data string) {
	s.ptyMu.Lock()
	defer s.ptyMu.Unlock()
	if s.ptmx != nil {
		_, _ = io.WriteString(s.ptmx, data)
	}
}

func (s *Supervisor) termRows() int {
	if _, rows, err := term.GetSize(int(os.Stdout.Fd())); err == nil && rows > 0 {
		return rows
	}
	return 40
}

func (s *Supervisor) drawFooterBanner(text string) {
	r := s.termRows()
	_, _ = fmt.Fprintf(os.Stdout, "\x1b7\x1b[%d;1H\x1b[2K\x1b[48;5;236m\x1b[38;5;214m %s \x1b[0m\x1b8", r, text)
}

func (s *Supervisor) clearFooterBanner() {
	r := s.termRows()
	_, _ = fmt.Fprintf(os.Stdout, "\x1b7\x1b[%d;1H\x1b[2K\x1b8", r)
}

func (s *Supervisor) SetSuppress(v bool) {
	s.suppressMu.Lock()
	s.suppressOutput = v
	s.suppressMu.Unlock()
}

func (s *Supervisor) IsSuppressed() bool {
	s.suppressMu.Lock()
	defer s.suppressMu.Unlock()
	return s.suppressOutput
}

// HandleUserInput routes user keystrokes cleanly:
// - to interactiveCh if an interactive bar is active
// - into inputBuf while suppressOutput is true (so keys never leak into /model)
// - directly to writeFn otherwise.
func (s *Supervisor) HandleUserInput(chunk []byte, writeFn func(string)) {
	if len(chunk) == 0 {
		return
	}
	s.interactiveMu.Lock()
	ich := s.interactiveCh
	s.interactiveMu.Unlock()
	if ich != nil {
		for _, b := range chunk {
			select {
			case ich <- b:
			default:
			}
		}
		return
	}

	s.suppressMu.Lock()
	if s.suppressOutput {
		aborted := false
		for _, b := range chunk {
			if b == 0x1b || b == 0x03 {
				aborted = true
				break
			}
		}
		if aborted {
			s.suppressOutput = false
			s.inputBuf = nil
			s.suppressMu.Unlock()
			s.clearFooterBanner()
			if writeFn != nil {
				writeFn(string(chunk))
			}
			return
		}
		s.inputBuf = append(s.inputBuf, chunk...)
		s.suppressMu.Unlock()
		return
	}
	s.suppressMu.Unlock()

	if writeFn != nil {
		writeFn(string(chunk))
	}
}

func (s *Supervisor) FlushBufferedInput(writeFn func(string)) {
	s.suppressMu.Lock()
	buf := s.inputBuf
	s.inputBuf = nil
	s.suppressMu.Unlock()
	if len(buf) > 0 && writeFn != nil {
		writeFn(string(buf))
	}
}

func (s *Supervisor) waitUntilPromptReady(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	var lastSnap string
	stableCount := 0
	for time.Now().Before(deadline) {
		lines := s.screen.Lines()
		start := len(lines) - 6
		if start < 0 {
			start = 0
		}
		snap := strings.Join(lines[start:], "\n")
		if snap == lastSnap && !strings.Contains(strings.ToLower(snap), "esc to interrupt") {
			stableCount++
			if stableCount >= 2 {
				return
			}
		} else {
			lastSnap = snap
			stableCount = 0
		}
		time.Sleep(75 * time.Millisecond)
	}
}

func (s *Supervisor) submitResumePrompt(resume string) {
	t := strings.TrimSpace(resume)
	if t == "" {
		t = "Continue."
	}
	s.writePTY(t)
	time.Sleep(40 * time.Millisecond)
	s.writePTY("\r")
}

func (s *Supervisor) applyStandaloneSwitch(level string) {
	s.writePTY("/effort " + level)
	time.Sleep(150 * time.Millisecond)
	s.writePTY("\r")

	deadline := time.Now().Add(900 * time.Millisecond)
	for time.Now().Before(deadline) {
		time.Sleep(75 * time.Millisecond)
		st := s.screen.ReadStatusLine()
		if st.EffortBadge == level {
			return
		}
		joined := strings.ToLower(strings.Join(st.RawLines, "\n"))
		if strings.Contains(joined, "not adjustable") {
			return
		}
	}
}

func (s *Supervisor) applyOrchestratorSwitch(planner, executor string) bool {
	s.writePTY("/model")
	time.Sleep(200 * time.Millisecond)
	s.writePTY("\r")

	deadline := time.Now().Add(3 * time.Second)
	steps := 0
	sawPicker := false
	type attempt struct {
		field   string
		value   string
		dir     string
		repeats int
	}
	var last attempt
	locked := map[string]string{}

	for time.Now().Before(deadline) && steps < 28 {
		time.Sleep(70 * time.Millisecond)
		parsed := screen.ParseModelPicker(s.screen.Lines())
		if !parsed.Found {
			continue
		}
		sawPicker = true

		action := screen.NextKeyForOrchestrator(parsed, screen.OrchestratorTarget{
			Planner:  planner,
			Executor: executor,
		}, locked)
		if action == "enter" {
			s.writePTY(keyEnter)
			time.Sleep(220 * time.Millisecond)
			return true
		}
		if action == "wait" {
			continue
		}

		if (action == "left" || action == "right") && (parsed.FocusedField == "plannerEffort" || parsed.FocusedField == "executorEffort") {
			if last.field == parsed.FocusedField && last.value == parsed.FocusedEffort && last.dir == action {
				last.repeats++
				if last.repeats >= 3 {
					locked[parsed.FocusedField] = parsed.FocusedEffort
					last = attempt{}
					continue
				}
			} else {
				last = attempt{field: parsed.FocusedField, value: parsed.FocusedEffort, dir: action, repeats: 1}
			}
		} else {
			last = attempt{}
		}

		if k, ok := navKeys[action]; ok {
			s.writePTY(k)
		}
		steps++
	}

	if sawPicker {
		s.writePTY(keyEsc)
	}
	return false
}

func (s *Supervisor) askInteractiveChoice(req worker.EffortSwitchRequest) string {
	targetLabel := req.StandaloneLevel
	if req.Mode == "orchestrator" {
		targetLabel = fmt.Sprintf("Planner %s / Executor %s", req.Planner, req.Executor)
	}
	whyPart := ""
	if req.Why != "" {
		whyPart = " · " + req.Why
	}
	s.drawFooterBanner(fmt.Sprintf("⚡ Effort: %s (atual: %s)%s  [Enter] Trocar  [a] Auto  [Esc] Manter", targetLabel, req.CurrentLabel, whyPart))

	ch := make(chan byte, 16)
	s.interactiveMu.Lock()
	s.interactiveCh = ch
	s.interactiveMu.Unlock()
	defer func() {
		s.interactiveMu.Lock()
		s.interactiveCh = nil
		s.interactiveMu.Unlock()
		s.clearFooterBanner()
	}()

	for b := range ch {
		switch b {
		case '\r', '\n', 'y', 'Y':
			return "switch"
		case 'a', 'A':
			return "auto"
		case 0x1b, 'n', 'N', 'q', 0x03:
			return "keep"
		}
	}
	return "keep"
}

func writeAtomicJSON(filePath string, payload map[string]any) {
	_ = os.MkdirAll(filepath.Dir(filePath), 0o755)
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return
	}
	b = append(b, '\n')
	tmp := fmt.Sprintf("%s.%d.tmp", filePath, os.Getpid())
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, filePath)
	}
}

func (s *Supervisor) handleEffortSwitch(req worker.EffortSwitchRequest) {
	modName := strings.TrimSpace(req.Mod)
	if modName == "" {
		modName = "mods-core"
	}
	bypassFile := req.BypassFile
	if bypassFile == "" {
		bypassFile = worker.BypassPath(s.paths, modName, req.ConversationID)
	}

	s.waitUntilPromptReady(1200 * time.Millisecond)

	choice := "switch"
	if req.Interactive {
		choice = s.askInteractiveChoice(req)
	}

	if choice == "auto" && len(req.AutoPatch) > 0 {
		st := state.OpenModStore(s.paths, modName)
		_, _ = st.Patch(req.AutoPatch)
	}

	if choice == "keep" {
		writeAtomicJSON(bypassFile, map[string]any{
			"hash":      req.BypassHash,
			"didSwitch": false,
			"at":        time.Now().UnixMilli(),
		})
		s.submitResumePrompt(req.ResumePrompt)
		return
	}

	writeAtomicJSON(bypassFile, map[string]any{
		"hash":      req.BypassHash,
		"didSwitch": true,
		"at":        time.Now().UnixMilli(),
	})

	s.SetSuppress(true)
	s.drawFooterBanner("⚡ Ajustando effort...")
	if req.Mode == "orchestrator" {
		if ok := s.applyOrchestratorSwitch(req.Planner, req.Executor); !ok {
			logx.Log(s.paths, modName+".log", "orchestrator /model navigation timed out; falling back cleanly")
		}
	} else if req.StandaloneLevel != "" {
		s.applyStandaloneSwitch(req.StandaloneLevel)
	}
	s.SetSuppress(false)
	s.clearFooterBanner()

	s.submitResumePrompt(req.ResumePrompt)
	s.FlushBufferedInput(s.writePTY)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func Run(agyArgs []string) int {
	p := paths.Resolve()
	_, _ = config.EnsureDefault(p)

	cols, rows := 120, 40
	if c, r, err := term.GetSize(int(os.Stdout.Fd())); err == nil && c > 0 && r > 0 {
		cols, rows = c, r
	}

	sup := &Supervisor{
		paths:  p,
		screen: screen.New(cols, rows),
	}

	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := sup.screen.Read(buf); err != nil {
				return
			}
		}
	}()

	go func() { _ = catalog.Get(p, catalog.Options{BackgroundRefresh: true}) }()

	mgr := worker.NewManager(worker.Options{Paths: p, PTY: sup})
	defer mgr.Close()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = mgr.EnsureStarted(ctx)
	}()

	sockPath := fmt.Sprintf("/tmp/agy-mods-%d-%s.sock", os.Getpid(), randomHex(4))
	srv, err := ipc.StartServer(sockPath, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var envelope struct {
			Type      string         `json:"type"`
			Event     map[string]any `json:"event"`
			LSAddress string         `json:"lsAddress"`
			CSRFToken string         `json:"csrfToken"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return nil, err
		}
		switch envelope.Type {
		case "hook_dispatch":
			ctx = worker.WithMeta(ctx, worker.DispatchMeta{
				LSAddress: envelope.LSAddress,
				CSRFToken: envelope.CSRFToken,
			})
			res, err := mgr.Dispatch(ctx, envelope.Event)
			if err != nil {
				return worker.HookResult{}, nil
			}
			return res, nil
		case "get_status":
			return map[string]any{"ok": true, "status": sup.ScreenStatus()}, nil
		default:
			return map[string]any{"ok": false, "error": "unknown IPC type"}, nil
		}
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "agy-mods ipc error: %v\n", err)
		return 1
	}
	defer srv.Close()

	agyBin := strings.TrimSpace(os.Getenv("AGY_BIN"))
	if agyBin == "" {
		agyBin = "agy"
	}
	cmd := exec.Command(agyBin, agyArgs...)
	cmd.Env = append(os.Environ(),
		"AGY_MODS_SOCK="+sockPath,
		"AGY_MODS_REPO="+p.RepoRoot,
	)

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		fmt.Fprintf(os.Stderr, "agy-mods failed to launch %s: %v\n", agyBin, err)
		return 1
	}
	sup.ptmx = ptmx
	defer ptmx.Close()

	if term.IsTerminal(int(os.Stdin.Fd())) {
		if oldState, err := term.MakeRaw(int(os.Stdin.Fd())); err == nil {
			defer func() { _ = term.Restore(int(os.Stdin.Fd()), oldState) }()
		}
	}

	winchCh := make(chan os.Signal, 4)
	signal.Notify(winchCh, syscall.SIGWINCH)
	defer signal.Stop(winchCh)
	go func() {
		for range winchCh {
			if c, r, err := term.GetSize(int(os.Stdout.Fd())); err == nil && c > 0 && r > 0 {
				_ = pty.Setsize(ptmx, &pty.Winsize{Cols: uint16(c), Rows: uint16(r)})
				sup.screen.Resize(c, r)
			}
		}
	}()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		for sig := range sigCh {
			if cmd.Process != nil {
				_ = cmd.Process.Signal(sig)
			}
		}
	}()

	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		buf := make([]byte, 16384)
		for {
			n, rerr := ptmx.Read(buf)
			if n > 0 {
				sup.screen.Feed(buf[:n])
				if !sup.IsSuppressed() {
					_, _ = os.Stdout.Write(buf[:n])
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := os.Stdin.Read(buf)
			if n > 0 {
				sup.HandleUserInput(buf[:n], sup.writePTY)
			}
			if rerr != nil {
				return
			}
		}
	}()

	waitErr := cmd.Wait()
	<-outDone
	if waitErr != nil {
		if exitErr, ok := waitErr.(*exec.ExitError); ok {
			return exitErr.ExitCode()
		}
		return 1
	}
	return 0
}
