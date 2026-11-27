package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/local/agy-token-saving-mods/core/pkg/config"
	"github.com/local/agy-token-saving-mods/core/pkg/effort"
	"github.com/local/agy-token-saving-mods/core/pkg/paths"
)

var (
	ansiRe      = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	modelLineRe = regexp.MustCompile(`(?i)^([a-z0-9][a-z0-9._-]+)\s+(.+)$`)
)

type Catalog struct {
	FetchedAt int64               `json:"fetchedAt"`
	Families  map[string][]string `json:"families"`
}

func ParseAgyModelsOutput(stdout string) map[string][]string {
	clean := ansiRe.ReplaceAllString(stdout, "")
	sets := map[string]map[string]bool{}

	for _, rawLine := range strings.Split(clean, "\n") {
		parts := strings.Split(rawLine, "\r")
		line := strings.TrimSpace(parts[len(parts)-1])
		if line == "" {
			continue
		}
		m := modelLineRe.FindStringSubmatch(line)
		if len(m) < 2 {
			continue
		}
		id := strings.ToLower(m[1])
		eff := effort.ExtractFromModelID(id)
		if eff == "" {
			continue
		}
		fam := effort.StripFromModelID(id)
		if fam == "" {
			continue
		}
		if sets[fam] == nil {
			sets[fam] = map[string]bool{}
		}
		sets[fam][eff] = true
	}

	out := make(map[string][]string, len(sets))
	for fam, set := range sets {
		lvls := make([]string, 0, len(set))
		for lvl := range set {
			lvls = append(lvls, lvl)
		}
		sort.Slice(lvls, func(i, j int) bool {
			return effort.Index(lvls[i]) < effort.Index(lvls[j])
		})
		out[fam] = lvls
	}
	return out
}

func Fetch(ctx context.Context, agyBin string) map[string][]string {
	if agyBin == "" {
		if envBin := strings.TrimSpace(os.Getenv("AGY_BIN")); envBin != "" {
			agyBin = envBin
		} else {
			agyBin = "agy"
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, agyBin, "models")
	cmd.Env = append(os.Environ(), "AGY_MODS_HELPER=1")
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return map[string][]string{}
	}
	return ParseAgyModelsOutput(string(out))
}

func writeAtomicJSON(filePath string, c Catalog) error {
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := fmt.Sprintf("%s.%d.%d.tmp", filePath, os.Getpid(), rand.Int63())
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filePath)
}

func refreshAndSave(cacheFile string) *Catalog {
	fams := Fetch(context.Background(), "")
	if len(fams) == 0 {
		return nil
	}
	cat := Catalog{
		FetchedAt: time.Now().UnixMilli(),
		Families:  fams,
	}
	_ = writeAtomicJSON(cacheFile, cat)
	return &cat
}

type Options struct {
	MaxAge            time.Duration
	Refresh           bool
	BackgroundRefresh bool
}

func Get(p paths.Paths, opts Options) Catalog {
	if opts.MaxAge <= 0 {
		hours := config.Load(p).Catalog.CacheHours
		if hours <= 0 {
			hours = 12
		}
		opts.MaxAge = time.Duration(hours) * time.Hour
	}
	cacheFile := filepath.Join(p.StateDir, "models-cache.json")
	var cached *Catalog
	if raw, err := os.ReadFile(cacheFile); err == nil {
		var parsed Catalog
		if err := json.Unmarshal(raw, &parsed); err == nil && parsed.Families != nil {
			cached = &parsed
		}
	}

	fresh := cached != nil && !opts.Refresh && len(cached.Families) > 0 &&
		time.Since(time.UnixMilli(cached.FetchedAt)) < opts.MaxAge
	if fresh {
		return *cached
	}

	if opts.BackgroundRefresh {
		go func() { _ = refreshAndSave(cacheFile) }()
		if cached != nil {
			return *cached
		}
		return Catalog{FetchedAt: 0, Families: map[string][]string{}}
	}

	if fetched := refreshAndSave(cacheFile); fetched != nil {
		return *fetched
	}
	if cached != nil {
		return *cached
	}
	return Catalog{FetchedAt: 0, Families: map[string][]string{}}
}

