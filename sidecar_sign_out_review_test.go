//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// Calls the bound ReviewSignOut, or SignOutDevice where review is set, and answers its one result.
func (self *testStartOverWorld) signOut(t *testing.T, local *Sidecar, review string) *SidecarResult {
	t.Helper()
	callback, results := testSidecarResultCallback()
	if review == "" {
		local.ReviewSignOut(callback)
	} else {
		local.SignOutDevice(review, true, callback)
	}
	return self.await(t, results, "the sign-out")
}

// QD-1767: signing out of the account closes the Sidecar, and the same device is there at the next sign-in. The
// device's own Sign out is refused, changing nothing, with no device to sign out, before the network is verified, since
// what it would lose is not known, once closed, and on the remote backend.
func TestSidecarSignOutDeviceRefusals(t *testing.T) {
	world := newTestStartOverWorld(t)
	local := world.openPhone(t)
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")
	refused := func(what string, target *Sidecar, code string) {
		t.Helper()
		for _, review := range []string{"", "0123"} {
			if result := world.signOut(t, target, review); result.Ok || result.Value != "" || result.Code != code || result.Message == "" {
				t.Errorf("%s: %+v, not %s", what, result, code)
			}
		}
	}
	refused("a phone never enrolled", local, SidecarSignOutNotEnrolled)
	sidecarId := world.enroll(t, local)
	refused("an unverified network", local, SidecarSignOutOffline)
	if id := local.GetSidecarId(); id == nil || id.String() != sidecarId {
		t.Fatalf("a refused sign-out left the device %v, not %s", id, sidecarId)
	}
	world.close(t, local)
	refused("a closed Sidecar", local, SidecarSignOutFailed)

	reopened := world.openPhone(t)
	awaitTestSidecarState(t, reopened, sidecar.SidecarStateOffline, "")
	if id := reopened.GetSidecarId(); id == nil || id.String() != sidecarId {
		t.Fatalf("after the account's next sign-in the device is %v, not %s", id, sidecarId)
	}
	backend := &testSidecarStartOverRemote{}
	refused("a remote Sidecar", &Sidecar{ctx: t.Context(), remote: backend}, SidecarSignOutNotHere)
	if calls := backend.calls.Load(); calls != 0 {
		t.Fatalf("a remote Sidecar asked its daemon %d times", calls)
	}
}

// The review reaches the app whole. TestSignOutResultHasTheRefusalsCode has the codes of the core's refusals.
func TestSidecarSignOutReview(t *testing.T) {
	sidecarId, repoId := sidecar.NewId(), sidecar.NewId()
	encoded, err := sidecarSignOutReviewOf(&sidecar.SidecarLogoutReview{
		SidecarId: sidecarId, Queued: 3, ReviewSha256: "ab",
		OnlyCopies: []sidecar.SidecarLogoutRepo{{RepoId: repoId, Kind: protocol.RepoKind_REPO_KIND_GENERAL}},
	})
	want := fmt.Sprintf(`{"sidecar_id":%q,"only_copies":[{"repo_id":%q,"kind":"REPO_KIND_GENERAL"}],"queued":3,"offer_move":true,"review":"ab"}`, sidecarId, repoId)
	if err != nil || encoded != want {
		t.Errorf("the review %s, not %s: %v", encoded, want, err)
	}
	empty, err := sidecarSignOutReviewOf(&sidecar.SidecarLogoutReview{SidecarId: sidecarId})
	var answer struct {
		OnlyCopies []sidecarSignOutRepo `json:"only_copies"`
		OfferMove  bool                 `json:"offer_move"`
	}
	if err != nil || json.Unmarshal([]byte(empty), &answer) != nil || answer.OnlyCopies == nil || answer.OfferMove {
		t.Errorf("the review of a device that loses nothing: %s, %v", empty, err)
	}
}
