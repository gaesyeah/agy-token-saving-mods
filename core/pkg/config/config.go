package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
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
	BustTokens   int64 `json:"bustTokens"`
	HotWindowSec int   `json:"hotWindowSec"`
}

type CatalogConfig struct {
	CacheHours int `json:"cacheHours"`
}

type HelperConfig struct {
	AgentName string `json:"agentName"`
	TimeoutMs int    `json:"timeoutMs"`
}

type LoggingConfig struct {
	Level     string `json:"level"`
	MaxBytes  int64  `json:"maxBytes"`
	KeepBytes int64  `json:"keepBytes"`
}

type PriceCard struct {
	Pattern   string  `json:"pattern"`
	Name      string  `json:"name"`
	Input     float64 `json:"input"`
	Output    float64 `json:"output"`
	CacheRead float64 `json:"cacheRead"`
}

type Config struct {
	EffortOrder  []string              `json:"effortOrder"`
	Roles        map[string]RoleConfig `json:"roles"`
	Orchestrator OrchestratorConfig    `json:"orchestrator"`
	CacheAlarm   CacheAlarmConfig      `json:"cacheAlarm"`
	Catalog      CatalogConfig         `json:"catalog"`
	Helper       HelperConfig          `json:"helper"`
	Logging      LoggingConfig         `json:"logging"`
	Prices       []PriceCard           `json:"prices"`
}

// Service manages reading, initializing, and merging ~/.gemini/mods/config.json.
type Service struct {
	paths paths.Paths
}

func NewService(p paths.Paths) *Service {
	return &Service{paths: p}
}

func (s *Service) FilePath() string {
	return s.paths.ConfigFile()
}

// Default returns a working configuration out of the box without pre-setup.
func (s *Service) Default() Config {
	return Default()
}

// Default returns the built-in default configuration.
func Default() Config {
	return Config{
		EffortOrder: []string{"low", "medium", "high", "xhigh", "max"},
		Roles: map[string]RoleConfig{
			"judge": {
				PreferPatterns: []string{"flash", "hydrogen", "haiku", "carbon"},
				PreferEffort:   "low",
				Fallback:       []string{"gemini-4-hydrogen-low", "gemini-4-carbon-low"},
			},
			"standard": {
				PreferPatterns: []string{"flash", "hydrogen", "carbon", "sonnet"},
				PreferEffort:   "medium",
				Fallback:       []string{"gemini-4-hydrogen-medium", "gemini-4-carbon-medium"},
			},
		},
		Orchestrator: OrchestratorConfig{
			ExecutorHints: []string{"hydrogen", "flash", "haiku", "mini", "sonnet"},
		},
		CacheAlarm: CacheAlarmConfig{
			BustTokens:   20_000,
			HotWindowSec: 90,
		},
		Catalog: CatalogConfig{
			CacheHours: 12,
		},
		Helper: HelperConfig{
			AgentName: "mods-helper",
			TimeoutMs: 20_000,
		},
		Logging: LoggingConfig{
			Level:     "info",
			MaxBytes:  2_000_000,
			KeepBytes: 1_000_000,
		},
		Prices: []PriceCard{
			{Pattern: `flash`, Name: "Gemini Flash", Input: 0.1, Output: 0.4, CacheRead: 0.01},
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

// EnsureDefault writes config.json with populated defaults only if missing.
func (s *Service) EnsureDefault() (bool, error) {
	fp := s.FilePath()
	if _, err := os.Stat(fp); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}

	if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
		return false, err
	}
	b, err := json.MarshalIndent(s.Default(), "", "  ")
	if err != nil {
		return false, err
	}
	b = append(b, '\n')
	tmp := fmt.Sprintf("%s.%d.%d.tmp", fp, os.Getpid(), rand.Int64())
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, fp); err != nil {
		return false, err
	}
	return true, nil
}

// Load ensures config.json exists (best-effort) and merges user overrides onto Default.
func (s *Service) Load() Config {
	_, _ = s.EnsureDefault()
	def := s.Default()
	raw, err := os.ReadFile(s.FilePath())
	if err != nil {
		return def
	}
	var user Config
	if err := json.Unmarshal(raw, &user); err != nil {
		return def
	}

	out := def
	if len(user.EffortOrder) > 0 {
		out.EffortOrder = user.EffortOrder
	}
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
	if user.CacheAlarm.HotWindowSec > 0 {
		out.CacheAlarm.HotWindowSec = user.CacheAlarm.HotWindowSec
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
	if user.Logging.Level != "" {
		out.Logging.Level = user.Logging.Level
	}
	if user.Logging.MaxBytes > 0 {
		out.Logging.MaxBytes = user.Logging.MaxBytes
	}
	if user.Logging.KeepBytes > 0 {
		out.Logging.KeepBytes = user.Logging.KeepBytes
	}
	if len(user.Prices) > 0 {
		out.Prices = user.Prices
	}
	return out
}
