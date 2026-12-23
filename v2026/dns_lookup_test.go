//go:build !ios

package sdk

// The device's dns lookup window (dns_lookup.go) and its screen surface
// (dns_lookup_view_controller.go): the window is bounded by exactly the block
// action window's two settings, by count and by age, keeps time order, frees
// its slots when it empties, and turns the mux's record into the lookup the
// screens show; the view controller keeps the block action view controller's
// window; the remote device mirrors the window over the device rpc; and a real
// device records a query sent through its packet path, across a mux rebuild.
// Time advances in a synctest bubble where a test needs it; nothing touches the
// network.

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"golang.org/x/net/dns/dnsmessage"

	"github.com/urnetwork/connect/v2026"
)

// A device with only what the window needs: its settings, its listeners and
// the dns selection, as the block retention tests build one.
func newDnsLookupTestDevice() *DeviceLocal {
	return &DeviceLocal{
		log:                              connect.NewNoopLogger(),
		settings:                         DefaultDeviceLocalSettings(),
		dnsLookupWindowChangeListeners:   connect.NewCallbackList[DnsLookupWindowChangeListener](),
		blockActionWindowChangeListeners: connect.NewCallbackList[BlockActionWindowChangeListener](),
		dnsResolver:                      newDnsResolverStatusTracker(),
	}
}

// A mux record of an answered A lookup of name at time.
func testingDnsLookupRecord(name string, time time.Time) *connect.DnsLookup {
	return &connect.DnsLookup{
		Time:        time,
		Name:        name,
		Type:        dnsmessage.TypeA,
		Answered:    true,
		Rcode:       dnsmessage.RCodeSuccess,
		Addrs:       []netip.Addr{netip.MustParseAddr("192.0.2.10")},
		AnswerCount: 1,
		Source:      connect.DnsLookupSourceResolver,
	}
}

func testingDnsLookupNames(window *DnsLookupWindow) []string {
	names := []string{}
	for _, lookup := range window.DnsLookups.getAll() {
		names = append(names, lookup.Name)
	}
	return names
}

// The window reads the block action window's settings, the defaults the
// owner named as the local traffic window's: 1024 lookups and five minutes. A
// lower count keeps the newest, oldest first, for the dns window and the block
// action window alike.
func TestDnsLookupWindowSharesTheBlockActionCountBound(t *testing.T) {
	settings := DefaultDeviceLocalSettings()
	if settings.BlockActionWindowMaxCount != 1024 || settings.BlockActionWindowDuration != 300*time.Second {
		t.Fatalf("block action window bounds = %d, %v; the dns window shares them", settings.BlockActionWindowMaxCount, settings.BlockActionWindowDuration)
	}

	device := newDnsLookupTestDevice()
	device.settings.BlockActionWindowMaxCount = 3
	now := time.Now()
	records := []*connect.DnsLookup{}
	for i := range 5 {
		records = append(records, testingDnsLookupRecord(fmt.Sprintf("name-%d.example", i), now.Add(time.Duration(i)*time.Millisecond)))
	}
	device.updateDnsLookups(records[:2])
	device.updateDnsLookups(records[2:])
	if names := testingDnsLookupNames(device.GetDnsLookups()); !slices.Equal(names, []string{"name-2.example", "name-3.example", "name-4.example"}) {
		t.Fatalf("window = %v, expected the newest three, oldest first", names)
	}
	if len(device.dnsLookups.entries) != 3 {
		t.Fatalf("ring slots = %d, expected the count bound", len(device.dnsLookups.entries))
	}

	// the same setting bounds the block action window
	device.updateBlockActions(blockRetentionInput(5, 1, now))
	if count := device.GetBlockActions().BlockActions.Len(); count != 3 {
		t.Fatalf("block action window = %d, expected the same bound", count)
	}

	// the full default count
	device = newDnsLookupTestDevice()
	records = records[:0]
	for i := range 1500 {
		records = append(records, testingDnsLookupRecord(fmt.Sprintf("bulk-%d.example", i), now))
	}
	device.updateDnsLookups(records)
	window := device.GetDnsLookups()
	if window.DnsLookups.Len() != 1024 || window.DnsLookups.Get(0).Name != "bulk-476.example" || window.DnsLookups.Get(1023).Name != "bulk-1499.example" {
		t.Fatalf("window = %d lookups from %s, expected the newest 1024", window.DnsLookups.Len(), window.DnsLookups.Get(0).Name)
	}
}

