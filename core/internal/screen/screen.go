package screen

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

var (
	effortWordRe    = regexp.MustCompile(`(?i)\b(low|medium|high|xhigh|max)\b`)
	bracketEffortRe = regexp.MustCompile(`(?i)\[(low|medium|high|xhigh|max)\]`)
	orchStatusRe    = regexp.MustCompile(`(?i)\bOrchestrator\s*·\s*([^·\n]+?)(?:\s*·\s*(low|medium|high|xhigh|max))?\s*$`)
	orchParenRe     = regexp.MustCompile(`(?i)Orchestrator\s*\(([^)]+)\)`)
	standaloneRe    = regexp.MustCompile(`(?i)(Gemini\s+[\d.]+\s+\w+|Claude\s+\w+\s+[\d.]+|GPT-OSS\s+\S+)(?:\s*(?:\(|·\s*)(Low|Medium|High|XHigh|Max)\)?)?`)
	effortBadgeRe   = regexp.MustCompile(`(?i)Effort[:\s]+(Low|Medium|High|XHigh|Max)`)
	switchModalRe   = regexp.MustCompile(`(?i)^\s*Switch Model\b`)
	orchRowRe       = regexp.MustCompile(`(?i)\bOrchestrator\b`)
	orchDotPrefixRe = regexp.MustCompile(`(?i)·\s*Orchestrator\b`)
	plannerLineRe   = regexp.MustCompile(`(?i)^\s*[▸>]?\s*Planner\b`)
	executorLineRe  = regexp.MustCompile(`(?i)^\s*[▸>]?\s*Executor\b`)
	plannerFocusRe  = regexp.MustCompile(`(?i)^\s*▸\s*Planner\b`)
	executorFocusRe = regexp.MustCompile(`(?i)^\s*▸\s*Executor\b`)
	selectedRowRe   = regexp.MustCompile(`^\s*[>▸►›❯*]`)
	afterEffortRe   = regexp.MustCompile(`(?i)\bEffort\b(.*)$`)
)

var levelOrder = []string{"low", "medium", "high", "xhigh", "max"}

type Status struct {
	RawLines       []string `json:"rawLines"`
	ModelLabel     string   `json:"modelLabel"`
	IsOrchestrator bool     `json:"isOrchestrator"`
	PlannerLabel   string   `json:"plannerLabel,omitempty"`
	EffortBadge    string   `json:"effortBadge,omitempty"`
}

type ModelPickerState struct {
	Found          bool
	OrchIdx        int
	IsSelected     bool
	FocusedField   string
	FocusedEffort  string
	PlannerEffort  string
	ExecutorEffort string
	Block          string
}

type OrchestratorTarget struct {
	Planner  string
	Executor string
}

type VirtualScreen struct {
	emu *vt.SafeEmulator
}

func New(cols, rows int) *VirtualScreen {
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 40
	}
	return &VirtualScreen{
		emu: vt.NewSafeEmulator(cols, rows),
	}
}

func (v *VirtualScreen) Feed(p []byte) {
	if len(p) == 0 {
		return
	}
	_, _ = v.emu.Write(p)
}

func (v *VirtualScreen) Resize(cols, rows int) {
	if cols > 0 && rows > 0 {
		v.emu.Resize(cols, rows)
	}
}

func (v *VirtualScreen) Read(p []byte) (int, error) {
	return v.emu.Read(p)
}

func (v *VirtualScreen) Lines() []string {
	raw := ansi.Strip(v.emu.Render())
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	return lines
}

func (v *VirtualScreen) ReadStatusLine() Status {
	return ParseStatusFromLines(v.Lines())
}

func ParseStatusFromLines(lines []string) Status {
	var clean []string
	for _, l := range lines {
		t := strings.TrimRight(l, " \t\r")
		if t != "" {
			clean = append(clean, t)
		}
	}
	start := len(clean) - 8
	if start < 0 {
		start = 0
	}
	tail := clean[start:]
	joined := strings.Join(tail, "\n")

	st := Status{RawLines: tail}
	for i := len(tail) - 1; i >= 0; i-- {
		line := tail[i]
		if m := orchStatusRe.FindStringSubmatch(line); len(m) > 0 {
			st.IsOrchestrator = true
			st.ModelLabel = strings.TrimSpace(line)
			st.PlannerLabel = strings.TrimSpace(m[1])
			if m[2] != "" {
				st.EffortBadge = strings.ToLower(m[2])
			}
			break
		}
		if orchRowRe.MatchString(line) {
			st.IsOrchestrator = true
			st.ModelLabel = strings.TrimSpace(line)
			if pm := orchParenRe.FindStringSubmatch(line); len(pm) > 1 {
				st.PlannerLabel = strings.TrimSpace(pm[1])
			}
			break
		}
		if mm := standaloneRe.FindStringSubmatch(line); len(mm) > 0 {
			st.ModelLabel = strings.TrimSpace(mm[0])
			if mm[2] != "" {
				st.EffortBadge = strings.ToLower(mm[2])
			}
			break
		}
	}

	if st.EffortBadge == "" {
		if em := effortBadgeRe.FindStringSubmatch(joined); len(em) > 1 {
			st.EffortBadge = strings.ToLower(em[1])
		}
	}
	return st
}

