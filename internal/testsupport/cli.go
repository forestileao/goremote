// Package testsupport provides shared helpers for Go Remote tests.
package testsupport

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// RunCLI runs a command in a fixture directory and fails the test on a nonzero exit.
func RunCLI(t testing.TB, dir, executable string, args ...string) []byte {
	t.Helper()
	output, err := CLICommand(dir, executable, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", executable, strings.Join(args, " "), err, output)
	}
	return output
}

// CLICommand prepares a fixture command for tests that need to inspect its exit.
func CLICommand(dir, executable string, args ...string) *exec.Cmd {
	cmd := exec.Command(executable, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-buildvcs=false", "CGO_ENABLED=0")
	return cmd
}
