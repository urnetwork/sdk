package sdk

// What the device's traffic windows hold while no screen shows them
// (device_local_traffic_window_memory.go), that a screen that opens still gets
// the whole window at once, and that the device counts them.

import (
	"fmt"
	"net/netip"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/urnetwork/connect/v2026"
)

// Fills every exported field of a struct with a value that is not its zero,
// each call with others, through the pointers and string lists it holds.
func testingTrafficWindowFill(t *testing.T, value reflect.Value, seed *int) {
	t.Helper()
	for i := range value.NumField() {
		field := value.Field(i)
		name := value.Type().Field(i).Name
		*seed += 1
		switch fieldValue := field.Addr().Interface().(type) {
		case **Id:
			*fieldValue = NewId()
		case **StringList:
			*fieldValue = NewStringList()
			(*fieldValue).Add(netip.AddrFrom4([4]byte{198, 51, 100, byte(*seed)}).String())
			(*fieldValue).Add("2001:db8::1")
			(*fieldValue).Add("::ffff:192.0.2.1")
			(*fieldValue).Add(fmt.Sprintf("n%d.example", *seed))
			(*fieldValue).Add("")
		default:
			switch field.Kind() {
			case reflect.Bool:
				field.SetBool(true)
			case reflect.Int, reflect.Int64:
				field.SetInt(int64(-*seed) << (7 * (*seed % 8)))
			case reflect.String:
				field.SetString(fmt.Sprintf("%s-%d", name, *seed))
			case reflect.Pointer:
				field.Set(reflect.New(field.Type().Elem()))
				testingTrafficWindowFill(t, field.Elem(), seed)
			default:
				t.Fatalf("%s is a %s, which the packed form does not know", name, field.Type())
			}
		}
	}
}

// A packed entry unpacks to one equal in every field, also with each field at
// its zero and each bool on its own. A field added to BlockAction, DnsLookup or
// what they hold fails here until it is packed.
func TestTrafficWindowEntriesUnpackAsTheyWerePacked(t *testing.T) {
	equal := func(what string, got any, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s unpacked as %+v, want %+v", what, got, want)
		}
	}
	seed := 0
	for range 8 {
		blockAction := &BlockAction{}
		testingTrafficWindowFill(t, reflect.ValueOf(blockAction).Elem(), &seed)
		equal("a block action", unpackBlockAction(packBlockAction(blockAction)), blockAction)
		lookup := &DnsLookup{}
		testingTrafficWindowFill(t, reflect.ValueOf(lookup).Elem(), &seed)
		equal("a dns lookup", unpackDnsLookup(packDnsLookup(lookup)), lookup)
	}
	equal("a zero block action", unpackBlockAction(packBlockAction(&BlockAction{})), &BlockAction{})
	equal("a zero dns lookup", unpackDnsLookup(packDnsLookup(&DnsLookup{})), &DnsLookup{})
	setEach := func(newValue func() any, check func(value any, what string)) {
		for i := range reflect.ValueOf(newValue()).Elem().NumField() {
			value := newValue()
			if field := reflect.ValueOf(value).Elem().Field(i); field.Kind() == reflect.Bool {
				field.SetBool(true)
				check(value, reflect.TypeOf(value).Elem().Field(i).Name)
			}
		}
	}
	setEach(func() any { return &BlockAction{} }, func(value any, what string) {
		equal(what, unpackBlockAction(packBlockAction(value.(*BlockAction))), value)
	})
	setEach(func() any { return &DnsLookup{} }, func(value any, what string) {
		equal(what, unpackDnsLookup(packDnsLookup(value.(*DnsLookup))), value)
	})
	for _, routeOverride := range []*RouteOverride{{}, {Local: true}, {Pin: true}} {
		blockAction := &BlockAction{BlockOverride: &BlockOverride{}, RouteOverride: routeOverride}
		equal("overrides", unpackBlockAction(packBlockAction(blockAction)), blockAction)
	}
}

