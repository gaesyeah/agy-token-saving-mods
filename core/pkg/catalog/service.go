package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/local/agy-token-saving-mods/core/pkg/config"
	"github.com/local/agy-token-saving-mods/core/pkg/paths"
)

var (
	ansiRe      = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	modelLineRe = regexp.MustCompile(`(?i)^([a-z0-9][a-z0-9._-]+)\s+(.+)$`)
	parenTagRe  = regexp.MustCompile(`\(([a-zA-Z0-9 _-]+)\)\s*$`)
	nonAlphaRe  = regexp.MustCompile(`[^a-z]`)
)

type Catalog struct {
	FetchedAt        int64               `json:"fetchedAt"`
	Families         map[string][]string `json:"families"`
	DiscoveredLevels []string            `json:"discoveredLevels,omitempty"`
}

type Options struct {
	MaxAge            time.Duration
	Refresh           bool
	BackgroundRefresh bool
}

// Service discovers, caches, and clamps model variants from `agy models` using config.EffortOrder.
type Service struct {
	paths  paths.Paths
	cfg    *config.Service
	agyBin string
	mu     sync.Mutex
}

func NewService(p paths.Paths, cfg *config.Service) *Service {
	return &Service{paths: p, cfg: cfg}
}

func NormalizeToken(s string) string {
	t := nonAlphaRe.ReplaceAllString(strings.ToLower(s), "")
	if t == "extrahigh" || t == "xhigh" {
		return "xhigh"
	}
	return t
}

func mergeLevels(base []string, extra []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, lvl := range base {
		n := NormalizeToken(lvl)
		if n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	var extras []string
	for _, lvl := range extra {
		n := NormalizeToken(lvl)
		if n != "" && !seen[n] {
			seen[n] = true
			extras = append(extras, n)
		}
	}
	sort.Strings(extras)
	return append(out, extras...)
}

func levelIndex(lvl string, order []string) int {
	n := NormalizeToken(lvl)
	for i, l := range order {
		if NormalizeToken(l) == n {
			return i
		}
	}
	return -1
}

type parsedRow struct {
	id     string
	label  string
	prefix string
	suffix string
	paren  string
}

// ParseOutput parses `agy models` output using configuredOrder and discovers any new variant suffixes dynamically.
func ParseOutput(stdout string, configuredOrder []string) (map[string][]string, []string) {
	if len(configuredOrder) == 0 {
		configuredOrder = config.Default().EffortOrder
	}
	knownSet := map[string]bool{}
	for _, l := range configuredOrder {
		if n := NormalizeToken(l); n != "" {
			knownSet[n] = true
		}
	}

	clean := ansiRe.ReplaceAllString(stdout, "")
	var rows []parsedRow
	prefixCounts := map[string]int{}
	prefixHasKnown := map[string]bool{}

	for _, rawLine := range strings.Split(clean, "\n") {
		parts := strings.Split(rawLine, "\r")
		line := strings.TrimSpace(parts[len(parts)-1])
		if line == "" {
			continue
		}
		m := modelLineRe.FindStringSubmatch(line)
		if len(m) < 3 {
			continue
		}
		id := strings.ToLower(strings.TrimSpace(m[1]))
		label := strings.TrimSpace(m[2])
		dash := strings.LastIndexByte(id, '-')
		if dash <= 0 || dash >= len(id)-1 {
			continue
		}
		prefix := id[:dash]
		suffix := NormalizeToken(id[dash+1:])
		if suffix == "" {
			continue
		}
		paren := ""
		if pm := parenTagRe.FindStringSubmatch(label); len(pm) > 1 {
			paren = NormalizeToken(pm[1])
		}
		rows = append(rows, parsedRow{id: id, label: label, prefix: prefix, suffix: suffix, paren: paren})
		prefixCounts[prefix]++
		if knownSet[suffix] {
			prefixHasKnown[prefix] = true
		}
	}

	discovered := append([]string(nil), configuredOrder...)
	discSet := map[string]bool{}
	for _, l := range discovered {
		discSet[NormalizeToken(l)] = true
	}

	for _, r := range rows {
		if discSet[r.suffix] {
			continue
		}
		isOrch := strings.Contains(strings.ToLower(r.label), "orchestrator")
		if !isOrch && (prefixHasKnown[r.prefix] || (prefixCounts[r.prefix] >= 2 && r.paren == r.suffix)) {
			discSet[r.suffix] = true
			discovered = append(discovered, r.suffix)
		}
	}

	effectiveOrder := mergeLevels(configuredOrder, discovered)
	sets := map[string]map[string]bool{}
	for _, r := range rows {
		if !discSet[r.suffix] {
			continue
		}
		if sets[r.prefix] == nil {
			sets[r.prefix] = map[string]bool{}
		}
		sets[r.prefix][r.suffix] = true
	}

	out := make(map[string][]string, len(sets))
	for fam, set := range sets {
		lvls := make([]string, 0, len(set))
		for lvl := range set {
			lvls = append(lvls, lvl)
		}
		sort.Slice(lvls, func(i, j int) bool {
			return levelIndex(lvls[i], effectiveOrder) < levelIndex(lvls[j], effectiveOrder)
		})
		out[fam] = lvls
	}
	return out, effectiveOrder
}

func (s *Service) resolveAgyBin() string {
	if s.agyBin != "" {
		return s.agyBin
	}
	if envBin := strings.TrimSpace(os.Getenv("AGY_BIN")); envBin != "" {
		return envBin
	}
	return "agy"
}

func (s *Service) Fetch(ctx context.Context) (map[string][]string, []string) {
	cfg := s.cfg.Load()
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, s.resolveAgyBin(), "models")
	cmd.Env = append(os.Environ(), "AGY_MODS_HELPER=1")
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return map[string][]string{}, cfg.EffortOrder
	}
	return ParseOutput(string(out), cfg.EffortOrder)
}

