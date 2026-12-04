//go:build !ios_extension && !js

// The member's connected services for the apps (DESIGN-COMPUTE §15.3, §25). The local core verifies the device's
// admission and consent before it reads the member's connection metadata.

package sdk

import (
	"context"
	"encoding/json"
)

// The member's connected services for the apps, never a token. Made once per Sidecar, at Connections()'s first call;
// safe for concurrent use.
type SidecarConnections struct {
	// the Sidecar's ctx and backends, which its methods call
	args *sidecarComputeArgs
}

// The wrapper over args. It runs under the Sidecar's stateLock, so it only builds.
func newSidecarConnections(args *sidecarComputeArgs) *SidecarConnections {
	return &SidecarConnections{args: args}
}

// The member's connections as a JSON array. Requires the local backend while the daemon method is pending.
func (self *SidecarConnections) List() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if self.args == nil || self.args.local == nil {
			return "", ErrSidecarComputeNotBuilt
		}
		ctx := self.args.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		connections, err := self.args.local.ConnectionStatuses(ctx)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(connections)
		return string(data), err
	})
}