// A device with windows of 256 entries, and an epoch of count entries of each
// window: ipCount addresses and hostCount names an action, half as many
// addresses a lookup.
func newTestingTrafficWindowDevice(ipCount int, hostCount int) (*DeviceLocal, func(count int)) {
	device := scratchDeviceNewWindowsDevice()
	device.settings.BlockActionWindowDuration = time.Hour
	ips := []netip.Addr{}
	for i := range ipCount {
		ips = append(ips, netip.AddrFrom4([4]byte{198, 51, 100, byte(100 + i)}))
	}
	index := 0
	return device, func(count int) {
		blockActions := []*connect.BlockAction{}
		lookups := []*connect.DnsLookup{}
		for range count {
			index += 1
			hosts := []string{}
			for i := range hostCount {
				hosts = append(hosts, fmt.Sprintf("n%02d-%05d.cluster.example", i, index))
			}
			blockActions = append(blockActions, &connect.BlockAction{Time: time.Now(), Ips: ips, Hosts: hosts, PacketCount: 1, ByteCount: 1500})
			lookups = append(lookups, &connect.DnsLookup{
				Time: time.Now(), Name: fmt.Sprintf("l%08d.window.example", index), Answered: true,
				Addrs: ips[:(ipCount+1)/2], AnswerCount: (ipCount + 1) / 2, Source: connect.DnsLookupSourceResolver,
			})
		}
		device.updateBlockActions(blockActions)
		device.updateDnsLookups(lookups)
	}
}

// Both windows full with no screen open hold at most 160 bytes an entry beside
// the addresses and names it lists, in heap measured after a collection: for
// the traffic of an ordinary phone (2 addresses and a name an action) and at
// the iOS caps (16 and 16). An entry's 160 bytes are its slot in the window (32
// bytes an action, in an array up to twice the window, and 48 a lookup), its
// id and time, its few numbers and the lookup's names of its type, result,
// code and source, and the heap's rounding of its packed string up to its size
// class. They held each entry as the objects a screen gets, 0.2 and 0.5 MiB.
// What the windows hold is the heap their drop frees, the median of three
// fills, and what the device counts for them is that, within a tenth, also
// while a screen listens and they hold those objects.
func TestDeviceLocalUnwatchedTrafficWindowsAreHeldPacked(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	for _, c := range []struct {
		ipCount   int
		hostCount int
		watched   bool
	}{
		{ipCount: 2, hostCount: 1},
		{ipCount: 16, hostCount: 16},
		{ipCount: 2, hostCount: 1, watched: true},
		{ipCount: 16, hostCount: 16, watched: true},
	} {
		limit := 0
		heldByteCounts := []int64{}
		countedByteCount := int64(0)
		for range 3 {
			device, epoch := newTestingTrafficWindowDevice(c.ipCount, c.hostCount)
			if c.watched {
				// a screen that keeps no window of its own
				device.AddBlockActionWindowChangeListener(testingTrafficWindowScreen{})
				device.AddDnsLookupWindowChangeListener(testingTrafficWindowScreen{})
			}
			limit = device.settings.BlockActionWindowMaxCount
			// past full, so each window has dropped entries
			for range 2 * limit / 8 {
				epoch(8)
			}
			if len(device.blockActions) != limit || device.dnsLookups.count != limit {
				t.Fatalf("the windows hold %d actions and %d lookups, want %d", len(device.blockActions), device.dnsLookups.count, limit)
			}
			full := scratchDeviceSettledRuntime()
			countedByteCount = device.trafficWindowByteCount.Load()
			blockByteCount := heapObjectByteCount(cap(device.blockActions) * int(unsafe.Sizeof(blockActionEntry{})))
			for i := range device.blockActions {
				blockByteCount += device.blockActions[i].byteCount()
			}
			func() {
				device.stateLock.Lock()
				defer device.stateLock.Unlock()
				device.blockActions = nil
			}()
			withoutBlockActions := scratchDeviceSettledRuntime()
			func() {
				device.stateLock.Lock()
				defer device.stateLock.Unlock()
				device.dnsLookups.clear()
			}()
			dropped := scratchDeviceSettledRuntime()
			heldByteCounts = append(heldByteCounts, int64(full.heapLiveByteCount)-int64(dropped.heapLiveByteCount))
			t.Logf("%d addresses and %d names an action, watched %t: the actions free %d bytes, counted %d; the lookups free %d, counted %d",
				c.ipCount, c.hostCount, c.watched,
				int64(full.heapLiveByteCount)-int64(withoutBlockActions.heapLiveByteCount), blockByteCount,
				int64(withoutBlockActions.heapLiveByteCount)-int64(dropped.heapLiveByteCount), countedByteCount-blockByteCount)
			runtime.KeepAlive(device)
		}
		slices.Sort(heldByteCounts)
		heldByteCount := heldByteCounts[1]
		// 4 bytes an address and a name's own, each behind its length
		nameByteCount := len("n00-00001.cluster.example")
		lookupNameByteCount := len("l00000001.window.example")
		listedByteCount := c.ipCount*5 + c.hostCount*(nameByteCount+1) + (c.ipCount+1)/2*5 + lookupNameByteCount + 1
		bound := int64(limit * (2*160 + listedByteCount))
		t.Logf("%d addresses and %d names an action, watched %t: %d entries hold %s, counted as %s, bound %s",
			c.ipCount, c.hostCount, c.watched, 2*limit, scratchDeviceKib(float64(heldByteCount)), scratchDeviceKib(float64(countedByteCount)), scratchDeviceKib(float64(bound)))
		if !c.watched && bound < heldByteCount {
			t.Errorf("%d addresses and %d names an action: the unwatched windows hold %d bytes, over %d", c.ipCount, c.hostCount, heldByteCount, bound)
		}
		if countedByteCount < heldByteCount*9/10 || heldByteCount*11/10 < countedByteCount {
			t.Errorf("%d addresses and %d names an action, watched %t: the windows hold %d bytes and are counted as %d", c.ipCount, c.hostCount, c.watched, heldByteCount, countedByteCount)
		}
	}
}

