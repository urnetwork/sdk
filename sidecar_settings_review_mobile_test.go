//go:build sdk_mobile_bind && !ios_extension && !sidecar_http && !js

package sdk

import (
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestMobileSettingsReviewRejectsUnboundHandles(t *testing.T) {
	local := &Sidecar{local: &sidecar.Sidecar{}}
	for _, review := range []*SidecarAutoApprovalSettingsReview{nil, {}} {
		if got := review.GetSettingsJson(); got != "" {
			t.Fatal("an unbound automatic approval review exposed settings")
		}
		if err := local.SetAutoApprovalSettingsIfCurrent(review); !errors.Is(err, sidecar.ErrSafetyApprovalSettingsChanged) {
			t.Fatalf("an unbound automatic approval review answered %v", err)
		}
	}
	for _, review := range []*SidecarNetworkDisclosureReview{nil, {}} {
		if data, err := review.Disclosures(); data != "" || !errors.Is(err, sidecar.ErrNetworkDisclosureRefused) {
			t.Fatalf("an unbound network disclosure review answered %q, %v", data, err)
		}
		if err := review.AckShown("listeners:publish", 1, 0, "en"); !errors.Is(err, sidecar.ErrNetworkDisclosureRefused) {
			t.Fatalf("an unbound network disclosure acknowledgment answered %v", err)
		}
	}
	for _, review := range []*SidecarPendingApprovalsReview{nil, {}} {
		if data, err := review.Json(); data != "" || !errors.Is(err, errSidecarPendingApprovalsChanged) {
			t.Fatalf("an unbound pending approvals review answered %q, %v", data, err)
		}
	}
	for _, review := range []*SidecarPersonalDisclosureReview{nil, {}} {
		if data, err := review.Disclosures(); data != "" || !errors.Is(err, errSidecarDisclosureSignInChanged) {
			t.Fatalf("an unbound personal disclosure review answered %q, %v", data, err)
		}
		if err := review.OpenShown("approvals:auto", 1, 0, "en"); !errors.Is(err, errSidecarDisclosureSignInChanged) {
			t.Fatalf("an unbound open of a personal disclosure answered %v", err)
		}
		if err := review.AckShown("approvals:auto", 1, 0, "en"); !errors.Is(err, errSidecarDisclosureSignInChanged) {
			t.Fatalf("an unbound personal disclosure acknowledgment answered %v", err)
		}
	}
	for _, owner := range []*Sidecar{nil, {}} {
		if review, err := owner.ReviewAutoApprovalSettings(nil, credentialTestNetworkId, teamTestMemberId, "ask", "en"); review != nil || err == nil {
			t.Fatalf("an unbound owner returned an approval review, %v", err)
		}
		if review, err := owner.OpenNetworkDisclosureReview(nil, credentialTestNetworkId, teamTestMemberId, 1, "en"); review != nil || !errors.Is(err, sidecar.ErrNetworkDisclosureRefused) {
			t.Fatalf("an unbound owner returned a network disclosure review, %v", err)
		}
		if review, err := owner.GetPendingForMemberWithApi(nil, credentialTestNetworkId, teamTestMemberId); review != nil || !errors.Is(err, errSidecarPendingApprovalsUnavailable) {
			t.Fatalf("an unbound owner returned a pending approvals review, %v", err)
		}
		if review, err := owner.OpenPersonalDisclosureReview(nil, credentialTestNetworkId, teamTestMemberId, 1, "en"); review != nil || err == nil {
			t.Fatalf("an unbound owner returned a personal disclosure review, %v", err)
		}
	}
}

func TestMobileSettingsReviewRetainsOpeningActor(t *testing.T) {
	world := newTestTeamPageRead(t)
	local := world.owner.Core()
	networkId := teamTestSidecarId(t, credentialTestNetworkId)
	memberId := teamTestSidecarId(t, teamTestMemberId)
	signIn := captureSidecarDisclosureSignIn(world.owner, local, world.api, networkId, memberId)
	if signIn == nil || !signIn.current() {
		t.Fatal("the synthetic app sign-in was unavailable")
	}
	approval := &SidecarAutoApprovalSettingsReview{review: &sidecarAutoApprovalSettingsReview{signIn: signIn}}
	disclosure := &SidecarNetworkDisclosureReview{review: &sidecarNetworkDisclosureReview{signIn: signIn}}
	other := &Sidecar{ctx: world.owner.ctx, local: local}
	if err := other.SetAutoApprovalSettingsIfCurrent(approval); !errors.Is(err, sidecar.ErrSafetyApprovalSettingsChanged) {
		t.Fatalf("an automatic approval review crossed SDK owners, %v", err)
	}
	world.api.SetByJwt(world.jwt)
	if err := world.owner.SetAutoApprovalSettingsIfCurrent(approval); !errors.Is(err, errSidecarDisclosureSignInChanged) {
		t.Fatalf("the old approval review was accepted after sign-in, %v", err)
	}
	if data, err := disclosure.Disclosures(); data != "" || !errors.Is(err, sidecar.ErrNetworkDisclosureRefused) {
		t.Fatalf("the retired network review answered %q, %v", data, err)
	}
	if err := disclosure.AckShown("listeners:publish", 1, 0, "en"); !errors.Is(err, sidecar.ErrNetworkDisclosureRefused) {
		t.Fatalf("the retired network review offered an acknowledgment, %v", err)
	}
}
