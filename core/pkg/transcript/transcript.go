package transcript

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"

	"github.com/local/agy-token-saving-mods/core/pkg/effort"
)

var (
	userReqOpenRe  = regexp.MustCompile(`^\s*<USER_REQUEST>\s*`)
	userReqCloseRe = regexp.MustCompile(`\s*</USER_REQUEST>\s*$`)
)

type UserStep struct {
	StepIndex int    `json:"stepIndex"`
	Text      string `json:"text"`
}

type ModelStep struct {
	StepIndex       int    `json:"stepIndex"`
	Model           string `json:"model"`
	InputTokens     int64  `json:"inputTokens"`
	CacheReadTokens int64  `json:"cacheReadTokens"`
	OutputTokens    int64  `json:"outputTokens"`
	ThinkingTokens  int64  `json:"thinkingTokens"`
	Content         string `json:"content"`
}

type CurrentEffort struct {
	IsOrchestrator bool   `json:"isOrchestrator"`
	ModelID        string `json:"modelId"`
	Effort         string `json:"effort"`
	PlannerModel   string `json:"plannerModel"`
	PlannerEffort  string `json:"plannerEffort"`
	ExecutorModel  string `json:"executorModel"`
	ExecutorEffort string `json:"executorEffort"`
}

type Snapshot struct {
	UserInputs []UserStep  `json:"userInputs"`
	ModelSteps []ModelStep `json:"modelSteps"`
}

// Summary is the single-source-of-truth transcript payload sent from Go Core to plugins.
type Summary struct {
	UserInputs    []UserStep    `json:"userInputs"`
	ModelSteps    []ModelStep   `json:"modelSteps"`
	LastUser      *UserStep     `json:"lastUser"`
	LastAssistant string        `json:"lastAssistant"`
	LastModel     *ModelStep    `json:"lastModel"`
	PreviousModel *ModelStep    `json:"previousModel"`
	CurrentEffort CurrentEffort `json:"currentEffort"`
}

func ParseText(raw string) Snapshot {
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
			clean := userReqOpenRe.ReplaceAllString(entry.Content, "")
			clean = userReqCloseRe.ReplaceAllString(clean, "")
			snap.UserInputs = append(snap.UserInputs, UserStep{
				StepIndex: idx,
				Text:      strings.TrimSpace(clean),
			})
			continue
		}
		if entry.Type == "PLANNER_RESPONSE" || (entry.Source == "MODEL" && entry.Model != "") {
			snap.ModelSteps = append(snap.ModelSteps, ModelStep{
				StepIndex:       idx,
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

func ParseFile(filePath string) Snapshot {
	if strings.TrimSpace(filePath) == "" {
		return ParseText("")
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return ParseText("")
	}
	return ParseText(string(raw))
}

func ParseSummary(filePath, modelName string, executorHints []string) Summary {
	snap := ParseFile(filePath)
	return Summary{
		UserInputs:    snap.UserInputs,
		ModelSteps:    snap.ModelSteps,
		LastUser:      snap.LastUserStep(),
		LastAssistant: snap.LastAssistantText(1200),
		LastModel:     snap.LastModelStep(),
		PreviousModel: snap.PreviousModelStep(),
		CurrentEffort: snap.DetectCurrentEffort(modelName, executorHints),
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

func isExecutorModel(modelID string, hints []string) bool {
	low := strings.ToLower(modelID)
	for _, h := range hints {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "" && strings.Contains(low, h) {
			return true
		}
	}
	return false
}

func (s Snapshot) DetectCurrentEffort(modelName string, executorHints []string) CurrentEffort {
	if len(executorHints) == 0 {
		executorHints = []string{"hydrogen", "flash", "haiku", "mini"}
	}
	mn := strings.TrimSpace(modelName)
	var lastModel string
	if len(s.ModelSteps) > 0 {
		lastModel = s.ModelSteps[len(s.ModelSteps)-1].Model
	}

	recentFamilies := map[string]bool{}
	hasExecutorFamily := false
	start := len(s.ModelSteps) - 6
	if start < 0 {
		start = 0
	}
	for i := start; i < len(s.ModelSteps); i++ {
		if fam := effort.StripFromModelID(s.ModelSteps[i].Model); fam != "" {
			recentFamilies[fam] = true
			if isExecutorModel(fam, executorHints) {
				hasExecutorFamily = true
			}
		}
	}

	isOrch := strings.Contains(strings.ToLower(mn), "orchestrator") ||
		(len(recentFamilies) >= 2 && hasExecutorFamily)

	if !isOrch {
		modelID := lastModel
		if modelID == "" {
			modelID = mn
		}
		return CurrentEffort{
			IsOrchestrator: false,
			ModelID:        modelID,
			Effort:         effort.ExtractFromModelID(modelID),
		}
	}

	var executorModel, plannerModel string
	for i := len(s.ModelSteps) - 1; i >= 0; i-- {
		m := s.ModelSteps[i].Model
		if m == "" {
			continue
		}
		if isExecutorModel(m, executorHints) {
			if executorModel == "" {
				executorModel = m
			}
		} else if plannerModel == "" {
			plannerModel = m
		}
		if executorModel != "" && plannerModel != "" {
			break
		}
	}

	modelID := mn
	if modelID == "" {
		modelID = plannerModel
	}
	return CurrentEffort{
		IsOrchestrator: true,
		ModelID:        modelID,
		Effort:         effort.ExtractFromModelID(plannerModel),
		PlannerModel:   plannerModel,
		PlannerEffort:  effort.ExtractFromModelID(plannerModel),
		ExecutorModel:  executorModel,
		ExecutorEffort: effort.ExtractFromModelID(executorModel),
	}
}
