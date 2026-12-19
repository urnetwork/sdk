package sdk

// The status the packet tunnel builds for the app and its own screens: the
// snapshots its getters return (the widget snapshot writer reads the packet
// stats, the contract details and the connected locations; the live activity
// reads the transport delay; the start reads the window status; the rpc reads
// the rest), the packet stats the multi client reports each epoch, and the
// two traffic windows each epoch rebuilds (the block actions and the dns
// lookups). Each runs on its caller's goroutine and keeps nothing after it
// returns, but each allocates its snapshot, and nothing charges those bytes:
// a caller that reads several times a second, or an epoch with a full window,
// spends them as garbage the ledgers never see.

import (
	"fmt"
	"net/netip"
	"runtime/debug"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/urnetwork/connect/v2026"
)

// The getters, each made 200 times on an iOS 32/32 device connected to the
// best available location: the bytes a call allocates through the getter are
// at most what it is charged, which is nothing, and the calls keep nothing.
func TestMemoryBoundScratchDeviceStatusSnapshotsIos(t *testing.T) {
	scratchDeviceSkipUnbounded(t, "status snapshots, bytes a call, 10 runs: GetPacketStats 3.6 KiB, GetProviderPacketStats 1.5 KiB, "+
		"GetConnectedProviderLocations 0.6 KiB, GetWindowStatus 0.7 KiB, GetMemoryStats 0.7 KiB (and a "+
		"stop of the world), GetDnsResolverStatus 64 B, GetClientLimitStatus 48 B, GetBlockActions and "+
		"GetDnsLookups 32 B, the contract details 24 B, GetTransportDelay 0; one call in flight a caller, "+
		"nothing kept; charged 0")
	if scratchDeviceInFreshProcess(t) {
		return
	}
	scratchDeviceProfileEveryAllocation()
	SetMemoryLimit(int64(iosPacketTunnelMemoryTargetByteCount))
	debug.SetGCPercent(gcPercentForPlatform("ios"))
	networkSpace := scratchDeviceNewSpace(t)
	device := scratchDeviceNewIosDevice(t, networkSpace, scratchDeviceKeyMaterial(t), nil)
	device.SetConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}})

	getters := []struct {
		name string
		call func()
	}{
		{name: "GetPacketStats", call: func() { device.GetPacketStats() }},
		{name: "GetProviderPacketStats", call: func() { device.GetProviderPacketStats() }},
		{name: "GetEgressContractDetails", call: func() { device.GetEgressContractDetails() }},
		{name: "GetIngressContractDetails", call: func() { device.GetIngressContractDetails() }},
		{name: "GetConnectedProviderLocations", call: func() { device.GetConnectedProviderLocations() }},
		{name: "GetTransportDelay", call: func() { device.GetTransportDelay() }},
		{name: "GetWindowStatus", call: func() { device.GetWindowStatus() }},
		{name: "GetClientLimitStatus", call: func() { device.GetClientLimitStatus() }},
		{name: "GetDnsResolverStatus", call: func() { device.GetDnsResolverStatus() }},
		{name: "GetBlockActions", call: func() { device.GetBlockActions() }},
		{name: "GetDnsLookups", call: func() { device.GetDnsLookups() }},
		{name: "GetMemoryStats", call: func() { device.GetMemoryStats() }},
	}
	const count = 200
	// a call that kept anything would keep it count times; what one-time
	// state a first call builds lazily (a pool's slot, a map's growth) is
	// less than this
	const keptAllowance = 1024
	for _, getter := range getters {
		getter.call()
		before := scratchDeviceReadAllocProfile()
		for range count {
			getter.call()
		}
		after := scratchDeviceReadAllocProfile()
		sites := scratchDeviceSitesThrough(scratchDeviceWithoutHelpers(after.since(before)),
			"github.com/urnetwork/sdk/v2026.(*DeviceLocal)."+getter.name)
		allocBytes, allocObjects, inUseBytes := scratchDeviceSitesSum(sites)
		byteCount := float64(allocBytes) / count
		t.Logf("%s: %s and %.1f objects a call, %d bytes in use after; top call sites:\n%s",
			getter.name, scratchDeviceKib(byteCount), float64(allocObjects)/count, inUseBytes,
			scratchDeviceTopCallSites(sites, 6))
		const chargedByteCount = 0
		if chargedByteCount < byteCount {
			t.Errorf("%s allocates %.0f bytes a call, charged %d", getter.name, byteCount, chargedByteCount)
		}
		if keptAllowance < inUseBytes {
			t.Errorf("%d calls of %s keep %d bytes", count, getter.name, inUseBytes)
		}
	}
}

