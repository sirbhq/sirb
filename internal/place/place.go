// Package place decides where a new Agent starts: the laptop first, then the
// Owned Machines in the order listed, then an existing Cloud Machine, then a
// new Cloud Machine.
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
	Cloud     string // a Cloud Machine's cloud account
	// Stopped is a Cloud Machine the provider reports stopped: it has room
	// unless it is at its Agent Limit.
	Stopped bool
}

// Choose returns the Machine to start on ("laptop" or a Machine's name) and
// a one-line note, empty when the laptop was simply used. When nothing has
// room and a cloud account exists, name is "" and create is the account to
// create a Cloud Machine in.
func Choose(g config.Global, laptop Candidate, owned, clouds []Candidate) (name, note, create string) {
	why, busy := "", false
	if busy, why = usage.Full(laptop.Status, g); !busy {
		// Not usage.LocalFull's Headroom (MemoryGB alone): placing needs room
		// for one more Agent.
		if need := g.Headroom.MemoryGB + agentGB; laptop.Status.MemAvailGB < need {
			busy, why = true, fmt.Sprintf("free memory %.1f GB < %.0f GB", laptop.Status.MemAvailGB, need)
		}
	}
	if !busy {
		return config.Laptop, "", ""
	}
	name, skipped := FirstOwned(g, owned)
	if name == "" {
		var more []string
		name, more = FirstCloud(g, clouds)
		skipped = append(skipped, more...)
	}
	if name != "" {
		return name, fmt.Sprintf("laptop is busy (%s); placed on %s", why, name), ""
	}
	note = fmt.Sprintf("laptop is busy (%s)", why)
	if len(skipped) > 0 {
		note = fmt.Sprintf("no Machine has room (%s)", strings.Join(skipped, ", "))
	}
	if len(g.Clouds) > 0 {
		// ponytail: step 4 creates in the first [[clouds]] account in config order; `sirb new --on <account>` picks another.
		return "", note, g.Clouds[0].Name
	}
	if len(skipped) == 0 {
		return config.Laptop, note + "; starting anyway", ""
	}
	return config.Laptop, note + "; starting on the laptop", ""
}

// FirstOwned is the first of owned with room, or "" and why each was skipped
// ("<name>: <reason>").
func FirstOwned(g config.Global, owned []Candidate) (name string, skipped []string) {
	for _, c := range owned {
		reason := noRoom(g, c)
		if reason == "" {
			return c.Name, nil
		}
		skipped = append(skipped, c.Name+": "+reason)
	}
	return "", skipped
}

// FirstCloud is Placement step 3: the first running Cloud Machine with room,
// else the first stopped one not at its Agent Limit, or "" and why each was
// skipped.
func FirstCloud(g config.Global, clouds []Candidate) (name string, skipped []string) {
	for _, c := range clouds {
		if !c.Stopped && noRoom(g, c) == "" {
			return c.Name, nil
		}
	}
	for _, c := range clouds {
		if c.Stopped && !atLimit(c) {
			return c.Name, nil
		}
	}
	for _, c := range clouds {
		skipped = append(skipped, c.Name+": "+noRoom(g, c))
	}
	return "", skipped
}

func atLimit(c Candidate) bool { return c.MaxAgents > 0 && c.Agents >= c.MaxAgents }

// noRoom is why c can't take an Agent, or "".
func noRoom(g config.Global, c Candidate) string {
	switch {
	case !c.Reachable && !c.Stopped:
		return "unreachable"
	case atLimit(c):
		return fmt.Sprintf("%d/%d agents", c.Agents, c.MaxAgents)
	case c.Stopped:
		return ""
	}
	if full, w := usage.Full(c.Status, g); full {
		return w
	}
	return ""
}
