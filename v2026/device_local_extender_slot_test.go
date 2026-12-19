//go:build !ios && !android && !js

package sdk

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The provider extender role keeps to its identity's re-activation slot across
// process restarts (connect net_extender_activate_slot.go). On 2026-12-18 the
// operator saw about 800 provider extenders restart at 00:00Z every night: each
// new process posted both families at once, so the fleet posted in one minute
// and hundreds were answered busy. The role now saves its activations beside the
// extender key, and the first role of the next process continues from them.

// Writes saved activations of both families for the space's identity into the
// space's activations file, as a process that stopped a minute ago left them, and
// sets the clock half an hour before the identity's slot.
func testSaveProvideExtenderActivations(t *testing.T, fixture *testProvideExtenderFixture) {
	t.Helper()
	publicKey, err := connect.ExtenderPublicKeyFromSeed(fixture.networkSpace.extenderIdentityKeySeed())
	if err != nil {
		t.Fatal(err)
	}
	spread := connect.DefaultExtenderActivatorSettings().ReactivateSpread
	offset := testExtenderReactivateOffset(publicKey, spread)
	now := fixture.clock.Now()
	phase := time.Duration(((now.UnixNano() % int64(spread)) + int64(spread)) % int64(spread))
	fixture.clock.advance((offset - phase - 30*time.Minute + 2*spread) % spread)
	now = fixture.clock.Now()

	saved := &connect.ExtenderSavedActivations{
		PublicKeyHex: hex.EncodeToString(publicKey),
		SaveTime:     now.Add(-1 * time.Minute),
		RunStartTime: now.Add(-12 * time.Hour),
		Families: []*connect.ExtenderSavedActivation{
			{IpVersion: 4, Ip: testProvideExtenderIpv4, ActivateTime: now.Add(-12 * time.Hour), ExpireTime: now.Add(12 * time.Hour)},
			{IpVersion: 6, Ip: testProvideExtenderIpv6, ActivateTime: now.Add(-12 * time.Hour), ExpireTime: now.Add(12 * time.Hour)},
		},
	}
	activationsFile := fixture.networkSpace.extenderActivationsFile()
	if activationsFile == "" {
		t.Fatal("the space keeps no activations file")
	}
	if err := connect.WriteExtenderSavedActivationsFile(activationsFile, saved); err != nil {
		t.Fatal(err)
	}
}

// The slot offset of a public key, as the activator computes it: the first 8
// bytes of the sha-256 of the domain and the key, modulo the spread. A copy, so a
// change to the activator's draw shows here as a failing slot.
func testExtenderReactivateOffset(publicKey []byte, spread time.Duration) time.Duration {
	hash := sha256.New()
	hash.Write([]byte("urnetwork extender reactivate slot"))
	hash.Write(publicKey)
	sum := hash.Sum(nil)
	return time.Duration(binary.BigEndian.Uint64(sum[:8]) % uint64(spread))
}

// The first role of a restarted process posts nothing until its slot, says the
// families the operator still holds are active, and posts both at the slot.
func TestDeviceLocalProviderExtenderRestartContinuesFromSavedActivations(t *testing.T) {
	fixture := newTestProvideExtenderFixtureWithOptions(t, &testProvideExtenderFixtureOptions{
		prepare: func(fixture *testProvideExtenderFixture) {
			testSaveProvideExtenderActivations(t, fixture)
		},
	})

	fixture.waitPass()
	fixture.step(29 * time.Minute)
	for _, ipVersion := range []int{4, 6} {
		if count := fixture.operator.postCount(ipVersion); count != 0 {
			t.Fatalf("v%d posts before the slot = %d, expected none", ipVersion, count)
		}
	}
	fixture.waitStatus("both families active from the saved records", func(status *ExtenderProvideStatus) bool {
		return status.ActivatedV4 && status.ActivatedV6
	})

	fixture.step(1 * time.Minute)
	posts := map[int]bool{}
	for range 2 {
		posts[fixture.waitPost().ipVersion] = true
	}
	if !posts[4] || !posts[6] {
		t.Fatalf("posts at the slot = %v, expected both families", posts)
	}
}

// A role the user turned off and on again posts at once: turning it off removes
// what it saved, and no later role of the process continues from saved
// activations.
func TestDeviceLocalProviderExtenderTurnedOnAgainPostsAtOnce(t *testing.T) {
	fixture := newTestProvideExtenderFixture(t, nil)

	fixture.waitPass()
	for range 2 {
		fixture.waitPost()
	}
	activationsFile := fixture.networkSpace.extenderActivationsFile()
	// the role saves once the families activated, by the next pass at the latest
	fixture.step(1 * time.Minute)
	saved, err := connect.ReadExtenderSavedActivationsFile(activationsFile)
	if err != nil || saved == nil || len(saved.Families) != 2 {
		t.Fatalf("saved = %+v, %v, expected both families saved", saved, err)
	}

	fixture.device.SetProvideMode(ProvideModeNone)
	deadline := time.Now().Add(60 * time.Second)
	for fixture.extender() != nil {
		if deadline.Before(time.Now()) {
			t.Fatal("the role did not stop")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := os.Stat(activationsFile); !os.IsNotExist(err) {
		t.Fatalf("activations file after the role was turned off: %v, expected it removed", err)
	}
	// even a save in the file now is not continued from by a role turned on again
	testSaveProvideExtenderActivations(t, fixture)

	fixture.device.SetProvideMode(ProvideModePublic)
	posts := map[int]bool{}
	for range 2 {
		posts[fixture.waitPost().ipVersion] = true
	}
	if !posts[4] || !posts[6] {
		t.Fatalf("posts after the role was turned on = %v, expected both families at once", posts)
	}
}
