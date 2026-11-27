package helper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/local/agy-token-saving-mods/core/internal/logx"
	"github.com/local/agy-token-saving-mods/core/internal/paths"
	"github.com/local/agy-token-saving-mods/core/internal/spend"
)

var (
	retryableRe    = regexp.MustCompile(`(?i)(?:^|\D)(?:429|502|503|504)(?:\D|$)|rate.?limit|quota|overload|temporarily unavailable|capacity|timeout|timed out|ECONNRESET|ETIMEDOUT|unavailable`)
	agentMissingRe = regexp.MustCompile(`(?i)agent.*not found|unknown agent|no such agent`)
)

type CompleteInput struct {
	Mod        string   `json:"mod"`
	Role       string   `json:"role"`
	Fallback   string   `json:"fallback"`
	Candidates []string `json:"candidates"`
	Prompt     string   `json:"prompt"`
	TimeoutMs  int      `json:"timeoutMs"`
	AgentName  string   `json:"agentName"`
}

type CompleteResult struct {
	Ok    bool         `json:"ok"`
	Model string       `json:"model"`
	Text  string       `json:"text"`
	Usage *spend.Usage `json:"usage,omitempty"`
	Error string       `json:"error,omitempty"`
}

func defaultCandidates(role string) []string {
	switch role {
	case "standard":
		return []string{"gemini-3.8-flash-medium", "gemini-4-hydrogen-medium"}
	default:
		return []string{"gemini-3.8-flash-low", "gemini-4-hydrogen-low"}
	}
}

func parseJSONOutput(stdout string) map[string]any {
	t := strings.TrimSpace(stdout)
	if t == "" {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(t), &out); err == nil {
		return out
	}
	if idx := strings.LastIndex(t, "{"); idx >= 0 {
		if err := json.Unmarshal([]byte(t[idx:]), &out); err == nil {
			return out
		}
	}
	return nil
}

func deleteTempConversation(conversationID string) {
	addr := os.Getenv("ANTIGRAVITY_LS_ADDRESS")
	csrf := os.Getenv("ANTIGRAVITY_CSRF_TOKEN")
	if addr == "" || csrf == "" || conversationID == "" {
		return
	}
	body, _ := json.Marshal(map[string]string{"conversationId": conversationID})
	req, err := http.NewRequest("POST", fmt.Sprintf("http://%s/product.v1.ConversationService/DeleteConversation", addr), bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("x-antigravity-csrf-token", csrf)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

func runAgyPrint(agyBin string, args []string, timeout time.Duration) (int, string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, agyBin, args...)
	cmd.Env = append(os.Environ(), "AGY_MODS_HELPER=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			code = 1
		}
	}
	return code, stdout.String(), stderr.String(), err
}

func Complete(p paths.Paths, in CompleteInput) CompleteResult {
	if in.Fallback == "" {
		in.Fallback = "gemini-3.8-flash-low"
	}
	if in.Role == "" {
		in.Role = "judge"
	}
	if in.TimeoutMs <= 0 {
		in.TimeoutMs = 20_000
	}
	if in.AgentName == "" {
		in.AgentName = "mods-helper"
	}

	var list []string
	if ov := strings.TrimSpace(os.Getenv("AGY_MODS_JUDGE_MODEL")); ov != "" {
		list = append(list, ov)
	}
	if len(in.Candidates) > 0 {
		list = append(list, in.Candidates...)
	} else {
		list = append(list, defaultCandidates(in.Role)...)
	}
	hasFallback := false
	for _, c := range list {
		if c == in.Fallback {
			hasFallback = true
			break
		}
	}
	if !hasFallback {
		list = append(list, in.Fallback)
	}
	if len(list) > 4 {
		list = list[:4]
	}

	agyBin := strings.TrimSpace(os.Getenv("AGY_BIN"))
	if agyBin == "" {
		agyBin = "agy"
	}
	secs := (in.TimeoutMs + 999) / 1000
	if secs < 5 {
		secs = 5
	}
	timeout := time.Duration(in.TimeoutMs+3000) * time.Millisecond

	useAgent := in.AgentName != ""
	var lastErr string

	for _, model := range list {
		buildArgs := func(withAgent bool) []string {
			var a []string
			if withAgent && in.AgentName != "" {
				a = append(a, "--agent", in.AgentName)
			}
			a = append(a,
				"--model", model,
				"--disable-slash-commands",
				"--output-format", "json",
				"--print-timeout", fmt.Sprintf("%ds", secs),
				"-p", in.Prompt,
			)
			return a
		}

		code, stdout, stderr, runErr := runAgyPrint(agyBin, buildArgs(useAgent), timeout)
		if code != 0 && useAgent && agentMissingRe.MatchString(stderr+stdout) {
			useAgent = false
			code, stdout, stderr, runErr = runAgyPrint(agyBin, buildArgs(false), timeout)
		}

		parsed := parseJSONOutput(stdout)
		if code == 0 && parsed != nil && parsed["status"] == "SUCCESS" {
			var usage spend.Usage
			if rawU, ok := parsed["usage"]; ok {
				b, _ := json.Marshal(rawU)
				_ = json.Unmarshal(b, &usage)
			}
			spend.Record(p, in.Mod, model, usage)
			if cid, _ := parsed["conversation_id"].(string); cid != "" {
				go deleteTempConversation(cid)
			}
			respText, _ := parsed["response"].(string)
			return CompleteResult{
				Ok:    true,
				Model: model,
				Text:  respText,
				Usage: &usage,
			}
		}

		if errStr, _ := parsed["error"].(string); errStr != "" {
			lastErr = errStr
		} else if strings.TrimSpace(stderr) != "" {
			lastErr = strings.TrimSpace(stderr)
		} else if runErr != nil {
			lastErr = runErr.Error()
		} else {
			lastErr = fmt.Sprintf("exit %d", code)
		}

		if !retryableRe.MatchString(lastErr) {
			logx.Log(p, in.Mod+".log", fmt.Sprintf("modelComplete(%s) non-retryable: %s", model, lastErr))
			break
		}
		logx.Log(p, in.Mod+".log", fmt.Sprintf("modelComplete(%s) retryable: %s", model, lastErr))
	}

	if lastErr == "" {
		lastErr = "helper failed"
	}
	return CompleteResult{
		Ok:    false,
		Model: list[0],
		Error: lastErr,
	}
}