// A lookup stays exactly as long as a block action does: through the window's
// duration, gone past it, and the ring's slots are released once it empties,
// so an idle device holds none.
func TestDnsLookupWindowSharesTheBlockActionAgeBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device := newDnsLookupTestDevice()
		device.updateDnsLookups([]*connect.DnsLookup{testingDnsLookupRecord("old.example", time.Now())})
		time.Sleep(120 * time.Second)
		device.updateDnsLookups([]*connect.DnsLookup{testingDnsLookupRecord("new.example", time.Now())})

		// at the bound the old lookup is still inside the window
		time.Sleep(180 * time.Second)
		if names := testingDnsLookupNames(device.GetDnsLookups()); !slices.Equal(names, []string{"old.example", "new.example"}) {
			t.Fatalf("window at the bound = %v", names)
		}
		time.Sleep(time.Second)
		if names := testingDnsLookupNames(device.GetDnsLookups()); !slices.Equal(names, []string{"new.example"}) {
			t.Fatalf("window past the old lookup's bound = %v", names)
		}
		if device.dnsLookups.entries == nil {
			t.Fatal("the ring released its slots while a lookup was left")
		}

		time.Sleep(120 * time.Second)
		if names := testingDnsLookupNames(device.GetDnsLookups()); len(names) != 0 {
			t.Fatalf("window past every bound = %v", names)
		}
		if device.dnsLookups.entries != nil || device.dnsLookups.count != 0 {
			t.Fatalf("the empty ring keeps %d slots", len(device.dnsLookups.entries))
		}

		// the block action window ages out on the same clock
		device.updateBlockActions(blockRetentionInput(1, 1, time.Now()))
		time.Sleep(301 * time.Second)
		if count := device.GetBlockActions().BlockActions.Len(); count != 0 {
			t.Fatalf("block actions past the bound = %d", count)
		}
	})
}

// Each epoch's window goes to the listeners, oldest first; a late batch from a
// retired mux is shown until it ages out, even behind a newer lookup.
func TestDnsLookupWindowKeepsTimeOrderAndAgesALateBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device := newDnsLookupTestDevice()
		var windowsLock sync.Mutex
		windows := []*DnsLookupWindow{}
		device.AddDnsLookupWindowChangeListener(testingDnsLookupWindowListener(func(window *DnsLookupWindow) {
			windowsLock.Lock()
			defer windowsLock.Unlock()
			windows = append(windows, window)
		}))

		start := time.Now()
		device.updateDnsLookups([]*connect.DnsLookup{
			testingDnsLookupRecord("first.example", start),
			testingDnsLookupRecord("second.example", start.Add(time.Millisecond)),
		})
		time.Sleep(10 * time.Second)
		// a retired mux's last batch, older than the lookups already in
		late := start.Add(-200 * time.Second)
		device.updateDnsLookups([]*connect.DnsLookup{testingDnsLookupRecord("late.example", late)})

		windowsLock.Lock()
		if len(windows) != 2 ||
			!slices.Equal(testingDnsLookupNames(windows[0]), []string{"first.example", "second.example"}) ||
			!slices.Equal(testingDnsLookupNames(windows[1]), []string{"first.example", "second.example", "late.example"}) {
			t.Fatalf("listener windows = %d", len(windows))
		}
		windowsLock.Unlock()

		// the late lookup ages out first, though it sits behind newer ones
		time.Sleep(91 * time.Second)
		if names := testingDnsLookupNames(device.GetDnsLookups()); !slices.Equal(names, []string{"first.example", "second.example"}) {
			t.Fatalf("window after the late lookup aged out = %v", names)
		}
	})
}

type testingDnsLookupWindowListener func(window *DnsLookupWindow)

func (self testingDnsLookupWindowListener) DnsLookupWindowChanged(window *DnsLookupWindow) {
	self(window)
}

