package sdk

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The iOS memory policy charges each live send sequence its heap alone, 50
// KiB, because its runtime reserve already holds goroutine stacks; every other
// platform keeps connect's 96 KiB of heap and stack. The envelope reaches every
// client a device builds: its provider, whose client settings are cloned from
// the device's (newDeviceClientSettings, as newDeviceLocalProviderWithOverrides
// builds them), and every window client, through the real destination
// factory. On an iOS-policy device it lands on the client node of the
// device's transfer memory, the parent of the clients' resend leaf. The
// Android iOS surrogate (SetIosMemoryPolicyForTesting) takes it as iOS does.
func TestIosMemoryPolicyChargesSendSequencesTheirHeapOnly(t *testing.T) {
	const iosEnvelope = ByteCount(50 * 1024)
	connectEnvelope := connect.DefaultSendBufferSettings().SequenceMemoryByteCount
	if connectEnvelope != 96*1024 {
		t.Fatalf("connect's default envelope is %d, want 96 KiB", connectEnvelope)
	}
	fixture := testingAuthClientShapeSpace(t)
	for _, c := range []struct {
		name     string
		mobile   bool
		settings func() *DeviceLocalSettings
		want     ByteCount
	}{
		{
			name:   "ios at the packet tunnel's 32-MiB target",
			mobile: true,
			settings: func() *DeviceLocalSettings {
				return defaultDeviceLocalSettingsWithMemoryTargetForPlatform(iosPacketTunnelMemoryTargetByteCount, "ios")
			},
			want: iosEnvelope,
		},
		{
			name:   "android with the iOS policy testing switch",
			mobile: true,
			settings: func() *DeviceLocalSettings {
				return defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(32*1024*1024, "android", true)
			},
			want: iosEnvelope,
		},
		{
			name:   "android",
			mobile: true,
			settings: func() *DeviceLocalSettings {
				return defaultDeviceLocalSettingsForPlatform("android")
			},
			want: connectEnvelope,
		},
		{
			name:     "the low-memory profile without the iOS policy",
			settings: DefaultLowMemoryDeviceLocalSettings,
			want:     connectEnvelope,
		},
		{
			name: "desktop",
			settings: func() *DeviceLocalSettings {
				return defaultDeviceLocalSettingsForPlatform("linux")
			},
			want: connectEnvelope,
		},
	} {
		settings := c.settings()
		settings.DisableLogging = true
		device := newSettingsOwnershipDevice(t, fixture, settings, c.mobile)
		provider := newDeviceClientSettings(&device.settings.ClientSettings, device.networkSpace.apiUrl, device.clientStrategy)
		if got := provider.SendBufferSettings.SequenceMemoryByteCount; got != c.want {
			t.Errorf("%s: the provider's sequences are charged %d, want %d", c.name, got, c.want)
		}
		if c.want == iosEnvelope {
			// charged on the device's client node, not unbudgeted
			if resend := device.settings.SendBufferSettings.ResendQueueBudget; device.transferMemory == nil ||
				resend == nil || resend.Parent() != device.transferMemory.client {
				t.Errorf("%s: the clients' resend leaf is not under the device's client node", c.name)
			}
		}
		window := testingWindowClientSettings(t, c.settings())
		if got := window.SendBufferSettings.SequenceMemoryByteCount; got != c.want {
			t.Errorf("%s: a window client's sequences are charged %d, want %d", c.name, got, c.want)
		}
	}
}
