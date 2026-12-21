//go:build !ios && !ios_extension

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
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"golang.org/x/net/dns/dnsmessage"

	"github.com/urnetwork/connect"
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

// The mux's record becomes the lookup a screen shows: its result, its source
// and the selection that answered, and whether a preset's filter blocked it.
func TestDnsLookupFromTheMuxRecord(t *testing.T) {
	presetId := ""
	for _, pick := range GetDnsPicks("").getAll() {
		if pick.Preset != nil && pick.Preset.Filtering && !pick.Preset.PersonalIdRequired {
			presetId = pick.PresetId
			break
		}
	}
	if presetId == "" {
		t.Fatal("the catalog has no one-tap filtering preset")
	}
	now := time.Now()
	sink := netip.IPv4Unspecified()
	cases := []struct {
		label           string
		record          connect.DnsLookup
		presetId        string
		result          string
		rcode           string
		addrs           []string
		lookupPresetId  string
		blockedByPreset bool
	}{
		{
			label:          "answered by the selected preset",
			record:         connect.DnsLookup{Answered: true, Addrs: []netip.Addr{netip.MustParseAddr("192.0.2.20"), netip.MustParseAddr("2001:db8::20")}, AnswerCount: 2, Source: connect.DnsLookupSourceResolver},
			presetId:       presetId,
			result:         DnsLookupResultAnswered,
			rcode:          "NOERROR",
			addrs:          []string{"192.0.2.20", "2001:db8::20"},
			lookupPresetId: presetId,
		},
		{
			label:           "blocked by the selected preset",
			record:          connect.DnsLookup{Answered: true, Addrs: []netip.Addr{sink}, AnswerCount: 1, Source: connect.DnsLookupSourceResolver, Blocked: true},
			presetId:        presetId,
			result:          DnsLookupResultBlocked,
			rcode:           "NOERROR",
			addrs:           []string{"0.0.0.0"},
			lookupPresetId:  presetId,
			blockedByPreset: true,
		},
		{
			label:          "blocked by the user's own servers",
			record:         connect.DnsLookup{Answered: true, Source: connect.DnsLookupSourceResolver, Blocked: true},
			presetId:       "",
			result:         DnsLookupResultBlocked,
			rcode:          "NOERROR",
			addrs:          []string{},
			lookupPresetId: "",
		},
		{
			label:    "blocked by URnetwork's ad blocker",
			record:   connect.DnsLookup{Answered: true, Addrs: []netip.Addr{sink}, AnswerCount: 1, Source: connect.DnsLookupSourceBlocker, Blocked: true},
			presetId: presetId,
			result:   DnsLookupResultBlocked,
			rcode:    "NOERROR",
			addrs:    []string{"0.0.0.0"},
		},
		{
			label:          "no records",
			record:         connect.DnsLookup{Answered: true, Source: connect.DnsLookupSourceResolver},
			presetId:       DnsPresetIdDefault,
			result:         DnsLookupResultNoRecords,
			rcode:          "NOERROR",
			addrs:          []string{},
			lookupPresetId: DnsPresetIdDefault,
		},
		{
			label:          "a forwarded NXDOMAIN",
			record:         connect.DnsLookup{Answered: true, Rcode: dnsmessage.RCodeNameError, Source: connect.DnsLookupSourceResolver},
			presetId:       DnsPresetIdDefault,
			result:         DnsLookupResultNoRecords,
			rcode:          "NXDOMAIN",
			addrs:          []string{},
			lookupPresetId: DnsPresetIdDefault,
		},
		{
			label:    "a failure code no resolver answered",
			record:   connect.DnsLookup{Answered: true, Rcode: dnsmessage.RCodeServerFailure},
			presetId: presetId,
			result:   DnsLookupResultFailed,
			rcode:    "SERVFAIL",
			addrs:    []string{},
		},
		{
			label:    "given up with no response",
			record:   connect.DnsLookup{},
			presetId: presetId,
			result:   DnsLookupResultFailed,
			rcode:    "",
			addrs:    []string{},
		},
		{
			label:    "truncated for UDP",
			record:   connect.DnsLookup{Answered: true, Truncated: true, Source: connect.DnsLookupSourceFailover},
			presetId: presetId,
			result:   DnsLookupResultTruncated,
			rcode:    "NOERROR",
			addrs:    []string{},
		},
	}
	for _, c := range cases {
		record := c.record
		record.Time = now
		record.Name = "case.example"
		record.Type = dnsmessage.TypeA
		record.Latency = 1500 * time.Microsecond
		lookup := newDnsLookup(&record, c.presetId, 0)
		if lookup.Result != c.result || lookup.Rcode != c.rcode || !slices.Equal(lookup.Addrs.getAll(), c.addrs) {
			t.Errorf("%s: result %q rcode %q addrs %v, expected %q %q %v", c.label, lookup.Result, lookup.Rcode, lookup.Addrs.getAll(), c.result, c.rcode, c.addrs)
		}
		if lookup.PresetId != c.lookupPresetId || lookup.BlockedByPreset != c.blockedByPreset {
			t.Errorf("%s: preset %q blocked by preset %t, expected %q %t", c.label, lookup.PresetId, lookup.BlockedByPreset, c.lookupPresetId, c.blockedByPreset)
		}
		if lookup.Name != "case.example" || lookup.Type != "A" || lookup.Time != now.UnixMilli() || lookup.LatencyMillis != 1 || lookup.DnsLookupId == nil {
			t.Errorf("%s: name %q type %q time %d latency %d id %v", c.label, lookup.Name, lookup.Type, lookup.Time, lookup.LatencyMillis, lookup.DnsLookupId)
		}
	}
}

