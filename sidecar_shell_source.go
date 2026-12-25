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

// Whose shell it is: the account's sign-in, by the generation of the network credential, which each sign-in and sign-out
// moves and a renewal keeps. A device that works by its client alone (api_account_sign_in.go) is signed in to the same
// account: its shell goes by the yes that was kept, since the server answers the account's sign-in alone. Signed out
// there is none, whatever the generation.
func (self *sidecarShellApiSource) signIn() (byJwt string, signInId int64) {
	self.api.mutex.Lock()
	defer self.api.mutex.Unlock()
	generation := int64(self.api.networkByJwtGeneration)
	if self.api.networkByJwt != "" {
		return self.api.networkByJwt, generation
	}
	if credentialNamesClient(self.api.byJwt) {
		// below zero, so it is never the account's sign-in of the same generation
		return self.api.byJwt, -1 - generation
	}
	return "", 0
}

// See sidecarShellSource.
func (self *sidecarShellApiSource) signInId() int64 {
	_, signInId := self.signIn()
	return signInId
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
	byJwt, held := self.signIn()
	if byJwt == "" || held != signInId {
		return nil, ""
	}
	networkId, ok := credentialNetworkId(byJwt)
	if !ok {
		return nil, ""
	}
	memberId, ok := credentialMemberId(byJwt)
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
