package agent

import (
	"github.com/sirbhq/sirb/internal/config"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/usage"
)

// startShell starts a shell tab running /bin/sh, so the test never depends on
// the user's login shell or its profile.
func (e *env) startShell(t *testing.T, name string) Record {
	t.Helper()
	// The window's env comes from the tmux server, not from this process.
	if _, err := e.tm.Run("set-environment", "-g", "SHELL", "/bin/sh"); err != nil {
		t.Fatal(err)
	}
	r, err := StartShell(StartOpts{Dir: e.root, Name: name, Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// typeLine types s and Enter into the pane.
func (e *env) typeLine(t *testing.T, pane, s string) {
	t.Helper()
	if _, err := e.tm.Run("send-keys", "-t", pane, "-l", s); err != nil {
		t.Fatal(err)
	}
	if _, err := e.tm.Run("send-keys", "-t", pane, "Enter"); err != nil {
		t.Fatal(err)
	}
}

func TestStartShellEndToEnd(t *testing.T) {
	e := newEnv(t)
	r := e.startShell(t, "")
	if r.CLI != "shell" || r.Name != "shell" || r.Branch != "sirb/shell" || r.State != Idle || r.Task != "" || r.Detected != "" {
		t.Fatalf("record = %+v", r)
	}
	if b := sh(t, r.Worktree, "git", "rev-parse", "--abbrev-ref", "HEAD"); b != "sirb/shell" {
		t.Fatalf("branch = %s", b)
	}
	if p, _ := e.tm.Panes(); p[r.PaneID].Dead || p[r.PaneID].Agent != r.ID() {
		t.Fatalf("pane not alive and tagged: %+v", p[r.PaneID])
	}
	real, _ := filepath.EvalSymlinks(r.Worktree)
	e.typeLine(t, r.PaneID, `[ "$(pwd -P)" = "`+real+`" ] && echo IN$((1+1))WT`)
	e.waitCapture(t, r, "IN2WT")

	if r2 := e.startShell(t, ""); r2.Name != "shell-2" {
		t.Fatalf("second shell named %s", r2.Name)
	}
}

func TestShellSetupFailureMessage(t *testing.T) {
	e := newEnv(t)
	writeFile(t, filepath.Join(e.root, ".sirb.toml"), "setup = \"exit 3\"\n", 0o644)
	r := e.startShell(t, "")
	e.waitCapture(t, r, "setup failed (exit 3); fix .sirb.toml and run: sirb resume "+r.ID())
}

func TestShellStartsWhenFull(t *testing.T) {
	e := newEnv(t)
	old := laptopStatus
	laptopStatus = func() (usage.MachineStatus, error) { return usage.MachineStatus{MemPct: 90, MemAvailGB: 32}, nil }
	t.Cleanup(func() { laptopStatus = old })
	os.MkdirAll(filepath.Dir(config.GlobalPath()), 0o755)
	writeFile(t, config.GlobalPath(), "[[machines]]\nname = \"homebox\"\nssh = \"me@h\"\n", 0o644)
	t.Cleanup(func() { os.Remove(config.GlobalPath()) })
	polls := 0
	oldP := pollStatus
	pollStatus = func(config.Machine) (RemoteStatus, error) { polls++; return RemoteStatus{}, errStale }
	t.Cleanup(func() { pollStatus = oldP })
	var notes []string
	r, err := StartShell(StartOpts{Dir: e.root, Tmux: e.tm, SirbPath: sirbBin, Note: func(s string) { notes = append(notes, s) }})
	if err != nil {
		t.Fatalf("a busy laptop only warns: %v", err)
	}
	if r.Machine != "laptop" || polls != 0 || len(notes) != 1 || !strings.Contains(notes[0], "starting anyway") {
		t.Fatalf("shell tab: machine %q, polls %d, notes %q", r.Machine, polls, notes)
	}
}

func TestResumeShellReopensShell(t *testing.T) {
	gitIdentity(t)
	e := newEnv(t)
	r := e.startShell(t, "")
	if err := Stop(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	if err := Resume(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	got := reload(t, r)
	if got.State != Idle || got.Detected != "" || got.PaneID == r.PaneID {
		t.Fatalf("record = %+v", got)
	}
	e.typeLine(t, got.PaneID, "echo BACK:$((40+2))")
	e.waitCapture(t, got, "BACK:42")
}

func TestDetectCLI(t *testing.T) {
	p := func(name string, args ...string) usage.Proc { return usage.Proc{Name: name, Args: args} }
	cases := []struct {
		name  string
		procs []usage.Proc
		want  string
	}{
		{"none", []usage.Proc{p("zsh", "-zsh"), p("vim", "vim", "notes.txt")}, ""},
		{"binary", []usage.Proc{p("zsh", "-zsh"), p("claude", "claude")}, "claude"},
		{"script", []usage.Proc{p("sh", "/bin/sh", "/tmp/bin/claude")}, "claude"},
		{"node gemini", []usage.Proc{p("node", "node", "/opt/homebrew/bin/gemini")}, "gemini"},
		{"node codex", []usage.Proc{p("node", "/usr/local/bin/node", "/usr/local/bin/codex", "--yolo")}, "codex"},
		{"opencode", []usage.Proc{p("opencode", "/x/opencode")}, "opencode"},
		{"order", []usage.Proc{p("opencode", "opencode"), p("codex", "codex"), p("claude", "claude")}, "claude"},
		{"third arg is not argv[0]/argv[1]", []usage.Proc{p("git", "git", "log", "claude")}, ""},
	}
	for _, c := range cases {
		if got := detectCLI(c.procs); got != c.want {
			t.Errorf("%s: detectCLI = %q, want %q", c.name, got, c.want)
		}
	}
}

// observeUntil runs Observe until ok holds for the record, or fails.
func (e *env) observeUntil(t *testing.T, w *Watcher, r Record, what string, ok func(Record) bool) Record {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second) // a pass takes ~1s on a loaded Mac
	for {
		if err := w.Observe(e.tm, time.Now()); err != nil {
			t.Fatal(err)
		}
		got := reload(t, r)
		if ok(got) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("never %s: %+v", what, got)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestShellDetectsHandStartedAgent(t *testing.T) {
	gitIdentity(t)
	sent := captureSends(t)
	e := newEnv(t)
	fixture, err := filepath.Abs("../adapter/testdata/claude-blocked.txt")
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(t.TempDir(), "claude")
	writeFile(t, fake, "#!/bin/sh\necho fake claude working\nread x\ncat "+fixture+"\nsleep 60\n", 0o755)

	r := e.startShell(t, "")
	var w Watcher
	if err := w.Observe(e.tm, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, r); got.State != Idle || got.Detected != "" {
		t.Fatalf("plain shell: %+v", got)
	}

	// Started by absolute path: a login shell's profile may reorder PATH.
	e.typeLine(t, r.PaneID, fake)
	e.waitCapture(t, r, "fake claude working")
	got := e.observeUntil(t, &w, r, "detected claude", func(g Record) bool { return g.Detected == "claude" })
	if got.State != Working {
		t.Fatalf("after detection: %+v", got)
	}

	e.typeLine(t, r.PaneID, "")
	e.waitCapture(t, r, "Do you want to proceed?")
	e.observeUntil(t, &w, r, "blocked", func(g Record) bool { return g.State == Blocked })
	if len(*sent) != 1 || !strings.HasPrefix((*sent)[0], "shell needs you") {
		t.Fatalf("sends = %v", *sent)
	}

	writeFile(t, filepath.Join(r.Worktree, "work.txt"), "hand-made\n", 0o644)
	if _, err := e.tm.Run("send-keys", "-t", r.PaneID, "C-c"); err != nil {
		t.Fatal(err)
	}
	got = e.observeUntil(t, &w, r, "back to the shell", func(g Record) bool { return g.Detected == "" })
	if got.State != Idle {
		t.Fatalf("after the agent exited: %+v", got)
	}
	if msg := sh(t, r.Worktree, "git", "log", "-1", "--format=%s"); msg != "sirb: shell checkpoint" {
		t.Fatalf("last commit = %q", msg)
	}
	if out := sh(t, r.Worktree, "git", "status", "--porcelain"); out != "" {
		t.Fatalf("worktree still dirty:\n%s", out)
	}
}

func TestShellDetectsNodeStyleGemini(t *testing.T) {
	e := newEnv(t)
	bin := t.TempDir()
	// "node" runs the gemini script, so the process is `node <dir>/gemini`.
	if err := os.Symlink("/bin/sh", filepath.Join(bin, "node")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(bin, "gemini"), "echo fake gemini up\nsleep 60\n", 0o644)
	r := e.startShell(t, "g")
	e.typeLine(t, r.PaneID, filepath.Join(bin, "node")+" "+filepath.Join(bin, "gemini"))
	e.waitCapture(t, r, "fake gemini up")
	var w Watcher
	got := e.observeUntil(t, &w, r, "detected gemini", func(g Record) bool { return g.Detected != "" })
	if got.Detected != "gemini" || got.State != Working {
		t.Fatalf("record = %+v", got)
	}
}

func TestShellRow(t *testing.T) {
	r := Record{Workspace: "ws", Name: "shell", CLI: "shell", Detected: "claude", State: Working}
	row := Probe{}.BuildRow(r)
	if row.CLI != "shell" || row.Detected != "claude" || row.CountsSubs {
		t.Fatalf("row = %+v", row)
	}
}

func TestRowTokensOnlyForRunningClaude(t *testing.T) {
	p := Probe{
		PanePID: func(string) (int, error) { return 42, nil },
		Tokens:  func(pid int) (usage.Tokens, bool) { return usage.Tokens{Out: 7}, pid == 42 },
	}
	tab := Record{Workspace: Tabs, Name: "shell", CLI: Shell, Detected: "claude", Dir: "/w", PaneID: "%1", State: Working}
	if row := p.BuildRow(tab); row.Tokens == nil || row.Tokens.Out != 7 {
		t.Fatalf("claude tab: tokens %v", row.Tokens)
	}
	if row := p.BuildRow(Record{Workspace: "ws", Name: "a", CLI: "claude", Worktree: "/wt", PaneID: "%2", State: Working}); row.Tokens == nil {
		t.Fatalf("claude Agent: tokens %v", row.Tokens)
	}
	tab.Detected = ""
	if row := p.BuildRow(tab); row.Tokens != nil {
		t.Fatalf("plain shell got tokens %v", row.Tokens)
	}
	tab.Detected, tab.State = "claude", Stopped
	if row := p.BuildRow(tab); row.Tokens != nil {
		t.Fatalf("stopped tab got tokens %v", row.Tokens)
	}
}
