package screen

import (
	"bytes"
	"regexp"
	"strings"
	"sync"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

var (
	orchRowRe      = regexp.MustCompile(`(?i)\bOrchestrator\b`)
	orchParenRe    = regexp.MustCompile(`(?i)Orchestrator\s*\(([^)]+)\)`)
	variantBadgeRe = regexp.MustCompile(`(?i)\bEffort[:\s]+([a-zA-Z]+)\b`)
	nonAlphaRe     = regexp.MustCompile(`[^a-z]`)
)

type Status struct {
	RawLines       []string `json:"rawLines"`
	ModelLabel     string   `json:"modelLabel"`
	IsOrchestrator bool     `json:"isOrchestrator"`
	PlannerLabel   string   `json:"plannerLabel,omitempty"`
	VariantBadge   string   `json:"variantBadge,omitempty"`
	Stale          bool     `json:"stale,omitempty"`
}

type Snapshot struct {
	Lines  []string `json:"lines"`
	Cols   int      `json:"cols"`
	Rows   int      `json:"rows"`
	Status Status   `json:"status"`
}

// VirtualTerminal wraps vt.SafeEmulator and tracks live dimensions plus the last valid status bar.
type VirtualTerminal struct {
	emu             *vt.SafeEmulator
	mu              sync.Mutex
	cols            int
	rows            int
	lastValidStatus *Status
}

func NewVirtualTerminal(cols, rows int) *VirtualTerminal {
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 40
	}
	return &VirtualTerminal{
		emu:  vt.NewSafeEmulator(cols, rows),
		cols: cols,
		rows: rows,
	}
}

func (v *VirtualTerminal) Feed(p []byte) {
	if len(p) == 0 {
		return
	}
	_, _ = v.emu.Write(p)
	if bytes.Contains(p, []byte("·")) || bytes.Contains(p, []byte("Orchestrator")) {
		v.ReadStatus(nil)
	}
}

func (v *VirtualTerminal) Resize(cols, rows int) {
	if cols > 0 && rows > 0 {
		v.mu.Lock()
		v.cols = cols
		v.rows = rows
		v.mu.Unlock()
		v.emu.Resize(cols, rows)
	}
}

func (v *VirtualTerminal) Size() (int, int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.cols, v.rows
}

func (v *VirtualTerminal) Read(p []byte) (int, error) {
	return v.emu.Read(p)
}

func (v *VirtualTerminal) Lines() []string {
	raw := ansi.Strip(v.emu.Render())
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	return lines
}

func normalizeVariantToken(tok string, knownLevels []string) string {
	t := nonAlphaRe.ReplaceAllString(strings.ToLower(tok), "")
	if t == "" {
		return ""
	}
	if t == "extrahigh" || t == "xhigh" {
		t = "xhigh"
	}
	if len(knownLevels) == 0 {
		if len(t) >= 3 && len(t) <= 8 {
			return t
		}
		return ""
	}
	for _, k := range knownLevels {
		nk := nonAlphaRe.ReplaceAllString(strings.ToLower(k), "")
		if nk == "extrahigh" {
			nk = "xhigh"
		}
		if t == nk {
			return nk
		}
	}
	return ""
}

func stripStatusBarPrefix(seg string) string {
	low := strings.ToLower(seg)
	for _, marker := range []string{"for shortcuts", "esc to cancel", "esc to interrupt"} {
		if strings.Contains(low, marker) {
			if idx := strings.LastIndex(seg, "  "); idx >= 0 {
				return strings.TrimSpace(seg[idx:])
			}
		}
	}
	return seg
}

// ParseStatusFromLines extracts generic model/orchestrator/variant info structurally from bottom screen lines.
func ParseStatusFromLines(lines []string, knownLevels []string) Status {
	var clean []string
	for _, l := range lines {
		t := strings.TrimRight(l, " \t\r")
		if t != "" {
			clean = append(clean, t)
		}
	}
	// Keep 16 non-empty lines so inline surveys/prompts above the bar don't hide the footer status.
	start := len(clean) - 16
	if start < 0 {
		start = 0
	}
	tail := clean[start:]
	joined := strings.Join(tail, "\n")

	st := Status{RawLines: tail}
	for i := len(tail) - 1; i >= 0; i-- {
		line := strings.TrimSpace(tail[i])
		if strings.Contains(line, "·") && !strings.HasPrefix(line, "Keyboard:") {
			parts := strings.Split(line, "·")
			for j := range parts {
				parts[j] = strings.TrimSpace(parts[j])
			}
			if len(parts) > 0 {
				parts[0] = stripStatusBarPrefix(parts[0])
			}

			orchSegIdx := -1
			for j, p := range parts {
				if strings.EqualFold(p, "Orchestrator") {
					orchSegIdx = j
					break
				}
			}
			if orchSegIdx >= 0 {
				st.IsOrchestrator = true
				st.ModelLabel = line
				if orchSegIdx+1 < len(parts) && normalizeVariantToken(parts[orchSegIdx+1], knownLevels) == "" {
					st.PlannerLabel = parts[orchSegIdx+1]
				}
				if badge := normalizeVariantToken(parts[len(parts)-1], knownLevels); badge != "" {
					st.VariantBadge = badge
				}
				break
			}

			if len(parts) >= 2 {
				if badge := normalizeVariantToken(parts[len(parts)-1], knownLevels); badge != "" {
					st.VariantBadge = badge
					st.ModelLabel = parts[len(parts)-2]
					break
				}
			}
		}

		if orchRowRe.MatchString(line) && !strings.HasPrefix(line, "Keyboard:") {
			st.IsOrchestrator = true
			st.ModelLabel = line
			if pm := orchParenRe.FindStringSubmatch(line); len(pm) > 1 {
				st.PlannerLabel = strings.TrimSpace(pm[1])
			}
			break
		}
	}

	if st.VariantBadge == "" {
		if em := variantBadgeRe.FindStringSubmatch(joined); len(em) > 1 {
			if badge := normalizeVariantToken(em[1], knownLevels); badge != "" {
				st.VariantBadge = badge
			}
		}
	}
	return st
}

// ReadStatus parses current lines and falls back to the cached status if the viewport temporarily scrolled off.
func (v *VirtualTerminal) ReadStatus(knownLevels []string) Status {
	lines := v.Lines()
	st := ParseStatusFromLines(lines, knownLevels)

	v.mu.Lock()
	defer v.mu.Unlock()
	if st.IsOrchestrator || st.ModelLabel != "" {
		cp := st
		cp.RawLines = append([]string(nil), st.RawLines...)
		v.lastValidStatus = &cp
		return st
	}
	if v.lastValidStatus != nil {
		cached := *v.lastValidStatus
		cached.RawLines = st.RawLines
		cached.Stale = true
		return cached
	}
	return st
}

func (v *VirtualTerminal) Snapshot(knownLevels []string) Snapshot {
	cols, rows := v.Size()
	lines := v.Lines()
	st := v.ReadStatus(knownLevels)
	return Snapshot{
		Lines:  lines,
		Cols:   cols,
		Rows:   rows,
		Status: st,
	}
}
