package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"goremote/internal/testsupport"
	"goremote/internal/transport"
)

func TestShellTerminal(t *testing.T) {
	t.Run("editing, colors and interruption", func(t *testing.T) {
		pty := fixtureTerminal(t, "one", "TERM=xterm", "NO_COLOR=")
		pty.Expect(t, "Connected to \x1b[36mdemo\x1b[0m (PID 4210)")
		pty.Expect(t, "\x1b[36mgo> \x1b[0m")
		pty.Send(t, "users.\t\t\t")
		pty.Expect(t, "\x1b[36mgo> \x1b[0musers.\r\nActiveUser [var]")
		pty.Expect(t, "DefaultName [const]")
		pty.Expect(t, "User [type]")
		pty.Expect(t, "\x1b[36mgo> \x1b[0musers.")
		pty.Send(t, "FindB\t")
		pty.Expect(t, "users.FindByID(")
		pty.Send(t, "42)\r")
		pty.Expect(t, "\x1b[32m\"Pedro\"\x1b[0m")
		if got := strings.Count(pty.Transcript(), "FindAll("); got != 1 {
			t.Fatalf("repeated Tab printed the same completion list %d times", got)
		}
		if !strings.Contains(pty.Transcript(), "FindAll(id int64)") {
			t.Fatal("completion omitted the cached signature")
		}
		pty.Expect(t, "go> ")
		pty.Send(t, "users.FindB(42)\x1b[D\x1b[D\x1b[D\x1b[D\t")
		pty.Expect(t, "users.FindByID(42)")
		pty.Send(t, "\r")
		pty.Expect(t, "\x1b[32m\"Pedro\"\x1b[0m")
		pty.Expect(t, "go> ")
		pty.Send(t, "\x1b[A")
		pty.Expect(t, "users.FindByID(42)")
		pty.Send(t, "\x03")
		pty.Expect(t, "^C")
		pty.Expect(t, "go> ")
		pty.Send(t, "\x12FindByID")
		pty.Expect(t, "(reverse search)")
		pty.Expect(t, "FindByID → users.FindByID(42)")
		pty.Send(t, "\x03")
		pty.Expect(t, "^C")
		pty.Expect(t, "go> ")
		pty.Send(t, "user, err := users.FindByID(\r")
		pty.Expect(t, "... ")
		pty.Send(t, "42)\r")
		pty.Expect(t, "go> ")
		pty.Send(t, "err\r")
		pty.Expect(t, "\x1b[33mnil\x1b[0m")
		pty.Expect(t, "go> ")
		pty.Send(t, "user.N\t")
		pty.Expect(t, "user.Name")
		pty.Send(t, "\r")
		pty.Expect(t, "\x1b[32m\"Pedro\"\x1b[0m")
		pty.Expect(t, "go> ")
		pty.Send(t, "users.FindByID(1)\r")
		pty.Expect(t, "waiting for cancellation")
		pty.Send(t, "\x03")
		pty.Expect(t, "\x1b[31mInterrupted\x1b[0m")
		pty.Expect(t, "go> ")
		pty.Send(t, "user.Name\r")
		pty.Expect(t, "\x1b[32m\"Pedro\"\x1b[0m")
		pty.Expect(t, "go> ")
		pty.Send(t, "\x04")
		pty.Wait(t)
	})

	t.Run("picker and NO_COLOR", func(t *testing.T) {
		pty := fixtureTerminal(t, "two", "TERM=xterm", "NO_COLOR=1")
		pty.Expect(t, "2. other (PID 4211)")
		pty.Expect(t, "App> ")
		pty.Send(t, "9\r")
		pty.Expect(t, "Choose a number from 1 to 2.")
		pty.Expect(t, "App> ")
		pty.Send(t, "2\r")
		pty.Expect(t, "Connected to other (PID 4211)")
		pty.Expect(t, "go> ")
		pty.Send(t, "missing\r")
		pty.Expect(t, "input:1:1: undefined: missing")
		pty.Expect(t, "go> ")
		pty.Send(t, ":quit\r")
		pty.Wait(t)
		if ansiStyling.MatchString(pty.Transcript()) {
			t.Fatal("NO_COLOR terminal contained color styling")
		}
	})

	t.Run("older listener", func(t *testing.T) {
		pty := fixtureTerminal(t, "old", "TERM=xterm", "NO_COLOR=1")
		pty.Expect(t, "go> ")
		pty.Send(t, "packages()\r")
		pty.Expect(t, usersPath)
		pty.Expect(t, "go> ")
		pty.Send(t, "1 + 34\r")
		pty.Expect(t, "\r\n35\r\n")
		pty.Expect(t, "go> ")
		pty.Send(t, "users.FindByID(42)\r")
		pty.Expect(t, "upgrade the attached Go Remote listener")
		pty.Expect(t, "go> ")
		pty.Send(t, ":quit\r")
		pty.Wait(t)
	})

	t.Run("lost target ends the shell", func(t *testing.T) {
		pty := fixtureTerminal(t, "one", "TERM=xterm", "NO_COLOR=1")
		pty.Expect(t, "go> ")
		pty.Send(t, "users.FindByID(404)\r")
		pty.Expect(t, "Disconnected from demo (PID 4210).")
		pty.Wait(t)
	})

	t.Run("dumb and redirected output", func(t *testing.T) {
		pty := fixtureTerminal(t, "one", "TERM=dumb", "NO_COLOR=")
		pty.Expect(t, "Connected to demo (PID 4210)")
		pty.Expect(t, "go> ")
		pty.Send(t, "false == true\r")
		pty.Expect(t, "\r\nfalse\r\n")
		pty.Expect(t, "go> ")
		pty.Send(t, "\x04")
		pty.Wait(t)
		if ansiStyling.MatchString(pty.Transcript()) {
			t.Fatal("TERM=dumb terminal contained color styling")
		}
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "xterm")
		redirected, err := os.CreateTemp(t.TempDir(), "output")
		if err != nil {
			t.Fatal(err)
		}
		defer redirected.Close()
		if colorsFor(redirected) {
			t.Fatal("file output enabled color")
		}
	})
}

