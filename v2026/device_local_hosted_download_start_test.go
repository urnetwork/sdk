// How much a connection may have on the way before it received as much (connect
// MultiClientSettings.DownloadStartWindowByteCount, zero is no limit). Applied
// to connect's defaults as the device does it for each multi client it builds:
//
//   - a hosted device's connections have no limit;
//   - an app's connections keep connect's default on every platform.
package sdk

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

func TestHostedDeviceConnectionsHaveNoStartWindow(t *testing.T) {
	for _, hosted := range []*DeviceLocalSettings{DefaultDeviceLocalSettings(), DefaultLowMemoryDeviceLocalSettings()} {
		hosted.HostedIncompatible = true
		settings := connect.DefaultMultiClientSettings()
		applyDeviceLocalWindowClientSettings(settings, hosted)
		if settings.DownloadStartWindowByteCount != 0 {
			t.Errorf("a hosted device's connections start with %d bytes, want no limit", settings.DownloadStartWindowByteCount)
		}
	}
}

func TestAppDeviceConnectionsKeepTheDefaultStartWindow(t *testing.T) {
	want := connect.DefaultMultiClientSettings().DownloadStartWindowByteCount
	for _, platform := range appWindowExitTimersTestPlatforms {
		settings := connect.DefaultMultiClientSettings()
		applyDeviceLocalWindowClientSettings(settings, defaultDeviceLocalSettingsForPlatform(platform))
		if settings.DownloadStartWindowByteCount != want {
			t.Errorf("%s connections start with %d bytes, want %d", platform, settings.DownloadStartWindowByteCount, want)
		}
	}
	for _, app := range []*DeviceLocalSettings{DefaultDeviceLocalSettings(), DefaultLowMemoryDeviceLocalSettings()} {
		settings := connect.DefaultMultiClientSettings()
		applyDeviceLocalWindowClientSettings(settings, app)
		if settings.DownloadStartWindowByteCount != want {
			t.Errorf("an app's connections start with %d bytes, want %d", settings.DownloadStartWindowByteCount, want)
		}
	}
}
