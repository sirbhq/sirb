// Claude Code adapter. Checked 2026-11-23 against claude 2.1.318 (`claude
// --help`, `strings` of the binary) and the docs:
//
//   - Allow list: `permissions.allow` in a settings file. Bash rules are
//     `Bash(<prefix>:*)`; the docs say "The `:*` suffix is an equivalent way to
//     write a trailing wildcard, so `Bash(ls:*)` matches the same commands as
//     `Bash(ls *)`". Without rules Bash asks by default, so no rules = no
//     `permissions` key. https://code.claude.com/docs/en/permissions
//   - Settings file: `--settings <file-or-json>` ("Path to a settings JSON
//     file or a JSON string", `claude --help`). It sits above user/project
//     settings and list keys (permissions.allow, hooks) merge with them.
//     https://code.claude.com/docs/en/settings
//   - Hooks: `{"hooks": {"<Event>": [{"matcher": "...", "hooks": [{"type":
//     "command", "command": "..."}]}]}}`. Shell-form commands run through
//     `sh -c`, so the sirb path is shell-quoted. UserPromptSubmit and Stop take
//     no matcher. Notification matcher `permission_prompt` exists.
//     SubagentStart / SubagentStop exist ("When a subagent is spawned" /
//     "finishes"). https://code.claude.com/docs/en/hooks
//     Deviation from the plan: the sub-agent tool is now named `Agent`, not
//     `Task` (permission rules are `Agent(Explore)`), so a PreToolUse matcher
//     of `Task` would never fire; SubagentStart is used for subagent-start.
//   - Resume: `-c, --continue  Continue the most recent conversation in the
//     current directory` (`claude --help`).
//   - Task: the `[prompt]` positional, after `--` so a task like "-p hi" is
//     not an option (checked 2026-11-24: `claude -p ... -- "-p hi"` sends
//     "-p hi" as the prompt; without `--` it is parsed as flags).
//   - Login env: CLAUDE_CODE_OAUTH_TOKEN (set later by exec-agent, never here).
//   - Blocked strings (strings of claude 2.1.318): "Do you want to proceed?",
//     "Do you want to make this edit to", "Do you want to create",
//     "No, and tell Claude what to do differently (esc)", and the folder trust
//     dialog's "Yes, I trust this folder". Working shows "esc to interrupt".
package adapter

import "regexp"

type claude struct{}

func (claude) Name() string          { return "claude" }
func (claude) Binary() string        { return "claude" }
func (claude) HasHooks() bool        { return true }
func (claude) CountsSubAgents() bool { return true }
func (claude) CanPreApprove() bool   { return true }

type claudeSettings struct {
	Permissions *claudePermissions     `json:"permissions,omitempty"`
	Hooks       map[string][]hookGroup `json:"hooks"`
}

type claudePermissions struct {
	Allow []string `json:"allow"`
}

func (claude) Prepare(dir string, allow []string, hook string) (map[string]string, []string, error) {
	if err := checkRules(allow); err != nil {
		return nil, nil, err
	}
	s := claudeSettings{Hooks: map[string][]hookGroup{
		"UserPromptSubmit": commandHook("", hook, "working"),
		"PostToolUse":      commandHook("*", hook, "working"),
		"Notification":     commandHook("permission_prompt", hook, "blocked"),
		"Stop":             commandHook("", hook, "done"),
		"SubagentStart":    commandHook("", hook, "subagent-start"),
		"SubagentStop":     commandHook("", hook, "subagent-stop"),
	}}
	if len(allow) > 0 {
		s.Permissions = &claudePermissions{}
		for _, r := range allow {
			s.Permissions.Allow = append(s.Permissions.Allow, "Bash("+r+":*)")
		}
	}
	path, err := writeJSON(dir, "claude-settings.json", s)
	if err != nil {
		return nil, nil, err
	}
	return nil, []string{"--settings", path}, nil
}

func (claude) Command(task string, resume bool, args []string) []string {
	if resume {
		return append([]string{"claude", "--continue"}, args...)
	}
	return afterDashes("claude", args, task)
}

var claudeBlocked = []*regexp.Regexp{
	regexp.MustCompile(`Do you want to (proceed|make this edit|create|allow)`),
	regexp.MustCompile(`No, and tell Claude what to do differently`),
	regexp.MustCompile(`Yes, I trust this folder`),
}

func (claude) Blocked(screen string) bool { return blockedBy(claudeBlocked, screen) }
