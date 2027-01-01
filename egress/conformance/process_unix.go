//go:build unix

// Keep the launcher and its descendants in a group owned by this run.

package main

import (
	"os/exec"
	"syscall"
)

// Signal only the launcher during the check. A failed run must also reap
// workers left behind by a launcher that did not forward the signal.
func ownCommand(cmd *exec.Cmd) func() {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
