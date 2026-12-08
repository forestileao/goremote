package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"goremote/internal/transport"
)

func newCallCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "call <pid> <package-path.Func> <json-array>",
		Short: "Invoke an enabled function in a running Go application",
		Args:  usageArgs(cobra.ExactArgs(3)),
		RunE: func(cmd *cobra.Command, args []string) error {
			pid, err := parsePID(args[0])
			if err != nil {
				return err
			}
			array := json.RawMessage(strings.TrimSpace(args[2]))
			if len(array) == 0 || array[0] != '[' || !json.Valid(array) {
				return usageError{errors.New("arguments must be a JSON array")}
			}
			results, err := transport.Call(cmd.Context(), pid, args[1], array)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), string(results))
			return err
		},
	}
}
