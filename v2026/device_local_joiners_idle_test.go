package sdk

// The device joins its memory sampler and its blocker updater on their own
// done channels (the 2026-12-16 idle goroutine inventory: a goroutine each
// that waited on them for the device's life).

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A mobile device with local state, the memory sampler and the blocker
// updater, which end with the device's context, is joined on their own done
// channels: no goroutine waits on them for the device's life, and the
// device's join still ends both. In a fresh process, so no other test's device
// counts.
func TestDeviceLocalJoinsItsSamplerAndBlockerUpdaterWithoutJoiners(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	auth, err := fixture.networkSpace.GetAuthStateSnapshot()
	if err != nil || auth.GetByClientJwt() == "" || auth.GetInstanceId() == nil {
		t.Fatal("accepted stored identity is unavailable")
	}
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(32*1024*1024, "android", true)
	settings.AllowProvider = false
	settings.EnableRpc = false
	settings.DisableLogging = true
	settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator {
		return &testingDnsOwnerGenerator{}
	}
	settings.blockerUpdateSettings = blockerUpdateTestTrusted(privateKey)
	device, err := newDeviceLocalWithOverridesForPlatform(
		fixture.networkSpace, auth.GetByClientJwt(), "idle-joiners", "test", "0",
		auth.GetInstanceId(), settings, connect.NewId(), true,
	)
	if err != nil {
		t.Fatal(err)
	}
	device.SetUpgradeMuxSettings(nil)
	if device.memorySampler == nil || device.blockerUpdater == nil {
		t.Fatalf("the device built no memory sampler (%t) or no blocker updater (%t)", device.memorySampler == nil, device.blockerUpdater == nil)
	}
	if count, waitFrames := idleGoroutinesWaitingIn(
		"github.com/urnetwork/sdk/v2026.newDeviceLocalWithOverridesForPlatform.func",
		"github.com/urnetwork/sdk/v2026.(*DeviceLocal).startBlockerUpdater.func",
	); count != 0 {
		t.Errorf("%d goroutines waiting on the sampler or the updater to end, want none: %v", count, waitFrames)
	}
	if count, _ := idleGoroutinesWaitingIn(
		"github.com/urnetwork/sdk/v2026.(*mobileMemorySampler).start",
		"github.com/urnetwork/connect/v2026.(*BlockerUpdater).run",
	); count != 2 {
		t.Fatalf("%d sampler and updater goroutines, want both running", count)
	}

	if !device.WaitForClose(30_000) {
		t.Fatal("the device did not join")
	}
	if count, waitFrames := idleGoroutinesWaitingIn(
		"github.com/urnetwork/sdk/v2026.(*mobileMemorySampler).start",
		"github.com/urnetwork/connect/v2026.(*BlockerUpdater).run",
	); count != 0 {
		t.Fatalf("%d sampler and updater goroutines after the device joined, want none: %v", count, waitFrames)
	}
}
