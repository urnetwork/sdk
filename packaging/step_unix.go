// SPDX-License-Identifier: MPL-2.0

//go:build unix

package main

import (
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
)

// processGroup is a command with everything it starts.
type processGroup struct {
	id      int
	signals chan os.Signal
}

// startProcessGroup starts a command in a group of its own, so that its end can
// include the tools it started. An interrupted packaging program takes the
// group with it, as it would without one.
func startProcessGroup(cmd *exec.Cmd) (*processGroup, error) {
	group := &processGroup{signals: make(chan os.Signal, 1)}
	signal.Notify(group.signals, syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		group.release()
		return nil, err
	}
	group.id = cmd.Process.Pid
	go func() {
		if received, ok := <-group.signals; ok {
			group.kill()
			signal.Reset(received)
			syscall.Kill(os.Getpid(), received.(syscall.Signal))
		}
	}()
	return group, nil
}

func (group *processGroup) release() {
	signal.Stop(group.signals)
	close(group.signals)
}

func (group *processGroup) kill() { syscall.Kill(-group.id, syscall.SIGKILL) }

// list has one line for each process: its id, its running time and its command.
func (group *processGroup) list() string {
	rows, err := exec.Command("ps", "-axo", "pgid=,pid=,etime=,command=").Output()
	if err != nil {
		return "  ps: " + err.Error() + "\n"
	}
	list := ""
	for row := range strings.Lines(string(rows)) {
		id, process, _ := strings.Cut(strings.TrimSpace(row), " ")
		if id == strconv.Itoa(group.id) {
			list += "  " + strings.TrimSpace(process) + "\n"
		}
	}
	return list
}
