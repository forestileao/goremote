# Go Remote

Go Remote is an open-source Go library and CLI inspired by Elixir's [Remote IEx](https://iex.hexdocs.pm/#module-remote-shells). Its goal is to let developers discover symbols, inspect state, and call permitted compiled functions in a running Go application.

## Build the CLI

Use Go 1.26 or later on Linux.

```sh
go install ./cmd/goremote
goremote --help
```

## Catalog and register symbols

From your application module, point the build at one main package. The catalog
includes exported functions, methods, types, aliases, fields, constants, and
variables from that package and its existing same-module dependencies.

```sh
goremote symbols .
goremote symbols --tags feature .
```

To build a local application with a compiled registry, add the Go Remote module
to its `go.mod` and point the replacement at this checkout. The module path is
provisional.

```sh
go mod edit -require=goremote@v0.0.0
go mod edit -replace=goremote=/absolute/path/to/goremote
goremote build -o myapp .
```

Pass the same tags to both commands for the same catalog. The build uses a
temporary Go overlay. Generated initializers store metadata and direct references
to non-generic package functions in `goremote/registry`. Other declarations
are metadata-only in this version. Constants use exact strings in the JSON catalog.
Cataloging variables records their types.

## Discover a running application

Call `goremote.Start()` from your application's `main` after the generated
registry has initialized, and close the listener during application shutdown.

```go
listener, err := goremote.Start()
if err != nil {
    log.Fatal(err)
}
defer listener.Close()
```

Build it with `goremote build -o myapp .` and start it normally. From another
terminal on the same Linux machine, as the same user, run:

```sh
goremote ps
goremote connect <pid>
```

`connect` prints the running application's symbol metadata as JSON, in the same
format as `goremote symbols`. It fetches the catalog in pages, so catalogs larger
than 1 MiB can still be retrieved.

Go Remote checks `GOREMOTE_RUNTIME_DIR`, then `$XDG_RUNTIME_DIR/goremote`, then
`/tmp/goremote-<effective-uid>` for its socket directory. Set the same override
in both processes if you need a different location. The directory must be
user-owned with mode `0700`, and sockets use mode `0600`. Discovery verifies
the live peer, so a socket left behind by an abrupt exit is skipped.

## Planned shell

The planned shell will reuse this connection to inspect state and call permitted
functions.

```text
go> packages()
go> symbols("users")
go> user, err := users.FindByID(42)
go> user.Name
```

The shell will own expression evaluation, history, and session variables. Native calls will require explicit permission and execute inside the application process. See [AGENTS.md](AGENTS.md) for package boundaries and verification commands.
