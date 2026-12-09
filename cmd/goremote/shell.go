package main

import (
	"errors"
	"io"
	"os"
	"os/signal"

	"github.com/spf13/cobra"

	"goremote/internal/shell"
	"goremote/internal/transport"
)

func newShellCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "shell [pid]",
		Short: "Explore a running Go application interactively",
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE:  runShell,
	}
}

func runShell(cmd *cobra.Command, args []string) error {
	input, ok := cmd.InOrStdin().(io.ReadCloser)
	if !ok || !shell.Interactive(input, cmd.OutOrStdout()) {
		return errors.New("shell requires a terminal")
	}
	discover, cancel := signal.NotifyContext(cmd.Context(), os.Interrupt)
	defer cancel()
	var targets []transport.Target
	if len(args) == 1 {
		pid, err := parsePID(args[0])
		if err != nil {
			return err
		}
		target, err := transport.TargetForPID(discover, pid)
		if err != nil {
			return err
		}
		targets = []transport.Target{target}
	} else {
		var err error
		targets, err = transport.Targets(discover)
		if err != nil {
			return err
		}
	}
	cancel()
	apps := make([]shell.App, 0, len(targets))
	for _, target := range targets {
		apps = append(apps, shell.App{Process: target.Process, Catalog: target.Catalog, Call: target.Invoke, Describe: target.Describe})
	}
	return shell.Run(cmd.Context(), input, cmd.OutOrStdout(), cmd.ErrOrStderr(), apps)
}
