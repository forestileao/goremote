# Go Remote

Open a Go shell against a running application. Inspect its exported symbols,
evaluate Go expressions, and call the functions your application enables.

**Requires Linux and Go 1.26 or newer.**

## Quick start

### 1. Get Go Remote

Clone the release source for your application's Go module.

```sh
git clone --branch v0.1.0 https://github.com/forestileao/goremote.git
export GOREMOTE_DIR="$(cd goremote && pwd)"
```

**Install the Linux x86-64 binary.** Download `goremote_linux_amd64.tar.gz` and
its `.sha256` file, then run these commands from your download directory.
[Go Remote v0.1.0 release](https://github.com/forestileao/goremote/releases/tag/v0.1.0)

```sh
mkdir -p "$HOME/.local/bin"
sha256sum -c goremote_linux_amd64.tar.gz.sha256 &&
  tar -xzf goremote_linux_amd64.tar.gz -C "$HOME/.local/bin" goremote
export PATH="$HOME/.local/bin:$PATH"
```

**Build the CLI from source.** Use the checkout above.

```sh
(cd "$GOREMOTE_DIR" && go install ./cmd/goremote)

go_bin="$(go env GOBIN)"
export PATH="${go_bin:-$(go env GOPATH | cut -d: -f1)/bin}:$PATH"
```

### 2. Add Go Remote to your application

Run the following command from the directory containing your application's
`go.mod`. To try the demo in a fresh module, run
`mkdir goremote-demo && cd goremote-demo && go mod init example.com/demo` first.

```sh
go mod edit -require=goremote@v0.0.0 -replace="goremote=$GOREMOTE_DIR"
```

In an existing app, import `goremote` and add the `Start` and `Close` calls to
`main`. Pass the full import path and name of each exported function you want
to enable. For the demo, save this complete program as `main.go`.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"

	"goremote"
)

func Add(a, b int) int { return a + b }

func main() {
	listener, err := goremote.Start(
		goremote.WithReadOnlyCalls("example.com/demo.Add"),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer listener.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fmt.Printf("Demo running (PID %d)\n", os.Getpid())
	<-ctx.Done()
}
```

### 3. Build and run your app

```sh
go mod tidy
goremote build -o demo .
./demo
```

`goremote build` compiles the app with a symbol catalog. If your main package
lives in a subdirectory, pass its path in place of `.`, for example
`goremote build -o server ./cmd/server`.

### 4. Attach the shell

In a second terminal, use the same Linux user and make sure `goremote` is on
your `PATH`. Leave the app running in the first terminal.

```sh
goremote ps
goremote
```

Pick the demo if several apps are listed. For a direct connection, use
`goremote shell PID` with the PID shown by `goremote ps`.

```text
go> demo.Add(2, 3)
5
go> total := demo.Add(10, 20)
go> total * 2
60
go> :quit
```

Press Tab to complete names, use Ctrl+R to search history, or enter `h()` for
shell help. `:reset` clears your local Go variables and keeps the attachment.
Stop the demo with Ctrl+C in the first terminal.

## Working with your own app

- Run `goremote symbols ./cmd/server` to find the full package path for a function.
  Inside the shell, `packages()` shows the shorter aliases you can type at the prompt.
- Use `goremote.Start()` for discovery alone. `WithReadOnlyCalls` enables the
  functions you name. Each function runs inside your app, so its implementation
  determines what it can read or change.
- To import a package for local evaluation, start the CLI from your project
  directory. Use an explicit alias such as `import localmath "example.com/myapp/math"`
  to distinguish local code from the live `math` alias.

| Command | Use it to |
| --- | --- |
| `goremote symbols .` | Inspect the catalog for a main package before you build. |
| `goremote connect PID` | Print a running app's symbol catalog as JSON. |
| `goremote call PID example.com/demo.Add '[2,3]'` | Call once from a script and print `[5]`. |

If the app is missing from `goremote ps`, check that it reached `goremote.Start`
and that the app and CLI run under the same user. If you set
`GOREMOTE_RUNTIME_DIR`, use the same value in both terminals. If the shell asks
for a listener upgrade, rebuild and restart the app from the current checkout.

## License

[MIT](LICENSE)
