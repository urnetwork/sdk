//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A member signed in to a real Api, on an enrollment the test changes.
type testViewMember struct {
	t   *testing.T
	api *Api

	stateLock  sync.Mutex
	enrollment sidecarViewEnrollment
	enrolled   bool
}

func newTestViewMember(t *testing.T) *testViewMember {
	t.Helper()
	self := &testViewMember{
		t:   t,
		api: newTestCredentialApi(t),
		enrollment: sidecarViewEnrollment{
			networkId:  teamTestSidecarId(t, credentialTestNetworkId),
			sidecarId:  sidecar.NewId(),
			clientId:   sidecar.NewId(),
			generation: 3,
		},
		enrolled: true,
	}
	self.api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	return self
}

// An Api with no transport, and nothing that renews its credential by itself.
func newTestCredentialApi(t *testing.T) *Api {
	t.Helper()
	api := newApi(t.Context(), nil, teamMemberTestApiUrl)
	t.Cleanup(api.Close)
	api.tokenManager.Close()
	testingAwaitAuthBoundary(t, api.tokenManager.done)
	api.networkRenewer = nil
	return api
}

func (self *testViewMember) enroll(change func(enrollment *sidecarViewEnrollment) bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.enrolled = change(&self.enrollment)
}

func (self *testViewMember) open() sidecarViewMember {
	return newSidecarViewSignedIn(self.api, func() (sidecarViewEnrollment, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.enrollment, self.enrolled
	})
}

// The same credential kept by a LocalState, as a device's start keeps it.
func (self *testViewMember) keepIn(store *LocalState) {
	self.t.Helper()
	if err := store.SetByJwt(self.api.networkByJwt); err != nil {
		self.t.Fatal(err)
	}
	self.api.SetNetworkCredentialStore(store)
}

func requireViewMember(t *testing.T, member sidecarViewMember, current bool, when string) {
	t.Helper()
	// asked twice: an answer never comes back once it was no
	for range 2 {
		if member.current() != current {
			t.Fatalf("%s: current is %t", when, !current)
		}
	}
}

// Each end of a sign-in ends the view for good, a sign-in of the same person after it included.
func TestSidecarViewMemberEndsWithItsSignIn(t *testing.T) {
	ends := map[string]func(member *testViewMember){
		"a sign-out": func(member *testViewMember) {
			member.api.SetByJwt("")
		},
		"another member": func(member *testViewMember) {
			member.api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, sidecar.NewId().String()))
		},
		"another network": func(member *testViewMember) {
			member.api.SetByJwt(teamTestNetworkJwt(t, sidecar.NewId().String(), teamTestMemberId))
		},
		"a refused credential": func(member *testViewMember) {
			member.api.rejectByJwt(member.api.GetByJwt(), "")
		},
		"a closed api": func(member *testViewMember) {
			member.api.Close()
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			world := newTestViewMember(t)
			member := world.open()
			requireViewMember(t, member, true, "signed in")
			byJwt := world.api.GetByJwt()
			end(world)
			requireViewMember(t, member, false, name)
			world.api.SetByJwt(byJwt)
			requireViewMember(t, member, false, "signed in again")
		})
	}
}

// A sign-out the store alone has seen counts, and is seen while the store's lock is held, as it is across a write.
func TestSidecarViewMemberSeesTheStoresSignOutWithoutItsLock(t *testing.T) {
	world := newTestViewMember(t)
	store := newLocalState(t.Context(), t.TempDir())
	t.Cleanup(store.Close)
	world.keepIn(store)
	member := world.open()
	requireViewMember(t, member, true, "signed in")

	store.authStateLock.Lock()
	requireViewMember(t, member, true, "while the store writes")
	store.signOutWithLock()
	left := member.current()
	store.authStateLock.Unlock()
	if left {
		t.Fatal("the store's sign-out was not seen")
	}
	if world.open().current() {
		t.Fatal("a view opened over a signed out store")
	}
	if err := store.SetByJwt(world.api.GetByJwt()); err != nil {
		t.Fatal(err)
	}
	requireViewMember(t, member, false, "the same person signed in again")
	requireViewMember(t, world.open(), true, "opened after")
}

