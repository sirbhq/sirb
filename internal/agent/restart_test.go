package agent

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/remote"
	"github.com/sirbhq/sirb/internal/testenv"
	"github.com/sirbhq/sirb/internal/usage"
)

// addSpare adds a second Owned Machine, spare, behind its own fake ssh and
// home; SIRB_SSH then dispatches on the target to homebox's or spare's.
// It returns spare's home.
func addSpare(t *testing.T) string {
	t.Helper()
	homebox := os.Getenv("SIRB_SSH")
	home := testenv.FakeSSH(t)
	m := config.Machine{Name: "spare", SSH: "me@spare"}
	if err := config.AddMachine(m); err != nil {
		t.Fatal(err)
	}
	if err := remote.InstallHelper(remote.Dial(m), remote.Info{}, "test", sirbBin); err != nil {
		t.Fatal(err)
	}
	disp := filepath.Join(t.TempDir(), "ssh")
	writeFile(t, disp, "#!/bin/sh\nfor a; do case \"$a\" in me@homebox) exec '"+homebox+"' \"$@\";; me@spare) exec '"+os.Getenv("SIRB_SSH")+"' \"$@\";; esac; done\nexit 255\n", 0o755)
	t.Setenv("SIRB_SSH", disp)
	return home
}

// lostAgent starts a claude Agent on homebox, leaves wip.txt uncommitted in
// its remote Worktree, checkpoints it there (with session, also a saved
// conversation naming that Worktree), fetches both and marks it lost.
func lostAgent(t *testing.T, e *env, session bool) Record {
	t.Helper()
	r, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: "homebox", Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(r.Worktree, "wip.txt"), "half done\n", 0o644)
	if _, _, err := gitx.CheckpointRef(r.Worktree, r.Name); err != nil {
		t.Fatal(err)
	}
	if session {
		files := map[string][]byte{claudeKey(r.Worktree): []byte(`{"cwd":"` + r.Worktree + `"}` + "\n")}
		if _, err := gitx.SessionRef(r.Worktree, r.Name, files); err != nil {
			t.Fatal(err)
		}
	}
	if err := FetchRemote(r); err != nil {
		t.Fatal(err)
	}
	if err := Update(r.ID(), func(cur *Record) { cur.State = Lost }); err != nil {
		t.Fatal(err)
	}
	return reload(t, r)
}

func claudeKey(worktree string) string {
	return ".claude/projects/" + strings.NewReplacer("/", "-", ".", "-").Replace(worktree) + "/s1.jsonl"
}

// placeOnSpare makes the laptop Full and spare idle; homebox must not be asked.
func placeOnSpare(t *testing.T) {
	t.Helper()
	oldL, oldP := laptopStatus, pollStatus
	t.Cleanup(func() { laptopStatus, pollStatus = oldL, oldP })
	laptopStatus = func() (usage.MachineStatus, error) { return usage.MachineStatus{MemPct: 99, MemAvailGB: 1}, nil }
	pollStatus = func(m config.Machine) (RemoteStatus, error) {
		if m.Name != "spare" {
			t.Errorf("polled %s", m.Name)
			return RemoteStatus{}, errors.New("down")
		}
		return RemoteStatus{Machine: usage.MachineStatus{MemPct: 10, MemAvailGB: 30}}, nil
	}
}

// argvOn waits for the fake claude on a Machine to record its argv.
func argvOn(t *testing.T, home string) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(filepath.Join(home, "argv")); err == nil {
			return string(b)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the fake claude never ran")
	return ""
}

// argvClaude makes the fake claude record its argv in $HOME/argv.
func argvClaude(t *testing.T) {
	writeFile(t, mustLook(t, "claude"), "#!/bin/sh\necho \"$*\" > \"$HOME/argv\"\necho fake claude working\nsleep 60\n", 0o755)
}

func restartEnv(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t)
	onMachine(t, sirbBin)
	argvClaude(t)
	spare := addSpare(t)
	placeOnSpare(t)
	return e, spare
}

func treeOf(t *testing.T, dir, rev string) string {
	return sh(t, dir, "git", "rev-parse", rev+"^{tree}")
}

