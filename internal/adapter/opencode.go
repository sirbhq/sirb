// OpenCode adapter. Checked 2026-11-23 against opencode 1.4.7 (`opencode
// --help`, `opencode debug config` / `debug agent build` with the env set,
// `strings` of the binary) and https://opencode.ai/docs/:
//
//   - Allow list: OPENCODE_CONFIG_CONTENT with
//     `{"permission":{"bash":{"*":"ask","<rule>":"allow","<rule> *":"allow",...}}}`.
//     Each rule gives an exact pattern plus "<rule> *" (the rule, a space,
//     anything), so `git` approves `git status` but not `gitk`; `*` matches
//     any characters, so a bare "<rule>*" would be a plain string prefix. `opencode
//     debug agent build` shows these become ordered rules and the last
//     matching rule wins, so "*":"ask" must come first; Prepare writes the
//     JSON in that order. Bash is allowed by default in OpenCode, so "*":"ask"
//     is always set: no rules = every command asks (spec §7.8).
//     https://opencode.ai/docs/permissions/ (now documents the V2 format;
//     1.4.7 still takes the V1 `permission.bash` map shown above).
//   - Hooks: OpenCode has no command hooks, but loads JS plugins listed in
//     config `plugin` (file:// URLs work: `debug config` lists the spec with
//     source OPENCODE_CONFIG_CONTENT). Prepare writes dir/sirb-opencode.js,
//     which spawns `<sirb> hook <event>` directly (no shell): chat.message and
//     tool.execute.after → working, event permission.asked → blocked,
//     permission.replied → working, session.idle → done, and for child
//     sessions (session.created with info.parentID) subagent-start /
//     subagent-stop on their session.idle. Event names confirmed in the 1.4.7
//     binary. https://opencode.ai/docs/plugins/
//   - Resume: `-c, --continue  continue the last session` (`opencode --help`).
//     The TUI's first positional is a project path, so the task goes in
//     `--prompt=<task>`: one word, so a task like "-p hi" is its value.
//   - Login env: provider keys such as ANTHROPIC_API_KEY / OPENAI_API_KEY; set
//     later by exec-agent, never here.
//   - Blocked strings (strings of opencode 1.4.7): "△ Permission required",
//     options "Allow once", "Allow always", "Reject". Working shows
//     "esc interrupt".
//   - Conversation (checked 2026-11-26 on opencode 1.4.7): sessions live
//     in an SQLite database, ~/.local/share/opencode/opencode.db, moved only
//     by `opencode export <id>` / `opencode import <file>`; no files keyed by
//     path, so SaveSession returns ErrNoSession.
package adapter

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

type opencode struct{}

func (opencode) Name() string          { return "opencode" }
func (opencode) Binary() string        { return "opencode" }
func (opencode) Install() string       { return "curl -fsSL https://opencode.ai/install | bash" }
func (opencode) HasHooks() bool        { return true }
func (opencode) CountsSubAgents() bool { return true }
func (opencode) CanPreApprove() bool   { return true }

const opencodePlugin = `// Written by sirb: reports this Agent's state with "sirb hook <event>".
import { spawn } from "node:child_process";

const HOOK = %s;
const children = new Set();

function fire(event) {
  try {
    spawn(HOOK, ["hook", event], { stdio: "ignore" }).on("error", () => {});
  } catch {}
}

export const SirbPlugin = async () => ({
  "chat.message": async () => fire("working"),
  "tool.execute.after": async () => fire("working"),
  event: async ({ event }) => {
    const p = event?.properties ?? {};
    switch (event?.type) {
      case "session.created":
        if (p.info?.parentID) {
          children.add(p.info.id);
          fire("subagent-start");
        }
        break;
      case "session.idle":
        if (children.delete(p.sessionID)) fire("subagent-stop");
        else fire("done");
        break;
      case "permission.asked":
        fire("blocked");
        break;
      case "permission.replied":
        fire("working");
        break;
    }
  },
});

export default { id: "sirb", server: SirbPlugin };
`

func (opencode) Prepare(dir, root, worktree string, allow []string, hook string) (map[string]string, []string, error) {
	if err := checkRules(allow); err != nil {
		return nil, nil, err
	}
	h, err := json.Marshal(hook)
	if err != nil {
		return nil, nil, err
	}
	plugin, err := writeFile(dir, "sirb-opencode.js", []byte(strings.Replace(opencodePlugin, "%s", string(h), 1)))
	if err != nil {
		return nil, nil, err
	}
	// Built by hand: map order matters (last matching rule wins).
	var b strings.Builder
	b.WriteString(`{"permission":{"bash":{"*":"ask"`)
	for _, r := range allow {
		for _, pat := range []string{r, r + " *"} {
			k, err := json.Marshal(pat)
			if err != nil {
				return nil, nil, err
			}
			b.WriteString("," + string(k) + `:"allow"`)
		}
	}
	u, err := json.Marshal((&url.URL{Scheme: "file", Path: plugin}).String())
	if err != nil {
		return nil, nil, err
	}
	b.WriteString(`}},"plugin":[` + string(u) + `]}`)
	return map[string]string{"OPENCODE_CONFIG_CONTENT": b.String()}, nil, nil
}

func (opencode) Command(task string, resume bool, args []string) []string {
	if resume {
		return append([]string{"opencode", "--continue"}, args...)
	}
	if task == "" {
		return command("opencode", args)
	}
	return command("opencode", args, "--prompt="+task)
}

var opencodeBlocked = []*regexp.Regexp{
	regexp.MustCompile(`Permission required`),
	regexp.MustCompile(`Allow once.*Allow always`),
}

func (opencode) Blocked(screen string) bool { return blockedBy(opencodeBlocked, screen) }
