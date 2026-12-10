package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/dash"
	"github.com/sirbhq/sirb/internal/tmux"
	"github.com/sirbhq/sirb/internal/tui"
	"github.com/sirbhq/sirb/internal/usage"
)

func init() {
	open := func(cmd *cobra.Command, args []string) error {
		tm, err := newTmux()
		if err != nil {
			return err
		}
		return dash.Open(tm)
	}
	root.Args = cobra.NoArgs
	root.RunE = open // plain `sirb` is `sirb dash`

	d := &cobra.Command{
		Use:   "dash",
		Short: "Open the dashboard",
		Args:  cobra.NoArgs,
		RunE:  open,
	}
	split := &cobra.Command{
		Use:   "split -h|-v",
		Short: "Split the dashboard's active slot (-h side by side, -v one above the other)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			h, _ := cmd.Flags().GetBool("h")
			v, _ := cmd.Flags().GetBool("v")
			if h == v {
				return errors.New("use exactly one of -h and -v")
			}
			tm, err := newTmux()
			if err != nil {
				return err
			}
			return dash.Split(tm, v)
		},
	}
	split.Flags().BoolP("h", "h", false, "split side by side")
	split.Flags().BoolP("v", "v", false, "split one above the other")
	split.Flags().Bool("help", false, "help for split") // -h is taken
	d.AddCommand(split)
	root.AddCommand(d)

	root.AddCommand(&cobra.Command{
		Use:    "sidebar",
		Short:  "Run the dashboard's sidebar (internal)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			tm, err := newTmux()
			if err != nil {
				return err
			}
			// Mouse reporting makes tmux pass clicks, right clicks included,
			// to the sidebar instead of showing its own pane menu.
			_, err = tea.NewProgram(tui.NewSidebar(sidebarActions(tm)), tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
			return err
		},
	})
	root.AddCommand(&cobra.Command{
		Use:    "blank",
		Short:  "Show an empty dashboard slot (internal)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Fprint(cmd.OutOrStdout(), "\x1b[?25l\n  "+dash.BlankText+"\n")
			sig := make(chan os.Signal, 1)
			signal.Ignore(syscall.SIGINT) // a stray ctrl+c must not kill the slot
			signal.Notify(sig, syscall.SIGHUP, syscall.SIGTERM)
			// q quits the dashboard without the ctrl+b prefix, which an outer
			// multiplexer (herdr, tmux) may swallow. Other keys are ignored.
			if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
				if old, err := term.MakeRaw(fd); err == nil {
					defer term.Restore(fd, old)
					go func() {
						b := make([]byte, 1)
						for {
							if n, err := os.Stdin.Read(b); err != nil {
								return
							} else if n == 1 && b[0] == 'q' {
								if tm, err := newTmux(); err == nil {
									_ = detachDash(tm)
								}
							}
						}
					}()
				}
			}
			<-sig
			return nil
		},
	})
}

// detachDash detaches every client showing the dashboard; Agents keep running.
func detachDash(tm *tmux.Client) error {
	_, err := tm.Run("detach-client", "-s", "dash")
	return err
}

