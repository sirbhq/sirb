package adapter

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func readClaudeSettings(t *testing.T, allow []string, hook string) (map[string]any, []string) {
	t.Helper()
	a, err := Get("claude")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	_, args, err := a.Prepare(dir, allow, hook)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "claude-settings.json")
	if !reflect.DeepEqual(args, []string{"--settings", path}) {
		t.Fatalf("args = %q", args)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s, args
}

func settingsHook(t *testing.T, s map[string]any, event string) string {
	t.Helper()
	groups := s["hooks"].(map[string]any)[event].([]any)
	return groups[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"].(string)
}

func TestClaudeSettings(t *testing.T) {
	s, _ := readClaudeSettings(t, []string{"pnpm test", "git commit"}, "/x/sirb")
	allow := s["permissions"].(map[string]any)["allow"].([]any)
	if !reflect.DeepEqual(allow, []any{"Bash(pnpm test:*)", "Bash(git commit:*)"}) {
		t.Fatalf("permissions.allow = %v", allow)
	}
	if got := settingsHook(t, s, "Stop"); got != "/x/sirb hook done" {
		t.Fatalf("Stop hook = %q", got)
	}
	n := s["hooks"].(map[string]any)["Notification"].([]any)[0].(map[string]any)
	if n["matcher"] != "permission_prompt" || settingsHook(t, s, "Notification") != "/x/sirb hook blocked" {
		t.Fatalf("Notification hook = %v", n)
	}
}

func TestClaudeNoRules(t *testing.T) {
	s, _ := readClaudeSettings(t, nil, "/x/sirb")
	if _, ok := s["permissions"]; ok {
		t.Fatalf("permissions key present with no rules: %v", s["permissions"])
	}
}

func TestHookPathWithSpaces(t *testing.T) {
	s, _ := readClaudeSettings(t, nil, "/Users/a b/it's/sirb")
	if got, want := settingsHook(t, s, "Stop"), `'/Users/a b/it'\''s/sirb' hook done`; got != want {
		t.Fatalf("Stop hook = %q, want %q", got, want)
	}
}

func TestPrepareNeverLeaksLogin(t *testing.T) {
	for _, name := range []string{"claude", "codex", "gemini", "opencode"} {
		a, _ := Get(name)
		env, _, err := a.Prepare(t.TempDir(), []string{"pnpm test"}, "/x/sirb")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for k := range env {
			if strings.Contains(k, "KEY") || strings.Contains(k, "TOKEN") {
				t.Errorf("%s: Prepare set login-like env %s", name, k)
			}
		}
	}
}

func TestBlockedFixtures(t *testing.T) {
	for _, name := range []string{"claude", "codex", "gemini", "opencode"} {
		a, err := Get(name)
		if err != nil {
			t.Fatal(err)
		}
		for file, want := range map[string]bool{name + "-blocked.txt": true, name + "-working.txt": false} {
			b, err := os.ReadFile(filepath.Join("testdata", file))
			if err != nil {
				t.Fatal(err)
			}
			if got := a.Blocked(string(b)); got != want {
				t.Errorf("%s.Blocked(%s) = %v, want %v", name, file, got, want)
			}
		}
	}
}

func TestBlockedIgnoresOldScrollback(t *testing.T) {
	a, _ := Get("claude")
	screen := " Do you want to proceed?\n" + strings.Repeat("⏺ working on it\n", 15) + "✻ Thinking… (esc to interrupt)\n"
	if a.Blocked(screen) {
		t.Fatal("prompt older than the last 15 non-empty lines counted as blocked")
	}
}

func TestGetUnknown(t *testing.T) {
	_, err := Get("aider")
	want := `unknown agent CLI "aider" (supported: claude, codex, gemini, opencode)`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
}

// loginLike reports text that looks like a Provider Login env var name.
var loginLike = regexp.MustCompile(`(?i)(API_KEY|TOKEN|SECRET|PASSWORD|OAUTH)`)

// prepare runs Prepare in a fresh dir and fails the test if any env, arg or
// written file mentions something login-like.
func prepare(t *testing.T, name string, allow []string, hook string) (string, map[string]string, []string) {
	t.Helper()
	a, err := Get(name)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	env, args, err := a.Prepare(dir, allow, hook)
	if err != nil {
		t.Fatalf("%s.Prepare: %v", name, err)
	}
	var all []string
	for k, v := range env {
		all = append(all, k, v)
	}
	all = append(all, args...)
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, string(b))
	}
	for _, s := range all {
		if m := loginLike.FindString(s); m != "" {
			t.Errorf("%s.Prepare output contains login-like %q", name, m)
		}
	}
	return dir, env, args
}

