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
	root.AddCommand(&cobra.Command{
		Use:   "diff <agent>",
		Short: "Show what the Agent changed, in $PAGER",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rec, err := agent.Resolve(args[0])
			if err != nil {
				return err
			}
			patch, err := gitx.Diff(rec.Root, rec.Base, rec.Branch)
			if err != nil {
				return err
			}
			if patch == "" {
				return Print(cmd, rec.Name+" has no changes", map[string]string{"diff": ""})
			}
			asJSON, _ := cmd.Flags().GetBool("json")
			if f, ok := cmd.OutOrStdout().(*os.File); ok && !asJSON && term.IsTerminal(int(f.Fd())) {
				pager := os.Getenv("PAGER")
				if strings.TrimSpace(pager) == "" {
					pager = "less -R"
				}
				c := exec.Command("sh", "-c", pager)
				c.Stdin, c.Stdout, c.Stderr = strings.NewReader(patch), os.Stdout, os.Stderr
				return c.Run()
			}
			return Print(cmd, strings.TrimRight(patch, "\n"), map[string]string{"diff": patch})
		},
	})
}
