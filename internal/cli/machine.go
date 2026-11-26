package cli

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"text/tabwriter"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/remote"
	"github.com/spf13/cobra"
)

func init() {
	machine := &cobra.Command{Use: "machine", Short: "Manage Owned Machines"}
	add := &cobra.Command{
		Use:   "add <name> --ssh <target>",
		Short: "Add an Owned Machine",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ssh, _ := cmd.Flags().GetString("ssh")
			max, _ := cmd.Flags().GetInt("max-agents")
			m := config.Machine{Name: args[0], SSH: ssh, MaxAgents: max}
			helper, _ := cmd.Flags().GetString("helper")
			info, err := checkMachine(cmd, m, helper)
			if err != nil {
				return err
			}
			if err := config.AddMachine(m); err != nil {
				return err
			}
			return Print(cmd, "added machine "+m.Name, map[string]string{"name": m.Name, "ssh": m.SSH, "os": info.OS, "arch": info.Arch})
		},
	}
	add.Flags().String("helper", "", "sirb binary to install on the Machine (for an OS/arch with no release)")
	add.Flags().String("ssh", "", "ssh target, e.g. me@192.168.1.20")
	add.MarkFlagRequired("ssh")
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
		Short: "Remove an Owned Machine from config",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := config.RemoveMachine(args[0]); err != nil {
				return err
			}
			return Print(cmd, "removed machine "+args[0], map[string]string{"removed": args[0]})
		},
	}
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
			home, _ := os.UserHomeDir()
			rec, err := startTab(home, "")
			if err != nil {
				return err
			}
			tm, err := newTmux()
			if err != nil {
				return err
			}
			line := remote.Dial(m).Command(true, args[1:]...)
			if _, err := tm.Run("send-keys", "-t", rec.PaneID, line, "Enter"); err != nil {
				return err
			}
			return Print(cmd, fmt.Sprintf("%s opened on %s · attach: sirb attach %s", rec.Name, m.Name, rec.Name), map[string]any{"agent": rec})
		},
	}
	sshCmd.Flags().SetInterspersed(false)
	machine.AddCommand(add, ls, rm, sshCmd)
	root.AddCommand(machine)
}

// checkMachine probes m, offers to install git and tmux, and installs the
// Machine Helper. Nothing is changed in config.
func checkMachine(cmd *cobra.Command, m config.Machine, helper string) (remote.Info, error) {
	c := remote.Dial(m)
	info, err := remote.Probe(c)
	if err != nil {
		return info, fmt.Errorf("cannot reach %s: check that `ssh %s` logs in without a password prompt (and trusts the host key): %w", m.Name, m.SSH, err)
	}
	if miss := remote.Missing(info); len(miss) > 0 {
		if info, err = offerInstall(cmd, c, info, miss); err != nil {
			return info, err
		}
		if miss = remote.Missing(info); len(miss) > 0 {
			return info, fmt.Errorf("%s", strings.Join(miss, "; "))
		}
	}
	return info, remote.InstallHelper(c, info, Version, helper)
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
	ans, err := readLine(cmd, bufio.NewReader(cmd.InOrStdin()), fmt.Sprintf("install %s with %q? [y/N] ", strings.Join(tools, " "), line))
	if err != nil || (ans != "y" && ans != "Y" && ans != "yes") {
		return info, nil
	}
	x := exec.Command(remote.SSHBinary(), c.Args(true, "sh", "-c", line)...)
	x.Stdin, x.Stdout, x.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	if err := x.Run(); err != nil {
		return info, fmt.Errorf("install on %s failed: %w", c.Name, err)
	}
	return remote.Probe(c)
}
