package place

import (
	"testing"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/usage"
)

func st(mem, avail float64) usage.MachineStatus {
	return usage.MachineStatus{MemPct: mem, DiskPct: 10, CPUPct: 10, MemAvailGB: avail}
}

func cand(name string, s usage.MachineStatus, agents, max int) Candidate {
	return Candidate{Name: name, Status: s, Agents: agents, MaxAgents: max, Reachable: true}
}

func TestChoose(t *testing.T) {
	g := config.Global{Full: config.Thresholds{Memory: 80, Disk: 80, CPU: 80}, Headroom: config.HeadroomCfg{MemoryGB: 4}}
	idle := st(40, 16)
	down := cand("a", idle, 0, 0)
	down.Reachable = false
	cases := []struct {
		name   string
		laptop Candidate
		owned  []Candidate
		want   string
		note   string
	}{
		{"idle laptop", cand("laptop", idle, 0, 0), []Candidate{cand("a", idle, 0, 0)}, "laptop", ""},
		{"busy laptop", cand("laptop", st(84, 16), 0, 0), []Candidate{cand("homebox", idle, 0, 3)}, "homebox",
			"laptop is busy (memory 84% ≥ 80%); placed on homebox"},
		{"headroom", cand("laptop", st(40, 6), 0, 0), []Candidate{cand("homebox", idle, 0, 3)}, "homebox",
			"laptop is busy (free memory 6.0 GB < 7 GB); placed on homebox"},
		{"headroom edge", cand("laptop", st(40, 7), 0, 0), nil, "laptop", ""},
		{"at limit", cand("laptop", st(84, 16), 0, 0), []Candidate{cand("a", idle, 3, 3), cand("b", idle, 1, 3)}, "b",
			"laptop is busy (memory 84% ≥ 80%); placed on b"},
		{"owned full", cand("laptop", st(84, 16), 0, 0), []Candidate{cand("a", st(90, 16), 0, 0), cand("b", idle, 0, 0)}, "b",
			"laptop is busy (memory 84% ≥ 80%); placed on b"},
		{"unreachable", cand("laptop", st(84, 16), 0, 0), []Candidate{down, cand("b", idle, 0, 0)}, "b",
			"laptop is busy (memory 84% ≥ 80%); placed on b"},
		{"no limit", cand("laptop", st(84, 16), 0, 0), []Candidate{cand("a", idle, 50, 0)}, "a",
			"laptop is busy (memory 84% ≥ 80%); placed on a"},
		{"nothing has room", cand("laptop", st(84, 16), 0, 0), []Candidate{cand("homebox", idle, 3, 3)}, "laptop",
			"no Machine has room (homebox: 3/3 agents); starting on the laptop"},
		{"nothing, mixed", cand("laptop", st(84, 16), 0, 0), []Candidate{down, cand("b", st(90, 16), 0, 0)}, "laptop",
			"no Machine has room (a: unreachable, b: memory 90% ≥ 80%); starting on the laptop"},
		{"no owned", cand("laptop", st(84, 16), 0, 0), nil, "laptop", "laptop is busy (memory 84% ≥ 80%); starting anyway"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, note, create := Choose(g, c.laptop, c.owned, nil)
			if got != c.want || note != c.note || create != "" {
				t.Fatalf("got %q, %q; want %q, %q", got, note, c.want, c.note)
			}
		})
	}
}

// Laptop busy and Owned Machines full: a running Cloud Machine with room,
// else a stopped one, else step 4 (create in the first cloud account).
func TestChooseCloudOrder(t *testing.T) {
	g := config.Global{Full: config.Thresholds{Memory: 80, Disk: 80, CPU: 80},
		Clouds: []config.Cloud{{Name: "hetzner"}, {Name: "aws"}}}
	idle := st(40, 16)
	busy := cand("laptop", st(84, 16), 0, 0)
	owned := []Candidate{cand("homebox", idle, 3, 3)}
	run := cand("hetzner-1", idle, 5, 0)
	run.Cloud = "hetzner"
	full := cand("hetzner-2", st(95, 16), 0, 0)
	full.Cloud = "hetzner"
	stop := Candidate{Name: "aws-1", Cloud: "aws", Stopped: true}
	stopAtLimit := Candidate{Name: "aws-2", Cloud: "aws", Stopped: true, Agents: 2, MaxAgents: 2}
	down := Candidate{Name: "hetzner-3", Cloud: "hetzner"}
	cases := []struct {
		name         string
		owned        []Candidate
		clouds       []Candidate
		want, create string
		note         string
	}{
		{"owned first", []Candidate{cand("homebox", idle, 0, 3)}, []Candidate{run}, "homebox", "",
			"laptop is busy (memory 84% ≥ 80%); placed on homebox"},
		{"running cloud", owned, []Candidate{stop, full, run}, "hetzner-1", "",
			"laptop is busy (memory 84% ≥ 80%); placed on hetzner-1"},
		{"stopped cloud", owned, []Candidate{stopAtLimit, full, down, stop}, "aws-1", "",
			"laptop is busy (memory 84% ≥ 80%); placed on aws-1"},
		{"create", owned, []Candidate{stopAtLimit, full, down}, "", "hetzner",
			"no Machine has room (homebox: 3/3 agents, aws-2: 2/2 agents, hetzner-2: memory 95% ≥ 80%, hetzner-3: unreachable)"},
		{"create, nothing else", nil, nil, "", "hetzner", "laptop is busy (memory 84% ≥ 80%)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, note, create := Choose(g, busy, c.owned, c.clouds)
			if got != c.want || create != c.create || note != c.note {
				t.Fatalf("got %q, %q, %q; want %q, %q, %q", got, note, create, c.want, c.note, c.create)
			}
		})
	}
	// No cloud account: wave 2, the laptop with a warning.
	g.Clouds = nil
	if got, note, create := Choose(g, busy, owned, []Candidate{full}); got != "laptop" || create != "" ||
		note != "no Machine has room (homebox: 3/3 agents, hetzner-2: memory 95% ≥ 80%); starting on the laptop" {
		t.Fatalf("got %q, %q, %q", got, note, create)
	}
	// An idle laptop never looks further.
	if got, note, create := Choose(g, cand("laptop", idle, 0, 0), nil, []Candidate{run}); got != "laptop" || note != "" || create != "" {
		t.Fatalf("got %q, %q, %q", got, note, create)
	}
}
