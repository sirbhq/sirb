// Codex adapter. Codex is not installed here; checked 2026-11-23 against the
// docs and the openai/codex source (main branch):
//
//   - Allow list: none sirb can set per Agent. Codex's per-command rules are
//     `prefix_rule(...)` in `.rules` files under `rules/` next to a config
//     layer (`~/.codex/rules/`, or `<repo>/.codex/rules/` once the project is
//     trusted); there is no CLI flag, `-c` key or env var to load them from
//     another path. https://learn.chatgpt.com/docs/agent-configuration/rules
//     So Permission Rules are not passed and `sirb new` prints the
//     "can't pre-approve commands" note (spec §7.8).
//   - Hooks: Codex has lifecycle hooks (`[hooks]`, `features.hooks`), but
//     hooks from `-c` overrides come from the SessionFlags layer and run only
//     once the user has trusted them, unless `--dangerously-bypass-hook-trust`
//     is passed, which would also run every other untrusted hook
//     (codex-rs/hooks/src/engine/discovery.rs, codex-rs/utils/cli/src/
//     shared_options.rs). Not used.
//   - Notify: `notify` (array<string>) is spawned directly, no shell, with a
//     JSON `agent-turn-complete` payload appended as the last argument
//     (codex-rs/hooks/src/legacy_notify.rs,
//     https://learn.chatgpt.com/docs/config-file/config-reference). Wired as
//     `-c notify=["<sirb>","hook","done"]` for `done`; `blocked` and `working`
//     come from terminal watching, so HasHooks is false.
//   - Task: the `[PROMPT]` positional (codex-rs/tui/src/cli.rs, a plain clap
//     arg, so clap's `--` ends options), after `--`.
//   - Resume: `codex resume --last` ("use --last to continue the most recent",
//     codex-rs/cli/src/main.rs).
//   - Login env: OPENAI_API_KEY or CODEX_API_KEY (codex-rs/login/src/auth/
//     manager.rs); set later by exec-agent, never here.
//   - Blocked strings (codex-rs/tui snapshots approval_modal_exec,
//     approval_modal_patch): "Would you like to run the following command?",
//     "Would you like to make the following edits?", "Press enter to confirm
//     or esc to cancel". Working shows "• Working (0s • esc to interrupt)".
//   - Conversation (checked 2026-11-26 on codex-cli 0.172.0, names and the
//     first line's keys only): ~/.codex/sessions/YYYY/MM/DD/
//     rollout-<time>-<uuid>.jsonl, first line `{"type":"session_meta",
//     "payload":{"cwd":...}}`. Codex also keeps state_5.sqlite and
//     session_index.jsonl; whether `resume --last` needs them is Task 11's.
package adapter

import (
	"encoding/json"
	"regexp"
	"strings"
)

type codex struct{}

func (codex) Name() string          { return "codex" }
func (codex) Binary() string        { return "codex" }
func (codex) Install() string       { return "npm install -g @openai/codex" }
func (codex) HasHooks() bool        { return false }
func (codex) CountsSubAgents() bool { return false }
func (codex) CanPreApprove() bool   { return false }

func (codex) Prepare(dir, root, worktree string, allow []string, hook string) (map[string]string, []string, error) {
	if err := checkRules(allow); err != nil {
		return nil, nil, err
	}
	// The -c value is parsed as TOML; JSON strings are valid TOML basic strings.
	var items []string
	for _, s := range []string{hook, "hook", "done"} {
		b, err := json.Marshal(s)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, string(b))
	}
	// Codex trusts a Worktree through its repo root. A dotted -c key would be
	// split at the dots in the path, so the whole table is one TOML value;
	// it lasts for this session and is never saved.
	var trust []string
	for _, p := range []string{root, worktree} {
		if p == "" {
			continue
		}
		q, err := json.Marshal(p) // a JSON string is a valid TOML basic string
		if err != nil {
			return nil, nil, err
		}
		trust = append(trust, string(q)+`={trust_level="trusted"}`)
	}
	args := []string{"-c", "notify=[" + strings.Join(items, ",") + "]"}
	if len(trust) > 0 {
		args = append(args, "-c", "projects={"+strings.Join(trust, ",")+"}")
	}
	return nil, args, nil
}

func (codex) Command(task string, resume bool, args []string) []string {
	if resume {
		return append([]string{"codex", "resume", "--last"}, args...)
	}
	return afterDashes("codex", args, task)
}

var codexBlocked = []*regexp.Regexp{
	regexp.MustCompile(`Would you like to (run the following command|make the following edits)`),
	regexp.MustCompile(`Press enter to confirm or esc to cancel`),
	regexp.MustCompile(`No, and tell Codex what to do differently`),
	regexp.MustCompile(`Trust this folder\?`),
}

func (codex) Blocked(screen string) bool { return blockedBy(codexBlocked, screen) }