// Every key a lookup row or the list can show; the list is exactly what
// DescribeDnsLookup returns plus the list's own copy, and with
// URNETWORK_LOCALIZATIONS_KEYS_DIR naming a store's keys/ directory each has
// its file there.
var testingDnsLookupLocalizationKeys = []string{
	// results
	"dns_lookup_no_records",
	"dns_lookup_blocked",
	"dns_lookup_failed",
	"dns_lookup_truncated",
	// sources, beside the picker's and the presets' names
	"dns_lookup_source_failover",
	"dns_lookup_source_local",
	"fast_dns_on_connect",
	"dns_builtin_blocker_label",
	"bypass_vpn",
	"dns_provider_default",
	"dns_provider_custom",
	"dns_provider_regional",
	// the list's own copy, which the screens show beside the rows
	"dns_lookups_title",
	"dns_lookups_empty",
	"dns_lookups_note",
	"dns_lookup_cached",
	"dns_lookup_stale",
	"dns_lookup_latency",
}

// A window of lookups with their own ids, oldest first, all of them now.
func testingDnsLookupWindow(names ...string) *DnsLookupWindow {
	lookups := NewDnsLookupList()
	for _, name := range names {
		lookups.Add(&DnsLookup{DnsLookupId: NewId(), Name: name, Time: time.Now().UnixMilli()})
	}
	return &DnsLookupWindow{DnsLookups: lookups}
}

func testingDnsLookupListNames(lookups *DnsLookupList) []string {
	return testingDnsLookupNames(&DnsLookupWindow{DnsLookups: lookups})
}

type testingDnsLookupsListener struct {
	changed chan struct{}
}

func (self testingDnsLookupsListener) DnsLookupsChanged() {
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

// The remote device mirrors the window over the device rpc: a listener gets
// each window the device pushes, field for field, and the getter reads
// through.
func TestDeviceRemoteMirrorsTheDnsLookupWindow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deviceLocal, deviceRemote := testing_newSyncedDeviceLocalRemote(t, ctx)

	windows := make(chan *DnsLookupWindow, 16)
	sub := deviceRemote.AddDnsLookupWindowChangeListener(testingDnsLookupWindowListener(func(window *DnsLookupWindow) {
		windows <- window
	}))
	defer sub.Close()

	record := testingDnsLookupRecord("mirror.example", time.Now())
	record.Server = "192.0.2.53"
	record.Latency = 42 * time.Millisecond
	blocked := &connect.DnsLookup{Time: time.Now(), Name: "blocked.example", Type: dnsmessage.TypeAAAA, Answered: true, Addrs: []netip.Addr{netip.IPv6Unspecified()}, AnswerCount: 1, Source: connect.DnsLookupSourceBlocker, Blocked: true}

	// the listener attaches over the rpc asynchronously: probe until a window
	// arrives
	deadline := time.After(10 * time.Second)
	for attached := false; !attached; {
		deviceLocal.updateDnsLookups([]*connect.DnsLookup{testingDnsLookupRecord("probe.example", time.Now())})
		select {
		case <-windows:
			attached = true
		case <-deadline:
			t.Fatal("the remote listener never got a window")
		case <-time.After(200 * time.Millisecond):
		}
	}

	// then one push, and the window that carries it, past any earlier ones
	deviceLocal.updateDnsLookups([]*connect.DnsLookup{record, blocked})
	local := deviceLocal.GetDnsLookups().DnsLookups.getAll()
	for {
		select {
		case window := <-windows:
			mirrored := window.DnsLookups.getAll()
			if len(mirrored) != len(local) {
				continue
			}
			for i := range local {
				a, b := local[i], mirrored[i]
				if a.DnsLookupId.String() != b.DnsLookupId.String() || a.Time != b.Time || a.Name != b.Name || a.Type != b.Type ||
					a.Result != b.Result || a.Rcode != b.Rcode || !slices.Equal(a.Addrs.getAll(), b.Addrs.getAll()) ||
					a.AnswerCount != b.AnswerCount || a.Source != b.Source || a.PresetId != b.PresetId || a.Server != b.Server ||
					a.Cached != b.Cached || a.Stale != b.Stale || a.Blocked != b.Blocked || a.BlockedByPreset != b.BlockedByPreset ||
					a.LatencyMillis != b.LatencyMillis {
					t.Fatalf("lookup %d mirrored as %+v, the device has %+v", i, b, a)
				}
			}
			if names := testingDnsLookupNames(window); names[len(names)-2] != "mirror.example" || names[len(names)-1] != "blocked.example" {
				t.Fatalf("mirrored window = %v", names)
			}
			if read := deviceRemote.GetDnsLookups(); read.DnsLookups.Len() != len(local) {
				t.Fatalf("the remote getter read %d lookups, the device has %d", read.DnsLookups.Len(), len(local))
			}
			return
		case <-deadline:
			t.Fatal("the remote listener never got the device's window")
		}
	}
}

