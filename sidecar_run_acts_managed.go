//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// See SidecarHarness.sendManaged.
func (self *SidecarHarness) runActManaged(agentId string, act string, ofId string) (bool, *sidecar.HarnessRunActReply, error) {
	self.stateLock.Lock()
	state := self.managed
	self.stateLock.Unlock()
	if state == nil {
		return false, nil, nil
	}
	return self.caller().runAct(agentId, act, ofId)
}
