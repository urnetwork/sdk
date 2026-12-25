//go:build !ios_extension

// The tests of extender_seed_roots_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of extender_seed_roots_test.go
// builds there.
package sdk

import (
	"crypto/ed25519"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

// A share's settings are the one way a user replaces the trust anchor (K7),
// and a hostile root taken that way can sign a bundle at any sequence. Once the
// user takes the operator's root back, that floor is void: it never holds the
// genuine feed's sequence below it, and nothing the hostile root signed stays
// (§2.2, K7).
func TestExtenderSeedHostileRootFromAShareLosesItsFloor(t *testing.T) {
	space, clock, _ := newTestSeedImportSpace(t, testSeedStoragePath(t))
	now := clock.Now()
	deviceLocal, err := newDeviceLocalWithOverrides(
		space, "", "", "", "", NewId(), testExtenderStatusDeviceSettings(), connect.NewId(),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testingCloseAndJoin(t, "deviceLocal", deviceLocal) })
	vc := newExtenderViewController(deviceLocal.ctx, deviceLocal)
	t.Cleanup(vc.Close)

	if result := vc.ImportSeed(testSeedText(t, testSeedEnvelope(t, now, testSeedBundleSpec{sequence: 2}))); !result.Ok {
		t.Fatalf("the operator's bundle: %+v", result)
	}

	shareText, err := connect.EncodeExtenderShare(&protocol.ExtenderShare{
		NetworkHost: testSeedNetworkHost,
		Addresses:   [][]byte{testSeedExtenderIp(7).AsSlice()},
		Settings: &protocol.ExtenderShareSettings{
			RootPublicKeys: [][]byte{testSeedHostileRootPrivateKey.Public().(ed25519.PublicKey)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result := vc.ImportShare(shareText, true); !result.Ok {
		t.Fatalf("the share with settings: %+v", result)
	}
	hostileSequence := uint64(1) << 40
	hostile := testSeedEnvelope(t, now, testSeedSignedBundleSpec(t, now, testSeedHostileRootPrivateKey, hostileSequence, 4))
	if result := vc.ImportSeed(testSeedText(t, hostile)); !result.Ok || result.Outcome != ExtenderSeedImportOutcomeAccepted {
		t.Fatalf("the hostile root's bundle under the hostile root: %+v", result)
	}

	// the user takes the operator's root back
	testSeedSetRootKeys(space, testSeedRootPrivateKey)

	if sequence := testSeedStoredSequence(t, space, testSeedRootKeySetOf(t, testSeedHostileRootPrivateKey)); sequence != 0 {
		t.Errorf("the store still holds the hostile floor %d", sequence)
	}
	result := vc.ImportSeed(testSeedText(t, testSeedEnvelope(t, now, testSeedBundleSpec{sequence: 3})))
	if !result.Ok || result.Outcome != ExtenderSeedImportOutcomeAccepted {
		t.Errorf("the operator's next bundle after the hostile root: %+v", result)
	}
	if space.extenderDirectory.AddressUsable(testSeedExtenderIp(4)) {
		t.Error("a record the hostile root signed is still usable")
	}
	if status := vc.GetSeedStatus(); status.Sequence != 3 {
		t.Errorf("the status after the operator's root came back is %+v", status)
	}
}
