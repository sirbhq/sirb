package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/dash"
	"github.com/spf13/cobra"
)

func init() {
	c := &cobra.Command{
		Use:   "shell",
		Short: "Open a plain tab: a shell here, no git needed; sirb picks up an Agent CLI you start in it",
		Args:  cobra.NoArgs,
		RunE:  runShell,
	}
	c.Flags().String("name", "", "tab name (default: shell, shell-2, ...)")
	c.Flags().String("dir", "", "start in this directory (default: the current one)")
	c.Flags().Bool("worktree", false, "open a shell tab in a new Worktree of this repo instead (branch sirb/<name>)")
	c.Flags().Bool("force", false, "with --worktree: skip the busy-laptop check")
	c.Flags().Bool("prompt", false, "no output: open the tab where the selected tab or Agent is and show it in the dashboard (ctrl+b c)")
	c.Flags().String("on", "", "refused: shell tabs run on the laptop")
	root.AddCommand(c)
}

func runShell(cmd *cobra.Command, args []string) error {
	if on, _ := cmd.Flags().GetString("on"); on != "" && on != config.Laptop {
		return errors.New("shell tabs run on the laptop; use: sirb machine ssh " + on)
	}
	name, _ := cmd.Flags().GetString("name")
	force, _ := cmd.Flags().GetBool("force")
	dir, _ := cmd.Flags().GetString("dir")
	if p, _ := cmd.Flags().GetBool("prompt"); p {
		// Run by tmux run-shell, which pages any output: show an error in
		// the status line instead.
		err := openShellTab(name, dir)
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
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		dir = wd
	}
	if wt, _ := cmd.Flags().GetBool("worktree"); !wt {
		rec, err := startTab(dir, name)
		if err != nil {
			return err
		}
		human := fmt.Sprintf("%s opened in %s · attach: sirb attach %s", rec.Name, rec.Dir, rec.Name)
		return Print(cmd, human, map[string]any{"agent": rec})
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

// startTab opens a plain tab in dir.
func startTab(dir, name string) (agent.Record, error) {
	sirb, err := sirbBinary()
	if err != nil {
		return agent.Record{}, err
	}
	tm, err := newTmux()
	if err != nil {
		return agent.Record{}, err
	}
	return agent.StartTab(agent.StartOpts{Dir: dir, Name: name, Tmux: tm, SirbPath: sirb})
}

// startShell opens a shell tab with a Worktree in dir's Workspace; note gets each note as it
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

// openShellTab opens a plain tab and shows it in the dashboard. It starts
// where the selected tab or Agent is (selectedDir), else in dir (ctrl+b c
// passes the dashboard pane's), else in the current directory, else $HOME.
func openShellTab(name, dir string) error {
	// Use the first candidate that still exists: a selected tab's folder
	// may have been deleted, and tmux may expand the pane path to "".
	wd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	for _, d := range []string{selectedDir(), dir, wd, home} {
		if fi, err := os.Stat(d); d != "" && err == nil && fi.IsDir() {
			dir = d
			break
		}
	}
	rec, err := startTab(dir, name)
	if err != nil {
		return err
	}
	tm, err := newTmux()
	if err != nil {
		return err
	}
	return dash.Show(tm, rec.ID())
}
