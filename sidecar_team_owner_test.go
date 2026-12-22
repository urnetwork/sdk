//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"testing"

	"github.com/urnetwork/sidecar"
)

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
	api.authMutationLock.Lock()
	granted := reader.IsOwnerForMemberWithApi(api, networkId, memberId)
	api.authMutationLock.Unlock()
	if granted {
		t.Fatal("a busy credential yielded owner standing")
	}
	store.Close()
	if reader.IsOwnerForMemberWithApi(api, networkId, memberId) {
		t.Fatal("owner standing survived a closed credential store")
	}
	if gets.Load() != 0 || team.currentApi() != nil {
		t.Fatal("the role check read a directory or installed an API")
	}
}
