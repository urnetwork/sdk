//go:build !ios_extension && !js

// The member's connected services for the apps (DESIGN-COMPUTE §15.3, §25). The core verifies the device's admission and
// consent before it reads the member's connection metadata: in this process, or in the `ur daemon` the app is on, which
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
				return sidecarConnectionsRemoteRead[json.RawMessage](ctx, remote, sidecar.DaemonMethodConnectionsServices,
					&sidecar.DaemonConnectionsParams{Network: sidecarSupportNetwork(remote)})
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

// One read over the daemon, its rows and its refusal the ones the core gives in process: a method answers a refusal as an
// error or as a code.
func sidecarConnectionsRemoteRead[T any](ctx context.Context, remote sidecarBackend, method string, params any) ([]T, error) {
	var answer json.RawMessage
	if err := sidecarRemoteCall(ctx, remote, method, params, false, &answer); err != nil {
		return nil, sidecarRemoteKnown(err, sidecarConnectionsReadErrors...)
	}
	rows := []T{}
	refusal, err := readSidecarConnectionsReply(answer, &rows)
	if err != nil {
		return nil, err
	}
	if refusal != nil {
		return nil, sidecarConnectionsReadRefused(refusal)
	}
	return rows, nil
}

// The error of a read's refusal: the core's own of its code, and ErrConnectionRefused under a code that names none.
func sidecarConnectionsReadRefused(refusal *sidecar.DaemonConnectionRefusalReply) error {
	for _, known := range sidecarConnectionsReadErrors {
		if sidecar.ConnectionRefusalCode(known) == refusal.Refusal.Code {
			return known
		}
	}
	err := sidecarConnectionsRefused(refusal)
	if refused, ok := err.(*sidecarConnectionsRefusalError); ok && refused.cause == nil {
		refused.cause = sidecar.ErrConnectionRefused
	}
	return err
}

// Reads the member's connection statuses under the owner's lifetime guard.
func (self *SidecarConnections) listWithRead(read func(context.Context) ([]sidecar.ConnectionStatus, error)) (string, error) {
	return readSidecarConnectionMetadata(self, read)
}

// readSidecarMetadata over the connections' own lifetime.
func readSidecarConnectionMetadata[T any](connections *SidecarConnections, read func(context.Context) ([]T, error)) (string, error) {
	return readSidecarMetadata(connections.owner, connections.args.ctx, func(ctx context.Context) ([]T, error) {
		return settledSidecarConnectionRead(ctx, connections.args.local, read)
	})
}

// A read of the app's own core, again while the network's state moves under it. An app paired with a daemon has no core:
// its read is one call, which the daemon answers.
func settledSidecarConnectionRead[T any](ctx context.Context, local *sidecar.Sidecar, read func(context.Context) (T, error)) (T, error) {
	if local == nil {
		return read(ctx)
	}
	return sidecar.SettledConnectionRead(ctx, local, read)
}
