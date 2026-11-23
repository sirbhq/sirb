package agent

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/logins"
	"github.com/sirbhq/sirb/internal/tmux"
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
	code := m.Run()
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
	suffix := fmt.Sprintf("%d", rand.Int63())
	t.Setenv("SIRB_KEYCHAIN_SERVICE", "sirb-test-"+suffix)

	bin := filepath.Join(tmp, "bin")
	os.MkdirAll(bin, 0o755)
	fake := "#!/bin/sh\necho \"ARGV: $0 $*\"\necho \"TOKENLEN: ${#CLAUDE_CODE_OAUTH_TOKEN}\"\nsleep 60\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	root, _ := filepath.EvalSymlinks(filepath.Join(tmp, "repo"))
	os.MkdirAll(filepath.Join(tmp, "repo"), 0o755)
	root, _ = filepath.EvalSymlinks(filepath.Join(tmp, "repo"))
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
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, _ = e.tm.Capture(r.PaneID, 50)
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
	if err := logins.Set("claude", "CLAUDE_CODE_OAUTH_TOKEN", secret); err != nil {
		t.Skipf("no keychain available: %v", err)
	}
	t.Cleanup(func() { logins.Remove("claude"); logins.Remove("_index") })
}

func TestStartEndToEnd(t *testing.T) {
	e := newEnv(t)
	setLogin(t, "s3cr3t-token")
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
	if !e.tm.PaneAlive(r.PaneID) {
		t.Fatal("pane not alive")
	}
	out := e.waitCapture(t, r, "TOKENLEN")
	if !strings.Contains(out, "--settings") || !strings.Contains(out, "fix the login") {
		t.Fatalf("argv missing --settings or task:\n%s", out)
	}
	if !strings.Contains(out, "TOKENLEN: 12") {
		t.Fatalf("login not in the CLI's env:\n%s", out)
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
	os.WriteFile(filepath.Join(e.root, ".env.local"), []byte("A=1\n"), 0o600)
	os.WriteFile(filepath.Join(e.root, ".sirb.toml"), []byte("[sync]\nextra_files = [\".env.local\", \"missing.txt\"]\n"), 0o644)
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
	os.WriteFile(filepath.Join(e.root, ".sirb.toml"), []byte("setup = \"exit 3\"\n"), 0o644)
	r := e.start(t, "fix the login")
	e.waitCapture(t, r, "setup failed (exit 3)")
}

func TestStartErrors(t *testing.T) {
	e := newEnv(t)
	only := t.TempDir() // PATH holding git but no claude
	os.Symlink(mustLook(t, "git"), filepath.Join(only, "git"))
	t.Setenv("PATH", only)
	_, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "t", Tmux: e.tm, SirbPath: sirbBin})
	if err == nil || err.Error() != "claude is not installed or not on PATH" {
		t.Fatalf("err = %v", err)
	}
}

func TestPreApproveNote(t *testing.T) {
	e := newEnv(t)
	os.WriteFile(filepath.Join(e.root, ".sirb.toml"), []byte("[permissions]\nallow = [\"go test\"]\n"), 0o644)
	bin := filepath.Dir(mustLook(t, "claude"))
	os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nsleep 60\n"), 0o755)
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
