package paths

import (
	"testing"
)

func TestResolveWithOverrides(t *testing.T) {
	t.Setenv("AGY_MODS_HOME", "/tmp/custom-home/")
	t.Setenv("AGY_MODS_REPO", "/tmp/custom-repo/")

	p := Resolve()
	if p.Home != "/tmp/custom-home" {
		t.Fatalf("unexpected Home: %q", p.Home)
	}
	if p.ModsDir != "/tmp/custom-home/.gemini/mods" {
		t.Fatalf("unexpected ModsDir: %q", p.ModsDir)
	}
	if p.LogsDir != "/tmp/custom-home/.gemini/mods-logs" {
		t.Fatalf("unexpected LogsDir: %q", p.LogsDir)
	}
	if p.StateDir != "/tmp/custom-home/.gemini/mods/state" {
		t.Fatalf("unexpected StateDir: %q", p.StateDir)
	}
	if p.RepoRoot != "/tmp/custom-repo" {
		t.Fatalf("unexpected RepoRoot: %q", p.RepoRoot)
	}
}
