package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/sirbhq/sirb/internal/agent"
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

func runLs(cmd *cobra.Command, args []string) error {
	tm, err := freshTmux(cmd)
	if err != nil {
		return err
	}
	recs, err := agent.List()
	if err != nil {
		return err
	}
	probe := agent.NewProbe(tm)
	rows := make([]agent.Row, 0, len(recs))
	for _, r := range recs {
		rows = append(rows, probe.BuildRow(r))
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "AGENT\tTITLE\tWORKSPACE\tCLI\tMACHINE\tSTATE\tCPU\tMEM\tTOKENS\tDISK\tSUB\tBRANCH")
	for _, r := range rows {
		cli := r.CLI
		if r.Detected != "" {
			cli += "→" + r.Detected // a shell tab running an Agent CLI
		}
		cpu, mem := "-", "-"
		if r.Running {
			cpu, mem = fmt.Sprintf("%.0f%%", r.CPU), fmt.Sprintf("%dM", r.Mem)
		}
		tok := "-"
		if r.Tokens != nil {
			tok = r.Tokens.Short()
		}
		branch := fmt.Sprintf("%s +%d −%d", r.Branch, r.Added, r.Removed)
		if r.Branch == "" {
			branch = "-" // a plain tab
		}
		title := r.Title
		if title == "" {
			title = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%dM\t%d\t%s\n",
			r.Agent, title, r.Workspace, cli, r.Machine, r.State, cpu, mem, tok, r.Disk, r.Sub, branch)
	}
	tw.Flush()
	return Print(cmd, strings.TrimRight(b.String(), "\n"), rows)
}
