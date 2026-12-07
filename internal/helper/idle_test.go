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
	shas    map[string]string // checkpoint ref per Agent ID
}

func newFakeIdle(t *testing.T, provider string) *fakeIdle {
	t.Helper()
	t.Setenv("SIRB_HOME", t.TempDir())
	f := &fakeIdle{now: t0, shas: map[string]string{}}
	f.Idle = &Idle{
		Now:   func() time.Time { return f.now },
		Since: t0,
		Cloud: CloudInfo{Machine: "m-1", Provider: provider, Instance: "42", IdleMinutes: 15, BlockedHours: 2},
		Checkpoint: func(r agent.Record) error {
			f.calls = append(f.calls, "checkpoint "+r.ID())
			return f.cpErr
		},
		CheckpointSHA: func(r agent.Record) string { return f.shas[r.ID()] },
		Acked:         acked, // the real ~/.sirb/acked files that Ack writes
		Stop: func() error {
			f.calls = append(f.calls, "stop")
			return f.stopErr
		},
		Delete: func(token string) error {
			f.calls = append(f.calls, "delete "+token)
			return nil
		},
		Log: func(s string) { f.logs = append(f.logs, s) },
	}
	return f
}

func (f *fakeIdle) at(d time.Duration, recs ...agent.Record) {
	f.now = t0.Add(d)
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
	if err := Ack("ws/a", strings.Repeat("cd", 20)); err != nil {
		t.Fatal(err)
	}
	f.at(41*time.Minute, a)
	if len(got) != 0 {
		t.Fatalf("deleted on a stale ack: %q", got)
	}
	if err := Ack("ws/a", sha); err != nil {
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

func TestAckRefusesBadInput(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	for _, c := range [][2]string{{"../x", strings.Repeat("a", 40)}, {"ws/a", "nothex"}, {"ws/a", ""}} {
		if err := Ack(c[0], c[1]); err == nil {
			t.Errorf("Ack(%q, %q) succeeded", c[0], c[1])
		}
	}
	if err := Ack("ws/a", strings.Repeat("a", 40)); err != nil {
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
