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

// Whose shell it is, by the generation of the sign-in, which each sign-in and sign-out moves and a renewal keeps. Where
// a device's client says who is signed in (api_client_sign_in.go), the account's sign-in comes and goes beside it, and the
// server is asked by the account's while there is one and by the client otherwise. Signed out there is none, whatever the
// generation.
func (self *sidecarShellApiSource) signIn() (byJwt string, signInId int64) {
	signedIn := self.api.signedIn()
	switch {
	case signedIn.byJwt == "":
		return "", 0
	case signedIn.byClient:
		// below zero, so it is never the account's of the same generation
		return signedIn.byJwt, -int64(signedIn.generation)
	}
	return signedIn.byJwt, int64(signedIn.generation)
}

// See sidecarShellSource.
func (self *sidecarShellApiSource) signInId() int64 {
	_, signInId := self.signIn()
	return signInId
}

// See sidecarShellSource. The read is bound to the captured sign-in from here to its answer.
func (self *sidecarShellApiSource) available(ctx context.Context, signInId int64) (bool, error) {
	target := self.api.captureNetworkTarget()
	if signInId == 0 || self.signInId() != signInId {
		return false, fmt.Errorf("%w: GET %s", ErrNetworkCredentialRequired, sidecarAvailabilityPath)
	}
	var result *SidecarAvailabilityResult
	var err error
	if target.byJwt == "" {
		// signedIn is the client's: with neither sign-in the id is 0
		result, err = self.api.sidecarAvailabilityForClient(ctx, uint64(-signInId))
	} else {
		result, err = self.api.sidecarAvailabilityFor(ctx, target)
	}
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