func TestGoPrompt(t *testing.T) {
	pty := fixtureTerminal(t, "one", "TERM=xterm", "NO_COLOR=1")
	pty.Expect(t, "go> ")
	pty.Send(t, "false == true\r")
	pty.Expect(t, "\r\nfalse\r\n")
	pty.Expect(t, "go> ")
	pty.Send(t, "1 + 34\r")
	pty.Expect(t, "\r\n35\r\n")
	pty.Expect(t, "go> ")
	pty.Send(t, "n := 1; n++\r")
	pty.Expect(t, "go> ")
	pty.Send(t, "var copied = n\r")
	pty.Expect(t, "go> ")
	pty.Send(t, "copied\r")
	pty.Expect(t, "\r\n2\r\n")
	pty.Expect(t, "go> ")
	pty.Send(t, "pointer := &n\r")
	pty.Expect(t, "go> ")
	pty.Send(t, "*pointer = 42\r")
	pty.Expect(t, "go> ")
	prefix := "n = 0; /*"
	paste := prefix + strings.Repeat("x", maxInputBytes-len(prefix)-2) + "*/; n = -1"
	pty.Send(t, "\x1b[200~"+paste+"\x1b[201~\r")
	pty.Expect(t, "input exceeds 64 KiB")
	pty.Expect(t, "go> ")
	pty.Send(t, "n\r")
	pty.Expect(t, "\r\n42\r\n")
	pty.Expect(t, "go> ")
	pty.Send(t, "\x1b[200~if n == 42 {\n n += 1\n}\nn++\x1b[201~\r")
	pty.Expect(t, "go> ")
	pty.Send(t, "max(n, poi\t")
	pty.Expect(t, "max(n, pointer")
	pty.Send(t, "\x03")
	pty.Expect(t, "go> ")
	pty.Send(t, "n\r")
	pty.Expect(t, "\r\n44\r\n")
	pty.Expect(t, "go> ")
	pty.Send(t, ":type pointer\r")
	pty.Expect(t, "\r\n*int\r\n")
	pty.Expect(t, "go> ")
	pty.Send(t, "v()\r")
	pty.Expect(t, "\r\n44\r\n")
	pty.Expect(t, "go> ")
	pty.Send(t, "println(\"blocking\"); for {}\r")
	pty.Expect(t, "\r\nblocking\r\n")
	pty.Send(t, "\x03")
	pty.Expect(t, "Local variables were cleared")
	pty.Expect(t, "go> ")
	pty.Send(t, "n\r")
	pty.Expect(t, "undefined: n")
	pty.Expect(t, "go> ")
	pty.Send(t, "3 * 7\r")
	pty.Expect(t, "\r\n21\r\n")
	pty.Expect(t, "go> ")
	pty.Send(t, ":reset\r")
	pty.Expect(t, "Local state reset.")
	pty.Expect(t, "go> ")
	pty.Send(t, "\x12"+"3 * 7")
	pty.Expect(t, "3 * 7 → 3 * 7")
	pty.Send(t, "\x03")
	pty.Expect(t, "go> ")
	pty.Send(t, ":quit\r")
	pty.Wait(t)
}

