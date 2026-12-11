package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/testenv"
)

// fakeProvider is an in-memory cloud: instances run at once on 127.0.0.1
// (the fake ssh ignores the address).
type fakeProvider struct {
	mu      sync.Mutex
	n       int
	insts   map[string]cloud.Instance
	created []cloud.CreateReq
	deleted []string
	gone    int                    // Get reports gone this many times first (AWS eventual consistency)
	delay   time.Duration          // Create takes this long
	stopped map[string]cloud.State // instances reported stopped/stopping/gone until Start
	gets    map[string]int         // Get calls per instance
	started []string
	listed  []cloud.Instance // what List returns
	events  []string         // "start <id>", "delete <id>" and what tests add, in order
	// createErr: Create registers the instance (listed), then fails (a timeout).
	createErr error
	listErr   error // List fails with this
}

// event appends to f.events.
func (f *fakeProvider) event(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, s)
}

func newFakeProvider() *fakeProvider {
	return &fakeProvider{insts: map[string]cloud.Instance{}, stopped: map[string]cloud.State{}, gets: map[string]int{}}
}

func (f *fakeProvider) Create(ctx context.Context, r cloud.CreateReq) (cloud.Instance, error) {
	time.Sleep(f.delay)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	in := cloud.Instance{ID: fmt.Sprint(100 + f.n), Name: r.Name, State: cloud.Starting, PriceUSD: 0.0083, Label: r.Name}
	f.insts[in.ID] = in
	f.created = append(f.created, r)
	if f.createErr != nil {
		f.listed = append(f.listed, in)
		return cloud.Instance{}, f.createErr
	}
	return in, nil
}

func (f *fakeProvider) Get(ctx context.Context, id string) (cloud.Instance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets[id]++
	if st, ok := f.stopped[id]; ok {
		return cloud.Instance{ID: id, State: st}, nil
	}
	in, ok := f.insts[id]
	if !ok {
		return cloud.Instance{ID: id, State: cloud.Gone}, nil
	}
	if f.gone > 0 {
		f.gone--
		return cloud.Instance{ID: id, State: cloud.Gone}, nil
	}
	in.State, in.IP = cloud.Running, "127.0.0.1"
	return in, nil
}

func (f *fakeProvider) Start(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped[id] != cloud.Stopped {
		return fmt.Errorf("instance %s is not stopped", id)
	}
	delete(f.stopped, id)
	f.insts[id] = cloud.Instance{ID: id, PriceUSD: 0.0416}
	f.started = append(f.started, id)
	f.events = append(f.events, "start "+id)
	return nil
}

func (f *fakeProvider) Delete(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, id)
	f.events = append(f.events, "delete "+id)
	delete(f.insts, id)
	return nil
}

func (f *fakeProvider) List(ctx context.Context) ([]cloud.Instance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listed, f.listErr
}
func (f *fakeProvider) Price(ctx context.Context) (float64, error) { return 0.0083, nil }
func (f *fakeProvider) Stops() bool                                { return false }

// hetznerTestToken is the fake Hetzner token CreateCloud arms the helper with.
const hetznerTestToken = "hz-test-token-5f3a9c"

var hetznerAcct = config.Cloud{Name: "hetzner", Provider: "hetzner", Region: "nbg1", Type: "cx22"}

// cloudEnv isolates sirb's home and config, swaps in fp and shortens waits.
// It returns the fake remote home.
func cloudEnv(t *testing.T, fp *fakeProvider) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("SIRB_HOME", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("HOME", filepath.Join(tmp, "user"))
	remoteHome := testenv.FakeSSH(t)
	oldFor, oldPoll, oldSSH, oldGrace, oldHelper, oldInstall, oldToken := providerFor, cloudPoll, cloudSSHWait, cloudGoneGrace, helperPath, cliInstall, cloudToken
	providerFor = func(config.Cloud) (cloud.Provider, error) { return fp, nil }
	cloudToken = func(string) (string, error) { return hetznerTestToken, nil } // never the keychain
	cloudPoll, cloudSSHWait, cloudGoneGrace = 10*time.Millisecond, 20*time.Second, 2*time.Second
	helperPath = sirbBin
	cliInstall = func(adapter.Adapter) string { return "true" }
	t.Cleanup(func() {
		providerFor, cloudPoll, cloudSSHWait, cloudGoneGrace, helperPath, cliInstall, cloudToken = oldFor, oldPoll, oldSSH, oldGrace, oldHelper, oldInstall, oldToken
	})
	return remoteHome
}

