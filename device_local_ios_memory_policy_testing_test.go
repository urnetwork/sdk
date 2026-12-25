package sdk

import (
	"reflect"
	"runtime"
	"testing"
	"time"
)

const iosPolicyTestingMib = 1024 * 1024

// The Android iOS surrogate (the app's debug ios-memory-audit-v4 profile)
// measures the iOS memory budget on the phones. With the testing switch on,
// an Android device at the surrogate's 32-MiB target is built with the iOS
// tunnel's policy on top of Android's own profile: the connect ledger taken
// out of the transfer root (every platform's, a thirty-second of the target),
// the runtime reserve inside the target, and the footprint brake, which halves
// the root once the host's footprint source passes its threshold. Each is the iOS
// policy's own value, whatever it is tuned to, and the ledger is the iOS
// device's at the same target, number for number. Before the switch existed,
// only GOOS ios had the policy, so the surrogate could not run it.
func TestIosMemoryPolicyForTestingGivesAnAndroidDeviceTheLedgerReserveAndBrake(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	target := ByteCount(32 * iosPolicyTestingMib)

	// the iOS policy's own values, whatever they are tuned to
	iosSettings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(target, "ios")
	iosSettings.DisableLogging = true
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(target, "android", true)
	settings.DisableLogging = true
	if deviceConnectLedgerByteCount(settings) <= 0 || settings.RuntimeReserveByteCount <= 0 || !settings.memoryBrake.enabled() ||
		deviceConnectLedgerByteCount(settings) != deviceConnectLedgerByteCount(iosSettings) ||
		settings.RuntimeReserveByteCount != iosSettings.RuntimeReserveByteCount ||
		settings.memoryBrake.EngageByteCount != iosSettings.memoryBrake.EngageByteCount ||
		settings.memoryBrake.ReleaseByteCount != iosSettings.memoryBrake.ReleaseByteCount {
		t.Fatalf("android with the testing switch: dial ledger %d, runtime reserve %d, brake %+v; want the iOS policy's %d, %d and %+v",
			deviceConnectLedgerByteCount(settings), settings.RuntimeReserveByteCount, settings.memoryBrake,
			deviceConnectLedgerByteCount(iosSettings), iosSettings.RuntimeReserveByteCount, iosSettings.memoryBrake)
	}
	device := newSettingsOwnershipDevice(t, fixture, settings, true)

	dial := device.transferMemory.dialBudget()
	if dial == nil || dial.TotalByteCount() != deviceConnectLedgerByteCount(iosSettings) {
		t.Fatalf("the android device built no connect ledger of the iOS policy's %d (%v)", deviceConnectLedgerByteCount(iosSettings), dial)
	}
	reserve := deviceRuntimeReserveByteCount(device.settings)
	ledger := runtimeReserveTestLedgerByteCount(device)
	if reserve <= 0 || target < ledger+reserve {
		t.Fatalf("the android device's ledger holds %d beside a runtime reserve of %d, want a reserve inside the %d target",
			ledger, reserve, target)
	}

	// the same ledger as the iOS device at the same target
	iosDevice := newSettingsOwnershipDevice(t, fixture, iosSettings, true)
	ledgerNumbers := func(device *DeviceLocal) []int64 {
		return []int64{
			device.dnsMemoryTarget.Capacity(),
			device.transferMemory.root.TotalByteCount(),
			device.transferMemory.dialBudget().TotalByteCount(),
			device.platformTransportBudget.Stats().TotalByteCount,
			deviceRuntimeReserveByteCount(device.settings),
		}
	}
	if got, want := ledgerNumbers(device), ledgerNumbers(iosDevice); !reflect.DeepEqual(got, want) {
		t.Fatalf("the android device's ledger (dns, root, dial, carriers, reserve) is %v, want the iOS device's %v", got, want)
	}
	if !reflect.DeepEqual(lowMemorySettingsSnapshot(device.settings), lowMemorySettingsSnapshot(iosDevice.settings)) {
		t.Fatal("the android device's queue policy differs from the iOS device's at the same target")
	}

	// the brake runs over the device's own root, fed by the host's source
	if device.memoryBrake == nil {
		t.Fatal("the android device built no memory brake")
	}
	root := device.transferMemory.root
	rootByteCount := root.TotalByteCount()
	source := &memoryBrakeTestSource{reads: make(chan struct{})}
	source.byteCount.Store(ByteCount(settings.memoryBrake.EngageByteCount) + iosPolicyTestingMib)
	device.SetPhysicalFootprintSource(source)
	// the brake decides on its read before the next read returns
	for i := 0; i < 2; i += 1 {
		select {
		case <-source.reads:
		case <-time.After(10 * time.Second):
			t.Fatalf("the brake did not read the footprint (%d reads)", i)
		}
	}
	device.SetPhysicalFootprintSource(nil)
	go func() {
		for range source.reads {
		}
	}()
	if got, want := root.TotalByteCount(), (rootByteCount+1)/2; got != want {
		t.Fatalf("a footprint past the brake's threshold left the android device's root total at %d, want %d", got, want)
	}
}

