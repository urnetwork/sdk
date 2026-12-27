//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The time a call has under a lock that is never let go, and the least a held lock keeps a call waiting.
const (
	testTeamOwnerHeldTimeout = 200 * time.Millisecond
	testTeamOwnerHeldWait    = 50 * time.Millisecond
)

// Right after pairing other calls hold these locks for a moment. The check waits for them, so an Owner is never told
// they aren't one, and nobody else is told that they are.
func TestSidecarTeamOwnerWaitsForAHeldLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, jwt, gets := owner.api(t, ctx, nil)
	team := owner.local.Team()
	store := backTestTeamEnrolledApi(t, api, jwt)
	networkId, memberId := owner.wire.networkId.String(), owner.memberId.String()
	for _, held := range []struct {
		name string
		lock sync.Locker
	}{
		{"sign-in", &api.authMutationLock},
		{"api", &api.mutex},
		{"credential store", &store.authStateLock},
		{"sidecar", &owner.local.stateLock},
	} {
		answers := make(chan bool, 2)
		held.lock.Lock()
		go func() { answers <- team.IsOwnerForMemberWithApi(api, networkId, memberId) }()
		go func() { answers <- team.IsOwnerForMemberWithApi(api, networkId, sidecar.NewId().String()) }()
		select {
		case answer := <-answers:
			t.Errorf("the check answered %t under the held %s lock", answer, held.name)
			answers <- answer
		case <-time.After(testTeamOwnerHeldWait):
		}
		held.lock.Unlock()
		owners := 0
		for range 2 {
			select {
			case answer := <-answers:
				if answer {
					owners += 1
				}
			case <-ctx.Done():
				t.Fatalf("the check never answered after the %s lock was let go", held.name)
			}
		}
		if owners != 1 {
			t.Errorf("after the %s lock was let go %d of the Owner and a stranger were owners, want the Owner alone", held.name, owners)
		}
	}
	if gets.Load() != 0 {
		t.Fatal("the role check read a directory")
	}
}

// The app only needs one signed role. A directory request would expose unrelated members.
func TestSidecarTeamOwnerForMemberWithApi(t *testing.T) {
	type ownerReader interface {
		IsOwnerForMemberWithApi(*Api, string, string) bool
	}
	if _, ok := any((*SidecarTeam)(nil)).(ownerReader); !ok {
		t.Fatal("the Team screen cannot check its signed Owner without reading a directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	// the check answers false at a lock the replica's own start holds
	awaitTestTeamInviteScope(t, ctx, owner)
	api, jwt, gets := owner.api(t, ctx, nil)
	team := owner.local.Team()
	reader := any(team).(ownerReader)
	store := backTestTeamEnrolledApi(t, api, jwt)
	networkId := owner.wire.networkId.String()
	memberId := owner.memberId.String()
	if !reader.IsOwnerForMemberWithApi(api, networkId, memberId) {
		t.Fatal("the local signed Owner could not verify their role")
	}
	for _, refusal := range []struct {
		api                 *Api
		networkId, memberId string
	}{
		{nil, networkId, memberId},
		{api, sidecar.NewId().String(), memberId},
		{api, networkId, sidecar.NewId().String()},
		{api, "", memberId},
		{api, networkId, ""},
		{api, networkId, "unknown"},
	} {
		if reader.IsOwnerForMemberWithApi(refusal.api, refusal.networkId, refusal.memberId) {
			t.Fatal("owner standing crossed a sign-in, network or member")
		}
	}
	checkTimeout := team.settings.OwnerCheckTimeout
	team.settings.OwnerCheckTimeout = testTeamOwnerHeldTimeout
	api.authMutationLock.Lock()
	granted := reader.IsOwnerForMemberWithApi(api, networkId, memberId)
	api.authMutationLock.Unlock()
	team.settings.OwnerCheckTimeout = checkTimeout
	if granted {
		t.Fatal("a credential held past the check's own time yielded owner standing")
	}
	store.Close()
	if reader.IsOwnerForMemberWithApi(api, networkId, memberId) {
		t.Fatal("owner standing survived a closed credential store")
	}
	if gets.Load() != 0 || team.currentApi() != nil {
		t.Fatal("the role check read a directory or installed an API")
	}
}

// Each lock the check reads, held by other work as the check begins and let go once the check has met it: the Owner is
// told as the Owner. On false an app takes "Delete team" off the screen and closes the prompt the person types in.
func TestSidecarTeamOwnerCheckOutwaitsEachHeldLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	awaitTestTeamInviteScope(t, ctx, owner)
	api, jwt, gets := owner.api(t, ctx, nil)
	store := backTestTeamEnrolledApi(t, api, jwt)
	team := owner.local.Team()
	team.settings.OwnerCheckTimeout = testTeamEnrolledTimeout
	networkId, memberId := owner.wire.networkId.String(), owner.memberId.String()
	for _, held := range []struct {
		name string
		lock sync.Locker
	}{
		{"sign-in change", &api.authMutationLock},
		{"credential", &api.mutex},
		{"sign-in store", &store.authStateLock},
		{"sidecar", &owner.local.stateLock},
	} {
		held.lock.Lock()
		release := sync.OnceFunc(held.lock.Unlock)
		met := 0
		team.testingOwnerCheckUnsettled = func() {
			met++
			release()
		}
		granted := team.IsOwnerForMemberWithApi(api, networkId, memberId)
		release()
		if !granted || met == 0 {
			t.Fatalf("with the %s lock held for a moment the Owner was told %t, after %d checks that settled nothing", held.name, granted, met)
		}
	}
	if gets.Load() != 0 {
		t.Fatal("a check made again read the directory")
	}
}

// The same for the core's locks. A keychain write waits behind the check at the keychain's gate, so it takes the gate
// the moment the check's own wait there ends, and the check that follows meets it.
func TestSidecarTeamOwnerCheckOutwaitsAKeychainWriteBehindIt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	var gate *testTeamKeychainGate
	owner := newTestTeamEnrolledOwner(t, ctx, func(stateDir string) sidecar.SidecarStoreBackend {
		gate = newTestTeamKeychainGate(t, stateDir)
		return gate
	})
	awaitTestTeamInviteScope(t, ctx, owner)
	secrets := owner.secrets(t, ctx)
	api, jwt, _ := owner.api(t, ctx, nil)
	backTestTeamEnrolledApi(t, api, jwt)
	team := owner.local.Team()
	team.settings.OwnerCheckTimeout = testTeamEnrolledTimeout
	releaseFirst := gate.hold(t, ctx, func() error { return secrets.Put("first-write", []byte("synthetic")) })
	// this write alone: one of the sidecar's own may stand at the gate ahead of the check, which would wait behind it with
	// nobody to let it go
	second := &testTeamKeychainHold{
		writer: "TestSidecarTeamOwnerCheckOutwaitsAKeychainWriteBehindIt", entered: make(chan struct{}), release: make(chan struct{}),
	}
	releaseSecond := sync.OnceFunc(func() { close(second.release) })
	defer releaseSecond()
	team.testingOwnerCheckUnsettled = releaseSecond

	checked := make(chan bool, 1)
	go func() {
		checked <- team.IsOwnerForMemberWithApi(api, owner.wire.networkId.String(), owner.memberId.String())
	}()
	awaitTestTeamOwnerStack(t, ctx, "(*MemberTeamScope).waitForKeychainIdle", "(*SidecarTeam).checkSignedOwner")
	gate.stateLock.Lock()
	gate.armed = second
	gate.stateLock.Unlock()
	written := make(chan error, 1)
	go func() { written <- secrets.Put("second-write", []byte("synthetic")) }()
	awaitTestTeamOwnerStack(t, ctx, "keychainPersistenceLock.Lock", "TestSidecarTeamOwnerCheckOutwaitsAKeychainWriteBehindIt")
	releaseFirst()
	if !awaitTestSidecarCloseValue(t, checked) {
		t.Fatal("a keychain write that began during the check had the Owner told as no Owner")
	}
	releaseSecond()
	if err := awaitTestSidecarCloseValue(t, written); err != nil {
		t.Fatalf("the keychain write behind the check failed: %v", err)
	}
}