func TestCreateCloudAddsMachine(t *testing.T) {
	fp := newFakeProvider()
	fp.gone = 2 // AWS: NotFound right after Create
	remoteHome := cloudEnv(t, fp)
	var notes []string
	m, err := CreateCloud(context.Background(), hetznerAcct, func(s string) { notes = append(notes, s) })
	if err != nil {
		t.Fatal(err, notes)
	}
	if m.Name != "hetzner-1" || m.SSH != "root@127.0.0.1" || m.Cloud != "hetzner" || m.Instance != "101" || m.PriceUSD != 0.0083 || m.MaxAgents != 0 {
		t.Fatalf("machine %+v", m)
	}
	g, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	got, ok := config.FindMachine(g, "hetzner-1")
	if !ok || got != m {
		t.Fatalf("config %+v", g.Machines)
	}
	if _, err := os.Stat(filepath.Join(remoteHome, ".sirb/bin/sirb")); err != nil {
		t.Fatal("helper not installed:", err)
	}
	if pub, ok := cloud.HostPub("hetzner-1"); !ok || !strings.HasPrefix(pub, "ssh-ed25519 ") {
		t.Fatalf("host not trusted: %q", pub)
	}
	r := fp.created[0]
	if r.Name != "hetzner-1" || !strings.HasPrefix(r.PubKey, "ssh-ed25519 ") || !strings.Contains(r.UserData, "ed25519_private") {
		t.Fatalf("create request %+v", r)
	}
	if want := "creating hetzner-1 (cx22, nbg1, $0.0083/h)…"; len(notes) == 0 || notes[0] != want {
		t.Fatalf("notes %q", notes)
	}
	for _, w := range []string{"waiting for ssh…", "installing the Machine Helper…"} {
		if !strings.Contains(strings.Join(notes, "\n"), w) {
			t.Fatalf("notes %q lack %q", notes, w)
		}
	}
	if len(fp.deleted) != 0 {
		t.Fatal("deleted", fp.deleted)
	}
	// Idle handling: cloud.json marks the Cloud Machine, and its watch was
	// armed with the token without it reaching the remote disk.
	info := filepath.Join(remoteHome, ".sirb/cloud.json")
	b, err := os.ReadFile(info)
	if want := `{"machine":"hetzner-1","provider":"hetzner","instance":"101","idle_minutes":15,"blocked_hours":2}`; err != nil || string(b) != want {
		t.Fatalf("cloud.json %q (%v), want %q", b, err, want)
	}
	if fi, _ := os.Stat(info); fi.Mode().Perm() != 0o600 {
		t.Fatalf("cloud.json mode %v", fi.Mode())
	}
	var st RemoteStatus
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && !st.Armed; time.Sleep(200 * time.Millisecond) {
		st, err = pollWithin(m, 30*time.Second) // the watch publishes it within a second
	}
	if err != nil || !st.Armed {
		t.Fatalf("helper status: armed %v, %v", st.Armed, err)
	}
	out, err := exec.Command("grep", "-rl", "-D", "skip", hetznerTestToken, remoteHome).CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 { // 1: no match
		t.Fatalf("token on the remote disk (grep: %v):\n%s", err, out)
	}
	if l := ledger(t); len(l) != 1 || !strings.Contains(l[0], `"machine":"hetzner-1","state":"running","price_usd":0.0083`) {
		t.Fatalf("ledger %q", l)
	}
}

