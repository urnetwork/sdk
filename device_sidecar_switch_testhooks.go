//go:build sidecar_testhooks && linux && !android && !sdk_mobile_bind && !ios_extension && !sidecar_http

// The SDK's own forwarding switch in a hosted Go test, and the storage an app's network space has. No app's settings
// reach the switch (setBridgeReleaseGates), which is what NOTICE-8 holds the apps to, so the test turns it as a release
// would.
package sdk

import "testing"

// SetForwardingSwitchForTest turns the device role's Go-only switch on settings a device is then built on. Hosting and
// egress stay off, as they are where forwarding ships alone.
func SetForwardingSwitchForTest(t testing.TB, settings *DeviceLocalSettings, on bool) {
	t.Helper()
	if !testing.Testing() {
		panic("SetForwardingSwitchForTest runs only in a test binary")
	}
	settings.setBridgeReleaseGates(on, false, false)
}

// SetSpaceStorageForTest gives a space built from urls alone the storage directory an app's space has, where the
// device role keeps its posture. Call it before a device is built on the space.
func SetSpaceStorageForTest(t testing.TB, space *NetworkSpace, storagePath string) {
	t.Helper()
	if !testing.Testing() {
		panic("SetSpaceStorageForTest runs only in a test binary")
	}
	space.storagePath = storagePath
}