func writeAtomicCatalog(filePath string, c Catalog) error {
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := fmt.Sprintf("%s.%d.%d.tmp", filePath, os.Getpid(), rand.Int64())
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filePath)
}

func (s *Service) refreshAndSave(cacheFile string) *Catalog {
	fams, order := s.Fetch(context.Background())
	if len(fams) == 0 {
		return nil
	}
	cat := Catalog{
		FetchedAt:        time.Now().UnixMilli(),
		Families:         fams,
		DiscoveredLevels: order,
	}
	s.mu.Lock()
	_ = writeAtomicCatalog(cacheFile, cat)
	s.mu.Unlock()
	return &cat
}

func (s *Service) Get(opts Options) Catalog {
	cfg := s.cfg.Load()
	if opts.MaxAge <= 0 {
		hours := cfg.Catalog.CacheHours
		if hours <= 0 {
			hours = 12
		}
		opts.MaxAge = time.Duration(hours) * time.Hour
	}
	cacheFile := s.paths.ModelsCacheFile()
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
		if len(cached.DiscoveredLevels) == 0 {
			cached.DiscoveredLevels = s.EffectiveOrder(*cached)
		}
		return *cached
	}

	if opts.BackgroundRefresh {
		go func() { _ = s.refreshAndSave(cacheFile) }()
		if cached != nil {
			if len(cached.DiscoveredLevels) == 0 {
				cached.DiscoveredLevels = s.EffectiveOrder(*cached)
			}
			return *cached
		}
		return Catalog{FetchedAt: 0, Families: map[string][]string{}, DiscoveredLevels: cfg.EffortOrder}
	}

	if fetched := s.refreshAndSave(cacheFile); fetched != nil {
		return *fetched
	}
	if cached != nil {
		if len(cached.DiscoveredLevels) == 0 {
			cached.DiscoveredLevels = s.EffectiveOrder(*cached)
		}
		return *cached
	}
	return Catalog{FetchedAt: 0, Families: map[string][]string{}, DiscoveredLevels: cfg.EffortOrder}
}

func (s *Service) EffectiveOrder(cat Catalog) []string {
	cfg := s.cfg.Load()
	var seenExtras []string
	for _, lvls := range cat.Families {
		seenExtras = append(seenExtras, lvls...)
	}
	seenExtras = append(seenExtras, cat.DiscoveredLevels...)
	return mergeLevels(cfg.EffortOrder, seenExtras)
}

func (s *Service) stripSuffix(modelID string, order []string) string {
	raw := strings.ToLower(strings.TrimSpace(modelID))
	dash := strings.LastIndexByte(raw, '-')
	if dash <= 0 || dash >= len(raw)-1 {
		return raw
	}
	suf := NormalizeToken(raw[dash+1:])
	if levelIndex(suf, order) >= 0 {
		return raw[:dash]
	}
	return raw
}

// ClampVariant clamps a requested level/variant to the nearest supported variant for modelID.
func (s *Service) ClampVariant(level, modelID string, cat Catalog) string {
	order := s.EffectiveOrder(cat)
	lvl := NormalizeToken(level)
	if lvl == "" || levelIndex(lvl, order) < 0 {
		return ""
	}
	if len(cat.Families) == 0 {
		return lvl
	}

	raw := strings.ToLower(strings.TrimSpace(modelID))
	base := s.stripSuffix(raw, order)

	var supported []string
	if base != "" && len(cat.Families[base]) > 0 {
		supported = cat.Families[base]
	} else if raw != "" {
		keys := make([]string, 0, len(cat.Families))
		for k, lvls := range cat.Families {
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
				supported = cat.Families[fam]
				break
			}
			for _, tok := range strings.FieldsFunc(fam, func(r rune) bool { return r == '-' || r == '_' || r == ' ' }) {
				if len(tok) >= 4 && tok != "gemini" && tok != "claude" && strings.Contains(raw, tok) {
					supported = cat.Families[fam]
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
	for _, sup := range supported {
		if sup == lvl {
			return lvl
		}
	}

	targetIdx := levelIndex(lvl, order)
	best := supported[0]
	bestDist := math.MaxInt
	for _, cand := range supported {
		idx := levelIndex(cand, order)
		if idx < 0 {
			continue
		}
		dist := idx - targetIdx
		if dist < 0 {
			dist = -dist
		}
		if dist < bestDist || (dist == bestDist && idx < levelIndex(best, order)) {
			best = cand
			bestDist = dist
		}
	}
	return best
}

// ResolveRoleCandidates builds an ordered list of helper model IDs for a role.
func (s *Service) ResolveRoleCandidates(role string, cfg config.Config, cat Catalog) []string {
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

	prefer := NormalizeToken(rc.PreferEffort)
	if prefer == "" {
		order := s.EffectiveOrder(cat)
		if len(order) > 0 {
			prefer = order[0]
		}
	}
	for _, pat := range rc.PreferPatterns {
		lowPat := strings.ToLower(strings.TrimSpace(pat))
		if lowPat == "" {
			continue
		}
		for _, fam := range famNames {
			if strings.Contains(strings.ToLower(fam), lowPat) {
				v := s.ClampVariant(prefer, fam, cat)
				if v == "" {
					v = cat.Families[fam][0]
				}
				add(fam + "-" + v)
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
