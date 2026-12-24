//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// Tells whether an agent is at work on any of the person's devices until the answer is called, which waits for a call
// that runs.
func sidecarShellWatchAgents(local *sidecar.Sidecar, changed func(working bool)) func() {
	return local.WatchAgentsWorking(changed)
}
