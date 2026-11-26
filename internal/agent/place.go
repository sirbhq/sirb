package agent

import (
	"time"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/place"
	"github.com/sirbhq/sirb/internal/usage"
)

// laptopStatus reads the laptop's load. Tests replace it.
var laptopStatus = usage.Machine

// pollStatus asks a Machine for its status once, within 5 s. Tests replace it.
var pollStatus = func(m config.Machine) (RemoteStatus, error) { return pollWithin(m, 5*time.Second) }

// candidates is the laptop and the Owned Machines, in order, for Placement.
// An Owned Machine's status is the cache when under 10 s old, else one poll;
// one that doesn't answer is unreachable.
func candidates(g config.Global) (laptop place.Candidate, owned []place.Candidate, err error) {
	recs, err := List()
	if err != nil {
		return
	}
	count := map[string]int{}
	for _, r := range recs {
		if r.State == Stopped || (r.Plain() && !r.Remote()) {
			continue
		}
		count[r.Machine]++
	}
	ls, err := laptopStatus()
	if err != nil {
		return
	}
	laptop = place.Candidate{Name: config.Laptop, Status: ls, Agents: count[config.Laptop], Reachable: true}
	for _, m := range g.Machines {
		c := place.Candidate{Name: m.Name, Agents: count[m.Name], MaxAgents: m.MaxAgents}
		if st, at, ok := MachineStatus(m.Name); ok && time.Since(at) < 10*time.Second {
			c.Status, c.Reachable = st.Machine, true
		} else if st, err := pollStatus(m); err == nil {
			c.Status, c.Reachable = st.Machine, true
		}
		owned = append(owned, c)
	}
	return laptop, owned, nil
}