// Waits until one goroutine stands in every one of frames.
func awaitTestTeamOwnerStack(t *testing.T, ctx context.Context, frames ...string) {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		for stack := range captureGoroutineStacks() {
			missing := false
			for _, frame := range frames {
				missing = missing || !strings.Contains(stack, frame)
			}
			if !missing {
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("no goroutine came to stand in %v", frames)
		case <-tick.C:
		}
	}
}

// What settles the answer is told at once, with no second check: a sidecar enrolled in no network, and a closed Api.
func TestSidecarTeamOwnerCheckMakesNoSettledCheckAgain(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	team := fixture.owner.Team()
	again := 0
	team.testingOwnerCheckUnsettled = func() { again++ }
	if team.IsOwnerForMemberWithApi(fixture.api, credentialTestNetworkId, teamTestMemberId) {
		t.Fatal("a sidecar without an enrollment granted owner standing")
	}
	// a lock the sidecar's own work holds for a moment can ask for one more, the whole bound asks for over a hundred
	if testTeamEnrolledReadAttempts <= again {
		t.Fatalf("a settled answer was checked %d times more", again)
	}
	fixture.api.Close()
	if team.IsOwnerForMemberWithApi(fixture.api, credentialTestNetworkId, teamTestMemberId) {
		t.Fatal("a closed Api granted owner standing")
	}
}

// A signed config that a later head replaced.
type testTeamMovedConfig struct {
	testTeamPageConfig
}

func (self *testTeamMovedConfig) Current() bool { return false }

// A config that moved on leaves the read unsettled, a changed sign-in settles it, and an app hears the same of both.
func TestSidecarTeamMemberReadTellsAMovedConfigFromAChangedSignIn(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	moved := fixture.capture()
	if refusal := moved.refusal(t.Context(), nil); refusal != nil {
		t.Fatalf("a standing read was refused, code %q", refusal.Code)
	}
	moved.config = &testTeamMovedConfig{}
	changed := fixture.capture()
	unsettled := moved.refusal(t.Context(), nil)
	fixture.api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, teamTestOtherMemberId))
	settled := changed.refusal(t.Context(), nil)
	if unsettled == nil || !unsettled.unsettled || settled == nil || settled.unsettled {
		t.Fatal("the read did not tell a config that moved on from a sign-in that changed")
	}
	first, firstErr := teamMemberReadRefuse(unsettled)
	second, secondErr := teamMemberReadRefuse(settled)
	if firstErr != nil || secondErr != nil || first != second {
		t.Fatal("an app heard which of the two it was")
	}
}
