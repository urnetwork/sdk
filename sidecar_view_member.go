//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_view_member.go -- whose data a view shows: the member who was signed in when it opened, on the device
// enrollment it opened with. A view asks before and after each read, before each write and at each snapshot, and shows
// nothing once this is no longer so (sidecarViewHooks.member).
//
// What ends it, for good: a sign-out, another sign-in, a sign-in of the same person after a sign-out, a network
// credential the server refused, an enrollment that was lost, revoked, locked or made again, another network on the
// daemon, and a closed Api or Sidecar. A renewed credential, a device token refreshed and a lost connection do not.
// Where this device's client says who is signed in (api_client_sign_in.go), nor does the account's sign-in, as it comes
// or is refused.
//
// This binds the view to the app's sign-in. Which member the device belongs to is the core's to prove, with its signed
// config, in the calls that name an expected member (SearchRunsForMember, MembersForMemberWithApi and their like).
//
// It is asked on any goroutine and often, so it reads memory alone and waits for no lock held across a file or a
// network call.

import (
	"sync"

	"github.com/urnetwork/sidecar"
)

// The network and the person a credential names, unverified. A personal sign-in, with no member claim, names its user
// as the member.
type sidecarViewPerson struct {
	networkId sidecar.Id
	userId    sidecar.Id
	memberId  sidecar.Id
}

// The person of the network credential byJwt; false for one that names no network and user, or that names a client.
func sidecarViewPersonOf(byJwt string) (sidecarViewPerson, bool) {
	if credentialNamesClient(byJwt) {
		return sidecarViewPerson{}, false
	}
	return sidecarViewPersonNamedBy(byJwt)
}

// The person signed in, by the account's sign-in or by this device's client.
func (self apiSignedIn) person() (sidecarViewPerson, bool) {
	if self.byClient {
		return sidecarViewPersonNamedBy(self.byJwt)
	}
	return sidecarViewPersonOf(self.byJwt)
}

func sidecarViewPersonNamedBy(byJwt string) (sidecarViewPerson, bool) {
	claims, ok := unverifiedCredentialClaims(byJwt)
	if !ok {
		return sidecarViewPerson{}, false
	}
	idOf := func(name string) sidecar.Id {
		text, _ := claims[name].(string)
		id, _ := sidecar.ParseId(text)
		return id
	}
	person := sidecarViewPerson{networkId: idOf("network_id"), userId: idOf("user_id")}
	person.memberId = person.userId
	if claims["member_id"] != nil {
		person.memberId = idOf("member_id")
	}
	return person, person.networkId != (sidecar.Id{}) && person.userId != (sidecar.Id{}) && person.memberId != (sidecar.Id{})
}

// The sign-in and the enrollment a view opened under. Safe for concurrent use.
type sidecarViewSignedIn struct {
	api *Api
	// the enrollment now; false while this device has none it can run
	enrollmentNow func() (sidecarViewEnrollment, bool)

	person      sidecarViewPerson
	storeSignIn uint64

	stateLock sync.Mutex
	left      bool
	// with the credential whose person was compared last
	signedIn   apiSignedIn
	enrollment sidecarViewEnrollment
}

// The member signed in to api on owner's device. One who is not signed in there now never is by this value: the app
// opens the view again after a sign-in.
func newSidecarViewMember(owner *Sidecar, api *Api) sidecarViewMember {
	return newSidecarViewSignedIn(api, func() (sidecarViewEnrollment, bool) {
		return sidecarViewEnrollmentOf(owner)
	})
}

// The member signed in to api on a device of theirs that is out of the network: for the storage it kept, and for
// nothing else (sidecar_storage_signed_out.go).
func newSidecarViewRemovedMember(owner *Sidecar, api *Api) sidecarViewMember {
	return newSidecarViewSignedIn(api, func() (sidecarViewEnrollment, bool) {
		return sidecarViewRemovedEnrollmentOf(owner)
	})
}

// Who member is, which an act over a daemon names: zero for nobody.
func sidecarViewMemberId(member sidecarViewMember) sidecar.Id {
	if signedIn, ok := member.(*sidecarViewSignedIn); ok {
		return signedIn.person.memberId
	}
	return sidecar.Id{}
}

func newSidecarViewSignedIn(api *Api, enrollmentNow func() (sidecarViewEnrollment, bool)) *sidecarViewSignedIn {
	self := &sidecarViewSignedIn{
		api:           api,
		enrollmentNow: enrollmentNow,
	}
	if api == nil {
		self.left = true
		return self
	}
	self.signedIn = api.signedIn()
	// the store may have seen a sign-out that the Api has not yet
	signedOut := false
	if store := self.signedIn.store; store != nil {
		self.storeSignIn = store.signInMark.Load()
		signedOut = isSignedOutMark(self.storeSignIn)
	}
	person, ok := self.signedIn.person()
	enrollment, enrolled := enrollmentNow()
	self.person = person
	self.enrollment = enrollment
	self.left = signedOut || !ok || !enrolled || person.networkId != enrollment.networkId
	return self
}

// Whether the member is signed in here still. Once it is not, it never is again.
func (self *sidecarViewSignedIn) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.left {
		self.left = !self.signedInWithLock() || !self.enrolledWithLock()
	}
	return !self.left
}

func (self *sidecarViewSignedIn) signedInWithLock() bool {
	if self.api.ctx.Err() != nil {
		return false
	}
	now := self.api.signedIn()
	if store := now.store; !now.is(self.signedIn) || store != nil && (store.ctx.Err() != nil || store.signInMark.Load() != self.storeSignIn) {
		return false
	}
	// a renewal brings another credential
	if now.byJwt != self.signedIn.byJwt {
		if person, ok := now.person(); !ok || person != self.person {
			return false
		}
		self.signedIn = now
	}
	return true
}

func (self *sidecarViewSignedIn) enrolledWithLock() bool {
	enrollment, ok := self.enrollmentNow()
	if !ok || !self.enrollment.is(&enrollment) {
		return false
	}
	// what a daemon said first now counts as well
	self.enrollment = enrollment
	return true
}
