package sdk

// The device's side of the dns path at the iOS packet tunnel's 32/32 target:
// the dns share it stamps on its mux, and what its lookup window allocates for
// each lookup the mux hands it (connect memory_bound_ios_dns_path_test.go
// measures the mux, its resolver cache and its DoH transport).

import (
	"fmt"
	"net/netip"
	"reflect"
	"runtime"
	"runtime/metrics"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/urnetwork/connect"
)

// The dns share connect's dns path tests take as the device's
// (connect memoryBoundIosDnsPathShareByteCount).
const memoryBoundIosDnsPathShareByteCount ByteCount = 1398101

// The iOS packet tunnel's device at its own target
// (iosPacketTunnelMemoryTargetByteCount, 32 MiB inside the 32-MiB soft limit)
// stamps a dns share of memoryBoundIosDnsPathShareByteCount on its mux
// (DeviceLocal.dnsMemoryTarget, DnsUpgradeSettings.MemoryTarget), the share
// connect's dns path tests measure against.
func TestMemoryBoundIosDnsShareIsTheDnsPathTestsShare(t *testing.T) {
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "ios", false)
	dnsShareByteCount, _, _, _ := deviceMemoryShares(settings)
	if dnsShareByteCount != memoryBoundIosDnsPathShareByteCount {
		t.Fatalf("the iOS device's dns share is %d, connect's dns path tests take %d", dnsShareByteCount, memoryBoundIosDnsPathShareByteCount)
	}
}

// What connect's dns path tests take as the phone's settings is what the iOS packet
// tunnel's device passes on: connect's defaults under the process budget its app sets
// (SetMemoryLimit), every one of them unchanged, with the device's dns share as their
// memory target. A setting changed on the way here would leave those tests green while
// the phone's pages waited for their names. The device's own are its servers, their
// learned order and the account's post quantum setting.
func TestMemoryBoundIosDeviceDnsSettingsAreTheDnsPathTestsSettings(t *testing.T) {
	// the memory limit is the process's
	if runIsolatedLoadTest(t) {
		return
	}
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "ios", false)
	SetMemoryLimit(int64(settings.RuntimeSoftLimitByteCount))
	if budget := connect.MemoryBudget(); budget != 32*1024*1024 {
		t.Errorf("the iOS packet tunnel's process budget is %d, connect's dns path tests take 32 MiB", budget)
	}
	settings.DisableLogging = true
	settings.AllowProvider = false
	settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator { return &testingDnsOwnerGenerator{} }
	fixture := testingPairedAuthSpace(t)
	fixture.seedDistinctLogin(t)
	device, err := newDeviceLocalWithOverrides(fixture.networkSpace, fixture.initialJwt, "dns-settings", "test", "0",
		fixture.instanceId, settings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	// a location builds the mux, on the settings the device passes on
	device.SetConnectLocation(testingStoredLocation("live-destination"))

	var passed connect.DnsUpgradeSettings
	func() {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		if device.upgradeMux == nil {
			t.Fatal("the device built no mux")
		}
		passed = *device.upgradeMuxSettings.Dns
	}()
	if share := passed.MemoryTarget.Capacity(); share != memoryBoundIosDnsPathShareByteCount {
		t.Errorf("the device passes a dns share of %d on, connect's dns path tests take %d", share, memoryBoundIosDnsPathShareByteCount)
	}
	defaults := *connect.DefaultUpgradeMuxSettings().Dns
	for _, dns := range []*connect.DnsUpgradeSettings{&passed, &defaults} {
		dns.MemoryTarget = nil
		dns.Resolver = nil
		dns.ServerStatsSeed = nil
		dns.PostQuantumRequired = nil
	}
	if !reflect.DeepEqual(passed, defaults) {
		t.Errorf("the device passes dns settings on that connect's dns path tests do not take:\n%+v\nwant\n%+v", passed, defaults)
	}
}

// What one lookup may allocate in the device's window at most: the lookup it
// keeps (its id, its strings and its address list, about 0.4 KiB with one
// address) and its share of the epoch's snapshot (one slot of the window), so
// about half a KiB; the bound doubles it.
const memoryBoundIosDnsLookupAllocationByteCount = 1024

