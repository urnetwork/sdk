//go:build !ios_extension && !js

// The member's connected services for the apps (DESIGN-COMPUTE §15.3, §25). The core, in this process or in `ur
// daemon`, verifies the device's admission and consent before it reads the member's connection metadata.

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

// The member's connections as a JSON array, read while the owning Sidecar stays open.
func (self *SidecarConnections) List() (string, error) {
	return traceWithReturnError(func() (string, error) {
		local, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			return self.listWithRead(func(ctx context.Context) ([]sidecar.ConnectionStatus, error) {
				return sidecarConnectionsRemoteRead[sidecar.ConnectionStatus](ctx, remote, sidecar.DaemonMethodConnectionsStatuses,
					&sidecar.DaemonConnectionsParams{Network: sidecarSupportNetwork(remote)})
			})
		}
		return self.listWithRead(local.ConnectionStatuses)
	})
}

// The service names and feature consent words the member can choose from, as a JSON array.
func (self *SidecarConnections) Services() (string, error) {
	return traceWithReturnError(func() (string, error) {
		local, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			return readSidecarConnectionMetadata(self, func(ctx context.Context) ([]json.RawMessage, error) {
				return sidecarConnectionsRemoteServices(ctx, remote)
			})
		}
		return readSidecarConnectionMetadata(self, local.ConnectionServices)
	})
}

// The backend a read goes to: a local core, or the daemon.
func (self *SidecarConnections) backend() (*sidecar.Sidecar, sidecarBackend, error) {
	switch {
	case self.args == nil:
		return nil, nil, ErrSidecarComputeNotBuilt
	case self.args.local != nil:
		return self.args.local, nil, nil
	case self.args.remote != nil:
		return nil, self.args.remote, nil
	}
	return nil, nil, ErrSidecarComputeNotBuilt
}

// The core's errors a read can answer, which a daemon sends as text.
var sidecarConnectionsReadErrors = []error{
	sidecar.ErrSidecarNoIdentity,
	sidecar.ErrConnectionRefused,
	sidecar.ErrConnectionInvalid,
	sidecar.ErrComputePolicyUnread,
	sidecar.ErrComputeDisclosurePolicyUnavailable,
	sidecar.ErrComputeComponentUnavailable,
}

// One read over the daemon, its rows and its refusal the ones the core gives in process.
func sidecarConnectionsRemoteRead[T any](ctx context.Context, remote sidecarBackend, method string, params any) ([]T, error) {
	var rows []T
	if err := sidecarRemoteCall(ctx, remote, method, params, false, &rows); err != nil {
		return nil, sidecarRemoteKnown(err, sidecarConnectionsReadErrors...)
	}
	return rows, nil
}

// connections.services, which answers a refusal as a code where the other reads answer an error.
func sidecarConnectionsRemoteServices(ctx context.Context, remote sidecarBackend) ([]json.RawMessage, error) {
	var answer json.RawMessage
	params := &sidecar.DaemonConnectionsParams{Network: sidecarSupportNetwork(remote)}
	if err := sidecarRemoteCall(ctx, remote, sidecar.DaemonMethodConnectionsServices, params, false, &answer); err != nil {
		return nil, err
	}
	reply := &sidecar.DaemonConnectionRefusalReply{}
	if json.Unmarshal(answer, reply) == nil && reply.Refusal != nil {
		for _, known := range sidecarConnectionsReadErrors {
			if sidecar.ConnectionRefusalCode(known) == reply.Refusal.Code {
				return nil, known
			}
		}
		return nil, sidecar.ErrConnectionRefused
	}
	rows := []json.RawMessage{}
	if err := json.Unmarshal(answer, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// Reads the member's connection statuses under the owner's lifetime guard.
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
