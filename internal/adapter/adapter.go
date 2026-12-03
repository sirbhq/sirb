// Package adapter knows, per Agent CLI, how to launch it, translate
// Permission Rules into its own settings, wire sirb's hooks, and spot a
// permission prompt on its screen.
package adapter

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Adapter is one Agent CLI.
type Adapter interface {
	Name() string   // "claude", "codex", "gemini", "opencode"
	Binary() string // executable looked up on PATH
	// Install is the shell command that installs the CLI in user space.
	Install() string
	// Prepare writes files into dir (the Agent's .d dir) and returns extra
	// env and args. root is the Workspace's repo and worktree the Agent's
	// Worktree, which Prepare marks as trusted so the CLI never stops at a
	// "do you trust this folder?" question. allow holds the Workspace's
	// Permission Rules; hook is the absolute path to the running sirb binary.
	// It never adds a Provider Login: exec-agent does that.
	Prepare(dir, root, worktree string, allow []string, hook string) (env map[string]string, args []string, err error)
	// Command is the full argv: the binary, args (Prepare's), then the
	// resume flags or the task. The task never parses as a flag: it goes
	// after "--" or into the CLI's prompt flag as one "--flag=<task>" word.
	Command(task string, resume bool, args []string) []string
	// Profile is the home-relative paths of the user's CLI setup that follow
	// an Agent to a Machine, synced when present.
	Profile() []string
	Blocked(screen string) bool // fallback terminal watching
	HasHooks() bool             // true if Prepare wires hook for blocked/done/working
	CanPreApprove() bool        // true if Prepare turns Permission Rules into the CLI's own allow list
	// CountsSubAgents is true if the CLI's hooks report sub-agent start/stop
	// (subagent-start / subagent-stop), so Record.SubAgents means something.
	CountsSubAgents() bool
	// SaveSession returns the CLI's conversation files for worktree, keyed
	// by path relative to home, so the Agent can continue elsewhere.
	// ErrNoSession when the CLI keeps none sirb can move.
	SaveSession(home, worktree string) (map[string][]byte, error)
	// RestoreSession writes files (SaveSession's, from oldWorktree on
	// another home) under home where the CLI looks for newWorktree's
	// conversation, with oldWorktree as newWorktree inside them, so the
	// CLI's own resume finds it. ErrNoSession when the CLI can't be made to.
	RestoreSession(home, oldWorktree, newWorktree string, files map[string][]byte) error
}

var all = []Adapter{claude{}, codex{}, gemini{}, opencode{}}

// Get returns the adapter for an Agent CLI name.
func Get(name string) (Adapter, error) {
	names := make([]string, len(all))
	for i, a := range all {
		if a.Name() == name {
			return a, nil
		}
		names[i] = a.Name()
	}
	return nil, fmt.Errorf("unknown agent CLI %q (supported: %s)", name, strings.Join(names, ", "))
}

// screenLines is how much of the bottom of the screen Blocked looks at, so
// a prompt that has scrolled away doesn't count.
const screenLines = 15

// blockedBy reports whether any pattern matches the last screenLines
// non-empty lines of screen. Fixture provenance lines ("# source: ...") are
// ignored.
func blockedBy(patterns []*regexp.Regexp, screen string) bool {
	var lines []string
	for _, l := range strings.Split(screen, "\n") {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "# source:") {
			continue
		}
		lines = append(lines, l)
	}
	if len(lines) > screenLines {
		lines = lines[len(lines)-screenLines:]
	}
	tail := strings.Join(lines, "\n")
	for _, p := range patterns {
		if p.MatchString(tail) {
			return true
		}
	}
	return false
}

// hookCommand is the shell command line "<hook> hook <event>", with the sirb
// path single-quoted when it holds anything a shell would split or expand.
func hookCommand(hook, event string) string {
	return shellQuote(hook) + " hook " + event
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// checkRules rejects Permission Rules that can't be translated safely: empty
// ones, ones with "(" or ")", which would break Claude's Bash(...) syntax, and
// ones with "*" or "?", which OpenCode and Gemini would read as wildcards.
func checkRules(allow []string) error {
	for _, r := range allow {
		if strings.TrimSpace(r) == "" || strings.ContainsAny(r, "()*?") {
			return fmt.Errorf("permission rule %q is not allowed: it must be a non-empty command prefix without \"(\", \")\", \"*\" or \"?\"", r)
		}
	}
	return nil
}

// command builds bin, then args, then rest.
func command(bin string, args []string, rest ...string) []string {
	return append(append([]string{bin}, args...), rest...)
}

// afterDashes returns argv for a CLI whose prompt is its first positional:
// args, then "--" and the task, so a task like "-p hi" stays a prompt.
func afterDashes(bin string, args []string, task string) []string {
	if task == "" {
		return command(bin, args)
	}
	return command(bin, args, "--", task)
}

// hookGroup is one matcher group in the settings-file hook shape shared by
// Claude Code and Gemini CLI: {"matcher": ..., "hooks": [{"type": "command",
// "command": ...}]}.
type hookGroup struct {
	Matcher string        `json:"matcher,omitempty"`
	Hooks   []hookHandler `json:"hooks"`
}

type hookHandler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

func commandHook(matcher, hook, event string) []hookGroup {
	return []hookGroup{{Matcher: matcher, Hooks: []hookHandler{{Type: "command", Command: hookCommand(hook, event)}}}}
}

// writeJSON writes v as indented JSON to dir/name and returns the path.
func writeJSON(dir, name string, v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	return writeFile(dir, name, append(b, '\n'))
}

func writeFile(dir, name string, b []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	return path, os.WriteFile(path, b, 0o600)
}

// All is every supported Agent CLI.
func All() []Adapter { return all }
