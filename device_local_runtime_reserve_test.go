package sdk

import (
	"testing"
)

const runtimeReserveTestMib = 1024 * 1024

// The iOS tunnel's soft limit (apple TunnelDeviceMemoryTarget, 32/32).
const runtimeReserveTestSoftLimitByteCount = 32 * runtimeReserveTestMib

// What the device's admission ledger may hold: the dns share, the transfer
// root, the dial ledger beside it, and the carrier budget.
func runtimeReserveTestLedgerByteCount(device *DeviceLocal) ByteCount {
	ledger := device.dnsMemoryTarget.Capacity() +
		device.transferMemory.root.TotalByteCount() +
		device.platformTransportBudget.Stats().TotalByteCount
	if dial := device.transferMemory.dialBudget(); dial != nil {
		ledger += dial.TotalByteCount()
	}
	return ledger
}

// At iOS's 32/32 the device's admission ledger and the Go runtime's own
// memory share one 32-MiB soft limit. The ledger is now cut to the target less
// the runtime reserve, 20 MiB with 12 left to the runtime (span slack,
// metadata, stacks; deviceRuntimeReserveByteCount), while the policy sized by
// the target itself is unchanged: the receive backing stays on with its
// 256-deep H1 queue and 2/7 advertisement, which a 24-MiB target lost, and the
// carriers keep their quarter, so the windows keep their exits. Before, the
// ledger alone could fill the whole soft limit (32 MiB), so the runtime's
// memory beside it pushed the heap over the limit.
func TestIosLedgerLeavesTheRuntimeReserveInsideTheSoftLimit(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(32*runtimeReserveTestMib, "ios")
	settings.DisableLogging = true
	device := newSettingsOwnershipDevice(t, fixture, settings, true)

	reserve := ByteCount(device.settings.RuntimeReserveByteCount)
	ledger := runtimeReserveTestLedgerByteCount(device)
	if runtimeReserveTestSoftLimitByteCount < ledger+reserve || reserve < 12*runtimeReserveTestMib {
		t.Fatalf("at 32/32 the ledger holds %d beside a runtime reserve of %d, want both inside the %d soft limit with at least 12 MiB reserved",
			ledger, reserve, runtimeReserveTestSoftLimitByteCount)
	}

	receive := device.settings.ReceiveBufferSettings
	if !deviceLocalReceiveBackingEnabled(device.settings.MemoryTargetByteCount, true) ||
		receive.H1SequenceBufferSize != 256 ||
		receive.AdvertisedReceiveWindowBudgetScaleNumerator != 2 ||
		receive.AdvertisedReceiveWindowBudgetScaleDenominator != 7 {
		t.Fatalf("the reserve changed the target's receive policy: backing %t, h1 depth %d, scale %d/%d",
			deviceLocalReceiveBackingEnabled(device.settings.MemoryTargetByteCount, true),
			receive.H1SequenceBufferSize,
			receive.AdvertisedReceiveWindowBudgetScaleNumerator,
			receive.AdvertisedReceiveWindowBudgetScaleDenominator)
	}

	capacity := func() int {
		device.preferenceMutationLock.Lock()
		defer device.preferenceMutationLock.Unlock()
		return device.windowCarrierCapacityWithLock()
	}()
	t.Logf("32/32 with a %d-MiB runtime reserve: ledger %.2f MiB = dns %.2f + root %.2f + dial %.2f + carriers %.2f; window carriers %d; receive leaf %.2f MiB",
		reserve/runtimeReserveTestMib,
		float64(ledger)/runtimeReserveTestMib,
		float64(device.dnsMemoryTarget.Capacity())/runtimeReserveTestMib,
		float64(device.transferMemory.root.TotalByteCount())/runtimeReserveTestMib,
		float64(device.transferMemory.dialBudget().TotalByteCount())/runtimeReserveTestMib,
		float64(device.platformTransportBudget.Stats().TotalByteCount)/runtimeReserveTestMib,
		capacity,
		float64(receive.ReceiveQueueBudget.TotalByteCount())/runtimeReserveTestMib)
	if got := device.platformTransportBudget.Stats().TotalByteCount; got != device.settings.MemoryTargetByteCount/4 {
		t.Fatalf("the reserve cut the carriers to %d, want their quarter of the target %d", got, device.settings.MemoryTargetByteCount/4)
	}
}

// Only iOS reserves: a device whose settings leave the reserve off keeps its
// whole target as its ledger, as before.
func TestRuntimeReserveIsOnByDefaultOnlyOnIos(t *testing.T) {
	for _, c := range []struct {
		goos string
		want int64
	}{
		{goos: "ios", want: 12 * runtimeReserveTestMib},
		{goos: "android", want: 0},
		{goos: "darwin", want: 0},
		{goos: "windows", want: 0},
		{goos: "linux", want: 0},
	} {
		for _, target := range []ByteCount{0, 32 * runtimeReserveTestMib} {
			if got := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(target, c.goos).RuntimeReserveByteCount; got != c.want {
				t.Errorf("%s at %d: runtime reserve %d, want %d", c.goos, target, got, c.want)
			}
		}
	}
	if got := DefaultLowMemoryDeviceLocalSettings().RuntimeReserveByteCount; got != 0 {
		t.Errorf("the hosted proxies' low-memory settings reserve %d", got)
	}
	settings := DefaultLowMemoryDeviceLocalSettings()
	if got := deviceRuntimeReserveByteCount(settings); got != 0 {
		t.Errorf("without a reserve setting the reserve is %d", got)
	}
	// at most half the dns, client and provider shares, 24 MiB of 32
	settings.RuntimeReserveByteCount = 64 * runtimeReserveTestMib
	if got := deviceRuntimeReserveByteCount(settings); got != 12*runtimeReserveTestMib {
		t.Errorf("a reserve past half the shares is %d, want %d", got, 12*runtimeReserveTestMib)
	}
}
