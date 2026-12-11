package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/usage"
)

func TestCandidates(t *testing.T) {
	newEnv(t)
	for _, r := range []Record{
		{Workspace: "w", Name: "a", Machine: "laptop", State: Working},
		{Workspace: "w", Name: "b", Machine: "homebox", State: Working},
		{Workspace: "w", Name: "c", Machine: "homebox", State: Stopped},
		{Workspace: "w", Name: "d", Machine: "cached", State: Idle},
	} {
		if err := Save(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeCache("cached", machineCache{RemoteStatus{Machine: usage.MachineStatus{MemPct: 12}}, time.Now()}); err != nil {
		t.Fatal(err)
	}
	var polled []string
	old := pollStatus
	var mu sync.Mutex
	pollStatus = func(m config.Machine) (RemoteStatus, error) {
		mu.Lock()
		defer mu.Unlock()
		polled = append(polled, m.Name)
		if m.Name == "down" {
			return RemoteStatus{}, errStale
		}
		return RemoteStatus{Machine: usage.MachineStatus{MemPct: 55}}, nil
	}
	t.Cleanup(func() { pollStatus = old })
	g := config.Global{Machines: []config.Machine{{Name: "homebox", MaxAgents: 3}, {Name: "cached"}, {Name: "down"}}}
	owned, err := ownedCandidates(g)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(polled)
	if len(polled) != 2 || polled[0] != "down" || polled[1] != "homebox" {
		t.Fatalf("polled = %v; the fresh cache needs no poll", polled)
	}
	h, c, d := owned[0], owned[1], owned[2]
	if h.Agents != 1 || h.MaxAgents != 3 || !h.Reachable || h.Status.MemPct != 55 ||
		c.Agents != 1 || c.Status.MemPct != 12 || !c.Reachable || d.Reachable {
		t.Fatalf("owned = %+v", owned)
	}
}

func stubPlacement(t *testing.T, laptop usage.MachineStatus, polls *int) {
	t.Helper()
	oldL, oldP := laptopStatus, pollStatus
	laptopStatus = func() (usage.MachineStatus, error) { return laptop, nil }
	pollStatus = func(config.Machine) (RemoteStatus, error) { *polls++; return RemoteStatus{}, errStale }
	t.Cleanup(func() { laptopStatus, pollStatus = oldL, oldP })
}

func TestPlaceNewIdleLaptopPollsNothing(t *testing.T) {
	newEnv(t)
	polls := 0
	stubPlacement(t, usage.MachineStatus{MemPct: 10, MemAvailGB: 32}, &polls)
	g := config.Global{Full: config.Thresholds{Memory: 80, Disk: 80, CPU: 80}, Machines: []config.Machine{{Name: "homebox"}}}
	if p, err := placeNew(g); err != nil || p.On != "laptop" || p.Note != "" || p.Create != "" || polls != 0 {
		t.Fatalf("got %+v %v, polls %d", p, err, polls)
	}
	// A busy laptop does look at the Owned Machines (here unreachable).
	stubPlacement(t, usage.MachineStatus{MemPct: 90, MemAvailGB: 32}, &polls)
	if p, _ := placeNew(g); p.On != "laptop" || polls != 1 {
		t.Fatalf("placement %+v, polls %d", p, polls)
	}
}

// busyCloudEnv is cloudEnv with a busy laptop, a hetzner account and the
// [cloud] table given. Machines named in up answer a status poll.
func busyCloudEnv(t *testing.T, fp *fakeProvider, cloudTable string, up ...string) {
	t.Helper()
	cloudEnv(t, fp)
	os.MkdirAll(filepath.Dir(config.GlobalPath()), 0o755)
	if err := os.WriteFile(config.GlobalPath(), []byte("[full]\nmemory = 80\ndisk = 80\ncpu = 80\n"+cloudTable), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddCloud(hetznerAcct); err != nil {
		t.Fatal(err)
	}
	oldL, oldP := laptopStatus, pollStatus
	laptopStatus = func() (usage.MachineStatus, error) { return usage.MachineStatus{MemPct: 95, MemAvailGB: 32}, nil }
	pollStatus = func(m config.Machine) (RemoteStatus, error) {
		if slices.Contains(up, m.Name) {
			return RemoteStatus{Machine: usage.MachineStatus{MemPct: 10, MemAvailGB: 32}}, nil
		}
		return RemoteStatus{}, errStale
	}
	t.Cleanup(func() { laptopStatus, pollStatus = oldL, oldP })
}

// placeAndSettle is the Placement part of Start.
func placeAndSettle(t *testing.T, consent func(config.Cloud, float64) bool, notes *[]string) (string, error) {
	t.Helper()
	g, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	p, err := placeNew(g)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	note := func(s string) { mu.Lock(); *notes = append(*notes, s); mu.Unlock() }
	return settle(context.Background(), StartOpts{Consent: consent}, g, p, note)
}

func TestNewWithinLimitNoPrompt(t *testing.T) {
	fp := newFakeProvider()
	busyCloudEnv(t, fp, "[cloud]\ndaily_limit_usd = 2\n")
	var notes []string
	on, err := placeAndSettle(t, func(config.Cloud, float64) bool { t.Error("asked within the daily limit"); return false }, &notes)
	if err != nil || on != "hetzner-1" || len(fp.created) != 1 {
		t.Fatalf("on %q, err %v, created %d, notes %q", on, err, len(fp.created), notes)
	}
	if want := "created hetzner-1 (within your daily limit: $0.00 of $2.00 spent today)"; notes[len(notes)-1] != want {
		t.Fatalf("notes %q", notes)
	}
}

func TestNewAsksBeforeCreate(t *testing.T) {
	fp := newFakeProvider()
	busyCloudEnv(t, fp, "[cloud]\ndaily_limit_usd = 0.005\n") // one hour would pass it
	var asked []string
	var notes []string
	_, err := placeAndSettle(t, func(a config.Cloud, price float64) bool {
		asked = append(asked, fmt.Sprintf("%s %.4f", a.Name, price))
		return false
	}, &notes)
	if err == nil || len(fp.created) != 0 || len(asked) != 1 || asked[0] != "hetzner 0.0083" {
		t.Fatalf("err %v, created %d, asked %q", err, len(fp.created), asked)
	}
	// A yes creates.
	if on, err := placeAndSettle(t, func(config.Cloud, float64) bool { return true }, &notes); err != nil || on != "hetzner-1" || len(fp.created) != 1 {
		t.Fatalf("on %q, err %v, created %d", on, err, len(fp.created))
	}
}

func TestNoTerminalNoSpend(t *testing.T) {
	for name, table := range map[string]string{
		"no limit":     "",
		"over limit":   "[cloud]\ndaily_limit_usd = 0.005\n",
		"ledger error": "[cloud]\ndaily_limit_usd = 2\n",
	} {
		t.Run(name, func(t *testing.T) {
			fp := newFakeProvider()
			busyCloudEnv(t, fp, table)
			if name == "ledger error" {
				os.MkdirAll(filepath.Join(config.Home(), "spend.jsonl"), 0o755) // unreadable: fail safe
			}
			var notes []string
			_, err := placeAndSettle(t, nil, &notes)
			if err == nil || err.Error() != "no Machine has room; a Cloud Machine needs your yes (run sirb new in a terminal) or a [cloud] daily_limit_usd" || len(fp.created) != 0 {
				t.Fatalf("err %v, created %d", err, len(fp.created))
			}
		})
	}
}

// Two `sirb new` at once, through the real flock: one Create, and the second
// reuses the first's Machine (no Agent Limit) after taking the lock.
func TestConcurrentCreateOnce(t *testing.T) {
	fp := newFakeProvider()
	fp.delay = 300 * time.Millisecond
	busyCloudEnv(t, fp, "[cloud]\ndaily_limit_usd = 2\n", "hetzner-1")
	var wg sync.WaitGroup
	ons := make([]string, 2)
	errs := make([]error, 2)
	notes := make([][]string, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ons[i], errs[i] = placeAndSettle(t, nil, &notes[i])
		}()
	}
	wg.Wait()
	for i := range 2 {
		if errs[i] != nil || ons[i] != "hetzner-1" {
			t.Fatalf("placement %d: %q %v %q", i, ons[i], errs[i], notes[i])
		}
	}
	if len(fp.created) != 1 {
		t.Fatalf("created %d", len(fp.created))
	}
	g, _ := config.LoadGlobal()
	if m, ok := config.FindMachine(g, "hetzner-1"); !ok || m.MaxAgents != 0 || len(g.Machines) != 1 {
		t.Fatalf("machines %+v", g.Machines)
	}
}

// addCloudMachine adds a Cloud Machine of the hetzner account at ip, with a
// trusted host key.
func addCloudMachine(t *testing.T, name, id, ip string) config.Machine {
	t.Helper()
	m := config.Machine{Name: name, SSH: "root@" + ip, Cloud: "hetzner", Instance: id, PriceUSD: 0.0416}
	if err := config.AddMachine(m); err != nil {
		t.Fatal(err)
	}
	if err := cloud.TrustHost(name, ip, "ssh-ed25519 AAAAhostkey"); err != nil {
		t.Fatal(err)
	}
	return m
}

// A stopped Cloud Machine is found with one provider Get, started (no
// question asked: the user already owns it) and its new IP saved.
func TestPlaceStartsStoppedCloud(t *testing.T) {
	fp := newFakeProvider()
	busyCloudEnv(t, fp, "")
	addCloudMachine(t, "hetzner-1", "7", "10.0.0.9")
	addCloudMachine(t, "hetzner-2", "8", "10.0.0.8") // running but unreachable: skipped
	addCloudMachine(t, "hetzner-3", "9", "10.0.0.7") // gone: skipped
	fp.stopped["7"] = cloud.Stopped
	fp.insts["8"] = cloud.Instance{ID: "8"}
	var notes []string
	on, err := placeAndSettle(t, func(config.Cloud, float64) bool { t.Error("asked to start an owned Machine"); return false }, &notes)
	if err != nil || on != "hetzner-1" || len(fp.started) != 1 || fp.started[0] != "7" || len(fp.created) != 0 {
		t.Fatalf("on %q, err %v, started %v, notes %q", on, err, fp.started, notes)
	}
	if fp.gets["8"] != 1 || fp.gets["9"] != 1 {
		t.Fatalf("gets %v", fp.gets)
	}
	g, _ := config.LoadGlobal()
	if m, _ := config.FindMachine(g, "hetzner-1"); m.SSH != "root@127.0.0.1" {
		t.Fatalf("ssh %q", m.SSH)
	}
	if pub, _ := cloud.HostPub("hetzner-1"); pub != "ssh-ed25519 AAAAhostkey" {
		t.Fatalf("host key %q", pub)
	}
	b, _ := os.ReadFile(filepath.Join(config.Home(), "ssh", "known_hosts"))
	if !strings.Contains(string(b), "127.0.0.1 ssh-ed25519 AAAAhostkey sirb:hetzner-1") || strings.Contains(string(b), "10.0.0.9") {
		t.Fatalf("known_hosts:\n%s", b)
	}
	if l := ledger(t); len(l) != 1 || !strings.Contains(l[0], `"machine":"hetzner-1","state":"running","price_usd":0.0416`) {
		t.Fatalf("ledger %q", l)
	}
	if !slices.Contains(notes, "starting hetzner-1…") {
		t.Fatalf("notes %q", notes)
	}
}

// --on <account>: reuse that account's Machine with room, else create (with
// the same consent rule).
func TestOnAccount(t *testing.T) {
	fp := newFakeProvider()
	busyCloudEnv(t, fp, "", "hetzner-1")
	g, _ := config.LoadGlobal()
	note := func(string) {}
	if _, err := onAccount(context.Background(), StartOpts{}, g, "hetzner", note); err == nil || len(fp.created) != 0 {
		t.Fatalf("created without a yes: %v", err)
	}
	on, err := onAccount(context.Background(), StartOpts{Consent: func(config.Cloud, float64) bool { return true }}, g, "hetzner", note)
	if err != nil || on != "hetzner-1" || len(fp.created) != 1 {
		t.Fatalf("on %q, err %v", on, err)
	}
	g, _ = config.LoadGlobal()
	if on, err := onAccount(context.Background(), StartOpts{}, g, "hetzner", note); err != nil || on != "hetzner-1" || len(fp.created) != 1 {
		t.Fatalf("reuse: on %q, err %v, created %d", on, err, len(fp.created))
	}
}

// Two `sirb new` without a terminal and a limit of exactly one hour: the
// second can't reuse hetzner-1 (it doesn't answer) and the limit, checked
// again under the lock, no longer holds: one Create and one errNoConsent.
func TestConcurrentLimitRecheckedUnderLock(t *testing.T) {
	fp := newFakeProvider()
	fp.delay = 300 * time.Millisecond
	busyCloudEnv(t, fp, "[cloud]\ndaily_limit_usd = 0.0083\n") // hetzner-1 never answers a poll
	var wg sync.WaitGroup
	ons := make([]string, 2)
	errs := make([]error, 2)
	notes := make([][]string, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ons[i], errs[i] = placeAndSettle(t, nil, &notes[i])
		}()
	}
	wg.Wait()
	ok, refused := 0, 0
	for i := range 2 {
		switch {
		case errs[i] == nil && ons[i] == "hetzner-1":
			ok++
		case errors.Is(errs[i], errNoConsent):
			refused++
		default:
			t.Fatalf("placement %d: %q %v %q", i, ons[i], errs[i], notes[i])
		}
	}
	if ok != 1 || refused != 1 || len(fp.created) != 1 {
		t.Fatalf("ok %d, refused %d, created %d", ok, refused, len(fp.created))
	}
}
