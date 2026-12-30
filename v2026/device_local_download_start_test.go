// How much a connection may have on the way before it received as much (connect
// MultiClientSettings.DownloadStartWindowByteCount, zero is no limit). Applied
// to a multi client's settings as the device does it for each one it builds: no
// connection of a hosted device or of an app has a limit, whatever connect's
// default is.
package sdk

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The start window that a device leaves when connect's default has one.
func downloadStartWindowOfDevice(deviceLocalSettings *DeviceLocalSettings) connect.ByteCount {
	settings := connect.DefaultMultiClientSettings()
	settings.DownloadStartWindowByteCount = 256 * 1024
	applyDeviceLocalWindowClientSettings(settings, deviceLocalSettings)
	return settings.DownloadStartWindowByteCount
}

func TestHostedDeviceConnectionsHaveNoStartWindow(t *testing.T) {
	for _, hosted := range []*DeviceLocalSettings{DefaultDeviceLocalSettings(), DefaultLowMemoryDeviceLocalSettings()} {
		hosted.HostedIncompatible = true
		if startWindow := downloadStartWindowOfDevice(hosted); startWindow != 0 {
			t.Errorf("a hosted device's connections start with %d bytes, want no limit", startWindow)
		}
	}
}

func TestAppDeviceConnectionsHaveNoStartWindow(t *testing.T) {
	for _, platform := range appWindowExitTimersTestPlatforms {
		if startWindow := downloadStartWindowOfDevice(defaultDeviceLocalSettingsForPlatform(platform)); startWindow != 0 {
			t.Errorf("%s connections start with %d bytes, want no limit", platform, startWindow)
		}
	}
	for _, app := range []*DeviceLocalSettings{DefaultDeviceLocalSettings(), DefaultLowMemoryDeviceLocalSettings()} {
		if startWindow := downloadStartWindowOfDevice(app); startWindow != 0 {
			t.Errorf("an app's connections start with %d bytes, want no limit", startWindow)
		}
	}
}
