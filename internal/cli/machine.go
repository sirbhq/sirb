package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/logins"
	"github.com/sirbhq/sirb/internal/remote"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func init() {
	agent.HelperVersion = Version // a Cloud Machine's helper is this sirb
	machine := &cobra.Command{Use: "machine", Short: "Manage Owned Machines"}
	add := &cobra.Command{
		Use:   "add <name> --ssh <target>",
		Short: "Add an Owned Machine",
		Args: func(cmd *cobra.Command, args []string) error {
			if p, _ := cmd.Flags().GetBool("prompt"); p {
				return cobra.NoArgs(cmd, args)
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			ssh, _ := cmd.Flags().GetString("ssh")
			max, _ := cmd.Flags().GetInt("max-agents")
			helper, _ := cmd.Flags().GetString("helper")
			add := func(m config.Machine) error {
				info, err := checkMachine(cmd, m, helper)
				if err != nil {
					return err
				}
				if err := config.AddMachine(m); err != nil {
					return err
				}
				offerClaudeLogin(cmd, m.Name)
				return Print(cmd, "added machine "+m.Name, map[string]string{"name": m.Name, "ssh": m.SSH, "os": info.OS, "arch": info.Arch})
			}
			if p, _ := cmd.Flags().GetBool("prompt"); p {
				return holdOpen(cmd, true, func() error {
					in := bufio.NewReader(cmd.InOrStdin())
					name, err := readLine(cmd, in, "name (e.g. box1): ")
					if err != nil {
						return err
					}
					fmt.Fprintln(cmd.OutOrStdout())
					ssh, err := readLine(cmd, in, "address (user@ip, user@host:port): ")
					if err != nil {
						return err
					}
					fmt.Fprintln(cmd.OutOrStdout())
					lim, err := readLine(cmd, in, "most agents at once (empty: no limit): ")
					if err != nil {
						return err
					}
					fmt.Fprintln(cmd.OutOrStdout())
					max := 0
					if lim != "" {
						if max, err = strconv.Atoi(lim); err != nil || max < 0 {
							return fmt.Errorf("%q is not a number of agents", lim)
						}
					}
					fmt.Fprintf(cmd.OutOrStdout(), "checking %s…\n", ssh)
					return add(config.Machine{Name: name, SSH: ssh, MaxAgents: max})
				})
			}
			return add(config.Machine{Name: args[0], SSH: ssh, MaxAgents: max})
		},
	}
	add.Flags().Bool("prompt", false, "ask for the name, address and limit (the dashboard's Add server)")
	add.Flags().String("helper", "", "sirb binary to install on the Machine (for an OS/arch with no release)")
	add.Flags().String("ssh", "", "ssh target: me@192.168.1.20, me@host:2222, or an ~/.ssh/config name")
	add.Flags().Int("max-agents", 0, "Agent Limit (0 = none)")
	ls := &cobra.Command{
		Use:   "ls",
		Short: "List Owned Machines",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			g, err := config.LoadGlobal()
			if err != nil {
				return err
			}
			ms := append([]config.Machine{}, g.Machines...)
			var b strings.Builder
			tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "MACHINE\tSSH\tMAX AGENTS")
			for _, m := range ms {
				fmt.Fprintf(tw, "%s\t%s\t%d\n", m.Name, m.SSH, m.MaxAgents)
			}
			tw.Flush()
			return Print(cmd, strings.TrimRight(b.String(), "\n"), ms)
		},
	}
	rm := &cobra.Command{
		Use:   "rm <name>",
		Short: "Remove an Owned Machine from config (nothing on the server is touched), or delete a Cloud Machine",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if g, err := config.LoadGlobal(); err != nil {
				return err
			} else if m, ok := config.FindMachine(g, args[0]); ok && m.Cloud != "" {
				prompt, _ := cmd.Flags().GetBool("prompt")
				if prompt {
					return holdOpen(cmd, false, func() error { return rmCloud(cmd, m) })
				}
				return rmCloud(cmd, m)
			}
			rm := func() error {
				if err := machineEmpty(args[0]); err != nil {
					return err
				}
				if p, _ := cmd.Flags().GetBool("prompt"); p {
					a, err := readLine(cmd, bufio.NewReader(cmd.InOrStdin()), "remove "+args[0]+" from sirb? (y/N) ")
					fmt.Fprintln(cmd.OutOrStdout())
					if err != nil || !strings.EqualFold(a, "y") {
						return errCancelled
					}
				}
				if err := config.RemoveMachine(args[0]); err != nil {
					return err
				}
				return Print(cmd, "removed machine "+args[0], map[string]string{"removed": args[0]})
			}
			if p, _ := cmd.Flags().GetBool("prompt"); p {
				return holdOpen(cmd, false, rm)
			}
			return rm()
		},
	}
	rm.Flags().Bool("prompt", false, "ask first (the dashboard's Remove and Delete now)")
	rm.Flags().Bool("yes", false, "delete a Cloud Machine without asking")
	start := &cobra.Command{
		Use:   "start <name>",
		Short: "Start a stopped Cloud Machine",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			start := func() error {
				g, err := config.LoadGlobal()
				if err != nil {
					return err
				}
				m, ok := config.FindMachine(g, args[0])
				if !ok {
					return fmt.Errorf("no machine %q", args[0])
				}
				if m.Cloud == "" {
					return fmt.Errorf("%s is an Owned Machine; sirb does not start it", m.Name)
				}
				sig, stop := interrupted()
				defer stop()
				ctx, cancel := context.WithTimeout(sig, 20*time.Minute)
				defer cancel()
				if _, err := agent.StartCloud(ctx, m, func(s string) { fmt.Fprintln(cmd.ErrOrStderr(), s) }); err != nil {
					return err
				}
				return Print(cmd, "started "+m.Name, map[string]string{"started": m.Name})
			}
			if p, _ := cmd.Flags().GetBool("prompt"); p {
				return holdOpen(cmd, false, start)
			}
			return start()
		},
	}
	start.Flags().Bool("prompt", false, "keep errors on screen (the dashboard's Start)")
	limit := &cobra.Command{
		Use:   "limit <name> <agents>",
		Short: "Set the most Agents a Machine runs at once (0: no limit)",
		Args: func(cmd *cobra.Command, args []string) error {
			if p, _ := cmd.Flags().GetBool("prompt"); p {
				return cobra.ExactArgs(1)(cmd, args)
			}
			return cobra.ExactArgs(2)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			set := func(n string) error {
				max, err := strconv.Atoi(strings.TrimSpace(n))
				if err != nil || max < 0 {
					return fmt.Errorf("%q is not a number of agents", n)
				}
				g, err := config.LoadGlobal()
				if err != nil {
					return err
				}
				m, ok := config.FindMachine(g, args[0])
				if !ok {
					return fmt.Errorf("no machine %q", args[0])
				}
				m.MaxAgents = max
				// ponytail: rewrite as remove + add; the entry moves to the end of the list.
				if err := config.RemoveMachine(m.Name); err != nil {
					return err
				}
				if err := config.AddMachine(m); err != nil {
					return err
				}
				offerClaudeLogin(cmd, m.Name)
				return Print(cmd, fmt.Sprintf("%s: at most %d agents (0: no limit)", m.Name, max), m)
			}
			if p, _ := cmd.Flags().GetBool("prompt"); p {
				return holdOpen(cmd, false, func() error {
					n, err := readLine(cmd, bufio.NewReader(cmd.InOrStdin()), "most agents on "+args[0]+" at once (0: no limit): ")
					fmt.Fprintln(cmd.OutOrStdout())
					if err != nil {
						return err
					}
					return set(n)
				})
			}
			return set(args[1])
		},
	}
	limit.Flags().Bool("prompt", false, "ask for the number (the dashboard's Agent limit)")
	sshCmd := &cobra.Command{
		Use:   "ssh <name> [command...]",
		Short: "Open a tab logged in to an Owned Machine (e.g. to log in to a CLI there)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g, err := config.LoadGlobal()
			if err != nil {
				return err
			}
			m, ok := config.FindMachine(g, args[0])
			if !ok {
				return fmt.Errorf("no machine %q", args[0])
			}
			if x, _ := cmd.Flags().GetBool("exec"); x {
				bin, err := exec.LookPath(remote.SSHBinary())
				if err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Join(config.Home(), "ssh"), 0o700); err != nil {
					return err
				}
				return syscall.Exec(bin, append([]string{bin}, remote.Dial(m).Args(true, args[1:]...)...), os.Environ())
			}
			sirb, err := sirbBinary()
			if err != nil {
				return err
			}
			home, _ := os.UserHomeDir()
			rec, err := startTab(home, "")
			if err != nil {
				return err
			}
			tm, err := newTmux()
			if err != nil {
				return err
			}
			// The tab's shell keeps what is typed in its history: type the short
			// command, which starts ssh itself. The leading space hides it from
			// shells set to ignore such lines.
			q := []string{" " + shellQuote(sirb), "machine", "ssh", "--exec"}
			for _, a := range args {
				q = append(q, shellQuote(a))
			}
			line := strings.Join(q, " ")
			if _, err := tm.Run("send-keys", "-t", rec.PaneID, line, "Enter"); err != nil {
				return err
			}
			return Print(cmd, fmt.Sprintf("%s opened on %s · attach: sirb attach %s", rec.Name, m.Name, rec.Name), map[string]any{"agent": rec})
		},
	}
	sshCmd.Flags().Bool("exec", false, "run ssh in this terminal (used inside the tab)")
	_ = sshCmd.Flags().MarkHidden("exec")
	sshCmd.Flags().SetInterspersed(false)
	machine.AddCommand(add, ls, rm, start, limit, sshCmd)
	root.AddCommand(machine)
}

