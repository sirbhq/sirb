package cli

import (
	"bufio"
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
		Use:   "new <cli> \"<task>\"",
		Short: "Start an Agent on a task in its own Worktree",
		Args: func(cmd *cobra.Command, args []string) error {
			if p, _ := cmd.Flags().GetBool("prompt"); p {
				return cobra.NoArgs(cmd, args)
			}
			return cobra.ExactArgs(2)(cmd, args)
		},
		RunE: runNew,
	}
	c.Flags().String("name", "", "Agent name (default: from the task)")
	c.Flags().String("on", "laptop", "where to run the Agent (only laptop in this version)")
	c.Flags().Bool("force", false, "start even when the laptop is Full")
	c.Flags().Bool("prompt", false, "ask for the CLI and the task, then show the Agent in the dashboard")
	root.AddCommand(c)
}

func runNew(cmd *cobra.Command, args []string) error {
	if on, _ := cmd.Flags().GetString("on"); on != "laptop" {
		return errors.New("only the laptop is available in this version")
	}
	if p, _ := cmd.Flags().GetBool("prompt"); p {
		return holdOpen(cmd, false, func() error { return newPrompted(cmd) })
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	_, err = startAgent(cmd, dir, args[0], args[1])
	return err
}

// sirbBinary is the sirb the Agent's window runs. Tests replace it.
var sirbBinary = agent.SirbBinary

// startAgent starts one Agent from dir and prints the result.
func startAgent(cmd *cobra.Command, dir, cli, task string) (agent.Record, error) {
	name, _ := cmd.Flags().GetString("name")
	force, _ := cmd.Flags().GetBool("force")
	asJSON, _ := cmd.Flags().GetBool("json")
	sirb, err := sirbBinary()
	if err != nil {
		return agent.Record{}, err
	}
	tm, err := newTmux()
	if err != nil {
		return agent.Record{}, err
	}
	notes := []string{}
	rec, err := agent.Start(agent.StartOpts{
		Dir: dir, CLI: cli, Task: task, Name: name, Force: force, Tmux: tm, SirbPath: sirb,
		Note: func(s string) {
			notes = append(notes, s)
			if !asJSON {
				fmt.Fprintln(cmd.ErrOrStderr(), s)
			}
		},
	})
	if err != nil {
		return rec, err
	}
	human := fmt.Sprintf("%s started on laptop · branch %s · attach: sirb attach %s", rec.Name, rec.Branch, rec.Name)
	return rec, Print(cmd, human, map[string]any{"agent": rec, "notes": notes})
}

// newPrompted asks for the CLI (default: the last one used) and the task,
// starts the Agent in the selected Agent's Workspace (or the current
// directory's) and shows it in the dashboard.
func newPrompted(cmd *cobra.Command) error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	if sel, err := selectedAgent(); err == nil {
		dir = sel.Root
	}
	last := lastCLI()
	in := bufio.NewReader(cmd.InOrStdin())
	fmt.Fprintf(cmd.OutOrStdout(), "new agent in %s\n\n", dir)
	cli, err := readLine(cmd, in, fmt.Sprintf("cli [%s]: ", last))
	if err != nil {
		return err
	}
	if cli == "" {
		cli = last
	}
	task, err := readLine(cmd, in, "task: ")
	if err != nil {
		return err
	}
	if task == "" {
		return errors.New("no task given")
	}
	rec, err := startAgent(cmd, dir, cli, task)
	var full *agent.FullError
	if errors.As(err, &full) {
		ans, rerr := readLine(cmd, in, fmt.Sprintf("laptop is Full (%s). Start anyway? [y/N] ", full.Why))
		if rerr != nil {
			return rerr
		}
		if strings.ToLower(ans) != "y" {
			return errors.New("not started")
		}
		cmd.Flags().Set("force", "true")
		rec, err = startAgent(cmd, dir, cli, task)
	}
	if err != nil {
		return err
	}
	tm, err := newTmux()
	if err != nil {
		return err
	}
	return dash.Show(tm, rec.ID())
}

// lastCLI is the CLI of the most recently started Agent (shell tabs aside),
// or claude.
func lastCLI() string {
	recs, _ := agent.List()
	cli, newest := "claude", agent.Record{}
	for _, r := range recs {
		if r.CLI != agent.Shell && r.CreatedAt.After(newest.CreatedAt) {
			cli, newest = r.CLI, r
		}
	}
	return cli
}
