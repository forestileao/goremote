package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"goremote"
	"goremote/registry"
)

func serve() {
	if len(os.Args) == 3 && os.Args[2] == "large" {
		for _, name := range []string{"LargeA", "LargeB", "LargeC"} {
			registry.Register([]registry.Symbol{{
				PackagePath: "example.test/large", Name: name, Kind: "constant",
				Type: "string", Value: strings.Repeat("<", 60000),
			}})
		}
	}
	server, err := goremote.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if _, err := goremote.Start(); err == nil {
		panic("duplicate Start succeeded")
	}
	fmt.Println("ready")
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		panic(err)
	}
	for range 2 {
		if err := server.Close(); err != nil {
			panic(err)
		}
	}
}
