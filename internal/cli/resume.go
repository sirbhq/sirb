package cli

import (
	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/dash"
	"github.com/spf13/cobra"
)

func init() {
	var on string
	cmd := &cobra.Command{
		Use:   "resume <agent>",
		Short: "Restart a stopped Agent in its Worktree, or a lost one from its Checkpoint elsewhere",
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
			if err := dash.Resume(tm, rec.ID(), on, cmd.ErrOrStderr()); err != nil {
				return err
			}
			now, err := agent.Load(rec.ID())
			if err != nil {
				return err
			}
			msg := rec.Name + " resumed"
			if rec.State == agent.Lost {
				msg = rec.Name + " restarted on " + now.Machine
			}
			// A shell tab comes back idle.
			return Print(cmd, msg+" · attach: sirb attach "+rec.Name,
				map[string]string{"agent": rec.ID(), "state": string(now.State), "machine": now.Machine})
		},
	}
	cmd.Flags().StringVar(&on, "on", "", `where a lost Agent restarts: an Owned Machine, or "laptop"`)
	root.AddCommand(cmd)
}
