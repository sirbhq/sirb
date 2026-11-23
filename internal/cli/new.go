package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/tmux"
	"github.com/spf13/cobra"
)

func init() {
	c := &cobra.Command{
		Use:   "new <cli> \"<task>\"",
		Short: "Start an Agent on a task in its own Worktree",
		Args:  cobra.ExactArgs(2),
		RunE:  runNew,
	}
	c.Flags().String("name", "", "Agent name (default: from the task)")
	c.Flags().String("on", "laptop", "where to run the Agent (only laptop in this version)")
	c.Flags().Bool("force", false, "start even when the laptop is Full")
	root.AddCommand(c)
}

func runNew(cmd *cobra.Command, args []string) error {
	if on, _ := cmd.Flags().GetString("on"); on != "laptop" {
		return errors.New("only the laptop is available in this version")
	}
	name, _ := cmd.Flags().GetString("name")
	force, _ := cmd.Flags().GetBool("force")
	asJSON, _ := cmd.Flags().GetBool("json")
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	sirb, err := agent.SirbBinary()
	if err != nil {
		return err
	}
	tm, err := tmux.New()
	if err != nil {
		return err
	}
	tm.WatchCmd = []string{sirb, "watch"}
	if err := tm.Ensure(); err != nil {
		return err
	}
	notes := []string{}
	rec, err := agent.Start(agent.StartOpts{
		Dir: dir, CLI: args[0], Task: args[1], Name: name, Force: force, Tmux: tm, SirbPath: sirb,
		Note: func(s string) {
			notes = append(notes, s)
			if !asJSON {
				fmt.Fprintln(cmd.ErrOrStderr(), s)
			}
		},
	})
	if err != nil {
		return err
	}
	human := fmt.Sprintf("%s started on laptop · branch %s · attach: sirb attach %s", rec.Name, rec.Branch, rec.Name)
	return Print(cmd, human, map[string]any{"agent": rec, "notes": notes})
}