// The multi client's packet stats epoch (updatePacketStats), 500 epochs on
// the iOS 32/32 device with a listener as the widget and the rpc add one: the
// bytes an epoch allocates are at most what it is charged, which is nothing.
func TestMemoryBoundScratchDevicePacketStatsEpochIos(t *testing.T) {
	scratchDeviceSkipUnbounded(t, "a packet stats epoch with a listener (one a second while traffic flows), 10 runs: 1.4 KiB; "+
		"charged 0")
	if scratchDeviceInFreshProcess(t) {
		return
	}
	scratchDeviceProfileEveryAllocation()
	SetMemoryLimit(int64(iosPacketTunnelMemoryTargetByteCount))
	debug.SetGCPercent(gcPercentForPlatform("ios"))
	networkSpace := scratchDeviceNewSpace(t)
	device := scratchDeviceNewIosDevice(t, networkSpace, scratchDeviceKeyMaterial(t), nil)
	listened := 0
	sub := device.AddPacketStatsChangeListener(&scratchDevicePacketStatsListener{changed: func() { listened += 1 }})
	defer sub.Close()

	stats := &connect.PacketStats{TransportStats: map[connect.TransportType]*connect.PacketStats{}}
	epoch := func() {
		stats.RemoteEgressPacketCount += 10
		stats.RemoteEgressByteCount += 13800
		stats.RemoteIngressPacketCount += 20
		stats.RemoteIngressByteCount += 27600
		device.updatePacketStats(stats)
	}
	epoch()
	const count = 500
	before := scratchDeviceReadAllocProfile()
	for range count {
		epoch()
	}
	after := scratchDeviceReadAllocProfile()
	sites := scratchDeviceSitesThrough(scratchDeviceWithoutHelpers(after.since(before)),
		"github.com/urnetwork/sdk/v2026.(*DeviceLocal).updatePacketStats")
	allocBytes, allocObjects, inUseBytes := scratchDeviceSitesSum(sites)
	byteCount := float64(allocBytes) / count
	t.Logf("packet stats epoch: %s and %.1f objects an epoch, %d bytes in use after, %d heard; top call sites:\n%s",
		scratchDeviceKib(byteCount), float64(allocObjects)/count, inUseBytes, listened,
		scratchDeviceTopCallSites(sites, 8))
	if listened < count {
		t.Fatalf("the listener heard %d of %d epochs", listened, count)
	}
	const chargedByteCount = 0
	if chargedByteCount < byteCount {
		t.Errorf("a packet stats epoch allocates %.0f bytes, charged %d", byteCount, chargedByteCount)
	}
}

type scratchDevicePacketStatsListener struct {
	changed func()
}

func (self *scratchDevicePacketStatsListener) PacketStatsChanged(*PacketStats) {
	self.changed()
}

// A device with what its traffic windows need, on the iOS 32/32 settings.
func scratchDeviceNewWindowsDevice() *DeviceLocal {
	return &DeviceLocal{
		log:                              connect.NewNoopLogger(),
		settings:                         scratchDeviceIosSettings(),
		dnsLookupWindowChangeListeners:   connect.NewCallbackList[DnsLookupWindowChangeListener](),
		blockActionWindowChangeListeners: connect.NewCallbackList[BlockActionWindowChangeListener](),
		dnsResolver:                      newDnsResolverStatusTracker(),
	}
}

// The traffic windows once full (BlockActionWindowMaxCount, 256 on iOS): each
// epoch with one new block action, or one new dns lookup, with no listener,
// 500 epochs each. The window is trimmed in place and built only for a
// listener, so an epoch allocates its own entry. The bytes an epoch allocates
// are at most what it is charged, which is nothing.
func TestMemoryBoundScratchDeviceTrafficWindowEpochsIos(t *testing.T) {
	scratchDeviceSkipUnbounded(t, "traffic window epochs with the window full (256), 10 runs: a block action epoch 1.6 KiB, a dns "+
		"lookup epoch 0.7 KiB, each its own new entry (it was 6.1 and 2.9 KiB, rebuilding the window each epoch); charged 0")
	if scratchDeviceInFreshProcess(t) {
		return
	}
	clusterIps := []netip.Addr{}
	clusterHosts := []string{}
	for i := range 32 {
		clusterIps = append(clusterIps, netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}))
		clusterHosts = append(clusterHosts, fmt.Sprintf("n%02d.cluster.example", i))
	}
	device := scratchDeviceNewWindowsDevice()
	blockAction := func() {
		device.updateBlockActions([]*connect.BlockAction{{
			Time:        time.Now(),
			Ips:         clusterIps,
			Hosts:       clusterHosts,
			PacketCount: 1,
			ByteCount:   1500,
		}})
	}
	lookupIndex := 0
	addrs := []netip.Addr{}
	for i := range 16 {
		addrs = append(addrs, netip.AddrFrom4([4]byte{203, 0, 113, byte(i)}))
	}
	dnsLookup := func() {
		lookupIndex += 1
		device.updateDnsLookups([]*connect.DnsLookup{{
			Time:        time.Now(),
			Name:        fmt.Sprintf("l%08d.window.example", lookupIndex),
			Type:        dnsmessage.TypeA,
			Answered:    true,
			Rcode:       dnsmessage.RCodeSuccess,
			Addrs:       addrs,
			AnswerCount: len(addrs),
			Source:      connect.DnsLookupSourceResolver,
		}})
	}
	limit := device.settings.BlockActionWindowMaxCount
	for range limit {
		blockAction()
		dnsLookup()
	}
	if len(device.blockActions) != limit || device.dnsLookups.count != limit {
		t.Fatalf("the windows hold %d actions and %d lookups, want %d", len(device.blockActions), device.dnsLookups.count, limit)
	}
	const count = 500
	blockByteCount, blockObjectCount := scratchDeviceAllocationsPerCall(count, blockAction)
	dnsByteCount, dnsObjectCount := scratchDeviceAllocationsPerCall(count, dnsLookup)
	t.Logf("a block action epoch with %d in the window: %s and %.1f objects", limit, scratchDeviceKib(blockByteCount), blockObjectCount)
	t.Logf("a dns lookup epoch with %d in the window: %s and %.1f objects", limit, scratchDeviceKib(dnsByteCount), dnsObjectCount)
	const chargedByteCount = 0
	if chargedByteCount < blockByteCount {
		t.Errorf("a block action epoch allocates %.0f bytes, charged %d", blockByteCount, chargedByteCount)
	}
	if chargedByteCount < dnsByteCount {
		t.Errorf("a dns lookup epoch allocates %.0f bytes, charged %d", dnsByteCount, chargedByteCount)
	}
}
