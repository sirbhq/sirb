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
			got, note := Choose(g, c.laptop, c.owned)
			if got != c.want || note != c.note {
				t.Fatalf("got %q, %q; want %q, %q", got, note, c.want, c.note)
			}
		})
	}
}
