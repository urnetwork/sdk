//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_desktop_host_sign_out.go -- what ends a desktop app's sign-in, and what is said of it on the sign-in page:
//
//	the person   signs out in the app: BeginSignOut once their question was answered, and SignedOut
//	the server   ended it: signed out from another device, or the account or the Team is gone (api_auth_logout_cause.go)
//	a deletion   that the person confirmed in this app. First this computer is cleared of the network, which asks the server
//	             with this very sign-in, then the sign-out follows (sidecar_desktop_host_deleted.go). Until its answer, what
//	             the server says of the sign-in is held back: its report may overtake the answer
//	a leaving    of a Team, in this app
//
// For all but the first the snapshot's SignOutId asks the app to sign out, once, without a question. Somebody who signed in
// meanwhile is never signed out by it.

import (
	"slices"

	"github.com/urnetwork/connect"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// what the sign-in page says after a sign-out that the person didn't ask for here: nothing
	SidecarSignOutNoticeNone = ""
	// another device signed this one out (sessions_signed_out_remotely)
	SidecarSignOutNoticeRemote = "signed_out_remotely"
	// the account or the Team was deleted elsewhere (deleted_network_either)
	SidecarSignOutNoticeDeleted = "network_deleted"
	// it was deleted here, and something of it stayed on this computer (deleted_network_failed)
	SidecarSignOutNoticeEraseFailed = "erase_failed"
	// the same, and the rest goes by itself (deleted_network_waits)
	SidecarSignOutNoticeEraseWaits = "erase_waits"
	// the person left the Team that SignOutNoticeName names (team_left)
	SidecarSignOutNoticeLeftTeam = "left_team"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// what the app says while this computer stays signed in and the account asks for its sign-in: nothing
	SidecarAccountNoticeNone = ""
	// sessions_sign_in_required
	SidecarAccountNoticeSignIn = "sign_in_required"
	// sessions_signed_out_remotely, and then sessions_sign_in_required
	SidecarAccountNoticeRemote = "signed_out_remotely"
)

// The sign-out that the snapshot asks for or that was the last one. The zero one asks for nothing.
type sidecarDesktopSignOut struct {
	// 0 once the app signed out
	id       int64
	noticeId string
	name     string
}

// The person signs out in the app, and its question was answered: the Sidecar closes at once, and stays closed until
// somebody signs in. The app then ends its sign-in, and calls SignedOut.
func (self *SidecarDesktopHost) BeginSignOut() {
	self.do(func() {
		if self.api != nil && self.left == nil {
			self.left = self.signIn
		}
	})
}

// The app's sign-in is gone from the space's API and its local state: what SignOutId asked for, or what the person did.
func (self *SidecarDesktopHost) SignedOut() {
	self.do(func() {
		self.signOut.id = 0
		if self.api != nil {
			self.readSignIn()
		}
	})
}

// The sign-in page has said SignOutNoticeId, where the app says it once.
func (self *SidecarDesktopHost) NoticeSeen() {
	self.do(func() { self.signOut.noticeId, self.signOut.name = "", "" })
}

// The person closed the notice that the account asks for its sign-in.
func (self *SidecarDesktopHost) DismissAccountNotice() {
	self.do(func() {
		if self.api != nil {
			self.api.DismissAccountSignInNotice()
		}
	})
}

// Whether the app may sign the person out now, without their question: SidecarDaemon.MaySignOut, and yes where there is no
// Sidecar to ask about.
func (self *SidecarDesktopHost) MaySignOut() bool {
	daemon := self.GetDaemon()
	return daemon == nil || daemon.MaySignOut()
}

func (self *SidecarDesktopHost) accountNoticeId() string {
	switch {
	case !self.api.HasAccountSignInNotice():
		return SidecarAccountNoticeNone
	case self.api.GetAccountSignInRequiredCause() == AuthLogoutCauseSessionRevoked:
		return SidecarAccountNoticeRemote
	}
	return SidecarAccountNoticeSignIn
}

// Asks the app to sign signIn out. The first reason counts, and nobody else is signed out by it.
func (self *SidecarDesktopHost) askSignOut(signIn *sidecarDesktopSignIn, noticeId string, name string) {
	if signIn == nil || self.left != nil || self.signOut.id != 0 || !signIn.same(self.lastSignIn) || self.signIn != nil && !signIn.same(self.signIn) {
		return
	}
	self.signOutCount += 1
	self.signOut = sidecarDesktopSignOut{id: self.signOutCount, noticeId: noticeId, name: name}
	// nothing of the network opens while the app signs out
	self.left = self.signIn
}

// --- what the space's API says ---

