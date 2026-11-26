package cli

import (
	"errors"
	"strings"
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
			var f agent.Follower
			logged := map[string]bool{} // errors currently being reported
			for {
				// Without a tmux server there is nothing to watch, and this
				// window is going away with it.
				if _, err := tm.Run("list-sessions"); err != nil {
					return nil
				}
				// One error line per Agent; log each only when it first
				// appears, not every second.
				now := map[string]bool{}
				if err := errors.Join(w.Observe(tm, time.Now()), f.Follow(tm, time.Now())); err != nil {
					for _, line := range strings.Split(err.Error(), "\n") {
						now[line] = true
						if !logged[line] {
							hookLog("watch: " + line)
						}
					}
				}
				logged = now
				time.Sleep(time.Second)
			}
		},
	})
}
