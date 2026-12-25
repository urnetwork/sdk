//go:build !sidecar_page

package sdk

import (
	"encoding/binary"
	"net/netip"
	"strings"
	"unsafe"

	"github.com/urnetwork/connect"
)

// What the device's two traffic windows hold: the block actions
// (DeviceLocal.blockActions) and the dns lookups (dns_lookup.go). Both fill
// whether or not a screen listens, so that a screen that opens shows the recent
// past at once, and most of the time none does.
//
// While none listens each entry is packed into one string: its id, its numbers,
// its addresses in binary and its names, which share no memory with the maps
// they came from. An entry is unpacked when a listener takes the window, and
// stays so while one listens, so an epoch with a screen open builds only its own
// entries; the entries are packed again when the last listener leaves. A getter
// with no listener unpacks a window of its own and leaves the entries packed. An
// unpacked entry equals the one that was packed, its id included, which is what
// tells entries apart (device_rpc_block_action_window.go).
//
// The windows' bytes are counted in DeviceLocal.MemoryUsed
// (TrafficWindowByteCount), each object at the slot the heap gives it
// (heapObjectByteCount). The strings an entry takes from a fixed set, a
// lookup's record type, result, response code and source and an action's
// reason, are the program's own and counted for none; an entry unpacks them to
// the same ones. The count and age bounds are those of the settings. Entries
// age out as new ones come or a getter reads, so a closed device, which has
// neither, gives its windows back when it joins (releaseTrafficWindows).

// One block action of the window, unpacked or packed.
type blockActionEntry struct {
	// BlockAction.Time, the entry's age
	time int64
	// nil while the entry is packed
	blockAction *BlockAction
	// the packed action, empty while blockAction is set
	packed string
}

func (self *blockActionEntry) pack() {
	if self.blockAction != nil {
		self.packed = packBlockAction(self.blockAction)
		self.blockAction = nil
	}
}

func (self *blockActionEntry) unpack() {
	if self.blockAction == nil {
		self.blockAction = unpackBlockAction(self.packed)
		self.packed = ""
	}
}

// The action, unpacked for the caller when the entry is packed.
func (self *blockActionEntry) value() *BlockAction {
	if self.blockAction != nil {
		return self.blockAction
	}
	return unpackBlockAction(self.packed)
}

// The bytes the entry holds beside its slot.
func (self *blockActionEntry) byteCount() int64 {
	return heapObjectByteCount(len(self.packed)) + self.blockAction.byteCount()
}

func (self *dnsLookupEntry) pack() {
	if self.lookup != nil {
		self.packed = packDnsLookup(self.lookup)
		self.lookup = nil
	}
}

func (self *dnsLookupEntry) unpack() {
	if self.lookup == nil {
		self.lookup = unpackDnsLookup(self.packed)
		self.packed = ""
	}
}

// The lookup, unpacked for the caller when the entry is packed.
func (self *dnsLookupEntry) value() *DnsLookup {
	if self.lookup != nil {
		return self.lookup
	}
	return unpackDnsLookup(self.packed)
}

// The bytes the entry holds beside its slot.
func (self *dnsLookupEntry) byteCount() int64 {
	return heapObjectByteCount(len(self.packed)) + self.lookup.byteCount()
}

// Packs the block actions once their last listener has left.
func (self *DeviceLocal) packUnwatchedBlockActions() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if 0 < len(self.blockActionWindowChangeListeners.Get()) {
		return
	}
	for i := range self.blockActions {
		self.blockActions[i].pack()
	}
	self.trafficWindowChangedWithLock()
}

// Packs the dns lookups once their last listener has left.
func (self *DeviceLocal) packUnwatchedDnsLookups() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if 0 < len(self.dnsLookupWindowChangeListeners.Get()) {
		return
	}
	self.dnsLookups.pack()
	self.trafficWindowChangedWithLock()
}

// Gives back both windows of a closed device, which takes no entry from then
// on (updateBlockActions, updateDnsLookups). Run once the device's workers
// have joined, so no rpc still sends a remote the emptied windows. No listener
// is told: the device closed the view controllers that listen.
func (self *DeviceLocal) releaseTrafficWindows() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.blockActions = nil
	self.dnsLookups.clear()
	self.trafficWindowChangedWithLock()
}