// A row's result and source keys.
func TestDescribeDnsLookupNamesTheResultAndTheSource(t *testing.T) {
	preset := (*DnsPreset)(nil)
	for _, pick := range GetDnsPicks("").getAll() {
		if pick.Preset != nil {
			preset = pick.Preset
			break
		}
	}
	if preset == nil {
		t.Fatal("the catalog offers no preset")
	}
	cases := []struct {
		lookup       DnsLookup
		resultKey    string
		sourceKey    string
		nameProvider string
		countryCode  string
	}{
		{lookup: DnsLookup{Result: DnsLookupResultAnswered, Source: DnsLookupSourceResolver, PresetId: preset.PresetId}, sourceKey: preset.NameKey, nameProvider: preset.NameProvider},
		{lookup: DnsLookup{Result: DnsLookupResultBlocked, Source: DnsLookupSourceResolver, PresetId: preset.PresetId, Blocked: true, BlockedByPreset: true}, resultKey: "dns_lookup_blocked", sourceKey: preset.NameKey, nameProvider: preset.NameProvider},
		{lookup: DnsLookup{Result: DnsLookupResultNoRecords, Source: DnsLookupSourceResolver, PresetId: DnsPresetIdDefault}, resultKey: "dns_lookup_no_records", sourceKey: "dns_provider_default"},
		{lookup: DnsLookup{Result: DnsLookupResultAnswered, Source: DnsLookupSourceResolver, PresetId: ""}, sourceKey: "dns_provider_custom"},
		{lookup: DnsLookup{Result: DnsLookupResultAnswered, Source: DnsLookupSourceResolver, PresetId: DnsPresetIdRegionalPrefix + "cn"}, sourceKey: "dns_provider_regional", countryCode: "cn"},
		{lookup: DnsLookup{Result: DnsLookupResultAnswered, Source: DnsLookupSourceResolver, PresetId: "no-such-preset"}, sourceKey: "dns_provider_default"},
		{lookup: DnsLookup{Result: DnsLookupResultTruncated, Source: DnsLookupSourceFailover}, resultKey: "dns_lookup_truncated", sourceKey: "dns_lookup_source_failover"},
		{lookup: DnsLookup{Result: DnsLookupResultAnswered, Source: DnsLookupSourceFallback}, sourceKey: "fast_dns_on_connect"},
		{lookup: DnsLookup{Result: DnsLookupResultBlocked, Source: DnsLookupSourceBlocker, Blocked: true}, resultKey: "dns_lookup_blocked", sourceKey: "dns_builtin_blocker_label"},
		{lookup: DnsLookup{Result: DnsLookupResultNoRecords, Source: DnsLookupSourceLocal}, resultKey: "dns_lookup_no_records", sourceKey: "dns_lookup_source_local"},
		{lookup: DnsLookup{Result: DnsLookupResultFailed}, resultKey: "dns_lookup_failed"},
	}
	for i, c := range cases {
		summary := DescribeDnsLookup(&c.lookup)
		if summary.ResultKey != c.resultKey || summary.SourceKey != c.sourceKey || summary.SourceNameProvider != c.nameProvider || summary.SourceCountryCode != c.countryCode {
			t.Errorf("case %d: %+v, expected %q %q %q %q", i, summary, c.resultKey, c.sourceKey, c.nameProvider, c.countryCode)
		}
	}
	if summary := DescribeDnsLookup(nil); summary == nil || summary.ResultKey != "" || summary.SourceKey != "" {
		t.Fatalf("nil lookup summary = %+v", summary)
	}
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

func TestDnsLookupLocalizationKeysExistInTheStore(t *testing.T) {
	returned := map[string]bool{}
	for _, result := range []string{DnsLookupResultAnswered, DnsLookupResultNoRecords, DnsLookupResultBlocked, DnsLookupResultFailed, DnsLookupResultTruncated} {
		for _, source := range []string{"", DnsLookupSourceResolver, DnsLookupSourceFailover, DnsLookupSourceFallback, DnsLookupSourceBlocker, DnsLookupSourceLocal, DnsLookupSourceNative} {
			for _, presetId := range []string{"", DnsPresetIdDefault, DnsPresetIdRegionalPrefix + "cn"} {
				summary := DescribeDnsLookup(&DnsLookup{Result: result, Source: source, PresetId: presetId})
				for _, key := range []string{summary.ResultKey, summary.SourceKey} {
					if key != "" {
						returned[key] = true
					}
				}
			}
		}
	}
	for key := range returned {
		if !slices.Contains(testingDnsLookupLocalizationKeys, key) {
			t.Errorf("DescribeDnsLookup returns %q, which is not in the checked list", key)
		}
	}
	keysDir := os.Getenv("URNETWORK_LOCALIZATIONS_KEYS_DIR")
	if keysDir == "" {
		t.Skip("URNETWORK_LOCALIZATIONS_KEYS_DIR is not set; the checked list stands in for the store")
	}
	for _, key := range testingDnsLookupLocalizationKeys {
		if _, err := os.Stat(filepath.Join(keysDir, key+".yaml")); err != nil {
			t.Errorf("the store has no key %q", key)
		}
	}
}

// The view controller keeps the block action view controller's window: the
// same duration and count by default, the newest kept, older than the
// duration evicted.
func TestDnsLookupViewControllerKeepsTheBlockActionWindow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	device := newDnsLookupTestDevice()
	vc := newDnsLookupViewController(ctx, device)
	defer vc.Close()

	// the block action view controller's own defaults, not copies of them
	if vc.GetWindowDurationSeconds() != int(defaultBlockActionWindowDuration/time.Second) || vc.GetMaxDnsLookups() != defaultMaxBlockActions {
		t.Fatalf("dns lookup window %ds/%d, block action window %v/%d", vc.GetWindowDurationSeconds(), vc.GetMaxDnsLookups(), defaultBlockActionWindowDuration, defaultMaxBlockActions)
	}
	if vc.GetWindowDurationSeconds() != 300 || vc.GetMaxDnsLookups() != 200 {
		t.Fatalf("window = %ds/%d, expected 300s/200", vc.GetWindowDurationSeconds(), vc.GetMaxDnsLookups())
	}

	now := time.Now()
	lookups := NewDnsLookupList()
	// one older than the window, then 250 inside it
	lookups.Add(&DnsLookup{Name: "expired.example", Time: now.Add(-301 * time.Second).UnixMilli()})
	for i := range 250 {
		lookups.Add(&DnsLookup{Name: fmt.Sprintf("name-%d.example", i), Time: now.UnixMilli()})
	}
	vc.DnsLookupWindowChanged(&DnsLookupWindow{DnsLookups: lookups})
	shown := vc.GetDnsLookups()
	if shown.Len() != 200 || shown.Get(0).Name != "name-50.example" || shown.Get(199).Name != "name-249.example" {
		t.Fatalf("shown = %d from %s, expected the newest 200, oldest first", shown.Len(), shown.Get(0).Name)
	}

	vc.SetMaxDnsLookups(0)
	if shown := vc.GetDnsLookups(); shown.Len() != 200 {
		t.Fatalf("without the count cap %d shown; the device window had passed 200", shown.Len())
	}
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

// Away from its top the list holds still under the reader: it keeps the
// lookups it had, in their order, and counts the newer ones as pending. Back
// at the top it shows them all, and leaving again holds at the new newest.
func TestDnsLookupViewControllerHoldsStillAwayFromItsTop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newDnsLookupViewController(ctx, newDnsLookupTestDevice())
	defer vc.Close()

	window := testingDnsLookupWindow("a", "b")
	add := func(names ...string) {
		window = &DnsLookupWindow{DnsLookups: &DnsLookupList{exportedList[*DnsLookup]{
			values: append(slices.Clone(window.DnsLookups.values), testingDnsLookupWindow(names...).DnsLookups.values...),
		}}}
		vc.DnsLookupWindowChanged(window)
	}
	requireShown := func(pending int, names ...string) {
		t.Helper()
		if shown := testingDnsLookupListNames(vc.GetDnsLookups()); !slices.Equal(shown, names) {
			t.Fatalf("shown = %v, expected %v", shown, names)
		}
		if vc.PendingCount() != pending {
			t.Fatalf("pending = %d, expected %d", vc.PendingCount(), pending)
		}
	}

	vc.DnsLookupWindowChanged(window)
	requireShown(0, "a", "b")
	// at the top a new lookup shows at once
	add("c")
	requireShown(0, "a", "b", "c")

	vc.SetAtTop(false)
	requireShown(0, "a", "b", "c")
	add("d")
	requireShown(1, "a", "b", "c")
	add("e", "f")
	requireShown(3, "a", "b", "c")
	// the same report again changes nothing
	vc.SetAtTop(false)
	requireShown(3, "a", "b", "c")

	vc.SetAtTop(true)
	requireShown(0, "a", "b", "c", "d", "e", "f")
	add("g")
	requireShown(0, "a", "b", "c", "d", "e", "f", "g")

	vc.SetAtTop(false)
	add("h")
	requireShown(1, "a", "b", "c", "d", "e", "f", "g")
}