// A screen that keeps nothing it is told.
type testingTrafficWindowScreen struct{}

func (self testingTrafficWindowScreen) BlockActionWindowChanged(*BlockActionWindow) {}

func (self testingTrafficWindowScreen) DnsLookupWindowChanged(*DnsLookupWindow) {}

// A screen that opens on windows that filled while none was open gets all of
// both at once, from the getters and at the next epoch, the same entries with
// the same ids in the same order. While it is open an entry is the same object
// from one window to the next, so an epoch makes only its own; once it closes
// the entries are packed again and a screen that opens later gets them.
func TestDeviceLocalTrafficWindowsAreWholeWhenAScreenOpens(t *testing.T) {
	device, epoch := newTestingTrafficWindowDevice(3, 2)
	limit := device.settings.BlockActionWindowMaxCount
	for range limit/8 + 1 {
		epoch(8)
	}
	packedByteCount := device.trafficWindowByteCount.Load()
	unwatched := device.GetBlockActions().BlockActions
	unwatchedLookups := device.GetDnsLookups().DnsLookups
	if unwatched.Len() != limit || unwatchedLookups.Len() != limit {
		t.Fatalf("a screen that opens gets %d actions and %d lookups, want %d of each", unwatched.Len(), unwatchedLookups.Len(), limit)
	}
	if byteCount := device.trafficWindowByteCount.Load(); byteCount != packedByteCount {
		t.Errorf("a getter moved what the windows hold from %d to %d bytes", packedByteCount, byteCount)
	}
	first := unwatched.Get(0)
	if first.BlockActionId == nil || first.Ips.Len() != 3 || first.Ips.Get(0) != "198.51.100.100" || first.Hosts.Get(1) != "n01-00009.cluster.example" {
		t.Fatalf("the oldest action is %+v", first)
	}

	blockActions := &testingBlockActionWindowRebuildListener{}
	sub := device.AddBlockActionWindowChangeListener(blockActions)
	lookups := &testingDnsLookupWindowRpcListener{}
	lookupSub := device.AddDnsLookupWindowChangeListener(lookups)
	epoch(1)
	heard := blockActions.window.BlockActions
	heardLookups, _ := lookups.heard()
	if heard.Len() != limit || len(heardLookups.DnsLookups) != limit {
		t.Fatalf("the open screen heard %d actions and %d lookups, want %d of each", heard.Len(), len(heardLookups.DnsLookups), limit)
	}
	for i := range limit - 1 {
		// the epoch dropped the oldest
		if !reflect.DeepEqual(heard.Get(i), unwatched.Get(i+1)) {
			t.Fatalf("action %d is %+v, want %+v", i, heard.Get(i), unwatched.Get(i+1))
		}
		if heardLookups.DnsLookups[i].DnsLookupId != unwatchedLookups.Get(i+1).DnsLookupId.toConnectId() {
			t.Fatalf("lookup %d is not the one the getter answered", i)
		}
	}
	epoch(1)
	if blockActions.window.BlockActions.Get(0) != heard.Get(1) {
		t.Error("an open screen's window makes its earlier actions again")
	}
	watchedByteCount := device.trafficWindowByteCount.Load()

	last := blockActions.window.BlockActions
	sub.Close()
	lookupSub.Close()
	if byteCount := device.trafficWindowByteCount.Load(); watchedByteCount <= byteCount || packedByteCount*11/10 < byteCount {
		t.Errorf("the windows hold %d bytes after the screen closed, %d while it was open and %d before", byteCount, watchedByteCount, packedByteCount)
	}
	if again := device.GetBlockActions().BlockActions; !reflect.DeepEqual(again.values, last.values) {
		t.Error("a screen that opens again gets another window")
	}
}

