package commands

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/local/agy-token-saving-mods/core/pkg/logx"
	"github.com/local/agy-token-saving-mods/core/pkg/spend"
	"github.com/local/agy-token-saving-mods/core/pkg/switches"
)

var (
	slashCmdLineRe     = regexp.MustCompile(`^/([a-z0-9][a-z0-9_-]*(?::[a-z0-9][a-z0-9_-]*)?)(?:\s+(.*))?$`)
	userRequestBlockRe = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)
	additionalMetaRe   = regexp.MustCompile(`(?s)<ADDITIONAL_METADATA>.*$`)
)

// ExtractUserRequest unwraps Antigravity's <USER_REQUEST>...</USER_REQUEST> and strips trailing metadata.
func ExtractUserRequest(input string) string {
	if m := userRequestBlockRe.FindStringSubmatch(input); len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	return strings.TrimSpace(additionalMetaRe.ReplaceAllString(input, ""))
}

type CommandMatch struct {
	Name    string
	RawName string
	Args    []string
	RawArgs string
}

type CommandResult struct {
	Handled  bool   `json:"handled"`
	Markdown string `json:"markdown"`
	Title    string `json:"title,omitempty"`
}

type PluginDispatchFn func(ctx context.Context, cmd string, args []string, rawArgs string, event map[string]any) (CommandResult, error)

// ParseSlashCommand parses single-line `/cmd args...` or `/plugin:cmd args...` prompts (including <USER_REQUEST>-wrapped payloads).
func ParseSlashCommand(input string) (CommandMatch, bool) {
	trimmed := ExtractUserRequest(input)
	if !strings.HasPrefix(trimmed, "/") || strings.Contains(trimmed, "\n") {
		return CommandMatch{}, false
	}
	m := slashCmdLineRe.FindStringSubmatch(strings.ToLower(trimmed[:1]) + trimmed[1:])
	if len(m) < 2 {
		return CommandMatch{}, false
	}
	rawName := strings.ToLower(strings.TrimSpace(m[1]))
	name := rawName
	if idx := strings.LastIndexByte(rawName, ':'); idx >= 0 && idx < len(rawName)-1 {
		name = rawName[idx+1:]
	}
	rawArgs := ""
	if len(m) >= 3 {
		rawArgs = strings.TrimSpace(m[2])
	}
	var args []string
	if rawArgs != "" {
		args = strings.Fields(rawArgs)
	}
	return CommandMatch{
		Name:    name,
		RawName: rawName,
		Args:    args,
		RawArgs: rawArgs,
	}, true
}

// Router executes built-in (/mods) and plugin-registered local slash commands without invoking an LLM.
type Router struct {
	sw       *switches.Switchboard
	spend    *spend.Tracker
	logger   logx.Logger
	modFiles func() []string
}

func NewRouter(sw *switches.Switchboard, tracker *spend.Tracker, logger logx.Logger, modFilesFn func() []string) *Router {
	return &Router{
		sw:       sw,
		spend:    tracker,
		logger:   logger,
		modFiles: modFilesFn,
	}
}

func (r *Router) TryHandle(
	ctx context.Context,
	input string,
	event map[string]any,
	registeredCommands map[string]bool,
	callPlugin PluginDispatchFn,
) (CommandResult, bool) {
	match, ok := ParseSlashCommand(input)
	if !ok {
		return CommandResult{}, false
	}

	if match.Name == "mods" {
		return r.handleBuiltInMods(match.Args), true
	}

	if registeredCommands[match.Name] && callPlugin != nil {
		res, err := callPlugin(ctx, match.Name, match.Args, match.RawArgs, event)
		if err != nil {
			r.logger.Warn("mods-core.log", fmt.Sprintf("local command /%s failed: %v", match.Name, err))
			return CommandResult{
				Handled:  true,
				Title:    fmt.Sprintf("⚡ /%s", match.Name),
				Markdown: fmt.Sprintf("Command `/%s` failed: %v", match.Name, err),
			}, true
		}
		if res.Handled || res.Markdown != "" {
			if res.Title == "" {
				res.Title = fmt.Sprintf("⚡ /%s (local)", match.Name)
			}
			res.Handled = true
			return res, true
		}
	}

	return CommandResult{}, false
}

