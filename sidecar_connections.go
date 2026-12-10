//go:build !ios_extension && !js

// The member's connected services for the apps (DESIGN-COMPUTE §15.3, §25). The local core verifies the device's
// admission and consent before it reads the member's connection metadata.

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

// The member's connections as a JSON array, read through the owning local Sidecar while it stays open.
func (self *SidecarConnections) List() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if self.args == nil || self.args.local == nil {
			return "", ErrSidecarComputeNotBuilt
		}
		return self.listWithRead(self.args.local.ConnectionStatuses)
	})
}

// The service names and feature consent words available to the member's local device, as a JSON array.
func (self *SidecarConnections) Services() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if self.args == nil || self.args.local == nil {
			return "", ErrSidecarComputeNotBuilt
		}
		return readSidecarConnectionMetadata(self, self.args.local.ConnectionServices)
	})
}

// Returns a JSON array of permitted service choices on this local device. Each row has id, name and features as in
// Services, policy_version for the common signed policy, and a disclosure with id, version, revision, locale, summary,
// exposed and private. The locale is the actual tag of the verified plain text, including any fallback.
// A verified empty catalogue returns []. Browsing records no disclosure act.
func (self *SidecarConnections) ServicesWithDisclosures(locale string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if self.args == nil || self.args.local == nil {
			return "", ErrSidecarComputeNotBuilt
		}
		return readSidecarConnectionMetadata(self, func(ctx context.Context) ([]*sidecar.ConnectionServiceWithDisclosure, error) {
			return self.args.local.ConnectionServicesWithDisclosures(ctx, locale)
		})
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
		metadata, readErr := read(ctx)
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

// Checks the captured public close flag before the context, which teardown can cancel later.
func sidecarConnectionsReadError(ctx context.Context, closed bool) error {
	if closed {
		return sidecar.ErrSidecarClosed
	}
	return ctx.Err()
}
