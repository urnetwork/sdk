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

// Where the account's sign-in is not kept over a restart, a review opens for the person whose client this device is.
func TestDisclosureSignInGoesByTheDevicesClient(t *testing.T) {
	world := newTestTeamPageRead(t)
	networkId := teamTestSidecarId(t, credentialTestNetworkId)
	memberId := teamTestSidecarId(t, teamTestMemberId)
	store := newTestSealedLocalState(t, t.TempDir(), nil, true)
	if err := store.SetByClientJwt(credentialTestJwt(t, map[string]any{
		"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "member_id": teamTestMemberId,
		"client_id": credentialTestClientId, "device_id": credentialTestDeviceId,
	})); err != nil {
		t.Fatal(err)
	}
	world.api.SetByJwt("")
	world.api.restoreAuthorization(store)
	core := world.owner.Core()
	if captureSidecarDisclosureSignIn(world.owner, core, world.api, networkId, networkId) != nil {
		t.Fatal("a different member acquired the client's sign-in")
	}
	signIn := captureSidecarDisclosureSignIn(world.owner, core, world.api, networkId, memberId)
	if signIn == nil || !signIn.current() {
		t.Fatal("no review opened by the client")
	}
	world.api.SetByJwt(world.jwt)
	if signIn.current() {
		t.Fatal("a new sign-in kept the review of the one before")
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

// A successful network write only notifies the listeners captured under its opening sign-in and enrollment.
func TestDisclosureSignInScopesNetworkDisclosureNotice(t *testing.T) {
	world := newTestTeamPageRead(t)
	networkId := teamTestSidecarId(t, credentialTestNetworkId)
	memberId := teamTestSidecarId(t, teamTestMemberId)
	signIn := captureSidecarDisclosureSignIn(world.owner, world.owner.Core(), world.api, networkId, memberId)
	if signIn == nil {
		t.Fatal("the opening sign-in was unavailable")
	}
	openingNotices := 0
	opening := world.owner.AddDisclosuresListener(testNetworkDisclosureNotice(func() {
		if !signIn.current() {
			t.Error("a listener ran under the sign-in proof locks")
		}
		openingNotices++
	}))
	defer opening.Close()
	notifySidecarNetworkDisclosure(signIn, func() bool { return true })
	if openingNotices != 1 {
		t.Fatal("the current review did not notify its listener")
	}

	checks := 0
	notifySidecarNetworkDisclosure(signIn, func() bool {
		checks++
		return checks == 1
	})
	if checks != 2 || openingNotices != 1 {
		t.Fatal("a changed enrollment published a notice")
	}

	world.api.SetByJwt(world.jwt)
	replacementNotices := 0
	replacement := world.owner.AddDisclosuresListener(testNetworkDisclosureNotice(func() { replacementNotices++ }))
	defer replacement.Close()
	notifySidecarNetworkDisclosure(signIn, func() bool { return true })
	if openingNotices != 1 || replacementNotices != 0 {
		t.Fatal("the ended sign-in published a notice")
	}
}

// Runs a test callback when a disclosure change is published.
type testNetworkDisclosureNotice func()

func (self testNetworkDisclosureNotice) DisclosuresChanged() { self() }