// A store has one mark for each sign-in, a stored one it loads included.
func TestSidecarViewMemberStoreMarks(t *testing.T) {
	path := t.TempDir()
	byJwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	seen := map[uint64]bool{}
	mark := func(store *LocalState, isNew bool, when string) {
		t.Helper()
		store.authStateLock.Lock()
		expected := 2 * store.signInGeneration
		if store.signedOut {
			expected += 1
		}
		store.authStateLock.Unlock()
		if got := store.signInMark.Load(); got != expected || seen[got] == isNew {
			t.Fatalf("%s: the mark is %d, not %d; seen before: %t", when, got, expected, seen[got])
		}
		seen[expected] = true
	}
	signIn := func(store *LocalState) {
		t.Helper()
		if err := store.SetByJwt(byJwt); err != nil {
			t.Fatal(err)
		}
	}
	store := newLocalState(t.Context(), path)
	mark(store, true, "opened")
	signIn(store)
	signIn(store)
	mark(store, false, "signed in, and renewed")
	if err := store.Logout(); err != nil {
		t.Fatal(err)
	}
	mark(store, true, "signed out")
	signIn(store)
	mark(store, true, "the same person signed in again")
	store.Close()

	// a process's first sign-in is the one its store holds
	seen = map[uint64]bool{}
	store = newLocalState(t.Context(), path)
	t.Cleanup(store.Close)
	mark(store, true, "loaded")
	signIn(store)
	mark(store, false, "loaded, and renewed")
}

// Renewing the credential and refreshing the device's token are the same sign-in; a renewal that names another person
// is not.
func TestSidecarViewMemberKeepsThroughARenewal(t *testing.T) {
	world := newTestViewMember(t)
	member := world.open()
	renew := func(byJwt string) {
		world.api.mutex.Lock()
		defer world.api.mutex.Unlock()
		world.api.networkByJwt = byJwt
		world.api.deviceAuthGeneration += 1
	}
	renewed := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId) + "renewed"
	renew(renewed)
	requireViewMember(t, member, true, "renewed")
	renew(teamTestNetworkJwt(t, credentialTestNetworkId, sidecar.NewId().String()))
	requireViewMember(t, member, false, "renewed for another member")
	renew(renewed)
	requireViewMember(t, member, false, "renewed again")
}

// Where the account's sign-in is not kept over a restart, the person is the one whose client this device is. What comes
// and goes beside the client ends no view, and another person's sign-in does.
func TestSidecarViewMemberGoesByTheDevicesClient(t *testing.T) {
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	otherUserId := NewId().String()
	otherJwt := credentialTestJwt(t, map[string]any{"network_id": credentialTestNetworkId, "user_id": otherUserId})
	otherClientJwt := credentialTestJwt(t, map[string]any{
		"network_id": credentialTestNetworkId, "user_id": otherUserId,
		"client_id": credentialTestClientId, "device_id": credentialTestDeviceId,
	})
	keptBy := func(clientJwt string) *LocalState {
		store := newTestSealedLocalState(t, t.TempDir(), nil, true)
		if err := store.SetByClientJwt(clientJwt); err != nil {
			t.Fatal(err)
		}
		return store
	}
	started := func() (*testViewMember, *LocalState) {
		world, store := newTestViewMember(t), keptBy(clientJwt)
		world.api.SetByJwt("")
		world.api.restoreAuthorization(store)
		return world, store
	}

	world, store := started()
	member := world.open()
	requireViewMember(t, member, true, "by the client")
	// it administers nothing
	if may, err := sidecarMayStartNetwork(t.Context(), world.api); may || err == nil {
		t.Fatalf("a client may start the network: %t, %v", may, err)
	}
	if outcome := world.api.keepAccountSignIn(otherJwt, store); outcome != AccountSignInOtherAccount {
		t.Fatalf("another person's sign-in: %s", outcome)
	}
	requireViewMember(t, member, true, "with another person's sign-in refused")
	if outcome := world.api.keepAccountSignIn(networkJwt, store); outcome != AccountSignInKept {
		t.Fatalf("the person's sign-in: %s", outcome)
	}
	requireViewMember(t, member, true, "with the account's sign-in")
	owner := installTestDeviceByJwt(t, world.api, store, clientJwt, store.GetInstanceId())
	requireViewMember(t, member, true, "with a device")
	world.api.closeDeviceOwner(owner)
	requireViewMember(t, member, true, "between two runs of the device")

	ends := map[string]func(world *testViewMember, store *LocalState){
		"another person's sign-in": func(world *testViewMember, _ *LocalState) {
			world.api.SetByJwt(otherJwt)
		},
		"another person's client": func(world *testViewMember, _ *LocalState) {
			world.api.restoreAuthorization(keptBy(otherClientJwt))
		},
		"another person's device": func(world *testViewMember, _ *LocalState) {
			other := keptBy(otherClientJwt)
			installTestDeviceByJwt(t, world.api, other, otherClientJwt, other.GetInstanceId())
		},
		"a sign-out": func(world *testViewMember, _ *LocalState) {
			world.api.SetByJwt("")
		},
		"a sign-out that the store alone has seen": func(_ *testViewMember, store *LocalState) {
			if err := store.Logout(); err != nil {
				t.Fatal(err)
			}
		},
		"a refused client": func(world *testViewMember, _ *LocalState) {
			world.api.rejectByJwt(world.api.GetByJwt(), "")
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			world, store := started()
			member := world.open()
			requireViewMember(t, member, true, "by the client")
			end(world, store)
			requireViewMember(t, member, false, name)
			world.api.restoreAuthorization(keptBy(clientJwt))
			requireViewMember(t, member, false, "signed in again")
		})
	}
}

