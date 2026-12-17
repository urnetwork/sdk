package sdk

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// testing_waitForSyncError polls DeviceRemote.GetSyncError until the local has
// rejected a sync, or the timeout expires (returning ""). The remote retries
// paced, so the rejection lands on the first attempt after Sync().
func testing_waitForSyncError(t *testing.T, deviceRemote *DeviceRemote, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if syncError := deviceRemote.GetSyncError(); syncError != "" {
			return syncError
		}
		if !time.Now().Before(deadline) {
			return ""
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// testing_newRpcDeviceLocal stands up a DeviceLocal with the rpc listener on
// the per-process ephemeral address (see TestMain), plus the matching remote
// settings. Never the fixed production default (127.0.0.1:12025): a hardcoded
// port collides with a concurrent suite run or a locally running app, and the
// symptom is a sync timeout that reads as a delivery bug.
func testing_newRpcDeviceLocal(t *testing.T, ctx context.Context) (*DeviceLocal, *deviceRpcSettings) {
	return testing_newRpcDeviceLocalWithSettings(t, ctx, testDeviceLocalSettingsRpc())
}

// The RPC fixture can pin a device-local target without changing the process
// sizing default used by unrelated devices in the same test process. The
// device and the space it stands on are joined when the test ends, the device
// before the space (QD-1224's shape), as testing_newNetworkSpace's cleanup is
// registered before the device's: a Close alone left the device's rpc manager,
// provider and platform transports, and the space's api, local state and
// strategy, still closing in whichever test ran next, where
// TestTransportStatusDoesNotBuildFullTransportDefaults once counted what they
// allocated as its own.
func testing_newRpcDeviceLocalWithSettings(t *testing.T, ctx context.Context, settings *DeviceLocalSettings) (*DeviceLocal, *deviceRpcSettings) {
	t.Helper()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)

	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId(),
	)
	connect.AssertEqual(t, err, nil)
	t.Cleanup(func() { testingCloseAndJoin(t, "local device", deviceLocal) })

	return deviceLocal, defaultDeviceRpcSettings()
}

// testing_newRpcDeviceRemote builds a DeviceRemote against deviceLocal's
// address, with rpcVersion on the wire and instanceId as the expected pairing.
func testing_newRpcDeviceRemote(
	t *testing.T,
	deviceLocal *DeviceLocal,
	settings *deviceRpcSettings,
	instanceId *Id,
	rpcVersion int,
) *DeviceRemote {
	t.Helper()
	return testing_newHeldRpcDeviceRemote(t, deviceLocal, settings, instanceId, rpcVersion, nil)
}

// testing_newHeldRpcDeviceRemote is testing_newRpcDeviceRemote with every dial
// held until release is closed (nil: never held). The remote dials and syncs as
// soon as it is built, so a write made after construction can miss that first
// sync and cross later, by resync or the background writer. A write made
// before the release is pending, and the first sync request carries it. A Sync
// request made before the release cannot start a second generation after it.
func testing_newHeldRpcDeviceRemote(
	t *testing.T,
	deviceLocal *DeviceLocal,
	settings *deviceRpcSettings,
	instanceId *Id,
	rpcVersion int,
	release <-chan struct{},
) *DeviceRemote {
	t.Helper()

	remoteSettings := *settings
	remoteSettings.RpcVersion = rpcVersion

	var dialer deviceRpcDialer = testing_deviceRpcDialer(&remoteSettings)
	if release != nil {
		dialer = &testing_heldDeviceRpcDialer{deviceRpcDialer: dialer, release: release}
	}
	deviceRemote, err := newDeviceRemoteWithOverrides(
		deviceLocal.networkSpace,
		deviceLocal.byJwt,
		instanceId,
		&remoteSettings,
		deviceLocal.clientId,
		dialer,
	)
	connect.AssertEqual(t, err, nil)
	t.Cleanup(func() { testingCloseAndJoin(t, "remote device", deviceRemote) })

	return deviceRemote
}

