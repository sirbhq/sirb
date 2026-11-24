package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func reload(t *testing.T, r Record) Record {
	t.Helper()
	got, err := Load(r.ID())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func init() { sirbBinary = func() (string, error) { return sirbBin, nil } }

func TestResumeRelaunchesInSameWorktree(t *testing.T) {
	gitIdentity(t)
	e := newEnv(t)
	// No `sirb hook done` here: its commit would race the stop commit.
	writeFile(t, filepath.Join(filepath.Dir(mustLook(t, "claude")), "claude"), "#!/bin/sh\necho \"ARGV: $0 $*\"\necho TOKENLEN\nsleep 60\n", 0o755)
	r := e.start(t, "x")
	e.waitCapture(t, r, "TOKENLEN")
	writeFile(t, filepath.Join(r.Worktree, "new.txt"), "hi\n", 0o644)

	if err := Stop(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	s := reload(t, r)
	if s.State != Stopped {
		t.Fatalf("state = %s", s.State)
	}
	if msg := sh(t, r.Worktree, "git", "log", "-1", "--format=%s", "sirb/x"); msg != "sirb: x stopped" {
		t.Fatalf("last commit = %q", msg)
	}
	if err := Stop(e.tm, r.ID()); err != nil {
		t.Fatalf("stopping a stopped agent: %v", err)
	}

	if err := Resume(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	got := reload(t, r)
	if got.State != Working || got.Worktree != r.Worktree {
		t.Fatalf("record = %+v", got)
	}
	panes, err := e.tm.Panes()
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := panes[got.PaneID]; !ok || p.Dead || p.Agent != r.ID() {
		t.Fatalf("new pane not alive and tagged: %+v (ok=%v)", p, ok)
	}
	if got.PaneID == r.PaneID {
		t.Fatal("PaneID unchanged")
	}
	rr := got
	e.waitCapture(t, rr, "--continue")
}

func TestResumeRequiresStopped(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "x")
	err := Resume(e.tm, r.ID())
	if err == nil || err.Error() != r.ID()+" is working, not stopped" {
		t.Fatalf("err = %v", err)
	}
}

func TestRemoveKeepsBranch(t *testing.T) {
	gitIdentity(t)
	e := newEnv(t)
	r := e.start(t, "x")
	writeFile(t, filepath.Join(r.Worktree, "new.txt"), "hi\n", 0o644)
	if err := Remove(e.tm, r.ID(), false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.Worktree); !os.IsNotExist(err) {
		t.Fatal("worktree still there")
	}
	if _, err := Load(r.ID()); err == nil {
		t.Fatal("record still there")
	}
	if b := sh(t, e.root, "git", "branch", "--list", "sirb/x"); !strings.Contains(b, "sirb/x") {
		t.Fatalf("branch gone: %q", b)
	}
	if n := sh(t, e.root, "git", "show", "sirb/x:new.txt"); n != "hi" {
		t.Fatalf("work not committed to the branch: %q", n)
	}
}

func TestRemoveDeleteBranch(t *testing.T) {
	gitIdentity(t)
	e := newEnv(t)
	r := e.start(t, "x")
	if err := Remove(e.tm, r.ID(), true, true); err != nil {
		t.Fatal(err)
	}
	if b := sh(t, e.root, "git", "branch", "--list", "sirb/x"); b != "" {
		t.Fatalf("branch kept: %q", b)
	}
}

func TestAmbiguousName(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	for _, ws := range []string{"a", "b"} {
		if err := Save(Record{Workspace: ws, Name: "fix", State: Idle, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Resolve("fix")
	if err == nil || !strings.Contains(err.Error(), "a/fix") || !strings.Contains(err.Error(), "b/fix") {
		t.Fatalf("err = %v", err)
	}
	if r, err := Resolve("b/fix"); err != nil || r.ID() != "b/fix" {
		t.Fatalf("full id: %v, %v", r, err)
	}
	if _, err := Resolve("nope"); err == nil || err.Error() != "no agent named nope" {
		t.Fatalf("err = %v", err)
	}
	if _, err := Resolve("a/nope"); err == nil || err.Error() != "no agent named a/nope" {
		t.Fatalf("err = %v", err)
	}
}

func TestMarkSeen(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	for n, st := range map[string]State{"d": Done, "w": Working} {
		Save(Record{Workspace: "a", Name: n, State: st})
		if err := MarkSeen("a/" + n); err != nil {
			t.Fatal(err)
		}
	}
	if r, _ := Load("a/d"); r.State != Idle || !r.Seen {
		t.Fatalf("done -> %+v", r)
	}
	if r, _ := Load("a/w"); r.State != Working || r.Seen {
		t.Fatalf("working -> %+v", r)
	}
}

func TestResumeDropsDeadOldPane(t *testing.T) {
	gitIdentity(t)
	e := newEnv(t)
	r := e.start(t, "x")
	// The CLI exits by itself: remain-on-exit keeps a dead pane, still tagged.
	if _, err := e.tm.Run("respawn-pane", "-k", "-t", r.PaneID, "true"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if p, _ := e.tm.Panes(); p[r.PaneID].Dead {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pane never died")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := Update(r.ID(), func(rec *Record) { rec.State = Stopped }); err != nil {
		t.Fatal(err)
	}
	if err := Resume(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	p, _ := e.tm.Panes()
	if _, ok := p[r.PaneID]; ok {
		t.Fatal("old dead pane still there after resume")
	}
	if got := reload(t, r); !func() bool { q, ok := p[got.PaneID]; return ok && !q.Dead }() {
		t.Fatal("new pane not alive")
	}
}

func TestRemoveKeepsWorktreeWhenCommitFails(t *testing.T) {
	gitIdentity(t)
	e := newEnv(t)
	r := e.start(t, "x")
	writeFile(t, filepath.Join(r.Worktree, "new.txt"), "hi\n", 0o644)
	lock := sh(t, r.Worktree, "git", "rev-parse", "--path-format=absolute", "--git-path", "index.lock")
	writeFile(t, lock, "", 0o644)
	if err := Remove(e.tm, r.ID(), false, false); err == nil || !strings.Contains(err.Error(), "commit") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.Worktree, "new.txt")); err != nil {
		t.Fatal("worktree (and its uncommitted work) removed")
	}
	if _, err := Load(r.ID()); err != nil {
		t.Fatal("record removed")
	}
}

// The watcher finding the pane gone commits the Worktree like Stop does.
func TestWatcherStoppedCommits(t *testing.T) {
	gitIdentity(t)
	e := newEnv(t)
	r := e.start(t, "x")
	writeFile(t, filepath.Join(r.Worktree, "new.txt"), "hi\n", 0o644)
	if err := e.tm.Kill(r.PaneID); err != nil {
		t.Fatal(err)
	}
	var w Watcher
	if err := w.Observe(e.tm, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, r); got.State != Stopped {
		t.Fatalf("state = %s", got.State)
	}
	if msg := sh(t, r.Worktree, "git", "log", "-1", "--format=%s", "sirb/x"); msg != "sirb: x stopped" {
		t.Fatalf("last commit = %q", msg)
	}
}

// A CLI that saves its work on its way out (on SIGHUP) must have that work
// in the stop commit.
func TestStopWaitsForCLIToExit(t *testing.T) {
	gitIdentity(t)
	e := newEnv(t)
	bin := filepath.Dir(mustLook(t, "claude"))
	writeFile(t, filepath.Join(bin, "claude"), "#!/bin/sh\ntrap 'sleep 0.5; echo late > late.txt; exit 0' HUP\necho READY\nwhile :; do sleep 0.1; done\n", 0o755)
	r := e.start(t, "x")
	e.waitCapture(t, r, "READY")
	if err := Stop(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	if got := sh(t, e.root, "git", "show", "sirb/x:late.txt"); got != "late" {
		t.Fatalf("late.txt = %q", got)
	}
}

// Stopping a stopped Agent whose CLI exited by itself drops its dead pane.
func TestStopStoppedDropsDeadPane(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "x")
	if _, err := e.tm.Run("respawn-pane", "-k", "-t", r.PaneID, "true"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if p, _ := e.tm.Panes(); p[r.PaneID].Dead {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pane never died")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := Update(r.ID(), func(rec *Record) { rec.State = Stopped }); err != nil {
		t.Fatal(err)
	}
	if err := Stop(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	if p, _ := e.tm.Panes(); func() bool { _, ok := p[r.PaneID]; return ok }() {
		t.Fatal("dead pane still there")
	}
}
