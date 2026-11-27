package switches

import (
	"testing"

	"github.com/local/agy-token-saving-mods/core/internal/paths"
)

func TestReadWriteAndFlags(t *testing.T) {
	t.Setenv("AGY_MODS_HOME", t.TempDir())
	p := paths.Resolve()

	sw, err := Read(p)
	if err != nil || len(sw) != 0 {
		t.Fatalf("expected empty switches, got %v err=%v", sw, err)
	}

	if err := Write(p, map[string]any{
		"effort-optimizer":        false,
		"effort-optimizer:hidden": true,
		"extra":                   1,
	}); err != nil {
		t.Fatal(err)
	}

	sw, err = Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if !IsOff(sw, "effort-optimizer") || !IsHidden(sw, "effort-optimizer") {
		t.Fatalf("expected off+hidden, got %v", sw)
	}

	if err := Write(p, map[string]any{"effort-optimizer": nil}); err != nil {
		t.Fatal(err)
	}
	sw, _ = Read(p)
	if IsOff(sw, "effort-optimizer") {
		t.Fatalf("expected effort-optimizer removed, got %v", sw)
	}
	if sw["extra"] != float64(1) {
		t.Fatalf("expected extra preserved, got %v", sw["extra"])
	}
}