func TestCodexPrepare(t *testing.T) {
	dir, env, args := prepare(t, "codex", []string{"pnpm test"}, `/Users/a b/"q"/sirb`)
	if len(env) != 0 || len(args) != 2 || args[0] != "-c" {
		t.Fatalf("env = %v, args = %q", env, args)
	}
	var cfg struct{ Notify []string }
	if _, err := toml.Decode(args[1], &cfg); err != nil {
		t.Fatalf("-c value %q is not TOML: %v", args[1], err)
	}
	if want := []string{`/Users/a b/"q"/sirb`, "hook", "done"}; !reflect.DeepEqual(cfg.Notify, want) {
		t.Fatalf("notify = %q, want %q", cfg.Notify, want)
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatalf("codex Prepare wrote files: %v", files)
	}
}

func TestGeminiPrepare(t *testing.T) {
	dir, env, args := prepare(t, "gemini", []string{"pnpm test", `say "hi"`}, "/x/sirb")
	policy := filepath.Join(dir, "gemini-policy.toml")
	if !reflect.DeepEqual(args, []string{"--policy", policy}) {
		t.Fatalf("args = %q", args)
	}
	var p struct {
		Rule []struct {
			ToolName, CommandPrefix, Decision string
			Priority                          int
		}
	}
	if _, err := toml.DecodeFile(policy, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Rule) != 2 || p.Rule[1].CommandPrefix != `say "hi"` || p.Rule[0].ToolName != "run_shell_command" || p.Rule[0].Decision != "allow" {
		t.Fatalf("policy rules = %+v", p.Rule)
	}
	b, err := os.ReadFile(env["GEMINI_CLI_SYSTEM_DEFAULTS_PATH"])
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	if got := settingsHook(t, s, "AfterAgent"); got != "/x/sirb hook done" {
		t.Fatalf("AfterAgent hook = %q", got)
	}

	_, _, args = prepare(t, "gemini", nil, "/x/sirb")
	if len(args) != 0 {
		t.Fatalf("no rules gave args %q", args)
	}
}

func TestOpenCodePrepare(t *testing.T) {
	dir, env, args := prepare(t, "opencode", []string{"git", "pnpm test"}, "/x/sirb")
	if len(args) != 0 {
		t.Fatalf("args = %q", args)
	}
	content := env["OPENCODE_CONFIG_CONTENT"]
	var cfg struct {
		Permission struct{ Bash json.RawMessage }
		Plugin     []string
	}
	if err := json.Unmarshal([]byte(content), &cfg); err != nil {
		t.Fatalf("OPENCODE_CONFIG_CONTENT is not JSON: %v\n%s", err, content)
	}
	// Order matters (last matching rule wins), so decode the bash map as tokens.
	dec := json.NewDecoder(bytes.NewReader(cfg.Permission.Bash))
	dec.Token()
	var pairs []string
	for dec.More() {
		k, _ := dec.Token()
		v, _ := dec.Token()
		pairs = append(pairs, k.(string)+"="+v.(string))
	}
	want := []string{"*=ask", "git=allow", "git *=allow", "pnpm test=allow", "pnpm test *=allow"}
	if !reflect.DeepEqual(pairs, want) {
		t.Fatalf("bash rules = %q, want %q", pairs, want)
	}
	plugin := filepath.Join(dir, "sirb-opencode.js")
	if len(cfg.Plugin) != 1 || cfg.Plugin[0] != "file://"+plugin {
		t.Fatalf("plugin = %q, want file://%s", cfg.Plugin, plugin)
	}
	if b, err := os.ReadFile(plugin); err != nil || !strings.Contains(string(b), `const HOOK = "/x/sirb";`) {
		t.Fatalf("plugin file: %v\n%s", err, b)
	}
}

