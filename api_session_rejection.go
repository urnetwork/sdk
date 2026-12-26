//go:build !sidecar_page

package sdk

import (
	"errors"
	"github.com/urnetwork/connect"
)

// An unrelated client stays connected when only its account credential fails.
type AccountSignInRequiredListener interface{ AccountSignInRequired() }

// A notice that is still to be dismissed, also one kept from before a restart
// (adoptAccountSignInRequiredWithLock), reaches a listener when it is added,
// so every app shows it again with no startup step of its own.
func (self *Api) AddAccountSignInRequiredListener(listener AccountSignInRequiredListener) Sub {
	id := self.accountSignInRequiredListeners.Add(listener)
	self.mutex.Lock()
	pending := self.accountSignInNoticePending
	self.mutex.Unlock()
	if pending {
		go connect.HandleError(listener.AccountSignInRequired)
	}
	return newSub(func() { self.accountSignInRequiredListeners.Remove(id) })
}

// Whether the account sign-in notice (AccountSignInRequired) is to be shown:
// the account's sign-in was rejected while this device stayed signed in, also
// before a restart, and the notice was not dismissed since. For an app that
// shows the notice after its listener was added (AddAccountSignInRequiredListener
// also reports it then); GetAccountSignInRequiredCause gives its cause.
func (self *Api) HasAccountSignInNotice() bool {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return self.accountSignInNoticePending
}

// Ends the account sign-in notice (AccountSignInRequired) the user dismissed,
// so it does not show again, after a restart either. The next sign-in or
// sign-out ends it too. The account still needs its sign-in: the Sessions
// screen keeps its sign-in required state.
func (self *Api) DismissAccountSignInNotice() {
	self.authMutationLock.Lock()
	defer self.authMutationLock.Unlock()
	self.mutex.Lock()
	store := self.accountSignInNoticeStore
	self.accountSignInNoticePending = false
	self.accountSignInNoticeStore = nil
	self.mutex.Unlock()
	if store != nil {
		if err := store.dismissAccountSignInNotice(); err != nil {
			self.logger().Infof("[api]the account sign-in notice was not dismissed in storage: %s\n", err)
		}
	}
}

// Takes up the account's sign-in requirement a LocalState kept from before a
// restart (the state the device starts from, or a network space's at its
// start, before any device): the Sessions screen's state is sign-in required
// again, with the cause, and the notice is pending unless it was dismissed.
// Nothing while the API holds the account's sign-in. Reports whether a notice
// is pending. Callers hold mutex (after newLoginWithLock, for a device); the
// caller notifies the listeners once it holds no lock.
func (self *Api) adoptAccountSignInRequiredWithLock(localState *LocalState, state persistedLocalAuthState) bool {
	if localState == nil || !state.accountSignInRequired() || self.networkByJwt != "" || isNetworkCredential(self.byJwt) {
		return false
	}
	self.noteSignInRejectionWithLock(state.AccountSignInRequiredCause)
	self.accountSignInNoticeStore = localState
	self.accountSignInNoticePending = !state.AccountSignInNoticeDismissed
	return self.accountSignInNoticePending
}

// A network space's start: its API takes up the requirement its LocalState
// kept (adoptAccountSignInRequiredWithLock), so it reports it from the start,
// before a device starts, or with none (a desktop app connects later). No
// listener is added yet; one added later hears a pending notice.
func (self *Api) adoptStoredAccountSignInRequired(localState *LocalState) {
	if localState == nil {
		return
	}
	self.authMutationLock.Lock()
	defer self.authMutationLock.Unlock()
	state, err := localState.loadAuthState()
	if err != nil {
		return
	}
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.adoptAccountSignInRequiredWithLock(localState, state)
}

// Tells the listeners of a notice adopted at a device's start.
func (self *Api) notifyAdoptedAccountSignInNotice() {
	for _, listener := range self.accountSignInRequiredListeners.Get() {
		connect.HandleError(listener.AccountSignInRequired)
	}
}

func sameTaggedSession(a, b string) bool {
	ac, aok := unverifiedCredentialClaims(a)
	bc, bok := unverifiedCredentialClaims(b)
	if !aok || !bok {
		return false
	}
	sid, _ := ac["session_id"].(string)
	other, _ := bc["session_id"].(string)
	network, _ := ac["network_id"].(string)
	otherNetwork, _ := bc["network_id"].(string)
	user, _ := ac["user_id"].(string)
	otherUser, _ := bc["user_id"].(string)
	return sid != "" && sid == other && network != "" && network == otherNetwork && user != "" && user == otherUser
}
func (self *Api) networkRequestTarget(sent string) (networkRenewalTarget, bool) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	if sent == "" || self.networkByJwt != sent || !isNetworkCredential(sent) {
		return networkRenewalTarget{}, false
	}
	return networkRenewalTarget{byJwt: sent, generation: self.networkByJwtGeneration, store: self.networkByJwtStore}, true
}

