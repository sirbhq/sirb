package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/remote"
	"github.com/sirbhq/sirb/internal/testenv"
	"github.com/sirbhq/sirb/internal/usage"
)

const testHostPub = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestHostKey"

// cloudWatchEnv is newEnv plus a fake provider fp behind cloud accounts aws
// and hetzner, and Cloud Machine aws-1 (instance 101, running, at
// 10.9.9.9 with its host key trusted) behind the fake ssh. It returns the
// fake remote home.
func cloudWatchEnv(t *testing.T) (*env, *fakeProvider, config.Machine, string) {
	t.Helper()
	e := newEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	home := testenv.FakeSSH(t)
	fp := newFakeProvider()
	oldFor, oldPoll, oldSSH, oldLogin, oldStatus, oldFetch := providerFor, cloudPoll, cloudSSHWait, getLogin, pollStatus, sweepFetch
	oldListed := orphansListed
	providerFor = func(config.Cloud) (cloud.Provider, error) { return fp, nil }
	cloudPoll, cloudSSHWait = 10*time.Millisecond, 20*time.Second
	getLogin = func(string) (string, string, bool, error) { return "", "", false, nil } // never the keychain
	orphansListed = time.Time{}
	t.Cleanup(func() {
		providerFor, cloudPoll, cloudSSHWait, getLogin, pollStatus, sweepFetch = oldFor, oldPoll, oldSSH, oldLogin, oldStatus, oldFetch
		orphansListed = oldListed
	})
	for _, c := range []config.Cloud{{Name: "aws", Provider: "aws", Region: "us-east-1"}, {Name: "hetzner", Provider: "hetzner", Region: "nbg1"}} {
		if err := config.AddCloud(c); err != nil {
			t.Fatal(err)
		}
	}
	m := config.Machine{Name: "aws-1", SSH: "me@10.9.9.9", Cloud: "aws", Instance: "101", PriceUSD: 0.04}
	if err := config.AddMachine(m); err != nil {
		t.Fatal(err)
	}
	fp.insts["101"] = cloud.Instance{ID: "101", PriceUSD: 0.04}
	if err := cloud.TrustHost(m.Name, "10.9.9.9", testHostPub); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"} {
		t.Setenv(k, v)
	}
	return e, fp, m, home
}

// saveRemote saves remote Agent ws/<name> on machine in state.
func saveRemote(t *testing.T, e *env, name, machine string, state State) Record {
	t.Helper()
	r := Record{Workspace: "ws", Name: name, CLI: "claude", Machine: machine, Root: e.root,
		Worktree: "/srv/w/ws/" + name, Branch: "sirb/" + name, Base: "HEAD", State: state, PaneID: "%999"}
	if err := Save(r); err != nil {
		t.Fatal(err)
	}
	return r
}

// commitRef points ref at a new commit (message msg) in root and returns it.
func commitRef(t *testing.T, root, ref, msg string) string {
	t.Helper()
	tree := sh(t, root, "git", "rev-parse", "HEAD^{tree}")
	c := sh(t, root, "git", "commit-tree", tree, "-p", "HEAD", "-m", msg)
	sh(t, root, "git", "update-ref", ref, c)
	return c
}

func lastState(t *testing.T, machine string) cloud.State {
	t.Helper()
	s, _, _ := cloud.Last(machine)
	return s
}

func inConfig(t *testing.T, name string) bool {
	t.Helper()
	g, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	_, ok := config.FindMachine(g, name)
	return ok
}

