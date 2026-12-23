//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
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
	callTimeout := team.settings.CallTimeout
	team.settings.CallTimeout = testTeamOwnerHeldTimeout
	api.authMutationLock.Lock()
	granted := reader.IsOwnerForMemberWithApi(api, networkId, memberId)
	api.authMutationLock.Unlock()
	team.settings.CallTimeout = callTimeout
	if granted {
		t.Fatal("a credential held past the call's own time yielded owner standing")
	}
	store.Close()
	if reader.IsOwnerForMemberWithApi(api, networkId, memberId) {
		t.Fatal("owner standing survived a closed credential store")
	}
	if gets.Load() != 0 || team.currentApi() != nil {
		t.Fatal("the role check read a directory or installed an API")
	}
}
