package testsupport

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Terminal runs a command under a Linux pseudoterminal.
type Terminal struct {
	file *os.File
	done chan struct{}
	err  error
	read []byte
	log  bytes.Buffer
}

// StartTerminal attaches stdin, stdout and stderr to the same terminal.
func StartTerminal(t testing.TB, cmd *exec.Cmd) *Terminal {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.EPERM) {
		t.Skipf("pseudoterminals are unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	master := os.NewFile(uintptr(fd), "ptmx")
	t.Cleanup(func() { master.Close() })
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer slave.Close()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pty := &Terminal{file: master, done: make(chan struct{})}
	go func() {
		pty.err = cmd.Wait()
		close(pty.done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-pty.done
	})
	return pty
}

// Send writes keys to the interactive command.
func (p *Terminal) Send(t testing.TB, keys string) {
	t.Helper()
	if _, err := p.file.WriteString(keys); err != nil {
		t.Fatal(err)
	}
}

// Expect reads terminal output through the next occurrence of text.
func (p *Terminal) Expect(t testing.TB, text string) {
	t.Helper()
	needle := []byte(text)
	if err := p.file.SetReadDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for {
		if index := bytes.Index(p.read, needle); index >= 0 {
			p.read = p.read[index+len(needle):]
			return
		}
		var buffer [4096]byte
		n, err := p.file.Read(buffer[:])
		p.read = append(p.read, buffer[:n]...)
		p.log.Write(buffer[:n])
		if err != nil {
			t.Fatalf("terminal waiting for %q: %v\ntranscript: %q", text, err, p.log.String())
		}
	}
}

// Transcript returns the bytes read so far.
func (p *Terminal) Transcript() string { return p.log.String() }

// Wait verifies that the interactive command exited successfully.
func (p *Terminal) Wait(t testing.TB) {
	t.Helper()
	select {
	case <-p.done:
		if p.err != nil {
			t.Fatalf("terminal command: %v\ntranscript: %q", p.err, p.log.String())
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("terminal command did not exit\ntranscript: %q", p.log.String())
	}
}
