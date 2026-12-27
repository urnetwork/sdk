//go:build !sidecar_page

// Device-owned API credentials and HTTP bindings carry the originating device
// identity, so retiring an old device cannot clear a replacement's resources.
package sdk

import "github.com/urnetwork/connect"

// Captures the exact request credential and auth generation before HTTP work.
// Equal-byte explicit login still supersedes a response from an older request.
func (self *Api) authCredentialSnapshot() (string, uint64) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return self.byJwt, self.deviceAuthGeneration
}

// Reads device ownership independently of an in-progress credential rotation.
func (self *Api) deviceOwnsAuth(owner *deviceAuthPublicationGate) bool {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return owner != nil && self.deviceAuthOwner == owner
}

// Checks the exact API credential and device owner in one read.
func (self *Api) deviceOwnsByJwt(owner *deviceAuthPublicationGate, byJwt string) bool {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return owner != nil && self.deviceAuthOwner == owner && self.byJwt == byJwt
}

// An explicit device update cannot reclaim the API after a replacement or
// admin login. The constructor-only install method establishes that ownership.
// Persistence and API publication share the rejection transaction boundary,
// including equal-byte updates of the last device-published credential.
func (self *Api) replaceDeviceByJwt(owner *deviceAuthPublicationGate, byJwt string, localState *LocalState, instanceId *Id) (bool, error) {
	changed := false
	var tokenManager *apiTokenManager
	accepted, err := func() (bool, error) {
		self.authMutationLock.Lock()
		defer self.authMutationLock.Unlock()
		if localState != nil {
			localState.authStateLock.Lock()
			defer localState.authStateLock.Unlock()
		}
		if !self.deviceOwnsAuth(owner) {
			return false, nil
		}
		if localState != nil {
			accepted, err := localState.setOwnedClientJwtWithLock(byJwt, instanceId, owner)
			if err != nil || !accepted {
				return false, err
			}
		}
		self.mutex.Lock()
		defer self.mutex.Unlock()
		changed = self.byJwt != byJwt
		self.setByJwtWithLock(byJwt)
		self.rejectedByJwt = ""
		self.newLoginWithLock(byJwt)
		self.deviceAuthGeneration += 1
		tokenManager = self.tokenManager
		return true, nil
	}()
	if accepted && changed && tokenManager != nil {
		tokenManager.TokenChanged()
	}
	return accepted, err
}

// Captures the rejected credential, with the cause recorded beside it, only
// while its originating device still owns the API. Public listener signatures
// and wire contracts stay unchanged.
func (self *Api) deviceRejectedJwt(owner *deviceAuthPublicationGate) (rejectedJwt string, cause string, generation uint64, current bool) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	if owner == nil || self.deviceAuthOwner != owner || self.byJwt != "" || self.rejectedByJwt == "" {
		return "", "", 0, false
	}
	return self.rejectedByJwt, self.authLogoutCause, self.deviceAuthGeneration, true
}

// A failed refresh can leave storage at the last device-published token while
// the API rejects its successor. Both are eligible only during this exact
// rejection; a replacement login, device setter, instance, or owner wins.
func (self *Api) logoutRejectedDeviceClient(
	localState *LocalState, rejectedJwt string, generation uint64,
	publishedByJwt string, instanceId *Id, owner *deviceAuthPublicationGate,
) (bool, error) {
	self.authMutationLock.Lock()
	defer self.authMutationLock.Unlock()
	currentJwt, _, currentGeneration, current := self.deviceRejectedJwt(owner)
	if !current || currentJwt != rejectedJwt || currentGeneration != generation {
		return false, nil
	}
	return localState.logoutRejectedClient(rejectedJwt, instanceId, owner, publishedByJwt)
}

