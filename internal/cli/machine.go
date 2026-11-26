package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/sirbhq/sirb/internal/config"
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
			if err := config.AddMachine(m); err != nil {
				return err
			}
			return Print(cmd, "added machine "+m.Name, m)
		},
	}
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
	machine.AddCommand(add, ls, rm)
	root.AddCommand(machine)
}