// The rpc fixtures' devices and space end with the test that made them: once a
// test that synced a remote to a local returns, nothing either device or the
// space ran is still running, so the next test measures only itself. The
// subtest boundary is the point, so the fixtures' cleanups run inside it. A
// pinned platform transport's family hold watcher is among what the check
// counts, since the transport's close waits for it, and so is the space's own
// close and the deletion of its storage, which testing_newNetworkSpace's
// cleanup runs inside the subtest though the context the space was made from
// is the parent's and outlives it.
func TestRpcFixturesJoinTheirDevicesWithTheTest(t *testing.T) {
	// the goroutines are the process's, so in a fresh process: what an
	// earlier test left closing could start one during the check
	if runIsolatedLoadTest(t) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	syncedPair := func(t *testing.T) {
		deviceLocal, settings := testing_newRpcDeviceLocal(t, ctx)
		deviceRemote := testing_newRpcDeviceRemote(
			t, deviceLocal, settings, deviceLocal.GetInstanceId(), DeviceRpcVersion,
		)
		deviceRemote.Sync()
		connect.AssertEqual(t, deviceRemote.waitForSync(10*time.Second), true)
	}
	// a first pair starts what the process keeps once any device has run
	t.Run("warm", syncedPair)
	before := captureGoroutineStacks()
	t.Run("pair", syncedPair)
	after := captureGoroutineStacks()
	reportGoroutineLeaks(t, before, after, 0)
}

// Holds each dial of the test transport until release is closed, so the
// remote's first sync cannot start before the test's writes are pending.
type testing_heldDeviceRpcDialer struct {
	deviceRpcDialer
	release <-chan struct{}
}

// Waits for the release, then dials; a closed remote's attempt returns at once.
func (self *testing_heldDeviceRpcDialer) Dial(ctx context.Context) (net.Conn, net.Conn, error) {
	select {
	case <-self.release:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	return self.deviceRpcDialer.Dial(ctx)
}

// TestDeviceRpcSyncRejectsVersionMismatch: DeviceRemote and DeviceLocal are
// separately deployed artifacts on the hosted/web path — the browser runs the
// remote out of a cached sdk.wasm while the local runs server side and
// redeploys continuously — and the rpc payload is gob, which fails QUIETLY
// across an incompatible struct change (a renamed field decodes as its zero
// value, so a feature dies with no error anywhere). A remote built against an
// incompatible DeviceRpcVersion must therefore be rejected outright, BEFORE
// any of its cached state is applied, rather than left to half-apply a state
// it misread.
func TestDeviceRpcSyncRejectsVersionMismatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	deviceLocal, settings := testing_newRpcDeviceLocal(t, ctx)

	// the remote is built for the right device instance, but from a build with
	// an incompatible rpc wire version
	deviceRemote := testing_newRpcDeviceRemote(
		t, deviceLocal, settings, deviceLocal.GetInstanceId(), DeviceRpcVersion+1,
	)

	// seed a cached write while offline: a rejected sync must never apply it
	localRouteLocal := deviceLocal.GetRouteLocal()
	deviceRemote.SetRouteLocal(!localRouteLocal)

	deviceRemote.Sync()
	connect.AssertEqual(t, deviceRemote.waitForSync(2*time.Second), false)
	connect.AssertEqual(t, deviceRemote.GetRemoteConnected(), false)

	// rejected BEFORE any remote state was applied
	connect.AssertEqual(t, deviceLocal.GetRouteLocal(), localRouteLocal)

	// the rejection is readable by the app, not only written to a log, and
	// names both versions
	syncError := testing_waitForSyncError(t, deviceRemote, 10*time.Second)
	if !strings.HasPrefix(syncError, "device rpc version mismatch:") {
		t.Fatalf("expected a version mismatch sync error, got %q", syncError)
	}
	if !strings.Contains(syncError, fmt.Sprintf("remote is %d", DeviceRpcVersion+1)) ||
		!strings.Contains(syncError, fmt.Sprintf("local is %d", DeviceRpcVersion)) {
		t.Fatalf("expected the sync error to name both versions, got %q", syncError)
	}
}