// Removes the rejected network credential, and with removeRelatedClient the
// client credential of the same session, or any client credential with
// anyClient (a sign-out of this app's own session). A device that owns the
// API removes its own client credential, with the rest of its sign-in, when
// its logout listener runs (logoutRejectedClient checks that credential is
// still the stored one), so its API leaves it here. required keeps the
// account's sign-in requirement, with its cause, across restarts when the
// device stays signed in; false is a sign-out, which ends any.
// The caller holds authStateLock.
func (self *LocalState) rejectNetworkCredentialWithLock(expected string, removeRelatedClient bool, anyClient bool, required bool, cause string, admit func() bool) (bool, error) {
	// Loading auth state can migrate older files. Check after any lock wait, before loading.
	if admit != nil && !admit() {
		return false, errNetworkCredentialEndScope
	}
	admitted := false
	err := self.updateAuthStateWithLock(func(state *persistedLocalAuthState) (bool, error) {
		if admit != nil && (state.ByJwt != expected || !admit()) {
			return false, errNetworkCredentialEndScope
		}
		if state.ByJwt != expected {
			return false, nil
		}
		admitted = true
		state.ByJwt = ""
		state.setAccountSignInRequired(required, cause)
		if removeRelatedClient && (anyClient || sameTaggedSession(expected, state.ByClientJwt)) {
			state.ByClientJwt = ""
			state.InstanceId = ""
		}
		return true, nil
	})
	return admitted, err
}

// A scoped reaction lost its authority before it could commit a credential change.
var errNetworkCredentialEndScope = errors.New("the sign-in changed before the request completed")

// API-only callers may attach persistence without constructing a Device.
func (self *Api) SetNetworkCredentialStore(store *LocalState) {
	self.authMutationLock.Lock()
	self.mutex.Lock()
	self.networkByJwtStore = store
	self.networkCredentialChangedWithLock()
	self.mutex.Unlock()
	self.authMutationLock.Unlock()
	self.networkRenewer.credentialChanged()
}

var ErrCredentialPersistence = errors.New("credential rejection could not be persisted")

// Persistence failure is reported while the in-memory rejection still fences
// re-adoption. A subsequent login can explicitly install a different identity.
func (self *Api) GetCredentialPersistenceError() error {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return self.credentialPersistenceError
}

// The cause (confirmedRejectionCause, or "" for a sign-out this API made) is
// recorded only for the current target, before the listeners run.
//
// A logout keeps the device owner, as rejectByJwt does: the owning device's
// logout listener reads the rejected credential through it and then removes
// the device's sign-in, its client credential included, before it notifies
// the app.
//
// While the sign-in's rejection is held back it is as rejectByJwt's.
func (self *Api) rejectNetworkCredential(target networkRenewalTarget, cause string) bool {
	if self.signInHold.keeps(&self.signInHold.network, func() { self.rejectNetworkCredential(target, cause) }) {
		return true
	}
	return self.endNetworkCredential(target, cause, false)
}

// The sign-out of this app's own session from the Sessions screen (the
// session controller's revoke of its current session, once enforced): the
// whole sign-in ends, the client credential with the network one, whatever
// session the client credential carries, and the app gets its AuthLogout.
// A client credential of another session (one not yet renewed into the
// session after sessions turned on, or an older lineage) is not revoked with
// this one, so a rejection left that app signed in on it, with only
// AccountSignInRequired, after a confirmation that said "This app will be
// signed out".
func (self *Api) signOutNetworkCredential(target networkRenewalTarget) bool {
	return self.endNetworkCredential(target, "", true)
}

// rejectNetworkCredential, or with signOut signOutNetworkCredential.
func (self *Api) endNetworkCredential(target networkRenewalTarget, cause string, signOut bool) bool {
	_, ended := self.endNetworkCredentialWithCheck(target, cause, signOut, nil)
	return ended
}

// The epochs published by a credential rejection, before observers run.
type networkCredentialEndStamp struct {
	network uint64
	device  uint64
	get     uint64
	store   localNetworkCredentialStamp
}

// Checks a request's authority before a paired rejection may enter the auth loader.
type networkCredentialEndAdmission struct {
	store              localNetworkCredentialStamp
	currentWithApiLock func() bool
}

