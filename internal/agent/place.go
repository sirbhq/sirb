package agent

import (
	"sync"
	"time"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/place"
	"github.com/sirbhq/sirb/internal/usage"
)

// laptopStatus reads the laptop's load. Tests replace it.
var laptopStatus = usage.Machine

// pollStatus asks a Machine for its status once, within 5 s. Tests replace it.
var pollStatus = func(m config.Machine) (RemoteStatus, error) { return pollWithin(m, 5*time.Second) }

// placeNew picks the Machine for a new Agent. The laptop is measured first;
// only when Placement would skip it are the Owned Machines looked at (and
// polled, in parallel, so the worst case is one 5 s timeout).
func placeNew(g config.Global) (name, note string, err error) {
	laptop, err := laptopCandidate()
	if err != nil {
		return config.Laptop, "", err
	}
	// With no Owned Machine Choose notes only when the laptop is skipped.
	if name, note = place.Choose(g, laptop, nil); note == "" {
		return name, "", nil
	}
	owned, err := ownedCandidates(g)
	if err != nil {
		return config.Laptop, "", err
	}
	name, note = place.Choose(g, laptop, owned)
	return name, note, nil
}

func laptopCandidate() (place.Candidate, error) {
	ls, err := laptopStatus()
	return place.Candidate{Name: config.Laptop, Status: ls, Reachable: true}, err
}

// ownedCandidates are the Owned Machines, in order. A status is the cache
// when under 10 s old, else one poll; a Machine that doesn't answer is
// unreachable. Agents counts the local records not stopped.
func ownedCandidates(g config.Global) ([]place.Candidate, error) {
	recs, err := List()
	if err != nil {
		return nil, err
	}
	count := map[string]int{}
	for _, r := range recs {
		if r.State != Stopped {
			count[r.Machine]++
		}
	}
	owned := make([]place.Candidate, len(g.Machines))
	var wg sync.WaitGroup
	for i, m := range g.Machines {
		owned[i] = place.Candidate{Name: m.Name, Agents: count[m.Name], MaxAgents: m.MaxAgents}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if st, at, ok := MachineStatus(m.Name); ok && time.Since(at) < 10*time.Second {
				owned[i].Status, owned[i].Reachable = st.Machine, true
			} else if st, err := pollStatus(m); err == nil {
				owned[i].Status, owned[i].Reachable = st.Machine, true
			}
		}()
	}
	wg.Wait()
	return owned, nil
}