func ClampEffort(level, modelID string, families map[string][]string) string {
	lvl := effort.Normalize(level)
	if lvl == "" {
		return ""
	}
	if len(families) == 0 {
		return lvl
	}

	raw := strings.ToLower(strings.TrimSpace(modelID))
	base := effort.StripFromModelID(raw)

	var supported []string
	if base != "" && len(families[base]) > 0 {
		supported = families[base]
	} else if raw != "" {
		keys := make([]string, 0, len(families))
		for k, lvls := range families {
			if len(lvls) > 0 {
				keys = append(keys, k)
			}
		}
		sort.Slice(keys, func(i, j int) bool {
			if len(keys[i]) != len(keys[j]) {
				return len(keys[i]) > len(keys[j])
			}
			return keys[i] < keys[j]
		})
		for _, fam := range keys {
			if strings.Contains(raw, fam) || (base != "" && strings.Contains(fam, base)) || strings.Contains(fam, raw) {
				supported = families[fam]
				break
			}
			for _, tok := range strings.FieldsFunc(fam, func(r rune) bool { return r == '-' || r == '_' || r == ' ' }) {
				if len(tok) >= 4 && tok != "gemini" && tok != "claude" && strings.Contains(raw, tok) {
					supported = families[fam]
					break
				}
			}
			if len(supported) > 0 {
				break
			}
		}
	}

	if len(supported) == 0 {
		return lvl
	}
	for _, s := range supported {
		if s == lvl {
			return lvl
		}
	}

	targetIdx := effort.Index(lvl)
	best := supported[0]
	bestDist := math.MaxInt
	for _, cand := range supported {
		idx := effort.Index(cand)
		if idx < 0 {
			continue
		}
		dist := idx - targetIdx
		if dist < 0 {
			dist = -dist
		}
		if dist < bestDist || (dist == bestDist && idx < effort.Index(best)) {
			best = cand
			bestDist = dist
		}
	}
	return best
}

// ResolveRoleCandidates builds an ordered list of helper model IDs for a role
// from env overrides, config.json, and live agy models catalog families.
func ResolveRoleCandidates(role string, cfg config.Config, cat Catalog) []string {
	if role == "" {
		role = "judge"
	}
	rc := cfg.Roles[role]
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}

	if role == "judge" {
		if ov := strings.TrimSpace(os.Getenv("AGY_MODS_JUDGE_MODEL")); ov != "" {
			add(ov)
		}
	}
	for _, m := range rc.Models {
		add(m)
	}

	famNames := make([]string, 0, len(cat.Families))
	for fam, lvls := range cat.Families {
		if len(lvls) > 0 {
			famNames = append(famNames, fam)
		}
	}
	sort.Strings(famNames)

	preferEffort := effort.Normalize(rc.PreferEffort)
	if preferEffort == "" {
		preferEffort = "low"
	}
	for _, pat := range rc.PreferPatterns {
		lowPat := strings.ToLower(strings.TrimSpace(pat))
		if lowPat == "" {
			continue
		}
		for _, fam := range famNames {
			if strings.Contains(strings.ToLower(fam), lowPat) {
				eff := ClampEffort(preferEffort, fam, cat.Families)
				if eff == "" {
					eff = cat.Families[fam][0]
				}
				add(fam + "-" + eff)
			}
		}
	}

	for _, fb := range rc.Fallback {
		add(fb)
	}

	if len(out) == 0 && len(famNames) > 0 {
		first := famNames[0]
		add(first + "-" + cat.Families[first][0])
	}

	if len(out) > 6 {
		out = out[:6]
	}
	return out
}
