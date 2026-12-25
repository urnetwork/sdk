//go:build !sidecar_page

// The device's on-device record of its dns lookups and their results, for the
// dns screen's live lookup list (owner, 2026-12-01: "a real time window of dns
// lookups and results similar to how local traffic is shown", with "the same
// retention bounds and time retention bounds as the local traffic listener").
//
// The live mux records every client query it answers or gives up on (connect
// UpgradeMux.AddDnsLookupCallback) and hands them over once per epoch, at the
// block action window's cadence. The device keeps the most recent in a ring
// bounded exactly like its block action window, the routing activity the
// split rules screens list as local traffic: by count,
// DeviceLocalSettings.BlockActionWindowMaxCount, the newest kept, and by age,
// BlockActionWindowDuration. The two windows read the same two settings, so
// they cannot drift apart. The device registers for lookups on every mux it
// builds, as it registers for block actions on every multi client, so the
// window holds the recent past whenever a screen opens; a mux whose owner
// registers nothing (a proxy, a server) records nothing. DnsLookupViewController
// narrows the window for a screen exactly as BlockActionViewController narrows
// the block action window.
//
// Privacy: the lookups live only in this process's memory. They are never
// logged, saved, uploaded or sent anywhere but over the local device rpc to the
// app on the same device. They age out of the window, a disconnect keeps them
// until they do (as it keeps the block actions), and they end with the device,
// at sign-out included. A lookup names the DoH server that answered by its host
// alone, so a preset's personal configuration id never appears (ADBLOCK3RD D1).
//
// This file is built for every target, the ios packet tunnel extension
// included, where the device runs. What only the screens call is in
// dns_lookup_view_controller.go.
package sdk

import (
	"time"
	"unsafe"

	"github.com/urnetwork/connect"
)

// The results of a lookup (DnsLookup.Result).
const (
	// The response carried records: the addresses (DnsLookup.Addrs), or for
	// another record type its records (DnsLookup.AnswerCount).
	DnsLookupResultAnswered = "answered"
	// The name has no records of the type, or does not exist (NODATA or
	// NXDOMAIN).
	DnsLookupResultNoRecords = "noRecords"
	// A block: URnetwork's ad blocker answered, or the resolver answered with
	// a block (DnsLookup.Blocked).
	DnsLookupResultBlocked = "blocked"
	// No usable answer: a failure code such as SERVFAIL or REFUSED, or no
	// response at all, so the app times out and retries.
	DnsLookupResultFailed = "failed"
	// The answer did not fit UDP and went out truncated; the app retries over
	// TCP, which is its own lookup.
	DnsLookupResultTruncated = "truncated"
)

// Who answered a lookup (DnsLookup.Source).
const (
	// The selected resolver through the tunnel: a preset, the user's own
	// servers, or URnetwork's default dns (DnsLookup.PresetId).
	DnsLookupSourceResolver = connect.DnsLookupSourceResolver
	// URnetwork's default dns through the tunnel while the selected preset is
	// not answering.
	DnsLookupSourceFailover = connect.DnsLookupSourceFailover
	// The local network's dns while the tunnel connects (Fast DNS on
	// connect).
	DnsLookupSourceFallback = connect.DnsLookupSourceFallback
	// URnetwork's ad blocker.
	DnsLookupSourceBlocker = connect.DnsLookupSourceBlocker
	// URnetwork on the device itself: the locally served resolver.arpa zone,
	// and an empty AAAA while no exit carries ipv6.
	DnsLookupSourceLocal = connect.DnsLookupSourceLocal
	// The device's own resolver, outside the tunnel, for a name a split
	// tunnel bypass decides (owner, 2026-12-21: bypassed names resolve
	// natively).
	DnsLookupSourceNative = connect.DnsLookupSourceNative
)

type DnsLookupWindowChangeListener interface {
	DnsLookupWindowChanged(dnsLookupWindow *DnsLookupWindow)
}