func (r *Router) handleBuiltInMods(args []string) CommandResult {
	sub := "status"
	target := ""
	if len(args) > 0 {
		sub = strings.ToLower(args[0])
	}
	if len(args) > 1 {
		target = strings.TrimSpace(args[1])
	}

	switch {
	case sub == "on" && target != "":
		if err := r.sw.Write(map[string]any{target: nil}); err != nil {
			return CommandResult{Handled: true, Title: "⚡ /mods on", Markdown: fmt.Sprintf("Error enabling `%s`: %v", target, err)}
		}
		return CommandResult{Handled: true, Title: "⚡ /mods on", Markdown: fmt.Sprintf("Mod `%s` enabled.", target)}

	case sub == "off" && target != "":
		if err := r.sw.Write(map[string]any{target: false}); err != nil {
			return CommandResult{Handled: true, Title: "⚡ /mods off", Markdown: fmt.Sprintf("Error disabling `%s`: %v", target, err)}
		}
		return CommandResult{Handled: true, Title: "⚡ /mods off", Markdown: fmt.Sprintf("Mod `%s` disabled.", target)}

	case sub == "spend":
		s := r.spend.Summary()
		var lines []string
		lines = append(lines, "**Helper model spend (Today):**")
		if len(s.Today) == 0 {
			lines = append(lines, "- (none)")
		} else {
			for _, row := range s.Today {
				lines = append(lines, fmt.Sprintf("- `%s` | %s: %d calls, %d in / %d out (~$%.4f)", row.Mod, row.Model, row.Calls, row.In, row.Out, row.USD))
			}
		}
		lines = append(lines, "", "**Last 7 days:**")
		if len(s.Week) == 0 {
			lines = append(lines, "- (none)")
		} else {
			for _, row := range s.Week {
				lines = append(lines, fmt.Sprintf("- `%s` | %s: %d calls, %d in / %d out (~$%.4f)", row.Mod, row.Model, row.Calls, row.In, row.Out, row.USD))
			}
		}
		return CommandResult{Handled: true, Title: "⚡ /mods spend", Markdown: strings.Join(lines, "\n")}

	case sub == "logs":
		file := "effort-optimizer.log"
		if target != "" {
			if strings.HasSuffix(target, ".log") {
				file = target
			} else {
				file = target + ".log"
			}
		}
		tail, err := r.logger.ReadTail(file, 20)
		if err != nil {
			return CommandResult{Handled: true, Title: "⚡ /mods logs", Markdown: fmt.Sprintf("No log entries yet for `%s`.", file)}
		}
		return CommandResult{Handled: true, Title: "⚡ /mods logs", Markdown: "```text\n" + strings.Join(tail, "\n") + "\n```"}

	default:
		sw := r.sw.SafeRead()
		files := r.modFiles()
		var lines []string
		lines = append(lines, fmt.Sprintf("**Mods** (`%s`):", r.sw.FilePath()))
		if len(files) == 0 {
			lines = append(lines, "- (no modules found)")
		}
		for _, f := range files {
			name := filepath.Base(filepath.Dir(f))
			stateStr := "on"
			if switches.IsOff(sw, name) {
				stateStr = "off"
			}
			lines = append(lines, fmt.Sprintf("- `%s`: **%s**", name, stateStr))
		}
		lines = append(lines, "", "Commands: `/mods status | on <mod> | off <mod> | spend | logs [mod]`")
		return CommandResult{Handled: true, Title: "⚡ /mods status", Markdown: strings.Join(lines, "\n")}
	}
}
