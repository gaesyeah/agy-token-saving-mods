package spend

import (
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"time"

	"github.com/local/agy-token-saving-mods/core/internal/paths"
	"github.com/local/agy-token-saving-mods/core/internal/state"
)

type priceCard struct {
	pattern   *regexp.Regexp
	name      string
	input     float64
	output    float64
	cacheRead float64
}

var prices = []priceCard{
	{regexp.MustCompile(`(?i)gemini-3\.8-flash|flash`), "Gemini Flash", 0.1, 0.4, 0.01},
	{regexp.MustCompile(`(?i)hydrogen`), "Gemini 4 Hydrogen", 0.15, 0.6, 0.015},
	{regexp.MustCompile(`(?i)argon`), "Gemini 4 Argon", 1.0, 5.0, 0.1},
	{regexp.MustCompile(`(?i)carbon`), "Gemini 4 Carbon", 2.0, 10.0, 0.2},
	{regexp.MustCompile(`(?i)neon`), "Gemini 4 Neon", 3.0, 15.0, 0.3},
	{regexp.MustCompile(`(?i)opus`), "Claude Opus", 4.0, 20.0, 0.2},
	{regexp.MustCompile(`(?i)sonnet`), "Claude Sonnet", 2.0, 10.0, 0.2},
	{regexp.MustCompile(`(?i)haiku`), "Claude Haiku", 1.0, 5.0, 0.1},
}

type Usage struct {
	InputTokens            int64 `json:"input_tokens"`
	OutputTokens           int64 `json:"output_tokens"`
	CacheReadTokens        int64 `json:"cache_read_tokens"`
	CacheReadInputTokens   int64 `json:"cache_read_input_tokens"`
	CacheCreationInputToks int64 `json:"cache_creation_input_tokens"`
	ThinkingTokens         int64 `json:"thinking_tokens"`
}

type Row struct {
	Mod   string  `json:"mod"`
	Model string  `json:"model"`
	Calls int64   `json:"calls"`
	In    int64   `json:"in"`
	Out   int64   `json:"out"`
	USD   float64 `json:"usd"`
}

type SummaryResult struct {
	Today []Row `json:"today"`
	Week  []Row `json:"week"`
}

type dayEntry struct {
	Calls int64   `json:"calls"`
	In    int64   `json:"in"`
	Out   int64   `json:"out"`
	USD   float64 `json:"usd"`
}

type Day map[string]map[string]dayEntry

func entryOf(model string) *priceCard {
	for i := range prices {
		if prices[i].pattern.MatchString(model) {
			return &prices[i]
		}
	}
	return nil
}

func FamilyOf(model string) string {
	if e := entryOf(model); e != nil {
		return e.name
	}
	return model
}

func USDOf(model string, u Usage) float64 {
	e := entryOf(model)
	if e == nil {
		return 0
	}
	cacheRead := u.CacheReadTokens
	if cacheRead == 0 {
		cacheRead = u.CacheReadInputTokens
	}
	uncached := math.Max(0, float64(u.InputTokens-cacheRead))
	out := float64(u.OutputTokens + u.ThinkingTokens)
	return (uncached*e.input + out*e.output + float64(cacheRead)*e.cacheRead) / 1e6
}

func DayKey(t time.Time) string {
	return t.Format("2006-01-02")
}

func AddCall(day Day, mod, model string, u Usage) Day {
	if day == nil {
		day = Day{}
	}
	fam := FamilyOf(model)
	modMap := day[mod]
	if modMap == nil {
		modMap = map[string]dayEntry{}
	}
	was := modMap[fam]
	modMap[fam] = dayEntry{
		Calls: was.Calls + 1,
		In:    was.In + u.InputTokens,
		Out:   was.Out + u.OutputTokens + u.ThinkingTokens,
		USD:   was.USD + USDOf(model, u),
	}
	day[mod] = modMap
	return day
}

func RowsOf(days []Day) []Row {
	sum := map[string]Row{}
	for _, day := range days {
		for mod, models := range day {
			for model, t := range models {
				k := mod + "|" + model
				r := sum[k]
				r.Mod = mod
				r.Model = model
				r.Calls += t.Calls
				r.In += t.In
				r.Out += t.Out
				r.USD += t.USD
				sum[k] = r
			}
		}
	}
	out := make([]Row, 0, len(sum))
	for _, r := range sum {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].USD != out[j].USD {
			return out[i].USD > out[j].USD
		}
		if out[i].Calls != out[j].Calls {
			return out[i].Calls > out[j].Calls
		}
		return out[i].Mod < out[j].Mod
	})
	return out
}

func decodeDay(raw any) Day {
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var d Day
	if err := json.Unmarshal(b, &d); err != nil {
		return nil
	}
	return d
}

func Record(p paths.Paths, mod, model string, u Usage) {
	st := state.OpenModStore(p, "mods-spend")
	now := time.Now()
	all := st.All()
	cutoff := DayKey(now.AddDate(0, 0, -13))
	todayKey := DayKey(now)

	today := decodeDay(all[todayKey])
	today = AddCall(today, mod, model, u)

	patch := map[string]any{todayKey: today}
	for k := range all {
		if k < cutoff {
			patch[k] = nil
		}
	}
	_, _ = st.Patch(patch)
}

func Summary(p paths.Paths) SummaryResult {
	st := state.OpenModStore(p, "mods-spend")
	now := time.Now()
	all := st.All()
	todayKey := DayKey(now)
	weekCutoff := DayKey(now.AddDate(0, 0, -6))

	today := decodeDay(all[todayKey])
	var weekDays []Day
	for k, v := range all {
		if k >= weekCutoff {
			if d := decodeDay(v); d != nil {
				weekDays = append(weekDays, d)
			}
		}
	}
	return SummaryResult{
		Today: RowsOf([]Day{today}),
		Week:  RowsOf(weekDays),
	}
}
