//go:build !ios_extension && !js

// The app's own sign-out, which leaves this phone's Sidecar where it is (owner decision 1250). Every way out of a network
// asks the sign-out's question first where a storage or unsaved work would be deleted or left here: Sign out, switching
// networks, and this device's own row under Sessions. A page can't miss that by mistake:
//
//	the app       has one function that signs the person out. For a sign-out the person chose it asks MaySignOut first,
//	              and where that says no it does nothing but open SidecarSignOutViewController (AskIfAnythingIsLost)
//	the question  ends in Done, whatever the person chose there, and from then on MaySignOut says yes: nobody is held in
//	              the app. Where nothing is lost it says so by itself, without a word on the screen
//	a session     RevokeSession sends nothing for this phone's own while MaySignOut says no, and says why
//
// A sign-in that the server ended needs no question: the person is out already, and everything here stays for their next
// sign-in.

package sdk

import (
	"sync"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Whether the app may sign the person out of itself now. No where this phone has a state of theirs in the network and the
// sign-out's question hasn't been answered.
func (self *SidecarAppHost) MaySignOut() bool {
	var account *sidecarAppAccount
	instance, may := func() (string, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		account = self.account
		return self.place.instance, self.closed || account == nil || account.namesNobody() || account.sameSignIn(self.leavingAccount) ||
			self.signedOutWithLock() || self.endedWithLock()
	}()
	// the state and not the enrollment: a new sign-in of the same person finds the storage before it is enrolled
	return may || self.platform.signInCause(account.device) != "" || !self.platform.keepsState(instance)
}

// The question of the sign-out was answered, or the server ended the sign-in: the app may sign out of it from now on. The
// next sign-in is asked again.
func (self *SidecarAppHost) leave(account *sidecarAppAccount) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if account == nil {
		account = self.account
	}
	self.leavingAccount = account
}

// The hosts of this process, which is a phone app's one. The Sessions page's controller has none to ask.
var sidecarAppHosts = struct {
	stateLock sync.Mutex
	hosts     map[*SidecarAppHost]bool
}{hosts: map[*SidecarAppHost]bool{}}

func (self *SidecarAppHost) setRunning(running bool) {
	sidecarAppHosts.stateLock.Lock()
	defer sidecarAppHosts.stateLock.Unlock()
	if running {
		sidecarAppHosts.hosts[self] = true
	} else {
		delete(sidecarAppHosts.hosts, self)
	}
}

// Whether the person of byJwt is signed in on a phone here that asks them before they sign out.
func sidecarAsksBeforeSignOut(byJwt string) bool {
	networkId, named := credentialNetworkId(byJwt)
	memberId, ok := credentialMemberId(byJwt)
	if !named || !ok {
		return false
	}
	for _, host := range runningSidecarAppHosts() {
		if host.isSignedIn(networkId, memberId) && !host.MaySignOut() {
			return true
		}
	}
	return false
}

func runningSidecarAppHosts() []*SidecarAppHost {
	sidecarAppHosts.stateLock.Lock()
	defer sidecarAppHosts.stateLock.Unlock()
	hosts := []*SidecarAppHost{}
	for host := range sidecarAppHosts.hosts {
		hosts = append(hosts, host)
	}
	return hosts
}

func (self *SidecarAppHost) isSignedIn(networkId connect.Id, memberId connect.Id) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.account != nil && self.account.person() == sidecarAppPerson{networkId: sidecar.Id(networkId), memberId: sidecar.Id(memberId)}
}
