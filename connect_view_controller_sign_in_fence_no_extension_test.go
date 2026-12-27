//go:build !ios_extension

// The tests of connect_view_controller_sign_in_fence_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of connect_view_controller_sign_in_fence_test.go
// builds there.
package sdk

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// One sign-in's DeviceRemote over its fake live device, and the device's
// connect controller, as the apps hold them.
type testingSignInFenceSession struct {
	deviceRemote *DeviceRemote
	device       *testingSignInFenceDevice
	controller   *ConnectViewController
}

// The current sign-in's device and controller. The remote's own lifecycle
// stays parked in its blocked dial; the fake device is its live service.
func testingStartSignInFenceSession(t *testing.T, space *testingAuthClientShape, provideControlMode ProvideControlMode) *testingSignInFenceSession {
	t.Helper()
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	dialer := &testingBlockedDeviceRpcDialer{
		entered: make(chan struct{}, 1024),
		release: make(chan struct{}),
	}
	deviceRemote, err := newDeviceRemoteWithOverrides(
		space.networkSpace,
		space.localState.GetByClientJwt(),
		space.localState.GetInstanceId(),
		settings,
		connect.NewId(),
		dialer,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testingCloseAndJoin(t, "deviceRemote", deviceRemote) })
	controller := newConnectViewController(context.Background(), deviceRemote)
	controller.testingWindowMonitor = newTestingGridWindowMonitor()
	t.Cleanup(controller.Close)
	device := testingNewSignInFenceDevice(provideControlMode)
	testingInstallFakeDeviceService(t, deviceRemote, device)
	// what the device's sync reply tells a remote: its getters answer it, and
	// a connect decides on the control mode at once
	// (device_remote_getter_read.go)
	func() {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		deviceRemote.lastKnownState.ProvideControlMode.Set(provideControlMode)
	}()
	// before the fake server joins, so a held call cannot pin it
	t.Cleanup(device.releaseHeld)
	return &testingSignInFenceSession{
		deviceRemote: deviceRemote,
		device:       device,
		controller:   controller,
	}
}

// Runs a gesture on its own goroutine, as the apps' command queues do, and
// returns once the device holds its write in the rpc it was armed for. The
// remote delivers the gesture's device writes in the background
// (device_remote_write_queue.go), so the gesture itself returns without
// waiting on the held rpc, and the writes after it stay queued behind it.
func testingHeldSignInFenceGesture(t *testing.T, session *testingSignInFenceSession, method string, gesture func()) chan struct{} {
	t.Helper()
	session.device.hold(method)
	done := make(chan struct{})
	go func() {
		defer close(done)
		gesture()
	}()
	select {
	case <-done:
	case <-time.After(testingScaled(15 * time.Second)):
		t.Fatalf("the gesture waited on the device's %s", method)
	}
	select {
	case <-session.device.entered:
	case <-time.After(testingScaled(15 * time.Second)):
		t.Fatalf("the gesture's writes never reached %s", method)
	}
	return done
}

// Releases the held rpc, and returns once the gesture has returned and the
// remote has delivered the writes queued behind the held one.
func testingReleaseSignInFenceGesture(t *testing.T, session *testingSignInFenceSession, done chan struct{}) {
	t.Helper()
	session.device.releaseHeld()
	select {
	case <-done:
	case <-time.After(testingScaled(15 * time.Second)):
		t.Fatal("the held gesture did not return")
	}
	testingDeviceRemoteWritesDelivered(t, session.deviceRemote)
}

