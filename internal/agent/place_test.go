package agent

import (
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/usage"
)

func TestCandidates(t *testing.T) {
	e := newEnv(t)
	_ = e
	for _, r := range []Record{
		{Workspace: "w", Name: "a", Machine: "laptop", State: Working},
		{Workspace: "w", Name: "b", Machine: "homebox", State: Working},
		{Workspace: "w", Name: "c", Machine: "homebox", State: Stopped},
		{Workspace: "w", Name: "d", Machine: "cached", State: Idle},
		{Workspace: "w", Name: "t", Machine: "laptop", CLI: Shell, State: Idle}, // plain tab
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
	pollStatus = func(m config.Machine) (RemoteStatus, error) {
		polled = append(polled, m.Name)
		if m.Name == "down" {
			return RemoteStatus{}, errStale
		}
		return RemoteStatus{Machine: usage.MachineStatus{MemPct: 55}}, nil
	}
	t.Cleanup(func() { pollStatus = old })
	g := config.Global{Machines: []config.Machine{{Name: "homebox", MaxAgents: 3}, {Name: "cached"}, {Name: "down"}}}
	laptop, owned, err := candidates(g)
	if err != nil {
		t.Fatal(err)
	}
	if laptop.Agents != 1 {
		t.Fatalf("laptop agents = %d, want 1", laptop.Agents)
	}
	if len(polled) != 2 || polled[0] != "homebox" || polled[1] != "down" {
		t.Fatalf("polled = %v; the fresh cache needs no poll", polled)
	}
	h, c, d := owned[0], owned[1], owned[2]
	if h.Agents != 1 || h.MaxAgents != 3 || !h.Reachable || h.Status.MemPct != 55 ||
		c.Agents != 1 || c.Status.MemPct != 12 || !c.Reachable || d.Reachable {
		t.Fatalf("owned = %+v", owned)
	}
}
