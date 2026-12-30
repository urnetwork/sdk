//go:build !ios && !ios_extension

// The tests of dns_lookup_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of dns_lookup_test.go
// builds there.
package sdk

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/urnetwork/connect/v2026"
)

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
