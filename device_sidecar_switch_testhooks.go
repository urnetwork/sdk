//go:build sidecar_testhooks && linux && !android && !sdk_mobile_bind && !ios_extension && !sidecar_http

// The SDK's own forwarding switch in a hosted Go test. No app's settings reach it (setBridgeReleaseGates), which is what
// NOTICE-8 holds the apps to, so the test turns it as a release would.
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