// A page's burst of lookups reaching the device in one epoch of the mux's
// lookup callback (updateDnsLookups), each an A answer with one address, into
// a window already full (BlockActionWindowMaxCount, 256 on iOS), on the iOS
// packet tunnel's settings and with a screen listening: what the window
// allocates a lookup must fit memoryBoundIosDnsLookupAllocationByteCount.
// Rounds of 300 lookups in one epoch and of 300 over 30 epochs of 10, as a
// slower page hands them over.
func TestMemoryBoundIosDeviceDnsLookupChurnFitsItsBound(t *testing.T) {
	type round struct {
		lookupCount    int
		epochCount     int
		allocByteCount int64
		objectCount    int64
	}
	rounds := []round{}
	for _, epochSize := range []int{300, 10} {
		synctest.Test(t, func(t *testing.T) {
			settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "ios", false)
			device := &DeviceLocal{
				log:                              connect.NewNoopLogger(),
				settings:                         settings,
				dnsLookupWindowChangeListeners:   connect.NewCallbackList[DnsLookupWindowChangeListener](),
				blockActionWindowChangeListeners: connect.NewCallbackList[BlockActionWindowChangeListener](),
				dnsResolver:                      newDnsResolverStatusTracker(),
			}
			device.AddDnsLookupWindowChangeListener(memoryBoundIosDnsLookupListener{})
			lookup := func(index int) *connect.DnsLookup {
				return &connect.DnsLookup{
					Time:        time.Now(),
					Name:        fmt.Sprintf("page-%04d.cdn.example", index),
					Type:        dnsmessage.TypeA,
					Answered:    true,
					Rcode:       dnsmessage.RCodeSuccess,
					Addrs:       []netip.Addr{netip.AddrFrom4([4]byte{203, 0, 113, byte(index)})},
					AnswerCount: 1,
					Source:      connect.DnsLookupSourceResolver,
					Server:      "doh.example",
					Latency:     20 * time.Millisecond,
				}
			}
			// the window full before the burst
			fill := []*connect.DnsLookup{}
			for index := range settings.BlockActionWindowMaxCount {
				fill = append(fill, lookup(index))
			}
			device.updateDnsLookups(fill)
			epochs := [][]*connect.DnsLookup{}
			const lookupCount = 300
			for start := 0; start < lookupCount; start += epochSize {
				epoch := []*connect.DnsLookup{}
				for index := start; index < min(lookupCount, start+epochSize); index += 1 {
					epoch = append(epoch, lookup(1000+index))
				}
				epochs = append(epochs, epoch)
			}
			samples := []metrics.Sample{{Name: "/gc/heap/allocs:bytes"}, {Name: "/gc/heap/allocs:objects"}}
			runtime.GC()
			metrics.Read(samples)
			beforeBytes, beforeObjects := samples[0].Value.Uint64(), samples[1].Value.Uint64()
			for _, epoch := range epochs {
				device.updateDnsLookups(epoch)
				time.Sleep(time.Second)
			}
			runtime.GC()
			metrics.Read(samples)
			rounds = append(rounds, round{
				lookupCount:    lookupCount,
				epochCount:     len(epochs),
				allocByteCount: int64(samples[0].Value.Uint64() - beforeBytes),
				objectCount:    int64(samples[1].Value.Uint64() - beforeObjects),
			})
			runtime.KeepAlive(epochs)
		})
	}
	for _, r := range rounds {
		t.Logf("[memory-bound-ios] dns lookup window churn lookups=%d epochs=%d allocated=%d objects=%d per_lookup=%d bound=%d",
			r.lookupCount, r.epochCount, r.allocByteCount, r.objectCount, r.allocByteCount/int64(r.lookupCount), memoryBoundIosDnsLookupAllocationByteCount)
	}
	for _, r := range rounds {
		if perLookup := r.allocByteCount / int64(r.lookupCount); memoryBoundIosDnsLookupAllocationByteCount < perLookup {
			t.Errorf("%d lookups over %d epochs allocate %d bytes a lookup in the device's window, past the %d it must allocate",
				r.lookupCount, r.epochCount, perLookup, memoryBoundIosDnsLookupAllocationByteCount)
		}
	}
}

// A screen that listens to the lookup window and keeps nothing.
type memoryBoundIosDnsLookupListener struct{}

func (self memoryBoundIosDnsLookupListener) DnsLookupWindowChanged(window *DnsLookupWindow) {}
