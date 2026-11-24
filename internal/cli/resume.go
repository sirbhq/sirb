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
			state := agent.Working
			if now, err := agent.Load(rec.ID()); err == nil {
				state = now.State // a shell tab comes back idle
			}
			return Print(cmd, rec.Name+" resumed · attach: sirb attach "+rec.Name,
				map[string]string{"agent": rec.ID(), "state": string(state)})
		},
	})
}
