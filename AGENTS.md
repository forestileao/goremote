# Go Remote contributor guide

Keep the application-side library small. Go Remote targets Linux first and uses Unix domain sockets to communicate with applications that explicitly opt in.

## Project structure

- The root `goremote` package exposes the application's `Start` and `Server.Close` lifecycle.
- `cmd/goremote/` owns Cobra command definitions, argument handling, and exit status. Give each subcommand its own file. Follow Go's [module layout for packages and commands](https://go.dev/doc/modules/layout#packages-and-commands-in-the-same-repository) and Delve's [CLI entry point](https://github.com/go-delve/delve/blob/master/cmd/dlv/main.go) as references.
- `internal/generator/` loads the target import graph, builds the catalog, and overlays generated registrations for `go build`. Keep package selection and symbol extraction shared between `symbols` and `build`.
- `internal/testsupport/` holds shared test helpers. Use it to run CLI fixture commands with consistent Go settings.
- `registry/` is the standard-library-only runtime package used by generated code. `internal/transport/` owns Unix socket discovery, peer verification, and the paged catalog protocol shared by the CLI and runtime. `internal/shell/` owns terminal editing, expression parsing, local values, history, and completion.
- Add `examples/` for runnable integration examples and `benchmarks/` for a baseline application and its instrumented counterpart when those deliverables exist. Keep ordinary tests alongside the code they exercise.

## Runtime boundaries

- Keep package scanning, code generation, and evaluator dependencies out of the application binary. Keep the Go compiler a build-time dependency.
- Verify Linux peer credentials on both sides of a connection. Discovery also checks the authenticated process PID against the socket filename. Keep catalog pages within the encoded response budget.
- Keep invocation opt-in. Build the call index once at startup, use the compiled references, and authorize the target before decoding typed arguments. Share the call slot across listener restarts and hold it until the worker exits.
- Complete shell input from its local catalog and values. Pin the selected socket across calls, and preserve one-shot command output when adding shell protocol fields.
- Enforce permissions and request, response, and concurrency limits at the application RPC boundary. Deny native calls until explicitly allowed. Expose state as serialized snapshots through app-provided accessors.
- Recover recoverable panics at the call boundary. Pass cancellation through `context.Context` where supported. A call that outlives its deadline still occupies a slot until it returns.

## Changes and checks

Use Ponytail. Start with the smallest complete change, prefer existing code and the standard library, and add packages or dependencies when a feature needs them.

Keep tests that catch a concrete regression through the CLI, public Go API, or socket. State the behavior and the failure the test would catch. Use real fixtures for build and RPC checks and independent expected results. Avoid assertions about private call order, fixture construction, or generated formatting. Use the project-local [TDD skill](.agents/skills/tdd/SKILL.md) from [Matt Pocock's skills repository](https://github.com/mattpocock/skills/tree/main/skills/engineering/tdd) for the behavior-first approach.

Run these from the module root after changing Go code.

```sh
go test ./...
go vet ./...
go build ./...
go run ./cmd/goremote --help
```