// What the windows hold is in MemoryUsed and in its total.
func TestDeviceLocalMemoryUsedCountsTheTrafficWindows(t *testing.T) {
	device := scratchDeviceNewIosDevice(t, scratchDeviceNewSpace(t), scratchDeviceKeyMaterial(t), nil)
	if usage := device.MemoryUsed(); usage.TrafficWindowByteCount != 0 {
		t.Fatalf("empty windows are counted as %d bytes", usage.TrafficWindowByteCount)
	}
	device.updateBlockActions([]*connect.BlockAction{{Time: time.Now(), Hosts: []string{"a.cluster.example"}}})
	device.updateDnsLookups([]*connect.DnsLookup{{Time: time.Now(), Name: "b.window.example"}})
	usage := device.MemoryUsed()
	if usage.TrafficWindowByteCount <= 0 || usage.TrafficWindowByteCount != device.trafficWindowByteCount.Load() {
		t.Fatalf("the windows are counted as %d bytes, want %d", usage.TrafficWindowByteCount, device.trafficWindowByteCount.Load())
	}
	// the root, dial and flow ledgers each hold what they admit and what small
	// work counts in them, as MemoryUsed sums them
	others := usage.DnsByteCount + usage.BlockerByteCount + usage.RpcQueueUsedByteCount + usage.MemorySamplerByteCount + usage.poolRetainedByteCount() + usage.ExtenderDirectoryByteCount +
		usage.TransferRootUsedByteCount + usage.TransferRootCountedByteCount +
		usage.DialLedgerUsedByteCount + usage.DialLedgerCountedByteCount +
		int64(device.transferMemory.flowBudget().UsedByteCount()) + usage.FlowLedgerCountedByteCount +
		usage.PlatformTransportUsedByteCount
	if usage.TotalByteCount != others+usage.TrafficWindowByteCount {
		t.Errorf("the total %d is not the others' %d and the windows' %d", usage.TotalByteCount, others, usage.TrafficWindowByteCount)
	}
}