// A Cloud Machine that stopped (its helper shut it down when Idle) does not
// answer ssh; its provider says stopped, so its Agents are stopped, never
// lost. The provider is asked at most once a minute and a known stopped
// Machine is not dialled.
func TestStoppedNotLost(t *testing.T) {
	e, fp, _, _ := cloudWatchEnv(t)
	r := saveRemote(t, e, "a", "aws-1", Working)
	fp.stopped["101"] = cloud.Stopped
	polls := 0
	f := &Follower{
		Poll: func(config.Machine) (RemoteStatus, error) {
			polls++
			return RemoteStatus{}, errors.New("ssh: connect timed out")
		},
		Fetch: func(config.Machine, Record) error { return nil },
		Keep:  func(config.Machine, Record) error { return nil },
	}
	t0 := time.Now()
	for _, s := range []int{0, 3, 30, 61, 90, 125} {
		if got := stateAt(t, e, f, r.ID(), t0.Add(time.Duration(s)*time.Second)); got != Stopped {
			t.Fatalf("t=%d: state = %s", s, got)
		}
	}
	if got := reload(t, r); got.Vanished {
		t.Fatalf("record %+v", got)
	}
	if fp.gets["101"] != 3 { // at 0, 61 and 125
		t.Fatalf("provider Gets = %d", fp.gets["101"])
	}
	if polls != 1 {
		t.Fatalf("ssh polls = %d", polls)
	}
	if s := lastState(t, "aws-1"); s != cloud.Stopped {
		t.Fatalf("ledger %s", s)
	}
	if s := CloudState("aws-1"); s != "stopped" {
		t.Fatalf("cloud state %q", s)
	}
	// Started again elsewhere (sirb resume): seen running, it is polled.
	delete(fp.stopped, "101")
	f.Poll = func(config.Machine) (RemoteStatus, error) { polls++; return RemoteStatus{}, nil }
	f.Follow(e.tm, t0.Add(190*time.Second))
	if polls != 2 || lastState(t, "aws-1") != cloud.Running || CloudState("aws-1") != "running" {
		t.Fatalf("polls %d, ledger %s, state %q", polls, lastState(t, "aws-1"), CloudState("aws-1"))
	}
}

// Running at the provider but silent: the wave 2 lost rules.
func TestRunningButSilentIsLost(t *testing.T) {
	e, _, _, _ := cloudWatchEnv(t)
	r := saveRemote(t, e, "a", "aws-1", Working)
	f := &Follower{Poll: func(config.Machine) (RemoteStatus, error) { return RemoteStatus{}, errors.New("down") }}
	t0 := time.Now()
	if got := stateAt(t, e, f, r.ID(), t0); got != Working {
		t.Fatal(got)
	}
	if got := stateAt(t, e, f, r.ID(), t0.Add(61*time.Second)); got != Lost {
		t.Fatal(got)
	}
}

// sirb resume of an Agent whose Cloud Machine stopped starts the Machine;
// it comes back on a new IP, which goes into config and known_hosts with the
// same host key, and the Agent runs again in its Worktree.
func TestResumeNewIP(t *testing.T) {
	e, fp, m, _ := cloudWatchEnv(t)
	if err := remote.InstallHelper(remote.Dial(m), remote.Info{}, "test", sirbBin); err != nil {
		t.Fatal(err)
	}
	writeFile(t, mustLook(t, "claude"), "#!/bin/sh\necho \"fake claude working $SIRB_RESUME\"\nsleep 60\n", 0o755)
	r, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: "aws-1", Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	e.waitCapture(t, r, "fake claude working")
	if err := Stop(e.tm, r.ID()); err != nil {
		t.Fatal(err)
	}
	fp.stopped["101"] = cloud.Stopped
	var note bytes.Buffer
	if err := ResumeOn(e.tm, r.ID(), "", &note); err != nil {
		t.Fatal(err, note.String())
	}
	if !slices.Equal(fp.started, []string{"101"}) {
		t.Fatal("started", fp.started)
	}
	g, _ := config.LoadGlobal()
	if got, _ := config.FindMachine(g, "aws-1"); got.SSH != "me@127.0.0.1" {
		t.Fatalf("config ssh %q", got.SSH)
	}
	kh, _ := os.ReadFile(filepath.Join(config.Home(), "ssh", "known_hosts"))
	if !strings.Contains(string(kh), "127.0.0.1 "+testHostPub+" sirb:aws-1") || strings.Contains(string(kh), "10.9.9.9") {
		t.Fatalf("known_hosts %q", kh)
	}
	got := reload(t, r)
	if got.State != Working || got.Worktree != r.Worktree || got.Machine != "aws-1" {
		t.Fatalf("record %+v", got)
	}
	e.waitCapture(t, got, "fake claude working 1")
	if lastState(t, "aws-1") != cloud.Running {
		t.Fatal("ledger", lastState(t, "aws-1"))
	}
}

