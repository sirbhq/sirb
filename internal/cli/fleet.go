package cli

import (
	"fmt"
	"math"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/tui"
	"github.com/sirbhq/sirb/internal/usage"
	"github.com/spf13/cobra"
)

func init() {
	root.AddCommand(&cobra.Command{
		Use:   "fleet",
		Short: "Show each machine's load and whether it is Full",
		Args:  cobra.NoArgs,
		RunE:  runFleet,
	})
}

type fleetRow struct {
	Machine string  `json:"machine"`
	Mem     float64 `json:"mem_pct"`
	Disk    float64 `json:"disk_pct"`
	CPU     float64 `json:"cpu_pct"`
	Agents  int     `json:"agents"` // not stopped
	Full    bool    `json:"full"`
	Reason  string  `json:"reason,omitempty"`
	Max     int     `json:"max_agents"`
	// Reachable is false for an Owned Machine with no status cache or one
	// older than 60 s.
	Reachable bool `json:"reachable"`
	// TodayUSD is today's Cloud Machine spend, on the laptop row, when a
	// cloud account exists.
	TodayUSD *float64 `json:"today_usd,omitempty"`
}

// todaySpend is today's Cloud Machine spend, and whether to show it: only
// when a cloud account exists.
func todaySpend() (float64, bool) {
	g, err := config.LoadGlobal()
	if err != nil || len(g.Clouds) == 0 {
		return 0, false
	}
	usd, err := cloud.Today(time.Now())
	return usd, err == nil
}

const staleAfter = 60 * time.Second

// machineCache is an Owned Machine's last status and whether it is fresh.
func machineCache(name string) (agent.RemoteStatus, bool) {
	st, at, ok := agent.MachineStatus(name)
	return st, ok && time.Since(at) <= staleAfter
}

// machineLoads is each Owned Machine for the sidebar's Fleet panel.
func machineLoads() []tui.MachineLoad {
	g, err := config.LoadGlobal()
	if err != nil {
		return nil
	}
	var out []tui.MachineLoad
	for _, m := range g.Machines {
		st, ok := machineCache(m.Name)
		l := tui.MachineLoad{Name: m.Name, Max: m.MaxAgents, Reachable: ok, Status: st.Machine}
		// What the watcher learned from the provider; never asked from here.
		if s := agent.CloudState(m.Name); m.Cloud != "" && !ok && s != "running" {
			l.State = s
		}
		if m.Cloud != "" {
			l.PerHour = perHour(m.PriceUSD)
			if ok && st.IdleSince != nil {
				acct, _ := config.FindCloud(g, m.Cloud)
				l.Idle = idleLine(*st.IdleSince, g.CloudCfg.IdleMinutes, acct.Provider == "hetzner", time.Now())
			}
		}
		out = append(out, l)
	}
	return out
}

// idleLine is an Idle Cloud Machine's "idle · stops in 6 min": its helper
// stops it (deletes it, on Hetzner) idle_minutes after it became Idle.
func idleLine(since time.Time, idleMinutes int, deletes bool, now time.Time) string {
	verb := "stops"
	if deletes {
		verb = "deletes"
	}
	left := since.Add(time.Duration(idleMinutes) * time.Minute).Sub(now)
	if left <= 0 {
		return "idle · " + strings.TrimSuffix(verb, "s") + "ing"
	}
	return fmt.Sprintf("idle · %s in %d min", verb, int(math.Ceil(left.Minutes())))
}

// remoteRow is a remote Agent's Usage from its Machine's cache, matched by ID.
func remoteRow(r agent.Record) agent.Row {
	st, ok := machineCache(r.Machine)
	if !ok {
		return agent.Row{}
	}
	for _, a := range st.Agents {
		if a.ID == r.ID() {
			return agent.Row{Running: true, UsageOK: true, CPU: a.CPU, Mem: a.MemMB, Tokens: a.Tokens}
		}
	}
	return agent.Row{}
}

func runFleet(cmd *cobra.Command, args []string) error {
	if _, err := freshTmux(cmd); err != nil {
		return err
	}
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	m, err := usage.Machine()
	if err != nil {
		return err
	}
	recs, err := agent.List()
	if err != nil {
		return err
	}
	n := map[string]int{}
	for _, r := range recs {
		if r.State != agent.Stopped {
			n[r.Machine]++
		}
	}
	full, why := usage.LocalFull(g)
	row := fleetRow{Machine: m.Name, Mem: m.MemPct, Disk: m.DiskPct, CPU: m.CPUPct, Agents: n[config.Laptop] + n[""], Full: full, Reason: why, Reachable: true}

	usd, showToday := todaySpend()
	if showToday {
		row.TodayUSD = &usd
	}
	rows := []fleetRow{row}
	for _, om := range g.Machines {
		st, ok := machineCache(om.Name)
		f, w := false, ""
		if ok {
			f, w = usage.Full(st.Machine, g)
		}
		rows = append(rows, fleetRow{Machine: om.Name, Mem: st.Machine.MemPct, Disk: st.Machine.DiskPct, CPU: st.Machine.CPUPct,
			Agents: n[om.Name], Full: f, Reason: w, Max: om.MaxAgents, Reachable: ok})
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "MACHINE\tMEMORY\tDISK\tCPU\tAGENTS\tFULL")
	for _, r := range rows {
		agents, full := fmt.Sprint(r.Agents), "no"
		if r.Max > 0 {
			agents += fmt.Sprintf("/%d", r.Max)
		}
		if r.Full {
			full = "yes (" + r.Reason + ")"
		}
		if !r.Reachable {
			fmt.Fprintf(tw, "%s\tunreachable\t\t\t%s\t\n", r.Machine, agents)
			continue
		}
		fmt.Fprintf(tw, "%s\t%.0f%%\t%.0f%%\t%.0f%%\t%s\t%s\n", r.Machine, r.Mem, r.Disk, r.CPU, agents, full)
	}
	tw.Flush()
	if showToday {
		fmt.Fprintf(&b, "\ntoday $%.2f", usd)
	}
	return Print(cmd, strings.TrimRight(b.String(), "\n"), rows)
}
