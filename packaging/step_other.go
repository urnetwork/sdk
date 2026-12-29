// SPDX-License-Identifier: MPL-2.0

//go:build !unix

package main

import "os/exec"

// processGroup is a command alone where processes have no groups.
type processGroup struct{ cmd *exec.Cmd }

func startProcessGroup(cmd *exec.Cmd) (*processGroup, error) {
	return &processGroup{cmd}, cmd.Start()
}

func (group *processGroup) release() {}

func (group *processGroup) kill() { group.cmd.Process.Kill() }

func (group *processGroup) list() string { return "  " + group.cmd.String() + "\n" }
