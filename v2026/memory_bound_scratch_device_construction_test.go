package sdk

// The iOS packet tunnel's device construction, the memory between the
// extension's "initialized" sample (about 9 MB phys_footprint) and its
// "device-created" sample (about 22 MB, with about 200 goroutines), on the
// tunnel's 32/32 policy: the space the tunnel imports and the device it
// builds on it (NewDeviceLocalWithMemoryTarget), with the extender network
// client, the gossip node and the provider extender role on, as they are in
// the shipped extension.
//
// What construction allocates and keeps is named by component: the heap
// still in use after construction by the constructor's direct callee (or, for
// what a goroutine started during construction allocated, by that
// goroutine's function), and the goroutines it leaves by function. The ledgers
// charge construction only what its owners reserve on purpose
// (DeviceLocal.MemoryUsed); everything else is scratch the budget never sees.

import (
	"runtime/debug"
	"testing"
)

// The fixed allowance construction is charged: the most any one owner that
// no ledger charges may hold on the iOS policy (memoryBoundIosUnledgeredByteCount,
// a seventh of the 14-MiB runtime reserve). The ledgers hold 3.2 MiB right
// after construction, but for the transfers and carriers to come, not for the
// device's own state, so they are not counted here.
const scratchDeviceConstructionAllowance = memoryBoundIosUnledgeredByteCount