// The connect decides on the control mode the remote knows, and never waits
// on the device's answer to the control mode read, which the getter makes in
// the background (device_remote_getter_read.go): a connect made while the
// device holds that read completes, and saves as a signed-in connect does.
// Before, the read held the gesture, ahead of any local-state write.
func TestConnectViewControllerConnectDoesNotWaitOnTheControlModeRead(t *testing.T) {
	space := testingNewSignInFenceSpace(t)
	session := testingStartSignInFenceSession(t, space, ProvideControlModeNever)
	session.device.hold("GetProvideControlMode")

	location := testingConnectStateLocation("signed in")
	done := make(chan struct{})
	go func() {
		defer close(done)
		session.controller.Connect(location)
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the connect waited on the device's control mode read")
	}
	connectLocation, defaultLocation, _ := testingSignInFenceSaved(t, space.localState)
	if connectLocation == nil || connectLocation.Name != "signed in" ||
		defaultLocation == nil || defaultLocation.Name != "signed in" {
		t.Fatalf("the connect did not save its locations: connect=%v default=%v", connectLocation, defaultLocation)
	}
	// the connect's device writes, delivered in the background
	// (device_remote_write_queue.go)
	testingDeviceRemoteWritesDelivered(t, session.deviceRemote)
	connect.AssertEqual(t, session.device.getGestureCalls(), []string{
		"Reconnect", "SetDefaultLocation",
	})
}

// Held in the reconnect itself, after the connect location was saved (the
// logout removes it): the default location is the late write.
func TestConnectViewControllerDefaultLocationHeldThroughLogoutIsNotSaved(t *testing.T) {
	space := testingNewSignInFenceSpace(t)
	session := testingStartSignInFenceSession(t, space, ProvideControlModeNever)

	location := testingConnectStateLocation("signed out")
	done := testingHeldSignInFenceGesture(t, session, "Reconnect", func() {
		session.controller.Connect(location)
	})
	testingSignInFenceLogout(t, space)
	testingReleaseSignInFenceGesture(t, session, done)

	testingSignInFenceSignInNext(t, space)
	testingRequireSignInFenceFresh(t, space.localState)
}

// Auto mode, held in the device's first call, the public provide mode: the
// mode saved before it goes with the logout, and the locations are the late
// writes. The control mode read never holds the gesture
// (TestConnectViewControllerConnectDoesNotWaitOnTheControlModeRead).
func TestConnectViewControllerAutoProvideModeHeldThroughLogoutIsNotSaved(t *testing.T) {
	space := testingNewSignInFenceSpace(t)
	session := testingStartSignInFenceSession(t, space, ProvideControlModeAuto)

	location := testingConnectStateLocation("signed out")
	done := testingHeldSignInFenceGesture(t, session, "SetProvideMode", func() {
		session.controller.Connect(location)
	})
	testingSignInFenceLogout(t, space)
	testingReleaseSignInFenceGesture(t, session, done)

	testingSignInFenceSignInNext(t, space)
	testingRequireSignInFenceFresh(t, space.localState)
	// only the local-state writes are fenced: the device still got the connect
	connect.AssertEqual(t, session.device.getGestureCalls(), []string{
		"SetProvideMode", "Reconnect", "SetDefaultLocation",
	})
}

// A server-initiated sign-out has no app-side settle. The device's
// rejected-client logout, which the api's auth logout listener runs, removes
// the account while the connect is held.
func TestConnectViewControllerConnectHeldThroughServerSignOutSavesNoLocation(t *testing.T) {
	space := testingNewSignInFenceSpace(t)
	session := testingStartSignInFenceSession(t, space, ProvideControlModeAuto)
	clientJwt := space.localState.GetByClientJwt()
	instanceId := space.localState.GetInstanceId()

	location := testingConnectStateLocation("signed out")
	done := testingHeldSignInFenceGesture(t, session, "SetProvideMode", func() {
		session.controller.Connect(location)
	})
	accepted, err := space.localState.logoutRejectedClient(clientJwt, instanceId, session.deviceRemote.authPublication)
	if err != nil || !accepted {
		t.Fatalf("the rejected client's logout did not remove the account: accepted=%t err=%v", accepted, err)
	}
	testingReleaseSignInFenceGesture(t, session, done)

	testingSignInFenceSignInNext(t, space)
	testingRequireSignInFenceFresh(t, space.localState)
}

