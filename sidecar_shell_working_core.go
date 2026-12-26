//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// Tells whether an agent is at work on any of the person's devices, and whether one waits for the person, until the
// answer is called, which waits for a call that runs.
func sidecarShellWatchAgents(local *sidecar.Sidecar, changed sidecarShellWorkingChanged) func() {
	told := sidecar.AgentsWorking{}
	return local.WatchAgentsWorking(func(now sidecar.AgentsWorking) {
		if now.Working != told.Working {
			changed.bot(now.Working)
		}
		if now.NeedsYou != told.NeedsYou {
			changed.botNeedsYou(now.NeedsYou)
		}
		told = now
	})
}
