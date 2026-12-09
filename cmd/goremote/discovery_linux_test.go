package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"goremote/internal/testsupport"
	"goremote/registry"
)

func testLiveDiscovery(t *testing.T, cli, app, sourceDir string, catalog []registry.Symbol) {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "gr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	socketDir := filepath.Join(base, "sockets")
	t.Setenv("GOREMOTE_RUNTIME_DIR", socketDir)
	list := func() []string {
		return strings.Fields(string(testsupport.RunCLI(t, base, cli, "ps")))
	}
	if want := []string{"PID", "APP"}; !slices.Equal(list(), want) {
		t.Fatal("discovery did not start empty")
	}

	t.Run("reject unsafe directory", func(t *testing.T) {
		dir := filepath.Join(base, "unsafe")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GOREMOTE_RUNTIME_DIR", dir)
		cmd := testsupport.CLICommand(base, app, "serve")
		if output, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(output), "mode 0700") {
			t.Fatalf("start in unsafe directory should fail: %v\n%s", err, output)
		}
	})

	t.Run("reject invalid call policy before opening a socket", func(t *testing.T) {
		for _, check := range []struct{ mode, message string }{
			{"conflict", "cannot combine"},
			{"unknown", "unknown or unsupported call target"},
		} {
			cmd := testsupport.CLICommand(base, app, "serve", check.mode)
			if output, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(output), check.message) {
				t.Fatalf("invalid option %s: %v\n%s", check.mode, err, output)
			}
		}
		if _, err := os.Stat(socketDir); !os.IsNotExist(err) {
			t.Fatalf("invalid call policies created a socket directory: %v", err)
		}
	})

	probe, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(base, "probe.sock"), Net: "unix"})
	if errors.Is(err, syscall.EPERM) {
		t.Skipf("environment prohibits Unix listeners: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	probe.Close()

	t.Run("catalog and graceful shutdown", func(t *testing.T) {
		pid, stop := startLiveFixture(t, base, app, "serve")
		path := fixtureSocket(t, socketDir, pid)
		want := []string{"PID", "APP", strconv.Itoa(pid), filepath.Base(app)}
		if got := list(); !slices.Equal(got, want) {
			t.Fatalf("ps: got %v, want %v", got, want)
		}
		got := decodeCatalog(t, testsupport.RunCLI(t, base, cli, "connect", strconv.Itoa(pid)))
		if !slices.Equal(got, catalog) {
			t.Fatalf("live catalog differs from static catalog: %+v", got)
		}
		expectCLICallFailure(t, base, cli, pid, "Count", "calls are disabled")
		stop(false)
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("socket remained after graceful shutdown: %v", err)
		}
		if got := list(); !slices.Equal(got, want[:2]) {
			t.Fatalf("ps after shutdown: %v", got)
		}
	})

	t.Run("live call policies", func(t *testing.T) {
		t.Run("read-only allowlist", func(t *testing.T) {
			pid, stop := startLiveFixture(t, base, app, "serve", "read-only")
			expectCLICallResult(t, base, cli, pid, "Count", "[42]")
			expectCLICallFailure(t, base, cli, pid, "Increment", "not allowed")
			expectCLICallResult(t, base, cli, pid, "InvocationCount", "[0]")
			expectCLICallFailure(t, base, cli, pid, "PanicCall", "function panicked")
			got := decodeCatalog(t, testsupport.RunCLI(t, base, cli, "connect", strconv.Itoa(pid)))
			if !slices.Equal(got, catalog) {
				t.Fatal("catalog changed after a panic")
			}
			stop(false)
		})
		t.Run("all supported exported calls", func(t *testing.T) {
			pid, stop := startLiveFixture(t, base, app, "serve", "all")
			expectCLICallResult(t, base, cli, pid, "Increment", "[]")
			expectCLICallResult(t, base, cli, pid, "InvocationCount", "[1]")
			stop(false)
		})
	})

	t.Run("live interactive shell", func(t *testing.T) {
		pid, stop := startLiveFixture(t, base, app, "serve", "read-only")
		project := filepath.Join(base, "workspace-project")
		if err := os.Mkdir(project, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, source := range map[string]string{
			"go.mod":     "module example.test/project/v2\n\ngo 1.26.0\n",
			"project.go": "package project\nfunc Offset() int { return 34 }\n",
		} {
			if err := os.WriteFile(filepath.Join(project, name), []byte(source), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		work := filepath.Join(base, "go.work")
		testsupport.RunCLI(t, base, "go", "work", "init", sourceDir, project)
		cmd := testsupport.CLICommand(sourceDir, cli, "shell", strconv.Itoa(pid))
		cmd.Env = append(cmd.Env, "NO_COLOR=1", "GOWORK="+work)
		terminal := testsupport.StartTerminal(t, cmd)
		terminal.Expect(t, fmt.Sprintf("Connected to %s (PID %d)", filepath.Base(app), pid))
		terminal.Expect(t, "go> ")
		terminal.Send(t, "app.Co\t")
		terminal.Expect(t, "app.Count(")
		terminal.Send(t, ")\r")
		terminal.Expect(t, "\r\n42\r\n")
		terminal.Expect(t, "go> ")
		run := func(line, want string) {
			t.Helper()
			terminal.Send(t, line+"\r")
			if want != "" {
				terminal.Expect(t, want)
			}
			terminal.Expect(t, "go> ")
		}
		run(`{ app := struct{ Count func() int }{func() int { return 7 }}; if app.Count() != 7 { panic("wrong call") } }`, "")
		run(`app.Half`, "\r\n0.5\r\n")
		run(`:type app.ByteValue`, "\r\nuint8\r\n")
		run(`:type app.AccessValue`, "\r\napp.Access\r\n")
		run(`view := app.PreviewProfile(app.Profile{User: &app.User{Name: "preview"}})`, "")
		run(`view.Name`, "\r\n\"preview\"\r\n")
		run(`view.User.Name`, "\r\n\"preview\"\r\n")
		run(`import "example.test/project/v2"`, "")
		run(`project.Offset()`, "\r\n34\r\n")
		run(`import localdep "example.test/dependency"`, "")
		run(`localdep.Identity(34)`, "\r\n34\r\n")
		run(`user, err := app.FindUser(app.User{Name: "Pedro"})`, "")
		run(`user.Name`, "\r\n\"Pedro\"\r\n")
		run(`err.Error()`, "\r\n\"partial user\"\r\n")
		run(`:type user`, "\r\napp.User\r\n")
		run(`app.FindUser("invalid")`, "cannot use")
		run(`false && func() bool { _, _ = app.FindUser(user); return true }()`, "\r\nfalse\r\n")
		run(`app.Increment()`, "not allowed")
		run(`app.InvocationCount()`, "\r\n1\r\n")
		run(`if true { _, _ = app.FindUser(user) }; next := user.Name`, "")
		run(`next`, "\r\n\"Pedro\"\r\n")
		run(`app.InvocationCount()`, "\r\n2\r\n")
		run(`app := struct{ Count func() int }{func() int { return 7 }}`, "")
		run(`app.Count()`, "\r\n7\r\n")
		run(`:reset`, "Local state reset.")
		run(`app.InvocationCount()`, "\r\n2\r\n")
		expectCLICallFailure(t, base, cli, pid, "FindUser", "function returned an error: partial user", `[{"Name":"one-shot"}]`)
		stop(true)
		terminal.Send(t, "app.Count()\r")
		terminal.Expect(t, fmt.Sprintf("Disconnected from %s (PID %d).", filepath.Base(app), pid))
		terminal.Wait(t)
	})

	t.Run("page size limits and stale endpoints", func(t *testing.T) {
		pid, stop := startLiveFixture(t, base, app, "serve", "large")
		path := fixtureSocket(t, socketDir, pid)
		oversized := dialFixtureSocket(t, path)
		var header [4]byte
		binary.BigEndian.PutUint32(header[:], (64<<10)+1)
		if _, err := oversized.Write(header[:]); err != nil {
			t.Fatal(err)
		}
		if n, err := oversized.Read(header[:]); n != 0 || err != io.EOF {
			t.Fatalf("oversized request should close its connection: read %d, %v", n, err)
		}
		oversized.Close()

		conn := dialFixtureSocket(t, path)
		defer conn.Close()
		reply := exchangeFixtureFrame(t, conn, `{"version":1,"op":"unknown"}`)
		if !strings.Contains(reply.Error, "unsupported operation") {
			t.Fatalf("expected unsupported operation error, got %q", reply.Error)
		}
		var pages int
		var catalogSize int
		for offset := 0; ; {
			reply := exchangeFixtureFrame(t, conn, fmt.Sprintf(`{"version":1,"op":"symbols","offset":%d}`, offset))
			pages++
			catalogSize += len(reply.Symbols)
			if reply.Error != "" {
				t.Fatal(reply.Error)
			}
			if reply.Next == nil {
				break
			}
			if len(reply.Symbols) == 0 || *reply.Next != offset+len(reply.Symbols) {
				t.Fatalf("invalid next offset %d at %d", *reply.Next, offset)
			}
			offset = *reply.Next
		}
		conn.Close()
		if pages < 2 || catalogSize != len(catalog)+3 {
			t.Fatalf("got %d symbols across %d pages", catalogSize, pages)
		}
		got := decodeCatalog(t, testsupport.RunCLI(t, base, cli, "connect", strconv.Itoa(pid)))
		want := slices.Clone(catalog)
		for _, name := range []string{"LargeA", "LargeB", "LargeC"} {
			want = append(want, registry.Symbol{
				PackagePath: "example.test/large", Name: name, Kind: "constant",
				Type: "string", Value: strings.Repeat("<", 60000),
			})
		}
		if !slices.Equal(got, want) {
			t.Fatalf("paged CLI catalog differs from expected catalog: got %d symbols, want %d", len(got), len(want))
		}
		stop(true)
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("expected a stale socket after abrupt exit: %v", err)
		}
		if got := list(); !slices.Equal(got, []string{"PID", "APP"}) {
			t.Fatalf("ps listed stale endpoint: %v", got)
		}
		cmd := testsupport.CLICommand(base, cli, "connect", strconv.Itoa(pid))
		if output, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(output), "no live Go Remote endpoint") {
			t.Fatalf("connect to stale PID should fail: %v\n%s", err, output)
		}
	})

	t.Run("verify endpoint identity", func(t *testing.T) {
		fake := filepath.Join(socketDir, fmt.Sprintf("%d-0000000000000000.sock", os.Getpid()+1))
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: fake, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		if err := os.Chmod(fake, 0o600); err != nil {
			t.Fatal(err)
		}
		// A plausible hello must still be rejected if the kernel reports a different PID.
		done := make(chan struct{})
		go func() {
			defer close(done)
			conn, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(time.Second))
			var header [4]byte
			if _, err := io.ReadFull(conn, header[:]); err != nil {
				return
			}
			if _, err := io.CopyN(io.Discard, conn, int64(binary.BigEndian.Uint32(header[:]))); err != nil {
				return
			}
			body := fmt.Sprintf(`{"version":1,"process":{"pid":%d,"name":"forged"}}`, os.Getpid()+1)
			binary.BigEndian.PutUint32(header[:], uint32(len(body)))
			conn.Write(append(header[:], body...))
		}()
		if got := list(); !slices.Equal(got, []string{"PID", "APP"}) {
			t.Fatalf("ps listed endpoint with forged PID: %v", got)
		}
		listener.Close()
		<-done
	})
}

