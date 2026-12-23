//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestAutoApprovalSettingsReviewRejectsAnotherOwnerAndRelogin(t *testing.T) {
	world := newTestTeamPageRead(t)
	networkId := teamTestSidecarId(t, credentialTestNetworkId)
	memberId := teamTestSidecarId(t, teamTestMemberId)
	local := world.owner.Core()
	signIn := captureSidecarDisclosureSignIn(world.owner, local, world.api, networkId, memberId)
	if signIn == nil || !signIn.current() {
		t.Fatal("the synthetic app sign-in was unavailable")
	}
	review := &sidecarAutoApprovalSettingsReview{signIn: signIn}
	another := &Sidecar{ctx: world.owner.ctx, local: local}
	if err := another.setAutoApprovalSettingsIfCurrent(review); !errors.Is(err, sidecar.ErrSafetyApprovalSettingsChanged) {
		t.Fatalf("another SDK owner on the same Core accepted the review: %v", err)
	}
	world.api.SetByJwt(world.jwt)
	if err := world.owner.setAutoApprovalSettingsIfCurrent(review); !errors.Is(err, errSidecarDisclosureSignInChanged) {
		t.Fatalf("the same credentials on the same SDK owner accepted an old review: %v", err)
	}
}

func TestAutoApprovalSettingsReviewRejectsLocalStateRoundTrip(t *testing.T) {
	world := newTestTeamPageRead(t)
	store := world.backCredential()
	networkId := teamTestSidecarId(t, credentialTestNetworkId)
	memberId := teamTestSidecarId(t, teamTestMemberId)
	opening := captureSidecarDisclosureSignIn(world.owner, world.owner.Core(), world.api, networkId, memberId)
	if opening == nil || !opening.current() {
		t.Fatal("the backed synthetic app sign-in was unavailable")
	}
	if err := store.SetByJwt(""); err != nil {
		t.Fatal(err)
	}
	if err := store.SetByJwt(world.jwt); err != nil {
		t.Fatal(err)
	}
	if err := world.owner.setAutoApprovalSettingsIfCurrent(&sidecarAutoApprovalSettingsReview{signIn: opening}); !errors.Is(err, errSidecarDisclosureSignInChanged) {
		t.Fatalf("the restored LocalState accepted an old review: %v", err)
	}
}

func TestAutoApprovalSettingsReviewRequiresAnOpenSignedInOwner(t *testing.T) {
	daemon := newTestComputeDaemon(nil)
	remote := &Sidecar{remote: daemon}
	if got, err := remote.reviewAutoApprovalSettings(nil, credentialTestNetworkId, teamTestMemberId, "ask", "en"); got != nil || !errors.Is(err, errSidecarDisclosureSignInChanged) {
		t.Fatalf("a remote owner with no sign-in answered %v, %v", got, err)
	}
	if len(daemon.taken()) != 0 {
		t.Fatal("a review with no sign-in sent a daemon request")
	}
	world := newTestTeamPageRead(t)
	closed := &Sidecar{closed: true, ctx: world.owner.ctx, local: world.owner.Core()}
	if got, err := closed.reviewAutoApprovalSettings(world.api, credentialTestNetworkId, teamTestMemberId, "ask", "en"); got != nil || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("the closed flag did not fence the review: %v, %v", got, err)
	}
	if err := closed.setAutoApprovalSettingsIfCurrent(nil); !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("the closed flag did not fence the apply: %v", err)
	}
}
