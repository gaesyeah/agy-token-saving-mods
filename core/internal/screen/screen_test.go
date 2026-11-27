package screen

import "testing"

func TestParseModelPickerAndNavigation(t *testing.T) {
	realModalLines := []string{
		"Switch Model",
		"  Search:",
		"  Gemini 4 Neon",
		"> Orchestrator          (current)",
		"  Gemini 3.8 Flash",
		"▸ Planner   ◂ [Gemini 4 Neon] ▸      1 of 4    Effort    ●━━━━━━━●━━━━━━━◉───────○    high",
		"  Executor     Gemini 4 Hydrogen     1 of 2    Effort    ●━━━━━━━●━━━━━━━◉───────○    high",
		"Keyboard: ↑/↓ Navigate  ←/→ Planner  tab Next Field  enter Select  esc Go Back",
		"                                                                              auto · Orchestrator · Gemini 4 Neon · high",
	}

	st := ParseStatusFromLines(realModalLines)
	if !st.IsOrchestrator || st.PlannerLabel != "Gemini 4 Neon" || st.EffortBadge != "high" {
		t.Fatalf("unexpected status: %+v", st)
	}

	p0 := ParseModelPicker(realModalLines)
	if !p0.Found || !p0.IsSelected || p0.FocusedField != "plannerModel" || p0.PlannerEffort != "high" || p0.ExecutorEffort != "high" {
		t.Fatalf("unexpected p0: %+v", p0)
	}
	if got := NextKeyForOrchestrator(p0, OrchestratorTarget{Planner: "low", Executor: "medium"}, nil); got != "tab" {
		t.Fatalf("expected tab, got %q", got)
	}

	tab1 := append([]string(nil), realModalLines...)
	tab1[5] = "▸ Planner      Gemini 4 Neon         1 of 4    Effort  ◂ ●━━━━━━━●━━━━━━━◉───────○ ▸ [high]"
	p1 := ParseModelPicker(tab1)
	if p1.FocusedField != "plannerEffort" || p1.FocusedEffort != "high" {
		t.Fatalf("unexpected p1: %+v", p1)
	}
	if got := NextKeyForOrchestrator(p1, OrchestratorTarget{Planner: "low", Executor: "medium"}, nil); got != "left" {
		t.Fatalf("expected left, got %q", got)
	}

	// Locked field at ceiling advances immediately.
	if got := NextKeyForOrchestrator(p1, OrchestratorTarget{Planner: "xhigh", Executor: "low"}, map[string]string{"plannerEffort": "high"}); got != "tab" {
		t.Fatalf("expected tab on locked plannerEffort, got %q", got)
	}

	done := append([]string(nil), realModalLines...)
	done[5] = "  Planner      Gemini 4 Neon         1 of 4    Effort    ●━━━━━━━●━━━━━━━◉───────○    low"
	done[6] = "▸ Executor     Gemini 4 Hydrogen     1 of 2    Effort  ◂ ●━━━━━━━◉───────○───────○ ▸ [medium]"
	if got := NextKeyForOrchestrator(ParseModelPicker(done), OrchestratorTarget{Planner: "low", Executor: "medium"}, nil); got != "enter" {
		t.Fatalf("expected enter, got %q", got)
	}

	vs := New(80, 10)
	vs.Feed([]byte("auto · Orchestrator · Gemini 4 Neon · medium\r\n"))
	vst := vs.ReadStatusLine()
	if !vst.IsOrchestrator || vst.EffortBadge != "medium" {
		t.Fatalf("unexpected virtual screen status: %+v", vst)
	}

	// Regression test with real ANSI altscreen + cursor-positioned /model output fed into charmbracelet/x/vt.
	vtModal := New(120, 24)
	vtModal.Feed([]byte("\x1b[?1049h\x1b[H\x1b[2J" +
		"\x1b[2;1HSwitch Model\r\n" +
		"\x1b[4;1H  Gemini 4 Neon\r\n" +
		"\x1b[5;1H\x1b[1m> Orchestrator\x1b[m          (current)\r\n" +
		"\x1b[6;1H▸ Planner   ◂ [Gemini 4 Neon] ▸      1 of 4    Effort    ●━━━━━━━●━━━━━━━◉───────○    high\r\n" +
		"\x1b[7;1H  Executor     Gemini 4 Hydrogen     1 of 2    Effort    ●━━━━━━━●━━━━━━━◉───────○    high\r\n" +
		"\x1b[24;80Hauto · Orchestrator · Gemini 4 Neon · high"))
	vtParsed := ParseModelPicker(vtModal.Lines())
	if !vtParsed.Found || !vtParsed.IsSelected || vtParsed.FocusedField != "plannerModel" || vtParsed.PlannerEffort != "high" {
		t.Fatalf("vt altscreen regression failed: %+v\nlines=%q", vtParsed, vtModal.Lines())
	}
}
