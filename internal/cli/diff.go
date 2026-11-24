package cli

import (
	"os"
	"os/exec"
	"strings"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func init() {
	c := &cobra.Command{
		Use:   "diff <agent>",
		Short: "Show what the Agent changed, in $PAGER",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			paged, err := runDiff(cmd, args)
			// In a popup, keep a message or error on screen; a pager stays by itself.
			if sel, _ := cmd.Flags().GetBool("selected"); !sel || (paged && err == nil) {
				return err
			}
			return holdOpen(cmd, true, func() error { return err })
		},
	}
	c.Flags().Bool("selected", false, "show the Agent selected in the dashboard")
	root.AddCommand(c)
}

// runDiff shows the Agent's changes and reports whether a pager showed them.
func runDiff(cmd *cobra.Command, args []string) (paged bool, err error) {
	rec, err := agentArg(cmd, args)
	if err != nil {
		return false, err
	}
	if rec.Plain() {
		return false, agent.PlainErr(rec)
	}
	if err := agent.Checkpoint(rec); err != nil {
		return false, err
	}
	patch, err := gitx.Diff(rec.Root, rec.Base, rec.Branch)
	if err != nil {
		return false, err
	}
	if patch == "" {
		return false, Print(cmd, rec.Name+" has no changes", map[string]string{"diff": ""})
	}
	asJSON, _ := cmd.Flags().GetBool("json")
	if f, ok := cmd.OutOrStdout().(*os.File); ok && !asJSON && term.IsTerminal(int(f.Fd())) {
		pager := os.Getenv("PAGER")
		if strings.TrimSpace(pager) == "" {
			pager = "less -R"
		}
		c := exec.Command("sh", "-c", pager)
		c.Stdin, c.Stdout, c.Stderr = strings.NewReader(patch), os.Stdout, os.Stderr
		return true, c.Run()
	}
	return false, Print(cmd, strings.TrimRight(patch, "\n"), map[string]string{"diff": patch})
}
