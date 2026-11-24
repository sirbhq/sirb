package dash

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/testenv"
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
	SirbBinary = func() (string, error) { return sirbBin, nil }
	code := testenv.Main(m)
	os.RemoveAll(dir)
	os.Exit(code)
}

type env struct {
	root string
	tm   *tmux.Client
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command(args[0], args[1:]...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newEnv makes a git repo, SIRB_HOME, a fake claude on PATH and a tmux
// server on a private socket with the dashboard prepared.
func newEnv(t *testing.T) *env {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("SIRB_HOME", filepath.Join(tmp, "home"))
	t.Setenv("SIRB_KEYCHAIN_SERVICE", fmt.Sprintf("sirb-test-%d", rand.Int63()))
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@t")
	}
	bin := filepath.Join(tmp, "bin")
	os.MkdirAll(bin, 0o755)
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho fake claude\nsleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	root := filepath.Join(tmp, "repo")
	os.MkdirAll(root, 0o755)
	root, _ = filepath.EvalSymlinks(root)
	run(t, root, "git", "init", "-q", "-b", "main")
	run(t, root, "git", "commit", "-q", "--allow-empty", "-m", "init")

	tm := &tmux.Client{Socket: fmt.Sprintf("sirb-test-%d", rand.Int63()), ConfPath: filepath.Join(tmp, "tmux.conf")}
	// Every sirb started on this server (watcher, panes, `sirb resume`)
	// must talk to it, never to the default `sirb` socket.
	t.Setenv("SIRB_TMUX_SOCKET", tm.Socket)
	t.Cleanup(func() { tm.Run("kill-server") })
	if err := tm.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := prepare(tm); err != nil {
		t.Fatal(err)
	}
	return &env{root: root, tm: tm}
}

func (e *env) start(t *testing.T, name string) agent.Record {
	t.Helper()
	r, err := agent.Start(agent.StartOpts{Dir: e.root, CLI: "claude", Task: name, Name: name, Force: true, Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *env) session(t *testing.T, pane string) string {
	t.Helper()
	out, err := e.tm.Run("display", "-p", "-t", pane, "#{session_name}")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func (e *env) state(t *testing.T) State {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(config.Home(), "dash.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestOpenLayout(t *testing.T) {
	e := newEnv(t)
	out, err := e.tm.Run("list-panes", "-t", "=dash:0", "-F", "#{pane_id} #{pane_width} #{@sirb_sidebar}#{@sirb_slot}")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("panes = %q", out)
	}
	if f := strings.Fields(lines[0]); f[1] != "34" || f[2] != "1" {
		t.Fatalf("sidebar pane = %q", lines[0])
	}
	st := e.state(t)
	ph := strings.Fields(lines[1])[0]
	if len(st.Slots) != 1 || st.Slots[ph] != "" {
		t.Fatalf("slots = %v, want {%s: \"\"}", st.Slots, ph)
	}
	waitScreen(t, e.tm, ph, "select an agent ↑↓ enter · ctrl+b n new agent")
}

func waitScreen(t *testing.T, tm *tmux.Client, pane, want string) {
	t.Helper()
	var got string
	for i := 0; i < 50; i++ {
		got, _ = tm.Capture(pane, 50)
		if strings.Contains(got, want) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("pane %s never showed %q:\n%s", pane, want, got)
}

func TestShowSwapsAndReturns(t *testing.T) {
	e := newEnv(t)
	a, b := e.start(t, "a"), e.start(t, "b")

	if err := Show(e.tm, a.ID()); err != nil {
		t.Fatal(err)
	}
	if s := e.session(t, a.PaneID); s != "dash" {
		t.Fatalf("A in %s after Show A", s)
	}
	// The pane option follows the pane, so liveness checks still see it.
	if p, _ := e.tm.Panes(); p[a.PaneID].Agent != a.ID() || p[a.PaneID].Dead {
		t.Fatalf("A's tag lost: %+v", p[a.PaneID])
	}
	if err := Show(e.tm, b.ID()); err != nil {
		t.Fatal(err)
	}
	if e.session(t, b.PaneID) != "dash" || e.session(t, a.PaneID) != "agents" {
		t.Fatal("Show B did not send A home")
	}
	if err := Show(e.tm, a.ID()); err != nil {
		t.Fatal(err)
	}
	if e.session(t, a.PaneID) != "dash" || e.session(t, b.PaneID) != "agents" {
		t.Fatal("Show A again did not send B home")
	}
	if len(e.state(t).Slots) != 1 {
		t.Fatalf("slots = %v", e.state(t).Slots)
	}
}

func TestShowMarksSeen(t *testing.T) {
	e := newEnv(t)
	a := e.start(t, "a")
	agent.Update(a.ID(), func(r *agent.Record) { r.State = agent.Done })
	if err := Show(e.tm, a.ID()); err != nil {
		t.Fatal(err)
	}
	if r, _ := agent.Load(a.ID()); r.State != agent.Idle || !r.Seen {
		t.Fatalf("record = %+v", r)
	}
}

func TestSplitThenShowTwo(t *testing.T) {
	e := newEnv(t)
	a, b := e.start(t, "a"), e.start(t, "b")
	first := e.state(t).Slots
	if err := Split(e.tm, false); err != nil {
		t.Fatal(err)
	}
	slots := e.state(t).Slots
	if len(slots) != 2 {
		t.Fatalf("slots = %v", slots)
	}
	var ph1, ph2 string
	for ph := range slots {
		if _, ok := first[ph]; ok {
			ph1 = ph
		} else {
			ph2 = ph
		}
	}
	e.tm.Run("select-pane", "-t", ph1)
	if err := Show(e.tm, a.ID()); err != nil {
		t.Fatal(err)
	}
	e.tm.Run("select-pane", "-t", ph2)
	if err := Show(e.tm, b.ID()); err != nil {
		t.Fatal(err)
	}
	if e.session(t, a.PaneID) != "dash" || e.session(t, b.PaneID) != "dash" {
		t.Fatal("both Agents should be in dash")
	}
	if got := e.state(t).Slots; got[ph1] != a.PaneID || got[ph2] != b.PaneID {
		t.Fatalf("slots = %v", got)
	}
	// Showing A again while it is shown focuses its slot; nothing moves.
	if err := Show(e.tm, a.ID()); err != nil {
		t.Fatal(err)
	}
	if got := e.state(t).Slots; got[ph1] != a.PaneID || got[ph2] != b.PaneID {
		t.Fatalf("slots after re-Show = %v", got)
	}
	if id, err := Selected(e.tm); err != nil || id != a.ID() {
		t.Fatalf("Selected = %q, %v", id, err)
	}
}

func TestReleaseBeforeStop(t *testing.T) {
	e := newEnv(t)
	a := e.start(t, "a")
	if err := Show(e.tm, a.ID()); err != nil {
		t.Fatal(err)
	}
	if err := Release(e.tm, a.PaneID); err != nil {
		t.Fatal(err)
	}
	if err := agent.Stop(e.tm, a.ID()); err != nil {
		t.Fatal(err)
	}
	slots := e.state(t).Slots
	if len(slots) != 1 {
		t.Fatalf("slots = %v", slots)
	}
	for ph, shown := range slots {
		if shown != "" || e.session(t, ph) != "dash" {
			t.Fatalf("slot %s = %q in %s", ph, shown, e.session(t, ph))
		}
	}
	if err := Release(e.tm, "%999"); err != nil {
		t.Fatalf("Release of a pane not shown: %v", err)
	}
}

func TestSelectedFallsBackToFile(t *testing.T) {
	e := newEnv(t)
	if _, err := Selected(e.tm); err == nil {
		t.Fatal("want an error with nothing selected")
	}
	if err := SetSelected("ws/x"); err != nil {
		t.Fatal(err)
	}
	if id, err := Selected(e.tm); err != nil || id != "ws/x" {
		t.Fatalf("Selected = %q, %v", id, err)
	}
}

func TestOpenHeals(t *testing.T) {
	e := newEnv(t)
	a := e.start(t, "a")
	if err := Show(e.tm, a.ID()); err != nil {
		t.Fatal(err)
	}
	ph := ""
	for k := range e.state(t).Slots {
		ph = k
	}
	// The shown Agent's pane is killed behind sirb's back: its placeholder
	// is stranded in `agents` and the dash has no slot left.
	if err := e.tm.Kill(a.PaneID); err != nil {
		t.Fatal(err)
	}
	if err := prepare(e.tm); err != nil {
		t.Fatal(err)
	}
	slots := e.state(t).Slots
	if len(slots) != 1 {
		t.Fatalf("slots = %v", slots)
	}
	for k, v := range slots {
		if k == ph || v != "" || e.session(t, k) != "dash" {
			t.Fatalf("slot %s=%q in %s (old %s)", k, v, e.session(t, k), ph)
		}
	}
	if p, _ := e.tm.Panes(); func() bool { _, ok := p[ph]; return ok }() {
		t.Fatal("stranded placeholder not cleaned up")
	}

	// A stale dash.json from another server is replaced when the server is new.
	e.tm.Run("kill-server")
	if err := e.tm.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := prepare(e.tm); err != nil {
		t.Fatal(err)
	}
	if slots := e.state(t).Slots; len(slots) != 1 {
		t.Fatalf("after reboot slots = %v", slots)
	}
}

func TestUnslottedAgentGoesHome(t *testing.T) {
	e := newEnv(t)
	a := e.start(t, "a")
	if _, err := e.tm.Run("join-pane", "-d", "-s", a.PaneID, "-t", "=dash:0"); err != nil {
		t.Fatal(err)
	}
	if err := prepare(e.tm); err != nil {
		t.Fatal(err)
	}
	if s := e.session(t, a.PaneID); s != "agents" {
		t.Fatalf("A in %s", s)
	}
}

// exitingCLI replaces the fake claude with one that exits by itself once
// $SIRB_HOME/exit-now exists, and stays up when resumed (--continue).
func exitingCLI(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"$*\" in *--continue*) echo resumed; sleep 60; exit;; esac\n" +
		"echo first run\nwhile [ ! -f \"$SIRB_HOME/exit-now\" ]; do sleep 0.1; done\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// exitAndObserve makes the Agent's CLI exit naturally and lets the watcher
// mark it stopped.
func (e *env) exitAndObserve(t *testing.T, r agent.Record) {
	t.Helper()
	waitScreen(t, e.tm, r.PaneID, "first run")
	os.WriteFile(filepath.Join(config.Home(), "exit-now"), nil, 0o644)
	var w agent.Watcher
	for i := 0; i < 50; i++ {
		w.Observe(e.tm, time.Now())
		if got, _ := agent.Load(r.ID()); got.State == agent.Stopped {
			os.Remove(filepath.Join(config.Home(), "exit-now"))
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("agent never stopped after its CLI exited")
}

func TestResumeAfterNaturalExitTakesTheSlot(t *testing.T) {
	e := newEnv(t)
	exitingCLI(t)
	a := e.start(t, "a")
	if err := Show(e.tm, a.ID()); err != nil {
		t.Fatal(err)
	}
	e.exitAndObserve(t, a)

	// `sirb resume`, as the user runs it, on this test's tmux server.
	cmd := exec.Command(sirbBin, "resume", "a")
	cmd.Dir = e.root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sirb resume: %v\n%s", err, out)
	}
	got, _ := agent.Load(a.ID())
	if got.PaneID == a.PaneID || got.State != agent.Working {
		t.Fatalf("record = %+v\nsirb resume: %s", got, out)
	}
	waitScreen(t, e.tm, got.PaneID, "resumed")
	if s := e.session(t, got.PaneID); s != "dash" {
		t.Fatalf("resumed pane in %s, want dash", s)
	}
	ps, _ := listPanes(e.tm)
	for ph, shown := range e.state(t).Slots {
		if shown != got.PaneID {
			t.Fatalf("slot %s shows %q, want %s", ph, shown, got.PaneID)
		}
		if ps[ph].dead || ps[shown].dead {
			t.Fatalf("dead pane tracked by dash.json: %s=%s", ph, shown)
		}
	}
	for id, p := range ps {
		if p.inDash() && p.dead {
			t.Fatalf("dead pane %s left in the dash", id)
		}
	}
}

func TestHealClearsDeadAndStaleShownPanes(t *testing.T) {
	e := newEnv(t)
	exitingCLI(t)
	a := e.start(t, "a")
	if err := Show(e.tm, a.ID()); err != nil {
		t.Fatal(err)
	}
	e.exitAndObserve(t, a)
	if err := prepare(e.tm); err != nil {
		t.Fatal(err)
	}
	for _, shown := range e.state(t).Slots {
		if shown != "" {
			t.Fatalf("slot still shows the dead pane %s", shown)
		}
	}
	// The record still points at the dead pane: it is kept, at home.
	if s := e.session(t, a.PaneID); s != "agents" {
		t.Fatalf("dead pane in %s", s)
	}
	if err := Show(e.tm, a.ID()); err == nil {
		t.Fatal("Show of a stopped Agent should fail")
	}

	// A shown dead pane its record no longer points to is killed.
	b := e.start(t, "b")
	if err := Show(e.tm, b.ID()); err != nil {
		t.Fatal(err)
	}
	e.exitAndObserve(t, b)
	agent.Update(b.ID(), func(r *agent.Record) { r.PaneID = "%999" })
	if err := prepare(e.tm); err != nil {
		t.Fatal(err)
	}
	if ps, _ := listPanes(e.tm); func() bool { _, ok := ps[b.PaneID]; return ok }() {
		t.Fatal("stale dead pane not killed")
	}
	// A live pane whose record moved on goes home but is never killed.
	c := e.start(t, "c")
	if err := Show(e.tm, c.ID()); err != nil {
		t.Fatal(err)
	}
	agent.Update(c.ID(), func(r *agent.Record) { r.PaneID = "%999" })
	if err := prepare(e.tm); err != nil {
		t.Fatal(err)
	}
	if s := e.session(t, c.PaneID); s != "agents" {
		t.Fatalf("live stale pane in %s", s)
	}
}

func TestHealRespawnsDeadPlaceholder(t *testing.T) {
	e := newEnv(t)
	var ph string
	for k := range e.state(t).Slots {
		ph = k
	}
	waitScreen(t, e.tm, ph, BlankText)
	// ctrl+c does not kill a placeholder.
	e.tm.Run("send-keys", "-t", ph, "C-c")
	time.Sleep(300 * time.Millisecond)
	if ps, _ := listPanes(e.tm); ps[ph].dead {
		t.Fatal("ctrl+c killed the placeholder")
	}
	e.tm.Run("respawn-pane", "-k", "-t", ph, "true")
	for i := 0; i < 50; i++ {
		if ps, _ := listPanes(e.tm); ps[ph].dead {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := prepare(e.tm); err != nil {
		t.Fatal(err)
	}
	if ps, _ := listPanes(e.tm); ps[ph].dead {
		t.Fatal("placeholder still dead")
	}
	waitScreen(t, e.tm, ph, BlankText)
}

func TestResumeRefusesRunningAgent(t *testing.T) {
	e := newEnv(t)
	a := e.start(t, "a")
	if err := Show(e.tm, a.ID()); err != nil {
		t.Fatal(err)
	}
	err := Resume(e.tm, a.ID())
	if err == nil || err.Error() != a.ID()+" is working, not stopped" {
		t.Fatalf("err = %v", err)
	}
	if s := e.session(t, a.PaneID); s != "dash" {
		t.Fatalf("running Agent's pane went to %s", s)
	}
	if e.state(t).Slots[slotOf(e, a.PaneID)] != a.PaneID {
		t.Fatal("slot changed")
	}
}

func slotOf(e *env, pane string) string {
	for ph, shown := range loadState().Slots {
		if shown == pane {
			return ph
		}
	}
	return ""
}
