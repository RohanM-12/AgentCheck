package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/RohanM-12/AgentCheck/internal/buildinfo"
)

func newVersionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version and build metadata",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintln(cmd.OutOrStdout(), buildinfo.Summary())
			fmt.Fprintln(cmd.OutOrStdout(), buildinfo.GoVersion())
			return nil
		},
	}
}
