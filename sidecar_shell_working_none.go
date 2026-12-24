//go:build !ios_extension && sidecar_http && !js

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// The core of this build has no agents.
func sidecarShellWatchAgents(local *sidecar.Sidecar, changed func(working bool)) func() {
	return func() {}
}
