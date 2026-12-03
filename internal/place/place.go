// Package place decides where a new Agent starts: the laptop first, then the
// Owned Machines in the order listed.
package place

import (
	"fmt"
	"strings"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/usage"
)

// agentGB is one Agent's memory estimate, added to the Headroom.
const agentGB = 3

// Candidate is a Machine Placement may pick.
type Candidate struct {
	Name      string
	Status    usage.MachineStatus
	Agents    int // not stopped
	MaxAgents int // 0 = no Agent Limit
	Reachable bool
}

// Choose returns the Machine to start on ("laptop" or an Owned Machine's
// name) and a one-line note, empty when the laptop was simply used.
func Choose(g config.Global, laptop Candidate, owned []Candidate) (name, note string) {
	why, busy := "", false
	if busy, why = usage.Full(laptop.Status, g); !busy {
		// Not usage.LocalFull's Headroom (MemoryGB alone): placing needs room
		// for one more Agent.
		if need := g.Headroom.MemoryGB + agentGB; laptop.Status.MemAvailGB < need {
			busy, why = true, fmt.Sprintf("free memory %.1f GB < %.0f GB", laptop.Status.MemAvailGB, need)
		}
	}
	if !busy {
		return config.Laptop, ""
	}
	name, skipped := FirstOwned(g, owned)
	if name != "" {
		return name, fmt.Sprintf("laptop is busy (%s); placed on %s", why, name)
	}
	if len(skipped) == 0 {
		return config.Laptop, fmt.Sprintf("laptop is busy (%s); starting anyway", why)
	}
	return config.Laptop, fmt.Sprintf("no Machine has room (%s); starting on the laptop", strings.Join(skipped, ", "))
}

// FirstOwned is the first of owned with room, or "" and why each was skipped
// ("<name>: <reason>").
func FirstOwned(g config.Global, owned []Candidate) (name string, skipped []string) {
	for _, c := range owned {
		reason := ""
		if !c.Reachable {
			reason = "unreachable"
		} else if c.MaxAgents > 0 && c.Agents >= c.MaxAgents {
			reason = fmt.Sprintf("%d/%d agents", c.Agents, c.MaxAgents)
		} else if full, w := usage.Full(c.Status, g); full {
			reason = w
		}
		if reason == "" {
			return c.Name, nil
		}
		skipped = append(skipped, c.Name+": "+reason)
	}
	return "", skipped
}
