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

	"github.com/local/agy-token-saving-mods/core/pkg/catalog"
	"github.com/local/agy-token-saving-mods/core/pkg/config"
	"github.com/local/agy-token-saving-mods/core/pkg/logx"
	"github.com/local/agy-token-saving-mods/core/pkg/spend"
)

var (
	retryableRe    = regexp.MustCompile(`(?i)(?:^|\D)(?:429|502|503|504)(?:\D|$)|rate.?limit|quota|overload|temporarily unavailable|capacity|timeout|timed out|ECONNRESET|ETIMEDOUT|unavailable|unknown model|model.*not found|not.?selectable|deprecated|invalid model|unsupported model`)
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
	LSAddress  string   `json:"lsAddress,omitempty"`
	CSRFToken  string   `json:"csrfToken,omitempty"`
}

type CompleteResult struct {
	Ok    bool         `json:"ok"`
	Model string       `json:"model"`
	Text  string       `json:"text"`
	Usage *spend.Usage `json:"usage,omitempty"`
	Error string       `json:"error,omitempty"`
}

// Client runs non-interactive helper model calls through the user's agy subscription.
type Client struct {
	cfg     *config.Service
	catalog *catalog.Service
	spend   *spend.Tracker
	logger  logx.Logger
	agyBin  string
}

func NewClient(cfg *config.Service, cat *catalog.Service, tracker *spend.Tracker, logger logx.Logger) *Client {
	return &Client{
		cfg:     cfg,
		catalog: cat,
		spend:   tracker,
		logger:  logger,
	}
}

func (c *Client) resolveAgyBin() string {
	if c.agyBin != "" {
		return c.agyBin
	}
	if envBin := strings.TrimSpace(os.Getenv("AGY_BIN")); envBin != "" {
		return envBin
	}
	return "agy"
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

// DeleteTempConversation cleans up ephemeral helper conversations via ConversationService.
func DeleteTempConversation(lsAddress, csrfToken, conversationID string) bool {
	addr := strings.TrimSpace(lsAddress)
	if addr == "" {
		addr = strings.TrimSpace(os.Getenv("ANTIGRAVITY_LS_ADDRESS"))
	}
	csrf := strings.TrimSpace(csrfToken)
	if csrf == "" {
		csrf = strings.TrimSpace(os.Getenv("ANTIGRAVITY_CSRF_TOKEN"))
	}
	if addr == "" || csrf == "" || conversationID == "" {
		return false
	}
	body, _ := json.Marshal(map[string]string{"conversationId": conversationID})
	req, err := http.NewRequest("POST", fmt.Sprintf("http://%s/product.v1.ConversationService/DeleteConversation", addr), bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("x-antigravity-csrf-token", csrf)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func runAgyPrint(ctx context.Context, agyBin string, args []string, timeout time.Duration) (int, string, string, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, agyBin, args...)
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

func (c *Client) Complete(ctx context.Context, in CompleteInput) CompleteResult {
	cfg := c.cfg.Load()
	if in.Role == "" {
		in.Role = "judge"
	}
	if in.TimeoutMs <= 0 {
		in.TimeoutMs = cfg.Helper.TimeoutMs
		if in.TimeoutMs <= 0 {
			in.TimeoutMs = 20_000
		}
	}
	if in.AgentName == "" {
		in.AgentName = cfg.Helper.AgentName
		if in.AgentName == "" {
			in.AgentName = "mods-helper"
		}
	}

	var list []string
	if len(in.Candidates) > 0 {
		list = append(list, in.Candidates...)
	} else {
		cat := c.catalog.Get(catalog.Options{BackgroundRefresh: true})
		list = c.catalog.ResolveRoleCandidates(in.Role, cfg, cat)
	}
	if in.Fallback != "" {
		found := false
		for _, cand := range list {
			if cand == in.Fallback {
				found = true
				break
			}
		}
		if !found {
			list = append(list, in.Fallback)
		}
	}

	if len(list) == 0 {
		return CompleteResult{Ok: false, Error: "no helper model candidates available"}
	}
	if len(list) > 6 {
		list = list[:6]
	}

	logFile := "mods-core.log"
	if in.Mod != "" {
		logFile = in.Mod + ".log"
	}
	c.logger.Debug(logFile, fmt.Sprintf("modelComplete(role=%s) candidates=%v", in.Role, list))

	agyBin := c.resolveAgyBin()
	secs := (in.TimeoutMs + 999) / 1000
	if secs < 5 {
		secs = 5
	}
	timeout := time.Duration(in.TimeoutMs+3000) * time.Millisecond

	useAgent := in.AgentName != ""
	var lastErr string

	for _, model := range list {
		start := time.Now()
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

		code, stdout, stderr, runErr := runAgyPrint(ctx, agyBin, buildArgs(useAgent), timeout)
		if code != 0 && useAgent && agentMissingRe.MatchString(stderr+stdout) {
			useAgent = false
			code, stdout, stderr, runErr = runAgyPrint(ctx, agyBin, buildArgs(false), timeout)
		}

		parsed := parseJSONOutput(stdout)
		if code == 0 && parsed != nil && parsed["status"] == "SUCCESS" {
			var usage spend.Usage
			if rawU, ok := parsed["usage"]; ok {
				b, _ := json.Marshal(rawU)
				_ = json.Unmarshal(b, &usage)
			}
			c.spend.Record(in.Mod, model, usage)
			if cid, _ := parsed["conversation_id"].(string); cid != "" {
				go DeleteTempConversation(in.LSAddress, in.CSRFToken, cid)
			}
			respText, _ := parsed["response"].(string)
			c.logger.Info(logFile, fmt.Sprintf("modelComplete(role=%s) ok model=%s latency=%dms in=%d out=%d",
				in.Role, model, time.Since(start).Milliseconds(), usage.InputTokens, usage.OutputTokens))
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
			c.logger.Warn(logFile, fmt.Sprintf("modelComplete(%s) non-retryable: %s", model, lastErr))
			break
		}
		c.logger.Warn(logFile, fmt.Sprintf("modelComplete(%s) retryable: %s", model, lastErr))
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