func (self *SidecarDesktopHost) followSignOuts(api *Api) []Sub {
	of := func(step func()) {
		self.do(func() {
			if self.api == api {
				step()
			}
		})
	}
	ends := &sidecarDesktopNetworkEnds{host: self, api: api, of: of, held: map[*apiNetworkEnd]func(){}}
	endsSub := api.addNetworkEndListener(ends)
	return []Sub{
		api.AddAuthLogoutEventListener(sidecarAuthLogoutEventListener(func(generation int64, cause string) {
			of(func() {
				if api.IsAuthLogoutCurrent(generation) {
					self.serverSignedOut(cause)
				}
			})
		})),
		api.AddAccountSignInRequiredListener(sidecarDesktopAccountListener(func() { of(func() {}) })),
		newSub(func() {
			// with the space, on the host's goroutine
			endsSub.Close()
			for _, release := range ends.held {
				go connect.HandleError(release)
			}
			ends.held = nil
		}),
	}
}

type sidecarDesktopAccountListener func()

func (self sidecarDesktopAccountListener) AccountSignInRequired() { self() }

// The server ended the sign-in. The API has dropped it already, or is about to be read without it.
func (self *SidecarDesktopHost) serverSignedOut(cause string) {
	signIn := self.lastSignIn
	if signIn == nil {
		return
	}
	switch cause {
	case AuthLogoutCauseNetworkDeleted:
		if unknown := self.takeUnknownDeletion(signIn); unknown != nil {
			// the person confirmed it here, and only the answer was lost
			self.deletedHere(unknown.signIn, unknown.networkId())
			return
		}
		self.deletedElsewhere(signIn)
		self.askSignOut(signIn, SidecarSignOutNoticeDeleted, "")
	case AuthLogoutCauseSessionRevoked:
		self.askSignOut(signIn, SidecarSignOutNoticeRemote, "")
	default:
		self.askSignOut(signIn, SidecarSignOutNoticeNone, "")
	}
}

// A deletion this app sent whose answer was lost.
type sidecarDesktopUnknownDeletion struct {
	signIn        *sidecarDesktopSignIn
	teamNetworkId string
}

// The network it was of, as far as the sign-in says: a member who deleted their own account is in another network than the
// Team they are signed in to.
func (self *sidecarDesktopUnknownDeletion) networkId() string {
	if self.teamNetworkId != "" || self.signIn.team {
		return self.teamNetworkId
	}
	return self.signIn.networkId.String()
}

func (self *SidecarDesktopHost) takeUnknownDeletion(signIn *sidecarDesktopSignIn) *sidecarDesktopUnknownDeletion {
	i := slices.IndexFunc(self.unknownDeletions, func(unknown *sidecarDesktopUnknownDeletion) bool { return unknown.signIn.same(signIn) })
	if i < 0 {
		return nil
	}
	unknown := self.unknownDeletions[i]
	self.unknownDeletions = slices.Delete(self.unknownDeletions, i, i+1)
	return unknown
}

// See apiNetworkEndListener.
type sidecarDesktopNetworkEnds struct {
	host *SidecarDesktopHost
	api  *Api
	of   func(step func())
	// what lets the server's word on the sign-in through again, by deletion. The host's goroutine alone has it
	held map[*apiNetworkEnd]func()
}

func (self *sidecarDesktopNetworkEnds) networkDeletionSent(deletion *apiNetworkEnd) {
	release := self.api.holdRejectedSignIn()
	self.host.do(func() {
		if self.held == nil {
			release()
			return
		}
		self.held[deletion] = release
	})
}

func (self *sidecarDesktopNetworkEnds) networkDeletionAnswered(deletion *apiNetworkEnd, outcome apiNetworkEndOutcome, networkId string) {
	self.host.do(func() {
		host, release := self.host, self.held[deletion]
		delete(self.held, deletion)
		if release == nil {
			return
		}
		signIn := sidecarDesktopSignInFrom(deletion.byJwt, host.localState)
		if signIn == nil {
			release()
			return
		}
		switch outcome {
		case apiNetworkEndDone:
			host.releases = append(host.releases, release)
			host.deletedHere(signIn, networkId)
		case apiNetworkEndRefused:
			// the network stands, so an earlier try whose answer was lost deleted nothing: whoever deletes it later is
			// somebody else, and only the person's yes erases it here then
			host.unknownDeletions = slices.DeleteFunc(host.unknownDeletions, func(unknown *sidecarDesktopUnknownDeletion) bool { return unknown.signIn.same(signIn) })
			release()
		case apiNetworkEndUnknown:
			host.unknownDeletions = append(host.unknownDeletions, &sidecarDesktopUnknownDeletion{signIn: signIn, teamNetworkId: deletion.teamNetworkId})
			release()
		default:
			release()
		}
	})
}

func (self *sidecarDesktopNetworkEnds) teamLeft(end *apiNetworkEnd) {
	self.of(func() {
		// the sign-in is the one there was as the answer came. In another network it isn't the Team's, and stays
		signIn := sidecarDesktopSignInFrom(end.byJwt, self.host.localState)
		if signIn == nil || signIn.networkId.String() != end.teamNetworkId {
			return
		}
		self.host.askSignOut(signIn, SidecarSignOutNoticeLeftTeam, end.teamNetworkName)
	})
}