// A list that held still keeps aging. Once every lookup it showed has aged
// out it shows what came since, rather than stay empty behind the pill, and
// holds there.
func TestDnsLookupViewControllerHeldListAgesOut(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newDnsLookupViewController(ctx, newDnsLookupTestDevice())
	defer vc.Close()

	now := time.Now()
	lookups := NewDnsLookupList()
	lookups.Add(&DnsLookup{DnsLookupId: NewId(), Name: "a", Time: now.Add(-200 * time.Second).UnixMilli()})
	lookups.Add(&DnsLookup{DnsLookupId: NewId(), Name: "b", Time: now.Add(-100 * time.Second).UnixMilli()})
	vc.DnsLookupWindowChanged(&DnsLookupWindow{DnsLookups: lookups})
	vc.SetAtTop(false)
	lookups = &DnsLookupList{exportedList[*DnsLookup]{values: append(slices.Clone(lookups.values),
		&DnsLookup{DnsLookupId: NewId(), Name: "c", Time: now.UnixMilli()})}}
	vc.DnsLookupWindowChanged(&DnsLookupWindow{DnsLookups: lookups})

	// a minute and a half later, as far as the window knows
	vc.SetWindowDurationSeconds(150)
	if shown := testingDnsLookupListNames(vc.GetDnsLookups()); !slices.Equal(shown, []string{"b"}) || vc.PendingCount() != 1 {
		t.Fatalf("shown = %v pending %d, expected [b] pending 1", shown, vc.PendingCount())
	}
	vc.SetWindowDurationSeconds(50)
	if shown := testingDnsLookupListNames(vc.GetDnsLookups()); !slices.Equal(shown, []string{"c"}) || vc.PendingCount() != 0 {
		t.Fatalf("shown = %v pending %d, expected [c] pending 0", shown, vc.PendingCount())
	}
	lookups = &DnsLookupList{exportedList[*DnsLookup]{values: append(slices.Clone(lookups.values),
		&DnsLookup{DnsLookupId: NewId(), Name: "d", Time: now.UnixMilli()})}}
	vc.DnsLookupWindowChanged(&DnsLookupWindow{DnsLookups: lookups})
	if shown := testingDnsLookupListNames(vc.GetDnsLookups()); !slices.Equal(shown, []string{"c"}) || vc.PendingCount() != 1 {
		t.Fatalf("shown = %v pending %d, expected [c] pending 1", shown, vc.PendingCount())
	}
}

