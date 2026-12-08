package main

import (
	"encoding/json"

	"github.com/spf13/cobra"

	"goremote/internal/generator"
)

func newSymbolsCommand() *cobra.Command {
	var tags string
	cmd := &cobra.Command{
		Use:   "symbols [package]",
		Short: "Print exported Go symbols as JSON",
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, flags, err := targetBuildArgs(cmd, args, tags)
			if err != nil {
				return err
			}
			symbols, err := generator.Catalog(cmd.Context(), target, flags)
			if err != nil {
				return err
			}
			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetIndent("", "  ")
			return encoder.Encode(symbols)
		},
	}
	cmd.Flags().StringVar(&tags, "tags", "", "comma-separated Go build tags")
	return cmd
}
