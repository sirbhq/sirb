package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
)

// Print writes v as indented JSON when --json is set, otherwise human.
func Print(cmd *cobra.Command, human string, v any) error {
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), string(b))
		return err
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), human)
	return err
}