func expectCLICallResult(t *testing.T, dir, cli string, pid int, name, want string) {
	t.Helper()
	got := testsupport.RunCLI(t, dir, cli, "call", strconv.Itoa(pid), "example.test/app."+name, "[]")
	if strings.TrimSpace(string(got)) != want {
		t.Fatalf("%s returned %s, want %s", name, got, want)
	}
}

func expectCLICallFailure(t *testing.T, dir, cli string, pid int, name, message string, args ...string) {
	t.Helper()
	if len(args) == 0 {
		args = []string{"[]"}
	}
	cmd := testsupport.CLICommand(dir, cli, "call", strconv.Itoa(pid), "example.test/app."+name, args[0])
	var stderr strings.Builder
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err == nil || len(output) != 0 || !strings.Contains(stderr.String(), message) {
		t.Fatalf("%s: got %v, stdout %q, stderr %q", name, err, output, stderr.String())
	}
}

func startLiveFixture(t *testing.T, dir, app string, args ...string) (int, func(kill bool)) {
	t.Helper()
	cmd := testsupport.CLICommand(dir, app, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ready := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		ready <- strings.TrimSpace(line)
	}()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() { cmd.Process.Kill() })
	select {
	case line := <-ready:
		if line != "ready" {
			t.Fatalf("fixture did not start: %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for fixture")
	}
	return cmd.Process.Pid, func(kill bool) {
		t.Helper()
		if kill {
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
		} else if err := stdin.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-exited:
			if err != nil && !kill {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out stopping fixture")
		}
	}
}

func fixtureSocket(t *testing.T, dir string, pid int) string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, fmt.Sprintf("%d-*.sock", pid)))
	if err != nil || len(paths) != 1 {
		t.Fatalf("expected one socket for PID %d: %v, %v", pid, paths, err)
	}
	return paths[0]
}

func dialFixtureSocket(t *testing.T, path string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return conn
}

func exchangeFixtureFrame(t *testing.T, conn net.Conn, request string) struct {
	Symbols []json.RawMessage
	Next    *int
	Error   string
} {
	t.Helper()
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(request)))
	if _, err := conn.Write(append(header[:], request...)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		t.Fatal(err)
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > 1<<20 {
		t.Fatalf("invalid response size: %d", size)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(conn, body); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Symbols []json.RawMessage
		Next    *int
		Error   string
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}
