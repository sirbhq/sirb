package cli

import (
	"fmt"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/tmux"
	"github.com/spf13/cobra"
)

// newTmux returns sirb's tmux client with its server running (and `sirb
// watch` revived after a reboot). Tests replace it.
var newTmux = func() (*tmux.Client, error) {
	sirb, err := agent.SirbBinary()
	if err != nil {
		return nil, err
	}
	tm, err := tmux.New()
	if err != nil {
		return nil, err
	}
	tm.WatchCmd = []string{sirb, "watch"}
	return tm, tm.Ensure()
}

// freshTmux is newTmux plus one watcher pass, so the States about to be
// shown are current. A failed pass is a warning, not an error.
func freshTmux(cmd *cobra.Command) (*tmux.Client, error) {
	tm, err := newTmux()
	if err != nil {
		return nil, err
	}
	var w agent.Watcher
	if err := w.Observe(tm, time.Now()); err != nil {
		fmt.Fprintln(cmd.ErrOrStderr(), "warning: could not refresh Agent States:", err)
	}
	return tm, nil
}
