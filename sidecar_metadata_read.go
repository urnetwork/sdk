//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_metadata_read.go -- a list of what the member connected, a service or a plan,
// read while the owning Sidecar stays open.

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// Reads through the captured owner and checks it again before returning a reply or a read error.
func readSidecarMetadata[T any](owner *Sidecar, ctx context.Context, read func(context.Context) ([]T, error)) (string, error) {
	if owner == nil {
		return "", sidecar.ErrSidecarClosed
	}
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
