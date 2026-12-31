package sdk

// The iOS packet tunnel's device construction, the memory between the
// extension's "initialized" sample (about 9 MB phys_footprint) and its
// "device-created" sample (about 22 MB, with about 200 goroutines), on the
// tunnel's 32/32 policy: the space the tunnel imports and the device it
// builds on it (NewDeviceLocalWithMemoryTarget), with the extender network
// client on and the extender in the feed role, as they are in the shipped
// extension: the mobile memory policy gives a phone the feed role, which has
// no gossip node (extenderRoleForPlatform), and an ios build carries no
// provider extender role (device_local_extender_mobile.go).
//
// What construction allocates and keeps is named by component: the heap
// still in use after construction by the constructor's direct callee (or, for
// what a goroutine started during construction allocated, by that
// goroutine's function), and the goroutines it leaves by function. The ledgers
// charge construction only what its owners reserve on purpose
// (DeviceLocal.MemoryUsed); everything else is scratch the budget never sees.

import (
	"context"
	"runtime/debug"
	"testing"
)

// The fixed allowance construction is charged: the most any one owner that
// no ledger charges may hold on the iOS policy (memoryBoundIosUnledgeredByteCount,
// a seventh of the 14-MiB runtime reserve). The ledgers hold 3.2 MiB right
// after construction, but for the transfers and carriers to come, not for the
// device's own state, so they are not counted here.
const scratchDeviceConstructionAllowance = memoryBoundIosUnledgeredByteCount

// What construction is charged for one read of the interface table, in place
// of what the read allocated. The table is the host's, about 12 KB an interface
// on linux, so its bytes say how many interfaces the host has and nothing about
// the device. The charge is the read of a table of some 27 interfaces, which
// gives the figures below.
const scratchDeviceInterfaceTableByteCount = 325 * 1024