// TestDeviceRpcSyncMatchingVersionSyncs is the other half: the production
// pairing (both halves at DeviceRpcVersion) syncs normally and applies the
// remote's state, so the guard cannot silently break the ordinary path.
func TestDeviceRpcSyncMatchingVersionSyncs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	deviceLocal, settings := testing_newRpcDeviceLocal(t, ctx)

	// the write and the sync request are made before the remote can dial, so
	// the first sync carries the write and no second sync follows it
	release := make(chan struct{})
	deviceRemote := testing_newHeldRpcDeviceRemote(
		t, deviceLocal, settings, deviceLocal.GetInstanceId(), DeviceRpcVersion, release,
	)

	localRouteLocal := deviceLocal.GetRouteLocal()
	deviceRemote.SetRouteLocal(!localRouteLocal)

	deviceRemote.Sync()
	close(release)
	connect.AssertEqual(t, deviceRemote.waitForSync(10*time.Second), true)

	// the state crossed and applied, and nothing was reported as rejected
	connect.AssertEqual(t, deviceLocal.GetRouteLocal(), !localRouteLocal)
	connect.AssertEqual(t, deviceRemote.GetSyncError(), "")
}

// TestDeviceRpcSyncVersionZeroBackCompat: a remote that predates the version
// field sends the gob zero value, which must SKIP the check rather than be
// rejected as "version 0 != version 1". Without this, shipping the guard would
// itself break every already-deployed remote — exactly the failure the guard
// exists to prevent. Mirrors the same zero-skips rule on InstanceId.
func TestDeviceRpcSyncVersionZeroBackCompat(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	deviceLocal, settings := testing_newRpcDeviceLocal(t, ctx)

	// an older remote: no RpcVersion on the wire. The write and the sync
	// request are made before the remote can dial, so the first sync carries
	// the write and no second sync follows it
	release := make(chan struct{})
	deviceRemote := testing_newHeldRpcDeviceRemote(
		t, deviceLocal, settings, deviceLocal.GetInstanceId(), 0, release,
	)

	localRouteLocal := deviceLocal.GetRouteLocal()
	deviceRemote.SetRouteLocal(!localRouteLocal)

	deviceRemote.Sync()
	close(release)
	connect.AssertEqual(t, deviceRemote.waitForSync(10*time.Second), true)

	connect.AssertEqual(t, deviceLocal.GetRouteLocal(), !localRouteLocal)
	connect.AssertEqual(t, deviceRemote.GetSyncError(), "")
}

// TestDeviceRpcSyncVersionMismatchDistinctFromInstanceMismatch: the two
// pre-state rejections are different faults with different operator responses
// — an instance mismatch means the remote reached the wrong device on a reused
// address (retry/repair), a version mismatch means the two artifacts are from
// incompatible builds (upgrade one). The app must be able to tell them apart
// from the error alone, not by reading logs. Also pins the ORDER: a remote
// wrong on both reports the version, because a misread InstanceId cannot be
// trusted to diagnose anything.
func TestDeviceRpcSyncVersionMismatchDistinctFromInstanceMismatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	deviceLocal, settings := testing_newRpcDeviceLocal(t, ctx)

	// right instance, incompatible version
	versionRemote := testing_newRpcDeviceRemote(
		t, deviceLocal, settings, deviceLocal.GetInstanceId(), DeviceRpcVersion+1,
	)
	versionRemote.Sync()
	connect.AssertEqual(t, versionRemote.waitForSync(2*time.Second), false)
	versionError := testing_waitForSyncError(t, versionRemote, 10*time.Second)

	// right version, wrong instance
	instanceRemote := testing_newRpcDeviceRemote(
		t, deviceLocal, settings, NewId(), DeviceRpcVersion,
	)
	instanceRemote.Sync()
	connect.AssertEqual(t, instanceRemote.waitForSync(2*time.Second), false)
	instanceError := testing_waitForSyncError(t, instanceRemote, 10*time.Second)

	if !strings.HasPrefix(versionError, "device rpc version mismatch:") {
		t.Fatalf("expected a version mismatch, got %q", versionError)
	}
	if !strings.HasPrefix(instanceError, "device instance mismatch:") {
		t.Fatalf("expected an instance mismatch, got %q", instanceError)
	}
	if versionError == instanceError {
		t.Fatalf("the two rejections are indistinguishable: %q", versionError)
	}

	// wrong on both: the version is checked first
	bothRemote := testing_newRpcDeviceRemote(
		t, deviceLocal, settings, NewId(), DeviceRpcVersion+1,
	)
	bothRemote.Sync()
	connect.AssertEqual(t, bothRemote.waitForSync(2*time.Second), false)
	bothError := testing_waitForSyncError(t, bothRemote, 10*time.Second)
	if !strings.HasPrefix(bothError, "device rpc version mismatch:") {
		t.Fatalf("expected the version to be checked before the instance, got %q", bothError)
	}
}
