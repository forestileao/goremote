# Go Remote

Go Remote is an open-source Go library and CLI inspired by Elixir's [Remote IEx](https://iex.hexdocs.pm/#module-remote-shells). Its goal is to let developers discover symbols, inspect state, and call permitted compiled functions in a running Go application.

## Run the scaffold

Use Go 1.26 or later.

```sh
go run ./cmd/goremote --help
go build ./...
```

The root package and CLI entry point are in place. The CLI currently displays help.

## Target workflow

The application will opt in by calling `goremote.Start()`. Developers will then build it with `goremote build -o myapp .`, run the resulting binary, and launch `goremote` to select a running application on the same Linux machine.

```text
go> packages()
go> symbols("users")
go> user, err := users.FindByID(42)
go> user.Name
```

The shell will own expression evaluation, history, and session variables. The application will own its generated symbol registry and Unix socket RPC server. Native calls will require explicit permission and execute inside the application process. See [AGENTS.md](AGENTS.md) for package boundaries and verification commands.