// Counts again what the two windows hold, at each change of either: at most
// one a second for each while traffic flows, over the entries of both. Must be
// called with stateLock.
func (self *DeviceLocal) trafficWindowChangedWithLock() {
	byteCount := self.dnsLookups.byteCount() +
		heapObjectByteCount(cap(self.blockActions)*int(unsafe.Sizeof(blockActionEntry{})))
	for i := range self.blockActions {
		byteCount += self.blockActions[i].byteCount()
	}
	self.trafficWindowByteCount.Store(byteCount)
}

// The bytes an id holds: the object and its string.
func idByteCount(id *Id) int64 {
	if id == nil {
		return 0
	}
	return heapObjectByteCount(int(unsafe.Sizeof(*id))) + heapObjectByteCount(len(id.IdStr))
}

// The bytes a string list holds: the object, its slots and its strings.
func stringListByteCount(list *StringList) int64 {
	if list == nil {
		return 0
	}
	byteCount := heapObjectByteCount(int(unsafe.Sizeof(*list))) +
		heapObjectByteCount(cap(list.values)*int(unsafe.Sizeof("")))
	for _, value := range list.values {
		byteCount += heapObjectByteCount(len(value))
	}
	return byteCount
}

// The bytes the action holds; 0 for nil. Its reason is the program's.
func (self *BlockAction) byteCount() int64 {
	if self == nil {
		return 0
	}
	byteCount := heapObjectByteCount(int(unsafe.Sizeof(*self))) + idByteCount(self.BlockActionId) + idByteCount(self.OverrideId) +
		stringListByteCount(self.Ips) + stringListByteCount(self.Hosts) +
		stringListByteCount(self.MatchedIps) + stringListByteCount(self.MatchedHosts)
	if self.BlockOverride != nil {
		byteCount += heapObjectByteCount(int(unsafe.Sizeof(*self.BlockOverride)))
	}
	if self.RouteOverride != nil {
		byteCount += heapObjectByteCount(int(unsafe.Sizeof(*self.RouteOverride)))
	}
	return byteCount
}

// The bytes the lookup holds; 0 for nil. Its record type, result, response
// code and source are the program's.
func (self *DnsLookup) byteCount() int64 {
	if self == nil {
		return 0
	}
	return heapObjectByteCount(int(unsafe.Sizeof(*self))) + idByteCount(self.DnsLookupId) + stringListByteCount(self.Addrs) +
		heapObjectByteCount(len(self.Name)) + heapObjectByteCount(len(self.Server)) + heapObjectByteCount(len(self.PresetId))
}

// The program's string equal to value, for the fields whose values come from a
// fixed set, so an unpacked entry shares them as the entry that was packed
// did; a copy of any other.
func programString(value string, known ...string) string {
	for _, k := range known {
		if k == value {
			return k
		}
	}
	return strings.Clone(value)
}

// The record types and response codes connect names (connect.DnsLookup
// TypeName, RcodeName); a rarer one is a copy.
var dnsLookupKnownTypes = []string{"A", "AAAA", "HTTPS", "SVCB", "CNAME", "PTR", "TXT", "MX", "NS", "SOA", "SRV", ""}
var dnsLookupKnownRcodes = []string{"NOERROR", "NXDOMAIN", "SERVFAIL", "REFUSED", "FORMERR", "NOTIMP", ""}

// Appends an entry's fields to a string. unpackedFields reads them back in the
// same order.
type packedFields struct {
	b []byte
}

func (self *packedFields) int(value int64) {
	self.b = binary.AppendVarint(self.b, value)
}

func (self *packedFields) string(value string) {
	self.b = binary.AppendUvarint(self.b, uint64(len(value)))
	self.b = append(self.b, value...)
}

// The values as bits of one byte, the first the lowest; at most eight.
func (self *packedFields) bools(values ...bool) {
	bits := byte(0)
	for i, value := range values {
		if value {
			bits |= 1 << i
		}
	}
	self.b = append(self.b, bits)
}

func (self *packedFields) id(id *Id) {
	self.bools(id != nil)
	if id != nil {
		self.b = append(self.b, id.id[:]...)
	}
}

