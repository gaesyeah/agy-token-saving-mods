package transcript

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
)

var (
	userReqBlockRe   = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)
	userReqOpenRe    = regexp.MustCompile(`^\s*<USER_REQUEST>\s*`)
	userReqCloseRe   = regexp.MustCompile(`\s*</USER_REQUEST>\s*$`)
	additionalMetaRe = regexp.MustCompile(`(?s)<ADDITIONAL_METADATA>.*$`)
)

type UserStep struct {
	StepIndex int    `json:"stepIndex"`
	Text      string `json:"text"`
}

type ModelStep struct {
	StepIndex       int    `json:"stepIndex"`
	CreatedAt       string `json:"createdAt,omitempty"`
	Model           string `json:"model"`
	InputTokens     int64  `json:"inputTokens"`
	CacheReadTokens int64  `json:"cacheReadTokens"`
	OutputTokens    int64  `json:"outputTokens"`
	ThinkingTokens  int64  `json:"thinkingTokens"`
	Content         string `json:"content"`
}

type Snapshot struct {
	UserInputs []UserStep  `json:"userInputs"`
	ModelSteps []ModelStep `json:"modelSteps"`
}

// Summary provides a generic, domain-neutral view of conversation history for all mods.
type Summary struct {
	UserInputs     []UserStep  `json:"userInputs"`
	ModelSteps     []ModelStep `json:"modelSteps"`
	LastUser       *UserStep   `json:"lastUser"`
	LastAssistant  string      `json:"lastAssistant"`
	LastModel      *ModelStep  `json:"lastModel"`
	PreviousModel  *ModelStep  `json:"previousModel"`
	DistinctModels []string    `json:"distinctModels"`
}

// Reader parses agy JSONL conversation transcripts.
type Reader struct{}

func NewReader() *Reader {
	return &Reader{}
}

func (r *Reader) ParseText(raw string) Snapshot {
	snap := Snapshot{
		UserInputs: []UserStep{},
		ModelSteps: []ModelStep{},
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry struct {
			StepIndex       *int   `json:"step_index"`
			CreatedAt       string `json:"created_at"`
			Source          string `json:"source"`
			Type            string `json:"type"`
			Content         string `json:"content"`
			Model           string `json:"model"`
			InputTokens     int64  `json:"input_tokens"`
			CacheReadTokens int64  `json:"cache_read_tokens"`
			OutputTokens    int64  `json:"output_tokens"`
			ThinkingTokens  int64  `json:"thinking_tokens"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		idx := -1
		if entry.StepIndex != nil {
			idx = *entry.StepIndex
		}
		if entry.Type == "USER_INPUT" || entry.Source == "USER_EXPLICIT" {
			var clean string
			if m := userReqBlockRe.FindStringSubmatch(entry.Content); len(m) > 1 {
				clean = m[1]
			} else {
				clean = additionalMetaRe.ReplaceAllString(entry.Content, "")
				clean = userReqOpenRe.ReplaceAllString(clean, "")
				clean = userReqCloseRe.ReplaceAllString(clean, "")
			}
			snap.UserInputs = append(snap.UserInputs, UserStep{
				StepIndex: idx,
				Text:      strings.TrimSpace(clean),
			})
			continue
		}
		if entry.Type == "PLANNER_RESPONSE" || (entry.Source == "MODEL" && entry.Model != "") {
			snap.ModelSteps = append(snap.ModelSteps, ModelStep{
				StepIndex:       idx,
				CreatedAt:       strings.TrimSpace(entry.CreatedAt),
				Model:           entry.Model,
				InputTokens:     entry.InputTokens,
				CacheReadTokens: entry.CacheReadTokens,
				OutputTokens:    entry.OutputTokens,
				ThinkingTokens:  entry.ThinkingTokens,
				Content:         entry.Content,
			})
		}
	}
	return snap
}

func (r *Reader) ParseFile(filePath string) Snapshot {
	if strings.TrimSpace(filePath) == "" {
		return r.ParseText("")
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return r.ParseText("")
	}
	return r.ParseText(string(raw))
}

func (r *Reader) Summarize(filePath string) Summary {
	snap := r.ParseFile(filePath)
	return Summary{
		UserInputs:     snap.UserInputs,
		ModelSteps:     snap.ModelSteps,
		LastUser:       snap.LastUserStep(),
		LastAssistant:  snap.LastAssistantText(1200),
		LastModel:      snap.LastModelStep(),
		PreviousModel:  snap.PreviousModelStep(),
		DistinctModels: snap.DistinctModels(),
	}
}

func (s Snapshot) LastUserStep() *UserStep {
	if len(s.UserInputs) == 0 {
		return nil
	}
	u := s.UserInputs[len(s.UserInputs)-1]
	return &u
}

func (s Snapshot) LastAssistantText(maxChars int) string {
	if maxChars <= 0 {
		maxChars = 1200
	}
	for i := len(s.ModelSteps) - 1; i >= 0; i-- {
		t := strings.TrimSpace(s.ModelSteps[i].Content)
		if t != "" {
			r := []rune(t)
			if len(r) > maxChars {
				return string(r[:maxChars])
			}
			return t
		}
	}
	return ""
}

func (s Snapshot) LastModelStep() *ModelStep {
	if len(s.ModelSteps) == 0 {
		return nil
	}
	m := s.ModelSteps[len(s.ModelSteps)-1]
	return &m
}

func (s Snapshot) PreviousModelStep() *ModelStep {
	if len(s.ModelSteps) < 2 {
		return nil
	}
	m := s.ModelSteps[len(s.ModelSteps)-2]
	return &m
}

func (s Snapshot) DistinctModels() []string {
	seen := map[string]bool{}
	out := []string{}
	for _, st := range s.ModelSteps {
		m := strings.TrimSpace(st.Model)
		if m != "" && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}
