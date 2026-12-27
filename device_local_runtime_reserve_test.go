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
	if flows := device.transferMemory.flowBudget(); flows != nil {
		ledger += flows.TotalByteCount()
	}
	return ledger
}

// At iOS's 32/32 the device's admission ledger and the Go runtime's own
// memory share one 32-MiB soft limit. The ledger is now cut to the soft limit
// less the runtime reserve, 18 MiB with 14 left to the runtime (span slack,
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
	if runtimeReserveTestSoftLimitByteCount < ledger+reserve || reserve < 14*runtimeReserveTestMib {
		t.Fatalf("at 32/32 the ledger holds %d beside a runtime reserve of %d, want both inside the %d soft limit with at least 14 MiB reserved",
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
		want deviceMemoryByteCount
	}{
		{goos: "ios", want: 14 * runtimeReserveTestMib},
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
	// at most two thirds of the dns, client and provider shares, 24 MiB of 32
	settings.RuntimeReserveByteCount = 64 * runtimeReserveTestMib
	if got := deviceRuntimeReserveByteCount(settings); got != 16*runtimeReserveTestMib {
		t.Errorf("a reserve past two thirds of the shares is %d, want %d", got, 16*runtimeReserveTestMib)
	}
	for _, c := range []struct {
		goos string
		want deviceMemoryByteCount
	}{
		{goos: "ios", want: 32 * runtimeReserveTestMib},
		{goos: "android", want: 0},
		{goos: "darwin", want: 0},
	} {
		if got := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(0, c.goos).RuntimeSoftLimitByteCount; got != c.want {
			t.Errorf("%s: the reserve counts against a soft limit of %d, want %d", c.goos, got, c.want)
		}
	}
}

// The iOS packet tunnel's ledger and its 14-MiB runtime reserve fit the 32-MiB
// Go soft limit at the tunnel's 32-MiB target (32/32, owner 2026-12-17) and at
// the 28-MiB target it had from 2026-12-15 (28/32). At 32 all 14 MiB of the
// reserve come out of the target, and the ledger is 18 MiB: dns 1.33, transfer
// root 7.67 beside the 1-MiB dial ledger, carriers 8 (a quarter of the
// target). At 28 the 4 MiB between the target and the limit are the runtime's,
// so only 10 come out, for the same 18-MiB ledger: dns 1.47, root 8.66
// beside the 0.875-MiB dial ledger, carriers 7. The receive backing stays on
// at both, with the H1 depth the target sizes. Before, the reserve was 12 MiB
// taken whole from the target and held to half the shares: at 28 a 17.5-MiB
// ledger, at 32 a 20-MiB one that with the runtime's 14 passed the soft limit.
func TestIosLedgerAndRuntimeReserveFitTheSoftLimitAt28And32(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	// a byte or two of rounding in each share
	near := func(got ByteCount, want float64) bool {
		return want-4 <= float64(got) && float64(got) <= want+4
	}
	for _, c := range []struct {
		targetMib       int64
		carveMib        int64
		carriersMib     int64
		receiveBacked   bool
		h1SequenceDepth int
	}{
		{targetMib: 28, carveMib: 10, carriersMib: 7, receiveBacked: true, h1SequenceDepth: 224},
		{targetMib: 32, carveMib: 14, carriersMib: 8, receiveBacked: true, h1SequenceDepth: 256},
	} {
		target := ByteCount(c.targetMib * runtimeReserveTestMib)
		settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(target, "ios")
		settings.DisableLogging = true
		device := newSettingsOwnershipDevice(t, fixture, settings, true)
		if got := deviceRuntimeReserveByteCount(device.settings); got != ByteCount(c.carveMib*runtimeReserveTestMib) {
			t.Fatalf("at %d/32 the reserve takes %d of the target, want %d MiB", c.targetMib, got, c.carveMib)
		}
		shareByteCount := float64((c.targetMib - c.carriersMib - c.carveMib) * runtimeReserveTestMib)
		dns := device.dnsMemoryTarget.Capacity()
		root := device.transferMemory.root.TotalByteCount()
		dial := device.transferMemory.dialBudget().TotalByteCount()
		carriers := device.platformTransportBudget.Stats().TotalByteCount
		// the connect ledger, a thirty-second of the target, out of the root
		dialWant := target / 32
		// and the flows' ledger, a sixty-fourth, out of the root too
		flowsWant := target / 64
		if !near(dns, shareByteCount*2/15) || !near(root, shareByteCount*13/15-float64(dialWant+flowsWant)) ||
			dial != dialWant || carriers != ByteCount(c.carriersMib*runtimeReserveTestMib) {
			t.Fatalf("at %d/32 the ledger splits into dns %.2f, root %.2f, dial %.2f, carriers %.2f MiB",
				c.targetMib, float64(dns)/runtimeReserveTestMib, float64(root)/runtimeReserveTestMib,
				float64(dial)/runtimeReserveTestMib, float64(carriers)/runtimeReserveTestMib)
		}
		ledger := runtimeReserveTestLedgerByteCount(device)
		if !near(ledger, 18*runtimeReserveTestMib) || runtimeReserveTestSoftLimitByteCount < ledger+14*runtimeReserveTestMib {
			t.Fatalf("at %d/32 the ledger holds %.2f MiB beside the 14-MiB runtime reserve, want 18 inside the 32-MiB soft limit",
				c.targetMib, float64(ledger)/runtimeReserveTestMib)
		}
		receive := device.settings.ReceiveBufferSettings
		if deviceLocalReceiveBackingEnabled(device.settings.MemoryTargetByteCount, true) != c.receiveBacked ||
			receive.H1SequenceBufferSize != c.h1SequenceDepth {
			t.Fatalf("at %d/32 the receive backing is %t with H1 depth %d, want %t and %d", c.targetMib,
				deviceLocalReceiveBackingEnabled(device.settings.MemoryTargetByteCount, true), receive.H1SequenceBufferSize,
				c.receiveBacked, c.h1SequenceDepth)
		}
		t.Logf("%d/32: ledger %.2f MiB = dns %.2f + root %.2f (braked %.2f) + dial %.2f + carriers %.2f; receive leaf %.2f MiB physical, %.2f logical, H1 depth %d",
			c.targetMib, float64(ledger)/runtimeReserveTestMib, float64(dns)/runtimeReserveTestMib,
			float64(root)/runtimeReserveTestMib, float64(root)/2/runtimeReserveTestMib,
			float64(dial)/runtimeReserveTestMib, float64(carriers)/runtimeReserveTestMib,
			float64(receive.ReceiveQueueBudget.TotalByteCount())/runtimeReserveTestMib,
			float64(receive.ReceiveHeadRecoveryBudget.TotalByteCount())/runtimeReserveTestMib,
			receive.H1SequenceBufferSize)
	}
}
