//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_compute_request.go -- how the compute wrappers are made, how they take
// an app's request, and which pairing their calls to a daemon go to, for every
// build with the core.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// What a compute call answers where its area has not filled its sdk file yet (§15.3; CSURF-M11-01): never a nil, an
// empty success or a default in its place. Each area's task fills its file, and its calls stop answering this.
var ErrSidecarComputeNotBuilt = errors.New("not built in this sdk yet")

// A request the method cannot take; the text names no value it held.
var errSidecarComputeRequest = errors.New("compute: the request is malformed")

// A request's JSON into request, strictly: an unknown field is refused, and an empty request is the zero one.
func sidecarComputeDecode(requestJson string, request any) error {
	if requestJson == "" {
		return nil
	}
	decoder := json.NewDecoder(strings.NewReader(requestJson))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(request); err != nil {
		return fmt.Errorf("%w: %w", errSidecarComputeRequest, err)
	}
	return nil
}

// The wrapper in slot, made by newWrapper at the first call, under stateLock, and the same one at every call after,
// the Sidecar open or closed: a compute accessor never answers nil. newWrapper runs under stateLock, so it only builds.
func sidecarComputeWrapperOf[T any](self *Sidecar, slot **T, newWrapper func(args *sidecarComputeArgs) *T) *T {
	args := self.computeArgs()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if *slot == nil {
		*slot = newWrapper(args)
	}
	return *slot
}

// The network the remote backend's pairing bound, as a method's network argument.
func sidecarSupportNetwork(remote sidecarBackend) string {
	if named, ok := remote.(interface{ network() string }); ok {
		return named.network()
	}
	return ""
}

// The paired network and the identity the remote backend follows there, compared whole before and after a read.
type sidecarAutoApprovalsRemoteScope struct {
	network    string
	generation int64
	sidecarId  string
	revision   uint64
	closed     bool
}

// The production remote backend's binding, snapshotted under its stateLock in one piece; another backend's through
// the seam's reads, which hold no identity revision.
func sidecarAutoApprovalsRemoteScopeOf(remote sidecarBackend) sidecarAutoApprovalsRemoteScope {
	backend, ok := remote.(*sidecarRemoteBackend)
	if !ok {
		scope := sidecarAutoApprovalsRemoteScope{network: sidecarSupportNetwork(remote), generation: remote.generation()}
		if sidecarId := remote.sidecarId(); sidecarId != nil {
			scope.sidecarId = sidecarId.String()
		}
		return scope
	}
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	scope := sidecarAutoApprovalsRemoteScope{
		generation: backend.generationFloor,
		revision:   backend.identityRevision,
		closed:     backend.closed,
	}
	if backend.networkId != nil {
		scope.network = backend.networkId.String()
	}
	if backend.status.sidecarId != nil {
		scope.sidecarId = backend.status.sidecarId.String()
	}
	return scope
}
