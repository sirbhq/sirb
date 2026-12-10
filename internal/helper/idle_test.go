package helper

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/tmux"
)

var t0 = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)

// fakeIdle is an Idle with every outside effect recorded and a fake clock.
type fakeIdle struct {
	*Idle
	now     time.Time
	calls   []string // "checkpoint <id>", "stop", "delete <token>", in order
	logs    []string
	cpErr   error
	stopErr error
	delErr  error
	shas    map[string]string // checkpoint ref per Agent ID
	sess    map[string]string // session ref per Agent ID
	recs    []agent.Record    // what the last Tick got; List returns it plus extra
	extra   []agent.Record    // Agents started while the pass ran
	locks   int
}

func newFakeIdle(t *testing.T, provider string) *fakeIdle {
	t.Helper()
	t.Setenv("SIRB_HOME", t.TempDir())
	f := &fakeIdle{now: t0, shas: map[string]string{}, sess: map[string]string{}}
	f.Idle = &Idle{
		Now:   func() time.Time { return f.now },
		Since: t0,
		Cloud: CloudInfo{Machine: "m-1", Provider: provider, Instance: "42", IdleMinutes: 15, BlockedHours: 2},
		Checkpoint: func(r agent.Record) error {
			f.calls = append(f.calls, "checkpoint "+r.ID())
			return f.cpErr
		},
		Refs:  func(r agent.Record) (string, string) { return f.shas[r.ID()], f.sess[r.ID()] },
		Acked: acked, // the real ~/.sirb/acked files that Ack writes
		Lock: func() (func(), error) {
			f.locks++
			return func() {}, nil
		},
		List: func() ([]agent.Record, error) { return append(append([]agent.Record{}, f.recs...), f.extra...), nil },
		Stop: func() error {
			f.calls = append(f.calls, "stop")
			return f.stopErr
		},
		Delete: func(token string) error {
			f.calls = append(f.calls, "delete "+token)
			return f.delErr
		},
		Log: func(s string) { f.logs = append(f.logs, s) },
	}
	return f
}

func (f *fakeIdle) at(d time.Duration, recs ...agent.Record) {
	f.now = t0.Add(d)
	f.recs = recs
	f.Tick(recs)
}

