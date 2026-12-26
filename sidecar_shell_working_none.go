//go:build !ios_extension && sidecar_http && !js

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// The core of this build has no agents.
func sidecarShellWatchAgents(local *sidecar.Sidecar, changed sidecarShellWorkingChanged) func() {
	return func() {}
}
