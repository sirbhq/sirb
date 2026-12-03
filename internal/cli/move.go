package cli

import (
	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/dash"
	"github.com/spf13/cobra"
)

func init() {
	var to string
	var popup bool
	cmd := &cobra.Command{
		Use:   "move <agent> --to <machine|laptop>",
		Short: "Move an Agent to the laptop or to a server, keeping its work and conversation",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			run := func() error {
				rec, err := agent.Resolve(args[0])
				if err != nil {
					return err
				}
				tm, err := newTmux()
				if err != nil {
					return err
				}
				from := rec.Machine
				if !rec.Remote() {
					from = "laptop"
				}
				cmd.Printf("moving %s from %s to %s…\n", rec.Name, from, to)
				if rec.State != agent.Stopped && rec.State != agent.Lost {
					if err := agent.Stop(tm, rec.ID()); err != nil {
						return err
					}
				}
				if err := dash.Resume(tm, rec.ID(), to, cmd.ErrOrStderr()); err != nil {
					return err
				}
				return Print(cmd, rec.Name+" now runs on "+to+" · attach: sirb attach "+rec.Name,
					map[string]string{"agent": rec.ID(), "machine": to})
			}
			if popup {
				return holdOpen(cmd, false, run)
			}
			return run()
		},
	}
	cmd.Flags().StringVar(&to, "to", "", `where it moves: "laptop" or an Owned Machine`)
	cmd.MarkFlagRequired("to")
	cmd.Flags().BoolVar(&popup, "popup", false, "keep errors on screen until a key is pressed (for the dashboard)")
	root.AddCommand(cmd)
}
