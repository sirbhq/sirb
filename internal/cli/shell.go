package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/dash"
	"github.com/spf13/cobra"
)

func init() {
	c := &cobra.Command{
		Use:   "shell",
		Short: "Open a shell tab: a shell in a new Worktree; sirb picks up an Agent CLI you start in it",
		Args:  cobra.NoArgs,
		RunE:  runShell,
	}
	c.Flags().String("name", "", "tab name (default: shell, shell-2, ...)")
	c.Flags().Bool("force", false, "start even when the laptop is Full")
	c.Flags().Bool("prompt", false, "no output: open the tab in the selected Agent's Workspace and show it in the dashboard (ctrl+b c)")
	root.AddCommand(c)
}

func runShell(cmd *cobra.Command, args []string) error {
	name, _ := cmd.Flags().GetString("name")
	force, _ := cmd.Flags().GetBool("force")
	if p, _ := cmd.Flags().GetBool("prompt"); p {
		// Run by tmux run-shell, which pages any output: show an error in
		// the status line instead.
		err := openShellTab(name, force)
		var full *agent.FullError
		if errors.As(err, &full) {
			// A bare shell costs little, and ctrl+b c can't ask: open it
			// and say the laptop is Full instead of refusing.
			if err = openShellTab(name, true); err == nil {
				err = fmt.Errorf("shell opened; laptop is Full (%s)", full.Why)
			}
		}
		if err == nil {
			return nil
		}
		tm, terr := newTmux()
		if terr != nil {
			return err
		}
		if _, terr := tm.Run("display-message", "sirb: "+strings.ReplaceAll(err.Error(), "#", "##")); terr != nil {
			return err
		}
		return nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	asJSON, _ := cmd.Flags().GetBool("json")
	rec, notes, err := startShell(dir, name, force, func(s string) {
		if !asJSON {
			fmt.Fprintln(cmd.ErrOrStderr(), s)
		}
	})
	if err != nil {
		return err
	}
	human := fmt.Sprintf("%s opened on laptop · branch %s · attach: sirb attach %s", rec.Name, rec.Branch, rec.Name)
	return Print(cmd, human, map[string]any{"agent": rec, "notes": notes})
}

// startShell opens a shell tab in dir's Workspace; note gets each note as it
// comes, and all of them are returned too.
func startShell(dir, name string, force bool, note func(string)) (agent.Record, []string, error) {
	sirb, err := sirbBinary()
	if err != nil {
		return agent.Record{}, nil, err
	}
	tm, err := newTmux()
	if err != nil {
		return agent.Record{}, nil, err
	}
	notes := []string{}
	rec, err := agent.StartShell(agent.StartOpts{
		Dir: dir, Name: name, Force: force, Tmux: tm, SirbPath: sirb,
		Note: func(s string) { notes = append(notes, s); note(s) },
	})
	return rec, notes, err
}

// openShellTab opens a shell tab in the selected Agent's Workspace (or the
// current directory's, as `new --prompt` does) and shows it in the dashboard.
func openShellTab(name string, force bool) error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	if sel, err := selectedAgent(); err == nil {
		dir = sel.Root
	}
	rec, _, err := startShell(dir, name, force, func(string) {})
	if err != nil {
		return err
	}
	tm, err := newTmux()
	if err != nil {
		return err
	}
	return dash.Show(tm, rec.ID())
}
