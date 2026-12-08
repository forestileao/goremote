package main

import (
	"fmt"
	"os"
)

func main() {
	args := os.Args[1:]
	switch {
	case len(args) == 0, len(args) == 1 && (args[0] == "-h" || args[0] == "--help"):
		fmt.Println(`Usage: goremote [--help]

Go Remote is a developer console for running Go applications.
This scaffold provides the CLI entry point.`)
	default:
		fmt.Fprintf(os.Stderr, "goremote: unsupported arguments %q\nRun 'goremote --help' for usage.\n", args)
		os.Exit(2)
	}
}
