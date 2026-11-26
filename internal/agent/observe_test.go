package agent

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gitIdentity(t *testing.T) {
	t.Helper()
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@t")
	}
}

func captureSends(t *testing.T) *[]string {
	t.Helper()
	var got []string
	old := send
	send = func(title, body string) error { got = append(got, title+"|"+body); return nil }
	t.Cleanup(func() { send = old })
	return &got
}

func TestHookDoneCommits(t *testing.T) {
	gitIdentity(t)
	e := newEnv(t)
	r := e.start(t, "x")
	writeFile(t, filepath.Join(r.Worktree, "new.txt"), "hi\n", 0o644)
	if err := Hook(r.ID(), "done"); err != nil {
		t.Fatal(err)
	}
	got, _ := Load(r.ID())
	if got.State != Done || got.Seen {
		t.Fatalf("record = %+v", got)
	}
	if msg := sh(t, r.Worktree, "git", "log", "-1", "--format=%s", "sirb/x"); msg != "sirb: x done" {
		t.Fatalf("last commit = %q", msg)
	}
}

func TestHookBlockedNotifiesOnce(t *testing.T) {
	gitIdentity(t)
	sent := captureSends(t)
	e := newEnv(t)
	r := e.start(t, "x")
	waitDone(t, r) // else its done could land between the two blocked
	for i := 0; i < 2; i++ {
		if err := Hook(r.ID(), "blocked"); err != nil {
			t.Fatal(err)
		}
	}
	if len(*sent) != 1 || (*sent)[0] != "x needs you|"+r.Workspace {
		t.Fatalf("sends = %v", *sent)
	}
	if got, _ := Load(r.ID()); got.State != Blocked {
		t.Fatalf("state = %s", got.State)
	}
}

func TestHookUnknownEvent(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "x")
	if err := Hook(r.ID(), "nope"); err == nil {
		t.Fatal("expected an error")
	}
}

func TestSubagentCountFloor(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "x")
	for _, ev := range []string{"subagent-stop", "subagent-start", "subagent-stop", "subagent-stop"} {
		if err := Hook(r.ID(), ev); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := Load(r.ID()); got.SubAgents != 0 {
		t.Fatalf("SubAgents = %d", got.SubAgents)
	}
	for i := 0; i < 2; i++ {
		if err := Hook(r.ID(), "subagent-start"); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := Load(r.ID()); got.SubAgents != 2 {
		t.Fatalf("SubAgents = %d", got.SubAgents)
	}
}

func TestCommitErrorDoesNotBlockStateChange(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "x")
	if err := Update(r.ID(), func(r *Record) { r.Worktree = filepath.Join(r.Worktree, "gone") }); err != nil {
		t.Fatal(err)
	}
	if err := Hook(r.ID(), "done"); err == nil || !strings.Contains(err.Error(), "commit") {
		t.Fatalf("err = %v", err)
	}
	if got, _ := Load(r.ID()); got.State != Done {
		t.Fatalf("state = %s", got.State)
	}
}

func TestMissingPaneMeansStopped(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "x")
	if err := e.tm.Kill(r.PaneID); err != nil {
		t.Fatal(err)
	}
	var w Watcher
	if err := w.Observe(e.tm, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load(r.ID()); got.State != Stopped {
		t.Fatalf("state = %s", got.State)
	}
}

func TestServerGoneMeansStopped(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "x")
	e.tm.Run("kill-server")
	var w Watcher
	if err := w.Observe(e.tm, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load(r.ID()); got.State != Stopped {
		t.Fatalf("state = %s", got.State)
	}
}

func TestReusedPaneIDMeansStopped(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "x")
	// The pane id now names a pane that belongs to another Agent.
	if err := e.tm.TagPane(r.PaneID, "ws/someone-else"); err != nil {
		t.Fatal(err)
	}
	var w Watcher
	if err := w.Observe(e.tm, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load(r.ID()); got.State != Stopped {
		t.Fatalf("state = %s", got.State)
	}
}

func TestStartTagsPane(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "x")
	panes, err := e.tm.Panes()
	if err != nil || panes[r.PaneID].Agent != r.ID() {
		t.Fatalf("panes = %+v, err = %v", panes, err)
	}
}

func TestStoppedNotAppliedToRestartedAgent(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "x")
	if err := e.tm.Kill(r.PaneID); err != nil {
		t.Fatal(err)
	}
	w := Watcher{beforeUpdate: func(id string) {
		if err := Update(id, func(cur *Record) { cur.PaneID = "%999" }); err != nil {
			t.Error(err)
		}
	}}
	if err := w.Observe(e.tm, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load(r.ID()); got.State != Working || got.PaneID != "%999" {
		t.Fatalf("record = %+v", got)
	}
}

