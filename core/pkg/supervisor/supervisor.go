package supervisor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/local/agy-token-saving-mods/core/pkg/config"
	"github.com/local/agy-token-saving-mods/core/pkg/ipc"
	"github.com/local/agy-token-saving-mods/core/pkg/logx"
	"github.com/local/agy-token-saving-mods/core/pkg/paths"
	"github.com/local/agy-token-saving-mods/core/pkg/screen"
	"github.com/local/agy-token-saving-mods/core/pkg/worker"
	"golang.org/x/term"
)

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}

// PTYSupervisor owns the live agy child PTY, virtual screen, input buffering, and footer overlays.
type PTYSupervisor struct {
	paths  paths.Paths
	cfg    *config.Service
	logger logx.Logger
	screen *screen.VirtualTerminal
	banner *FooterBanner
	ptmx   *os.File
	ptyMu  sync.Mutex

	leaseMu     sync.Mutex
	activeLease string
	leaseOwner  string
	buffering   bool
	inputBuf    []byte

	interactiveMu sync.Mutex
	interactiveCh chan byte
}

func NewPTYSupervisor(p paths.Paths, cfg *config.Service, logger logx.Logger, out io.Writer, cols, rows int) *PTYSupervisor {
	termScreen := screen.NewVirtualTerminal(cols, rows)
	sup := &PTYSupervisor{
		paths:  p,
		cfg:    cfg,
		logger: logger,
		screen: termScreen,
	}
	sup.banner = NewFooterBanner(out, sup.screen.Size)
	return sup
}

func NewForTest(p paths.Paths, cols, rows int) *PTYSupervisor {
	return NewPTYSupervisor(p, config.NewService(p), logx.NewStructuredLogger(p, "info", 0, 0), io.Discard, cols, rows)
}

func (s *PTYSupervisor) IsAvailable() bool { return true }

func (s *PTYSupervisor) Notify(tone, text string, durationMs int) {
	var d time.Duration
	if durationMs > 0 {
		d = time.Duration(durationMs) * time.Millisecond
	}
	s.banner.Notify(ParseTone(tone), text, d)
}

func (s *PTYSupervisor) ReadScreen(knownLevels []string) screen.Snapshot {
	return s.screen.Snapshot(knownLevels)
}

func (s *PTYSupervisor) Acquire(owner string) (string, bool) {
	s.leaseMu.Lock()
	defer s.leaseMu.Unlock()
	if s.activeLease != "" {
		return "", false
	}
	leaseID := randomHex(8)
	s.activeLease = leaseID
	s.leaseOwner = owner
	return leaseID, true
}

func (s *PTYSupervisor) takeBufferedLocked() []byte {
	buf := s.inputBuf
	s.inputBuf = nil
	return buf
}

func (s *PTYSupervisor) Release(leaseID string) {
	s.leaseMu.Lock()
	if s.activeLease != leaseID {
		s.leaseMu.Unlock()
		return
	}
	buf := s.takeBufferedLocked()
	s.buffering = false
	s.activeLease = ""
	s.leaseOwner = ""
	s.leaseMu.Unlock()

	s.banner.Clear()
	if len(buf) > 0 {
		s.writePTY(string(buf))
	}
}

func (s *PTYSupervisor) SetInputBuffering(leaseID string, enabled bool) error {
	s.leaseMu.Lock()
	if s.activeLease != leaseID {
		s.leaseMu.Unlock()
		return errors.New("invalid or expired PTY lease")
	}
	s.buffering = enabled
	var buf []byte
	if !enabled {
		buf = s.takeBufferedLocked()
	}
	s.leaseMu.Unlock()

	if len(buf) > 0 {
		s.writePTY(string(buf))
	}
	return nil
}

func (s *PTYSupervisor) IsBuffering() bool {
	s.leaseMu.Lock()
	defer s.leaseMu.Unlock()
	return s.buffering
}

func (s *PTYSupervisor) SendKeys(leaseID, data string) error {
	s.leaseMu.Lock()
	ok := s.activeLease == leaseID
	s.leaseMu.Unlock()
	if !ok {
		return errors.New("invalid or expired PTY lease")
	}
	s.writePTY(data)
	return nil
}

