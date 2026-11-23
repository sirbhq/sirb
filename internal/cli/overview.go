package cli

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/dash"
	"github.com/sirbhq/sirb/internal/tui"
)

func init() {
	root.AddCommand(&cobra.Command{
		Use:   "overview",
		Short: "Full-screen table of every Agent (runs in a popup)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			tm, err := newTmux()
			if err != nil {
				return err
			}
			probe := agent.NewProbe(tm)
			_, err = tea.NewProgram(tui.NewOverview(tui.OverviewActions{
				Rows: func() ([]agent.Row, error) {
					recs, err := agent.List()
					if err != nil {
						return nil, err
					}
					rows := make([]agent.Row, len(recs))
					for i, r := range recs {
						rows[i] = probe.BuildRow(r)
					}
					return rows, nil
				},
				Show: func(id string) error { return dash.Show(tm, id) },
			}), tea.WithAltScreen()).Run()
			return err
		},
	})
}
