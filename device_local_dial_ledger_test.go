package sdk

import (
	"testing"
)

const dialLedgerTestMib = 1024 * 1024

// A device at the iOS 32-MiB target whose settings give it a dial ledger. A
// device that provides is an app's own, not a hosted one, as on iOS.
func dialLedgerTestSettings(dialMemoryByteCount int64, allowProvider bool) *DeviceLocalSettings {
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.MemoryTargetByteCount = 32 * dialLedgerTestMib
	settings.HostedIncompatible = !allowProvider
	settings.AllowProvider = allowProvider
	settings.DisableLogging = true
	settings.DialMemoryByteCount = dialMemoryByteCount
	return settings
}

// The device owns one ledger of carrier dials in flight, taken out of its
// transfer root, and every carrier it builds, its windows' and its
// provider's, reserves from that ledger before it dials (connect
// transport_dial_memory.go). So a tunnel start or a kick of every carrier
// dials at most what the ledger holds at once, and the dials' memory is part
// of the device's total. Another device has its own ledger. Before, no dial
// reserved anything: the storm's handshakes were outside every ledger.
func TestDeviceLocalCarrierDialsShareTheDevicesDialLedger(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	device := newSettingsOwnershipDevice(t, fixture, dialLedgerTestSettings(dialLedgerTestMib, true), true)
	ledger := device.transferMemory.dialBudget()
	if ledger == nil {
		t.Fatal("the device built no dial ledger")
	}
	if got := ledger.TotalByteCount(); got != dialLedgerTestMib {
		t.Fatalf("the dial ledger holds %d, want %d", got, dialLedgerTestMib)
	}
	_, clientShare, _, providerShare := deviceMemoryShares(device.settings)
	if got, want := device.transferMemory.root.TotalByteCount(), clientShare+providerShare-dialLedgerTestMib; got != want {
		t.Fatalf("the transfer root holds %d, want %d: the dial ledger comes out of it", got, want)
	}
	if got := device.windowPlatformTransportSettings().DialMemoryBudget; got != ledger {
		t.Fatal("the device's window carriers do not dial from its ledger")
	}
	if device.provider == nil {
		t.Fatal("the device built no provider")
	}
	if got := device.provider.platformTransportSettings.DialMemoryBudget; got != ledger {
		t.Fatal("the device's provider carriers do not dial from its ledger")
	}
	if !ledger.TryReserve(256 * 1024) {
		t.Fatal("the ledger refused one dial")
	}
	// the device's own carriers may be dialing too, inside the same ledger
	usage := device.MemoryUsed()
	if usage.DialLedgerBudgetByteCount != dialLedgerTestMib ||
		usage.DialLedgerUsedByteCount < 256*1024 || dialLedgerTestMib < usage.DialLedgerUsedByteCount {
		t.Fatalf("the memory usage reports a dial ledger of %d using %d, want %d using from %d to its total",
			usage.DialLedgerBudgetByteCount, usage.DialLedgerUsedByteCount, dialLedgerTestMib, 256*1024)
	}
	ledger.Release(256 * 1024)

	other := newSettingsOwnershipDevice(t, fixture, dialLedgerTestSettings(dialLedgerTestMib, false), true)
	if other.transferMemory.dialBudget() == nil || other.transferMemory.dialBudget() == ledger {
		t.Fatal("a second device shares the first one's dial ledger")
	}

	unledgered := newSettingsOwnershipDevice(t, fixture, dialLedgerTestSettings(0, false), true)
	if unledgered.transferMemory.dialBudget() != nil || unledgered.windowPlatformTransportSettings().DialMemoryBudget != nil {
		t.Fatal("a device without a dial ledger setting built one")
	}
	_, clientShare, _, providerShare = deviceMemoryShares(unledgered.settings)
	if got := unledgered.transferMemory.root.TotalByteCount(); got != clientShare+providerShare {
		t.Fatalf("a device without a dial ledger has a root of %d, want its whole %d", got, clientShare+providerShare)
	}
}

// Only the iOS defaults give the device a dial ledger, 1 MiB, with or without
// an explicit target. Android, macOS, the desktops and the hosted proxies'
// low-memory devices dial as before unless their settings opt in.
func TestDialLedgerIsOnByDefaultOnlyOnIos(t *testing.T) {
	for _, c := range []struct {
		goos   string
		target ByteCount
		want   int64
	}{
		{goos: "ios", target: 0, want: dialLedgerTestMib},
		{goos: "ios", target: 32 * dialLedgerTestMib, want: dialLedgerTestMib},
		{goos: "ios", target: 24 * dialLedgerTestMib, want: dialLedgerTestMib},
		{goos: "android", target: 64 * dialLedgerTestMib, want: 0},
		{goos: "android", target: 0, want: 0},
		{goos: "darwin", target: 128 * dialLedgerTestMib, want: 0},
		{goos: "windows", target: 0, want: 0},
		{goos: "linux", target: 0, want: 0},
	} {
		settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(c.target, c.goos)
		if settings.DialMemoryByteCount != c.want {
			t.Errorf("%s at %d: dial ledger %d, want %d", c.goos, c.target, settings.DialMemoryByteCount, c.want)
		}
	}
	if got := DefaultLowMemoryDeviceLocalSettings().DialMemoryByteCount; got != 0 {
		t.Errorf("the hosted proxies' low-memory settings have a dial ledger of %d", got)
	}
}
