package supervisor

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/mattn/go-runewidth"
)

type Tone string

const (
	ToneWarn    Tone = "warn"
	ToneInfo    Tone = "info"
	ToneFreeze  Tone = "freeze"
	ToneSuccess Tone = "success"
	ToneError   Tone = "error"
)

func ParseTone(raw string) Tone {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "info":
		return ToneInfo
	case "freeze":
		return ToneFreeze
	case "success":
		return ToneSuccess
	case "error":
		return ToneError
	default:
		return ToneWarn
	}
}

func themeANSI(tone Tone) string {
	switch tone {
	case ToneFreeze:
		return "\x1b[48;5;24m\x1b[38;5;159m"
	case ToneInfo:
		return "\x1b[48;5;25m\x1b[38;5;195m"
	case ToneSuccess:
		return "\x1b[48;5;22m\x1b[38;5;157m"
	case ToneError:
		return "\x1b[48;5;52m\x1b[38;5;210m"
	default:
		return "\x1b[48;5;236m\x1b[38;5;214m"
	}
}

// FooterBanner renders a single-line, themed, display-width-safe overlay bar at the bottom terminal row.
type FooterBanner struct {
	out    io.Writer
	sizeFn func() (int, int)

	mu             sync.Mutex
	active         bool
	text           string
	tone           Tone
	clearGen       uint64
	redrawTimer    *time.Timer
	autoClearTimer *time.Timer
	onClear        func()
}

func NewFooterBanner(out io.Writer, sizeFn func() (int, int)) *FooterBanner {
	return &FooterBanner{out: out, sizeFn: sizeFn, tone: ToneWarn}
}

func (b *FooterBanner) SetOnClear(fn func()) {
	b.mu.Lock()
	b.onClear = fn
	b.mu.Unlock()
}

// TruncateDisplayWidth bounds text cleanly within maxCells terminal columns using Unicode cell widths.
func TruncateDisplayWidth(text string, maxCells int) string {
	if maxCells <= 0 {
		return ""
	}
	if runewidth.StringWidth(text) <= maxCells {
		return text
	}
	if maxCells <= 1 {
		return runewidth.Truncate(text, maxCells, "")
	}
	return runewidth.Truncate(text, maxCells, "…")
}

func (b *FooterBanner) stopTimersLocked() {
	if b.redrawTimer != nil {
		b.redrawTimer.Stop()
		b.redrawTimer = nil
	}
	if b.autoClearTimer != nil {
		b.autoClearTimer.Stop()
		b.autoClearTimer = nil
	}
}

func (b *FooterBanner) Draw(text string) {
	b.DrawTone(ToneWarn, text)
}

func (b *FooterBanner) DrawTone(tone Tone, text string) {
	b.mu.Lock()
	b.stopTimersLocked()
	b.clearGen++
	b.active = true
	b.tone = ParseTone(string(tone))
	b.text = text
	b.drawLocked(b.tone, text)
	b.mu.Unlock()
}

// Notify shows a non-blocking themed bottom banner, optionally clearing automatically after duration.
func (b *FooterBanner) Notify(tone Tone, text string, duration time.Duration) {
	b.mu.Lock()
	b.stopTimersLocked()
	b.clearGen++
	gen := b.clearGen
	b.active = true
	b.tone = ParseTone(string(tone))
	b.text = text
	b.drawLocked(b.tone, text)
	if duration > 0 {
		b.autoClearTimer = time.AfterFunc(duration, func() {
			b.mu.Lock()
			if !b.active || b.clearGen != gen {
				b.mu.Unlock()
				return
			}
			b.clearLocked()
			out := b.out
			rows := b.rowsLocked()
			cb := b.onClear
			b.mu.Unlock()
			if out != nil {
				_, _ = fmt.Fprintf(out, "\x1b7\x1b[%d;1H\x1b[2K\x1b8", rows)
			}
			if cb != nil {
				cb()
			}
		})
	}
	b.mu.Unlock()
}

func (b *FooterBanner) rowsLocked() int {
	_, rows := b.sizeFn()
	if rows <= 0 {
		return 24
	}
	return rows
}

func (b *FooterBanner) drawLocked(tone Tone, text string) {
	if b.out == nil {
		return
	}
	cols, rows := b.sizeFn()
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	bounded := TruncateDisplayWidth(text, cols-2)
	_, _ = fmt.Fprintf(b.out, "\x1b7\x1b[?7l\x1b[%d;1H\x1b[2K%s %s \x1b[0m\x1b[?7h\x1b8", rows, themeANSI(tone), bounded)
}

func (b *FooterBanner) clearLocked() {
	b.stopTimersLocked()
	b.clearGen++
	b.active = false
	b.text = ""
}

func (b *FooterBanner) Clear() {
	b.mu.Lock()
	wasActive := b.active
	b.clearLocked()
	out := b.out
	rows := b.rowsLocked()
	cb := b.onClear
	b.mu.Unlock()
	if out != nil {
		_, _ = fmt.Fprintf(out, "\x1b7\x1b[%d;1H\x1b[2K\x1b8", rows)
	}
	if wasActive && cb != nil {
		cb()
	}
}

func (b *FooterBanner) IsActive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.active
}

// RepaintAfter redraws an active banner after a short settle delay (or immediately when debounce <= 0).
func (b *FooterBanner) RepaintAfter(debounce time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.active {
		return
	}
	if b.redrawTimer != nil {
		b.redrawTimer.Stop()
		b.redrawTimer = nil
	}
	if debounce <= 0 {
		b.drawLocked(b.tone, b.text)
		return
	}
	b.redrawTimer = time.AfterFunc(debounce, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.active {
			b.drawLocked(b.tone, b.text)
		}
	})
}

// OnResize redraws an active banner after terminal resize, preserving tone and width truncation.
func (b *FooterBanner) OnResize(debounce time.Duration) {
	b.RepaintAfter(debounce)
}