// Two starts of the same stopped Machine (two sirb new, or a resume and a
// sirb new) both succeed: the second finds it running and does not Start.
func TestStartCloudAlreadyRunning(t *testing.T) {
	_, fp, m, _ := cloudWatchEnv(t)
	for _, st := range []cloud.State{cloud.Running, cloud.Starting} {
		if st == cloud.Starting {
			fp.stopped["101"] = cloud.Starting
			go func() { time.Sleep(50 * time.Millisecond); fp.mu.Lock(); delete(fp.stopped, "101"); fp.mu.Unlock() }()
		}
		if _, err := StartCloud(context.Background(), m, nil); err != nil {
			t.Fatal(st, err)
		}
	}
	if len(fp.started) != 0 {
		t.Fatal("started", fp.started)
	}
}

// stoppedFor sets up aws-1 stopped since d ago, holding Agent a whose
// latest known Checkpoint (in the status cache) is cached; the laptop has
// local. It returns the record.
func stoppedFor(t *testing.T, e *env, fp *fakeProvider, now time.Time, d time.Duration, cached string) Record {
	t.Helper()
	r := saveRemote(t, e, "a", "aws-1", Stopped)
	commitRef(t, e.root, "refs/heads/sirb/a", "branch")
	fp.stopped["101"] = cloud.Stopped
	if err := writeCache("aws-1", machineCache{RemoteStatus{Agents: []RemoteAgent{{ID: r.ID(), State: Stopped, Checkpoint: cached}}}, now.Add(-d)}); err != nil {
		t.Fatal(err)
	}
	if err := cloud.Record("aws-1", cloud.Stopped, 0.04, now.Add(-d)); err != nil {
		t.Fatal(err)
	}
	return r
}

// branchHead is the laptop's refs/heads/sirb/a (the Machine reports the same).
func branchHead(t *testing.T, e *env) string {
	t.Helper()
	return sh(t, e.root, "git", "rev-parse", "refs/heads/sirb/a")
}

