package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"

	"github.com/local/agy-token-saving-mods/core/pkg/paths"
)

type RoleConfig struct {
	Models         []string `json:"models,omitempty"`
	PreferPatterns []string `json:"preferPatterns"`
	PreferEffort   string   `json:"preferEffort"`
	Fallback       []string `json:"fallback"`
}

type OrchestratorConfig struct {
	ExecutorHints []string `json:"executorHints"`
}

type CacheAlarmConfig struct {
	BustTokens int64 `json:"bustTokens"`
}

type CatalogConfig struct {
	CacheHours int `json:"cacheHours"`
}

type HelperConfig struct {
	AgentName string `json:"agentName"`
	TimeoutMs int    `json:"timeoutMs"`
}

type PriceCard struct {
	Pattern   string  `json:"pattern"`
	Name      string  `json:"name"`
	Input     float64 `json:"input"`
	Output    float64 `json:"output"`
	CacheRead float64 `json:"cacheRead"`
}

type Config struct {
	Roles        map[string]RoleConfig `json:"roles"`
	Orchestrator OrchestratorConfig    `json:"orchestrator"`
	CacheAlarm   CacheAlarmConfig      `json:"cacheAlarm"`
	Catalog      CatalogConfig         `json:"catalog"`
	Helper       HelperConfig          `json:"helper"`
	Prices       []PriceCard           `json:"prices"`
}

func Default() Config {
	return Config{
		Roles: map[string]RoleConfig{
			"judge": {
				PreferPatterns: []string{"flash", "hydrogen", "haiku"},
				PreferEffort:   "low",
				Fallback:       []string{"gemini-3.8-flash-low", "gemini-4-hydrogen-low"},
			},
			"standard": {
				PreferPatterns: []string{"flash", "hydrogen", "sonnet"},
				PreferEffort:   "medium",
				Fallback:       []string{"gemini-3.8-flash-medium", "gemini-4-hydrogen-medium"},
			},
		},
		Orchestrator: OrchestratorConfig{
			ExecutorHints: []string{"hydrogen", "flash", "haiku", "mini"},
		},
		CacheAlarm: CacheAlarmConfig{
			BustTokens: 20_000,
		},
		Catalog: CatalogConfig{
			CacheHours: 12,
		},
		Helper: HelperConfig{
			AgentName: "mods-helper",
			TimeoutMs: 20_000,
		},
		Prices: []PriceCard{
			{Pattern: `gemini-3\.8-flash|flash`, Name: "Gemini Flash", Input: 0.1, Output: 0.4, CacheRead: 0.01},
			{Pattern: `hydrogen`, Name: "Gemini 4 Hydrogen", Input: 0.15, Output: 0.6, CacheRead: 0.015},
			{Pattern: `argon`, Name: "Gemini 4 Argon", Input: 1.0, Output: 5.0, CacheRead: 0.1},
			{Pattern: `carbon`, Name: "Gemini 4 Carbon", Input: 2.0, Output: 10.0, CacheRead: 0.2},
			{Pattern: `neon`, Name: "Gemini 4 Neon", Input: 3.0, Output: 15.0, CacheRead: 0.3},
			{Pattern: `opus`, Name: "Claude Opus", Input: 4.0, Output: 20.0, CacheRead: 0.2},
			{Pattern: `sonnet`, Name: "Claude Sonnet", Input: 2.0, Output: 10.0, CacheRead: 0.2},
			{Pattern: `haiku`, Name: "Claude Haiku", Input: 1.0, Output: 5.0, CacheRead: 0.1},
		},
	}
}

func FilePath(p paths.Paths) string {
	return filepath.Join(p.ModsDir, "config.json")
}

// EnsureDefault writes config.json with populated defaults only if it does not exist yet.
func EnsureDefault(p paths.Paths) (bool, error) {
	fp := FilePath(p)
	if _, err := os.Stat(fp); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}

	if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
		return false, err
	}
	b, err := json.MarshalIndent(Default(), "", "  ")
	if err != nil {
		return false, err
	}
	b = append(b, '\n')
	tmp := fmt.Sprintf("%s.%d.%d.tmp", fp, os.Getpid(), rand.Int63())
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, fp); err != nil {
		return false, err
	}
	return true, nil
}

// Load ensures config.json exists (best-effort) and merges user overrides onto Default().
func Load(p paths.Paths) Config {
	_, _ = EnsureDefault(p)
	def := Default()
	raw, err := os.ReadFile(FilePath(p))
	if err != nil {
		return def
	}
	var user Config
	if err := json.Unmarshal(raw, &user); err != nil {
		return def
	}

	out := def
	if len(user.Roles) > 0 {
		merged := make(map[string]RoleConfig, len(def.Roles)+len(user.Roles))
		for k, v := range def.Roles {
			merged[k] = v
		}
		for role, u := range user.Roles {
			d := merged[role]
			if len(u.Models) > 0 {
				d.Models = u.Models
			}
			if len(u.PreferPatterns) > 0 {
				d.PreferPatterns = u.PreferPatterns
			}
			if u.PreferEffort != "" {
				d.PreferEffort = u.PreferEffort
			}
			if len(u.Fallback) > 0 {
				d.Fallback = u.Fallback
			}
			merged[role] = d
		}
		out.Roles = merged
	}
	if len(user.Orchestrator.ExecutorHints) > 0 {
		out.Orchestrator.ExecutorHints = user.Orchestrator.ExecutorHints
	}
	if user.CacheAlarm.BustTokens > 0 {
		out.CacheAlarm.BustTokens = user.CacheAlarm.BustTokens
	}
	if user.Catalog.CacheHours > 0 {
		out.Catalog.CacheHours = user.Catalog.CacheHours
	}
	if user.Helper.AgentName != "" {
		out.Helper.AgentName = user.Helper.AgentName
	}
	if user.Helper.TimeoutMs > 0 {
		out.Helper.TimeoutMs = user.Helper.TimeoutMs
	}
	if len(user.Prices) > 0 {
		out.Prices = user.Prices
	}
	return out
}