func TestWatchingDoesNotOverrideNewerState(t *testing.T) {
	gitIdentity(t)
	e := newEnv(t)
	r := e.codexRecord(t, "race", "echo static; sleep 60", Working)
	e.waitCapture(t, r, "static")
	w := Watcher{beforeUpdate: func(id string) {
		// A hook moves the Agent to Idle after the pass read it as Working.
		if err := Update(id, func(cur *Record) { cur.State = Idle }); err != nil {
			t.Error(err)
		}
	}}
	now := time.Now()
	if err := w.Observe(e.tm, now); err != nil {
		t.Fatal(err)
	}
	if err := w.Observe(e.tm, now.Add(20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(t, r.ID()); got != Idle {
		t.Fatalf("state = %s, want idle (watcher's done was stale)", got)
	}
}

func TestHookIgnoredForStoppedAgent(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "x")
	if err := Update(r.ID(), func(cur *Record) { cur.State = Stopped }); err != nil {
		t.Fatal(err)
	}
	if err := Hook(r.ID(), "done"); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("err = %v", err)
	}
	if got := stateOf(t, r.ID()); got != Stopped {
		t.Fatalf("state = %s", got)
	}
}

func TestCommitHappensOutsideLock(t *testing.T) {
	gitIdentity(t)
	e := newEnv(t)
	r := e.start(t, "x")
	writeFile(t, filepath.Join(r.Worktree, "f"), "1", 0o644)
	// send runs after the commit; by then the lock must be free.
	old := send
	t.Cleanup(func() { send = old })
	send = func(string, string) error {
		done := make(chan error, 1)
		go func() { done <- Update(r.ID(), func(*Record) {}) }()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(2 * time.Second):
			t.Error("lock held while notifying")
		}
		return nil
	}
	if err := Hook(r.ID(), "blocked"); err != nil {
		t.Fatal(err)
	}
	if msg := sh(t, r.Worktree, "git", "log", "-1", "--format=%s"); msg != "sirb: x blocked" {
		t.Fatalf("commit = %q", msg)
	}
}

func TestObserveHooksAdapterIgnoresScreen(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "x") // claude has hooks
	waitDone(t, r)
	var w Watcher
	now := time.Now()
	for _, d := range []time.Duration{0, 20 * time.Second} {
		if err := w.Observe(e.tm, now.Add(d)); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := Load(r.ID()); got.State != Done {
		t.Fatalf("the screen changed a hooked Agent's state to %s", got.State)
	}
}

