package cli

import (
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/helper"
	"github.com/spf13/cobra"
)

// The Machine Helper's verbs, run by the laptop over ssh. They always speak
// JSON.
func init() {
	h := &cobra.Command{
		Use:    "helper",
		Short:  "Machine Helper verbs, run by the laptop over ssh (internal)",
		Hidden: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			os.Setenv("SIRB_HELPER", "1") // before the tmux server starts: its windows inherit it
			// Not laptop-mode sirb's socket: its Ensure would source the
			// dashboard conf into the helper's server.
			if os.Getenv("SIRB_TMUX_SOCKET") == "" {
				os.Setenv("SIRB_TMUX_SOCKET", "sirb-helper")
			}
			return config.CheckHome()
		},
	}
	verb := func(use string, nargs int, run func(cmd *cobra.Command, hp *helper.Helper, args []string) error) {
		h.AddCommand(&cobra.Command{
			Use:  use,
			Args: cobra.ExactArgs(nargs),
			RunE: func(cmd *cobra.Command, args []string) error {
				hp, err := helper.New()
				if err != nil {
					return err
				}
				return run(cmd, hp, args)
			},
		})
	}
	writeJSON := func(cmd *cobra.Command, v any) error { return json.NewEncoder(cmd.OutOrStdout()).Encode(v) }
	verb("start", 0, func(cmd *cobra.Command, hp *helper.Helper, _ []string) error {
		var req helper.StartReq
		if err := json.NewDecoder(cmd.InOrStdin()).Decode(&req); err != nil {
			return err
		}
		rec, err := hp.Start(req)
		if err != nil {
			return err
		}
		return writeJSON(cmd, rec)
	})
	// profile reads a tar; with --manifest, a laptop's manifest, and prints
	// the paths it needs sent.
	var manifest bool
	profile := &cobra.Command{Use: "profile", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		if !manifest {
			return adapter.UnpackProfile(home, cmd.InOrStdin())
		}
		var files []adapter.ProfileFile
		if err := json.NewDecoder(cmd.InOrStdin()).Decode(&files); err != nil {
			return err
		}
		need, err := adapter.ProfileNeeds(home, files)
		if err != nil {
			return err
		}
		return writeJSON(cmd, need)
	}}
	profile.Flags().BoolVar(&manifest, "manifest", false, "read a manifest; print the paths to send")
	h.AddCommand(profile)
	mcp := &cobra.Command{Use: "mcp"}
	mcp.AddCommand(&cobra.Command{Use: "claude", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		var servers map[string]json.RawMessage
		if err := json.NewDecoder(cmd.InOrStdin()).Decode(&servers); err != nil {
			return err
		}
		return adapter.MergeClaudeMCP(servers)
	}})
	h.AddCommand(mcp)
	verb("status", 0, func(cmd *cobra.Command, hp *helper.Helper, _ []string) error {
		st, err := hp.Status()
		if err != nil {
			return err
		}
		st.Version = Version
		return writeJSON(cmd, st)
	})
	verb("stop <id>", 1, func(_ *cobra.Command, hp *helper.Helper, a []string) error { return hp.Stop(a[0]) })
	verb("resume <id>", 1, func(cmd *cobra.Command, hp *helper.Helper, a []string) error {
		var req helper.ResumeReq
		if err := json.NewDecoder(cmd.InOrStdin()).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		return hp.Resume(a[0], req.Login)
	})
	// ack: the laptop fetched the Agent's Checkpoint and saved conversation
	// (session "-" when it has none).
	verb("ack <id> <checkpoint-sha> <session-sha>", 3, func(_ *cobra.Command, _ *helper.Helper, a []string) error {
		return helper.Ack(a[0], a[1], a[2])
	})
	// arm (Hetzner): the token on stdin goes to the running watch's memory.
	verb("arm", 0, func(cmd *cobra.Command, _ *helper.Helper, _ []string) error {
		tok, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 8192))
		if err != nil {
			return err
		}
		return helper.SendArm(string(tok))
	})
	verb("rm <id>", 1, func(_ *cobra.Command, hp *helper.Helper, a []string) error { return hp.Rm(a[0]) })
	verb("attach <id>", 1, func(_ *cobra.Command, hp *helper.Helper, a []string) error { return hp.Attach(a[0]) })
	root.AddCommand(h)
}
