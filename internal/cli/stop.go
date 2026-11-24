package cli

import (
	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/dash"
	"github.com/spf13/cobra"
)

func init() {
	root.AddCommand(&cobra.Command{
		Use:   "stop <agent>",
		Short: "Stop an Agent, keeping its Worktree and work",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rec, err := agent.Resolve(args[0])
			if err != nil {
				return err
			}
			tm, err := newTmux()
			if err != nil {
				return err
			}
			// A shown pane goes home first, so the dashboard keeps its slot.
			if err := dash.Release(tm, rec.PaneID); err != nil {
				return err
			}
			if err := agent.Stop(tm, rec.ID()); err != nil {
				return err
			}
			return Print(cmd, rec.Name+" stopped", map[string]string{"agent": rec.ID(), "state": string(agent.Stopped)})
		},
	})
}
