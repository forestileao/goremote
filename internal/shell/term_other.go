//go:build !linux

package shell

import (
	"errors"
	"os/exec"
)

func isTerminal(any) bool { return false }

func rawTerminal(any) (func(), error) { return nil, errors.New("interactive shell requires Linux") }
func terminalWidth(any) int           { return 80 }
func terminalInputReady(any) bool     { return false }

func setWorkerProcessGroup(*exec.Cmd)      {}
func killWorkerProcessGroup(cmd *exec.Cmd) { _ = cmd.Process.Kill() }
