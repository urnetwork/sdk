//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_harness_work_page.go -- the Harness in ur.io's page Worker (DESIGN-COMPUTE.md,
// 7.5; CO-48), as the screens' controllers read it: the core's own, in this process.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// Whether this build's core only reads the files of a member's vault: what is remembered, the
// person's instructions and the defaults of their agents. The page Worker's signs no change of
// them (sidecar's harness_instructions_browser.go).
const sidecarMemberFilesReadOnly = true

// The Worker's Harness, unavailable where its network has none.
func (self *Sidecar) pageHarness() (*sidecar.Harness, error) {
	self.stateLock.Lock()
	harness, core := self.harness, self.core
	self.stateLock.Unlock()
	if harness != nil {
		return harness, nil
	}
	if core != nil {
		if harness, err := core.Harness(); err == nil {
			return harness, nil
		}
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

// The agents that are open in the Worker's Harness.
func (self *Sidecar) openAgentStates(ctx context.Context) ([]*sidecar.HarnessAgentState, error) {
	harness, err := self.pageHarness()
	if err != nil {
		return nil, err
	}
	return harness.AgentStates(ctx), nil
}

// The work of a run that the Worker's Harness has.
func (self *Sidecar) harnessWork(agentId string, runId string) (*SidecarHarnessWork, error) {
	agent, run, err := sidecarHarnessWorkIds(agentId, runId)
	if err != nil {
		return nil, err
	}
	harness, err := self.pageHarness()
	if err != nil {
		return nil, err
	}
	work := &SidecarHarnessWork{ctx: self.ctx, harness: harness, clock: sidecar.RealClock{}, agentId: agent, runId: run}
	return work.opened()
}