func sidebarActions(tm *tmux.Client) tui.Actions {
	return tui.Actions{
		Load:     agent.List,
		Machine:  usage.Machine,
		Machines: machineLoads,
		Today:    todaySpend,
		Usage: func(r agent.Record) agent.Row {
			if r.Remote() {
				return remoteRow(r)
			}
			return agent.Probe{PanePID: tm.PanePID, Usage: usage.Agent, Tokens: agent.ClaudeTokens}.BuildRow(r)
		},
		Show: func(id string) error { return dash.Show(tm, id) },
		Stop: func(id string) error {
			rec, err := agent.Load(id)
			if err != nil {
				return err
			}
			if err := dash.Release(tm, rec.PaneID); err != nil {
				return err
			}
			return agent.Stop(tm, id)
		},
		Resume: func(id string, warn io.Writer) error { return dash.Resume(tm, id, "", warn) },
		Quit:   func() error { return detachDash(tm) },
		New: func() error {
			sirb, err := agent.SirbBinary()
			if err != nil {
				return err
			}
			_, err = tm.Run("display-popup", "-E", "-w", "72", "-h", "14", shellQuote(sirb)+" new --prompt")
			return err
		},
		Shell: func() error { return openShellTab("", "") }, // the sidebar runs in the dashboard pane's directory
		Title: func(id string) error {
			// The popup's --selected is id: the sidebar saved it on the last move.
			sirb, err := agent.SirbBinary()
			if err != nil {
				return err
			}
			_, err = tm.Run(titlePopup(sirb)...)
			return err
		},
		Menu: func(id string, x, y int) error {
			sirb, err := agent.SirbBinary()
			if err != nil {
				return err
			}
			var rec *agent.Record
			if id != "" {
				r, err := agent.Load(id)
				if err != nil {
					return err
				}
				rec = &r
			}
			_, err = tm.Run(sidebarMenu(sirb, os.Getenv("TMUX_PANE"), rec, x, y, tmux.AtLeast(3, 5))...)
			return err
		},
		MachineMenu: func(name string, x, y int) error {
			sirb, err := agent.SirbBinary()
			if err != nil {
				return err
			}
			g, err := config.LoadGlobal()
			if err != nil {
				return err
			}
			m, ok := config.FindMachine(g, name)
			if !ok {
				return fmt.Errorf("no machine %q", name)
			}
			stopped := m.Cloud != "" && agent.CloudState(name) == "stopped"
			_, err = tm.Run(machineMenu(sirb, os.Getenv("TMUX_PANE"), m, stopped, x, y, tmux.AtLeast(3, 5))...)
			return err
		},
		AddMachine: func() error {
			sirb, err := agent.SirbBinary()
			if err != nil {
				return err
			}
			_, err = tm.Run("display-popup", "-E", "-w", addW, "-h", addH, shellQuote(sirb)+" machine add --prompt")
			return err
		},
		Select: dash.SetSelected,
	}
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// selectedAgent resolves --selected: the Agent in the dashboard's active
// slot, or the one highlighted in the sidebar.
func selectedAgent() (agent.Record, error) {
	tm, err := newTmux()
	if err != nil {
		return agent.Record{}, err
	}
	id, err := dash.Selected(tm)
	if err != nil {
		return agent.Record{}, err
	}
	return agent.Load(id)
}

// selectedDir is where something new opens next to the selected tab or
// Agent: a plain tab's directory, an Agent's Workspace root. "" when nothing
// is selected.
func selectedDir() string {
	sel, err := selectedAgent()
	if err != nil {
		return ""
	}
	if sel.Plain() {
		return sel.Dir
	}
	return sel.Root
}

// agentArg is the Agent named by args[0], or the selected one with --selected.
func agentArg(cmd *cobra.Command, args []string) (agent.Record, error) {
	if sel, _ := cmd.Flags().GetBool("selected"); sel {
		if len(args) > 0 {
			return agent.Record{}, errors.New("give an agent or --selected, not both")
		}
		return selectedAgent()
	}
	if len(args) != 1 {
		return agent.Record{}, errors.New("name an agent (or use --selected)")
	}
	return agent.Resolve(args[0])
}

// readLine prints prompt and reads one trimmed line: on a terminal in
// editLine (esc or ctrl+c give errCancelled), otherwise (scripts, tests) as
// a plain line.
func readLine(cmd *cobra.Command, in *bufio.Reader, prompt string) (string, error) {
	if f := ttyIn(cmd); f != nil {
		s, err := rawEdit(f, cmd.OutOrStdout(), prompt, "")
		return strings.TrimSpace(s), err
	}
	fmt.Fprint(cmd.OutOrStdout(), prompt)
	s, err := in.ReadString('\n')
	if err != nil && (err != io.EOF || s == "") {
		return "", err
	}
	return strings.TrimSpace(s), nil
}

// holdOpen runs fn in a popup and keeps what it printed on screen until
// enter (display-popup -E closes as soon as the command exits): always, or
// only when fn fails.
// esc or ctrl+c at a prompt closes it at once, changing nothing.
func holdOpen(cmd *cobra.Command, always bool, fn func() error) error {
	err := fn()
	if errors.Is(err, errCancelled) {
		return nil
	}
	if err != nil {
		fmt.Fprintln(cmd.ErrOrStderr(), "error:", err)
	} else if !always {
		return nil
	}
	if f := ttyIn(cmd); f != nil {
		fmt.Fprint(cmd.OutOrStdout(), "press any key to close")
		if old, rerr := term.MakeRaw(int(f.Fd())); rerr == nil {
			f.Read(make([]byte, 64))
			term.Restore(int(f.Fd()), old)
		}
	} else {
		fmt.Fprint(cmd.OutOrStdout(), "press enter to close")
		bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	}
	if err != nil {
		cmd.SilenceErrors = true
	}
	return err
}

// ttyIn is the command's stdin when it is a terminal, else nil.
func ttyIn(cmd *cobra.Command) *os.File {
	if f, ok := cmd.InOrStdin().(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		return f
	}
	return nil
}

// rawEdit runs editLine with the terminal f in raw mode.
func rawEdit(f *os.File, out io.Writer, prompt, initial string) (string, error) {
	old, err := term.MakeRaw(int(f.Fd()))
	if err != nil {
		return "", err
	}
	defer term.Restore(int(f.Fd()), old)
	return editLine(prompt, initial, f, out)
}