// A stopped AWS/GCP Machine is deleted after delete_after_hours, and only
// when the laptop has its work; the Result Branch and Checkpoint stay.
func TestDeleteAfter24hOnlyWhenFetched(t *testing.T) {
	e, fp, _, _ := cloudWatchEnv(t)
	now := time.Now()
	cp := commitRef(t, e.root, "refs/sirb/checkpoints/a", "checkpoint")
	r := stoppedFor(t, e, fp, now, 23*time.Hour, cp)
	pollStatus = func(m config.Machine) (RemoteStatus, error) {
		return RemoteStatus{Agents: []RemoteAgent{{ID: r.ID(), State: Stopped, Checkpoint: cp, Head: branchHead(t, e)}}}, nil
	}
	sweepFetch = func(config.Machine, Record) error { fp.event("fetch"); return nil }
	if err := CloudSweep(now); err != nil {
		t.Fatal(err)
	}
	if len(fp.deleted) != 0 || !inConfig(t, "aws-1") {
		t.Fatal("deleted at 23 h", fp.deleted)
	}
	if err := CloudSweep(now.Add(2 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Even with everything fetched by the cache's word, it is started and
	// fetched first: the cache may be older than the Machine's last work.
	if want := []string{"start 101", "fetch", "delete 101"}; !slices.Equal(fp.events, want) {
		t.Fatalf("events %q, want %q", fp.events, want)
	}
	if inConfig(t, "aws-1") {
		t.Fatal("still in config")
	}
	if _, ok := cloud.HostPub("aws-1"); ok {
		t.Fatal("known_hosts line kept")
	}
	if s := lastState(t, "aws-1"); s != cloud.Gone {
		t.Fatal("ledger", s)
	}
	if got := sh(t, e.root, "git", "rev-parse", "refs/sirb/checkpoints/a"); got != cp {
		t.Fatal("checkpoint ref", got)
	}
	sh(t, e.root, "git", "rev-parse", "--verify", "refs/heads/sirb/a")
	if got := reload(t, r); got.State != Stopped || got.Vanished {
		t.Fatalf("record %+v", got)
	}
}

// Unfetched work on a Machine due for deletion: Start it, fetch, then Delete.
func TestDeleteStartsToFetch(t *testing.T) {
	e, fp, _, _ := cloudWatchEnv(t)
	now := time.Now()
	commitRef(t, e.root, "refs/sirb/checkpoints/a", "old checkpoint")
	newer := commitRef(t, e.root, "refs/sirb/newer", "newer checkpoint")
	r := stoppedFor(t, e, fp, now, 25*time.Hour, newer)
	status := func(config.Machine) (RemoteStatus, error) {
		return RemoteStatus{Agents: []RemoteAgent{{ID: r.ID(), State: Stopped, Checkpoint: newer, Head: branchHead(t, e)}}}, nil
	}
	pollStatus = status
	fail := errors.New("fetch failed")
	sweepFetch = func(m config.Machine, got Record) error {
		fp.event("fetch " + got.ID())
		if fail != nil {
			return fail
		}
		sh(t, e.root, "git", "update-ref", "refs/sirb/checkpoints/a", newer)
		return nil
	}
	sends := captureSends(t)
	// A failed fetch never deletes, and the user hears of it once a day.
	if err := CloudSweep(now); err == nil {
		t.Fatal("no error")
	}
	if want := []string{"start 101", "fetch ws/a"}; !slices.Equal(fp.events, want) {
		t.Fatalf("events %q, want %q", fp.events, want)
	}
	want := "aws-1 was not deleted: sirb could not fetch its work (fetch failed)|sirb tries again in a day; see: sirb cloud ls"
	if !slices.Equal(*sends, []string{want}) {
		t.Fatalf("sends %q", *sends)
	}
	fp.stopped["101"] = cloud.Stopped
	cloud.Record("aws-1", cloud.Stopped, 0.04, now.Add(-25*time.Hour))
	orphansListed = time.Time{}
	if err := CloudSweep(now.Add(time.Hour)); err == nil || len(*sends) != 1 {
		t.Fatalf("second failure: %v, sends %q", err, *sends)
	}
	// Its helper stops it again; 24 h later the sweep tries again.
	fail, fp.events = nil, nil
	fp.stopped["101"] = cloud.Stopped
	cloud.Record("aws-1", cloud.Stopped, 0.04, now)
	if err := CloudSweep(now.Add(25 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if want := []string{"start 101", "fetch ws/a", "delete 101"}; !slices.Equal(fp.events, want) {
		t.Fatalf("events %q, want %q", fp.events, want)
	}
	if inConfig(t, "aws-1") || lastState(t, "aws-1") != cloud.Gone {
		t.Fatal("not forgotten")
	}
}

// The laptop was closed while the Agent worked: the helper checkpointed and
// stopped with no poll between, so the cache lists the Checkpoint the laptop
// already has. The sweep still starts and fetches, and the newer work is
// local before Delete.
func TestDeleteFetchesDespiteStaleCache(t *testing.T) {
	e, fp, _, _ := cloudWatchEnv(t)
	now := time.Now()
	old := commitRef(t, e.root, "refs/sirb/checkpoints/a", "old checkpoint")
	newer := commitRef(t, e.root, "refs/sirb/newer", "newer checkpoint")
	r := stoppedFor(t, e, fp, now, 25*time.Hour, old) // cache == local: looks fetched
	pollStatus = func(config.Machine) (RemoteStatus, error) {
		return RemoteStatus{Agents: []RemoteAgent{{ID: r.ID(), State: Stopped, Checkpoint: newer, Head: branchHead(t, e)}}}, nil
	}
	sweepFetch = func(config.Machine, Record) error {
		fp.event("fetch")
		sh(t, e.root, "git", "update-ref", "refs/sirb/checkpoints/a", newer)
		return nil
	}
	if err := CloudSweep(now); err != nil {
		t.Fatal(err)
	}
	if want := []string{"start 101", "fetch", "delete 101"}; !slices.Equal(fp.events, want) {
		t.Fatalf("events %q, want %q", fp.events, want)
	}
	if got := sh(t, e.root, "git", "rev-parse", "refs/sirb/checkpoints/a"); got != newer {
		t.Fatalf("local checkpoint %s, want the newer %s", got, newer)
	}
}

// A single gone from the provider is not proof: gone then running keeps
// the Machine; gone twice a minute apart but still listed keeps it; gone
// twice and absent from List forgets it.
func TestGoneNeedsConfirmation(t *testing.T) {
	e, fp, _, _ := cloudWatchEnv(t)
	r := saveRemote(t, e, "a", "aws-1", Stopped)
	f := &Follower{Poll: func(config.Machine) (RemoteStatus, error) { return RemoteStatus{}, errors.New("down") }}
	t0 := time.Now()
	at := func(s int) {
		t.Helper()
		f.Follow(e.tm, t0.Add(time.Duration(s)*time.Second))
	}
	fp.stopped["101"] = cloud.Gone
	at(0)
	if !inConfig(t, "aws-1") {
		t.Fatal("forgotten on one gone")
	}
	delete(fp.stopped, "101") // running again: the first gone is forgotten
	at(61)
	fp.stopped["101"] = cloud.Gone
	at(122)
	if !inConfig(t, "aws-1") {
		t.Fatal("forgotten: gone, running, gone")
	}
	fp.listed = []cloud.Instance{{ID: "101"}}
	at(183)
	if !inConfig(t, "aws-1") {
		t.Fatal("forgotten while still listed")
	}
	fp.listed = nil
	at(244)
	if inConfig(t, "aws-1") || lastState(t, "aws-1") != cloud.Gone {
		t.Fatal("not forgotten after gone twice and absent from List")
	}
	if got := reload(t, r); got.State != Stopped || got.Machine != "aws-1" {
		t.Fatalf("record %+v", got)
	}
}

// A forgotten Machine's name is not reused while an Agent record names it:
// otherwise its Agents would resume on the new Machine instead of
// restarting from their Checkpoint.
func TestNameNotReused(t *testing.T) {
	fp := newFakeProvider()
	cloudEnv(t, fp)
	if err := Save(Record{Workspace: "ws", Name: "a", CLI: "claude", Machine: "hetzner-1", State: Stopped}); err != nil {
		t.Fatal(err)
	}
	m, err := CreateCloud(context.Background(), hetznerAcct, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "hetzner-2" {
		t.Fatal(m.Name)
	}
}

// A Cloud Machine that vanished at its provider is forgotten: config entry
// and known_hosts line go, its Agents stop (not vanished), and resume
// restarts them from their Checkpoint elsewhere.
func TestGoneMachineRestartsFromCheckpoint(t *testing.T) {
	e := newEnv(t)
	onMachine(t, sirbBin)
	argvClaude(t)
	fp := newFakeProvider()
	oldFor, oldLogin := providerFor, getLogin
	providerFor = func(config.Cloud) (cloud.Provider, error) { return fp, nil }
	getLogin = func(string) (string, string, bool, error) { return "", "", false, nil }
	t.Cleanup(func() { providerFor, getLogin = oldFor, oldLogin })
	old := lostAgent(t, e, true)
	// Make its Machine a Cloud Machine (same fake ssh as homebox).
	if err := config.AddCloud(config.Cloud{Name: "aws", Provider: "aws"}); err != nil {
		t.Fatal(err)
	}
	if err := config.AddMachine(config.Machine{Name: "aws-1", SSH: "me@homebox", Cloud: "aws", Instance: "101"}); err != nil {
		t.Fatal(err)
	}
	cloud.TrustHost("aws-1", "10.9.9.9", testHostPub)
	if err := Update(old.ID(), func(r *Record) { r.Machine, r.State = "aws-1", Working }); err != nil {
		t.Fatal(err)
	}
	spare := addSpare(t, sirbBin)
	placeOnSpare(t)
	pollStatus = func(m config.Machine) (RemoteStatus, error) {
		if m.Name == "spare" {
			return RemoteStatus{Machine: usage.MachineStatus{MemPct: 10, MemAvailGB: 30}}, nil
		}
		return RemoteStatus{}, errors.New("down")
	}
	f := &Follower{Poll: func(config.Machine) (RemoteStatus, error) { return RemoteStatus{}, errors.New("no route to host") }}
	t0 := time.Now()
	f.Follow(e.tm, t0)
	if !inConfig(t, "aws-1") {
		t.Fatal("forgotten on one gone")
	}
	f.Follow(e.tm, t0.Add(61*time.Second)) // gone again, and not in List
	if inConfig(t, "aws-1") {
		t.Fatal("gone Machine still in config")
	}
	if _, ok := cloud.HostPub("aws-1"); ok {
		t.Fatal("known_hosts line kept")
	}
	if s := lastState(t, "aws-1"); s != cloud.Gone {
		t.Fatal("ledger", s)
	}
	if got := reload(t, old); got.State != Stopped || got.Vanished {
		t.Fatalf("record %+v", got)
	}
	if len(fp.deleted) != 0 {
		t.Fatal("deleted", fp.deleted)
	}
	var note bytes.Buffer
	if err := ResumeOn(e.tm, old.ID(), "", &note); err != nil {
		t.Fatal(err, note.String())
	}
	got := reload(t, old)
	if got.Machine != "spare" || got.State != Working || !strings.HasPrefix(got.Worktree, spare) {
		t.Fatalf("record %+v", got)
	}
	if a, b := treeOf(t, got.Worktree, "HEAD"), treeOf(t, e.root, "refs/sirb/checkpoints/"+old.Name); a != b {
		t.Fatalf("HEAD tree %s, checkpoint tree %s", a, b)
	}
}

// An Owned Machine is never deleted: not by the sweep (even with a stopped
// ledger line or an orphan instance of its name), not by DeleteCloud, and
// the Follower never asks a provider about it.
func TestOwnedMachineNeverDeleted(t *testing.T) {
	e, fp, _, _ := cloudWatchEnv(t)
	empty := newFakeProvider() // the hetzner account has no instances
	providerFor = func(c config.Cloud) (cloud.Provider, error) {
		if c.Provider == "hetzner" {
			return empty, nil
		}
		return fp, nil
	}
	sends := captureSends(t)
	owned := config.Machine{Name: "homebox", SSH: "me@homebox"}
	if err := config.AddMachine(owned); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	cloud.Record("homebox", cloud.Stopped, 0, now.Add(-48*time.Hour))
	fp.listed = []cloud.Instance{
		{ID: "i-0abc", Name: "homebox", Label: "homebox", State: cloud.Running, PriceUSD: 0.0416},
		{ID: "101", Name: "aws-1", Label: "aws-1", State: cloud.Running, PriceUSD: 0.04},
	}
	pollStatus = func(m config.Machine) (RemoteStatus, error) { return RemoteStatus{}, nil }
	if err := CloudSweep(now); err != nil {
		t.Fatal(err)
	}
	if err := DeleteCloud(context.Background(), owned, nil); err == nil {
		t.Fatal("DeleteCloud of an Owned Machine")
	}
	if len(fp.deleted) != 0 || !inConfig(t, "homebox") {
		t.Fatal("deleted", fp.deleted)
	}
	want := "aws i-0abc is labelled sirb but not in your config ($0.04/h): sirb cloud ls|it may hold work sirb has not fetched"
	if !slices.Equal(*sends, []string{want}) {
		t.Fatalf("sends %q", *sends)
	}
	// Once per instance per day, across a restart of the watcher.
	orphansListed = time.Time{}
	CloudSweep(now.Add(2 * time.Hour))
	if len(*sends) != 1 {
		t.Fatalf("sends %q", *sends)
	}
	orphansListed = time.Time{}
	CloudSweep(now.Add(25 * time.Hour))
	if len(*sends) != 2 {
		t.Fatalf("sends %q", *sends)
	}
	// Unreachable Owned Machine: lost, and no provider is asked.
	r := saveRemote(t, e, "a", "homebox", Working)
	f := &Follower{Poll: func(m config.Machine) (RemoteStatus, error) {
		if m.Name == "homebox" {
			return RemoteStatus{}, errors.New("down")
		}
		return RemoteStatus{}, nil
	}}
	for _, s := range []int{0, 61} {
		f.Follow(e.tm, now.Add(time.Duration(s)*time.Second))
	}
	if got := reload(t, r); got.State != Lost {
		t.Fatal(got.State)
	}
	if len(fp.gets) != 0 || len(fp.deleted) != 0 {
		t.Fatal("asked the provider", fp.gets, fp.deleted)
	}
}

// After each Checkpoint fetch from a Cloud Machine the laptop acks it; an
// unarmed Hetzner helper is armed again (never an AWS one); a Hetzner
// Machine that waited past idle_minutes for the laptop is announced.
func TestFollowAcksAndArms(t *testing.T) {
	e, _, _, _ := cloudWatchEnv(t)
	sends := captureSends(t)
	for _, m := range []config.Machine{{Name: "hetzner-1", SSH: "root@10.1.1.1", Cloud: "hetzner", Instance: "102"}, {Name: "homebox", SSH: "me@homebox"}} {
		if err := config.AddMachine(m); err != nil {
			t.Fatal(err)
		}
	}
	hz := saveRemote(t, e, "api-tests", "hetzner-1", Stopped)
	own := saveRemote(t, e, "b", "homebox", Working) // its Machine reports it stopped
	aw := saveRemote(t, e, "c", "aws-1", Stopped)
	cp := commitRef(t, e.root, "refs/sirb/remote-cp", "checkpoint")
	now := time.Now()
	idle := now.Add(-20 * time.Minute)
	var acks, arms, fetched []string
	f := &Follower{
		Poll: func(m config.Machine) (RemoteStatus, error) {
			var id string
			switch m.Name {
			case "hetzner-1":
				id = hz.ID()
			case "homebox":
				id = own.ID()
			default:
				id = aw.ID()
			}
			return RemoteStatus{IdleSince: &idle, Agents: []RemoteAgent{{ID: id, State: Stopped, Checkpoint: cp}}}, nil
		},
		Fetch: func(m config.Machine, r Record) error {
			fetched = append(fetched, r.ID())
			sh(t, r.Root, "git", "update-ref", "refs/sirb/checkpoints/"+r.Name, cp)
			return nil
		},
		Ack: func(m config.Machine, id, c, s string) error {
			acks = append(acks, fmt.Sprintf("%s %s %s %s", m.Name, id, c, s))
			return nil
		},
		Arm: func(m config.Machine) error { arms = append(arms, m.Name); return nil },
	}
	for _, s := range []int{0, 3, 6} {
		if err := f.Follow(e.tm, now.Add(time.Duration(s)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(fetched)
	slices.Sort(acks)
	if want := []string{"ws/api-tests", "ws/b", "ws/c"}; !slices.Equal(fetched, want) {
		t.Fatalf("fetched %q", fetched)
	}
	if want := []string{"aws-1 ws/c " + cp + " -", "hetzner-1 ws/api-tests " + cp + " -"}; !slices.Equal(acks, want) {
		t.Fatalf("acks %q, want %q", acks, want)
	}
	if !slices.Equal(arms, []string{"hetzner-1"}) {
		t.Fatalf("arms %q", arms)
	}
	want := "hetzner-1 waited for your laptop to fetch api-tests; it will delete itself now that it has|"
	if !slices.Equal(*sends, []string{want}) {
		t.Fatalf("sends %q", *sends)
	}
}

// A Hetzner Machine still up past idle_minutes + 5 (its helper didn't delete
// it, e.g. not armed) is deleted once the laptop has every Checkpoint.
func TestHetznerIdleSweep(t *testing.T) {
	e, fp, _, _ := cloudWatchEnv(t)
	m := config.Machine{Name: "hetzner-1", SSH: "root@10.1.1.1", Cloud: "hetzner", Instance: "102"}
	if err := config.AddMachine(m); err != nil {
		t.Fatal(err)
	}
	fp.insts["102"] = cloud.Instance{ID: "102"}
	r := saveRemote(t, e, "a", "hetzner-1", Idle)
	local := commitRef(t, e.root, "refs/sirb/checkpoints/a", "checkpoint")
	now := time.Now()
	idle := now.Add(-21 * time.Minute)
	remoteCP := commitRef(t, e.root, "refs/sirb/other", "newer")
	st := RemoteStatus{IdleSince: &idle, Agents: []RemoteAgent{{ID: r.ID(), State: Idle, Checkpoint: remoteCP}}}
	pollStatus = func(config.Machine) (RemoteStatus, error) { return st, nil }
	writeCache("hetzner-1", machineCache{st, now})
	if err := CloudSweep(now); err != nil {
		t.Fatal(err)
	}
	if len(fp.deleted) != 0 {
		t.Fatal("deleted with unfetched work", fp.deleted)
	}
	// The Checkpoint is here, but not the Result Branch's newer head.
	st.Agents[0].Checkpoint = local
	st.Agents[0].Head = remoteCP
	writeCache("hetzner-1", machineCache{st, now})
	if err := CloudSweep(now); err != nil {
		t.Fatal(err)
	}
	if len(fp.deleted) != 0 {
		t.Fatal("deleted with an unfetched branch head", fp.deleted)
	}
	sh(t, e.root, "git", "update-ref", "refs/heads/sirb/a", remoteCP)
	if err := CloudSweep(now); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fp.deleted, []string{"102"}) || inConfig(t, "hetzner-1") {
		t.Fatal("deleted", fp.deleted)
	}
	if got := reload(t, r); got.State != Stopped {
		t.Fatal(got.State)
	}
}

// An expired provider login, or a List that fails, reaches the user once a
// day per account, with the adapter's own line.
func TestProviderLoginNoticed(t *testing.T) {
	e, fp, _, _ := cloudWatchEnv(t)
	sends := captureSends(t)
	saveRemote(t, e, "a", "aws-1", Working)
	f := &Follower{
		Poll: func(config.Machine) (RemoteStatus, error) { return RemoteStatus{}, errors.New("down") },
		Ask: func(config.Machine) (cloud.State, error) {
			return "", errors.New("aws login expired for profile p: run aws sso login --profile p")
		},
	}
	t0 := time.Now()
	f.Follow(e.tm, t0)
	f.Follow(e.tm, t0.Add(61*time.Second))
	notices := func() []string { // the Agent's own lost notice aside
		return slices.DeleteFunc(slices.Clone(*sends), func(s string) bool { return !strings.HasPrefix(s, "cloud ") })
	}
	want := "cloud aws: aws login expired for profile p: run aws sso login --profile p|sirb cannot watch its Cloud Machines there until this is fixed"
	if !slices.Equal(notices(), []string{want}) {
		t.Fatalf("sends %q", *sends)
	}
	fp.listErr = errors.New("the Hetzner token was refused; check it")
	CloudSweep(t0)
	if n := notices(); len(n) != 2 || !strings.HasPrefix(n[1], "cloud hetzner: the Hetzner token was refused") {
		t.Fatalf("sends %q", *sends)
	}
}
