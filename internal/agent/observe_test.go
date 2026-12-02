package agent

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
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
	if len(*sent) != 1 || (*sent)[0] != "x needs you|x · "+r.Workspace {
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

// refSHA is the commit ref points at in dir, "" when there is none.
func refSHA(t *testing.T, dir, ref string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--verify", "-q", ref).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// waitRef waits for the done hook's Checkpoint, written after its State.
func waitRef(t *testing.T, dir, ref string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for refSHA(t, dir, ref) == "" {
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", ref)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// fakeSessionHome points SaveSession at a temp home and returns it.
func fakeSessionHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	old := sessionHome
	sessionHome = func() (string, error) { return home, nil }
	t.Cleanup(func() { sessionHome = old })
	return home
}

func TestWatcherCheckpointsEveryFiveMinutes(t *testing.T) {
	testCheckpointsEveryFiveMinutes(t, false)
}

// On a Machine Helper the Checkpoint also saves the conversation.
func TestHelperWatcherSavesSession(t *testing.T) {
	testCheckpointsEveryFiveMinutes(t, true)
}

func testCheckpointsEveryFiveMinutes(t *testing.T, onHelper bool) {
	gitIdentity(t)
	home := fakeSessionHome(t)
	e := newEnv(t)
	r := e.start(t, "x")
	waitDone(t, r) // its done hook checkpoints: start from no refs
	cp, ss := "refs/sirb/checkpoints/x", "refs/sirb/sessions/x"
	waitRef(t, e.root, cp)
	sh(t, e.root, "git", "update-ref", "-d", cp)
	sh(t, e.root, "git", "update-ref", "-d", ss)
	writeFile(t, filepath.Join(r.Worktree, "wip.txt"), "wip\n", 0o644)
	conv := filepath.Join(".claude", "projects", regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(r.Worktree, "-"), "s.jsonl")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(home, conv)), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, conv), "{}\n", 0o644)

	if onHelper {
		t.Setenv("SIRB_HELPER", "1") // after Start: only this Watcher is the helper
	}
	var w Watcher
	t0 := time.Now()
	if err := w.Observe(e.tm, t0); err != nil {
		t.Fatal(err)
	}
	if err := w.Observe(e.tm, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if refSHA(t, e.root, cp) != "" {
		t.Fatal("checkpointed before 5 minutes")
	}
	if err := w.Observe(e.tm, t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	first := refSHA(t, e.root, cp)
	if first == "" {
		t.Fatal("no checkpoint at 5 minutes")
	}
	if got := sh(t, e.root, "git", "show", cp+":wip.txt"); got != "wip" {
		t.Fatalf("wip.txt = %q", got)
	}
	if !onHelper {
		if refSHA(t, e.root, ss) != "" {
			t.Fatal("the laptop saved a session ref")
		}
	} else if got := sh(t, e.root, "git", "show", ss+":"+filepath.ToSlash(conv)); got != "{}" {
		t.Fatalf("session = %q", got)
	}
	session := refSHA(t, e.root, ss)
	if err := w.Observe(e.tm, t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if refSHA(t, e.root, cp) != first || refSHA(t, e.root, ss) != session {
		t.Fatal("a new commit when nothing changed")
	}
	if dirty := sh(t, r.Worktree, "git", "status", "--porcelain"); dirty != "?? wip.txt" {
		t.Fatalf("status = %q", dirty)
	}
}

func TestDoneCheckpointsAndRmDeletesRefs(t *testing.T) {
	gitIdentity(t)
	e := newEnv(t)
	r := e.start(t, "x")
	waitDone(t, r)
	cp := "refs/sirb/checkpoints/x"
	waitRef(t, e.root, cp)
	if refSHA(t, e.root, cp+"^{tree}") != refSHA(t, e.root, "sirb/x^{tree}") {
		t.Fatal("done did not checkpoint the Worktree")
	}
	sh(t, e.root, "git", "update-ref", "refs/sirb/sessions/x", "HEAD")
	if err := Remove(e.tm, r.ID(), false, false); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{cp, "refs/sirb/sessions/x"} {
		if refSHA(t, e.root, ref) != "" {
			t.Fatalf("%s still there", ref)
		}
	}
}

// Done says what finished; a bare shell tab finishing is not worth a ping.
func TestDoneNotifiesWhatFinished(t *testing.T) {
	sent := captureSends(t)
	r := Record{Workspace: "ws", Name: "a", CLI: "claude", Task: "Fix the login bug\nand more", State: Working}
	if post := transition(&r, Done); post != nil {
		post()
	}
	r.Title = strings.Repeat("t", 70)
	r.State = Working
	if post := transition(&r, Done); post != nil {
		post()
	}
	shell := Record{Workspace: "ws", Name: "s", CLI: Shell, State: Working}
	if post := transition(&shell, Done); post != nil {
		post()
	}
	want := []string{"a finished|Fix the login bug · ws", "a finished|" + strings.Repeat("t", 59) + "… · ws"}
	if !reflect.DeepEqual(*sent, want) {
		t.Fatalf("sends = %q", *sent)
	}
}

// tmux (or the Mac) restarted: sirb watch reopens what was running, and a
// tab gets its Claude conversation back. A tab the user stopped stays.
func TestRestoreAfterServerRestart(t *testing.T) {
	e := newEnv(t)
	r := e.start(t, "x")
	tab, err := StartShell(StartOpts{Dir: e.root, Name: "tab", Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	kept, err := StartShell(StartOpts{Dir: e.root, Name: "kept", Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	if err := Stop(e.tm, kept.ID()); err != nil {
		t.Fatal(err)
	}
	Update(tab.ID(), func(r *Record) { r.Session = "0b9c2f1e-1111-2222-3333-444455556666" })
	e.tm.Run("kill-server")
	var w Watcher // sirb ls on the way: marks, never reopens
	w.Observe(e.tm, time.Now())
	if err := e.tm.Ensure(); err != nil {
		t.Fatal(err)
	}
	w = Watcher{Restore: true}
	if err := w.Observe(e.tm, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{r.ID(), tab.ID()} {
		if got, _ := Load(id); got.State == Stopped || got.Vanished {
			t.Fatalf("%s not restored: %+v", id, got)
		}
	}
	if got, _ := Load(kept.ID()); got.State != Stopped {
		t.Fatalf("user-stopped tab came back: %s", got.State)
	}
	n, _ := Load(tab.ID())
	for i := 0; ; i++ {
		s, _ := e.tm.Run("capture-pane", "-p", "-t", n.PaneID)
		if strings.Contains(s, "claude --resume 0b9c2f1e-1111-2222-3333-444455556666") {
			break
		}
		if i == 50 {
			t.Fatalf("no resume typed:\n%s", s)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
