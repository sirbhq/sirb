package cli

import (
	"github.com/sirbhq/sirb/internal/agent"
	"github.com/spf13/cobra"
)

func init() {
	root.AddCommand(&cobra.Command{
		Use:    "exec-agent <id>",
		Short:  "Run an Agent's CLI inside its tmux pane (internal)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return agent.Exec(args[0])
		},
	})
	root.AddCommand(&cobra.Command{
		Use:    "exec-shell <id>",
		Short:  "Run a shell tab's login shell inside its tmux pane (internal)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return agent.ExecShell(args[0])
		},
	})
}
