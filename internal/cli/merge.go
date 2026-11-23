package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/spf13/cobra"
)

func init() {
	c := &cobra.Command{
		Use:   "merge <agent>",
		Short: "Merge the Agent's Result Branch into your current branch",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rec, err := agent.Resolve(args[0])
			if err != nil {
				return err
			}
			squash, _ := cmd.Flags().GetBool("squash")
			if rec.State == agent.Working {
				fmt.Fprintf(cmd.ErrOrStderr(), "note: %s is still working; merging what it has committed so far\n", rec.Name)
			}
			if err := gitx.Merge(rec.Root, rec.Base, rec.Branch, squash); err != nil {
				var ce *gitx.ConflictError
				if errors.As(err, &ce) {
					return fmt.Errorf("conflict in %s; nothing was changed", strings.Join(ce.Files, ", "))
				}
				return err
			}
			return Print(cmd, fmt.Sprintf("merged %s into the current branch of %s", rec.Branch, rec.Root),
				map[string]any{"agent": rec.ID(), "branch": rec.Branch, "squash": squash})
		},
	}
	c.Flags().Bool("squash", false, "merge as one commit")
	root.AddCommand(c)
}