// The signed-out account's connect returns only after the next sign-in has
// connected: its late default location must not replace the next sign-in's,
// whose own writes all stay.
func TestConnectViewControllerHeldConnectCannotOverwriteNextSignIn(t *testing.T) {
	space := testingNewSignInFenceSpace(t)
	session := testingStartSignInFenceSession(t, space, ProvideControlModeAuto)

	signedOutLocation := testingConnectStateLocation("signed out")
	done := testingHeldSignInFenceGesture(t, session, "Reconnect", func() {
		session.controller.Connect(signedOutLocation)
	})
	testingSignInFenceLogout(t, space)

	testingSignInFenceSignInNext(t, space)
	nextSession := testingStartSignInFenceSession(t, space, ProvideControlModeAuto)
	nextLocation := testingConnectStateLocation("next sign-in")
	nextSession.controller.Connect(nextLocation)

	testingReleaseSignInFenceGesture(t, session, done)

	connectLocation, defaultLocation, provideModeSaved := testingSignInFenceSaved(t, space.localState)
	if connectLocation == nil || connectLocation.Name != "next sign-in" {
		t.Errorf("the next sign-in's connect location is %v", connectLocation)
	}
	if defaultLocation == nil || defaultLocation.Name != "next sign-in" {
		t.Errorf("the next sign-in's default location is %v", defaultLocation)
	}
	if !provideModeSaved || space.localState.GetProvideMode() != ProvideModePublic {
		t.Errorf("the next sign-in's Auto provide mode is %d", space.localState.GetProvideMode())
	}
}

// The disconnect counterpart: the signed-out account's held disconnect must
// not clear the next sign-in's connect location or set its provide mode.
func TestConnectViewControllerHeldDisconnectCannotClearNextSignIn(t *testing.T) {
	space := testingNewSignInFenceSpace(t)
	session := testingStartSignInFenceSession(t, space, ProvideControlModeAuto)
	session.controller.Connect(testingConnectStateLocation("signed out"))

	done := testingHeldSignInFenceGesture(t, session, "SetProvideMode", func() {
		session.controller.Disconnect()
	})
	testingSignInFenceLogout(t, space)

	testingSignInFenceSignInNext(t, space)
	nextSession := testingStartSignInFenceSession(t, space, ProvideControlModeAuto)
	nextSession.controller.Connect(testingConnectStateLocation("next sign-in"))

	testingReleaseSignInFenceGesture(t, session, done)

	connectLocation, _, _ := testingSignInFenceSaved(t, space.localState)
	if connectLocation == nil || connectLocation.Name != "next sign-in" {
		t.Errorf("the signed-out account's disconnect cleared the next sign-in's location: %v", connectLocation)
	}
	if provideMode := space.localState.GetProvideMode(); provideMode != ProvideModePublic {
		t.Errorf("the signed-out account's disconnect set the next sign-in's provide mode to %d", provideMode)
	}
}

// Credential renewal is not a sign-out: a connect held across both renewals
// saves everything it would have.
func TestConnectViewControllerConnectHeldThroughRenewalIsSaved(t *testing.T) {
	space := testingNewSignInFenceSpace(t)
	session := testingStartSignInFenceSession(t, space, ProvideControlModeAuto)
	clientJwt := space.localState.GetByClientJwt()
	instanceId := space.localState.GetInstanceId()

	location := testingConnectStateLocation("renewed")
	done := testingHeldSignInFenceGesture(t, session, "SetProvideMode", func() {
		session.controller.Connect(location)
	})
	renewedAdminJwt := testingJwt(map[string]any{
		"user_id":      "00000000-0000-0000-0000-000000000003",
		"network_id":   "00000000-0000-0000-0000-000000000004",
		"network_name": "client-shapes-test",
		"renewed":      true,
	})
	if _, accepted, err := space.localState.replaceNetworkByJwt(space.adminJwt, renewedAdminJwt); err != nil || !accepted {
		t.Fatalf("the network token renewal was not stored: accepted=%t err=%v", accepted, err)
	}
	renewedClientJwt := testingRefreshableJwtWithMarker(t, "sign-in-fence-renewed")
	if accepted, err := space.localState.replaceRefreshedByJwt(clientJwt, renewedClientJwt, instanceId); err != nil || !accepted {
		t.Fatalf("the client token refresh was not stored: accepted=%t err=%v", accepted, err)
	}
	testingReleaseSignInFenceGesture(t, session, done)

	connectLocation, defaultLocation, provideModeSaved := testingSignInFenceSaved(t, space.localState)
	if connectLocation == nil || connectLocation.Name != "renewed" ||
		defaultLocation == nil || defaultLocation.Name != "renewed" {
		t.Fatalf("a renewal dropped the connect's locations: connect=%v default=%v", connectLocation, defaultLocation)
	}
	if !provideModeSaved || space.localState.GetProvideMode() != ProvideModePublic {
		t.Fatalf("a renewal dropped the connect's Auto provide mode: %d", space.localState.GetProvideMode())
	}
}