// The count cap never takes a row from under the reader: it counts the rows
// the list shows and the pending ones apart. Back at the top the newest stay.
func TestDnsLookupViewControllerCapsHeldAndPendingApart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newDnsLookupViewController(ctx, newDnsLookupTestDevice())
	defer vc.Close()
	vc.SetMaxDnsLookups(3)

	names := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	window := testingDnsLookupWindow(names...)
	report := func(count int) {
		vc.DnsLookupWindowChanged(&DnsLookupWindow{DnsLookups: &DnsLookupList{exportedList[*DnsLookup]{
			values: slices.Clone(window.DnsLookups.values[:count]),
		}}})
	}
	requireShown := func(pending int, names ...string) {
		t.Helper()
		if shown := testingDnsLookupListNames(vc.GetDnsLookups()); !slices.Equal(shown, names) || vc.PendingCount() != pending {
			t.Fatalf("shown = %v pending %d, expected %v pending %d", shown, vc.PendingCount(), names, pending)
		}
	}

	report(4)
	requireShown(0, "b", "c", "d")
	vc.SetAtTop(false)
	report(6)
	requireShown(2, "b", "c", "d")
	report(8)
	// at most the cap pends: no more than it would show
	requireShown(3, "b", "c", "d")
	vc.SetAtTop(true)
	requireShown(0, "f", "g", "h")
}

