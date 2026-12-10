package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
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
	c.Flags().String("on", "", "the Machine to run the Agent on (default: chosen by Placement)")
	c.Flags().Bool("force", false, "skip the busy-laptop check")
	c.Flags().Bool("prompt", false, "ask for the CLI and the task, then show the Agent in the dashboard")
	root.AddCommand(c)
}

func runNew(cmd *cobra.Command, args []string) error {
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
	on, _ := cmd.Flags().GetString("on")
	sirb, err := sirbBinary()
	if err != nil {
		return agent.Record{}, err
	}
	tm, err := newTmux()
	if err != nil {
		return agent.Record{}, err
	}
	notes := []string{}
	// Ctrl-C, a closed terminal or a kill cancels a Cloud Machine being
	// created or started, and the half-made one is deleted, not left billing.
	ctx, stop := interrupted()
	defer stop()
	var consent func(config.Cloud, float64) bool
	if !asJSON && stdinTerminal(cmd) {
		consent = func(acct config.Cloud, price float64) bool {
			yes := make(chan bool, 1)
			go func() { yes <- askCreate(cmd, acct, price) }()
			select {
			case y := <-yes:
				return y
			case <-ctx.Done(): // Ctrl-C at the question is a no
				return false
			}
		}
	}
	rec, err := agent.Start(agent.StartOpts{
		Dir: dir, CLI: cli, Task: task, Name: name, Force: force, On: on, Tmux: tm, SirbPath: sirb, Consent: consent, Ctx: ctx,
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
	human := fmt.Sprintf("%s started on %s · branch %s · attach: sirb attach %s", rec.Name, rec.Machine, rec.Branch, rec.Name)
	return rec, Print(cmd, human, map[string]any{"agent": rec, "notes": notes})
}

// interrupted is a context cancelled by SIGINT, SIGHUP or SIGTERM, which
// then no longer kill sirb: what it was creating gets cleaned up first.
func interrupted() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
}

// stdinTerminal reports whether someone can answer a question on stdin.
// Tests replace it.
var stdinTerminal = func(cmd *cobra.Command) bool { return ttyIn(cmd) != nil }

// askCreate asks before a Cloud Machine is created; only y or yes is a yes.
func askCreate(cmd *cobra.Command, acct config.Cloud, price float64) bool {
	var parts []string
	for _, s := range []string{acct.Type, acct.Region, acct.Zone} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	parts = append(parts, "about "+perHour(price))
	fmt.Fprintf(cmd.ErrOrStderr(), "Laptop and servers are busy. Create a Cloud Machine on %s (%s)? [y/N] ", acct.Name, strings.Join(parts, ", "))
	a, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	a = strings.ToLower(strings.TrimSpace(a))
	return a == "y" || a == "yes"
}

// perHour is "$0.0083/h" under a cent, else "$0.05/h".
func perHour(usd float64) string {
	if usd < 0.01 {
		return fmt.Sprintf("$%.4f/h", usd)
	}
	return fmt.Sprintf("$%.2f/h", usd)
}

// newPrompted asks for the CLI (default: the last one used) and the task,
// starts the Agent in the selected Agent's Workspace or tab's directory (or
// the current directory's) and shows it in the dashboard.
func newPrompted(cmd *cobra.Command) error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	if d := selectedDir(); d != "" {
		dir = d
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
	// With servers, ask where: sirb copies the repo to a server by itself.
	if g, err := config.LoadGlobal(); err == nil && len(g.Machines) > 0 {
		names := []string{config.Laptop}
		for _, m := range g.Machines {
			names = append(names, m.Name)
		}
		on, err := readLine(cmd, in, "where ("+strings.Join(names, ", ")+") [auto]: ")
		if err != nil {
			return err
		}
		if on != "" && on != "auto" {
			cmd.Flags().Set("on", on)
		}
	}
	rec, err := startAgent(cmd, dir, cli, task)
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
