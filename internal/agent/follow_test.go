package agent

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/remote"
)

// followEnv saves remote Agent ws/a on homebox with a live local pane and
// returns a Follower whose Poll reports *state (or *pollErr) and whose Fetch
// counts calls.
func followEnv(t *testing.T) (e *env, f *Follower, rec Record, state *State, pollErr *error, fetches *int) {
	t.Helper()
	e = newEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := config.AddMachine(config.Machine{Name: "homebox", SSH: "me@homebox"}); err != nil {
		t.Fatal(err)
	}
	rec = Record{Workspace: "ws", Name: "a", CLI: "claude", Machine: "homebox", Root: e.root,
		Worktree: "/srv/w/ws/a", Branch: "sirb/a", Base: "HEAD", State: Working}
	pane, err := e.tm.NewWindow("agents", rec.ID(), e.root, []string{"sleep", "60"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.tm.TagPane(pane, rec.ID()); err != nil {
		t.Fatal(err)
	}
	rec.PaneID = pane
	if err := Save(rec); err != nil {
		t.Fatal(err)
	}
	s, n := Working, 0
	var perr error
	f = &Follower{
		Poll: func(m config.Machine) (RemoteStatus, error) {
			if perr != nil {
				return RemoteStatus{}, perr
			}
			return RemoteStatus{Agents: []RemoteAgent{{ID: rec.ID(), State: s, Title: "t-" + string(s)}}}, nil
		},
		Fetch: func(m config.Machine, r Record) error { n++; return nil },
		Keep:  func(config.Machine, Record) error { return nil },
	}
	return e, f, rec, &s, &perr, &n
}

func stateAt(t *testing.T, e *env, f *Follower, id string, at time.Time) State {
	t.Helper()
	if err := f.Follow(e.tm, at); err != nil {
		t.Fatal(err)
	}
	r, err := Load(id)
	if err != nil {
		t.Fatal(err)
	}
	return r.State
}

func TestFollowAppliesState(t *testing.T) {
	sent := captureSends(t)
	e, f, rec, state, _, fetches := followEnv(t)
	t0 := time.Unix(1_000_000, 0)
	if got := stateAt(t, e, f, rec.ID(), t0); got != Working {
		t.Fatalf("state = %s", got)
	}
	*state = Blocked
	if got := stateAt(t, e, f, rec.ID(), t0.Add(5*time.Second)); got != Blocked {
		t.Fatalf("state = %s", got)
	}
	if got, _ := Load(rec.ID()); got.Title != "t-blocked" {
		t.Fatalf("title = %q", got.Title)
	}
	if len(*sent) != 1 || *fetches != 0 { // no ref moved: nothing to fetch
		t.Fatalf("sends = %v, fetches = %d", *sent, *fetches)
	}
	st, at, ok := MachineStatus("homebox")
	if !ok || !at.Equal(t0.Add(5*time.Second)) || len(st.Agents) != 1 {
		t.Fatalf("cache = %+v %v %v", st, at, ok)
	}
}

// A commit that lands after done was reported (or a done→working→done
// inside one poll) moves a ref: each move is fetched, and a failed fetch is
// retried on the next poll.
func TestFollowFetchesOnRefChange(t *testing.T) {
	e, f, rec, _, _, _ := followEnv(t)
	head := "aaaa"
	f.Poll = func(config.Machine) (RemoteStatus, error) {
		return RemoteStatus{Agents: []RemoteAgent{{ID: rec.ID(), State: Done, Head: head}}}, nil
	}
	var fetches int
	var fail error
	f.Fetch = func(config.Machine, Record) error { fetches++; return fail }
	t0 := time.Unix(1_000_000, 0)
	step := func(i int) { f.Follow(e.tm, t0.Add(time.Duration(i)*5*time.Second)) }
	step(0) // first sight: the laptop has no such ref yet
	step(1) // unchanged
	head = "bbbb"
	step(2) // the commit after done
	if fetches != 2 {
		t.Fatalf("fetches = %d, want 2", fetches)
	}
	head, fail = "cccc", errors.New("offline")
	step(3)
	fail = nil
	step(4) // retried
	step(5)
	if fetches != 4 {
		t.Fatalf("fetches = %d, want 4", fetches)
	}
}

func TestUnreachableThenBack(t *testing.T) {
	e, f, rec, state, pollErr, _ := followEnv(t)
	t0 := time.Unix(1_000_000, 0)
	*pollErr = errors.New("no route to host")
	for _, s := range []int{0, 30} {
		if got := stateAt(t, e, f, rec.ID(), t0.Add(time.Duration(s)*time.Second)); got != Working {
			t.Fatalf("t=%d: state = %s", s, got)
		}
	}
	if got := stateAt(t, e, f, rec.ID(), t0.Add(61*time.Second)); got != Lost {
		t.Fatalf("t=61: state = %s", got)
	}
	*pollErr, *state = nil, Done
	if got := stateAt(t, e, f, rec.ID(), t0.Add(90*time.Second)); got != Done {
		t.Fatalf("t=90: state = %s", got)
	}
}

// A laptop waking from sleep: the last answer was an hour ago, but the 60s
// count starts at the first failed poll.
func TestWakeFromSleepNotLost(t *testing.T) {
	e, f, rec, _, pollErr, _ := followEnv(t)
	t0 := time.Unix(1_000_000, 0)
	if got := stateAt(t, e, f, rec.ID(), t0); got != Working {
		t.Fatalf("t=0: state = %s", got)
	}
	*pollErr = errors.New("no route to host")
	if got := stateAt(t, e, f, rec.ID(), t0.Add(3600*time.Second)); got != Working {
		t.Fatalf("t=3600: state = %s", got)
	}
	if got := stateAt(t, e, f, rec.ID(), t0.Add(3661*time.Second)); got != Lost {
		t.Fatalf("t=3661: state = %s", got)
	}
}

func TestDeadAttachPaneRespawned(t *testing.T) {
	e := newEnv(t)
	onMachine(t, sirbBin)
	r, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: "homebox", Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	e.waitCapture(t, r, "fake claude working")
	if err := e.tm.Kill(r.PaneID); err != nil {
		t.Fatal(err)
	}
	var w Watcher
	if err := w.Observe(e.tm, time.Now()); err != nil {
		t.Fatal(err)
	}
	f := &Follower{
		Poll: func(config.Machine) (RemoteStatus, error) {
			return RemoteStatus{Agents: []RemoteAgent{{ID: r.ID(), State: Working}}}, nil
		},
		Fetch: func(config.Machine, Record) error { return nil },
	}
	if err := f.Follow(e.tm, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, _ := Load(r.ID())
	if got.State == Stopped || got.PaneID == "" || got.PaneID == r.PaneID {
		t.Fatalf("record = %+v (old pane %s)", got, r.PaneID)
	}
	if cmd, _ := e.tm.Run("display-message", "-p", "-t", got.PaneID, "#{pane_start_command}"); !strings.Contains(cmd, "exec-remote") {
		t.Fatalf("new pane runs %q", cmd)
	}
	e.waitCapture(t, got, "fake claude working")
}

// Stop and Resume of a remote Agent go to its Machine Helper.
func TestRemoteStopResume(t *testing.T) {
	e := newEnv(t)
	home := onMachine(t, sirbBin)
	r, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: "homebox", Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	e.waitCapture(t, r, "fake claude working")
	if err := Stop(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load(r.ID()); got.State != Stopped {
		t.Fatalf("local state = %s", got.State)
	}
	if out, _ := runHelper(t, "helper", "status"); !strings.Contains(out, `"State":"stopped"`) {
		t.Fatalf("remote status = %s\nsessions: %s", out, remoteSessions(home))
	}
	if err := Resume(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	got, _ := Load(r.ID())
	if got.State != Working {
		t.Fatalf("local state = %s", got.State)
	}
	e.waitCapture(t, got, "fake claude working")
}

// runHelper runs the Machine Helper on homebox.
func runHelper(t *testing.T, args ...string) (string, error) {
	t.Helper()
	m, err := machineFor("homebox")
	if err != nil {
		t.Fatal(err)
	}
	return remote.Dial(m).Run(nil, append([]string{remote.HelperPath}, args...)...)
}

// blocked → lost → blocked notifies once: coming back is silent.
func TestBackFromLostIsSilent(t *testing.T) {
	sent := captureSends(t)
	e, f, rec, state, pollErr, _ := followEnv(t)
	t0 := time.Unix(1_000_000, 0)
	*state = Blocked
	if got := stateAt(t, e, f, rec.ID(), t0); got != Blocked {
		t.Fatalf("state = %s", got)
	}
	*pollErr = errors.New("no route to host")
	stateAt(t, e, f, rec.ID(), t0.Add(10*time.Second))
	if got := stateAt(t, e, f, rec.ID(), t0.Add(71*time.Second)); got != Lost {
		t.Fatalf("state = %s", got)
	}
	*pollErr = nil
	if got := stateAt(t, e, f, rec.ID(), t0.Add(80*time.Second)); got != Blocked {
		t.Fatalf("state = %s", got)
	}
	// One "needs you", one "is lost", and no second "needs you" on the way back.
	if len(*sent) != 2 || !strings.Contains((*sent)[0], "needs you") || !strings.HasPrefix((*sent)[1], "a is lost|homebox is not answering") {
		t.Fatalf("sends = %v", *sent)
	}
}

// A Machine left with nothing to follow forgets its outage: a new Agent
// there is not lost on its first failed poll.
func TestOutageForgottenWhenMachineIdle(t *testing.T) {
	e, f, rec, _, pollErr, _ := followEnv(t)
	t0 := time.Unix(1_000_000, 0)
	*pollErr = errors.New("no route to host")
	stateAt(t, e, f, rec.ID(), t0)
	if err := Delete(rec.ID()); err != nil {
		t.Fatal(err)
	}
	if err := f.Follow(e.tm, t0.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := Save(rec); err != nil {
		t.Fatal(err)
	}
	if got := stateAt(t, e, f, rec.ID(), t0.Add(70*time.Second)); got != Working {
		t.Fatalf("new Agent at t=70: state = %s", got)
	}
}

// A Machine whose poll hangs holds up nothing local: the watcher still
// sees a local Agent's pane die.
func TestHungPollDoesNotBlockObserve(t *testing.T) {
	gitIdentity(t)
	e, f, _, _, _, _ := followEnv(t)
	local := e.start(t, "x")
	waitDone(t, local)
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.Poll = func(config.Machine) (RemoteStatus, error) {
		close(entered)
		<-release
		return RemoteStatus{}, errors.New("released")
	}
	go f.Follow(e.tm, time.Now())
	<-entered
	if err := e.tm.Kill(local.PaneID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { var w Watcher; done <- w.Observe(e.tm, time.Now()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Observe blocked behind a hung poll")
	}
	if got, _ := Load(local.ID()); got.State != Stopped {
		t.Fatalf("local state = %s", got.State)
	}
}

// When the Machine an Agent was restarted away from answers again, the
// Follower removes the old copy there, once.
func TestFollowerRemovesOldCopy(t *testing.T) {
	e, f, rec, _, _, _ := followEnv(t)
	if err := config.AddMachine(config.Machine{Name: "spare", SSH: "me@spare"}); err != nil {
		t.Fatal(err)
	}
	if err := Update(rec.ID(), func(r *Record) { r.Machine, r.Abandoned = "spare", []string{"homebox"} }); err != nil {
		t.Fatal(err)
	}
	var rms []string
	f.Rm = func(m config.Machine, id string) error {
		rms = append(rms, m.Name+" "+id)
		return errors.New("ignored")
	}
	keepErr := errors.New("fetch failed")
	f.Keep = func(m config.Machine, r Record) error {
		rms = append(rms, "keep "+m.Name)
		return keepErr
	}
	t0 := time.Unix(1_000_000, 0)
	f.Follow(e.tm, t0.Add(-10*time.Second)) // its work can't be kept yet: nothing removed
	if len(rms) != 1 || rms[0] != "keep homebox" {
		t.Fatalf("calls = %v", rms)
	}
	rms, keepErr = nil, nil
	for i := 0; i < 3; i++ {
		if err := f.Follow(e.tm, t0.Add(time.Duration(i)*5*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if len(rms) != 2 || rms[0] != "keep homebox" || rms[1] != "homebox "+rec.ID() {
		t.Fatalf("calls = %v", rms)
	}
	if got, _ := Load(rec.ID()); len(got.Abandoned) != 0 || got.Machine != "spare" {
		t.Fatalf("record = %+v", got)
	}
}

// A Machine's status is untrusted: control characters (ESC) never reach the
// record, and an unknown State is ignored.
func TestFollowCleansRemoteStrings(t *testing.T) {
	e, f, rec, _, _, _ := followEnv(t)
	f.Poll = func(config.Machine) (RemoteStatus, error) {
		return RemoteStatus{Agents: []RemoteAgent{{ID: rec.ID(), State: "\x1b[2Jpwned", SubAgents: -3,
			Title: "\x1b]52;c;ZXZpbA==\x07fixing " + strings.Repeat("x", 100), Detected: "claude\x1b[31m"}}}, nil
	}
	if got := stateAt(t, e, f, rec.ID(), time.Unix(1_000_000, 0)); got != Working {
		t.Fatalf("state = %q", got)
	}
	got, _ := Load(rec.ID())
	if strings.ContainsAny(got.Title+got.Detected, "\x1b\x07") || len([]rune(got.Title)) > maxTitle || got.SubAgents != 0 {
		t.Fatalf("record = %+v", got)
	}
}
