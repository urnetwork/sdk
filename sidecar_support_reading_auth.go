//go:build !ios_extension && !js

// An app's active device is the existing SDK source for account and store ownership. A running Core can still
// hold the previous enrollment while the app signs another person in on the same network. The app's credential
// gives an expected member only. Core verifies that member against its signed admission and sealed store.

package sdk

import "github.com/urnetwork/sidecar"

type sidecarSupportAccount struct {
	forwarding *sidecarForwarding
	device     deviceForwardingChannel
	space      *NetworkSpace
	api        *Api
	store      *LocalState
	stamp      sidecarSupportAccountStamp
}

type sidecarSupportAccountStamp struct {
	network     string
	member      sidecar.Id
	apiDevice   uint64
	credential  uint64
	storeDevice uint64
	storeSignIn uint64
}

// Captures the account of the app's already attached device. A standalone daemon remains the owner of its own
// signed store when the SDK has no app device attached.
func (self *SidecarSupport) captureReadingAccount() (*sidecarSupportAccount, error) {
	owner := self.sidecar
	owner.stateLock.Lock()
	forwarding := owner.forwarding
	requiresDevice := owner.host != nil
	owner.stateLock.Unlock()
	if forwarding == nil {
		if requiresDevice {
			return nil, sidecar.ErrSupportUnavailable
		}
		return nil, nil
	}
	if !forwarding.stateLock.TryLock() {
		return nil, sidecar.ErrSupportUnavailable
	}
	channel := forwarding.device
	forwarding.stateLock.Unlock()
	if channel == nil {
		if requiresDevice {
			return nil, sidecar.ErrSupportUnavailable
		}
		return nil, nil
	}
	device, ok := channel.(Device)
	if !ok {
		return nil, sidecar.ErrSupportUnavailable
	}
	space, api := device.GetNetworkSpace(), device.GetApi()
	if space == nil || api == nil {
		return nil, sidecar.ErrSupportUnavailable
	}
	account := &sidecarSupportAccount{forwarding: forwarding, device: channel, space: space, api: api}
	if space.asyncLocalState != nil {
		account.store = space.asyncLocalState.localState
	}
	if err := account.withDevice(func() error {
		return account.withStampAtDevice(func(stamp sidecarSupportAccountStamp) error {
			account.stamp = stamp
			return nil
		})
	}); err != nil {
		return nil, err
	}
	return account, nil
}

// Runs commit while no app device is attached, which would have named the person. Called with stateLock held.
func (self *Sidecar) withoutDeviceWithLock(commit func() error) error {
	if self.forwarding == nil {
		return commit()
	}
	if !self.forwarding.stateLock.TryLock() {
		return sidecar.ErrSupportUnavailable
	}
	defer self.forwarding.stateLock.Unlock()
	if self.forwarding.device != nil {
		return sidecar.ErrSupportUnavailable
	}
	return commit()
}

// Keeps an operation on its attached device. A replacement and return cannot cross an in-flight read or mark.
func (self *sidecarSupportAccount) withDevice(use func() error) error {
	if self == nil {
		return use()
	}
	if !self.forwarding.stateLock.TryLock() {
		return sidecar.ErrSupportUnavailable
	}
	defer self.forwarding.stateLock.Unlock()
	if self.forwarding.stopped || self.forwarding.device != self.device {
		return sidecar.ErrSupportUnavailable
	}
	return use()
}

// Observes the account and the existing API and LocalState sign-in epochs under their publication locks. A credential
// refresh can preserve the epoch. The attached device's lock is held.
func (self *sidecarSupportAccount) withStampAtDevice(use func(sidecarSupportAccountStamp) error) error {
	api := self.api
	if !api.authMutationLock.TryLock() {
		return sidecar.ErrSupportUnavailable
	}
	defer api.authMutationLock.Unlock()
	var stamp sidecarSupportAccountStamp
	var storedCredential string
	var storedClient string
	if store := self.store; store != nil {
		if !store.authStateLock.TryLock() {
			return sidecar.ErrSupportUnavailable
		}
		defer store.authStateLock.Unlock()
		if store.ctx == nil || store.ctx.Err() != nil || store.signedOut {
			return sidecar.ErrSupportUnavailable
		}
		stamp.storeDevice, stamp.storeSignIn = store.deviceAuthGeneration, store.signInGeneration
		stored, err := store.loadAuthStateLocked()
		if err != nil {
			return sidecar.ErrSupportUnavailable
		}
		storedCredential, storedClient = stored.ByJwt, stored.ByClientJwt
		if storedCredential == "" {
			storedCredential = stored.ByClientJwt
		}
	}
	if self.space.ctx == nil || self.space.ctx.Err() != nil ||
		api.ctx == nil || api.ctx.Err() != nil || !api.mutex.TryLock() {
		return sidecar.ErrSupportUnavailable
	}
	credential := api.networkByJwt
	apiClient := api.byJwt
	if credential == "" {
		credential = api.byJwt
	}
	stamp.apiDevice, stamp.credential = api.deviceAuthGeneration, api.networkByJwtGeneration
	backing := api.networkByJwtStore
	api.mutex.Unlock()
	if backing != nil && backing != self.store {
		return sidecar.ErrSupportUnavailable
	}
	stamp.network, stamp.member = sidecarSupportAccountIdentityOf(credential)
	if stamp.network == "" || stamp.member == (sidecar.Id{}) {
		return sidecar.ErrSupportUnavailable
	}
	if apiClient != "" && apiClient != credential && !stamp.namesAccount(apiClient) {
		return sidecar.ErrSupportUnavailable
	}
	if self.store != nil {
		if !stamp.namesAccount(storedCredential) || (storedClient != "" && storedClient != storedCredential && !stamp.namesAccount(storedClient)) ||
			self.store.ctx.Err() != nil {
			return sidecar.ErrSupportUnavailable
		}
	}
	return use(stamp)
}

func (self sidecarSupportAccountStamp) namesAccount(credential string) bool {
	network, member := sidecarSupportAccountIdentityOf(credential)
	return network == self.network && member == self.member
}

// Takes the expected signed-in identity as an account hint. Core independently checks its signed admission.
func sidecarSupportAccountIdentityOf(credential string) (string, sidecar.Id) {
	claims := sidecarTeamCredentialOf(credential)
	// A personal network's member is its owner user. A Team credential names its membership explicitly.
	member := claims.memberId
	if member == nil {
		member = claims.userId
	}
	if claims.networkId == nil || member == nil || member.id == ([16]byte{}) {
		return "", sidecar.Id{}
	}
	return claims.networkId.String(), sidecar.Id(member.id)
}

// Runs an operation only while the active app account still owns the original scope.
func (self *sidecarSupportAccount) withCurrent(use func() error) error {
	return self.withDevice(func() error { return self.withCurrentAtDevice(use) })
}

// Rechecks the original sign-in while the attached device is already held.
func (self *sidecarSupportAccount) withCurrentAtDevice(use func() error) error {
	if self == nil {
		return use()
	}
	return self.withStampAtDevice(func(stamp sidecarSupportAccountStamp) error {
		if stamp != self.stamp {
			return sidecar.ErrSupportUnavailable
		}
		return use()
	})
}