// Installs a device credential without confusing it with an explicit admin
// login through SetByJwt. Refresh preserves this owner; a new login revokes it.
// The network credential stays beside it for the admin routes.
func (self *Api) setDeviceByJwt(prepared *deviceAuthStartup, owner *deviceAuthPublicationGate, log connect.Logger) error {
	byJwt := prepared.byJwt
	changed := false
	networkChanged := false
	noticeAdopted := false
	err := self.publishDeviceOwner(prepared, owner, func() {
		changed = self.byJwt != byJwt
		self.setByJwtWithLock(byJwt)
		networkChanged = self.keepNetworkByJwtForDeviceWithLock(prepared, byJwt)
		self.deviceAuthOwner = owner
		self.rejectedByJwt = ""
		self.newLoginWithLock(byJwt)
		noticeAdopted = self.adoptAccountSignInRequiredWithLock(prepared.localState, prepared.state)
		self.log = log
	})
	if err == nil && changed && self.tokenManager != nil {
		self.tokenManager.TokenChanged()
	}
	if err == nil && networkChanged {
		self.networkRenewer.credentialChanged()
	}
	if err == nil && noticeAdopted {
		self.notifyAdoptedAccountSignInNotice()
	}
	if err == nil {
		self.settleStoredSignIn(prepared.localState)
	}
	return err
}

// Publishes a remote's credential and request bindings in the same critical
// section. An ordinary native remote preserves a host-provided streaming seam,
// but never inherits a stream bound to a retired remote.
func (self *Api) installDeviceRemote(
	prepared *deviceAuthStartup,
	owner *deviceAuthPublicationGate,
	httpPostRaw connect.HttpPostRawFunction,
	httpGetRaw connect.HttpGetRawFunction,
	httpPostStreamRaw connect.HttpPostStreamRawFunction,
	log connect.Logger,
) error {
	byJwt := prepared.byJwt
	changed := false
	networkChanged := false
	noticeAdopted := false
	err := self.publishDeviceOwner(prepared, owner, func() {
		changed = self.byJwt != byJwt
		self.setByJwtWithLock(byJwt)
		networkChanged = self.keepNetworkByJwtForDeviceWithLock(prepared, byJwt)
		self.deviceAuthOwner = owner
		self.rejectedByJwt = ""
		self.newLoginWithLock(byJwt)
		noticeAdopted = self.adoptAccountSignInRequiredWithLock(prepared.localState, prepared.state)
		self.log = log
		self.installHttpPostRawWithLock(httpPostRaw, owner, apiHttpPostOrigin{})
		self.installHttpGetRawWithLock(httpGetRaw, owner)
		if httpPostStreamRaw != nil {
			self.httpPostStreamRaw = httpPostStreamRaw
			self.httpPostStreamRawOwner = owner
		} else if self.httpPostStreamRawOwner != nil {
			self.httpPostStreamRaw = nil
			self.httpPostStreamRawOwner = nil
		}
	})
	if err == nil && changed && self.tokenManager != nil {
		self.tokenManager.TokenChanged()
	}
	if err == nil && networkChanged {
		self.networkRenewer.credentialChanged()
	}
	if err == nil && noticeAdopted {
		self.notifyAdoptedAccountSignInNotice()
	}
	if err == nil {
		self.settleStoredSignIn(prepared.localState)
	}
	return err
}

// Revokes only resources still owned by this device. Equal JWT bytes do not
// make a replacement the same owner, and an explicit login keeps its new token.
func (self *Api) closeDeviceOwner(owner *deviceAuthPublicationGate) {
	if owner == nil {
		return
	}
	self.authMutationLock.Lock()
	self.mutex.Lock()
	changed := false
	if self.deviceAuthOwner == owner {
		// Only an owner of the credential moves its generation. A remote whose
		// sign-in another has replaced still holds the request bindings, which
		// count their own installs, and an app closes it on a queue of its own:
		// the next sign-in's device may be opening meanwhile.
		self.deviceAuthGeneration += 1
		changed = self.byJwt != ""
		self.setByJwtWithLock("")
		self.deviceAuthOwner = nil
		self.rejectedByJwt = ""
	}
	if self.httpPostRawOwner == owner {
		self.installHttpPostRawWithLock(nil, nil, apiHttpPostOrigin{})
	}
	if self.httpGetRawOwner == owner {
		self.installHttpGetRawWithLock(nil, nil)
	}
	if self.httpPostStreamRawOwner == owner {
		self.httpPostStreamRaw = nil
		self.httpPostStreamRawOwner = nil
	}
	tokenManager := self.tokenManager
	self.mutex.Unlock()
	self.authMutationLock.Unlock()
	if changed && tokenManager != nil {
		tokenManager.TokenChanged()
	}
}