func TestShellPackageLookupLeavesModuleFilesAlone(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "dep"), 0o700); err != nil {
		t.Fatal(err)
	}
	const original = "module example.test/shelltest\n\ngo 1.26.0\n\nreplace example.test/missing => ./dep\n"
	for name, data := range map[string]string{
		"go.mod":     original,
		"main.go":    "package shelltest\nimport _ \"example.test/missing\"\n",
		"dep/go.mod": "module example.test/missing\n\ngo 1.26.0\n",
		"dep/dep.go": "package missing\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestShellFixtureProcess$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOREMOTE_TERMINAL_FIXTURE=one", "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off", "NO_COLOR=1")
	pty := testsupport.StartTerminal(t, cmd)
	pty.Expect(t, "go> ")
	pty.Send(t, "le\t")
	pty.Expect(t, "len(")
	pty.Send(t, "\x03")
	pty.Expect(t, "go> ")
	pty.Send(t, "import \"example.test/missing\"\r")
	pty.Expect(t, "not required")
	pty.Expect(t, "go> ")
	pty.Send(t, ":quit\r")
	pty.Wait(t)
	got, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil || string(got) != original {
		t.Fatalf("completion or import modified go.mod: %s, %v", got, err)
	}
}

func TestGoControlFlowAndMethods(t *testing.T) {
	pty := fixtureTerminal(t, "one", "TERM=xterm", "NO_COLOR=1")
	pty.Expect(t, "go> ")
	for _, check := range []struct{ input, want string }{
		{"1.0 / 3", "1/3"},
		{"type Counter struct{ Value int }", ""},
		{"func (c Counter) Double() int { return 2*c.Value }", ""},
		{"counter := Counter{Value: 3}", ""},
		{"counter.Double()", "6"},
		{"counter.Value = 7", ""},
		{"type Doubler interface{ Double() int }", ""},
		{"func double(d Doubler) int { return d.Double() }", ""},
		{"double(counter)", "14"},
		{"ch := make(chan int, 1)", ""},
		{"go func() { ch <- 15 }()", ""},
		{"<-ch", "15"},
		{"select { case ch <- 4: default: }", ""},
		{"<-ch", "4"},
	} {
		pty.Send(t, check.input+"\r")
		if check.want != "" {
			pty.Expect(t, "\r\n"+check.want+"\r\n")
		}
		pty.Expect(t, "go> ")
	}
	pty.Send(t, ":quit\r")
	pty.Wait(t)
}

var ansiStyling = regexp.MustCompile("\x1b\\[[0-9;]*m")

func fixtureTerminal(t *testing.T, mode string, env ...string) *testsupport.Terminal {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestShellFixtureProcess$")
	cmd.Env = append(append(os.Environ(), "GOREMOTE_TERMINAL_FIXTURE="+mode), env...)
	return testsupport.StartTerminal(t, cmd)
}

func TestShellFixtureProcess(t *testing.T) {
	mode := os.Getenv("GOREMOTE_TERMINAL_FIXTURE")
	if mode == "" {
		return
	}
	app := App{
		Process: transport.Process{PID: 4210, Name: "demo"},
		Catalog: func(context.Context) ([]transport.CatalogEntry, error) { return testCatalog(), nil },
		Describe: func(_ context.Context, symbol string) (*transport.Signature, error) {
			if symbol != usersPath+".FindByID" {
				return nil, errors.New("unexpected symbol")
			}
			const id = "__goremoteType00000000000000000000000000000000"
			return &transport.Signature{
				Args: []string{"int"}, Results: []string{id}, HasError: true,
				Types: []transport.Snapshot{{ID: id, Path: usersPath, Name: "User", Layout: "struct { Name string }"}},
			}, nil
		},
		Call: func(ctx context.Context, symbol string, args json.RawMessage) (json.RawMessage, error) {
			if symbol != usersPath+".FindByID" {
				return nil, errors.New("unexpected symbol")
			}
			if string(args) == "[1]" {
				fmt.Fprintln(os.Stdout, "waiting for cancellation")
				<-ctx.Done()
				return nil, ctx.Err()
			}
			if string(args) == "[404]" {
				return nil, transport.ErrDisconnected
			}
			return json.RawMessage(`[{"Name":"Pedro"}]`), nil
		},
	}
	if mode == "old" {
		app.Describe = nil
	}

	apps := []App{app}
	if mode == "two" {
		app.Process = transport.Process{PID: 4211, Name: "other"}
		apps = append(apps, app)
	}
	if err := Run(t.Context(), os.Stdin, os.Stdout, os.Stderr, apps); err != nil {
		t.Fatal(err)
	}
}

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == WorkerArg {
		if err := WorkerMain(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}
