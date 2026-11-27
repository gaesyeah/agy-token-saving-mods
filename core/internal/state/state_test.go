package state

import (
	"testing"

	"github.com/local/agy-token-saving-mods/core/internal/paths"
)

func TestStorePatchAndChatStore(t *testing.T) {
	t.Setenv("AGY_MODS_HOME", t.TempDir())
	p := paths.Resolve()

	s := OpenModStore(p, "effort-optimizer")
	if _, err := s.Patch(map[string]any{"mode": "auto", "enabled": true}); err != nil {
		t.Fatal(err)
	}
	if v, ok := s.Get("mode"); !ok || v != "auto" {
		t.Fatalf("expected auto, got %v (%v)", v, ok)
	}
	if err := s.Set("mode", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get("mode"); ok {
		t.Fatal("expected mode deleted")
	}

	c := OpenChatStore(p, "effort-optimizer", "abc/123")
	if err := c.Set("frozen", true); err != nil {
		t.Fatal(err)
	}
	if v, _ := c.Get("frozen"); v != true {
		t.Fatalf("expected frozen=true, got %v", v)
	}
}
