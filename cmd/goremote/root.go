package main

import (
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"goremote/internal/shell"
)

func newRootCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "goremote",
		Short:         "Developer tools for running Go applications",
		SilenceErrors: true,
		SilenceUsage:  true,
		Args:          usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if shell.Interactive(cmd.InOrStdin(), cmd.OutOrStdout()) {
				return runShell(cmd, nil)
			}
			return cmd.Help()
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err} })
	cmd.CompletionOptions.DisableDefaultCmd = true
	cmd.AddCommand(newSymbolsCommand(), newBuildCommand(), newPSCommand(), newConnectCommand(), newCallCommand(), newShellCommand())
	return cmd
}

type usageError struct{ error }

func usageArgs(validate cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := validate(cmd, args); err != nil {
			return usageError{err}
		}
		return nil
	}
}

// normalizeGoFlags accepts the go command's -tags spelling alongside --tags.
func normalizeGoFlags(args []string) []string {
	args = slices.Clone(args)
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		name, _, hasValue := strings.Cut(args[i], "=")
		if name == "-tags" {
			args[i] = "-" + args[i]
			name = "--tags"
		}
		if !hasValue && (name == "--tags" || name == "-o" || name == "--output") {
			i++
		}
	}
	return args
}

// targetBuildArgs is shared by commands that need the same package selection as go build.
func targetBuildArgs(cmd *cobra.Command, args []string, tags string) (string, []string, error) {
	target := "."
	if len(args) == 1 {
		target = args[0]
		if target == "" || strings.HasPrefix(target, "-") || strings.HasPrefix(target, "file=") || strings.HasPrefix(target, "pattern=") {
			return "", nil, usageError{fmt.Errorf("expected a Go package pattern, got %q", target)}
		}
	}
	output, err := exec.CommandContext(cmd.Context(), "go", "env", "GOFLAGS").CombinedOutput()
	if err != nil {
		return "", nil, fmt.Errorf("read Go build flags: %w: %s", err, output)
	}
	for _, flag := range strings.Fields(string(output)) {
		flag = strings.TrimLeft(strings.Trim(flag, `"'`), "-")
		name, value, _ := strings.Cut(flag, "=")
		switch {
		case name == "overlay":
			return "", nil, errors.New("caller-supplied Go overlays are unsupported")
		case name == "mod" && value == "mod":
			return "", nil, errors.New("-mod=mod is unsupported because it can update module files")
		}
	}
	var buildFlags []string
	if cmd.Flags().Changed("tags") {
		buildFlags = append(buildFlags, "-tags="+tags)
	}
	return target, buildFlags, nil
}
