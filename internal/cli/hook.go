package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/spf13/cobra"
)

func init() {
	root.AddCommand(&cobra.Command{
		Use:    "hook <event> [payload...]",
		Short:  "Report an Agent State from an Agent CLI's hook (internal)",
		Hidden: true,
		Args:   cobra.ArbitraryArgs,
		// Agent CLIs run this; it must print nothing and never fail, so no
		// flag (or -h) is parsed and panics are swallowed.
		DisableFlagParsing: true,
		// Skips root's home check: no home directory is just a lost event.
		PersistentPreRun: func(*cobra.Command, []string) {},
		Run: func(cmd *cobra.Command, args []string) {
			defer func() {
				if p := recover(); p != nil {
					hookLog(fmt.Sprintf("hook: panic: %v", p))
				}
			}()
			if len(args) == 0 {
				hookLog("hook: no event")
				return
			}
			id := os.Getenv("SIRB_AGENT")
			if id == "" {
				hookLog("hook " + args[0] + ": SIRB_AGENT is not set")
				return
			}
			if err := agent.Hook(id, args[0]); err != nil {
				hookLog(fmt.Sprintf("hook %s %s: %v", args[0], id, err))
			}
		},
	})
}

// hookLog appends a timestamped line to $SIRB_HOME/hook.log. It is best
// effort: there is nowhere else to report to.
func hookLog(msg string) {
	if err := os.MkdirAll(config.Home(), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(config.Home(), "hook.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), msg)
}
