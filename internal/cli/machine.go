package cli

import (
	"bufio"
	"errors"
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
		Short: "Remove an Owned Machine from config (nothing on the server is touched)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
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
	rm.Flags().Bool("prompt", false, "ask first (the dashboard's Remove)")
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
	machine.AddCommand(add, ls, rm, limit, sshCmd)
	root.AddCommand(machine)
}

// checkMachine probes m, offers to install git and tmux, and installs the
// Machine Helper. Nothing is changed in config.
func checkMachine(cmd *cobra.Command, m config.Machine, helper string) (remote.Info, error) {
	if g, err := config.LoadGlobal(); err != nil {
		return remote.Info{}, err
	} else if _, ok := config.FindMachine(g, m.Name); ok {
		return remote.Info{}, fmt.Errorf("machine %q already exists", m.Name)
	}
	c := remote.Dial(m)
	info, err := remote.Probe(c)
	if err != nil && strings.Contains(err.Error(), "Host key verification failed") {
		return info, fmt.Errorf("%s's host key is not known; run \"ssh %s\" once to check and accept it, then try again", m.SSH, m.SSH)
	}
	if err != nil {
		return info, fmt.Errorf("cannot reach %s: check that `ssh %s` logs in without a password prompt: %s", m.Name, m.SSH, firstLine(err))
	}
	if miss := remote.Missing(info); len(miss) > 0 {
		if info, err = offerInstall(cmd, c, info, miss); err != nil {
			return info, err
		}
		if miss = remote.Missing(info); len(miss) > 0 {
			return info, fmt.Errorf("%s", strings.Join(miss, "; "))
		}
	}
	if err := remote.InstallHelper(c, info, Version, helper); err != nil {
		return info, errors.New(firstLine(err))
	}
	installCLIs(cmd, c)
	return info, nil
}

// cliInstall is the command that installs ad's CLI; tests replace it.
var cliInstall = adapter.Adapter.Install

// installCLIs installs on the Machine each Agent CLI the laptop has and it
// lacks, so it is set up like the laptop. A failure is only a warning: sirb
// tries again when an Agent starts there.
func installCLIs(cmd *cobra.Command, c remote.Conn) {
	out, installed := cmd.ErrOrStderr(), false
	for _, ad := range adapter.All() {
		b := ad.Binary()
		if _, err := agent.FindBinary(b); err != nil {
			continue
		}
		have := fmt.Sprintf("command -v %s || test -x ~/.local/bin/%s || test -x ~/.opencode/bin/%s", b, b, b)
		if _, err := c.Run(nil, "sh", "-lc", have); err == nil {
			continue
		}
		fmt.Fprintf(out, "installing %s on %s: %s\n", b, c.Name, ad.Install())
		x := exec.Command(remote.SSHBinary(), c.Args(false, "sh", "-lc", cliInstall(ad))...)
		x.Stdout, x.Stderr = out, out
		if err := x.Run(); err != nil {
			fmt.Fprintf(out, "could not install %s on %s (%s); sirb tries again when an Agent starts there\n", b, c.Name, firstLine(err))
		}
		installed = true
	}
	if installed { // the installers' user-space bin, so `claude` works in a shell there
		c.Run(nil, "sh", "-c", pathLine)
	}
}

// pathLine puts ~/.local/bin on PATH in the Machine's shell startup files,
// once, as the CLI installers ask you to.
const pathLine = `for f in ~/.profile ~/.bashrc; do grep -qs '.local/bin' $f || echo 'export PATH="$HOME/.local/bin:$PATH"' >> $f; done`

// firstLine is the first non-empty line of err's text.
func firstLine(err error) string {
	for _, l := range strings.Split(err.Error(), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return "unknown error"
}

// offerInstall asks before installing git and tmux system-wide.
func offerInstall(cmd *cobra.Command, c remote.Conn, info remote.Info, miss []string) (remote.Info, error) {
	var tools []string
	for _, l := range miss {
		if t := strings.Fields(l)[0]; t == "git" || t == "tmux" {
			tools = append(tools, t)
		}
	}
	if len(tools) == 0 {
		return info, nil
	}
	pm, _ := c.Run(nil, "sh", "-c", "for p in apt-get dnf brew; do command -v $p >/dev/null && echo $p && break; done")
	var line string
	switch strings.TrimSpace(pm) {
	case "apt-get":
		line = "sudo apt-get install -y " + strings.Join(tools, " ")
	case "dnf":
		line = "sudo dnf install -y " + strings.Join(tools, " ")
	case "brew":
		line = "brew install " + strings.Join(tools, " ")
	default:
		return info, nil
	}
	out := cmd.OutOrStdout()
	cmd.SetOut(cmd.ErrOrStderr())
	ans, err := readLine(cmd, bufio.NewReader(cmd.InOrStdin()), fmt.Sprintf("install %s with %q? [y/N] ", strings.Join(tools, " "), line))
	cmd.SetOut(out)
	if err != nil || (ans != "y" && ans != "Y" && ans != "yes") {
		return info, nil
	}
	x := exec.Command(remote.SSHBinary(), c.Args(true, "sh", "-c", line)...)
	x.Stdin, x.Stdout, x.Stderr = cmd.InOrStdin(), cmd.ErrOrStderr(), cmd.ErrOrStderr()
	if err := x.Run(); err != nil {
		return info, fmt.Errorf("install on %s failed: %s", c.Name, firstLine(err))
	}
	return remote.Probe(c)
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
