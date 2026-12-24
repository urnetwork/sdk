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
	"maps"
	"slices"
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

// What in this process asks the person before the app signs them out: a phone's SidecarAppHost, or a desktop's
// SidecarDaemon. Safe for concurrent use.
type sidecarSignOutAsker interface {
	isSignedIn(networkId connect.Id, memberId connect.Id) bool
	MaySignOut() bool
}

// The open ones, which is one in an app. The Sessions page's controller has none to ask.
var sidecarSignOutAskers = struct {
	stateLock sync.Mutex
	open      map[sidecarSignOutAsker]bool
}{open: map[sidecarSignOutAsker]bool{}}

func setSidecarSignOutAsker(asker sidecarSignOutAsker, open bool) {
	sidecarSignOutAskers.stateLock.Lock()
	defer sidecarSignOutAskers.stateLock.Unlock()
	if open {
		sidecarSignOutAskers.open[asker] = true
	} else {
		delete(sidecarSignOutAskers.open, asker)
	}
}

// Whether the person of byJwt is signed in here in an app that asks them before they sign out.
func sidecarAsksBeforeSignOut(byJwt string) bool {
	networkId, named := credentialNetworkId(byJwt)
	memberId, ok := credentialMemberId(byJwt)
	if !named || !ok {
		return false
	}
	askers := func() []sidecarSignOutAsker {
		sidecarSignOutAskers.stateLock.Lock()
		defer sidecarSignOutAskers.stateLock.Unlock()
		return slices.Collect(maps.Keys(sidecarSignOutAskers.open))
	}()
	for _, asker := range askers {
		if asker.isSignedIn(networkId, memberId) && !asker.MaySignOut() {
			return true
		}
	}
	return false
}

func (self *SidecarAppHost) isSignedIn(networkId connect.Id, memberId connect.Id) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.account != nil && self.account.person() == sidecarAppPerson{networkId: sidecar.Id(networkId), memberId: sidecar.Id(memberId)}
}
