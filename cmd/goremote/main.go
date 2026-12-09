package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"

	"goremote/internal/shell"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == shell.WorkerArg {
		if err := shell.WorkerMain(); err != nil {
			fmt.Fprintln(os.Stderr, "goremote worker:", err)
			os.Exit(1)
		}
		return
	}
	command := newRootCommand()
	args := normalizeGoFlags(os.Args[1:])
	command.SetArgs(args)
	ctx := context.Background()
	stop := func() {}
	selected, _, _ := command.Find(args)
	openingShell := (selected != nil && selected.Name() == "shell") ||
		(len(args) == 0 && shell.Interactive(command.InOrStdin(), command.OutOrStdout()))
	if !openingShell {
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt)
	}
	err := command.ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "goremote:", err)
		var usage usageError
		if errors.As(err, &usage) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}