func TestRestartLostKeepsConversation(t *testing.T) {
	e, spare := restartEnv(t)
	old := lostAgent(t, e, true)
	var note bytes.Buffer
	if err := restart(e.tm, old.ID(), &note); err != nil {
		t.Fatal(err)
	}
	got := reload(t, old)
	if got.Machine != "spare" || got.State != Working || got.Base != old.Base || got.Branch != old.Branch || got.Name != old.Name {
		t.Fatalf("record = %+v", got)
	}
	if !strings.HasPrefix(got.Worktree, spare) {
		t.Fatalf("worktree %s not on spare (%s)", got.Worktree, spare)
	}
	if a, b := treeOf(t, got.Worktree, "HEAD"), treeOf(t, e.root, "refs/sirb/checkpoints/"+old.Name); a != b {
		t.Fatalf("HEAD tree %s, checkpoint tree %s", a, b)
	}
	conv, err := os.ReadFile(filepath.Join(spare, claudeKey(got.Worktree)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(conv), got.Worktree) || strings.Contains(string(conv), old.Worktree) {
		t.Fatalf("conversation = %s", conv)
	}
	if argv := argvOn(t, spare); !strings.Contains(argv, "--continue") {
		t.Fatalf("argv = %q", argv)
	}
	if strings.Contains(note.String(), "no saved conversation") {
		t.Fatalf("note = %q", note.String())
	}
	if ab := got.Abandoned; len(ab) != 1 || ab[0] != "homebox" {
		t.Fatalf("abandoned = %v", ab)
	}
	e.waitCapture(t, got, "fake claude working")
}

func TestRestartLostWithoutSession(t *testing.T) {
	e, spare := restartEnv(t)
	old := lostAgent(t, e, false)
	var note bytes.Buffer
	if err := restart(e.tm, old.ID(), &note); err != nil {
		t.Fatal(err)
	}
	argv := argvOn(t, spare)
	if !strings.Contains(argv, "fix it\n\n(Restarted from a Checkpoint: earlier work is already in this Worktree.)") || strings.Contains(argv, "--continue") {
		t.Fatalf("argv = %q", argv)
	}
	if want := "no saved conversation for " + old.ID() + "; restarted with its task only"; !strings.Contains(note.String(), want) {
		t.Fatalf("note = %q", note.String())
	}
}

// With no other Owned Machine and room on the laptop, the Agent comes back
// in a local Worktree at its Checkpoint, its conversation in the local home.
// Resume (sirb resume, r in the sidebar) is what restarts a lost Agent.
func TestRestartLostOnLaptop(t *testing.T) {
	e := newEnv(t)
	onMachine(t, sirbBin)
	argvClaude(t)
	old := lostAgent(t, e, true)
	os.MkdirAll(os.Getenv("HOME"), 0o755)
	home := t.TempDir()
	oldHome := sessionHome
	sessionHome = func() (string, error) { return home, nil }
	t.Cleanup(func() { sessionHome = oldHome })
	if err := Resume(e.tm, old.ID()); err != nil {
		t.Fatal(err)
	}
	got := reload(t, old)
	if got.Machine != config.Laptop || got.Worktree != config.WorktreeDir(old.Workspace, old.Name) {
		t.Fatalf("record = %+v", got)
	}
	if a, b := treeOf(t, got.Worktree, "HEAD"), treeOf(t, e.root, "refs/sirb/checkpoints/"+old.Name); a != b {
		t.Fatalf("HEAD tree %s, checkpoint tree %s", a, b)
	}
	if _, err := os.ReadFile(filepath.Join(home, claudeKey(got.Worktree))); err != nil {
		t.Fatal(err)
	}
	if argv := argvOn(t, os.Getenv("HOME")); !strings.Contains(argv, "--continue") {
		t.Fatalf("argv = %q", argv)
	}
}

// Only a lost Agent restarts.
func TestRestartRequiresLost(t *testing.T) {
	newEnv(t)
	r := Record{Workspace: "ws", Name: "a", CLI: "claude", Machine: "homebox", State: Working}
	if err := Save(r); err != nil {
		t.Fatal(err)
	}
	if err := Restart(nil, r.ID()); err == nil || !strings.Contains(err.Error(), "not lost") {
		t.Fatalf("err = %v", err)
	}
}
