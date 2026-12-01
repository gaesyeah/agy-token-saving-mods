package paths

import (
	"os"
	"path/filepath"
	"strings"
)

// Paths holds resolved workspace, config, state, and log directories for agy-mods.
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

// Resolve builds Paths from AGY_MODS_HOME / AGY_MODS_REPO or standard defaults.
func Resolve() Paths {
	home := strings.TrimSpace(os.Getenv("AGY_MODS_HOME"))
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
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

func (p Paths) ConfigFile() string      { return filepath.Join(p.ModsDir, "config.json") }
func (p Paths) SwitchesFile() string    { return filepath.Join(p.ModsDir, "switches.json") }
func (p Paths) RegistryFile() string    { return filepath.Join(p.ModsDir, "registry.json") }
func (p Paths) ModelsCacheFile() string { return filepath.Join(p.StateDir, "models-cache.json") }
func (p Paths) LedgerFile() string      { return filepath.Join(p.LogsDir, "savings.jsonl") }

func (p Paths) LogFile(name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(p.LogsDir, name)
}