func (f *fakeIdle) count(prefix string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func rec(name string, st agent.State, updated time.Time) agent.Record {
	return agent.Record{Workspace: "ws", Name: name, State: st, UpdatedAt: updated, Worktree: "/w/" + name, Root: "/r"}
}

func TestIdleStopsAWS(t *testing.T) {
	f := newFakeIdle(t, "aws")
	a := rec("a", agent.Done, t0)
	f.at(0, a)
	f.at(14*time.Minute, a)
	if len(f.calls) != 0 {
		t.Fatalf("acted before 15 min: %q", f.calls)
	}
	f.at(15*time.Minute, a)
	if want := []string{"checkpoint ws/a", "stop"}; fmt.Sprint(f.calls) != fmt.Sprint(want) {
		t.Fatalf("calls %q, want %q", f.calls, want)
	}
	f.at(16*time.Minute, a)
	f.at(30*time.Minute, a)
	if f.count("stop") != 1 {
		t.Fatalf("stop called %d times: %q", f.count("stop"), f.calls)
	}
}

// A failed Checkpoint never stops the Machine: it logs once and retries.
func TestIdleCheckpointFailureKeepsUp(t *testing.T) {
	f := newFakeIdle(t, "gcp")
	a := rec("a", agent.Done, t0)
	f.cpErr = errors.New("disk full")
	for s := 15 * 60; s < 15*60+5; s++ {
		f.at(time.Duration(s)*time.Second, a)
	}
	if f.count("stop") != 0 || f.count("checkpoint") != 5 {
		t.Fatalf("calls %q", f.calls)
	}
	if len(f.logs) != 1 || !strings.Contains(f.logs[0], "disk full") {
		t.Fatalf("logs %q", f.logs)
	}
	f.cpErr = nil
	f.at(16*time.Minute, a)
	if f.count("stop") != 1 {
		t.Fatalf("calls %q", f.calls)
	}
}

func TestBlockedKeepsUpTwoHours(t *testing.T) {
	f := newFakeIdle(t, "aws")
	b := rec("b", agent.Blocked, t0)
	f.at(time.Hour+59*time.Minute, b)
	if len(f.calls) != 0 || f.IdleSince() != nil {
		t.Fatalf("acted at 1h59m: %q (idle since %v)", f.calls, f.IdleSince())
	}
	f.at(2*time.Hour+15*time.Minute, b)
	if f.count("stop") != 1 || f.calls[0] != "checkpoint ws/b" {
		t.Fatalf("calls at 2h15m %q", f.calls)
	}
}

func TestWorkingResetsClock(t *testing.T) {
	f := newFakeIdle(t, "aws")
	f.at(10*time.Minute, rec("a", agent.Done, t0))
	if s := f.IdleSince(); s == nil || !s.Equal(t0) {
		t.Fatalf("idle since %v, want %v", s, t0)
	}
	f.at(14*time.Minute, rec("a", agent.Working, t0)) // activity
	if f.IdleSince() != nil {
		t.Fatal("idle while working")
	}
	done := rec("a", agent.Done, t0.Add(14*time.Minute))
	f.at(20*time.Minute, done)
	f.at(28*time.Minute, done)
	if len(f.calls) != 0 {
		t.Fatalf("stopped before 15 idle min after work: %q", f.calls)
	}
	f.at(29*time.Minute, done)
	if f.count("stop") != 1 {
		t.Fatalf("calls %q", f.calls)
	}
}

func TestIdleSelfDeleteNeedsAck(t *testing.T) {
	f := newFakeIdle(t, "hetzner")
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	t.Setenv("SIRB_HETZNER_API", srv.URL+"/v1")
	f.Delete = hetznerDelete(f.Cloud) // the real one, against the fake API

	sha := strings.Repeat("ab", 20)
	f.shas["ws/a"] = sha
	a := rec("a", agent.Done, t0)
	f.at(20*time.Minute, a)
	if f.count("delete") != 0 || len(got) != 0 {
		t.Fatalf("deleted unarmed and unacked: %q %q", f.calls, got)
	}
	f.Arm("hz-secret-token")
	f.at(21*time.Minute, a)
	if len(got) != 0 {
		t.Fatalf("deleted with no ack: %q", got)
	}
	if !strings.Contains(strings.Join(f.logs, "\n"), "waiting for the laptop to fetch ws/a") {
		t.Fatalf("logs %q", f.logs)
	}
	n := len(f.logs)
	f.at(40*time.Minute, a)
	if len(f.logs) != n {
		t.Fatalf("waiting logged again within the hour: %q", f.logs[n:])
	}
	// An old ack is not enough.
	if err := Ack("ws/a", strings.Repeat("cd", 20), "-"); err != nil {
		t.Fatal(err)
	}
	f.at(41*time.Minute, a)
	if len(got) != 0 {
		t.Fatalf("deleted on a stale ack: %q", got)
	}
	if err := Ack("ws/a", sha, "-"); err != nil {
		t.Fatal(err)
	}
	f.at(42*time.Minute, a)
	if len(got) != 1 || got[0] != "DELETE /v1/servers/42 Bearer hz-secret-token" {
		t.Fatalf("hetzner got %q", got)
	}
	f.at(43*time.Minute, a)
	if len(got) != 1 {
		t.Fatalf("deleted twice: %q", got)
	}
	if f.count("stop") != 0 {
		t.Fatal("stopped a Hetzner Machine")
	}
}

// An Agent with no Checkpoint ref is never taken as fetched.
func TestIdleNoCheckpointRefKeepsUp(t *testing.T) {
	f := newFakeIdle(t, "hetzner")
	f.Arm("tok")
	f.at(20*time.Minute, rec("a", agent.Done, t0))
	if f.count("delete") != 0 {
		t.Fatalf("calls %q", f.calls)
	}
	// A plain tab has no Worktree, so nothing to lose.
	f2 := newFakeIdle(t, "hetzner")
	f2.Arm("tok")
	f2.at(20*time.Minute, agent.Record{Workspace: agent.Tabs, Name: "shell", State: agent.Idle, UpdatedAt: t0})
	if f2.count("delete") != 1 {
		t.Fatalf("calls %q", f2.calls)
	}
}

// The ack must cover the saved conversation too: a newer session with an
// unchanged Checkpoint is not fetched yet.
func TestIdleDeleteNeedsSessionAck(t *testing.T) {
	f := newFakeIdle(t, "hetzner")
	f.Arm("tok")
	c1, s1, s2 := strings.Repeat("c1", 20), strings.Repeat("51", 20), strings.Repeat("52", 20)
	f.shas["ws/a"], f.sess["ws/a"] = c1, s1
	if err := Ack("ws/a", c1, s1); err != nil {
		t.Fatal(err)
	}
	f.Checkpoint = func(r agent.Record) error { // the idle Checkpoint saves a newer conversation
		f.sess[r.ID()] = s2
		return nil
	}
	a := rec("a", agent.Done, t0)
	f.at(20*time.Minute, a)
	if f.count("delete") != 0 {
		t.Fatalf("deleted before the new conversation was fetched: %q", f.calls)
	}
	if err := Ack("ws/a", c1, s2); err != nil {
		t.Fatal(err)
	}
	f.at(21*time.Minute, a)
	if f.count("delete") != 1 {
		t.Fatalf("calls %q", f.calls)
	}
}

// A failed Stop or Delete is retried once a minute, not every second.
func TestIdleRetriesAtMostEveryMinute(t *testing.T) {
	for _, prov := range []string{"aws", "hetzner"} {
		f := newFakeIdle(t, prov)
		f.Arm("tok")
		f.stopErr, f.delErr = errors.New("refused"), errors.New("refused")
		a := agent.Record{Workspace: agent.Tabs, Name: "shell", State: agent.Idle, UpdatedAt: t0}
		for s := 0; s <= 60; s++ {
			f.at(15*time.Minute+time.Duration(s)*time.Second, a)
		}
		if n := f.count("stop") + f.count("delete"); n < 1 || n > 2 {
			t.Fatalf("%s: %d attempts in 60 s: %q", prov, n, f.calls)
		}
		if len(f.logs) != 1 {
			t.Fatalf("%s: logs %q", prov, f.logs)
		}
	}
}

// An Agent started while the pass ran (seen under the lock) keeps the
// Machine up.
func TestIdleNewAgentUnderLockKeepsUp(t *testing.T) {
	for _, prov := range []string{"gcp", "hetzner"} {
		f := newFakeIdle(t, prov)
		f.Arm("tok")
		f.extra = []agent.Record{rec("new", agent.Done, t0)} // not even busy: a new ID is enough
		a := agent.Record{Workspace: agent.Tabs, Name: "shell", State: agent.Idle, UpdatedAt: t0}
		f.at(15*time.Minute, a)
		if f.locks != 1 || f.count("stop")+f.count("delete") != 0 {
			t.Fatalf("%s: locks %d, calls %q", prov, f.locks, f.calls)
		}
		f.extra = []agent.Record{{Workspace: agent.Tabs, Name: "shell", State: agent.Working, UpdatedAt: t0}}
		f.recs = nil
		f.at(16*time.Minute, a) // same IDs, but busy now
		if f.count("stop")+f.count("delete") != 0 {
			t.Fatalf("%s: calls %q", prov, f.calls)
		}
	}
}

// An Agent updated while the pass ran (a resumed tab: same ID, Idle,
// UpdatedAt now) restarts the Idle clock under the lock.
func TestIdleFreshUpdateUnderLockKeepsUp(t *testing.T) {
	for _, prov := range []string{"aws", "hetzner"} {
		f := newFakeIdle(t, prov)
		f.Arm("tok")
		a := agent.Record{Workspace: agent.Tabs, Name: "shell", State: agent.Idle, UpdatedAt: t0}
		resumed := a
		resumed.UpdatedAt = t0.Add(15 * time.Minute)
		f.List = func() ([]agent.Record, error) { return []agent.Record{resumed}, nil }
		f.at(15*time.Minute, a)
		if f.locks != 1 || f.count("stop")+f.count("delete") != 0 {
			t.Fatalf("%s: locks %d, calls %q", prov, f.locks, f.calls)
		}
		if s := f.IdleSince(); s == nil || !s.Equal(resumed.UpdatedAt) {
			t.Fatalf("%s: idle since %v, want %v", prov, s, resumed.UpdatedAt)
		}
		f.at(29*time.Minute, resumed)
		if f.count("stop")+f.count("delete") != 0 {
			t.Fatalf("%s: stopped 14 min after the resume: %q", prov, f.calls)
		}
		f.at(30*time.Minute, resumed)
		if f.count("stop")+f.count("delete") != 1 {
			t.Fatalf("%s: calls %q", prov, f.calls)
		}
	}
}

// helper start waits for the Idle decision's lock.
func TestStartTakesIdleLock(t *testing.T) {
	base := setup(t)
	unlock, err := lockIdle()
	if err != nil {
		t.Fatal(err)
	}
	h := newHelper(t)
	done := make(chan error, 1)
	go func() {
		_, err := h.Start(StartReq{Workspace: "ws", Name: "a", CLI: "claude", Task: "t", Base: base})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("start finished while the idle lock was held: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("start never finished")
	}
}

func TestAckRefusesBadInput(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	sha := strings.Repeat("a", 40)
	for _, c := range [][3]string{{"../x", sha, "-"}, {"ws/a", "nothex", "-"}, {"ws/a", "", "-"}, {"ws/a", sha, ""}, {"ws/a", sha, "x y"}} {
		if err := Ack(c[0], c[1], c[2]); err == nil {
			t.Errorf("Ack(%q, %q, %q) succeeded", c[0], c[1], c[2])
		}
	}
	if err := Ack("ws/a", sha, sha); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(config.Home(), "acked", "ws", "a"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi, err)
	}
}

func TestArmNeverOnDisk(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "sa") // short: a unix socket path must fit in sun_path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("SIRB_HOME", filepath.Join(root, "h"))
	t.Setenv("HOME", filepath.Join(root, "u"))
	sock := fmt.Sprintf("sirb-arm-%d", rand.Int63())
	t.Setenv("SIRB_TMUX_SOCKET", sock)
	t.Cleanup(func() { exec.Command("tmux", "-L", sock, "kill-server").Run() })
	t.Setenv("SIRB_BIN", sirbBin)
	t.Setenv("SIRB_HELPER", "1")
	t.Setenv("SIRB_HETZNER_API", "http://127.0.0.1:1/v1") // never reached: idle_minutes is 15
	os.MkdirAll(config.Home(), 0o700)
	info := `{"machine":"hetzner-1","provider":"hetzner","instance":"42","idle_minutes":15,"blocked_hours":2}`
	if err := os.WriteFile(filepath.Join(config.Home(), "cloud.json"), []byte(info), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := newSecret(t)

	status := func() Status {
		t.Helper()
		out, err := exec.Command(sirbBin, "helper", "status").Output()
		if err != nil {
			t.Fatalf("status: %v", err)
		}
		var st Status
		if err := json.Unmarshal(out, &st); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if !strings.Contains(string(out), `"armed":`) {
			t.Fatalf("status has no armed: %s", out)
		}
		return st
	}
	if status().Armed {
		t.Fatal("armed before arm")
	}
	c := exec.Command(sirbBin, "helper", "arm")
	c.Stdin = strings.NewReader(secret + "\n")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("arm: %v\n%s", err, out)
	}
	var st Status
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if st = status(); st.Armed {
			break
		}
	}
	if !st.Armed || st.IdleSince == nil {
		t.Fatalf("status after arm: armed %v, idle since %v", st.Armed, st.IdleSince)
	}
	fi, err := os.Stat(filepath.Join(config.Home(), "arm.sock"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("arm.sock: %v %v", fi, err)
	}

	out, err := exec.Command("grep", "-rl", "-D", "skip", secret, root).CombinedOutput() // -D skip: arm.sock
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {                      // 1: no match
		t.Fatalf("grep %s: %v\n%s", root, err, out)
	}
	tm := &tmux.Client{Socket: sock}
	envs := []string{"-g"}
	sessions, err := tm.Run("list-sessions", "-F", "#{session_name}")
	if err != nil {
		t.Fatalf("tmux list-sessions: %v\n%s", err, sessions)
	}
	for _, s := range strings.Fields(sessions) {
		envs = append(envs, "-t="+s)
	}
	for _, e := range envs {
		got, err := tm.Run("show-environment", e)
		if err != nil || strings.Contains(got, secret) {
			t.Fatalf("tmux show-environment %s: %v\n%s", e, err, got)
		}
	}
	ps, err := exec.Command("ps", "-A", "-ww", "-o", "args").CombinedOutput()
	if err != nil {
		t.Fatalf("ps: %v\n%s", err, ps)
	}
	if bytes.Contains(ps, []byte(secret)) {
		t.Fatal("secret in a process's args")
	}
}
