package transcript

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
)

var (
	effortSuffixRe = regexp.MustCompile(`(?i)-(low|medium|high|xhigh|max)$`)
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

func ExtractEffortFromModelID(modelID string) string {
	m := effortSuffixRe.FindStringSubmatch(strings.TrimSpace(modelID))
	if len(m) < 2 {
		return ""
	}
	return strings.ToLower(m[1])
}

func StripEffortFromModelID(modelID string) string {
	return effortSuffixRe.ReplaceAllString(strings.TrimSpace(modelID), "")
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

func (s Snapshot) DetectCurrentEffort(modelName string) CurrentEffort {
	mn := strings.TrimSpace(modelName)
	var lastModel string
	if len(s.ModelSteps) > 0 {
		lastModel = s.ModelSteps[len(s.ModelSteps)-1].Model
	}

	recentFamilies := map[string]bool{}
	start := len(s.ModelSteps) - 6
	if start < 0 {
		start = 0
	}
	for i := start; i < len(s.ModelSteps); i++ {
		if fam := StripEffortFromModelID(s.ModelSteps[i].Model); fam != "" {
			recentFamilies[fam] = true
		}
	}

	isOrch := strings.Contains(strings.ToLower(mn), "orchestrator") ||
		(len(recentFamilies) >= 2 && recentFamilies["gemini-4-hydrogen"])

	if !isOrch {
		modelID := lastModel
		if modelID == "" {
			modelID = mn
		}
		return CurrentEffort{
			IsOrchestrator: false,
			ModelID:        modelID,
			Effort:         ExtractEffortFromModelID(modelID),
		}
	}

	var executorModel, plannerModel string
	for i := len(s.ModelSteps) - 1; i >= 0; i-- {
		m := s.ModelSteps[i].Model
		if m == "" {
			continue
		}
		if strings.Contains(strings.ToLower(m), "hydrogen") {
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

	lowMN := strings.ToLower(mn)
	if plannerModel == "" {
		switch {
		case strings.Contains(lowMN, "orchestrator-neon"):
			plannerModel = "gemini-4-neon-high"
		case strings.Contains(lowMN, "orchestrator-argon"):
			plannerModel = "gemini-4-argon-high"
		case strings.Contains(lowMN, "orchestrator"):
			plannerModel = "gemini-4-carbon-high"
		}
	}

	modelID := mn
	if modelID == "" {
		modelID = plannerModel
	}
	return CurrentEffort{
		IsOrchestrator: true,
		ModelID:        modelID,
		Effort:         ExtractEffortFromModelID(plannerModel),
		PlannerModel:   plannerModel,
		PlannerEffort:  ExtractEffortFromModelID(plannerModel),
		ExecutorModel:  executorModel,
		ExecutorEffort: ExtractEffortFromModelID(executorModel),
	}
}
