package agent

import (
	"sort"
	"sync"
	"testing"
	"time"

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
	if on, note, err := placeNew(g); err != nil || on != "laptop" || note != "" || polls != 0 {
		t.Fatalf("got %q %q %v, polls %d", on, note, err, polls)
	}
	// A busy laptop does look at the Owned Machines (here unreachable).
	stubPlacement(t, usage.MachineStatus{MemPct: 90, MemAvailGB: 32}, &polls)
	if on, _, _ := placeNew(g); on != "laptop" || polls != 1 {
		t.Fatalf("on %q, polls %d", on, polls)
	}
}