// The space and the device of an iOS packet tunnel start, built once in a
// fresh process at the tunnel's Go soft limit and GOGC: the heap and stacks
// they keep and the bytes they allocate, against the fixed allowance above,
// with the goroutines they start by function and the heap by component.
//
// In the feed role, 10 runs each: on main before the start-baseline fixes it
// allocated 2.80 to 2.87 MiB and kept 0.81 to 0.83 MiB of heap and 0.34 to
// 0.47 MiB of stacks in 44 goroutines (the spoof list's first decode, 0.86 MB,
// and the peer pin store's 129-KiB file buffer the largest parts); now it
// allocates 1.84 to 1.87 MiB and keeps 0.68 to 0.71 MiB of heap and 0.25 to
// 0.43 MiB of stacks in 44 to 49 goroutines. In the member role, with the
// gossip node a phone does not run, it allocated 3.0 to 3.1 MiB in 87
// goroutines.
func TestMemoryBoundScratchDeviceConstructionIos(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	scratchDeviceProfileEveryAllocation()
	// the extension's process setup before its "initialized" sample
	SetMemoryLimit(int64(iosPacketTunnelMemoryTargetByteCount))
	debug.SetGCPercent(gcPercentForPlatform("ios"))
	scratchDeviceEnableIosFeedExtenders(t)
	keyMaterial := scratchDeviceKeyMaterial(t)
	spaceDir := scratchDeviceFeedSpaceDir(t)

	// the profile before is read first, so what it keeps is in every runtime
	// read below; the profile after is read last, after every runtime read
	beforeGoroutines := scratchDeviceGoroutinesByFunction()
	beforeProfile := scratchDeviceReadAllocProfile()
	before := scratchDeviceSettledRuntime()

	networkSpace := scratchDeviceNewFeedSpace(t, spaceDir)
	spaceGoroutines := scratchDeviceGoroutinesByFunction()
	space := scratchDeviceSettledRuntime()

	device := scratchDeviceNewIosDevice(t, networkSpace, keyMaterial, nil)
	// the extension's "device-created" sample, with no collection forced
	created := scratchDeviceReadRuntime()
	afterGoroutines := scratchDeviceGoroutinesByFunction()
	after := scratchDeviceSettledRuntime()
	usage := device.MemoryUsed()
	afterProfile := scratchDeviceReadAllocProfile()
	if role := networkSpace.GetExtenderStatus().Role; role != ExtenderRoleFeed {
		t.Fatalf("the space took the %s role, want the feed role", role)
	}

	sites := scratchDeviceWithoutHelpers(afterProfile.since(beforeProfile))
	spaceSites := scratchDeviceSitesThrough(sites, "github.com/urnetwork/sdk/v2026.newNetworkSpace")
	deviceSites := scratchDeviceSitesThrough(sites, "github.com/urnetwork/sdk/v2026.newDeviceLocalWithOverridesForPlatform")
	_, _, spaceInUse := scratchDeviceSitesSum(spaceSites)
	_, _, deviceInUse := scratchDeviceSitesSum(deviceSites)
	allAllocBytes, allAllocObjects, allInUse := scratchDeviceSitesSum(sites)
	// The tunnel address and the transports' first probe share one read of the
	// interface table. A read makes one list, whatever the number of interfaces.
	const interfaceTableFunction = "github.com/urnetwork/connect/v2026.hostControlFamilyInterfaces"
	interfaceTableSites := scratchDeviceSitesThrough(sites, interfaceTableFunction)
	interfaceTableAllocBytes, _, _ := scratchDeviceSitesSum(interfaceTableSites)
	interfaceTableReadCount := int64(0)
	for _, site := range interfaceTableSites {
		if scratchDeviceCallSite(site.functions) == scratchDeviceShortFunction(interfaceTableFunction) {
			interfaceTableReadCount += site.allocObjects
		}
	}
	if interfaceTableReadCount == 0 {
		t.Fatal("no read of the interface table was found in the profile")
	}
	chargedAllocBytes := allAllocBytes - interfaceTableAllocBytes +
		interfaceTableReadCount*scratchDeviceInterfaceTableByteCount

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
	t.Logf("interface table: allocated %s in %d reads; space and device with it at its charge: %s",
		scratchDeviceMib(float64(interfaceTableAllocBytes)), interfaceTableReadCount, scratchDeviceMib(float64(chargedAllocBytes)))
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
	if scratchDeviceConstructionAllowance < chargedAllocBytes {
		t.Errorf("construction allocates %d bytes with the interface table at its charge, charged the allowance of %d",
			chargedAllocBytes, scratchDeviceConstructionAllowance)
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

// Turns on what the test suite turns off and an iOS process runs in the feed
// role: the extender network client, resolving and saying hello in process
// (testConfigureInProcessExtenderNetworkClient). The gossip node and the
// provider extender role stay off, as an ios build has neither.
func scratchDeviceEnableIosFeedExtenders(t *testing.T) {
	t.Helper()
	SetExtenderNetworkClientEnabled(true)
	extenderNetworkClientConfigure = testConfigureInProcessExtenderNetworkClient
	extenderNodeEnabled = false
	extenderProvideRoleEnabled = false
	t.Cleanup(func() {
		SetExtenderNetworkClientEnabled(false)
		extenderNetworkClientConfigure = nil
	})
}

// A storage directory for scratchDeviceNewFeedSpace, prepared before a
// measurement: the feed role a phone's memory policy chooses, persisted as
// the space's gossip mode, since this host's runtime is not mobile.
func scratchDeviceFeedSpaceDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	localState := newLocalState(context.Background(), dir)
	err := localState.SetExtenderGossipMode(ExtenderGossipModeFeed)
	localState.Close()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// A space as scratchDeviceNewSpace builds it, on a directory from
// scratchDeviceFeedSpaceDir, so in the feed role.
func scratchDeviceNewFeedSpace(t *testing.T, dir string) *NetworkSpace {
	t.Helper()
	networkSpace := newNetworkSpace(
		context.Background(),
		*NewNetworkSpaceKey("space.example", "main"),
		NetworkSpaceValues{},
		dir,
	)
	t.Cleanup(networkSpace.close)
	return networkSpace
}
