//go:build !ios_extension && !js

// The member's connected services for the apps (DESIGN-COMPUTE §15.3, §25). The core verifies the device's admission and
// consent before it reads the member's connection metadata: in process, or in the desktop's daemon the app is on, which
// answers the same shapes (sidecar_connections_remote.go).

package sdk

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The member's connected services for the apps, never a token. Made once per Sidecar, at Connections()'s first call;
// safe for concurrent use.
type SidecarConnections struct {
	args  *sidecarComputeArgs
	owner *Sidecar
}

// Captures the owning Sidecar under its state lock.
func newSidecarConnections(args *sidecarComputeArgs, owner *Sidecar) *SidecarConnections {
	return &SidecarConnections{args: args, owner: owner}
}

// The member's connections as a JSON array, read through the owning Sidecar while it stays open.
func (self *SidecarConnections) List() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if remote := self.remote(); remote != nil {
			return readRemoteSidecarConnections[sidecar.ConnectionStatus](self.ctx(), remote, sidecar.DaemonMethodConnectionsLs,
				&sidecar.DaemonConnectionsParams{Network: sidecarSupportNetwork(remote)})
		}
		if self.args == nil || self.args.local == nil {
			return "", ErrSidecarComputeNotBuilt
		}
		return self.listWithRead(self.args.local.ConnectionStatuses)
	})
}

// The service names and feature consent words available to the member's device, as a JSON array.
func (self *SidecarConnections) Services() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if remote := self.remote(); remote != nil {
			return readRemoteSidecarConnections[*sidecar.ServiceListedService](self.ctx(), remote, sidecar.DaemonMethodConnectionsServices,
				&sidecar.DaemonConnectionsParams{Network: sidecarSupportNetwork(remote)})
		}
		if self.args == nil || self.args.local == nil {
			return "", ErrSidecarComputeNotBuilt
		}
		return readSidecarConnectionMetadata(self, self.args.local.ConnectionServices)
	})
}

// Reads the member's connection statuses under the local owner's lifetime guard.
func (self *SidecarConnections) listWithRead(read func(context.Context) ([]sidecar.ConnectionStatus, error)) (string, error) {
	return readSidecarConnectionMetadata(self, read)
}

// Reads through the captured owner and checks it again before returning a reply or a read error.
func readSidecarConnectionMetadata[T any](connections *SidecarConnections, read func(context.Context) ([]T, error)) (string, error) {
	owner := connections.owner
	if owner == nil {
		return "", sidecar.ErrSidecarClosed
	}
	ctx := connections.args.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	checkOwner := func() error {
		owner.stateLock.Lock()
		closed := owner.closed
		owner.stateLock.Unlock()
		return sidecarConnectionsReadError(ctx, closed)
	}
	// If the final owner check has to wait, discard the earlier scope's result and retry the read once.
	for range 2 {
		if err := checkOwner(); err != nil {
			return "", err
		}
		metadata, readErr := settledSidecarConnectionRead(ctx, connections.args.local, read)
		var reply string
		if readErr == nil {
			data, err := json.Marshal(metadata)
			reply, readErr = string(data), err
		}
		if owner.stateLock.TryLock() {
			closed := owner.closed
			owner.stateLock.Unlock()
			if err := sidecarConnectionsReadError(ctx, closed); err != nil {
				return "", err
			}
			return reply, readErr
		}
	}
	if err := checkOwner(); err != nil {
		return "", err
	}
	return "", sidecar.ErrConnectionRefused
}

// A read of the app's own core, again while the network's state moves under it. An app paired with a daemon has no core:
// its read is one call, which the daemon answers.
func settledSidecarConnectionRead[T any](ctx context.Context, local *sidecar.Sidecar, read func(context.Context) (T, error)) (T, error) {
	if local == nil {
		return read(ctx)
	}
	return sidecar.SettledConnectionRead(ctx, local, read)
}

// Checks the captured public close flag before the context, which teardown can cancel later.
func sidecarConnectionsReadError(ctx context.Context, closed bool) error {
	if closed {
		return sidecar.ErrSidecarClosed
	}
	return ctx.Err()
}
