package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/remote"
	"github.com/spf13/cobra"
)

func init() {
	root.AddCommand(&cobra.Command{
		Use:    "exec-remote <id>",
		Short:  "Attach a remote Agent's session over ssh inside its local pane (internal)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rec, err := agent.Load(args[0])
			if err != nil {
				return err
			}
			g, err := config.LoadGlobal()
			if err != nil {
				return err
			}
			m, ok := config.FindMachine(g, rec.Machine)
			if !ok {
				return fmt.Errorf("%s runs on machine %q, which is not in the config", rec.ID(), rec.Machine)
			}
			bin, err := exec.LookPath(remote.SSHBinary())
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Join(config.Home(), "ssh"), 0o700); err != nil {
				return err
			}
			// HelperPath is relative to the login dir: Args quotes every word, so ~ would not expand.
			argv := remote.Dial(m).Args(true, remote.HelperPath, "helper", "attach", rec.ID())
			return syscall.Exec(bin, append([]string{bin}, argv...), os.Environ())
		},
	})
}