func TestSidecarViewMemberEndsWithItsEnrollment(t *testing.T) {
	ends := map[string]func(enrollment *sidecarViewEnrollment) bool{
		"lost": func(enrollment *sidecarViewEnrollment) bool {
			return false
		},
		"made again": func(enrollment *sidecarViewEnrollment) bool {
			enrollment.generation += 1
			return true
		},
		"another client": func(enrollment *sidecarViewEnrollment) bool {
			enrollment.clientId = sidecar.NewId()
			return true
		},
		"another sidecar": func(enrollment *sidecarViewEnrollment) bool {
			enrollment.sidecarId = sidecar.NewId()
			return true
		},
		"another network": func(enrollment *sidecarViewEnrollment) bool {
			enrollment.networkId = sidecar.NewId()
			return true
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			world := newTestViewMember(t)
			member := world.open()
			requireViewMember(t, member, true, "enrolled")
			before := world.enrollment
			world.enroll(end)
			requireViewMember(t, member, false, name)
			world.enroll(func(enrollment *sidecarViewEnrollment) bool {
				*enrollment = before
				return true
			})
			requireViewMember(t, member, false, "enrolled as before")
		})
	}
}

// A daemon that has not said its sidecar yet is followed, and held to what it says first.
func TestSidecarViewMemberTakesADaemonsFirstWord(t *testing.T) {
	world := newTestViewMember(t)
	world.enrollment = sidecarViewEnrollment{networkId: world.enrollment.networkId}
	member := world.open()
	requireViewMember(t, member, true, "nothing said")
	world.enroll(func(enrollment *sidecarViewEnrollment) bool {
		enrollment.sidecarId = sidecar.NewId()
		enrollment.generation = 1
		return true
	})
	requireViewMember(t, member, true, "said")
	world.enroll(func(enrollment *sidecarViewEnrollment) bool {
		enrollment.sidecarId = sidecar.NewId()
		return true
	})
	requireViewMember(t, member, false, "said another")
}

func TestSidecarViewMemberOpensForNobody(t *testing.T) {
	requireViewMember(t, newSidecarViewMember(nil, nil), false, "with nothing")

	world := newTestViewMember(t)
	requireViewMember(t, newSidecarViewMember(nil, world.api), false, "with no sidecar")

	world.enrolled = false
	requireViewMember(t, world.open(), false, "with no enrollment")

	world.enrolled = true
	world.enrollment.networkId = sidecar.NewId()
	requireViewMember(t, world.open(), false, "in another network")

	world = newTestViewMember(t)
	world.api.SetByJwt("")
	requireViewMember(t, world.open(), false, "signed out")

	// a real local Sidecar that never enrolled
	local := newTestSidecarWorld(t).open(t)
	world = newTestViewMember(t)
	requireViewMember(t, newSidecarViewMember(local, world.api), false, "on a device that is not enrolled")
}

