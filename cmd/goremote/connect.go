package main

import (
	"fmt"
	"strconv"

	"github.com/spf13/cobra"

	"goremote/internal/transport"
)

func newConnectCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "connect <pid>",
		Short: "Fetch the symbol catalog from a running Go application",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			pid, err := strconv.Atoi(args[0])
			if err != nil || pid <= 0 {
				return usageError{fmt.Errorf("invalid PID %q", args[0])}
			}
			symbols, err := transport.Catalog(cmd.Context(), pid)
			if err != nil {
				return err
			}
			return writeCatalog(cmd.OutOrStdout(), symbols)
		},
	}
}