// With no sign-out a connect and a disconnect save as before, and the next
// sign-in after a logout saves its own connect normally.
func TestConnectViewControllerSavesWhileSignedIn(t *testing.T) {
	space := testingNewSignInFenceSpace(t)
	session := testingStartSignInFenceSession(t, space, ProvideControlModeAuto)

	session.controller.Connect(testingConnectStateLocation("first"))
	connectLocation, defaultLocation, _ := testingSignInFenceSaved(t, space.localState)
	if connectLocation == nil || connectLocation.Name != "first" || defaultLocation == nil || defaultLocation.Name != "first" ||
		space.localState.GetProvideMode() != ProvideModePublic {
		t.Fatal("a signed-in connect did not save its location, default and Auto provide mode")
	}
	session.controller.Disconnect()
	connectLocation, defaultLocation, _ = testingSignInFenceSaved(t, space.localState)
	if connectLocation != nil || defaultLocation == nil || defaultLocation.Name != "first" ||
		space.localState.GetProvideMode() != ProvideModeNetwork {
		t.Fatal("a signed-in disconnect did not clear the location and keep the default")
	}

	testingSignInFenceLogout(t, space)
	testingSignInFenceSignInNext(t, space)
	nextSession := testingStartSignInFenceSession(t, space, ProvideControlModeAuto)
	nextSession.controller.Connect(testingConnectStateLocation("after sign-in"))
	connectLocation, defaultLocation, _ = testingSignInFenceSaved(t, space.localState)
	if connectLocation == nil || connectLocation.Name != "after sign-in" ||
		defaultLocation == nil || defaultLocation.Name != "after sign-in" ||
		space.localState.GetProvideMode() != ProvideModePublic {
		t.Fatal("the connect right after the next sign-in was not saved")
	}
}

// Android's in-process DeviceLocal saves through its owner, which the logout
// retires, and the app mirrors the device's connect location and provide mode
// into the same records from the device's listeners. A mirror running late,
// past the logout, must not save the signed-out account's location.
func TestConnectViewControllerAutoSaveMirrorHeldThroughLogoutSavesNoLocation(t *testing.T) {
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	if err := device.SetAutoSave(true); err != nil {
		t.Fatal(err)
	}
	controller := testingPreferenceController(t, device)
	mirror := &testingSignInFenceMirror{
		localState: fixture.localState,
		entered:    make(chan struct{}),
		release:    make(chan struct{}),
	}
	releaseMirror := sync.OnceFunc(func() { close(mirror.release) })
	t.Cleanup(releaseMirror)
	mirrorSub := device.AddConnectLocationChangeListener(mirror)
	t.Cleanup(mirrorSub.Close)
	device.SetProvideControlMode(ProvideControlModeAuto)

	location := testingSpecificPreferenceLocation()
	mirror.armed.Store(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		controller.Connect(location)
	}()
	select {
	case <-mirror.entered:
	case <-time.After(testingScaled(15 * time.Second)):
		t.Fatal("the connect never reached the app's mirror")
	}
	// android's logout: the synchronous local state logout
	if err := fixture.localState.Logout(); err != nil {
		t.Fatal(err)
	}
	releaseMirror()
	select {
	case <-done:
	case <-time.After(testingScaled(15 * time.Second)):
		t.Fatal("the held connect did not return")
	}

	fixture.seedDistinctLogin(t)
	testingRequireSignInFenceFresh(t, fixture.localState)
}
