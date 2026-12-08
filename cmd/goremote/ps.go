package main

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/spf13/cobra"

	"goremote/internal/transport"
)

func newPSCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "ps",
		Short: "List local applications publishing Go Remote symbols",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			processes, err := transport.Processes(cmd.Context())
			if err != nil {
				return err
			}
			table := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			if _, err := fmt.Fprintln(table, "PID\tAPP"); err != nil {
				return err
			}
			for _, process := range processes {
				name := strings.Map(func(r rune) rune {
					if !unicode.IsGraphic(r) {
						return '?'
					}
					return r
				}, process.Name)
				if _, err := fmt.Fprintf(table, "%d\t%s\n", process.PID, name); err != nil {
					return err
				}
			}
			return table.Flush()
		},
	}
}