func extractRoleEffort(line string) string {
	if line == "" {
		return ""
	}
	seg := line
	if m := afterEffortRe.FindStringSubmatch(line); len(m) > 1 {
		seg = m[1]
	}
	if br := bracketEffortRe.FindStringSubmatch(seg); len(br) > 1 {
		return strings.ToLower(br[1])
	}
	if tr := effortWordRe.FindStringSubmatch(seg); len(tr) > 1 {
		return strings.ToLower(tr[1])
	}
	return ""
}

func ParseModelPicker(lines []string) ModelPickerState {
	rows := make([]string, len(lines))
	modalStart := -1
	for i, l := range lines {
		rows[i] = strings.TrimRight(l, " \t\r")
		if modalStart < 0 && switchModalRe.MatchString(rows[i]) {
			modalStart = i
		}
	}
	if modalStart < 0 {
		return ModelPickerState{Found: false}
	}

	orchIdx := -1
	for i := modalStart; i < len(rows); i++ {
		if orchRowRe.MatchString(rows[i]) && !orchDotPrefixRe.MatchString(rows[i]) {
			orchIdx = i
			break
		}
	}
	if orchIdx < 0 {
		return ModelPickerState{Found: false}
	}

	end := orchIdx + 10
	if end > len(rows) {
		end = len(rows)
	}
	windowRows := rows[orchIdx:end]
	orchLine := rows[orchIdx]

	var plannerLine, executorLine string
	for _, r := range windowRows {
		if plannerLine == "" && plannerLineRe.MatchString(r) {
			plannerLine = r
		}
		if executorLine == "" && executorLineRe.MatchString(r) {
			executorLine = r
		}
	}

	isSelected := selectedRowRe.MatchString(orchLine) || (plannerLine != "" && executorLine != "")
	focusedField := "unknown"
	focusedEffort := ""

	if plannerFocusRe.MatchString(plannerLine) {
		if br := bracketEffortRe.FindStringSubmatch(plannerLine); len(br) > 1 {
			focusedField = "plannerEffort"
			focusedEffort = strings.ToLower(br[1])
		} else {
			focusedField = "plannerModel"
		}
	} else if executorFocusRe.MatchString(executorLine) {
		if br := bracketEffortRe.FindStringSubmatch(executorLine); len(br) > 1 {
			focusedField = "executorEffort"
			focusedEffort = strings.ToLower(br[1])
		} else {
			focusedField = "executorModel"
		}
	}

	return ModelPickerState{
		Found:          true,
		OrchIdx:        orchIdx,
		IsSelected:     isSelected,
		FocusedField:   focusedField,
		FocusedEffort:  focusedEffort,
		PlannerEffort:  extractRoleEffort(plannerLine),
		ExecutorEffort: extractRoleEffort(executorLine),
		Block:          strings.Join(windowRows, "\n"),
	}
}

func levelIdx(lvl string) int {
	for i, l := range levelOrder {
		if l == lvl {
			return i
		}
	}
	return -1
}

// NextKeyForOrchestrator chooses the next key to reach target Planner/Executor efforts,
// respecting lockedFields when a slider hits its model ceiling/floor.
func NextKeyForOrchestrator(parsed ModelPickerState, target OrchestratorTarget, lockedFields map[string]string) string {
	if !parsed.Found {
		return "wait"
	}
	if !parsed.IsSelected {
		return "down"
	}

	plannerOK := target.Planner == "" ||
		parsed.PlannerEffort == target.Planner ||
		(lockedFields["plannerEffort"] != "" && lockedFields["plannerEffort"] == parsed.PlannerEffort)
	executorOK := target.Executor == "" ||
		parsed.ExecutorEffort == target.Executor ||
		(lockedFields["executorEffort"] != "" && lockedFields["executorEffort"] == parsed.ExecutorEffort)

	if plannerOK && executorOK {
		return "enter"
	}

	if parsed.FocusedField == "plannerEffort" && target.Planner != "" && !plannerOK {
		curIdx := levelIdx(parsed.FocusedEffort)
		dstIdx := levelIdx(target.Planner)
		if curIdx >= 0 && dstIdx >= 0 && curIdx != dstIdx {
			if dstIdx > curIdx {
				return "right"
			}
			return "left"
		}
		return "tab"
	}

	if parsed.FocusedField == "executorEffort" && target.Executor != "" && !executorOK {
		curIdx := levelIdx(parsed.FocusedEffort)
		dstIdx := levelIdx(target.Executor)
		if curIdx >= 0 && dstIdx >= 0 && curIdx != dstIdx {
			if dstIdx > curIdx {
				return "right"
			}
			return "left"
		}
		return "tab"
	}

	return "tab"
}