// checkMachine sets m up (agent.SetupMachine), asking before it installs
// git and tmux. Nothing is changed in config.
func checkMachine(cmd *cobra.Command, m config.Machine, helper string) (remote.Info, error) {
	if g, err := config.LoadGlobal(); err != nil {
		return remote.Info{}, err
	} else if _, ok := config.FindMachine(g, m.Name); ok {
		return remote.Info{}, fmt.Errorf("machine %q already exists", m.Name)
	}
	return agent.SetupMachine(m, agent.SetupOpts{
		Version: Version,
		Helper:  helper,
		Confirm: func(tools []string, line string) bool { return confirmInstall(cmd, tools, line) },
		In:      cmd.InOrStdin(),
		Note:    func(s string) { fmt.Fprintln(cmd.ErrOrStderr(), s) },
		Out:     cmd.ErrOrStderr(),
		Install: cliInstall,
	})
}

// cliInstall is the command that installs ad's CLI; tests replace it.
var cliInstall = adapter.Adapter.Install

// firstLine is the first non-empty line of err's text.
func firstLine(err error) string {
	for _, l := range strings.Split(err.Error(), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return "unknown error"
}

// confirmInstall asks before installing git and tmux system-wide.
func confirmInstall(cmd *cobra.Command, tools []string, line string) bool {
	out := cmd.OutOrStdout()
	cmd.SetOut(cmd.ErrOrStderr())
	ans, err := readLine(cmd, bufio.NewReader(cmd.InOrStdin()), fmt.Sprintf("install %s with %q? [y/N] ", strings.Join(tools, " "), line))
	cmd.SetOut(out)
	return err == nil && (ans == "y" || ans == "Y" || ans == "yes")
}

// rmCloud deletes Cloud Machine m: refused while an Agent there runs; the
// work of its stopped Agents is fetched first (starting it if needed); then
// it asks, unless --yes, and deletes the server. Off a terminal, without
// --yes or --prompt, nothing is deleted.
func rmCloud(cmd *cobra.Command, m config.Machine) error {
	yes, _ := cmd.Flags().GetBool("yes")
	prompt, _ := cmd.Flags().GetBool("prompt")
	recs, err := agent.List()
	if err != nil {
		return err
	}
	if err := agent.LiveOn(m.Name, recs); err != nil {
		return err
	}
	if !yes && !prompt && ttyIn(cmd) == nil {
		return fmt.Errorf("deleting %s and its server needs --yes when there is no terminal to ask", m.Name)
	}
	sig, stop := interrupted()
	defer stop()
	ctx, cancel := context.WithTimeout(sig, 30*time.Minute)
	defer cancel()
	note := func(s string) { fmt.Fprintln(cmd.ErrOrStderr(), s) }
	if !yes {
		// Fetch before asking: a fetch that fails deletes nothing.
		if err := agent.FetchCloud(ctx, m, note); err != nil {
			return err
		}
		a, err := readLine(cmd, bufio.NewReader(cmd.InOrStdin()), "Delete "+m.Name+" and its server? [y/N] ")
		fmt.Fprintln(cmd.OutOrStdout())
		if err != nil {
			return err
		}
		if !strings.EqualFold(a, "y") && !strings.EqualFold(a, "yes") {
			return Print(cmd, "kept "+m.Name, map[string]string{"kept": m.Name})
		}
	}
	// Under one hold of cloud.lock: checks again that nothing runs there and
	// all is fetched (a quick status when it is), then deletes.
	if err := agent.FetchThenDeleteCloud(ctx, m, note); err != nil {
		return err
	}
	return Print(cmd, "deleted "+m.Name+" and its server", map[string]string{"deleted": m.Name})
}

// machineEmpty refuses to forget a Machine that still has Agents: their
// work would be stranded there.
func machineEmpty(name string) error {
	recs, err := agent.List()
	if err != nil {
		return err
	}
	for _, r := range recs {
		if r.Machine == name {
			return fmt.Errorf("%s still runs %s: move it (sirb move %s --to laptop) or remove it (sirb rm %s) first", name, r.Name, r.Name, r.Name)
		}
	}
	return nil
}

// offerClaudeLogin asks, on a terminal, to save a Claude Code login when
// none is saved: Agents on a server can't use the laptop's own login (it is
// in the laptop's keychain), so sirb hands them this one when they start.
// It stays in the laptop's keychain, never on the server's disk.
func offerClaudeLogin(cmd *cobra.Command, machine string) {
	f, ok := cmd.InOrStdin().(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return
	}
	if _, err := agent.FindBinary("claude"); err != nil {
		return
	}
	if _, _, saved, err := logins.Get("claude"); err != nil || saved {
		return
	}
	out := cmd.ErrOrStderr()
	in := bufio.NewReader(f)
	fmt.Fprintf(out, "\nClaude Code on %s needs a login. Log in with your Claude account now? (Y/n) ", machine)
	if a, _ := in.ReadString('\n'); strings.EqualFold(strings.TrimSpace(a), "n") {
		fmt.Fprintln(out, "skipped; later: sirb auth add claude")
		return
	}
	bin, _ := agent.FindBinary("claude")
	log := filepath.Join(os.TempDir(), fmt.Sprintf("sirb-setup-token-%d", os.Getpid()))
	defer os.Remove(log)
	// script records what setup-token prints, so the token needn't be copied
	// by hand (a popup's text can't be selected).
	x := exec.Command("script", "-q", log, bin, "setup-token")
	if runtime.GOOS == "linux" {
		x = exec.Command("script", "-q", "-c", shellQuote(bin)+" setup-token", log)
	}
	x.Stdin, x.Stdout, x.Stderr = f, out, out
	if err := x.Run(); err != nil {
		fmt.Fprintf(out, "claude setup-token failed (%s); later: sirb auth add claude\n", firstLine(err))
		return
	}
	b, _ := os.ReadFile(log)
	tok := oauthToken.FindString(ansi.Strip(string(b)))
	var err error
	if tok == "" {
		fmt.Fprint(out, "Paste the token it printed (sk-ant-oat…): ")
		var p []byte
		p, err = term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(out)
		tok = strings.TrimSpace(string(p))
	}
	if err != nil || tok == "" {
		fmt.Fprintln(out, "no token; later: sirb auth add claude")
	} else if err := logins.Set("claude", logins.DefaultEnv["claude"], tok); err != nil {
		fmt.Fprintf(out, "could not save it: %s\n", firstLine(err))
	} else {
		fmt.Fprintln(out, "saved: every Claude Code Agent on your servers uses this login")
	}
}

// oauthToken is a whole setup-token token. ponytail: a token wrapped by a
// narrow terminal is shorter than {80,} and falls back to pasting.
var oauthToken = regexp.MustCompile(`sk-ant-oat[0-9]+-[A-Za-z0-9_-]{80,}`)