func (s *PTYSupervisor) WaitReady(ctx context.Context, leaseID string, timeoutMs int) bool {
	s.leaseMu.Lock()
	ok := s.activeLease == leaseID
	s.leaseMu.Unlock()
	if !ok {
		return false
	}
	if timeoutMs <= 0 {
		timeoutMs = 1200
	}
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	var lastSnap string
	stableCount := 0
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for {
		lines := s.screen.Lines()
		start := len(lines) - 6
		if start < 0 {
			start = 0
		}
		snap := strings.Join(lines[start:], "\n")
		if snap == lastSnap && !strings.Contains(strings.ToLower(snap), "esc to interrupt") {
			stableCount++
			if stableCount >= 2 {
				return true
			}
		} else {
			lastSnap = snap
			stableCount = 0
		}
		if !time.Now().Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}

func (s *PTYSupervisor) WaitForScreen(ctx context.Context, leaseID string, contains []string, timeoutMs int) (screen.Snapshot, bool) {
	s.leaseMu.Lock()
	ok := s.activeLease == leaseID
	s.leaseMu.Unlock()
	if !ok {
		return screen.Snapshot{}, false
	}
	if timeoutMs <= 0 {
		timeoutMs = 1500
	}
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	for {
		snap := s.screen.Snapshot(s.cfg.Load().EffortOrder)
		joined := strings.ToLower(strings.Join(snap.Lines, "\n"))
		matched := len(contains) > 0
		for _, sub := range contains {
			if !strings.Contains(joined, strings.ToLower(sub)) {
				matched = false
				break
			}
		}
		if matched {
			return snap, true
		}
		if !time.Now().Before(deadline) {
			return snap, false
		}
		select {
		case <-ctx.Done():
			return snap, false
		case <-ticker.C:
		}
	}
}

func normalizeKeyByte(b byte) string {
	switch b {
	case '\r', '\n':
		return "enter"
	case 0x1b:
		return "esc"
	case 0x03:
		return "ctrl-c"
	default:
		if b >= 0x20 && b <= 0x7e {
			return strings.ToLower(string([]byte{b}))
		}
		return ""
	}
}

func (s *PTYSupervisor) PromptBar(ctx context.Context, leaseID, text string, acceptKeys []string) (string, bool) {
	s.leaseMu.Lock()
	ok := s.activeLease == leaseID
	s.leaseMu.Unlock()
	if !ok {
		return "", false
	}

	accept := map[string]bool{}
	for _, k := range acceptKeys {
		k = strings.ToLower(strings.TrimSpace(k))
		if k != "" {
			accept[k] = true
		}
	}

	ch := make(chan byte, 16)
	s.interactiveMu.Lock()
	s.interactiveCh = ch
	s.interactiveMu.Unlock()
	s.banner.Draw(text)

	defer func() {
		s.interactiveMu.Lock()
		s.interactiveCh = nil
		s.interactiveMu.Unlock()
		s.banner.Clear()
	}()

	for {
		select {
		case <-ctx.Done():
			return "", false
		case b, open := <-ch:
			if !open {
				return "", false
			}
			keyName := normalizeKeyByte(b)
			if keyName == "" {
				continue
			}
			if len(accept) == 0 || accept[keyName] || keyName == "esc" || keyName == "ctrl-c" {
				return keyName, true
			}
		}
	}
}

func (s *PTYSupervisor) writePTY(data string) {
	s.ptyMu.Lock()
	defer s.ptyMu.Unlock()
	if s.ptmx != nil {
		_, _ = io.WriteString(s.ptmx, data)
	}
}

// HandleUserInput routes keystrokes to an active PromptBar, buffers them during PTY automation, or passes through.
func (s *PTYSupervisor) HandleUserInput(chunk []byte, writeFn func(string)) {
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

	s.leaseMu.Lock()
	if s.buffering {
		aborted := false
		for _, b := range chunk {
			if b == 0x1b || b == 0x03 {
				aborted = true
				break
			}
		}
		if aborted {
			s.buffering = false
			s.inputBuf = nil
			s.leaseMu.Unlock()
			s.banner.Clear()
			if writeFn != nil {
				writeFn(string(chunk))
			}
			return
		}
		s.inputBuf = append(s.inputBuf, chunk...)
		s.leaseMu.Unlock()
		return
	}
	s.leaseMu.Unlock()

	if writeFn != nil {
		writeFn(string(chunk))
	}
}

func (s *PTYSupervisor) FlushBufferedInput(writeFn func(string)) {
	s.leaseMu.Lock()
	buf := s.inputBuf
	s.inputBuf = nil
	s.leaseMu.Unlock()
	if len(buf) > 0 && writeFn != nil {
		writeFn(string(buf))
	}
}

func (s *PTYSupervisor) FeedVT(p []byte) {
	s.screen.Feed(p)
}

func (s *PTYSupervisor) Banner() *FooterBanner {
	return s.banner
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Run launches agy inside the Go PTY supervisor with IPC server and persistent TypeScript worker host.
func Run(p paths.Paths, cfgSvc *config.Service, logger logx.Logger, newWorkerFn func(pty worker.PTYBridge) *worker.Manager, warmCatalogFn func(), agyArgs []string) int {
	cols, rows := 120, 40
	if c, r, err := term.GetSize(int(os.Stdout.Fd())); err == nil && c > 0 && r > 0 {
		cols, rows = c, r
	}

	syncOut := &syncWriter{w: os.Stdout}
	sup := NewPTYSupervisor(p, cfgSvc, logger, syncOut, cols, rows)

	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := sup.screen.Read(buf); err != nil {
				return
			}
		}
	}()

	if warmCatalogFn != nil {
		go warmCatalogFn()
	}

	mgr := newWorkerFn(sup)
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
				return worker.SafeHookResult(envelope.Event, worker.HookResult{}), nil
			}
			return worker.SafeHookResult(envelope.Event, res), nil
		case "get_status":
			return map[string]any{"ok": true, "status": sup.ReadScreen(cfgSvc.Load().EffortOrder).Status}, nil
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
	sup.banner.SetOnClear(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Signal(syscall.SIGWINCH)
		}
	})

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
				sup.banner.OnResize(120 * time.Millisecond)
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

	// Always pass PTY stdout through cleanly to keep agy's inline TUI cursor synchronized.
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		buf := make([]byte, 16384)
		for {
			n, rerr := ptmx.Read(buf)
			if n > 0 {
				sup.screen.Feed(buf[:n])
				_, _ = syncOut.Write(buf[:n])
				if sup.banner.IsActive() {
					sup.banner.RepaintAfter(60 * time.Millisecond)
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
