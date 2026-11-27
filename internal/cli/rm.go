package cli

import (
	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/dash"
	"github.com/spf13/cobra"
)

func init() {
	c := &cobra.Command{
		Use:   "rm <agent>",
		Short: "Stop an Agent and delete its Worktree (the branch is kept)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rec, err := agent.Resolve(args[0])
			if err != nil {
				return err
			}
			del, _ := cmd.Flags().GetBool("delete-branch")
			force, _ := cmd.Flags().GetBool("force")
			// Refuse before touching the dashboard or the Agent.
			if del && !force {
				if err := agent.CheckMerged(rec); err != nil {
					return err
				}
			}
			tm, err := newTmux()
			if err != nil {
				return err
			}
			if err := dash.Release(tm, rec.PaneID); err != nil {
				return err
			}
			if err := agent.RemoveWarn(tm, rec.ID(), del, force, cmd.ErrOrStderr()); err != nil {
				return err
			}
			human := rec.Name + " removed · branch " + rec.Branch + " kept"
			if rec.Plain() {
				human = rec.Name + " removed" // nothing on disk, no branch
			} else if del {
				human = rec.Name + " removed · branch " + rec.Branch + " deleted"
			}
			return Print(cmd, human, map[string]any{"agent": rec.ID(), "branch": rec.Branch, "branch_deleted": del})
		},
	}
	c.Flags().Bool("delete-branch", false, "also delete the Agent's branch")
	c.Flags().Bool("force", false, "with --delete-branch: delete it even if its work is not merged; for an Agent on an unreachable Machine: remove it anyway")
	root.AddCommand(c)
}
