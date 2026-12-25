//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind

package sdk

// Who calls a daemon in a test: the test's own process, with nobody above it. An
// agent that runs the tests would make every caller here the agent's, whom the
// daemon refuses what is the person's alone.

import (
	"os"

	"github.com/urnetwork/sidecar"
)

func init() {
	testSidecarProcesses = &testTopProcessTable{system: sidecar.SystemProcessTable(), topPid: os.Getpid()}
}

// The system's processes with topPid's at the top, as a terminal's shell is: it has
// no starter, leads its group and its session, and has no mark.
type testTopProcessTable struct {
	system sidecar.ProcessTable
	topPid int
}

func (self *testTopProcessTable) Process(pid int) (*sidecar.ProcessInfo, error) {
	process, err := self.system.Process(pid)
	if err != nil {
		return nil, err
	}
	top, err := self.system.Process(self.topPid)
	if err != nil {
		return nil, err
	}
	if process.GroupPid == top.GroupPid {
		process.GroupPid = self.topPid
	}
	if process.SessionPid == top.SessionPid {
		process.SessionPid = self.topPid
	}
	if pid == self.topPid {
		process.ParentPid = 1
	}
	return process, nil
}

func (self *testTopProcessTable) Mark(pid int) (string, error) {
	marks, ok := self.system.(interface{ Mark(pid int) (string, error) })
	if pid == self.topPid || !ok {
		return "", nil
	}
	return marks.Mark(pid)
}