// The space and the device of an iOS packet tunnel start, built once in a
// fresh process at the tunnel's Go soft limit and GOGC: the heap and stacks
// they keep and the bytes they allocate, against the fixed allowance above,
// with the goroutines they start by function and the heap by component.
func TestMemoryBoundScratchDeviceConstructionIos(t *testing.T) {
	scratchDeviceSkipUnbounded(t, "device construction (iOS 32/32 space and device, offline), 10 runs: allocates 3.0 to 3.1 MiB; "+
		"keeps 1.0 MiB of heap and 0.5 to 0.6 MiB of stacks in 87 goroutines (56 the space's, 44 of those "+
		"its gossip node's: libp2p, and gossipsub with a validation worker a cpu and 8 connectors); "+
		"runtime total +3.8 to 4.7 MiB at device-created, uncollected; charged the 2-MiB unledgered "+
		"allowance")
	if scratchDeviceInFreshProcess(t) {
		return
	}
	scratchDeviceProfileEveryAllocation()
	// the extension's process setup before its "initialized" sample
	SetMemoryLimit(int64(iosPacketTunnelMemoryTargetByteCount))
	debug.SetGCPercent(gcPercentForPlatform("ios"))
	scratchDeviceEnableIosExtenders(t)
	keyMaterial := scratchDeviceKeyMaterial(t)

	// the profile before is read first, so what it keeps is in every runtime
	// read below; the profile after is read last, after every runtime read
	beforeGoroutines := scratchDeviceGoroutinesByFunction()
	beforeProfile := scratchDeviceReadAllocProfile()
	before := scratchDeviceSettledRuntime()

	networkSpace := scratchDeviceNewSpace(t)
	spaceGoroutines := scratchDeviceGoroutinesByFunction()
	space := scratchDeviceSettledRuntime()

	device := scratchDeviceNewIosDevice(t, networkSpace, keyMaterial, nil)
	// the extension's "device-created" sample, with no collection forced
	created := scratchDeviceReadRuntime()
	afterGoroutines := scratchDeviceGoroutinesByFunction()
	after := scratchDeviceSettledRuntime()
	usage := device.MemoryUsed()
	afterProfile := scratchDeviceReadAllocProfile()

	sites := scratchDeviceWithoutHelpers(afterProfile.since(beforeProfile))
	spaceSites := scratchDeviceSitesThrough(sites, "github.com/urnetwork/sdk/v2026.newNetworkSpace")
	deviceSites := scratchDeviceSitesThrough(sites, "github.com/urnetwork/sdk/v2026.newDeviceLocalWithOverridesForPlatform")
	_, _, spaceInUse := scratchDeviceSitesSum(spaceSites)
	_, _, deviceInUse := scratchDeviceSitesSum(deviceSites)
	allAllocBytes, allAllocObjects, allInUse := scratchDeviceSitesSum(sites)

	spaceGoroutineLines, spaceGoroutineCount := scratchDeviceGoroutinesAdded(beforeGoroutines, spaceGoroutines)
	deviceGoroutineLines, deviceGoroutineCount := scratchDeviceGoroutinesAdded(spaceGoroutines, afterGoroutines)

	component := func(site *scratchDeviceAllocSite) string {
		return scratchDeviceConstructionComponent(site.functions)
	}
	inUse := func(site *scratchDeviceAllocSite) int64 {
		return site.inUseBytes
	}
	allocated := func(site *scratchDeviceAllocSite) int64 {
		return site.allocBytes
	}

	t.Logf("space: heap live +%s, stacks +%s, %d goroutines; in use through its constructor %s",
		scratchDeviceMib(float64(space.heapLiveByteCount)-float64(before.heapLiveByteCount)),
		scratchDeviceMib(float64(space.stackByteCount)-float64(before.stackByteCount)),
		spaceGoroutineCount, scratchDeviceMib(float64(spaceInUse)))
	t.Logf("device: heap live +%s, stacks +%s, %d goroutines; in use through its constructor %s",
		scratchDeviceMib(float64(after.heapLiveByteCount)-float64(space.heapLiveByteCount)),
		scratchDeviceMib(float64(after.stackByteCount)-float64(space.stackByteCount)),
		deviceGoroutineCount, scratchDeviceMib(float64(deviceInUse)))
	t.Logf("space and device: allocated %s in %d objects, %s of it in use after",
		scratchDeviceMib(float64(allAllocBytes)), allAllocObjects, scratchDeviceMib(float64(allInUse)))
	t.Logf("at device-created, uncollected: runtime total +%s, heap objects +%s, stacks +%s, goroutines +%d",
		scratchDeviceMib(float64(created.totalByteCount)-float64(before.totalByteCount)),
		scratchDeviceMib(float64(created.heapObjectByteCount)-float64(before.heapObjectByteCount)),
		scratchDeviceMib(float64(created.stackByteCount)-float64(before.stackByteCount)),
		created.goroutineCount-before.goroutineCount)
	t.Logf("ledgers after construction: total %d (dns %d, transfer root %d, dial %d, carriers %d)",
		usage.TotalByteCount, usage.DnsByteCount, usage.TransferRootUsedByteCount,
		usage.DialLedgerUsedByteCount, usage.PlatformTransportUsedByteCount)
	t.Logf("heap in use after construction by component:\n%s", scratchDeviceTop(sites, 50, component, inUse))
	t.Logf("bytes allocated during construction by component:\n%s", scratchDeviceTop(sites, 40, component, allocated))
	t.Logf("space goroutines by function:\n%s", spaceGoroutineLines)
	t.Logf("device goroutines by function:\n%s", deviceGoroutineLines)
	t.Logf("top call sites by bytes allocated:\n%s", scratchDeviceTopCallSites(sites, 40))

	keptByteCount := int64(after.heapLiveByteCount) - int64(before.heapLiveByteCount) +
		int64(after.stackByteCount) - int64(before.stackByteCount)
	if scratchDeviceConstructionAllowance < keptByteCount {
		t.Errorf("construction keeps %d bytes of heap and stacks, charged the allowance of %d",
			keptByteCount, scratchDeviceConstructionAllowance)
	}
	if scratchDeviceConstructionAllowance < allAllocBytes {
		t.Errorf("construction allocates %d bytes, charged the allowance of %d",
			allAllocBytes, scratchDeviceConstructionAllowance)
	}
}

// The component of a construction allocation: the callee of the space or
// device constructor the stack passes through, else the function of the
// goroutine that made it.
func scratchDeviceConstructionComponent(functions []string) string {
	constructors := []string{
		"github.com/urnetwork/sdk/v2026.newDeviceLocalWithOverridesForPlatform",
		"github.com/urnetwork/sdk/v2026.newNetworkSpaceWithConnectSettingsAndApiAlt",
	}
	for i, function := range functions {
		for _, constructor := range constructors {
			if function == constructor {
				if 0 < i {
					return scratchDeviceShortFunction(functions[i-1])
				}
				return scratchDeviceShortFunction(function)
			}
		}
	}
	if 0 < len(functions) {
		return "goroutine " + scratchDeviceShortFunction(scratchDeviceGoroutineRoot(functions))
	}
	return "?"
}
