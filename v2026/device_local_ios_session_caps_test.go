package sdk

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The counts no ledger charges that connect derives for a phone's memory
// target (one below its 64-MiB reference) reach every client an iOS device
// builds: its provider, whose client settings are cloned from the device's
// (newDeviceClientSettings, as newDeviceLocalProviderWithOverrides builds
// them), and every window client, through the real destination factory. The
// Android iOS surrogate at its 32-MiB target takes them too; Android at its
// usual 64-MiB target and the desktop keep connect's defaults.
func TestIosMemoryTargetCapsSessionAndSequenceCounts(t *testing.T) {
	type counts struct {
		maxPeerSequenceCount           int
		maxSessionCount                int
		unknownWrapNackMaxSessionCount int
		immediateHistoryMaxCount       int
	}
	phone := counts{
		maxPeerSequenceCount:           40,
		maxSessionCount:                32,
		unknownWrapNackMaxSessionCount: 16,
		immediateHistoryMaxCount:       256,
	}
	defaults := counts{
		maxPeerSequenceCount:           4096,
		maxSessionCount:                4096,
		unknownWrapNackMaxSessionCount: 1024,
		immediateHistoryMaxCount:       1024,
	}
	read := func(settings *connect.ClientSettings) counts {
		return counts{
			maxPeerSequenceCount:           settings.ReceiveBufferSettings.MaxPeerSequenceCount,
			maxSessionCount:                settings.EncryptionSettings.MaxSessionCount,
			unknownWrapNackMaxSessionCount: settings.EncryptionSettings.UnknownWrapNackMaxSessionCount,
			immediateHistoryMaxCount:       settings.ReceiveBufferSettings.ImmediateHistoryMaxCount,
		}
	}
	fixture := testingAuthClientShapeSpace(t)
	for _, c := range []struct {
		name     string
		mobile   bool
		settings func() *DeviceLocalSettings
		want     counts
	}{
		{
			name:   "ios at the packet tunnel's 32-MiB target",
			mobile: true,
			settings: func() *DeviceLocalSettings {
				return defaultDeviceLocalSettingsWithMemoryTargetForPlatform(iosPacketTunnelMemoryTargetByteCount, "ios")
			},
			want: phone,
		},
		{
			name:   "android with the iOS policy testing switch at 32 MiB",
			mobile: true,
			settings: func() *DeviceLocalSettings {
				return defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(32*1024*1024, "android", true)
			},
			want: phone,
		},
		{
			name:   "android at its 64-MiB target",
			mobile: true,
			settings: func() *DeviceLocalSettings {
				return defaultDeviceLocalSettingsWithMemoryTargetForPlatform(64*1024*1024, "android")
			},
			want: defaults,
		},
		{
			name: "desktop",
			settings: func() *DeviceLocalSettings {
				return defaultDeviceLocalSettingsForPlatform("linux")
			},
			want: defaults,
		},
	} {
		settings := c.settings()
		settings.DisableLogging = true
		device := newSettingsOwnershipDevice(t, fixture, settings, c.mobile)
		provider := newDeviceClientSettings(&device.settings.ClientSettings, device.networkSpace.apiUrl, device.clientStrategy)
		if got := read(provider); got != c.want {
			t.Errorf("%s: the provider's counts are %+v, want %+v", c.name, got, c.want)
		}
		window := testingWindowClientSettings(t, c.settings())
		if got := read(window); got != c.want {
			t.Errorf("%s: a window client's counts are %+v, want %+v", c.name, got, c.want)
		}
	}
}
