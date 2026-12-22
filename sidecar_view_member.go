//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_view_member.go -- whose data a view shows: the member who was signed in when it opened, on the device
// enrollment it opened with. A view asks before and after each read, before each write and at each snapshot, and shows
// nothing once this is no longer so (sidecarViewHooks.member).
//
// What ends it, for good: a sign-out, another sign-in, a sign-in of the same person after a sign-out, a network
// credential the server refused, an enrollment that was lost, revoked, locked or made again, another network on the
// daemon, and a closed Api or Sidecar. A renewed credential, a device token refreshed and a lost connection do not.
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
	claims, ok := unverifiedCredentialClaims(byJwt)
	if !ok || claims["client_id"] != nil {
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

// One enrollment of this device. A daemon's sidecar and generation are zero until it has said them.
type sidecarViewEnrollment struct {
	networkId  sidecar.Id
	sidecarId  sidecar.Id
	clientId   sidecar.Id
	generation int64
}

// Whether later is this enrollment still, as far as each has been said.
func (self *sidecarViewEnrollment) is(later *sidecarViewEnrollment) bool {
	return self.networkId == later.networkId &&
		(self.sidecarId == (sidecar.Id{}) || self.sidecarId == later.sidecarId) &&
		(self.clientId == (sidecar.Id{}) || self.clientId == later.clientId) &&
		(self.generation == 0 || self.generation == later.generation)
}

// The sign-in and the enrollment a view opened under. Safe for concurrent use.
type sidecarViewSignedIn struct {
	api *Api
	// the enrollment now; false while this device has none it can run
	enrollmentNow func() (sidecarViewEnrollment, bool)

	person       sidecarViewPerson
	networkEpoch uint64
	store        *LocalState
	storeSignIn  uint64

	stateLock  sync.Mutex
	left       bool
	enrollment sidecarViewEnrollment
	// the credential whose person was compared last: a renewal brings another
	comparedByJwt string
}

// The member signed in to api on owner's device. One who is not signed in there now never is by this value: the app
// opens the view again after a sign-in.
func newSidecarViewMember(owner *Sidecar, api *Api) sidecarViewMember {
	return newSidecarViewSignedIn(api, func() (sidecarViewEnrollment, bool) {
		return sidecarViewEnrollmentOf(owner)
	})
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
	byJwt := ""
	func() {
		api.mutex.Lock()
		defer api.mutex.Unlock()
		byJwt, self.networkEpoch, self.store = api.networkByJwt, api.networkByJwtGeneration, api.networkByJwtStore
	}()
	// the store may have seen a sign-out that the Api has not yet
	signedOut := false
	if self.store != nil {
		self.storeSignIn = self.store.signInMark.Load()
		signedOut = isSignedOutMark(self.storeSignIn)
	}
	person, ok := sidecarViewPersonOf(byJwt)
	enrollment, enrolled := enrollmentNow()
	self.person = person
	self.enrollment = enrollment
	self.comparedByJwt = byJwt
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
	byJwt := ""
	same := func() bool {
		self.api.mutex.Lock()
		defer self.api.mutex.Unlock()
		byJwt = self.api.networkByJwt
		return self.api.networkByJwtGeneration == self.networkEpoch && self.api.networkByJwtStore == self.store
	}()
	if !same || self.store != nil && (self.store.ctx.Err() != nil || self.store.signInMark.Load() != self.storeSignIn) {
		return false
	}
	if byJwt != self.comparedByJwt {
		person, ok := sidecarViewPersonOf(byJwt)
		if !ok || person != self.person {
			return false
		}
		self.comparedByJwt = byJwt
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

// The enrollment of owner's device, on its core or as its daemon says; false once closed, and while it is locked,
// revoked or not enrolled.
func sidecarViewEnrollmentOf(owner *Sidecar) (sidecarViewEnrollment, bool) {
	if owner == nil {
		return sidecarViewEnrollment{}, false
	}
	local, remote, closed := func() (*sidecar.Sidecar, sidecarBackend, bool) {
		owner.stateLock.Lock()
		defer owner.stateLock.Unlock()
		return owner.local, owner.remote, owner.closed
	}()
	if closed {
		return sidecarViewEnrollment{}, false
	}
	switch {
	case local != nil:
		return sidecarViewLocalEnrollmentOf(local.Status().State, local.Identity())
	case remote != nil:
		state, _ := remote.state()
		networkId, err := sidecar.ParseId(sidecarSupportNetwork(remote))
		if err != nil {
			return sidecarViewEnrollment{}, false
		}
		enrollment := sidecarViewEnrollment{networkId: networkId, generation: remote.generation()}
		if sidecarId := remote.sidecarId(); sidecarId != nil {
			enrollment.sidecarId = sidecar.Id(sidecarId.id)
		}
		return enrollment, state == sidecarRemoteStateOnline || state == sidecarRemoteStateOffline
	}
	return sidecarViewEnrollment{}, false
}

func sidecarViewLocalEnrollmentOf(state sidecar.SidecarState, identity *sidecar.SidecarIdentity) (sidecarViewEnrollment, bool) {
	if identity == nil || state != sidecar.SidecarStateOnline && state != sidecar.SidecarStateOffline {
		return sidecarViewEnrollment{}, false
	}
	return sidecarViewEnrollment{
		networkId:  identity.NetworkId,
		sidecarId:  identity.SidecarId,
		clientId:   identity.ClientId,
		generation: identity.Generation,
	}, true
}
