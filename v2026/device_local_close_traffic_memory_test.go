package sdk

// What a closed device still holds and counts (DeviceLocal.releaseTrafficState).
// An app can reference a device long after it has replaced it, so what the
// device keeps past its join is memory of the process, and MemoryUsed goes on
// counting it.

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A device of each platform's policy carries flows of its own tun and of a tun
// its host mapped, as an app's stack and a host's gVisor tun send them, fills
// its traffic windows, and closes. Once it has joined it counts nothing but
// the process's pools and the API requests no device's ledger has, which every
// device of the process counts, and the memory sampler's samples, which it
// keeps for the drain its owner makes after the join: the tunnel nat gives back
// the flows of the tun that never unmaps and the tables of both, and the
// traffic windows go. Work that arrives after the join, an epoch the multi
// client was handing over and a packet already past the route, counts nothing
// either.
//
// Root cause: the tunnel nat and the windows had no end. A nat's tables keep
// their size and their count, 352 bytes for each flow they have held, until a
// cap's worth of flows has ended, and the device's own tun never unmaps; the
// windows' entries age out only as new ones come or a getter reads. So a
// closed device counted, and held, 15,488 bytes for the tables of 44 ended
// flows and 9,040 bytes of block actions for as long as anything referenced
// it.
//
// It runs in a fresh process: a phone's device drops new flows while the
// process is over its memory line, and a process that ran other tests holds
// theirs.
func TestDeviceLocalCloseGivesBackWhatItsTrafficHeld(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	const flowCount = 16
	policy := func(memoryTargetByteCount ByteCount, goos string) *DeviceLocalSettings {
		return defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(memoryTargetByteCount, goos, false)
	}
	for _, c := range []struct {
		name     string
		settings *DeviceLocalSettings
		mobile   bool
	}{
		{name: "ios", settings: policy(iosPacketTunnelMemoryTargetByteCount, "ios"), mobile: true},
		{name: "android", settings: policy(64*1024*1024, "android"), mobile: true},
		{name: "windows", settings: policy(256*1024*1024, "windows")},
		{name: "darwin", settings: policy(256*1024*1024, "darwin")},
		{name: "linux", settings: policy(256*1024*1024, "linux")},
		// a proxy's, and the synthetic Fast consumer's
		{name: "low memory profile", settings: DefaultLowMemoryDeviceLocalSettings()},
	} {
		c.settings.DisableLogging = true
		c.settings.EnableRpc = false
		c.settings.AllowProvider = false
		c.settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator {
			return &memoryBoundIosFlowPathEmptyGenerator{}
		}
		device := newSettingsOwnershipDevice(t, testingAuthClientShapeSpace(t), c.settings, c.mobile)
		device.SetConnectLocation(testingStoredLocation("close-traffic"))
		memoryBoundIosFlowPathMultiClient(t, device)
		tunLocal := net.IP(device.tunnelLocalAddress.AsSlice())
		hostLocal := net.IPv4(198, 51, 100, 77)
		unmapHost, err := device.MapTunnelNatAddresses([]netip.Addr{netip.AddrFrom4([4]byte(hostLocal.To4()))})
		if err != nil {
			t.Fatal(err)
		}

		device.SendPacketBatch(packetBatchTestEncode(memoryBoundIosFlowPathBurst(tunLocal, flowCount, 40000, 0)))
		device.SendPacketBatch(packetBatchTestEncode(memoryBoundIosFlowPathBurst(hostLocal, flowCount, 40000, 0)))
		windowEpoch := func() {
			device.updateBlockActions([]*connect.BlockAction{{Time: time.Now(), Hosts: []string{"a.cluster.example"}}})
			device.updateDnsLookups([]*connect.DnsLookup{{Time: time.Now(), Name: "b.window.example"}})
		}
		windowEpoch()
		if device.transferMemory != nil {
			flow := connect.DefaultTunnelNatSettings()
			want := 2 * flowCount * (flow.FlowMemoryByteCount + flow.FlowTableMemoryByteCount)
			// the upgrade mux's tun may have opened flows of its own beside them
			if counted := device.transferMemory.tunnelNatBudget().CountedByteCount(); counted < want {
				t.Fatalf("%s: the tunnel nat counts %d with %d flows sent, want at least %d", c.name, counted, 2*flowCount, want)
			}
		}
		if usage := device.MemoryUsed(); usage.TrafficWindowByteCount <= 0 {
			t.Fatalf("%s: the filled windows are counted as %d bytes", c.name, usage.TrafficWindowByteCount)
		}

		// the host's tun ends before the device; the device's own never unmaps
		unmapHost()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err = device.CloseAndWait(ctx)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		check := func(what string) {
			t.Helper()
			usage := device.MemoryUsed()
			for name, byteCount := range map[string]int64{
				"dns":                    usage.DnsByteCount,
				"blocker":                usage.BlockerByteCount,
				"rpc queues":             usage.RpcQueueUsedByteCount,
				"traffic windows":        usage.TrafficWindowByteCount,
				"transfer root admitted": usage.TransferRootUsedByteCount,
				"transfer root counted":  usage.TransferRootCountedByteCount,
				"connect ledger":         usage.DialLedgerUsedByteCount + usage.DialLedgerCountedByteCount,
				"flows' ledger":          usage.FlowLedgerCountedByteCount,
				"carriers":               usage.PlatformTransportUsedByteCount,
				"extender directory":     usage.ExtenderDirectoryByteCount,
				"total less the process's and the sampler": usage.TotalByteCount -
					usage.poolRetainedByteCount() - usage.UnownedApiByteCount - usage.MemorySamplerByteCount,
			} {
				if byteCount != 0 {
					t.Errorf("CLOSED_DEVICE_COUNTED: %s: %s: %s counts %d bytes, want none", c.name, what, name, byteCount)
				}
			}
			if actions, lookups := device.GetBlockActions().BlockActions.Len(), device.GetDnsLookups().DnsLookups.Len(); actions != 0 || lookups != 0 {
				t.Errorf("CLOSED_DEVICE_COUNTED: %s: %s: the windows hold %d block actions and %d lookups, want none", c.name, what, actions, lookups)
			}
		}
		check("joined")
		windowEpoch()
		if device.tunnelNat.Egress(memoryBoundIosFlowPathSyn(tunLocal, 41000, memoryBoundIosFlowPathAddr(0), 443)) {
			t.Errorf("%s: a packet left through a closed device's tunnel nat", c.name)
		}
		check("late work")
	}
}
