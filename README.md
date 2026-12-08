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

## Target workflow

The planned `goremote.Start()` entry point will use this registry to let developers
connect to a running application on the same Linux machine. This release provides
the build-time catalog and in-process registry.

```text
go> packages()
go> symbols("users")
go> user, err := users.FindByID(42)
go> user.Name
```

The shell will own expression evaluation, history, and session variables. The application will own its generated symbol registry and Unix socket RPC server. Native calls will require explicit permission and execute inside the application process. See [AGENTS.md](AGENTS.md) for package boundaries and verification commands.
