//go:build !ios_extension && !js

// The bot's active-agent count across the member's harnesses (Q-UI-12, AN-14).

package sdk

// The local core's current active-agent count as JSON. A daemon-backed Sidecar returns ErrSidecarComputeNotBuilt.
func (self *SidecarAgents) State() (string, error) {
	return traceWithReturnError(func() (string, error) {
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			// The daemon's list can return a filtered subset of a capped card scan.
			return "", ErrSidecarComputeNotBuilt
		}
		return sidecarAgentsJson(client.State(self.ctx()))
	})
}