// A real device takes the lookups of its live mux: a query sent through the
// packet path reaches the window, the window survives a mux rebuild and takes
// the new mux's lookups, and it keeps its lookups after the destination is
// removed. The locally served resolver.arpa zone answers, so no network is
// needed.
func TestDeviceLocalDnsLookupWindowRecordsThePacketPath(t *testing.T) {
	device := testingDnsOwnerDevice(t)
	settings := testingDnsOwnerSettings()
	settings.Dns.LookupEpoch = 10 * time.Millisecond
	device.SetUpgradeMuxSettings(settings)
	device.SetConnectLocation(testingStoredLocation("dns-lookup-window"))
	if !device.GetTunnelDnsInterceptorActive() {
		t.Fatal("no live dns interceptor")
	}

	send := func(id uint16) {
		t.Helper()
		addresses := device.TunnelDnsAddressesIpv4()
		if addresses == nil || addresses.Len() == 0 {
			t.Fatal("live mux has no advertised dns address")
		}
		server := net.ParseIP(addresses.Get(0)).To4()
		ip := &layers.IPv4{Version: 4, TTL: 64, SrcIP: net.IPv4(10, 0, 0, 20), DstIP: server, Protocol: layers.IPProtocolUDP}
		udp := &layers.UDP{SrcPort: layers.UDPPort(43000 + id), DstPort: 53}
		if err := udp.SetNetworkLayerForChecksum(ip); err != nil {
			t.Fatal(err)
		}
		dns := &layers.DNS{ID: id, RD: true, Questions: []layers.DNSQuestion{{Name: []byte("_dns.resolver.arpa"), Type: layers.DNSTypeA, Class: layers.DNSClassIN}}}
		buffer := gopacket.NewSerializeBuffer()
		if err := gopacket.SerializeLayers(buffer, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, ip, udp, dns); err != nil {
			t.Fatal(err)
		}
		packet := buffer.Bytes()
		if !device.SendPacket(packet, int32(len(packet))) {
			t.Fatal("the live mux did not claim the dns packet")
		}
	}
	await := func(count int) []*DnsLookup {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if lookups := device.GetDnsLookups().DnsLookups.getAll(); count <= len(lookups) {
				return lookups
			}
			select {
			case <-time.After(20 * time.Millisecond):
			}
		}
		t.Fatalf("the window never reached %d lookups", count)
		return nil
	}

	send(1)
	lookup := await(1)[0]
	if lookup.Name != "_dns.resolver.arpa" || lookup.Type != "A" || lookup.Result != DnsLookupResultNoRecords ||
		lookup.Rcode != "NOERROR" || lookup.Source != DnsLookupSourceLocal || lookup.Blocked {
		t.Fatalf("lookup = %+v", lookup)
	}

	device.Reconnect(testingStoredLocation("dns-lookup-window"))
	send(2)
	if lookups := await(2); len(lookups) != 2 || lookups[1].Time < lookups[0].Time {
		t.Fatalf("after the rebuild the window has %d lookups", len(lookups))
	}

	device.RemoveDestination()
	if lookups := device.GetDnsLookups().DnsLookups.getAll(); len(lookups) != 2 {
		t.Fatalf("removing the destination dropped the window to %d", len(lookups))
	}
	device.stateLock.Lock()
	sub := device.dnsLookupSub
	device.stateLock.Unlock()
	if sub != nil {
		t.Fatal("the device kept a lookup callback with no mux")
	}
}
