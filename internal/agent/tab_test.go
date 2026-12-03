package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/usage"
	"github.com/sirbhq/sirb/internal/workspace"
)

// realDir makes a fresh directory named name and returns its real path (no
// symlinks), as tmux reports #{pane_current_path}.
func realDir(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// startTab opens a plain tab running /bin/sh in dir.
func (e *env) startTab(t *testing.T, dir, name string) Record {
	t.Helper()
	// tmux gives a pane SHELL=default-shell, whatever its global env says.
	if _, err := e.tm.Run("set-option", "-g", "default-shell", "/bin/sh"); err != nil {
		t.Fatal(err)
	}
	r, err := StartTab(StartOpts{Dir: dir, Name: name, Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestStartTabEndToEnd(t *testing.T) {
	e := newEnv(t)
	// A plain tab costs little: a Full laptop does not refuse it.
	old := laptopStatus
	laptopStatus = func() (usage.MachineStatus, error) { return usage.MachineStatus{MemPct: 90, MemAvailGB: 32}, nil }
	t.Cleanup(func() { laptopStatus = old })

	dir := realDir(t, "blog")
	r := e.startTab(t, dir, "")
	if r.Workspace != Tabs || r.Name != "shell" || r.CLI != Shell || r.Worktree != "" || r.Branch != "" || r.Root != "" ||
		r.State != Idle || r.Dir != dir || r.Place != "blog" || !r.Plain() {
		t.Fatalf("record = %+v", r)
	}
	if p, _ := e.tm.Panes(); p[r.PaneID].Dead || p[r.PaneID].Agent != r.ID() {
		t.Fatalf("pane not alive and tagged: %+v", p[r.PaneID])
	}
	e.typeLine(t, r.PaneID, `[ "$(pwd -P)" = "`+dir+`" ] && echo IN$((1+1))DIR`)
	e.waitCapture(t, r, "IN2DIR")
	if _, err := os.Stat(config.WorktreeDir(Tabs, "shell")); err == nil {
		t.Fatal("a plain tab must not get a Worktree")
	}
	if r2 := e.startTab(t, dir, ""); r2.ID() != "tabs/shell-2" {
		t.Fatalf("second tab = %s", r2.ID())
	}
	if _, err := StartTab(StartOpts{Dir: dir, Name: "shell", Tmux: e.tm, SirbPath: sirbBin}); err == nil {
		t.Fatal("a taken name must be refused")
	}
}

func TestPlaceOf(t *testing.T) {
	t.Setenv("SIRB_HOME", filepath.Join(t.TempDir(), "home"))
	home := realDir(t, "me")
	t.Setenv("HOME", home)
	repo := realDir(t, "Shop API")
	sh(t, repo, "git", "init", "-q")
	sub := filepath.Join(repo, "src")
	os.MkdirAll(sub, 0o755)
	wt := config.WorktreeDir("shop-api", "fix")
	os.MkdirAll(filepath.Join(wt, "pkg"), 0o755)
	for dir, want := range map[string]string{
		home:                         "~",
		realDir(t, "blog"):           "blog",
		repo:                         "shop-api",
		sub:                          "shop-api",
		wt:                           "shop-api", // an Agent's Worktree counts as its Workspace
		filepath.Join(wt, "pkg"):     "shop-api",
		filepath.Join(home, "notes"): "notes",
	} {
		if got := placeOf(dir); got != want {
			t.Errorf("placeOf(%s) = %q, want %q", dir, got, want)
		}
	}
}

func TestTabPlaceFollowsCwd(t *testing.T) {
	e := newEnv(t)
	home := realDir(t, "me")
	t.Setenv("HOME", home)
	blog := realDir(t, "blog")
	r := e.startTab(t, home, "")
	if r.Place != "~" {
		t.Fatalf("place = %q", r.Place)
	}
	ws, err := workspace.Detect(e.root)
	if err != nil {
		t.Fatal(err)
	}
	var w Watcher
	e.typeLine(t, r.PaneID, "cd "+e.root)
	got := e.observeUntil(t, &w, r, "placed in the repo", func(g Record) bool { return g.Place == ws.Name })
	if got.Dir != e.root || got.ID() != r.ID() || got.State != Idle {
		t.Fatalf("record = %+v", got)
	}
	e.typeLine(t, r.PaneID, "cd "+blog)
	got = e.observeUntil(t, &w, r, "placed in blog", func(g Record) bool { return g.Place == "blog" })
	if got.Dir != blog || got.ID() != r.ID() {
		t.Fatalf("record = %+v", got)
	}
}

// An Agent CLI started in a plain tab is detected like in a shell tab, and
// its exit leaves the tab idle without committing anything anywhere: not in
// the tab's directory, not in the watcher's.
func TestTabDetectsAgentNoCommit(t *testing.T) {
	gitIdentity(t)
	sent := captureSends(t)
	e := newEnv(t)
	fixture, err := filepath.Abs("../adapter/testdata/claude-blocked.txt")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(e.root) // a stray `git -C ""` would commit here
	writeFile(t, filepath.Join(e.root, "dirty.txt"), "uncommitted\n", 0o644)
	commits := func() string { return sh(t, e.root, "git", "rev-list", "--count", "HEAD") }
	before := commits()
	fake := filepath.Join(t.TempDir(), "claude")
	writeFile(t, fake, "#!/bin/sh\necho fake claude working\nread x\ncat "+fixture+"\nsleep 60\n", 0o755)

	r := e.startTab(t, e.root, "")
	var w Watcher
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
	if _, err := e.tm.Run("send-keys", "-t", r.PaneID, "C-c"); err != nil {
		t.Fatal(err)
	}
	got = e.observeUntil(t, &w, r, "back to the shell", func(g Record) bool { return g.Detected == "" })
	if got.State != Idle {
		t.Fatalf("after the agent exited: %+v", got)
	}
	if err := Stop(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	if after := commits(); after != before {
		t.Fatalf("commits %s → %s: a plain tab must never commit", before, after)
	}
	if out := sh(t, e.root, "git", "status", "--porcelain"); !strings.Contains(out, "dirty.txt") {
		t.Fatalf("dirty.txt was committed: %q", out)
	}
}

func TestTabStopResumeRemove(t *testing.T) {
	e := newEnv(t)
	dir := realDir(t, "blog")
	r := e.startTab(t, dir, "")
	if err := Stop(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, r); got.State != Stopped {
		t.Fatalf("record = %+v", got)
	}
	if err := Resume(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	got := reload(t, r)
	if got.State != Idle || got.PaneID == r.PaneID {
		t.Fatalf("record = %+v", got)
	}
	e.typeLine(t, got.PaneID, `[ "$(pwd -P)" = "`+dir+`" ] && echo BACK$((40+2))`)
	e.waitCapture(t, got, "BACK42")

	// Its directory is gone: resume opens in $HOME.
	home := realDir(t, "me")
	t.Setenv("HOME", home)
	if _, err := e.tm.Run("set-environment", "-g", "HOME", home); err != nil {
		t.Fatal(err)
	}
	if err := Stop(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(dir)
	if err := Resume(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	got = reload(t, r)
	e.typeLine(t, got.PaneID, `[ "$(pwd -P)" = "`+home+`" ] && echo HOME$((40+2))`)
	e.waitCapture(t, got, "HOME42")

	// --delete-branch has no branch to delete: it is ignored.
	if err := Remove(e.tm, r.ID(), true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(r.ID()); !os.IsNotExist(err) {
		t.Fatalf("record still there: %v", err)
	}
	if p, _ := e.tm.Panes(); p[got.PaneID].Agent == r.ID() && !p[got.PaneID].Dead {
		t.Fatal("pane still alive")
	}
}

func TestTabRow(t *testing.T) {
	r := Record{Workspace: Tabs, Place: "blog", Name: "shell", CLI: Shell, Detected: "claude", State: Working}
	called := false
	row := Probe{DiffStat: func(string, string, string) (int, int, error) { called = true; return 0, 0, nil }}.BuildRow(r)
	if row.ID != "tabs/shell" || row.Workspace != "blog" || row.Branch != "" || row.DiffOK || called {
		t.Fatalf("row = %+v (DiffStat called %v)", row, called)
	}
	if (Record{Workspace: "ws", Name: "a"}).Group() != "ws" || r.Group() != "blog" {
		t.Fatal("Group wrong")
	}
}

func TestListGroupsByPlace(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	for _, r := range []Record{
		{Workspace: "zeta", Name: "a", State: Idle},
		{Workspace: Tabs, Place: "alpha", Name: "shell", CLI: Shell, State: Idle},
	} {
		if err := Save(r); err != nil {
			t.Fatal(err)
		}
	}
	recs, err := List()
	if err != nil {
		t.Fatal(err)
	}
	if recs[0].ID() != "tabs/shell" {
		t.Fatalf("want the tab placed in alpha first: %v", recs)
	}
}
