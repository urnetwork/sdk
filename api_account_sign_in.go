//go:build !sidecar_page

package sdk

// The account's sign-in on a device that stays signed in with its client (§18.7, D-SDK-11).
//
// A space with NetworkSpaceValues.SessionOnlyNetworkCredential keeps no network credential on disk, since programs of
// the same user could read it. After a restart the device works as before, and Api.HasNetworkCredential is false: the
// calls that administer the network or the account fail with ErrNetworkCredentialRequired before they are sent. When
// the person opens something that needs one of them, the app asks for a sign-in and hands its token to
// NetworkSpace.KeepAccountSignIn, which signs nothing out. One sign-in serves until the app ends.
//
//	  start ──▶ the client's credential alone ──▶ KeepAccountSignIn ──▶ account pages work
//	                  ▲                                                       │
//	                  └───────────────── the app ends ────────────────────────┘

import (
	"context"
	"fmt"
	"time"

	"github.com/urnetwork/connect"
)

// What NetworkSpace.KeepAccountSignIn answers. Keep these untyped so gomobile exports them on every app platform.
const (
	// The account's calls work until the app ends.
	AccountSignInKept = "kept"
	// The person signed in to another account than this device's. Nothing changed: say so, and offer to sign in again.
	AccountSignInOtherAccount = "other_account"
	// The token is no person's sign-in, or this device isn't signed in: the app's ordinary sign-in is the way.
	AccountSignInNotUsable = "not_usable"
	// The sign-in could not be written where this space keeps it. Nothing changed.
	AccountSignInNotStored = "not_stored"
)

const (
	// How long the first repeat of an unanswered settleStoredSignIn waits, doubling up to the second value.
	storedSignInRetryTimeout    = 30 * time.Second
	storedSignInMaxRetryTimeout = 30 * time.Minute
)

// Keeps byJwt, which a sign-in just answered, as the account's sign-in beside this device's client. The client, the
// device and the VPN stay as they are, unlike with Api.SetByJwt and LocalState.SetByJwt, which start a new sign-in. It
// is kept only for the same person in the same network as the device's client. Answers AccountSignInKept or why not.
func (self *NetworkSpace) KeepAccountSignIn(byJwt string) string {
	var localState *LocalState
	if self.asyncLocalState != nil {
		localState = self.asyncLocalState.localState
	}
	return self.api.keepAccountSignIn(byJwt, localState)
}

func (self *Api) keepAccountSignIn(byJwt string, localState *LocalState) string {
	outcome := self.installAccountSignIn(byJwt, localState)
	if outcome == AccountSignInKept {
		self.networkRenewer.credentialChanged()
		self.networkSessionsChanged(&NetworkSessionsRevision{})
	}
	return outcome
}

// Installs the sign-in under the order every change of a credential takes: auth mutation, LocalState, Api.
func (self *Api) installAccountSignIn(byJwt string, localState *LocalState) string {
	self.authMutationLock.Lock()
	defer self.authMutationLock.Unlock()
	self.mutex.Lock()
	deviceByJwt := self.byJwt
	self.mutex.Unlock()
	sessionOnly := false
	if localState != nil {
		localState.authStateLock.Lock()
		defer localState.authStateLock.Unlock()
		state, err := localState.loadAuthStateLocked()
		if err != nil {
			return AccountSignInNotStored
		}
		if deviceByJwt == "" {
			// no device runs yet: the one the space starts from
			deviceByJwt = state.ByClientJwt
		}
		sessionOnly = localState.sessionOnlyNetworkCredential()
	}
	if outcome := accountSignInFor(byJwt, deviceByJwt); outcome != AccountSignInKept {
		return outcome
	}
	var store *LocalState
	if localState != nil {
		stored := false
		err := localState.updateAuthStateWithLock(func(state *persistedLocalAuthState) (bool, error) {
			if accountSignInFor(byJwt, state.ByClientJwt) != AccountSignInKept {
				// the store is another sign-in's, or keeps none: this one lives in memory
				return false, nil
			}
			localState.signInMethodUnknown = false
			// a session-only store drops it as it writes (persistedAuthState)
			state.ByJwt = byJwt
			state.setAccountSignInRequired(false, "")
			stored = true
			return true, nil
		})
		if err != nil {
			return AccountSignInNotStored
		}
		if stored && !sessionOnly {
			store = localState
		}
	}
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.networkByJwt = byJwt
	self.networkByJwtRejected = ""
	self.networkByJwtStore = store
	self.networkByJwtSessionOnly = store == nil
	self.networkCredentialChangedWithLock()
	self.signInRejected = false
	self.signInRejectionCause = ""
	self.accountSignInNoticePending = false
	self.accountSignInNoticeStore = nil
	return AccountSignInKept
}

// Attaches the stored sign-in to the API's calls while no device of this space runs: at the app's start, and after a
// device closed, which leaves the API without a credential (Api.closeDeviceOwner). The network credential goes where the
// store has one, else the device's client, beside which the sign-in that the API holds for the same person stays, so a
// device that starts again asks for none. Nothing changes where the store has neither.
func (self *NetworkSpace) RestoreApiAuthorization() {
	if self.asyncLocalState != nil {
		self.api.restoreAuthorization(self.asyncLocalState.localState)
	}
}

