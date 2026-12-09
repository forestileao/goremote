package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"goremote"
	"goremote/registry"
)

func serve() {
	var options []goremote.Option
	if len(os.Args) == 3 {
		switch os.Args[2] {
		case "read-only":
			options = append(options, goremote.WithReadOnlyCalls(
				"example.test/app.Count", "example.test/app.FindUser", "example.test/app.InvocationCount", "example.test/app.PanicCall", "example.test/app.PreviewProfile",
			))
		case "all":
			options = append(options, goremote.WithAllExportedCalls())
		case "conflict":
			options = append(options, goremote.WithAllExportedCalls(), goremote.WithReadOnlyCalls("example.test/app.Count"))
		case "unknown":
			options = append(options, goremote.WithReadOnlyCalls("example.test/app.Missing"))
		}
	}
	if len(os.Args) == 3 && os.Args[2] == "large" {
		for _, name := range []string{"LargeA", "LargeB", "LargeC"} {
			registry.Register([]registry.Symbol{{
				PackagePath: "example.test/large", Name: name, Kind: "constant",
				Type: "string", Value: strings.Repeat("<", 60000),
			}})
		}
	}
	server, err := goremote.Start(options...)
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

var invocations int

func Increment() { invocations++ }

func InvocationCount() int { return invocations }

func PanicCall() { panic("fixture panic") }

func FindUser(query User) (User, error) {
	invocations++
	return User{Name: query.Name}, errors.New("partial user")
}

func PreviewProfile(profile Profile) Profile { return profile }
