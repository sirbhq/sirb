package cli

import (
	"strings"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/helper"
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
			w := agent.Watcher{Restore: true}
			var f agent.Follower
			// Its own loop: a Machine slow to answer never holds up the
			// local Agents. It ends with this process.
			go everySecond(func() error { return f.Follow(tm, time.Now()) }, func() bool { return true })
			if !agent.OnHelper() {
				// Cloud Machines: delete after delete_after_hours stopped, or
				// Idle Hetzner ones their helper left; announce orphans.
				go every(time.Minute, func() error { return agent.CloudSweep(time.Now()) }, func() bool { return true })
			}
			if agent.OnHelper() {
				// A Cloud Machine (~/.sirb/cloud.json) stops or deletes
				// itself when Idle; on an Owned Machine this does nothing.
				go everySecond(helper.IdlePass(func(s string) { hookLog("idle: " + s) }), func() bool { return true })
			}
			everySecond(func() error { return w.Observe(tm, time.Now()) }, func() bool {
				// Without a tmux server there is nothing to watch, and this
				// window is going away with it.
				_, err := tm.Run("list-sessions")
				return err == nil
			})
			return nil
		},
	})
}

// everySecond runs pass while alive says so, logging each error line only
// when it first appears, not every second.
func everySecond(pass func() error, alive func() bool) { every(time.Second, pass, alive) }

// every is everySecond with d between passes.
func every(d time.Duration, pass func() error, alive func() bool) {
	logged := map[string]bool{} // errors currently being reported
	for alive() {
		now := map[string]bool{}
		if err := pass(); err != nil {
			for _, line := range strings.Split(err.Error(), "\n") {
				now[line] = true
				if !logged[line] {
					hookLog("watch: " + line)
				}
			}
		}
		logged = now
		time.Sleep(d)
	}
}
