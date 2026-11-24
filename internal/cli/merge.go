package cli

import (
	"bufio"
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
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if p, _ := cmd.Flags().GetBool("prompt"); p {
				return holdOpen(cmd, true, func() error { return runMerge(cmd, args) })
			}
			return runMerge(cmd, args)
		},
	}
	c.Flags().Bool("squash", false, "merge as one commit")
	c.Flags().Bool("selected", false, "merge the Agent selected in the dashboard")
	c.Flags().Bool("prompt", false, "ask whether to cherry-pick or squash")
	root.AddCommand(c)
}

func runMerge(cmd *cobra.Command, args []string) error {
	rec, err := agentArg(cmd, args)
	if err != nil {
		return err
	}
	if rec.Plain() {
		return agent.PlainErr(rec)
	}
	squash, _ := cmd.Flags().GetBool("squash")
	if p, _ := cmd.Flags().GetBool("prompt"); p {
		fmt.Fprintf(cmd.OutOrStdout(), "merge %s into the current branch of %s\n\n", rec.Branch, rec.Root)
		ans, err := readLine(cmd, bufio.NewReader(cmd.InOrStdin()), "cherry-pick or squash? [c/s] ")
		if err != nil {
			return err
		}
		switch strings.ToLower(ans) {
		case "c":
			squash = false
		case "s":
			squash = true
		default:
			return errors.New("not merged")
		}
	}
	// Whatever the Agent has not committed yet belongs in the merge too.
	if err := agent.Checkpoint(rec); err != nil {
		return err
	}
	if rec.State == agent.Working {
		fmt.Fprintf(cmd.ErrOrStderr(), "note: %s is still working; merging what it has done so far\n", rec.Name)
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
}
