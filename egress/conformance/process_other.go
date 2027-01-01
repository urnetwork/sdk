//go:build !unix

// Preserve the single process fallback on systems without unix process groups.

package main

import "os/exec"

// Discard the command if a conformance check fails.
func ownCommand(cmd *exec.Cmd) func() {
	return func() {
		_ = cmd.Process.Kill()
	}
}
