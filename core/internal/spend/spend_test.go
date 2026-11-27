package spend

import (
	"testing"

	"github.com/local/agy-token-saving-mods/core/internal/paths"
)

func TestSpendRecordAndSummary(t *testing.T) {
	t.Setenv("AGY_MODS_HOME", t.TempDir())
	p := paths.Resolve()

	Record(p, "effort-optimizer", "gemini-3.8-flash-low", Usage{
		InputTokens:     1000,
		OutputTokens:    50,
		CacheReadTokens: 500,
	})
	sum := Summary(p)
	if len(sum.Today) != 1 || sum.Today[0].Calls != 1 || sum.Today[0].In != 1000 {
		t.Fatalf("unexpected summary: %+v", sum)
	}
	if sum.Today[0].Model != "Gemini Flash" {
		t.Fatalf("expected Gemini Flash, got %q", sum.Today[0].Model)
	}
}
