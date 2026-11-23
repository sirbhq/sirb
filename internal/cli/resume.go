package cli

import (
	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/dash"
	"github.com/spf13/cobra"
)

func init() {
	root.AddCommand(&cobra.Command{
		Use:   "resume <agent>",
		Short: "Restart a stopped Agent in its Worktree",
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
			if err := dash.Resume(tm, rec.ID()); err != nil {
				return err
			}
			return Print(cmd, rec.Name+" resumed · attach: sirb attach "+rec.Name,
				map[string]string{"agent": rec.ID(), "state": string(agent.Working)})
		},
	})
}