// A list that may be nil: 0 for nil, else its length plus one.
func (self *packedFields) strings(list *StringList, value func(string)) {
	if list == nil {
		self.b = binary.AppendUvarint(self.b, 0)
		return
	}
	self.b = binary.AppendUvarint(self.b, uint64(len(list.values))+1)
	for _, v := range list.values {
		value(v)
	}
}

// An address as its 4 or 16 bytes, behind their count. Any other string, one
// that does not read back the same, goes whole behind a 0.
func (self *packedFields) addr(value string) {
	addr, err := netip.ParseAddr(value)
	if err == nil && addr.Zone() == "" {
		var text [64]byte
		if string(addr.AppendTo(text[:0])) == value {
			if addr.Is4() {
				addr4 := addr.As4()
				self.b = append(append(self.b, 4), addr4[:]...)
			} else {
				addr16 := addr.As16()
				self.b = append(append(self.b, 16), addr16[:]...)
			}
			return
		}
	}
	self.b = append(self.b, 0)
	self.string(value)
}

// Reads what packedFields appended, in the same order.
type unpackedFields struct {
	s string
}

func (self *unpackedFields) take(byteCount int) string {
	value := self.s[:byteCount]
	self.s = self.s[byteCount:]
	return value
}

func (self *unpackedFields) uvarint() uint64 {
	value := uint64(0)
	for shift := uint(0); ; shift += 7 {
		b := self.take(1)[0]
		value |= uint64(b&0x7f) << shift
		if b < 0x80 {
			return value
		}
	}
}

func (self *unpackedFields) int() int64 {
	value := self.uvarint()
	// zigzag, as binary.AppendVarint writes it
	return int64(value>>1) ^ -int64(value&1)
}

// The string is a copy, so it does not keep the packed entry.
func (self *unpackedFields) string() string {
	return strings.Clone(self.take(int(self.uvarint())))
}

// The bits of one byte.
func (self *unpackedFields) bools(values ...*bool) {
	bits := self.take(1)[0]
	for i, value := range values {
		*value = bits&(1<<i) != 0
	}
}

func (self *unpackedFields) id() *Id {
	var has bool
	self.bools(&has)
	if !has {
		return nil
	}
	return newId(connect.Id([]byte(self.take(16))))
}

func (self *unpackedFields) strings(value func() string) *StringList {
	count := int(self.uvarint()) - 1
	if count < 0 {
		return nil
	}
	list := NewStringList()
	if 0 < count {
		list.values = make([]string, count)
		for i := range list.values {
			list.values[i] = value()
		}
	}
	return list
}

func (self *unpackedFields) addr() string {
	switch byteCount := int(self.take(1)[0]); byteCount {
	case 0:
		return self.string()
	default:
		addr, _ := netip.AddrFromSlice([]byte(self.take(byteCount)))
		return addr.String()
	}
}

// Every field of BlockAction, and of the types it holds, in order; a field
// added to them is added here (TestTrafficWindowEntriesUnpackAsTheyWerePacked).
func packBlockAction(blockAction *BlockAction) string {
	// most actions fit: an id, a few numbers, a few addresses and names
	fields := &packedFields{b: make([]byte, 0, 256)}
	fields.id(blockAction.BlockActionId)
	fields.int(blockAction.Time)
	fields.strings(blockAction.Ips, fields.addr)
	fields.strings(blockAction.Hosts, fields.string)
	fields.strings(blockAction.MatchedIps, fields.addr)
	fields.strings(blockAction.MatchedHosts, fields.string)
	fields.int(int64(blockAction.OmittedIpCount))
	fields.int(int64(blockAction.OmittedHostCount))
	blockOverride := blockAction.BlockOverride
	routeOverride := blockAction.RouteOverride
	fields.bools(
		blockAction.Block,
		blockAction.Local,
		blockAction.SafetyRule,
		blockAction.OffersRouteLocal,
		blockOverride != nil,
		blockOverride != nil && blockOverride.Block,
	)
	fields.bools(
		routeOverride != nil,
		routeOverride != nil && routeOverride.Local,
		routeOverride != nil && routeOverride.Pin,
	)
	fields.id(blockAction.OverrideId)
	fields.int(int64(blockAction.PacketCount))
	fields.int(blockAction.ByteCount)
	fields.string(blockAction.Reason)
	return string(fields.b)
}