// The device's recent dns lookups, oldest first.
type DnsLookupWindow struct {
	DnsLookups *DnsLookupList
}

// One dns lookup of an app on this device and its result. A lookup is never
// changed after the device makes it.
type DnsLookup struct {
	DnsLookupId *Id
	// unix milliseconds when the result reached the app, or when the device
	// gave up
	Time int64
	// the question's name, lower case, without the trailing dot
	Name string
	// the record type's mnemonic: A, AAAA, HTTPS, or TYPE<n>
	Type string
	// DnsLookupResult*
	Result string
	// the response code the app got (NOERROR, NXDOMAIN, SERVFAIL, ...), empty
	// when no response reached it. An address lookup whose name does not exist
	// gets an empty NOERROR.
	Rcode string
	// the addresses answered: the A and AAAA records, a block's 0.0.0.0 or ::
	// included, and the hint addresses of an SVCB or HTTPS answer. At most the
	// first 8 in the answer's order on iOS, which keeps a window of large
	// answers small (DeviceLocalSettings.dnsLookupMaxAddrCount); AnswerCount
	// still counts every record
	Addrs *StringList
	// the records in the answer, whether or not Addrs keeps their addresses
	AnswerCount int
	// DnsLookupSource*, empty when nothing answered
	Source string
	// the selection that answered, when Source is DnsLookupSourceResolver: a
	// catalog preset id, DnsPresetIdDefault, a regional pick
	// (DnsPresetIdRegionalPrefix and the country code), or empty for the
	// user's own servers (Custom). Never the personal id.
	PresetId string
	// the host of the DoH server that answered now, empty for a cached or
	// stale answer, plain dns, and the other sources
	Server string
	// answered from the cache, with no network resolution
	Cached bool
	// an expired answer served because no fresh one came in time (RFC 8767)
	Stale bool
	// a block: Result is DnsLookupResultBlocked
	Blocked bool
	// the selected preset's filter blocked the lookup, rather than URnetwork's
	// ad blocker or the user's own servers
	BlockedByPreset bool
	// from the app's query to Time
	LatencyMillis int64
}

// A lookup as the device keeps it, from the mux's record and the selection in
// force (DnsResolverSettings.PresetId), with at most maxAddrCount of its
// addresses, the first in the answer's order
// (DeviceLocalSettings.dnsLookupMaxAddrCount). Non-positive keeps every one.
func newDnsLookup(lookup *connect.DnsLookup, presetId string, maxAddrCount int) *DnsLookup {
	addrs := NewStringList()
	for _, addr := range lookup.Addrs {
		if 0 < maxAddrCount && maxAddrCount <= addrs.Len() {
			break
		}
		addrs.Add(addr.String())
	}
	dnsLookup := &DnsLookup{
		DnsLookupId:   NewId(),
		Time:          lookup.Time.UnixMilli(),
		Name:          lookup.Name,
		Type:          lookup.TypeName(),
		Result:        dnsLookupResultOf(lookup),
		Rcode:         lookup.RcodeName(),
		Addrs:         addrs,
		AnswerCount:   lookup.AnswerCount,
		Source:        lookup.Source,
		Server:        lookup.Server,
		Cached:        lookup.Cached,
		Stale:         lookup.Stale,
		Blocked:       lookup.Blocked,
		LatencyMillis: lookup.Latency.Milliseconds(),
	}
	if lookup.Source == connect.DnsLookupSourceResolver {
		dnsLookup.PresetId = presetId
		// the catalog's presets are the only selections that filter on their
		// own; a block from the user's own servers is theirs
		dnsLookup.BlockedByPreset = lookup.Blocked && currentDnsPresetCatalog().preset(presetId) != nil
	}
	return dnsLookup
}

