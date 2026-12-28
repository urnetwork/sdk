//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_view_source.go -- how the source of a controller reads the member's
// data: from the core in this process, or from the daemon that owns it. It is
// the same natively and in ur.io's page Worker, where there is only the core.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The two a source reads from, nil for the one there is not. Both are nil once
// the Sidecar has none, as before it is enrolled.
func (self *Sidecar) viewBackends() (core *sidecar.Sidecar, remote sidecarBackend) {
	return self.backends()
}

var errSidecarViewNetworkChanged = errors.New("the daemon's network changed while it answered")

// One call to the daemon for the network it is paired with, whose params are
// made by paramsOf. An answer that came as the daemon turned to another network
// is dropped. confirmed is whether the person confirmed the act in the app.
func sidecarDaemonCall[T any](
	ctx context.Context,
	remote sidecarBackend,
	method string,
	confirmed bool,
	paramsOf func(network string) any,
) (*T, error) {
	network := sidecarBackendNetwork(remote)
	answer := new(T)
	if err := remote.call(ctx, method, paramsOf(network), confirmed, answer); err != nil {
		return nil, err
	}
	if network != sidecarBackendNetwork(remote) {
		return nil, errSidecarViewNetworkChanged
	}
	return answer, nil
}

// The network the daemon is paired with, "" when it does not say.
func sidecarBackendNetwork(remote sidecarBackend) string {
	if named, ok := remote.(interface{ network() string }); ok {
		return named.network()
	}
	return ""
}
