// Gemini CLI adapter. Gemini CLI is not installed here; checked 2026-11-23
// against the google-gemini/gemini-cli source and docs (main branch):
//
//   - Allow list: `--allowed-tools` is "[DEPRECATED: Use Policy Engine
//     instead]" (packages/cli/src/config/config.ts). Instead Prepare writes a
//     policy file and passes `--policy <file>` ("Additional policy files or
//     directories to load"), one rule per Permission Rule:
//     `toolName = "run_shell_command"`, `commandPrefix = "<rule>"`,
//     `decision = "allow"`. commandPrefix is word-bounded: the prefix must be
//     followed by whitespace or the end of the command, so `git` doesn't
//     approve `gitk` (buildArgsPatterns / COMMAND_PREFIX_BOUNDARY in
//     packages/core/src/policy/utils.ts). Unlisted shell commands keep the default
//     `ask_user`. https://github.com/google-gemini/gemini-cli/blob/main/docs/reference/policy-engine.md
//     Deviation from the plan, which suggested --allowed-tools.
//   - Hooks: `{"hooks": {"<Event>": [{"matcher": "...", "hooks": [{"type":
//     "command", "command": "..."}]}]}}` in settings.json; commands run through
//     the user's shell, so the sirb path is shell-quoted. Events used:
//     BeforeAgent ("After user submits prompt") and AfterTool → working,
//     Notification ("Tool Permissions", the only notification_type) →
//     blocked, AfterAgent ("When agent loop ends") → done. Sub-agents have no
//     hook event, so they are not counted.
//     https://github.com/google-gemini/gemini-cli/blob/main/docs/hooks/index.md
//     The settings file reaches Gemini through GEMINI_CLI_SYSTEM_DEFAULTS_PATH,
//     the lowest-precedence settings layer; hook lists merge by concatenation
//     (packages/cli/src/config/settingsSchema.ts), so the user's own hooks
//     still run. Only project hooks need folder trust (hookRunner.ts).
//     Hook env is sanitised, but only names like *KEY*, *TOKEN*, *AUTH* are
//     dropped, so SIRB_AGENT reaches the hook
//     (packages/core/src/services/environmentSanitization.ts).
//     Hooks must print nothing or JSON on stdout.
//   - Task: `--prompt-interactive=<task>` ("Execute the provided prompt and
//     continue in interactive mode"), which is what the positional query
//     turns into (packages/cli/src/config/config.ts). Not the positional
//     after `--`: that yargs setup has no `populate--`, so it is unclear
//     whether `--` args reach the query. One `--flag=value` word keeps a
//     task like "-p hi" a value.
//   - Resume: `--resume latest` ("Use "latest" for most recent",
//     docs/cli/cli-reference.md).
//   - Login env: GEMINI_API_KEY (docs/get-started/authentication.mdx); set
//     later by exec-agent, never here.
//   - Blocked strings (packages/cli/src/ui/components/messages/__snapshots__/
//     ToolConfirmationMessage.test.tsx.snap): "Allow execution of [Shell]?",
//     "Do you want to proceed?", "1. Allow once", "3. No, suggest changes
//     (esc)". Working shows "(esc to cancel, 5s)" (LoadingIndicator).
//   - Conversation (checked 2026-11-26 on gemini 0.71.0, names only):
//     ~/.gemini/tmp/<project>/chats/, where <project> is a short name from
//     ~/.gemini/projects.json (not a hash) and <project>/.project_root holds
//     the cwd. No chat file existed to see its name; SaveSession takes all of
//     chats/ plus .project_root.
package adapter

import (
	"encoding/json"
	"regexp"
	"strings"
)

type gemini struct{}

func (gemini) Name() string    { return "gemini" }
func (gemini) Binary() string  { return "gemini" }
func (gemini) Install() string { return "npm install -g @google/gemini-cli" }

// HasHooks is false: Gemini CLI 0.71 skips a system defaults file unless
// root owns its folder, so the hooks Prepare writes never load. The screen
// decides, as for Codex.
// ponytail: hooks again via GEMINI_CLI_HOME (a per-Agent copy of ~/.gemini)
// if screen watching proves too coarse.
func (gemini) HasHooks() bool        { return false }
func (gemini) CountsSubAgents() bool { return false }
func (gemini) CanPreApprove() bool   { return true }

func (gemini) Prepare(dir, root, worktree string, allow []string, hook string) (map[string]string, []string, error) {
	if err := checkRules(allow); err != nil {
		return nil, nil, err
	}
	settings := map[string]any{"hooks": map[string][]hookGroup{
		"BeforeAgent":  commandHook("", hook, "working"),
		"AfterTool":    commandHook("*", hook, "working"),
		"Notification": commandHook("", hook, "blocked"),
		"AfterAgent":   commandHook("", hook, "done"),
	}}
	sp, err := writeJSON(dir, "gemini-settings.json", settings)
	if err != nil {
		return nil, nil, err
	}
	env := map[string]string{"GEMINI_CLI_SYSTEM_DEFAULTS_PATH": sp}
	args := []string{"--skip-trust"} // trust the Worktree for this session only
	if len(allow) == 0 {
		return env, args, nil
	}
	var b strings.Builder
	b.WriteString("# Permission Rules from .sirb.toml, written by sirb.\n")
	for _, r := range allow {
		q, err := json.Marshal(r) // a JSON string is a valid TOML basic string
		if err != nil {
			return nil, nil, err
		}
		b.WriteString("\n[[rule]]\ntoolName = \"run_shell_command\"\ncommandPrefix = " + string(q) + "\ndecision = \"allow\"\npriority = 100\n")
	}
	pp, err := writeFile(dir, "gemini-policy.toml", []byte(b.String()))
	if err != nil {
		return nil, nil, err
	}
	return env, append(args, "--policy", pp), nil
}

func (gemini) Command(task string, resume bool, args []string) []string {
	if resume {
		return append([]string{"gemini", "--resume", "latest"}, args...)
	}
	if task == "" {
		return command("gemini", args)
	}
	return command("gemini", args, "--prompt-interactive="+task)
}

var geminiBlocked = []*regexp.Regexp{
	regexp.MustCompile(`Allow execution of`),
	regexp.MustCompile(`Do you want to proceed\?`),
	regexp.MustCompile(`No, suggest changes \(esc\)`),
	regexp.MustCompile(`Do you trust the files in this folder\?`),
	regexp.MustCompile(`How would you like to authenticate`),
}

func (gemini) Blocked(screen string) bool { return blockedBy(geminiBlocked, screen) }
