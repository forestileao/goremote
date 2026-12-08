package main

import (
	"errors"

	"github.com/spf13/cobra"

	"goremote/internal/generator"
)

func newBuildCommand() *cobra.Command {
	var output, tags string
	cmd := &cobra.Command{
		Use:   "build -o <binary> [package]",
		Short: "Compile a Go application with its symbol registry",
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if output == "" {
				return usageError{errors.New("specify an output path with -o")}
			}
			target, flags, err := targetBuildArgs(cmd, args, tags)
			if err != nil {
				return err
			}
			return generator.Build(cmd.Context(), target, output, flags, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "output executable path (required)")
	cmd.Flags().StringVar(&tags, "tags", "", "comma-separated Go build tags")
	return cmd
}