// The result a lookup row shows (DnsLookupResult*). A block wins over the
// response's shape: a sink answer has records and a filter's NXDOMAIN reaches
// an address query as no records.
func dnsLookupResultOf(lookup *connect.DnsLookup) string {
	switch {
	case !lookup.Answered:
		return DnsLookupResultFailed
	case lookup.Blocked:
		return DnsLookupResultBlocked
	case lookup.Truncated:
		return DnsLookupResultTruncated
	}
	switch lookup.RcodeName() {
	case "NOERROR":
		if 0 < lookup.AnswerCount || 0 < len(lookup.Addrs) {
			return DnsLookupResultAnswered
		}
		return DnsLookupResultNoRecords
	case "NXDOMAIN":
		return DnsLookupResultNoRecords
	default:
		return DnsLookupResultFailed
	}
}

// The device's most recent lookups, oldest first, in a ring of fixed slots:
// bounded by count, the newest kept, and by age on the monotonic clock. The
// slots are allocated at the first lookup and released when the ring empties,
// so an idle device holds none, and adding a lookup allocates nothing. Not
// safe for concurrent use; the device guards it with its stateLock.
type dnsLookupRing struct {
	entries []dnsLookupEntry
	// the oldest entry's slot
	head  int
	count int
}

type dnsLookupEntry struct {
	// when the lookup was answered, on the monotonic clock: its age
	time time.Time
	// nil while the entry is packed (device_local_traffic_window_memory.go)
	lookup *DnsLookup
	// the packed lookup, empty while lookup is set
	packed string
}

// Adds a lookup as the newest. At maxCount the oldest is overwritten;
// non-positive keeps none.
func (self *dnsLookupRing) add(entry dnsLookupEntry, maxCount int) {
	if maxCount <= 0 {
		self.clear()
		return
	}
	if len(self.entries) != maxCount {
		self.resize(maxCount)
	}
	if self.count == len(self.entries) {
		// full: the newest replaces the oldest
		self.entries[self.head] = entry
		self.head = (self.head + 1) % len(self.entries)
		return
	}
	self.entries[(self.head+self.count)%len(self.entries)] = entry
	self.count += 1
}

// Moves the newest lookups, up to maxCount, into maxCount fresh slots.
func (self *dnsLookupRing) resize(maxCount int) {
	entries := make([]dnsLookupEntry, maxCount)
	keep := min(self.count, maxCount)
	for i := range keep {
		entries[i] = self.entries[(self.head+self.count-keep+i)%len(self.entries)]
	}
	self.entries = entries
	self.head = 0
	self.count = keep
}

// Drops the lookups older than duration from the oldest end, and releases
// the slots when none is left.
func (self *dnsLookupRing) trim(now time.Time, duration time.Duration) {
	for 0 < self.count {
		entry := &self.entries[self.head]
		if now.Sub(entry.time) <= duration {
			break
		}
		*entry = dnsLookupEntry{}
		self.head = (self.head + 1) % len(self.entries)
		self.count -= 1
	}
	if self.count == 0 {
		self.clear()
	}
}

func (self *dnsLookupRing) clear() {
	self.entries = nil
	self.head = 0
	self.count = 0
}

// The lookups no older than duration, oldest first, in a new list that
// shares the unpacked lookups. A lookup handed over late (a retired mux's last
// batch) can sit behind a newer one, so the age is checked for each.
func (self *dnsLookupRing) snapshot(now time.Time, duration time.Duration) *DnsLookupList {
	lookups := NewDnsLookupList()
	lookups.values = make([]*DnsLookup, 0, self.count)
	for i := range self.count {
		entry := self.entries[(self.head+i)%len(self.entries)]
		if now.Sub(entry.time) <= duration {
			lookups.values = append(lookups.values, entry.value())
		}
	}
	return lookups
}

// Packs or unpacks every lookup.
func (self *dnsLookupRing) pack() {
	for i := range self.count {
		self.entries[(self.head+i)%len(self.entries)].pack()
	}
}