// Without the switch an Android device keeps Android's policy: no runtime
// reserve and no steady brake, at the surrogate's 32 MiB, Android's 64 MiB and
// the default; its connect ledger is every platform's, a thirty-second of its
// target out of the root. The switch changes no other platform: iOS has the
// policy either way, and the desktops never take it, so on this host the
// public constructors' defaults are the same with the switch on.
func TestIosMemoryPolicyForTestingIsOffByDefaultAndOnlyForAndroid(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	for _, target := range []ByteCount{0, 32 * iosPolicyTestingMib, 64 * iosPolicyTestingMib} {
		settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(target, "android", false)
		if settings.DialMemoryByteCount != 0 || settings.RuntimeReserveByteCount != 0 || settings.memoryBrake.enabled() {
			t.Errorf("android at %d without the switch: dial ledger setting %d, runtime reserve %d, brake enabled %t",
				target, settings.DialMemoryByteCount, settings.RuntimeReserveByteCount, settings.memoryBrake.enabled())
		}
		if !reflect.DeepEqual(lowMemorySettingsSnapshot(settings), lowMemorySettingsSnapshot(defaultDeviceLocalSettingsWithMemoryTargetForPlatform(target, "android"))) {
			t.Errorf("android at %d without the switch differs from the platform defaults", target)
		}
	}
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(32*iosPolicyTestingMib, "android", false)
	settings.DisableLogging = true
	device := newSettingsOwnershipDevice(t, fixture, settings, true)
	_, clientShare, _, providerShare := deviceMemoryShares(device.settings)
	// every platform's brake has its startup window (memory_brake.go); the
	// switch adds the steady footprint threshold
	dial := device.transferMemory.dialBudget()
	if dial == nil || dial.TotalByteCount() != deviceConnectLedgerByteCount(device.settings) ||
		device.memoryBrake == nil || device.memoryBrake.settings.enabled() ||
		deviceRuntimeReserveByteCount(device.settings) != 0 ||
		device.transferMemory.root.TotalByteCount() != clientShare+providerShare-dial.TotalByteCount()-device.transferMemory.flowBudget().TotalByteCount() {
		t.Fatal("an android device without the switch built a steady brake or a runtime reserve, or not every platform's connect ledger")
	}

	for _, goos := range []string{"ios", "darwin", "windows", "linux"} {
		for _, target := range []ByteCount{0, 32 * iosPolicyTestingMib} {
			on := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(target, goos, true)
			off := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(target, goos, false)
			if on.DialMemoryByteCount != off.DialMemoryByteCount || on.RuntimeReserveByteCount != off.RuntimeReserveByteCount ||
				on.memoryBrake.enabled() != off.memoryBrake.enabled() ||
				on.MemoryTargetByteCount != off.MemoryTargetByteCount || on.LowMemoryProfile != off.LowMemoryProfile {
				t.Errorf("%s at %d: the testing switch changed the platform's settings", goos, target)
				continue
			}
			// the desktops' profile leaves its queue budgets to the device
			if on.LowMemoryProfile && !reflect.DeepEqual(lowMemorySettingsSnapshot(on), lowMemorySettingsSnapshot(off)) {
				t.Errorf("%s at %d: the testing switch changed the platform's queue policy", goos, target)
			}
		}
	}

	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		t.Skip("the host checks below run on a desktop host")
	}
	previous := SetIosMemoryPolicyForTesting(true)
	t.Cleanup(func() { SetIosMemoryPolicyForTesting(previous) })
	if previous {
		t.Fatal("the testing switch was on by default")
	}
	if !SetIosMemoryPolicyForTesting(true) {
		t.Fatal("the testing switch did not return its previous setting")
	}
	for _, settings := range []*DeviceLocalSettings{DefaultDeviceLocalSettings(), defaultDeviceLocalSettingsWithMemoryTarget(32 * iosPolicyTestingMib)} {
		if settings.DialMemoryByteCount != 0 || settings.RuntimeReserveByteCount != 0 || settings.memoryBrake.enabled() {
			t.Errorf("on %s the switch gave the public defaults the iOS policy", runtime.GOOS)
		}
	}
}
