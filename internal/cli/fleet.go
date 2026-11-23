package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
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
	n := 0
	for _, r := range recs {
		if r.State != agent.Stopped {
			n++
		}
	}
	full, why := usage.LocalFull(g)
	row := fleetRow{Machine: m.Name, Mem: m.MemPct, Disk: m.DiskPct, CPU: m.CPUPct, Agents: n, Full: full, Reason: why}

	yes := "no"
	if full {
		yes = "yes (" + why + ")"
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "MACHINE\tMEMORY\tDISK\tCPU\tAGENTS\tFULL")
	fmt.Fprintf(tw, "%s\t%.0f%%\t%.0f%%\t%.0f%%\t%d\t%s\n", row.Machine, row.Mem, row.Disk, row.CPU, row.Agents, yes)
	tw.Flush()
	return Print(cmd, strings.TrimRight(b.String(), "\n"), []fleetRow{row})
}