// Ends the exact credential. A scoped rejection pins the backing store through API publication.
func (self *Api) endNetworkCredentialWithCheck(target networkRenewalTarget, cause string, signOut bool, scope *networkCredentialEndAdmission) (networkCredentialEndStamp, bool) {
	if scope == nil {
		self.authMutationLock.Lock()
	} else if !self.authMutationLock.TryLock() {
		return networkCredentialEndStamp{}, false
	}
	self.mutex.Lock()
	current := self.networkByJwt == target.byJwt && self.networkByJwtGeneration == target.generation && self.networkByJwtStore == target.store
	if !current || scope != nil && !scope.currentWithApiLock() {
		self.mutex.Unlock()
		self.authMutationLock.Unlock()
		return networkCredentialEndStamp{}, false
	}
	// this app's own sign-out ends the whole sign-in, also when the rejection
	// of another request comes before the revoke's answer, and so does the end of
	// the network itself
	signOut = signOut || self.selfRevokedWithLock(target.byJwt) || self.networkEndedWithLock(target.byJwt, cause)
	logout := signOut || self.byJwt == target.byJwt || self.byJwt == "" || sameTaggedSession(self.byJwt, target.byJwt)
	deviceOwned := self.deviceAuthOwner != nil
	// a rejection that keeps this device signed in is kept with the store, so
	// the account's sign-in requirement and its notice outlive a restart; a
	// sign-out ends any
	requiredCause := ""
	if !logout {
		requiredCause = self.trustedRejectionCauseWithLock(target.byJwt, cause)
	}
	self.mutex.Unlock()
	var admit func() bool
	if scope != nil && target.store != nil {
		admit = func() bool {
			if !target.store.networkCredentialStampCurrentWithLock(scope.store) || !self.mutex.TryLock() {
				return false
			}
			defer self.mutex.Unlock()
			return scope.currentWithApiLock() && target.store.networkCredentialStampCurrentWithLock(scope.store)
		}
	}
	var admitted bool
	var persistenceErr error
	var pinnedStore *LocalState
	if store := target.store; store != nil {
		store.authStateLock.Lock()
		admitted, persistenceErr = store.rejectNetworkCredentialWithLock(target.byJwt, !deviceOwned, signOut, !logout, requiredCause, admit)
		if scope == nil {
			store.authStateLock.Unlock()
		} else {
			pinnedStore = store
		}
	}
	self.mutex.Lock()
	unlock := func() {
		self.mutex.Unlock()
		if pinnedStore != nil {
			pinnedStore.authStateLock.Unlock()
		}
		self.authMutationLock.Unlock()
	}
	if persistenceErr == errNetworkCredentialEndScope || !admitted && scope != nil &&
		(!scope.currentWithApiLock() || pinnedStore != nil && !pinnedStore.networkCredentialStampCurrentWithLock(scope.store)) {
		unlock()
		return networkCredentialEndStamp{}, false
	}
	self.credentialPersistenceError = nil
	if persistenceErr != nil {
		self.credentialPersistenceError = ErrCredentialPersistence
	}
	self.networkByJwt = ""
	self.networkByJwtStore = nil
	self.networkByJwtRejected = target.byJwt
	self.networkCredentialChangedWithLock()
	cause = self.trustedRejectionCauseWithLock(target.byJwt, cause)
	self.noteSignInRejectionWithLock(cause)
	self.accountSignInNoticePending = !logout
	self.accountSignInNoticeStore = nil
	if !logout {
		self.accountSignInNoticeStore = target.store
	}
	var logoutGeneration uint64
	if logout {
		self.rejectedByJwt = self.byJwt
		self.authLogoutCause = cause
		self.setByJwtWithLock("")
		self.endClientSignInWithLock()
		self.deviceAuthGeneration++
		self.authLogoutGeneration = self.deviceAuthGeneration
		logoutGeneration = self.authLogoutGeneration
	}
	stamp := networkCredentialEndStamp{
		network: self.networkByJwtGeneration,
		device:  self.deviceAuthGeneration,
		get:     self.httpGetRawGeneration,
	}
	if pinnedStore != nil {
		stamp.store = pinnedStore.networkCredentialStampWithLock()
	}
	unlock()
	self.networkRenewer.credentialChanged()
	if logout {
		for _, listener := range self.authLogoutListeners.Get() {
			connect.HandleError(listener.AuthLogout)
		}
		self.authLogoutEvent(logoutGeneration, cause)
	} else {
		for _, listener := range self.accountSignInRequiredListeners.Get() {
			connect.HandleError(listener.AccountSignInRequired)
		}
	}
	return stamp, true
}