// codexRecord saves a codex Agent whose pane runs script.
func (e *env) codexRecord(t *testing.T, name, script string, state State) Record {
	t.Helper()
	pane, err := e.tm.NewWindow("agents", "w-"+name, e.root, []string{"sh", "-c", script}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.tm.TagPane(pane, "ws/"+name); err != nil {
		t.Fatal(err)
	}
	r := Record{Workspace: "ws", Name: name, CLI: "codex", Root: e.root, Worktree: e.root,
		Branch: "main", PaneID: pane, State: state, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := Save(r); err != nil {
		t.Fatal(err)
	}
	return r
}

func stateOf(t *testing.T, id string) State {
	t.Helper()
	r, err := Load(id)
	if err != nil {
		t.Fatal(err)
	}
	return r.State
}

func TestWatchingNoHooks(t *testing.T) {
	gitIdentity(t)
	sent := captureSends(t)
	e := newEnv(t)
	fixture, err := filepath.Abs("../adapter/testdata/codex-blocked.txt")
	if err != nil {
		t.Fatal(err)
	}
	blocked := e.codexRecord(t, "blk", "cat "+fixture+"; sleep 60", Working)
	counter := e.codexRecord(t, "cnt", "i=0; while :; do i=$((i+1)); echo line $i; sleep 0.2; done", Idle)
	static := e.codexRecord(t, "sta", "echo static screen; sleep 60", Working)
	e.waitCapture(t, blocked, "Press enter")
	e.waitCapture(t, static, "static screen")

	var w Watcher
	now := time.Now()
	if err := w.Observe(e.tm, now); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(t, blocked.ID()); got != Blocked {
		t.Fatalf("blocked pane: state = %s", got)
	}
	if len(*sent) != 1 || !strings.HasPrefix((*sent)[0], "blk needs you") {
		t.Fatalf("sends = %v", *sent)
	}
	if got := stateOf(t, counter.ID()); got != Idle {
		t.Fatalf("first sight must not change state, got %s", got)
	}

	time.Sleep(500 * time.Millisecond)
	if err := w.Observe(e.tm, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(t, counter.ID()); got != Working {
		t.Fatalf("steady output: state = %s", got)
	}
	if got := stateOf(t, static.ID()); got != Working {
		t.Fatalf("static for 1s: state = %s", got)
	}

	if err := w.Observe(e.tm, now.Add(16*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(t, static.ID()); got != Done {
		t.Fatalf("static for 16s: state = %s", got)
	}
	if got, _ := Load(static.ID()); got.Seen {
		t.Fatal("done must be unseen")
	}
}

func TestCodexDoneHookThenScreenChangeMeansWorking(t *testing.T) {
	e := newEnv(t)
	r := e.codexRecord(t, "cx", "echo one; read x; echo two; sleep 60", Working)
	e.waitCapture(t, r, "one")
	var w Watcher
	now := time.Now()
	if err := w.Observe(e.tm, now); err != nil {
		t.Fatal(err)
	}
	if err := Hook(r.ID(), "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.tm.Run("send-keys", "-t", r.PaneID, "Enter"); err != nil {
		t.Fatal(err)
	}
	e.waitCapture(t, r, "two")
	if err := w.Observe(e.tm, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(t, r.ID()); got != Working {
		t.Fatalf("state = %s", got)
	}
}

func TestObserveSkipsStopped(t *testing.T) {
	e := newEnv(t)
	r := e.codexRecord(t, "stp", "sleep 60", Stopped)
	if err := e.tm.Kill(r.PaneID); err != nil {
		t.Fatal(err)
	}
	var w Watcher
	if err := w.Observe(e.tm, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load(r.ID()); !got.UpdatedAt.Equal(r.UpdatedAt) {
		t.Fatal("stopped record was touched")
	}
}

func TestLoginEnvWarnsWhenKeychainUnavailable(t *testing.T) {
	old := getLogin
	t.Cleanup(func() { getLogin = old })
	var stderr strings.Builder

	getLogin = func(string) (string, string, bool, error) { return "", "", false, errors.New("no keyring") }
	if got, _ := loginEnv("claude", &stderr); len(got) != 0 {
		t.Fatalf("env = %v", got)
	}
	if want := "warning: keychain unavailable (no keyring); starting claude without a saved login\n"; stderr.String() != want {
		t.Fatalf("stderr = %q", stderr.String())
	}

	stderr.Reset()
	getLogin = func(string) (string, string, bool, error) { return "TOK", "sek", true, nil }
	if got, _ := loginEnv("claude", &stderr); got["TOK"] != "sek" || stderr.Len() != 0 {
		t.Fatalf("env = %v, stderr = %q", got, stderr.String())
	}
}

func TestObserveSkipsAgentWithoutPane(t *testing.T) {
	e := newEnv(t)
	r := Record{Workspace: "ws", Name: "new", CLI: "claude", Root: e.root, Worktree: e.root,
		State: Working, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := Save(r); err != nil {
		t.Fatal(err)
	}
	var w Watcher
	if err := w.Observe(e.tm, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(t, r.ID()); got != Working {
		t.Fatalf("state = %s", got)
	}
}

// No hook fires for a question a hooked CLI asks before it starts work (a
// folder-trust prompt), so the screen still marks it blocked.
func TestObserveHooksAdapterBlockedOnScreen(t *testing.T) {
	gitIdentity(t)
	captureSends(t)
	e := newEnv(t)
	r := e.codexRecord(t, "trust", "printf ' Quick safety check\n ❯ No, exit\n   Yes, I trust this folder\n'; sleep 60", Working)
	if err := Update(r.ID(), func(r *Record) { r.CLI = "claude" }); err != nil {
		t.Fatal(err)
	}
	e.waitCapture(t, r, "trust this folder")
	var w Watcher
	if err := w.Observe(e.tm, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(t, r.ID()); got != Blocked {
		t.Fatalf("state = %s", got)
	}
}

// waitDone waits for the fake claude's own `sirb hook done`, so a test's
// hooks do not race it.
func waitDone(t *testing.T, r Record) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for stateOf(t, r.ID()) != Done {
		if time.Now().After(deadline) {
			t.Fatal("the fake claude's done hook never arrived")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
