//go:build js && !sidecar_page

package sdk

// api_sign_in_again_js.go -- a page's sign-in replaced by another of the same person.

// ReplaceSignIn installs byJwt in place of the network token that the Api signs in with, where both are the same
// person's in the same network: renewed, or signed in again. It is the same sign-in to what is open, as a renewal is
// (commitNetworkRenewal): the network credential keeps its generation, so a view goes on with what it holds. Reports
// false and changes nothing for any other token, which SetByJwt installs as a new login.
func (self *Api) ReplaceSignIn(byJwt string) bool {
	self.authMutationLock.Lock()
	self.mutex.Lock()
	previous := self.networkByJwt
	memberId, named := credentialMemberId(byJwt)
	previousMemberId, previousNamed := credentialMemberId(previous)
	replaces := self.byJwt == previous && self.networkByJwtStore == nil && renewableNetworkCredential(previous) &&
		validateRenewedNetworkJwt(previous, byJwt) == nil && named && previousNamed && memberId == previousMemberId
	changed := replaces && previous != byJwt
	if changed {
		self.deviceAuthGeneration += 1
		self.setByJwtWithLock(byJwt)
		self.networkByJwt = byJwt
		self.networkRenewalHalted = false
	}
	tokenManager := self.tokenManager
	self.mutex.Unlock()
	self.authMutationLock.Unlock()

	if changed {
		if tokenManager != nil {
			tokenManager.TokenChanged()
		}
		self.networkRenewer.credentialChanged()
		self.networkSessionsChanged(&NetworkSessionsRevision{})
	}
	return replaces
}