func (self *dnsLookupRing) unpack() {
	for i := range self.count {
		self.entries[(self.head+i)%len(self.entries)].unpack()
	}
}

// The bytes the ring holds, its free slots included.
func (self *dnsLookupRing) byteCount() int64 {
	byteCount := heapObjectByteCount(cap(self.entries) * int(unsafe.Sizeof(dnsLookupEntry{})))
	for i := range self.count {
		byteCount += self.entries[(self.head+i)%len(self.entries)].byteCount()
	}
	return byteCount
}

// The mux's lookup callback: the epoch's lookups join the window, which is
// trimmed and handed to the listeners. The lookups are converted outside the
// state lock; the selection they name is read under it. The window the
// listeners share is built only when one listens: with none, an epoch
// allocates only its own lookups, however full the window.
func (self *DeviceLocal) updateDnsLookups(lookups []*connect.DnsLookup) {
	if len(lookups) == 0 {
		return
	}
	listeners := self.dnsLookupWindowChangeListeners.Get()
	presetId := func() string {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.dnsResolver.presetId
	}()
	entries := make([]dnsLookupEntry, 0, len(lookups))
	for _, lookup := range lookups {
		entries = append(entries, dnsLookupEntry{
			time:   lookup.Time,
			lookup: newDnsLookup(lookup, presetId, self.settings.dnsLookupMaxAddrCount),
		})
	}
	window := func() *DnsLookupWindow {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return nil
		}
		defer self.trafficWindowChangedWithLock()
		for _, entry := range entries {
			self.dnsLookups.add(entry, self.settings.BlockActionWindowMaxCount)
		}
		now := time.Now()
		self.dnsLookups.trim(now, self.settings.BlockActionWindowDuration)
		// past the epoch's own, the entries are in this form already, unless
		// a listener came or left since the last one
		if len(listeners) == 0 {
			self.dnsLookups.pack()
			return nil
		}
		self.dnsLookups.unpack()
		return self.dnsLookupWindowWithLock(now)
	}()
	if window != nil {
		self.dnsLookupWindowChanged(window)
	}
}

// must be called with `stateLock`
func (self *DeviceLocal) dnsLookupWindowWithLock(now time.Time) *DnsLookupWindow {
	return &DnsLookupWindow{
		DnsLookups: self.dnsLookups.snapshot(now, self.settings.BlockActionWindowDuration),
	}
}

// The recent lookups inside the window's bounds, oldest first.
func (self *DeviceLocal) GetDnsLookups() *DnsLookupWindow {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	now := time.Now()
	self.dnsLookups.trim(now, self.settings.BlockActionWindowDuration)
	self.trafficWindowChangedWithLock()
	return self.dnsLookupWindowWithLock(now)
}

func (self *DeviceLocal) AddDnsLookupWindowChangeListener(listener DnsLookupWindowChangeListener) Sub {
	callbackId := self.dnsLookupWindowChangeListeners.Add(listener)
	return newSub(func() {
		self.dnsLookupWindowChangeListeners.Remove(callbackId)
		self.packUnwatchedDnsLookups()
	})
}

func (self *DeviceLocal) dnsLookupWindowChanged(dnsLookupWindow *DnsLookupWindow) {
	for _, listener := range self.dnsLookupWindowChangeListeners.Get() {
		connect.HandleError(func() {
			listener.DnsLookupWindowChanged(dnsLookupWindow)
		})
	}
}

// must be called with `stateLock`.
// Follows a new mux, or none: the lookup callback moves to it, as the block
// action callback moves to each new multi client.
func (self *DeviceLocal) dnsLookupMuxChangedWithLock(upgradeMux *connect.UpgradeMux) {
	if self.dnsLookupSub != nil {
		self.dnsLookupSub()
		self.dnsLookupSub = nil
	}
	if upgradeMux != nil {
		self.dnsLookupSub = upgradeMux.AddDnsLookupCallback(self.updateDnsLookups)
	}
}
