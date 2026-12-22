//go:build sidecar_testhooks && linux && !android && !sdk_mobile_bind && !ios_extension && !sidecar_http

// Hosted Go tests can run a VPN component's private network, which the release gate still closes.
package sdk

import (
	"testing"
)

// NewForwardingDeviceSettingsForTest gives a hosted test the settings of the VPN component a phone's app runs its private
// network through, with the bridge the release gate still closes. stateDir and keyStore are the component's own, never
// the app's.
func NewForwardingDeviceSettingsForTest(t testing.TB, stateDir string, keyStore SidecarForwardKeyStore) *DeviceLocalSettings {
	t.Helper()
	if !testing.Testing() {
		panic("NewForwardingDeviceSettingsForTest runs only in a test binary")
	}
	settings := DefaultDeviceLocalSettings()
	settings.setBridgeReleaseGates(true, true, false)
	settings.ForwardStateDir = stateDir
	settings.SetForwardKeyStore(keyStore)
	return settings
}
