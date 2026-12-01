package spend

import (
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"time"

	"github.com/local/agy-token-saving-mods/core/pkg/config"
	"github.com/local/agy-token-saving-mods/core/pkg/state"
)

type compiledCard struct {
	re   *regexp.Regexp
	card config.PriceCard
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

// Tracker records and summarizes helper-model token spend using configured price cards.
type Tracker struct {
	cfg  *config.Service
	repo *state.Repository
}

func NewTracker(cfg *config.Service, repo *state.Repository) *Tracker {
	return &Tracker{cfg: cfg, repo: repo}
}

func compileCards(cards []config.PriceCard) []compiledCard {
	if len(cards) == 0 {
		cards = config.Default().Prices
	}
	out := make([]compiledCard, 0, len(cards))
	for _, c := range cards {
		re, err := regexp.Compile("(?i)" + c.Pattern)
		if err != nil {
			continue
		}
		out = append(out, compiledCard{re: re, card: c})
	}
	return out
}

func entryOf(model string, cards []compiledCard) *config.PriceCard {
	for i := range cards {
		if cards[i].re.MatchString(model) {
			return &cards[i].card
		}
	}
	return nil
}

func (t *Tracker) FamilyOf(model string) string {
	return FamilyOf(model, t.cfg.Load().Prices...)
}

func (t *Tracker) USDOf(model string, u Usage) float64 {
	return USDOf(model, u, t.cfg.Load().Prices...)
}

func (t *Tracker) Record(mod, model string, u Usage) {
	cfg := t.cfg.Load()
	st := t.repo.ModStore("mods-spend")
	now := time.Now()
	all := st.All()
	cutoff := DayKey(now.AddDate(0, 0, -13))
	todayKey := DayKey(now)

	today := decodeDay(all[todayKey])
	today = AddCall(today, mod, model, u, cfg.Prices...)

	patch := map[string]any{todayKey: today}
	for k := range all {
		if k < cutoff {
			patch[k] = nil
		}
	}
	_, _ = st.Patch(patch)
}

func (t *Tracker) Summary() SummaryResult {
	st := t.repo.ModStore("mods-spend")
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

func FamilyOf(model string, cards ...config.PriceCard) string {
	compiled := compileCards(cards)
	if e := entryOf(model, compiled); e != nil {
		return e.Name
	}
	return model
}

func USDOf(model string, u Usage, cards ...config.PriceCard) float64 {
	compiled := compileCards(cards)
	e := entryOf(model, compiled)
	if e == nil {
		return 0
	}
	cacheRead := u.CacheReadTokens
	if cacheRead == 0 {
		cacheRead = u.CacheReadInputTokens
	}
	uncached := math.Max(0, float64(u.InputTokens-cacheRead))
	out := float64(u.OutputTokens + u.ThinkingTokens)
	return (uncached*e.Input + out*e.Output + float64(cacheRead)*e.CacheRead) / 1e6
}

func DayKey(t time.Time) string {
	return t.Format("2006-01-02")
}

func AddCall(day Day, mod, model string, u Usage, cards ...config.PriceCard) Day {
	if day == nil {
		day = Day{}
	}
	fam := FamilyOf(model, cards...)
	modMap := day[mod]
	if modMap == nil {
		modMap = map[string]dayEntry{}
	}
	was := modMap[fam]
	modMap[fam] = dayEntry{
		Calls: was.Calls + 1,
		In:    was.In + u.InputTokens,
		Out:   was.Out + u.OutputTokens + u.ThinkingTokens,
		USD:   was.USD + USDOf(model, u, cards...),
	}
	day[mod] = modMap
	return day
}

func RowsOf(days []Day) []Row {
	sum := map[string]Row{}
	for _, day := range days {
		for mod, models := range day {
			for model, entry := range models {
				k := mod + "|" + model
				r := sum[k]
				r.Mod = mod
				r.Model = model
				r.Calls += entry.Calls
				r.In += entry.In
				r.Out += entry.Out
				r.USD += entry.USD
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
