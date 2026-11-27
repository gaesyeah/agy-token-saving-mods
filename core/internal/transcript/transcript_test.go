package transcript

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseAndDetectEffort(t *testing.T) {
	l1, _ := json.Marshal(map[string]any{"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "content": "<USER_REQUEST>\noi\n</USER_REQUEST>"})
	l2, _ := json.Marshal(map[string]any{"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "model": "gemini-4-neon-high", "input_tokens": 2000, "cache_read_tokens": 1000, "output_tokens": 40, "content": "Olá!"})
	l3, _ := json.Marshal(map[string]any{"step_index": 2, "source": "MODEL", "type": "PLANNER_RESPONSE", "model": "gemini-4-hydrogen-medium", "input_tokens": 2500, "cache_read_tokens": 2000, "output_tokens": 80, "content": "Feito."})
	raw := strings.Join([]string{string(l1), string(l2), string(l3), "{broken json"}, "\n")

	snap := ParseText(raw)
	if u := snap.LastUserStep(); u == nil || u.Text != "oi" {
		t.Fatalf("unexpected LastUserStep: %+v", u)
	}
	if got := snap.LastAssistantText(1200); got != "Feito." {
		t.Fatalf("unexpected LastAssistantText: %q", got)
	}
	orch := snap.DetectCurrentEffort("gemini-pro-orchestrator-neon")
	if !orch.IsOrchestrator || orch.PlannerEffort != "high" || orch.ExecutorEffort != "medium" {
		t.Fatalf("unexpected orchestrator effort: %+v", orch)
	}

	singleRaw, _ := json.Marshal(map[string]any{"step_index": 0, "source": "MODEL", "type": "PLANNER_RESPONSE", "model": "gemini-3.8-flash-low", "content": "ok"})
	sSnap := ParseText(string(singleRaw))
	sInfo := sSnap.DetectCurrentEffort("gemini-3.8-flash-low")
	if sInfo.IsOrchestrator || sInfo.Effort != "low" {
		t.Fatalf("unexpected standalone effort: %+v", sInfo)
	}
}
