package logx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/local/agy-token-saving-mods/core/internal/paths"
)

func TestLogRotation(t *testing.T) {
	t.Setenv("AGY_MODS_HOME", t.TempDir())
	p := paths.Resolve()

	big := filepath.Join(p.LogsDir, "big.log")
	if err := os.MkdirAll(p.LogsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := "2026-11-26T00:00:00Z " + strings.Repeat("x", 180) + "\n"
	if err := os.WriteFile(big, []byte(strings.Repeat(line, 10500)), 0o644); err != nil {
		t.Fatal(err)
	}

	Log(p, "big.log", "after-rotation")
	st, err := os.Stat(big)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() >= 1_200_000 {
		t.Fatalf("expected rotated log < 1.2MB, got %d", st.Size())
	}
	raw, _ := os.ReadFile(big)
	if !strings.Contains(string(raw), "after-rotation") {
		t.Fatal("missing appended line after rotation")
	}
}
