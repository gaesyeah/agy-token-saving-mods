package paths

import (
	"os"
	"path/filepath"
	"strings"
)

// Paths holds standard directories for Antigravity CLI and mods-core.
type Paths struct {
	Home      string `json:"home"`
	GeminiDir string `json:"geminiDir"`
	AgyDir    string `json:"agyDir"`
	ConfigDir string `json:"configDir"`
	ModsDir   string `json:"modsDir"`
	LogsDir   string `json:"logsDir"`
	StateDir  string `json:"stateDir"`
	RepoRoot  string `json:"repoRoot"`
}

// Resolve computes runtime directories, honoring AGY_MODS_HOME and AGY_MODS_REPO overrides.
func Resolve() Paths {
	home := strings.TrimSpace(os.Getenv("AGY_MODS_HOME"))
	if home == "" {
		h, err := os.UserHomeDir()
		if err == nil {
			home = h
		}
	}
	home = strings.TrimRight(filepath.ToSlash(home), "/")
	geminiDir := home + "/.gemini"

	repoRoot := strings.TrimSpace(os.Getenv("AGY_MODS_REPO"))
	if repoRoot == "" {
		if exe, err := os.Executable(); err == nil {
			if resolved, err := filepath.EvalSymlinks(exe); err == nil {
				exe = resolved
			}
			// Binary lives at <repoRoot>/bin/agy-mods.
			cand := filepath.Dir(filepath.Dir(exe))
			if _, err := os.Stat(filepath.Join(cand, "plugins", "mods-core")); err == nil {
				repoRoot = cand
			}
		}
	}
	if repoRoot == "" {
		if wd, err := os.Getwd(); err == nil {
			repoRoot = wd
		}
	}
	repoRoot = strings.TrimRight(filepath.ToSlash(repoRoot), "/")

	return Paths{
		Home:      home,
		GeminiDir: geminiDir,
		AgyDir:    geminiDir + "/antigravity-cli",
		ConfigDir: geminiDir + "/config",
		ModsDir:   geminiDir + "/mods",
		LogsDir:   geminiDir + "/mods-logs",
		StateDir:  geminiDir + "/mods/state",
		RepoRoot:  repoRoot,
	}
}
