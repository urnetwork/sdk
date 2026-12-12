package sdk

// The post quantum setting of the devices of a space holds the space's key
// exchange policy and its DoH lookups (key_exchange.go, owner 2026-12-09 D2
// and D3): required while any device has it on, the default's with no device,
// off for the space a cloud host shares; a device's setting reaches the
// policy, the device's tunnel DoH and its space's lookups from its next dial,
// and leaves the space when the device closes.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Builds spaces whose names the policy holds, with nothing dialed.
func testingPostQuantumHeldHosts(t *testing.T, hosts ...string) {
	t.Helper()
	previousHosts := keyExchangeSpaceHosts
	keyExchangeSpaceHosts = hosts
	t.Cleanup(func() {
		keyExchangeSpaceHosts = previousHosts
	})
}

// The policy, and the space's DoH lookups, follow the devices' settings: any
// device on holds them, all off frees them, and with no device the default
// holds them; the shared space of hosted devices is free by default.
func TestNetworkSpaceKeyExchangePolicyFollowsItsDevices(t *testing.T) {
	testingPostQuantumHeldHosts(t, "held.invalid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	space := newNetworkSpace(ctx, *NewNetworkSpaceKey("held.invalid", "main"), NetworkSpaceValues{}, t.TempDir())
	policy := space.clientStrategy.KeyExchangePolicy()
	if policy == nil {
		t.Fatal("the space has no policy")
	}
	check := func(when string, want bool) {
		t.Helper()
		if policy.PostQuantumRequired() != want {
			t.Errorf("%s: the policy requires post-quantum %t, want %t", when, policy.PostQuantumRequired(), want)
		}
		if dohSettings := space.clientStrategy.DohSettings(); dohSettings.PostQuantumRequired == nil || dohSettings.PostQuantumRequired() != want {
			t.Errorf("%s: the space's DoH settings do not report %t", when, want)
		}
	}
	check("no device", DefaultPostQuantumEncryption)

	offDevice, onDevice := new(int), new(int)
	space.setDevicePostQuantumEncryption(offDevice, false)
	check("one device off", false)
	space.setDevicePostQuantumEncryption(onDevice, true)
	check("one off, one on", true)
	space.removeDevicePostQuantumEncryption(onDevice)
	check("the one on closed", false)
	space.setDevicePostQuantumEncryption(offDevice, true)
	check("turned on", true)
	space.removeDevicePostQuantumEncryption(offDevice)
	check("every device closed", DefaultPostQuantumEncryption)

	hosted := newNetworkSpaceWithConnectSettings(ctx, *NewNetworkSpaceKey("held.invalid", "main"), NetworkSpaceValues{}, t.TempDir(), newNetworkSpaceConnectSettings(), true)
	if hostedPolicy := hosted.clientStrategy.KeyExchangePolicy(); hostedPolicy == nil || hostedPolicy.PostQuantumRequired() {
		t.Error("the shared space of hosted devices requires post-quantum by default")
	}
	var none *NetworkSpace
	none.setDevicePostQuantumEncryption(offDevice, true)
	none.removeDevicePostQuantumEncryption(offDevice)
}

// A device's profile holds its space's policy and its own tunnel DoH, from
// the default on to off and on again, and its space returns to the default
// when it closes.
func TestDeviceLocalPostQuantumSettingHoldsItsSpaceAndItsDoh(t *testing.T) {
	testingPostQuantumHeldHosts(t, "preference-state.test")
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	space := fixture.networkSpace
	policy := space.clientStrategy.KeyExchangePolicy()
	if policy == nil {
		t.Fatal("the space has no policy")
	}
	device := testing_loadedBlockDevice(t, space)
	muxPostQuantumRequired := func() bool {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		dns := device.upgradeMuxSettings.Dns
		return dns.PostQuantumRequired != nil && dns.PostQuantumRequired()
	}
	check := func(when string, want bool) {
		t.Helper()
		if policy.PostQuantumRequired() != want {
			t.Errorf("%s: the space's policy requires post-quantum %t, want %t", when, policy.PostQuantumRequired(), want)
		}
		if muxPostQuantumRequired() != want {
			t.Errorf("%s: the tunnel DoH does not report %t", when, want)
		}
	}
	check("the default profile", true)

	profile := DefaultPerformanceProfile()
	profile.PostQuantumEncryption = false
	device.SetPerformanceProfile(profile)
	check("off", false)
	profile.PostQuantumEncryption = true
	device.SetPerformanceProfile(profile)
	check("on", true)
	profile.PostQuantumEncryption = false
	device.SetPerformanceProfile(profile)
	check("off again", false)

	// mux settings a caller installs carry the device's setting too
	device.SetUpgradeMuxSettings(connect.DefaultUpgradeMuxSettings())
	check("new mux settings", false)

	device.Close()
	if !policy.PostQuantumRequired() {
		t.Error("the device closed, and its space does not hold to the default")
	}
}

// The app process of a tunnel extension (apple, DeviceRemote): its space's
// policy follows the profile of the device its remote syncs with, then the
// remote's own writes, and returns to the default when the remote closes.
func TestDeviceRemotePostQuantumSettingHoldsItsSpace(t *testing.T) {
	testingPostQuantumHeldHosts(t, "preference-state.test")
	_, extension := testingPreferenceSpaceAt(t, t.TempDir())
	extension.seedDistinctLogin(t)
	_, app := testingPreferenceSpaceAt(t, t.TempDir())
	testingSignInAppSpace(t, app, extension)
	running := testingPreferenceDevice(t, extension)
	off := DefaultPerformanceProfile()
	off.PostQuantumEncryption = false
	running.SetPerformanceProfile(off)

	appPolicy := app.networkSpace.clientStrategy.KeyExchangePolicy()
	if appPolicy == nil || !appPolicy.PostQuantumRequired() {
		t.Fatal("before its remote, the app's space does not hold to the default")
	}
	deviceRemote := testingAppRemote(t, app, newTestingPipeDeviceRpcDialer(t, testingServeDeviceLocalRpc(t, running)))
	if !deviceRemote.waitForSync(15 * time.Second) {
		t.Fatal("the first sync did not complete")
	}
	if appPolicy.PostQuantumRequired() {
		t.Error("synced with a device whose setting is off, the app's space requires post-quantum")
	}
	on := DefaultPerformanceProfile()
	on.PostQuantumEncryption = true
	deviceRemote.SetPerformanceProfile(on)
	if !appPolicy.PostQuantumRequired() {
		t.Error("the remote turned the setting on, and the app's space does not require post-quantum")
	}
	deviceRemote.SetPerformanceProfile(off)
	if appPolicy.PostQuantumRequired() {
		t.Error("the remote turned the setting off, and the app's space requires post-quantum")
	}
	deviceRemote.Close()
	if !appPolicy.PostQuantumRequired() {
		t.Error("the remote closed, and the app's space does not hold to the default")
	}
}

// A sync publishes its connection only once the space holds to the profile it
// synced: whoever the sync wakes (waitForSync, GetRemoteConnected) finds the
// space's policy following the device's setting. The first sync is held just
// before it hands the profile to the space: the remote must not read as
// connected yet. Published before that, a check or a dial made as the sync
// woke it met the space's default, which made
// TestDeviceRemotePostQuantumSettingHoldsItsSpace fail at random.
func TestDeviceRemoteSyncPublishesAfterItsSpaceHoldsToTheProfile(t *testing.T) {
	testingPostQuantumHeldHosts(t, "preference-state.test")
	_, extension := testingPreferenceSpaceAt(t, t.TempDir())
	extension.seedDistinctLogin(t)
	_, app := testingPreferenceSpaceAt(t, t.TempDir())
	testingSignInAppSpace(t, app, extension)
	running := testingPreferenceDevice(t, extension)
	off := DefaultPerformanceProfile()
	off.PostQuantumEncryption = false
	running.SetPerformanceProfile(off)
	appPolicy := app.networkSpace.clientStrategy.KeyExchangePolicy()
	if appPolicy == nil || !appPolicy.PostQuantumRequired() {
		t.Fatal("before its remote, the app's space does not hold to the default")
	}

	// the first sync waits at the space until released; later ones pass
	reached := make(chan struct{})
	release := make(chan struct{})
	var reachedOnce sync.Once
	var releaseOnce sync.Once
	releaseSync := func() {
		releaseOnce.Do(func() { close(release) })
	}
	t.Cleanup(releaseSync)
	auth, err := app.localState.GetAuthStateSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	settings.testingBeforeSyncSpacePostQuantum = func() {
		reachedOnce.Do(func() { close(reached) })
		<-release
	}
	deviceRemote, err := newDeviceRemoteWithOverrides(
		app.networkSpace,
		auth.GetByClientJwt(),
		auth.GetInstanceId(),
		settings,
		connect.NewId(),
		newTestingPipeDeviceRpcDialer(t, testingServeDeviceLocalRpc(t, running)),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceRemote.Close)

	select {
	case <-reached:
	case <-time.After(15 * time.Second):
		t.Fatal("the first sync never reached the space")
	}
	if deviceRemote.GetRemoteConnected() {
		t.Error("the sync was published before the space held to the profile it synced")
	}
	if !appPolicy.PostQuantumRequired() {
		t.Error("the space changed before the sync handed it the profile")
	}

	releaseSync()
	if !deviceRemote.waitForSync(15 * time.Second) {
		t.Fatal("the first sync did not complete")
	}
	if appPolicy.PostQuantumRequired() {
		t.Error("the sync woke its waiter before the space held to the device's setting, off")
	}
}
