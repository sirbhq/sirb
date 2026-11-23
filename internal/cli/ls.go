package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/tmux"
	"github.com/sirbhq/sirb/internal/usage"
	"github.com/spf13/cobra"
)

func init() {
	root.AddCommand(&cobra.Command{
		Use:   "ls",
		Short: "List Agents",
		Args:  cobra.NoArgs,
		RunE:  runLs,
	})
}

type lsRow struct {
	ID        string  `json:"id"`
	Agent     string  `json:"agent"`
	Workspace string  `json:"workspace"`
	CLI       string  `json:"cli"`
	Machine   string  `json:"machine"`
	State     string  `json:"state"`
	CPU       float64 `json:"cpu"`  // percent of one core
	Mem       int     `json:"mem"`  // MB
	Disk      int     `json:"disk"` // MB
	Sub       int     `json:"sub"`
	Branch    string  `json:"branch"`
	Added     int     `json:"added"`
	Removed   int     `json:"removed"`
	running   bool
}

func runLs(cmd *cobra.Command, args []string) error {
	tm, err := freshTmux(cmd)
	if err != nil {
		return err
	}
	recs, err := agent.List()
	if err != nil {
		return err
	}
	rows := make([]lsRow, 0, len(recs))
	for _, r := range recs {
		rows = append(rows, buildRow(tm, r))
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "AGENT\tWORKSPACE\tCLI\tMACHINE\tSTATE\tCPU\tMEM\tDISK\tSUB\tBRANCH")
	for _, r := range rows {
		cpu, mem := "-", "-"
		if r.running {
			cpu, mem = fmt.Sprintf("%.0f%%", r.CPU), fmt.Sprintf("%dM", r.Mem)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%dM\t%d\t%s +%d −%d\n",
			r.Agent, r.Workspace, r.CLI, r.Machine, r.State, cpu, mem, r.Disk, r.Sub, r.Branch, r.Added, r.Removed)
	}
	tw.Flush()
	return Print(cmd, strings.TrimRight(b.String(), "\n"), rows)
}

func buildRow(tm *tmux.Client, r agent.Record) lsRow {
	row := lsRow{
		ID: r.ID(), Agent: r.Name, Workspace: r.Workspace, CLI: r.CLI, Machine: r.Machine,
		State: string(r.State), Sub: r.SubAgents, Branch: r.Branch,
	}
	pid := 0
	if r.State != agent.Stopped && r.PaneID != "" {
		if p, err := tm.PanePID(r.PaneID); err == nil {
			pid = p
		}
	}
	if u, err := usage.Agent(pid, r.Worktree); err == nil {
		row.CPU, row.Mem, row.Disk, row.running = u.CPUPct, u.MemMB, u.DiskMB, pid > 0
	}
	if a, d, err := gitx.DiffStat(r.Root, r.Base, r.Branch); err == nil {
		row.Added, row.Removed = a, d
	}
	return row
}
