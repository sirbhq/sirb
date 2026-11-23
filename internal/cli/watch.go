package cli

import (
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/tmux"
	"github.com/spf13/cobra"
)

func init() {
	root.AddCommand(&cobra.Command{
		Use:    "watch",
		Short:  "Keep Agent States up to date; runs in tmux session _sirb (internal)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			tm, err := tmux.New()
			if err != nil {
				return err
			}
			var w agent.Watcher
			for {
				// Without a tmux server there is nothing to watch, and this
				// window is going away with it.
				if _, err := tm.Run("list-sessions"); err != nil {
					return nil
				}
				if err := w.Observe(tm, time.Now()); err != nil {
					hookLog("watch: " + err.Error())
				}
				time.Sleep(time.Second)
			}
		},
	})
}
