//go:build !ios_extension && !sidecar_page

// Where the shell's gate is read: the Api's sign-in and the server's rollout decision for it (AN-2).

package sdk

import (
	"context"
	"fmt"
)

type sidecarShellApiSource struct {
	api *Api
	// where the yes is kept, nil for the Api's local state
	keep sidecarShellKeep
}

// Keeps the account whose network last had the sidecar, as LocalState does. Safe for concurrent use.
type sidecarShellKeep interface {
	getSidecarAvailable(account string) bool
	setSidecarAvailable(account string, available bool) error
}

// See sidecarShellSource: the generation of the network credential, which each sign-in and sign-out moves and a
// renewal keeps. One that is signed out names none, whatever its generation.
func (self *sidecarShellApiSource) signInId() int64 {
	target := self.api.captureNetworkTarget()
	if target.byJwt == "" {
		return 0
	}
	return int64(target.generation)
}

// See sidecarShellSource. The read is bound to the captured sign-in from here to its answer.
func (self *sidecarShellApiSource) available(ctx context.Context, signInId int64) (bool, error) {
	target := self.api.captureNetworkTarget()
	if target.byJwt == "" || int64(target.generation) != signInId {
		return false, fmt.Errorf("%w: GET %s", ErrNetworkCredentialRequired, sidecarAvailabilityPath)
	}
	result, err := self.api.sidecarAvailabilityFor(ctx, target)
	if err != nil {
		return false, err
	}
	return result.Available, nil
}

// Where the yes is kept and whose it is, while signInId is held: nil and "" for an Api with no local state, whose shell
// remembers nothing over a restart, and for a credential that names no network or nobody in it.
func (self *sidecarShellApiSource) kept(signInId int64) (sidecarShellKeep, string) {
	target := self.api.captureNetworkTarget()
	if target.byJwt == "" || int64(target.generation) != signInId {
		return nil, ""
	}
	networkId, ok := credentialNetworkId(target.byJwt)
	if !ok {
		return nil, ""
	}
	memberId, ok := credentialMemberId(target.byJwt)
	if !ok {
		return nil, ""
	}
	account := networkId.String() + "/" + memberId.String()
	if self.keep != nil {
		return self.keep, account
	}
	if store := self.api.signUps.getStore(); store != nil {
		return store, account
	}
	return nil, ""
}

// See sidecarShellSource.
func (self *sidecarShellApiSource) remembered(signInId int64) bool {
	store, account := self.kept(signInId)
	return store != nil && store.getSidecarAvailable(account)
}

// See sidecarShellSource. One that can't be kept is asked for again at the next start.
func (self *sidecarShellApiSource) remember(signInId int64, available bool) {
	if store, account := self.kept(signInId); store != nil {
		_ = store.setSidecarAvailable(account, available)
	}
}
