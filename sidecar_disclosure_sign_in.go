//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"crypto/sha256"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The app cannot attribute a disclosure action to the sign-in that opened it.
var errSidecarDisclosureSignInChanged = errors.New("the opening app sign-in changed")

// The app sign-in that opened a disclosure review. It retains no credential bytes.
// The native Core, or the daemon's, separately verifies the enrolled device and the signed member.
type sidecarDisclosureSignIn struct {
	owner *Sidecar
	local *sidecar.Sidecar
	// the daemon's enrollment, where the owner has no Core of its own
	daemon     *sidecarDaemonEnrollment
	api        *Api
	store      *LocalState
	storeStamp localNetworkCredentialStamp
	// with no token
	signedIn       apiSignedIn
	deviceEpoch    uint64
	credentialHash [sha256.Size]byte
}

// Captures a network sign-in for the member expected by the app on this local Sidecar, or with a nil local on the
// daemon the owner is attached to.
func captureSidecarDisclosureSignIn(owner *Sidecar, local *sidecar.Sidecar, api *Api,
	expectedNetworkId, expectedMemberId sidecar.Id) *sidecarDisclosureSignIn {
	var daemon *sidecarDaemonEnrollment
	if local == nil {
		_, remote := owner.backends()
		backend, _ := remote.(*sidecarRemoteBackend)
		if backend == nil {
			return nil
		}
		enrollment, selected := sidecarDaemonEnrollmentOf(backend, expectedNetworkId, expectedMemberId)
		if !selected {
			return nil
		}
		daemon = enrollment
	}
	if api == nil || api.ctx == nil || api.ctx.Err() != nil || !api.authMutationLock.TryLock() {
		return nil
	}
	defer api.authMutationLock.Unlock()
	if !api.mutex.TryLock() {
		return nil
	}
	signedIn := api.signedInWithLock()
	signIn := &sidecarDisclosureSignIn{
		owner: owner, local: local, daemon: daemon, api: api, store: signedIn.store,
		signedIn: signedIn, deviceEpoch: api.deviceAuthGeneration,
		credentialHash: sha256.Sum256([]byte(signedIn.byJwt)),
	}
	signIn.signedIn.byJwt = ""
	api.mutex.Unlock()
	person, ok := signedIn.person()
	if !ok || person.networkId != expectedNetworkId || person.memberId != expectedMemberId {
		return nil
	}
	if store := signIn.store; store != nil {
		if !store.authStateLock.TryLock() {
			return nil
		}
		defer store.authStateLock.Unlock()
		stamp := store.networkCredentialStampWithLock()
		// by the device's client, what the store has of the account's sign-in says nothing of who is signed in
		if stamp.signedOut || !stamp.observation.known || !signedIn.byClient && stamp.observation.digest != signIn.credentialHash ||
			!store.networkCredentialStampCurrentWithLock(stamp) {
			return nil
		}
		signIn.storeStamp = stamp
	}
	if !owner.stateLock.TryLock() {
		return nil
	}
	defer owner.stateLock.Unlock()
	if !signIn.sidecarCurrentWithLock() {
		return nil
	}
	return signIn
}

// Whether the API holds the opening sign-in, under the same credential. Callers hold the API's mutex.
func (self *sidecarDisclosureSignIn) signedInWithApiLock() bool {
	now := self.api.signedInWithLock()
	return now.is(self.signedIn) && sha256.Sum256([]byte(now.byJwt)) == self.credentialHash
}

// Rechecks the API and store installation without waiting on an overlapping sign-in change.
func (self *sidecarDisclosureSignIn) current() bool {
	return self.withCurrent(nil) == nil
}

// Runs a local signing or commit step with the original sign-in and SDK owner still installed.
// The callback must not use this API, its LocalState, or the SDK owner.
func (self *sidecarDisclosureSignIn) withCurrent(use func() error) error {
	api := self.api
	if api.ctx.Err() != nil || !api.authMutationLock.TryLock() {
		return errSidecarDisclosureSignInChanged
	}
	defer api.authMutationLock.Unlock()
	if store := self.store; store != nil {
		if !store.authStateLock.TryLock() {
			return errSidecarDisclosureSignInChanged
		}
		defer store.authStateLock.Unlock()
		if !store.networkCredentialStampCurrentWithLock(self.storeStamp) {
			return errSidecarDisclosureSignInChanged
		}
	}
	if !api.mutex.TryLock() {
		return errSidecarDisclosureSignInChanged
	}
	defer api.mutex.Unlock()
	owner := self.owner
	if !owner.stateLock.TryLock() {
		return errSidecarDisclosureSignInChanged
	}
	defer owner.stateLock.Unlock()
	if !self.signedInWithApiLock() || api.deviceAuthGeneration != self.deviceEpoch ||
		api.ctx.Err() != nil || !self.sidecarCurrentWithLock() {
		return errSidecarDisclosureSignInChanged
	}
	if use != nil {
		return use()
	}
	return nil
}

// Verifies the opening SDK owner and its Core, or its daemon's enrollment, are still active, under the owner's lock.
func (self *sidecarDisclosureSignIn) sidecarCurrentWithLock() bool {
	owner := self.owner
	if owner.ctx == nil || owner.ctx.Err() != nil || owner.closed || owner.local != self.local {
		return false
	}
	if self.daemon != nil {
		return owner.remote == sidecarBackend(self.daemon.backend) && self.daemon.Current()
	}
	return self.local != nil
}

// Ends in-flight native work with either the app's API or its Sidecar.
func (self *sidecarDisclosureSignIn) callContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(self.owner.ctx)
	stop := context.AfterFunc(self.api.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}