func TestRejectsBadRules(t *testing.T) {
	for _, name := range []string{"claude", "codex", "gemini", "opencode"} {
		a, _ := Get(name)
		for _, rule := range []string{"rm (x)", " ", "rm *", "ls ?"} {
			_, _, err := a.Prepare(t.TempDir(), []string{"pnpm test", rule}, "/x/sirb")
			if err == nil || !strings.Contains(err.Error(), strconv.Quote(rule)) {
				t.Errorf("%s.Prepare(%q) err = %v, want one naming the rule", name, rule, err)
			}
		}
	}
}

func TestCanPreApprove(t *testing.T) {
	want := map[string]bool{"claude": true, "gemini": true, "opencode": true, "codex": false}
	for name, w := range want {
		a, err := Get(name)
		if err != nil {
			t.Fatal(err)
		}
		if a.CanPreApprove() != w {
			t.Errorf("%s CanPreApprove = %v, want %v", name, a.CanPreApprove(), w)
		}
	}
}

// OpenCode's plugin fires subagent-start/stop for child sessions; Gemini has
// no sub-agent hook event and Codex has no hooks.
func TestCountsSubAgents(t *testing.T) {
	want := map[string]bool{"claude": true, "opencode": true, "gemini": false, "codex": false}
	for name, w := range want {
		a, err := Get(name)
		if err != nil {
			t.Fatal(err)
		}
		if a.CountsSubAgents() != w {
			t.Errorf("%s CountsSubAgents = %v, want %v", name, a.CountsSubAgents(), w)
		}
	}
}

// A task that looks like a flag must reach the CLI as the prompt, never as
// an option: Prepare's args come first, then the task behind "--" (or in the
// CLI's own prompt flag).
func TestCommandTaskNeverAFlag(t *testing.T) {
	args := []string{"--opt", "v"}
	for _, task := range []string{"-p hi", "--help me"} {
		want := map[string][]string{
			"claude":   {"claude", "--opt", "v", "--", task},
			"codex":    {"codex", "--opt", "v", "--", task},
			"gemini":   {"gemini", "--opt", "v", "--prompt-interactive=" + task},
			"opencode": {"opencode", "--opt", "v", "--prompt=" + task},
		}
		for name, w := range want {
			a, _ := Get(name)
			if got := a.Command(task, false, args); !reflect.DeepEqual(got, w) {
				t.Errorf("%s.Command(%q) = %q, want %q", name, task, got, w)
			}
		}
	}
}

func TestCommandResumeAndNoTask(t *testing.T) {
	args := []string{"--opt", "v"}
	cases := map[string][2][]string{ // resume, no task
		"claude":   {{"claude", "--continue", "--opt", "v"}, {"claude", "--opt", "v"}},
		"codex":    {{"codex", "resume", "--last", "--opt", "v"}, {"codex", "--opt", "v"}},
		"gemini":   {{"gemini", "--resume", "latest", "--opt", "v"}, {"gemini", "--opt", "v"}},
		"opencode": {{"opencode", "--continue", "--opt", "v"}, {"opencode", "--opt", "v"}},
	}
	for name, w := range cases {
		a, _ := Get(name)
		if got := a.Command("task", true, args); !reflect.DeepEqual(got, w[0]) {
			t.Errorf("%s resume = %q, want %q", name, got, w[0])
		}
		if got := a.Command("", false, args); !reflect.DeepEqual(got, w[1]) {
			t.Errorf("%s no task = %q, want %q", name, got, w[1])
		}
	}
}