func unpackBlockAction(packed string) *BlockAction {
	fields := &unpackedFields{s: packed}
	blockAction := &BlockAction{
		BlockActionId:    fields.id(),
		Time:             fields.int(),
		Ips:              fields.strings(fields.addr),
		Hosts:            fields.strings(fields.string),
		MatchedIps:       fields.strings(fields.addr),
		MatchedHosts:     fields.strings(fields.string),
		OmittedIpCount:   int(fields.int()),
		OmittedHostCount: int(fields.int()),
	}
	var hasBlockOverride, overrideBlock, hasRouteOverride, overrideLocal, overridePin bool
	fields.bools(
		&blockAction.Block,
		&blockAction.Local,
		&blockAction.SafetyRule,
		&blockAction.OffersRouteLocal,
		&hasBlockOverride,
		&overrideBlock,
	)
	fields.bools(&hasRouteOverride, &overrideLocal, &overridePin)
	if hasBlockOverride {
		blockAction.BlockOverride = &BlockOverride{Block: overrideBlock}
	}
	if hasRouteOverride {
		blockAction.RouteOverride = &RouteOverride{Local: overrideLocal, Pin: overridePin}
	}
	blockAction.OverrideId = fields.id()
	blockAction.PacketCount = int(fields.int())
	blockAction.ByteCount = fields.int()
	blockAction.Reason = programString(fields.take(int(fields.uvarint())),
		connect.BlockActionReasonSecurityEncrypted, connect.BlockActionReasonSecurityBittorrent,
		connect.BlockActionReasonSecurityPort, connect.BlockActionReasonSecurityIp,
		connect.BlockActionReasonSecuritySmtp, connect.BlockActionReasonSecurity,
		connect.BlockActionReasonBlocker, connect.BlockActionReasonOverride, "")
	return blockAction
}

// Every field of DnsLookup, in order; a field added to it is added here
// (TestTrafficWindowEntriesUnpackAsTheyWerePacked).
func packDnsLookup(lookup *DnsLookup) string {
	fields := &packedFields{b: make([]byte, 0, 256)}
	fields.id(lookup.DnsLookupId)
	fields.int(lookup.Time)
	fields.string(lookup.Name)
	fields.string(lookup.Type)
	fields.string(lookup.Result)
	fields.string(lookup.Rcode)
	fields.strings(lookup.Addrs, fields.addr)
	fields.int(int64(lookup.AnswerCount))
	fields.string(lookup.Source)
	fields.string(lookup.PresetId)
	fields.string(lookup.Server)
	fields.bools(lookup.Cached, lookup.Stale, lookup.Blocked, lookup.BlockedByPreset)
	fields.int(lookup.LatencyMillis)
	return string(fields.b)
}

func unpackDnsLookup(packed string) *DnsLookup {
	fields := &unpackedFields{s: packed}
	lookup := &DnsLookup{
		DnsLookupId: fields.id(),
		Time:        fields.int(),
		Name:        fields.string(),
		Type:        programString(fields.take(int(fields.uvarint())), dnsLookupKnownTypes...),
		Result: programString(fields.take(int(fields.uvarint())),
			DnsLookupResultAnswered, DnsLookupResultBlocked, DnsLookupResultFailed, DnsLookupResultTruncated, ""),
		Rcode:       programString(fields.take(int(fields.uvarint())), dnsLookupKnownRcodes...),
		Addrs:       fields.strings(fields.addr),
		AnswerCount: int(fields.int()),
		Source: programString(fields.take(int(fields.uvarint())),
			DnsLookupSourceResolver, DnsLookupSourceFailover, DnsLookupSourceFallback,
			DnsLookupSourceBlocker, DnsLookupSourceLocal, DnsLookupSourceNative, ""),
		PresetId: fields.string(),
		Server:   fields.string(),
	}
	fields.bools(&lookup.Cached, &lookup.Stale, &lookup.Blocked, &lookup.BlockedByPreset)
	lookup.LatencyMillis = fields.int()
	return lookup
}
