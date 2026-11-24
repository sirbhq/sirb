// Package cli holds the sirb command tree. Commands register themselves from
// their own files via func init() { root.AddCommand(...) }.
package cli

import (
	"github.com/sirbhq/sirb/internal/config"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Version is set via -ldflags at release time.
var Version = "dev"

var root = &cobra.Command{
	Use:           "sirb",
	Short:         "Run many AI coding agents on your laptop",
	SilenceUsage:  true,
	SilenceErrors: false,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		return config.CheckHome()
	},
}

func init() {
	root.PersistentFlags().Bool("json", false, "output JSON")
	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print the sirb version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return Print(cmd, "sirb "+Version, map[string]string{"version": Version})
		},
	})
}

// Root returns the root command. It resets the --json flag, every command's local flags and the output
// and argument overrides so it is safe to call repeatedly (tests).
func Root() *cobra.Command {
	root.PersistentFlags().Set("json", "false")
	root.PersistentFlags().Lookup("json").Changed = false
	root.SetOut(nil)
	root.SetErr(nil)
	root.SetArgs(nil)
	// Local flags keep their values between Execute calls; reset them.
	var reset func(c *cobra.Command)
	reset = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			sub.Flags().VisitAll(func(f *pflag.Flag) {
				f.Value.Set(f.DefValue)
				f.Changed = false
			})
			reset(sub)
		}
	}
	reset(root)
	return root
}
