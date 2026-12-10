//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A new login with the same credential bytes still retires the review that preceded it.
func TestDisclosureSignInRefusesSameCredentialAfterRelogin(t *testing.T) {
	world := newTestTeamPageRead(t)
	networkId := teamTestSidecarId(t, credentialTestNetworkId)
	memberId := teamTestSidecarId(t, teamTestMemberId)
	signIn := captureSidecarDisclosureSignIn(world.owner, world.owner.Core(), world.api, networkId, memberId)
	if signIn == nil || !signIn.current() {
		t.Fatal("the opening sign-in was unavailable")
	}
	world.api.SetByJwt(world.jwt)
	if err := signIn.withCurrent(func() error {
		t.Fatal("a review from the ended sign-in admitted a local write")
		return nil
	}); !errors.Is(err, errSidecarDisclosureSignInChanged) {
		t.Fatalf("the ended sign-in returned %v", err)
	}
}

// Only the opening network and member may use the app's sign-in to start a disclosure review.
func TestDisclosureSignInRefusesOtherNetworkAndMember(t *testing.T) {
	world := newTestTeamPageRead(t)
	networkId := teamTestSidecarId(t, credentialTestNetworkId)
	memberId := teamTestSidecarId(t, teamTestMemberId)
	for _, expected := range []struct{ network, member sidecar.Id }{
		{network: memberId, member: memberId},
		{network: networkId, member: networkId},
	} {
		if signIn := captureSidecarDisclosureSignIn(world.owner, world.owner.Core(), world.api, expected.network, expected.member); signIn != nil {
			t.Fatal("a different network or member acquired the sign-in")
		}
	}
}
