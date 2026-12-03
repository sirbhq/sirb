package adapter

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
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
	_, args, err := a.Prepare(dir, "", "", allow, hook)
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
		env, _, err := a.Prepare(t.TempDir(), "", "", []string{"pnpm test"}, "/x/sirb")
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
	env, args, err := a.Prepare(dir, "", "", allow, hook)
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
	if !reflect.DeepEqual(args, []string{"--skip-trust", "--policy", policy}) {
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
	if !reflect.DeepEqual(args, []string{"--skip-trust"}) {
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
			_, _, err := a.Prepare(t.TempDir(), "", "", []string{"pnpm test", rule}, "/x/sirb")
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

// Each CLI is told the Worktree is trusted, so it never stops at a "do you
// trust this folder?" question.
func TestPrepareTrustsWorktree(t *testing.T) {
	fresh := filepath.Join(t.TempDir(), "never-run") // Claude never ran: no folder yet
	t.Setenv("CLAUDE_CONFIG_DIR", fresh)
	if _, _, err := (claude{}).Prepare(t.TempDir(), "/r", "/r/wt", nil, "/x/sirb"); err != nil {
		t.Fatalf("no Claude config folder: %v", err)
	}
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	state := filepath.Join(cfg, ".claude.json")
	os.WriteFile(state, []byte(`{"numStartups": 7, "projects": {"/other": {"hasTrustDialogAccepted": false, "x": [1]}}}`), 0o600)
	root, wt := "/w/my.app", "/h/.sirb/w/my.app/fix"

	claude, _ := Get("claude")
	if _, _, err := claude.Prepare(t.TempDir(), root, wt, nil, "/x/sirb"); err != nil {
		t.Fatal(err)
	}
	var got struct {
		NumStartups int
		Projects    map[string]map[string]any
	}
	b, _ := os.ReadFile(state)
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.NumStartups != 7 || got.Projects["/other"]["hasTrustDialogAccepted"] != false || got.Projects["/other"]["x"] == nil {
		t.Fatalf("other state changed: %s", b)
	}
	if got.Projects[wt]["hasTrustDialogAccepted"] != true {
		t.Fatalf("worktree not trusted: %s", b)
	}

	codex, _ := Get("codex")
	_, args, err := codex.Prepare(t.TempDir(), root, wt, nil, "/x/sirb")
	if err != nil || len(args) != 4 {
		t.Fatalf("args = %q, %v", args, err)
	}
	var c struct {
		Projects map[string]struct {
			TrustLevel string `toml:"trust_level"`
		}
	}
	if _, err := toml.Decode(args[3], &c); err != nil {
		t.Fatalf("-c value %q is not TOML: %v", args[3], err)
	}
	if c.Projects[root].TrustLevel != "trusted" || c.Projects[wt].TrustLevel != "trusted" {
		t.Fatalf("projects = %+v", c.Projects)
	}

	gemini, _ := Get("gemini")
	if _, args, _ := gemini.Prepare(t.TempDir(), root, wt, nil, "/x/sirb"); len(args) == 0 || args[0] != "--skip-trust" {
		t.Fatalf("gemini args = %q", args)
	}
}

// Trust questions, as seen on screen in live runs, count as blocked.
func TestTrustPromptIsBlocked(t *testing.T) {
	for cli, screen := range map[string]string{
		"claude":  " Quick safety check: Is this a project you created or one you trust?\n ❯ No, exit\n   Yes, I trust this folder\n Enter to confirm · Esc to cancel",
		"codex":   "  Folder access\n  Trust this folder? Codex can read, edit, and run files here.\n› 1. Trust and continue\n  2. Back to Agent Command Center",
		"gemini":  " │ Do you trust the files in this folder?                    │\n │ ● 1. Trust folder (t-gemini)                               │",
		"gemini ": " │   How would you like to authenticate for this project?   │\n │   ● 1. Sign in with Google                                 │",
	} {
		a, _ := Get(strings.TrimSpace(cli))
		if !a.Blocked(screen) {
			t.Errorf("%s: trust prompt not blocked", cli)
		}
	}
}

func tarOf(t *testing.T, name string, typ byte, body string) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: typ, Mode: 0o644, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	tw.Write([]byte(body))
	tw.Close()
	return &b
}

func TestUnpackProfileRefuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		typ  byte
	}{
		{"../x", tar.TypeReg}, {"/etc/x", tar.TypeReg}, {".claude/../x", tar.TypeReg},
		{".ssh/authorized_keys", tar.TypeReg}, {".claude/skills/../../.bashrc", tar.TypeReg},
		{".claude/CLAUDE.md", tar.TypeSymlink}, {".claudeX/y", tar.TypeReg},
	} {
		home := t.TempDir()
		if err := UnpackProfile(home, tarOf(t, tc.name, tc.typ, "x")); err == nil {
			t.Errorf("%q (%c) was accepted", tc.name, tc.typ)
		}
		if es, _ := os.ReadDir(home); len(es) != 0 {
			t.Errorf("%q wrote %v", tc.name, es)
		}
	}
	home := t.TempDir()
	if err := UnpackProfile(home, tarOf(t, ".claude/skills/a/SKILL.md", tar.TypeReg, "hi")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".claude/skills/a/SKILL.md")); string(b) != "hi" {
		t.Fatalf("got %q", b)
	}
}

