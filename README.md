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