// A member with no team is its user.
func TestSidecarViewPersonIsTheUserWithoutAMember(t *testing.T) {
	person, ok := sidecarViewPersonOf(teamTestNetworkJwt(t, credentialTestNetworkId, ""))
	if !ok || person.memberId != person.userId || person.networkId != teamTestSidecarId(t, credentialTestNetworkId) {
		t.Fatalf("read %v, %t", person, ok)
	}
	for _, byJwt := range []string{"", "not a token", credentialTestJwt(t, map[string]any{"network_id": credentialTestNetworkId})} {
		if _, ok := sidecarViewPersonOf(byJwt); ok {
			t.Fatalf("%q names a person", byJwt)
		}
	}
}

func TestSidecarViewLocalEnrollment(t *testing.T) {
	identity := &sidecar.SidecarIdentity{NetworkId: sidecar.NewId(), SidecarId: sidecar.NewId(), ClientId: sidecar.NewId(), Generation: 2}
	for _, c := range []struct {
		status sidecar.SidecarStatus
		runs   bool
	}{
		{sidecar.SidecarStatus{State: sidecar.SidecarStateOnline}, true},
		{sidecar.SidecarStatus{State: sidecar.SidecarStateOffline}, true},
		{sidecar.SidecarStatus{State: sidecar.SidecarStateLocked}, false},
		// nobody used it for a while: it is this person's still
		{sidecar.SidecarStatus{State: sidecar.SidecarStateLocked, IdleLocked: true}, true},
		{sidecar.SidecarStatus{State: sidecar.SidecarStateUnenrolled}, false},
		{sidecar.SidecarStatus{State: sidecar.SidecarStateRevoked}, false},
	} {
		if _, ok := sidecarViewLocalEnrollmentOf(c.status, identity); ok != c.runs {
			t.Errorf("%+v runs: %t", c.status, ok)
		}
		if _, ok := sidecarViewLocalEnrollmentOf(c.status, nil); ok {
			t.Errorf("%+v runs with no identity", c.status)
		}
	}
}

// A daemon paired to the member's network keeps the view while no daemon answers, and ends it once it is closed.
func TestSidecarViewMemberOnADaemon(t *testing.T) {
	networkId, err := ParseId(credentialTestNetworkId)
	if err != nil {
		t.Fatal(err)
	}
	backend := newSidecarRemoteBackend(t.Context(), func(context.Context) (sidecarControlChannel, error) {
		return nil, errors.New("no daemon answers")
	}, defaultSidecarRemoteSettings(), nil, nil)
	t.Cleanup(backend.close)
	say := func(state string, generation int64) {
		backend.stateLock.Lock()
		defer backend.stateLock.Unlock()
		backend.networkId = networkId
		backend.status.state, backend.status.generation = state, generation
	}
	world := newTestViewMember(t)
	open := func() (*Sidecar, sidecarViewMember) {
		owner := &Sidecar{ctx: t.Context(), remote: backend}
		return owner, newSidecarViewMember(owner, world.api)
	}

	_, member := open()
	requireViewMember(t, member, false, "before a pairing")

	say(sidecarRemoteStateOnline, 1)
	owner, member := open()
	requireViewMember(t, member, true, "paired")
	say(sidecarRemoteStateOffline, 1)
	requireViewMember(t, member, true, "with no daemon answering")
	func() {
		owner.stateLock.Lock()
		defer owner.stateLock.Unlock()
		owner.closed = true
	}()
	requireViewMember(t, member, false, "closed")

	_, member = open()
	say(sidecarRemoteStateLocked, 1)
	requireViewMember(t, member, false, "locked")

	say(sidecarRemoteStateOnline, 1)
	_, member = open()
	say(sidecarRemoteStateOnline, 2)
	requireViewMember(t, member, false, "enrolled again")
}

// The app's snapshots ask while the sign-in changes, and none is told yes after a no.
func TestSidecarViewMemberIsAskedFromManyGoroutines(t *testing.T) {
	world := newTestViewMember(t)
	member := world.open()
	var asking sync.WaitGroup
	for range 4 {
		asking.Add(1)
		go func() {
			defer asking.Done()
			for member.current() {
			}
			if member.current() {
				t.Error("current again")
			}
		}()
	}
	world.api.SetByJwt("")
	asking.Wait()
}
