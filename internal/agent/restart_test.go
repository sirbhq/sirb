package agent

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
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
func addSpare(t *testing.T, helper string) string {
	t.Helper()
	homebox := os.Getenv("SIRB_SSH")
	home := testenv.FakeSSH(t)
	m := config.Machine{Name: "spare", SSH: "me@spare"}
	if err := config.AddMachine(m); err != nil {
		t.Fatal(err)
	}
	if err := remote.InstallHelper(remote.Dial(m), remote.Info{}, "test", helper); err != nil {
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
func lostAgent(t *testing.T, e *env, session bool) Record { return lostCLI(t, e, "claude", session) }

func lostCLI(t *testing.T, e *env, cli string, session bool) Record {
	t.Helper()
	r, err := Start(StartOpts{Dir: e.root, CLI: cli, Task: "fix it", On: "homebox", Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(r.Worktree, "wip.txt"), "half done\n", 0o644)
	if _, _, err := gitx.CheckpointRef(r.Worktree, r.Name); err != nil {
		t.Fatal(err)
	}
	if session {
		key := claudeKey(r.Worktree)
		if cli == "codex" {
			key = ".codex/sessions/2026/11/26/rollout-2026-11-26T10-00-00-x.jsonl"
		}
		files := map[string][]byte{key: []byte(`{"cwd":"` + r.Worktree + `"}` + "\n")}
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

// claudeKey names a Claude Code conversation file the way Claude Code does
// (and the adapter's claudeDir): every non-alphanumeric character of the
// Worktree path becomes "-", "_" too, which macOS temp dirs can contain.
func claudeKey(worktree string) string {
	return ".claude/projects/" + regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(worktree, "-") + "/s1.jsonl"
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

// argvClaude makes the fake claude (and a fake codex) record argv in $HOME/argv.
func argvClaude(t *testing.T) {
	fake := "#!/bin/sh\necho \"$*\" > \"$HOME/argv\"\necho fake claude working\nsleep 60\n"
	writeFile(t, mustLook(t, "claude"), fake, 0o755)
	writeFile(t, filepath.Join(filepath.Dir(mustLook(t, "claude")), "codex"), fake, 0o755)
}

func restartEnv(t *testing.T) (*env, string) { return restartEnvWith(t, sirbBin) }

// restartEnvWith is restartEnv with helper as spare's Machine Helper.
func restartEnvWith(t *testing.T, helper string) (*env, string) {
	t.Helper()
	e := newEnv(t)
	onMachine(t, sirbBin)
	argvClaude(t)
	spare := addSpare(t, helper)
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
	if err := RestartWarn(e.tm, old.ID(), &note); err != nil {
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
	if err := RestartWarn(e.tm, old.ID(), &note); err != nil {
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

// With no other Owned Machine, a lost Agent never comes back on the laptop
// by itself, even with room there: its tree and conversation were written
// on another Machine. Asked for (sirb resume --on laptop), it comes back in a
// local Worktree at its Checkpoint, its conversation in the local home.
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
	oldL := laptopStatus
	t.Cleanup(func() { laptopStatus = oldL })
	laptopStatus = func() (usage.MachineStatus, error) { return usage.MachineStatus{MemPct: 10, MemAvailGB: 30}, nil }
	want := "no other Machine has room; to restart it on the laptop run: sirb resume " + old.ID() + " --on laptop"
	if err := Resume(e.tm, old.ID()); err == nil || err.Error() != want {
		t.Fatalf("err = %v", err)
	}
	if got := reload(t, old); !reflect.DeepEqual(got, old) {
		t.Fatalf("record changed: %+v", got)
	}
	if err := ResumeOn(e.tm, old.ID(), config.Laptop, io.Discard); err != nil {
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

// Codex can't restore a conversation (ErrNoSession on the Helper): it
// restarts on its Task plus the note, without `resume --last`.
func TestRestartCodexFallsBackToTask(t *testing.T) {
	e, spare := restartEnv(t)
	old := lostCLI(t, e, "codex", true)
	var note bytes.Buffer
	if err := RestartWarn(e.tm, old.ID(), &note); err != nil {
		t.Fatal(err)
	}
	argv := argvOn(t, spare)
	if !strings.Contains(argv, "fix it\n\n(Restarted from a Checkpoint") || strings.Contains(argv, "resume") {
		t.Fatalf("argv = %q", argv)
	}
	if !strings.Contains(note.String(), "no saved conversation for "+old.ID()) {
		t.Fatalf("note = %q", note.String())
	}
	if got := reload(t, old); got.Machine != "spare" || !strings.HasSuffix(got.Task, RestartNote) {
		t.Fatalf("record = %+v", got)
	}
}

// A helper start that fails on the new Machine leaves the record lost and
// exactly as it was.
func TestRestartFailureLeavesRecordLost(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "sirb")
	writeFile(t, fake, "#!/bin/sh\necho start failed >&2\nexit 1\n", 0o755)
	e, _ := restartEnvWith(t, fake)
	old := lostAgent(t, e, true)
	if err := RestartWarn(e.tm, old.ID(), io.Discard); err == nil || !strings.Contains(err.Error(), "start failed") {
		t.Fatalf("err = %v", err)
	}
	if got := reload(t, old); !reflect.DeepEqual(got, old) {
		t.Fatalf("record\n%+v\nwant\n%+v", got, old)
	}
}

// Of two restarts at once exactly one runs; the other is told one is.
func TestRestartClaimedOnce(t *testing.T) {
	e, _ := restartEnv(t)
	old := lostAgent(t, e, true)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { errs <- RestartWarn(e.tm, old.ID(), io.Discard) }()
	}
	a, b := <-errs, <-errs
	if (a == nil) == (b == nil) {
		t.Fatalf("errs = %v, %v", a, b)
	}
	if err := errors.Join(a, b); !strings.Contains(err.Error(), "a restart of "+old.ID()+" is already running") {
		t.Fatalf("err = %v", err)
	}
	if got := reload(t, old); got.Machine != "spare" || got.Restarting != "" {
		t.Fatalf("record = %+v", got)
	}
}

// Resume of a lost Agent writes its notes to warn, nothing to stderr.
func TestResumeWarnKeepsStderrClean(t *testing.T) {
	e, _ := restartEnv(t)
	old := lostAgent(t, e, false)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = w
	var note bytes.Buffer
	err = ResumeWarn(e.tm, old.ID(), &note)
	os.Stderr = stderr
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	if leaked, _ := io.ReadAll(r); len(leaked) != 0 {
		t.Fatalf("stderr got %q", leaked)
	}
	if !strings.Contains(note.String(), "no saved conversation") {
		t.Fatalf("note = %q", note.String())
	}
}

// A claim held by a live process blocks a restart, however old.
func TestRestartClaimLivePidBlocks(t *testing.T) {
	newEnv(t)
	r := Record{Workspace: "ws", Name: "a", CLI: "claude", Machine: "homebox", State: Lost,
		Restarting: fmt.Sprintf("%d:1", os.Getpid()), UpdatedAt: time.Unix(1, 0)}
	if err := Save(r); err != nil {
		t.Fatal(err)
	}
	if err := RestartWarn(nil, r.ID(), io.Discard); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("err = %v", err)
	}
	if got := reload(t, r); got.Restarting != r.Restarting || got.State != Lost {
		t.Fatalf("record = %+v", got)
	}
}

// A claim whose process is gone lets a restart in.
func TestRestartClaimDeadPidStale(t *testing.T) {
	e, _ := restartEnv(t)
	old := lostAgent(t, e, true)
	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	claim := fmt.Sprintf("%d:1", dead.Process.Pid)
	if err := Update(old.ID(), func(r *Record) { r.Restarting = claim }); err != nil {
		t.Fatal(err)
	}
	if err := RestartWarn(e.tm, old.ID(), io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, old); got.Machine != "spare" || got.Restarting != "" {
		t.Fatalf("record = %+v", got)
	}
}

// --on only means something for a lost Agent.
func TestResumeOnNeedsLost(t *testing.T) {
	newEnv(t)
	r := Record{Workspace: "ws", Name: "a", CLI: "claude", State: Stopped}
	if err := Save(r); err != nil {
		t.Fatal(err)
	}
	if err := ResumeOn(nil, r.ID(), config.Laptop, io.Discard); err == nil || !strings.Contains(err.Error(), "--on only") {
		t.Fatalf("err = %v", err)
	}
}

// The lost Machine still holds a copy the Follower removes once it answers,
// so --on refuses it rather than start a copy that would be removed too.
func TestRestartOnOldCopyRefused(t *testing.T) {
	e, _ := restartEnv(t)
	old := lostAgent(t, e, true)
	if err := RestartOn(e.tm, old.ID(), old.Machine, io.Discard); err == nil || !strings.Contains(err.Error(), "old copy") {
		t.Fatalf("err = %v", err)
	}
	if got := reload(t, old); !reflect.DeepEqual(got, old) {
		t.Fatalf("record\n%+v\nwant\n%+v", got, old)
	}
}

// A stopped Agent on a server moves to the laptop: fetched first, then
// restarted there with its conversation; the server copy is Abandoned.
func TestMoveStoppedToLaptop(t *testing.T) {
	e := newEnv(t)
	onMachine(t, sirbBin)
	argvClaude(t)
	old := lostAgent(t, e, true)
	if err := Update(old.ID(), func(cur *Record) { cur.State = Stopped }); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(os.Getenv("HOME"), 0o755)
	home := t.TempDir()
	oldHome := sessionHome
	sessionHome = func() (string, error) { return home, nil }
	t.Cleanup(func() { sessionHome = oldHome })
	if err := ResumeOn(e.tm, old.ID(), config.Laptop, io.Discard); err != nil {
		t.Fatal(err)
	}
	got := reload(t, old)
	if got.Machine != config.Laptop || !slices.Contains(got.Abandoned, old.Machine) {
		t.Fatalf("record = %+v", got)
	}
	if argv := argvOn(t, os.Getenv("HOME")); !strings.Contains(argv, "--continue") {
		t.Fatalf("argv = %q", argv)
	}
	// Its old server still holds a copy: moving back there is refused.
	if err := Update(old.ID(), func(cur *Record) { cur.State = Stopped }); err != nil {
		t.Fatal(err)
	}
	if err := ResumeOn(e.tm, old.ID(), "homebox", io.Discard); err == nil || !strings.Contains(err.Error(), "old copy") {
		t.Fatalf("err = %v", err)
	}
}

// A stopped laptop Agent moves to a server with its uncommitted work and
// conversation; its laptop Worktree goes, its branch stays.
func TestMoveLaptopToServer(t *testing.T) {
	e, spare := restartEnv(t)
	r, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: config.Laptop, Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	if err := Stop(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(r.Worktree, "wip.txt"), "half done\n", 0o644)
	home := t.TempDir()
	oldHome := sessionHome
	sessionHome = func() (string, error) { return home, nil }
	t.Cleanup(func() { sessionHome = oldHome })
	os.MkdirAll(filepath.Dir(filepath.Join(home, claudeKey(r.Worktree))), 0o755)
	writeFile(t, filepath.Join(home, claudeKey(r.Worktree)), `{"cwd":"`+r.Worktree+`"}`+"\n", 0o644)
	if err := ResumeOn(e.tm, r.ID(), "spare", io.Discard); err != nil {
		t.Fatal(err)
	}
	got := reload(t, r)
	if got.Machine != "spare" || len(got.Abandoned) != 0 || !strings.HasPrefix(got.Worktree, spare) {
		t.Fatalf("record = %+v", got)
	}
	if b, err := os.ReadFile(filepath.Join(got.Worktree, "wip.txt")); err != nil || string(b) != "half done\n" {
		t.Fatalf("wip on server: %q %v", b, err)
	}
	if argv := argvOn(t, spare); !strings.Contains(argv, "--continue") {
		t.Fatalf("argv = %q", argv)
	}
	if _, err := os.Stat(r.Worktree); !os.IsNotExist(err) {
		t.Fatalf("laptop Worktree left: %v", err)
	}
	if sh(t, e.root, "git", "branch", "--list", r.Branch) == "" {
		t.Fatal("branch deleted")
	}
}
