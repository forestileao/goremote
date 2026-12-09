# Go Remote

Discover symbols and call enabled functions in a running Go application. Inspired by Elixir's Remote IEx. Requires Linux and Go 1.26+.

## Quick start

Install the CLI from this checkout.

```sh
go install ./cmd/goremote
```

From your application's module, add Go Remote.

```sh
go mod edit -require=goremote@v0.0.0
go mod edit -replace=goremote=/path/to/goremote
```

Import `goremote` and add this to `main`. Replace the example name with a function your app declares read-only.

```go
listener, err := goremote.Start(goremote.WithReadOnlyCalls("example.com/myapp/math.Add"))
if err != nil {
    log.Fatal(err)
}
defer listener.Close()
```

`Start()` enables discovery. `WithAllExportedCalls()` also enables supported exported functions that may change application state.

```sh
goremote build -o myapp .
./myapp
```

In another terminal as the same Linux user, replace `4210` with the PID from `goremote ps`.

```sh
goremote ps
goremote connect 4210
goremote call 4210 example.com/myapp/math.Add '[2,3]'  # [5]
```

Use `goremote symbols .` to list symbols at build time.

Run `goremote` or `goremote shell 4210` for an interactive Go session. Use
Tab to complete names, Ctrl+R to search history, and `h()` to list the shell
commands. Set `NO_COLOR=1` to disable color.

Enter this at the prompt.

```text
go> false == true
false
go> 1 + 34
35
go> n := 35
go> n += 5
go> n
40
go> :type n
int
go> :quit
```

Imports resolve from the CLI's working directory using Go's module and
workspace settings. An explicit alias such as
`import localmath "example.com/myapp/math"` loads the package locally while
`math` still points at the running application. Live calls use typed JSON
snapshots and preserve trailing application errors and partial results.
Rebuild older listeners to enable typed calls. The transport checks a 1 MiB
budget before decoding arguments and encoding results.

Ctrl+C clears unfinished input or interrupts evaluation. If the worker must
be terminated, the next prompt starts with fresh local state and keeps the
attachment and history. `:reset` also starts a fresh local session. A live
application call that continues after cancellation holds its call slot until
it returns. The worker has a 128 MiB Go heap target. Use an OS limit for a
hard memory ceiling. Source imports support pure Go packages. iXGo can
reject method calls on values created before the method was declared.