func TestCreateFailureDeletesInstance(t *testing.T) {
	fp := newFakeProvider()
	cloudEnv(t, fp)
	cloudSSHWait = time.Second
	s := filepath.Join(t.TempDir(), "ssh")
	os.WriteFile(s, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755)
	t.Setenv("SIRB_SSH", s)
	start := time.Now()
	_, err := CreateCloud(context.Background(), hetznerAcct, func(string) {})
	if err == nil || !strings.HasPrefix(err.Error(), "creating hetzner-1 failed (") || !strings.HasSuffix(err.Error(), "); the server was deleted") || strings.Contains(err.Error(), "\n") {
		t.Fatal(err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("ssh wait not bounded", time.Since(start))
	}
	if len(fp.deleted) != 1 || fp.deleted[0] != "101" {
		t.Fatal("deleted", fp.deleted)
	}
	g, _ := config.LoadGlobal()
	if len(g.Machines) != 0 {
		t.Fatalf("config changed %+v", g.Machines)
	}
	if _, ok := cloud.HostPub("hetzner-1"); ok {
		t.Fatal("known_hosts line left")
	}
	l := ledger(t)
	if len(l) != 2 || !strings.Contains(l[0], `"state":"running"`) || !strings.Contains(l[1], `"state":"gone"`) {
		t.Fatalf("ledger %q", l)
	}
}

// ledger is the lines of the spend ledger.
func ledger(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(config.Home(), "spend.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// An instance that never comes back from gone fails after the grace window.
func TestCreateGoneAfterGraceFails(t *testing.T) {
	fp := newFakeProvider()
	fp.gone = 1 << 30
	cloudEnv(t, fp)
	cloudGoneGrace = 50 * time.Millisecond
	_, err := CreateCloud(context.Background(), hetznerAcct, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "creating hetzner-1 failed") || len(fp.deleted) != 1 {
		t.Fatal(err, fp.deleted)
	}
}

// A cancelled context still deletes what was created.
func TestCreateCancelledStillDeletes(t *testing.T) {
	fp := newFakeProvider()
	fp.gone = 1 << 30
	cloudEnv(t, fp)
	cloudGoneGrace = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := CreateCloud(ctx, hetznerAcct, func(string) {})
	if err == nil || !strings.HasSuffix(err.Error(), "the server was deleted") || len(fp.deleted) != 1 {
		t.Fatal(err, fp.deleted)
	}
}

func TestCreateNamesDontCollide(t *testing.T) {
	fp := newFakeProvider()
	cloudEnv(t, fp)
	var wg sync.WaitGroup
	names := make([]string, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, err := CreateCloud(context.Background(), hetznerAcct, func(string) {})
			names[i], errs[i] = m.Name, err
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(names)
	if names[0] != "hetzner-1" || names[1] != "hetzner-2" {
		t.Fatal(names)
	}
	g, _ := config.LoadGlobal()
	if len(g.Machines) != 2 {
		t.Fatalf("config %+v", g.Machines)
	}
}

// A Hetzner Machine that could never delete itself is not kept.
func TestCreateFailsWhenArmFails(t *testing.T) {
	fp := newFakeProvider()
	cloudEnv(t, fp)
	cloudToken = func(string) (string, error) { return "", fmt.Errorf("no token") }
	_, err := CreateCloud(context.Background(), hetznerAcct, func(string) {})
	if err == nil || !strings.HasSuffix(err.Error(), "the server was deleted") || len(fp.deleted) != 1 {
		t.Fatal(err, fp.deleted)
	}
}

// A Create that fails after the provider accepted it (a timeout) leaves no
// instance: any labelled with the new name is deleted.
func TestCreateErrorDeletesAcceptedInstance(t *testing.T) {
	fp := newFakeProvider()
	fp.createErr = fmt.Errorf("gcloud timed out after 1m0s")
	cloudEnv(t, fp)
	fp.listed = []cloud.Instance{{ID: "7", Label: "hetzner-9"}} // someone else's: kept
	_, err := CreateCloud(context.Background(), hetznerAcct, func(string) {})
	if err == nil || err.Error() != "creating hetzner-1 failed (gcloud timed out after 1m0s); the server was deleted" {
		t.Fatal(err)
	}
	if !slices.Equal(fp.deleted, []string{"101"}) {
		t.Fatal("deleted", fp.deleted)
	}
	if l := ledger(t); len(l) != 1 || !strings.Contains(l[0], `"machine":"hetzner-1","state":"gone"`) {
		t.Fatalf("ledger %q", l)
	}
	g, _ := config.LoadGlobal()
	if len(g.Machines) != 0 {
		t.Fatalf("config %+v", g.Machines)
	}
}

// An instance labelled hetzner-1 that sirb does not track (an orphan, another
// laptop's) is never reaped: its name is skipped, and a failed Create
// deletes only what that Create made.
func TestCreateSkipsAndKeepsListedInstance(t *testing.T) {
	fp := newFakeProvider()
	cloudEnv(t, fp)
	fp.listed = []cloud.Instance{{ID: "7", Name: "hetzner-1", Label: "hetzner-1", State: cloud.Running}}
	fp.createErr = fmt.Errorf("Hetzner: server name is already used")
	_, err := CreateCloud(context.Background(), hetznerAcct, func(string) {})
	if err == nil || !strings.HasPrefix(err.Error(), "creating hetzner-2 failed") {
		t.Fatal(err)
	}
	if !slices.Equal(fp.deleted, []string{"101"}) {
		t.Fatal("deleted", fp.deleted)
	}
	// Even under its very name, an instance listed before Create stays.
	reapFailedCreate(fp, "hetzner-1", 0, fp.listed[:1], fmt.Errorf("x"))
	if !slices.Equal(fp.deleted, []string{"101"}) {
		t.Fatal("reaped a listed instance", fp.deleted)
	}
	// A List that fails before Create: nothing is created.
	fp.listErr = fmt.Errorf("Hetzner: unavailable")
	if _, err := CreateCloud(context.Background(), hetznerAcct, func(string) {}); err == nil || len(fp.created) != 1 {
		t.Fatal(err, len(fp.created))
	}
}

// Interrupted after setup (Ctrl-C while arming): not added, deleted.
func TestCreateCancelledLateNotKept(t *testing.T) {
	fp := newFakeProvider()
	cloudEnv(t, fp)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := CreateCloud(ctx, hetznerAcct, func(s string) {
		if s == "arming idle stop…" {
			cancel()
		}
	})
	if err == nil || !strings.HasSuffix(err.Error(), "the server was deleted") || len(fp.deleted) != 1 {
		t.Fatal(err, fp.deleted)
	}
	if g, _ := config.LoadGlobal(); len(g.Machines) != 0 {
		t.Fatalf("config %+v", g.Machines)
	}
}

// sirb new's context reaches the create, by --on <account> and by
// Placement: Ctrl-C deletes the half-made Machine.
func TestStartCtxCancelsCreate(t *testing.T) {
	for _, on := range []string{"hetzner", ""} {
		t.Run("on="+on, func(t *testing.T) { startCtxCancelsCreate(t, on) })
	}
}

func startCtxCancelsCreate(t *testing.T, on string) {
	fp := newFakeProvider()
	if on == "" {
		busyCloudEnv(t, fp, "") // Placement's step 4
	} else {
		cloudEnv(t, fp)
		if err := config.AddCloud(hetznerAcct); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	for _, c := range [][]string{{"git", "init", "-q", "-b", "main"}, {"git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command(c[0], c[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := Start(StartOpts{Dir: dir, CLI: "claude", Task: "x", On: on, Ctx: ctx,
		Consent: func(config.Cloud, float64) bool { return true },
		Note: func(s string) {
			if s == "arming idle stop…" {
				cancel()
			}
		}})
	if err == nil || !strings.HasSuffix(err.Error(), "the server was deleted") || len(fp.deleted) != 1 {
		t.Fatal(err, fp.deleted)
	}
}

// The Machine waits for cloud-init; exit 2 (degraded) is fine, a failure
// deletes the half-made Machine.
func TestCreateWaitsForCloudInit(t *testing.T) {
	fp := newFakeProvider()
	cloudEnv(t, fp)
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ci := filepath.Join(bin, "cloud-init")
	os.WriteFile(ci, []byte("#!/bin/sh\n[ \"$*\" = \"status --wait\" ] || exit 9\nexit 2\n"), 0o755)
	if _, err := CreateCloud(context.Background(), hetznerAcct, func(string) {}); err != nil {
		t.Fatal("degraded cloud-init failed the create:", err)
	}
	os.WriteFile(ci, []byte("#!/bin/sh\nexit 1\n"), 0o755)
	_, err := CreateCloud(context.Background(), hetznerAcct, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "cloud-init did not finish") || !strings.HasSuffix(err.Error(), "the server was deleted") {
		t.Fatal(err)
	}
	if !slices.Equal(fp.deleted, []string{"102"}) {
		t.Fatal("deleted", fp.deleted)
	}
}

// A Machine keeps the region it was created in: editing the account later
// does not make it read as gone.
func TestMachineKeepsRegion(t *testing.T) {
	fp := newFakeProvider()
	cloudEnv(t, fp)
	var seen []config.Cloud
	providerFor = func(c config.Cloud) (cloud.Provider, error) { seen = append(seen, c); return fp, nil }
	acct := config.Cloud{Name: "gcp", Provider: "gcp", Project: "p", Zone: "us-central1-a"}
	if err := config.AddCloud(acct); err != nil {
		t.Fatal(err)
	}
	m, err := CreateCloud(context.Background(), acct, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	g, _ := config.LoadGlobal()
	if got, _ := config.FindMachine(g, m.Name); got.Region != "us-central1-a" {
		t.Fatalf("machine %+v", got)
	}
	g.Clouds[0].Zone = "europe-west1-b" // the user edits the account
	seen = nil
	if _, err := cloudGet(context.Background(), g, m); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].Zone != "us-central1-a" {
		t.Fatalf("provider built for %+v", seen)
	}
}