// A list that was empty when it left its top shows the lookups that come, and
// holds at the newest of them.
func TestDnsLookupViewControllerHoldsAtTheFirstLookups(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newDnsLookupViewController(ctx, newDnsLookupTestDevice())
	defer vc.Close()

	vc.SetAtTop(false)
	if vc.GetDnsLookups().Len() != 0 || vc.PendingCount() != 0 {
		t.Fatalf("shown %d pending %d, expected none", vc.GetDnsLookups().Len(), vc.PendingCount())
	}
	window := testingDnsLookupWindow("a", "b", "c")
	first := &DnsLookupWindow{DnsLookups: &DnsLookupList{exportedList[*DnsLookup]{values: slices.Clone(window.DnsLookups.values[:2])}}}
	vc.DnsLookupWindowChanged(first)
	if shown := testingDnsLookupListNames(vc.GetDnsLookups()); !slices.Equal(shown, []string{"a", "b"}) || vc.PendingCount() != 0 {
		t.Fatalf("shown = %v pending %d, expected [a b] pending 0", shown, vc.PendingCount())
	}
	vc.DnsLookupWindowChanged(window)
	if shown := testingDnsLookupListNames(vc.GetDnsLookups()); !slices.Equal(shown, []string{"a", "b"}) || vc.PendingCount() != 1 {
		t.Fatalf("shown = %v pending %d, expected [a b] pending 1", shown, vc.PendingCount())
	}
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

// The listeners hear when the list leaves its top and when it is back, and not
// when a report repeats where it is.
func TestDnsLookupViewControllerTellsWhenItsTopMoves(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newDnsLookupViewController(ctx, newDnsLookupTestDevice())
	defer vc.Close()
	vc.DnsLookupWindowChanged(testingDnsLookupWindow("a"))

	listener := testingDnsLookupsListener{changed: make(chan struct{}, 1)}
	sub := vc.AddDnsLookupsListener(listener)
	defer sub.Close()
	for _, atTop := range []bool{false, true} {
		vc.SetAtTop(atTop)
		select {
		case <-listener.changed:
		case <-t.Context().Done():
			t.Fatal("the test ended first")
		case <-time.After(30 * time.Second):
			t.Fatalf("no change told for atTop=%t", atTop)
		}
		vc.SetAtTop(atTop)
		if 0 < len(vc.atTopNotify) {
			t.Fatalf("a repeated atTop=%t is told again", atTop)
		}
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