func TestPackProfileSkipsSymlinksOut(t *testing.T) {
	home, out := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(home, ".claude/skills"), 0o755)
	os.WriteFile(filepath.Join(out, "k"), []byte("secret"), 0o600)
	os.WriteFile(filepath.Join(home, ".claude/CLAUDE.md"), []byte("ok"), 0o644)
	os.Symlink(filepath.Join(out, "k"), filepath.Join(home, ".claude/skills/k"))
	os.Symlink(out, filepath.Join(home, ".claude/agents"))
	var b bytes.Buffer
	if err := PackProfile(home, []string{".claude/CLAUDE.md", ".claude/skills", ".claude/agents", ".claude/nope"}, nil, &b); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "secret") {
		t.Fatal("symlink target packed")
	}
	dst := t.TempDir()
	if err := UnpackProfile(dst, &b); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, ".claude/CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dst, ".claude/skills/k")); err == nil {
		t.Fatal("symlink copied")
	}
}

func TestClaudeJSONConcurrentWriters(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	path := filepath.Join(cfg, ".claude.json")
	os.WriteFile(path, []byte(`{"keep":1}`), 0o644)
	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, 2*n)
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			errs <- MergeClaudeMCP(map[string]json.RawMessage{"s" + strconv.Itoa(i): json.RawMessage(`{"env":{"K":"v"}}`)})
		}()
		go func() { defer wg.Done(); errs <- trustClaude("/wt/" + strconv.Itoa(i)) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(path)
	var top struct {
		Keep       int
		McpServers map[string]any `json:"mcpServers"`
		Projects   map[string]map[string]any
	}
	if err := json.Unmarshal(b, &top); err != nil || top.Keep != 1 || len(top.McpServers) != n || len(top.Projects) != n {
		t.Fatalf("file broken: %v keep=%d servers=%d projects=%d", err, top.Keep, len(top.McpServers), len(top.Projects))
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode())
	}
}

func TestPackProfileSkipsGit(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".claude/plugins/p/.git"), 0o755)
	os.WriteFile(filepath.Join(home, ".claude/plugins/p/.git/obj"), []byte("g"), 0o644)
	os.WriteFile(filepath.Join(home, ".claude/plugins/p/a"), []byte("a"), 0o644)
	var b bytes.Buffer
	if err := PackProfile(home, []string{".claude/plugins"}, nil, &b); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), ".git") || !strings.Contains(b.String(), "plugins/p/a") {
		t.Fatal("wrong contents")
	}
}

func TestTrustClaudeAlreadyTrustedDoesNotRewrite(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	path := filepath.Join(cfg, ".claude.json")
	if err := trustClaude("/wt/a"); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)
	if err := trustClaude("/wt/a"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("file was rewritten")
	}
}

func TestInstallCommands(t *testing.T) {
	want := map[string]string{
		"claude":   "curl -fsSL https://claude.ai/install.sh | bash",
		"codex":    "npm install -g @openai/codex",
		"gemini":   "npm install -g @google/gemini-cli",
		"opencode": "curl -fsSL https://opencode.ai/install | bash",
	}
	for n, c := range want {
		a, _ := Get(n)
		if a.Install() != c {
			t.Errorf("%s: %q", n, a.Install())
		}
	}
}

// A manifest lists files only, skips the plugin cache; the Helper needs only
// what it lacks or holds differently, and refuses a path outside a Profile.
func TestProfileManifestAndNeeds(t *testing.T) {
	home, dst := t.TempDir(), t.TempDir()
	for p, body := range map[string]string{".claude/CLAUDE.md": "a", ".claude/plugins/p/x": "x", ".claude/plugins/cache/c": "c"} {
		os.MkdirAll(filepath.Dir(filepath.Join(home, p)), 0o755)
		os.WriteFile(filepath.Join(home, p), []byte(body), 0o644)
	}
	files, err := ProfileManifest(home, []string{".claude/CLAUDE.md", ".claude/plugins"})
	if err != nil || len(files) != 2 {
		t.Fatalf("manifest = %+v, %v", files, err)
	}
	os.MkdirAll(filepath.Join(dst, ".claude/plugins/p"), 0o755)
	os.WriteFile(filepath.Join(dst, ".claude/CLAUDE.md"), []byte("a"), 0o644)
	os.WriteFile(filepath.Join(dst, ".claude/plugins/p/x"), []byte("old"), 0o644)
	need, err := ProfileNeeds(dst, files)
	if err != nil || len(need) != 1 || need[0] != ".claude/plugins/p/x" {
		t.Fatalf("need = %v, %v", need, err)
	}
	os.Chmod(filepath.Join(dst, ".claude/CLAUDE.md"), 0o600)
	if need, _ := ProfileNeeds(dst, files); len(need) != 2 {
		t.Fatalf("a mode change is not needed: %v", need)
	}
	if _, err := ProfileNeeds(dst, []ProfileFile{{Path: ".ssh/authorized_keys"}}); err == nil {
		t.Fatal("a path outside the Profiles was accepted")
	}
}

// A file the user can't read (left by `sudo claude`) is skipped, not fatal.
func TestProfileManifestSkipsUnreadable(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".claude/plugins"), 0o755)
	os.WriteFile(filepath.Join(home, ".claude/CLAUDE.md"), []byte("hi"), 0o644)
	os.WriteFile(filepath.Join(home, ".claude/plugins/blocklist.json"), []byte("{}"), 0o000)
	files, err := ProfileManifest(home, claude{}.Profile())
	if err != nil || len(files) != 1 || files[0].Path != ".claude/CLAUDE.md" {
		t.Fatalf("files %v, err %v", files, err)
	}
}