func (self *Api) restoreAuthorization(localState *LocalState) {
	if !self.installStoredAuthorization(localState) {
		return
	}
	if self.tokenManager != nil {
		self.tokenManager.TokenChanged()
	}
	self.networkRenewer.credentialChanged()
	self.networkSessionsChanged(&NetworkSessionsRevision{})
}

// Reports whether the store had a credential.
func (self *Api) installStoredAuthorization(localState *LocalState) bool {
	self.authMutationLock.Lock()
	defer self.authMutationLock.Unlock()
	localState.authStateLock.Lock()
	defer localState.authStateLock.Unlock()
	state, err := localState.loadAuthStateLocked()
	if err != nil {
		return false
	}
	self.mutex.Lock()
	defer self.mutex.Unlock()
	byJwt := state.ByJwt
	// a sign-in that the server refused isn't taken up again
	stored := byJwt != "" && byJwt != self.networkByJwtRejected
	if !stored {
		byJwt = state.ByClientJwt
	}
	if byJwt == "" {
		return false
	}
	self.deviceAuthGeneration += 1
	self.setByJwtWithLock(byJwt)
	self.deviceAuthOwner = nil
	self.rejectedByJwt = ""
	if stored {
		self.setLoginNetworkByJwtWithLock(byJwt)
		self.newLoginWithLock(byJwt)
	}
	self.keepClientSignInWithLock(localState, state.ByClientJwt)
	if !stored && self.networkByJwt != "" && accountSignInFor(self.networkByJwt, byJwt) != AccountSignInKept {
		self.networkByJwt = ""
		self.networkByJwtStore = nil
		self.networkByJwtSessionOnly = false
		self.networkCredentialChangedWithLock()
	}
	return true
}

// Whether byJwt is a sign-in of the person whose device holds deviceByJwt. Both are read unverified: the server judges
// each call by the credential itself, and this only keeps two accounts from being mixed in one app.
func accountSignInFor(byJwt string, deviceByJwt string) string {
	networkId, ok := credentialNetworkId(byJwt)
	if !ok || !isNetworkCredential(byJwt) || !credentialNamesClient(deviceByJwt) {
		return AccountSignInNotUsable
	}
	memberId, ok := credentialMemberId(byJwt)
	if !ok {
		return AccountSignInNotUsable
	}
	deviceNetworkId, networkOk := credentialNetworkId(deviceByJwt)
	deviceMemberId, memberOk := credentialMemberId(deviceByJwt)
	if !networkOk || !memberOk {
		return AccountSignInNotUsable
	}
	if networkId != deviceNetworkId || memberId != deviceMemberId {
		return AccountSignInOtherAccount
	}
	return AccountSignInKept
}

// Ends a session-only store's sign-in from an earlier run, once the server says that its account has a sign-in method.
// A legacy guest network has none and could never sign in again, so its sign-in stays stored until one is added
// (AddAuth). Until the server answers it stays too, and the read repeats.
func (self *Api) settleStoredSignIn(localState *LocalState) {
	if localState == nil || !localState.sessionOnlyNetworkCredential() || localState.GetByJwt() == "" ||
		!localState.storedSignInSettling.CompareAndSwap(false, true) {
		return
	}
	go connect.HandleError(func() {
		defer localState.storedSignInSettling.Store(false)
		for retryTimeout := storedSignInRetryTimeout; ; retryTimeout = min(2*retryTimeout, storedSignInMaxRetryTimeout) {
			byJwt := localState.GetByJwt()
			if byJwt == "" {
				return
			}
			if balance, err := self.subscriptionBalanceWithContext(self.ctx); err == nil && balance != nil {
				if !balance.Guest {
					self.endStoredSignIn(localState, byJwt)
				}
				return
			}
			select {
			case <-self.ctx.Done():
				return
			case <-localState.ctx.Done():
				return
			case <-time.After(retryTimeout):
			}
		}
	})
}

// Takes byJwt out of a session-only store. The Api keeps it until the app ends.
func (self *Api) endStoredSignIn(localState *LocalState, byJwt string) {
	self.authMutationLock.Lock()
	err := localState.endStoredNetworkCredential(byJwt)
	if err == nil {
		self.mutex.Lock()
		if self.networkByJwtStore == localState {
			// the same sign-in, now renewed in memory only
			self.networkByJwtStore = nil
			self.networkByJwtSessionOnly = true
		}
		self.mutex.Unlock()
	}
	self.authMutationLock.Unlock()
	if err != nil {
		self.logger().Infof("[api]the stored sign-in was not removed: %s\n", err)
		return
	}
	self.networkRenewer.credentialChanged()
}

// Removes the stored network credential while it is still byJwt and a client keeps the device signed in.
func (self *LocalState) endStoredNetworkCredential(byJwt string) error {
	return self.updateAuthState(func(state *persistedLocalAuthState) (bool, error) {
		if state.ByJwt != byJwt || state.ByClientJwt == "" {
			return false, nil
		}
		self.signInMethodUnknown = false
		state.ByJwt = ""
		return true, nil
	})
}

// The network's plan, read under ctx (SubscriptionBalance).
func (self *Api) subscriptionBalanceWithContext(ctx context.Context) (*SubscriptionBalanceResult, error) {
	return connect.HttpGetWithRawFunction(
		ctx,
		self.getHttpGetRaw(),
		fmt.Sprintf("%s/subscription/balance", self.apiUrl),
		self.GetByJwt(),
		&SubscriptionBalanceResult{},
		connect.NewNoopApiCallback[*SubscriptionBalanceResult](),
	)
}
