package agent

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/logins"
	"github.com/sirbhq/sirb/internal/testenv"
	"github.com/sirbhq/sirb/internal/tmux"
	"github.com/sirbhq/sirb/internal/usage"
	"github.com/sirbhq/sirb/internal/workspace"
)

var sirbBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "sirb-bin-")
	if err != nil {
		panic(err)
	}
	sirbBin = filepath.Join(dir, "sirb")
	b := exec.Command("go", "build", "-o", sirbBin, "../../cmd/sirb")
	if out, err := b.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build sirb: %v\n%s", err, out)
		os.Exit(1)
	}
	laptopStatus = func() (usage.MachineStatus, error) { return usage.MachineStatus{MemAvailGB: 32}, nil } // never depend on this machine's load
	code := testenv.Main(m)
	os.RemoveAll(dir)
	os.Exit(code)
}

// env is one end-to-end fixture: a git repo, SIRB_HOME, a fake claude first on
// PATH, and a tmux server on a private socket.
type env struct {
	root string
	tm   *tmux.Client
}

func sh(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command(args[0], args[1:]...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newEnv(t *testing.T) *env {
	t.Helper()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	t.Setenv("SIRB_HOME", home)
	// The tmux server, and every hook its panes run, inherit this: no test
	// reads the real home (Agent CLI conversations, ~/.gitconfig).
	t.Setenv("HOME", filepath.Join(tmp, "user"))
	gitIdentity(t)
	suffix := fmt.Sprintf("%d", rand.Int63())
	t.Setenv("SIRB_KEYCHAIN_SERVICE", "sirb-test-"+suffix)

	bin := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := "#!/bin/sh\necho \"ARGV: $0 $*\"\necho \"TOKENLEN: ${#CLAUDE_CODE_OAUTH_TOKEN}\"\necho \"SOCKET: $SIRB_TMUX_SOCKET\"\n\"$SIRB_BIN\" hook done\nsleep 60\n"
	writeFile(t, filepath.Join(bin, "claude"), fake, 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	if err := os.MkdirAll(filepath.Join(tmp, "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(filepath.Join(tmp, "repo"))
	if err != nil {
		t.Fatal(err)
	}
	sh(t, root, "git", "init", "-q", "-b", "main")
	sh(t, root, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")

	tm := &tmux.Client{Socket: "sirb-test-" + suffix, ConfPath: filepath.Join(tmp, "tmux.conf")}
	if err := tm.Ensure(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tm.Run("kill-server") })
	return &env{root: root, tm: tm}
}

func (e *env) start(t *testing.T, task string) Record {
	t.Helper()
	r, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: task, Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *env) waitCapture(t *testing.T, r Record, want string) string {
	t.Helper()
	var got string
	deadline := time.Now().Add(15 * time.Second) // slow on a loaded Mac
	for time.Now().Before(deadline) {
		got, _ = e.tm.Capture(r.PaneID, 50)
		got = strings.ReplaceAll(got, "\n", "") // long paths wrap at the pane's width
		if strings.Contains(got, want) {
			return got
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("pane never showed %q; last capture:\n%s", want, got)
	return ""
}

func setLogin(t *testing.T, secret string) {
	t.Helper()
	// newEnv points HOME at a temp dir, where macOS has no default keychain:
	// saving there opens a dialog asking where to store "claude". Ask first,
	// without a dialog, and skip like on a machine with no keychain at all.
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("/usr/bin/security", "default-keychain").CombinedOutput(); err != nil {
			t.Skipf("no keychain available: %s", strings.TrimSpace(string(out)))
		}
	}
	if err := logins.Set("claude", "CLAUDE_CODE_OAUTH_TOKEN", secret); err != nil {
		t.Skipf("no keychain available: %v", err)
	}
	t.Cleanup(func() { logins.Remove("claude"); logins.Remove("_index") })
}

func TestStartEndToEnd(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "fix the login")

	if r.Name != "fix-the-login" || r.Branch != "sirb/fix-the-login" || r.State != Working || r.Machine != "laptop" {
		t.Fatalf("record = %+v", r)
	}
	got, err := Load(r.ID())
	if err != nil || got.PaneID == "" || got.PaneID != r.PaneID {
		t.Fatalf("saved record = %+v, err %v", got, err)
	}
	if want := config.WorktreeDir(r.Workspace, r.Name); r.Worktree != want {
		t.Fatalf("worktree = %s, want %s", r.Worktree, want)
	}
	if b := sh(t, r.Worktree, "git", "rev-parse", "--abbrev-ref", "HEAD"); b != "sirb/fix-the-login" {
		t.Fatalf("branch = %s", b)
	}
	if panes, err := e.tm.Panes(); err != nil {
		t.Fatal(err)
	} else if p, ok := panes[r.PaneID]; !ok || p.Dead {
		t.Fatal("pane not alive")
	}
	out := e.waitCapture(t, r, "TOKENLEN")
	if !strings.Contains(out, "--settings") || !strings.Contains(out, "fix the login") {
		t.Fatalf("argv missing --settings or task:\n%s", out)
	}
	// The fake claude runs `sirb hook done`.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got, _ = Load(r.ID()); got.State == Done {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got.State != Done {
		t.Fatalf("state after hook done = %s", got.State)
	}
}

// The Agent's window runs sirb (hooks, exec-agent); it must talk to the same
// tmux server, never the default one.
func TestWindowEnvKeepsTmuxSocket(t *testing.T) {
	e := newEnv(t)
	t.Setenv("SIRB_TMUX_SOCKET", "sirb-test-window-env")
	r := e.start(t, "fix the login")
	if out := e.waitCapture(t, r, "SOCKET:"); !strings.Contains(out, "SOCKET: sirb-test-window-env") {
		t.Fatalf("SIRB_TMUX_SOCKET not in the window's env:\n%s", out)
	}
}

// A task that looks like a flag reaches the CLI as its prompt, after "--".
func TestTaskStartingWithDashIsNotAFlag(t *testing.T) {
	e := newEnv(t)
	r, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "--help me", Name: "help", Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	out := e.waitCapture(t, r, "TOKENLEN")
	if !regexp.MustCompile(`ARGV: \S*claude --settings \S+ -- --help me`).MatchString(strings.ReplaceAll(out, "\n", "")) {
		t.Fatalf("argv:\n%s", out)
	}
}

func TestLoginReachesCLI(t *testing.T) {
	e := newEnv(t)
	setLogin(t, "s3cr3t-token")
	r := e.start(t, "fix the login")
	if out := e.waitCapture(t, r, "TOKENLEN"); !strings.Contains(out, "TOKENLEN: 12") {
		t.Fatalf("login not in the CLI's env:\n%s", out)
	}
}

func TestStartRollsBackWhenWindowFails(t *testing.T) {
	e := newEnv(t)
	e.tm.Run("kill-server")
	_, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix the login", Tmux: e.tm, SirbPath: sirbBin})
	if err == nil {
		t.Fatal("expected an error")
	}
	ws, _ := workspace.Detect(e.root)
	if _, serr := os.Stat(config.RecordPath(ws.Name, "fix-the-login")); !os.IsNotExist(serr) {
		t.Error("record left behind")
	}
	if _, serr := os.Stat(config.WorktreeDir(ws.Name, "fix-the-login")); !os.IsNotExist(serr) {
		t.Error("worktree left behind")
	}
	if b := sh(t, e.root, "git", "branch", "--list", "sirb/*"); b != "" {
		t.Errorf("branch left behind: %s", b)
	}
	if wt := sh(t, e.root, "git", "worktree", "list"); strings.Count(wt, "\n") != 0 {
		t.Errorf("worktree still registered:\n%s", wt)
	}
}

func TestMergeEnvNoDuplicates(t *testing.T) {
	got := mergeEnv([]string{"A=1", "B=2", "C=3"}, map[string]string{"B": "x", "D": "y"})
	want := []string{"A=1", "C=3", "B=x", "D=y"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestSetupFailureSignal(t *testing.T) {
	err := exec.Command("sh", "-c", "kill -9 $$").Run()
	msg, code := setupFailure(err)
	if msg != "setup failed (signal killed)" || code != 137 {
		t.Fatalf("got %q, %d", msg, code)
	}
	msg, code = setupFailure(exec.Command("sh", "-c", "exit 3").Run())
	if msg != "setup failed (exit 3)" || code != 3 {
		t.Fatalf("got %q, %d", msg, code)
	}
}

func TestSecretsNotInRecordOrArgs(t *testing.T) {
	e := newEnv(t)
	const secret = "s3cr3t-token"
	setLogin(t, secret)
	r := e.start(t, "fix the login")
	e.waitCapture(t, r, "TOKENLEN: 12")

	rec, _ := os.ReadFile(config.RecordPath(r.Workspace, r.Name))
	if strings.Contains(string(rec), secret) {
		t.Error("secret in record JSON")
	}
	filepath.Walk(config.AgentDir(r.Workspace, r.Name), func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			b, _ := os.ReadFile(p)
			if strings.Contains(string(b), secret) {
				t.Errorf("secret in %s", p)
			}
		}
		return nil
	})
	for _, args := range [][]string{{"show-environment", "-g"}, {"show-environment", "-t", "agents"}} {
		env, err := e.tm.Run(args...)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(env, secret) {
			t.Errorf("secret in tmux %v", args)
		}
	}
	pid, err := e.tm.PanePID(r.PaneID)
	if err != nil {
		t.Fatal(err)
	}
	// exec-agent has exec'd into the fake CLI; list the pane process and its children.
	ps, _ := exec.Command("ps", "-o", "args=", "-p", fmt.Sprint(pid)).Output()
	kids, _ := exec.Command("pgrep", "-P", fmt.Sprint(pid)).Output()
	for _, k := range strings.Fields(string(kids)) {
		o, _ := exec.Command("ps", "-o", "args=", "-p", k).Output()
		ps = append(ps, o...)
	}
	if len(ps) == 0 {
		t.Error("ps printed nothing")
	}
	if strings.Contains(string(ps), secret) {
		t.Errorf("secret in process args:\n%s", ps)
	}
}

func TestStartTwiceUniqueNames(t *testing.T) {
	e := newEnv(t)
	a := e.start(t, "fix the login")
	b := e.start(t, "fix the login")
	if a.Name != "fix-the-login" || b.Name != "fix-the-login-2" {
		t.Fatalf("names = %s, %s", a.Name, b.Name)
	}
}

func TestStartNameTakenByBranch(t *testing.T) {
	e := newEnv(t)
	sh(t, e.root, "git", "branch", "sirb/fix-the-login")
	if r := e.start(t, "fix the login"); r.Name != "fix-the-login-2" {
		t.Fatalf("name = %s", r.Name)
	}
}

func TestExtraFilesCopied(t *testing.T) {
	e := newEnv(t)
	writeFile(t, filepath.Join(e.root, ".env.local"), "A=1\n", 0o600)
	writeFile(t, filepath.Join(e.root, ".sirb.toml"), "[sync]\nextra_files = [\".env.local\", \"missing.txt\"]\n", 0o644)
	var notes []string
	r, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "t", Tmux: e.tm, SirbPath: sirbBin, Note: func(s string) { notes = append(notes, s) }})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(r.Worktree, ".env.local"))
	if err != nil || string(b) != "A=1\n" {
		t.Fatalf("copied file = %q, %v", b, err)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "missing.txt") {
		t.Fatalf("notes = %v", notes)
	}
}

func TestSetupFailureMessage(t *testing.T) {
	e := newEnv(t)
	writeFile(t, filepath.Join(e.root, ".sirb.toml"), "setup = \"exit 3\"\n", 0o644)
	r := e.start(t, "fix the login")
	e.waitCapture(t, r, "setup failed (exit 3)")
}

func TestStartErrors(t *testing.T) {
	e := newEnv(t)
	only := t.TempDir() // PATH holding git but no claude
	if err := os.Symlink(mustLook(t, "git"), filepath.Join(only, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", only)
	_, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "t", Tmux: e.tm, SirbPath: sirbBin})
	if err == nil || err.Error() != "claude is not installed or not on PATH" {
		t.Fatalf("err = %v", err)
	}
}

func TestPreApproveNote(t *testing.T) {
	e := newEnv(t)
	writeFile(t, filepath.Join(e.root, ".sirb.toml"), "[permissions]\nallow = [\"go test\"]\n", 0o644)
	bin := filepath.Dir(mustLook(t, "claude"))
	writeFile(t, filepath.Join(bin, "codex"), "#!/bin/sh\nsleep 60\n", 0o755)
	var notes []string
	_, err := Start(StartOpts{Dir: e.root, CLI: "codex", Task: "t", Tmux: e.tm, SirbPath: sirbBin, Note: func(s string) { notes = append(notes, s) }})
	if err != nil {
		t.Fatal(err)
	}
	want := "note: codex can't pre-approve commands; it will ask for each one"
	if len(notes) != 1 || notes[0] != want {
		t.Fatalf("notes = %v", notes)
	}
}

func mustLook(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// With no Owned Machine, a Full laptop warns and starts.
func TestStartWarnsWhenFull(t *testing.T) {
	e := newEnv(t)
	old := laptopStatus
	laptopStatus = func() (usage.MachineStatus, error) { return usage.MachineStatus{MemPct: 83, MemAvailGB: 32}, nil }
	t.Cleanup(func() { laptopStatus = old })
	var notes []string
	note := func(s string) { notes = append(notes, s) }
	if _, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "t", Tmux: e.tm, SirbPath: sirbBin, Note: note}); err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || notes[0] != "laptop is busy (memory 83% ≥ 80%); starting anyway" {
		t.Fatalf("notes = %q", notes)
	}
}

func TestHelperInstallsMissingCLI(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("SIRB_HELPER", "1")
	t.Setenv("SIRB_TEST_INSTALL", "echo installing-fake; mkdir -p $HOME/.local/bin; printf '#!/bin/sh\\necho fake claude working\\nsleep 60\\n' > $HOME/.local/bin/claude; chmod +x $HOME/.local/bin/claude")
	e := newEnv(t)
	// A PATH with no claude on it: just the tools the pane needs.
	bin := filepath.Join(tmp, "nobin")
	os.MkdirAll(bin, 0o755)
	for _, n := range []string{"tmux", "git", "sh", "mkdir", "printf", "chmod", "echo", "sleep", "cat", "env"} {
		if p, err := exec.LookPath(n); err == nil {
			os.Symlink(p, filepath.Join(bin, n))
		}
	}
	t.Setenv("PATH", bin)
	r, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "x", Tmux: e.tm, SirbPath: sirbBin, On: "laptop"})
	if err != nil {
		t.Fatal(err)
	}
	out := e.waitCapture(t, r, "fake claude working")
	if !strings.Contains(out, "installing-fake") {
		t.Fatalf("install output not in the pane:\n%s", out)
	}
}
