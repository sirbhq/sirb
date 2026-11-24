package cli

import (
	"fmt"
	"os"
	"os/exec"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/dash"
	"github.com/sirbhq/sirb/internal/tmux"
	"github.com/spf13/cobra"
)

func init() {
	root.AddCommand(&cobra.Command{
		Use:   "attach <agent>",
		Short: "Open the Agent's tmux window",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			tm, err := freshTmux(cmd)
			if err != nil {
				return err
			}
			rec, err := agent.Resolve(args[0])
			if err != nil {
				return err
			}
			// freshTmux ran before Resolve; reload for the current State.
			if rec, err = agent.Load(rec.ID()); err != nil {
				return err
			}
			if rec.State == agent.Stopped {
				return fmt.Errorf("%s is stopped; run: sirb resume %s", rec.ID(), rec.Name)
			}
			// A pane shown in the dashboard goes back to its own window first.
			if err := dash.Release(tm, rec.PaneID); err != nil {
				return err
			}
			if err := agent.MarkSeen(rec.ID()); err != nil {
				return err
			}
			c := exec.Command(tmux.ClientBinary(), attachArgs(tm, rec.PaneID, tm.Inside(os.Getenv("TMUX")))...)
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
			return c.Run()
		},
	})
}

// attachArgs builds the tmux argv (without "tmux") that selects the pane's
// window and the pane, then shows the `agents` session: switch-client from
// inside sirb's tmux, attach-session from outside.
func attachArgs(tm *tmux.Client, paneID string, inside bool) []string {
	show := "attach-session"
	if inside {
		show = "switch-client"
	}
	return []string{"-L", tm.Socket, "-f", tm.ConfPath,
		"select-window", "-t", paneID, ";",
		"select-pane", "-t", paneID, ";",
		show, "-t", "=agents"}
}
