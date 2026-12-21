//go:build !ios_extension

package sdk

// The device's two traffic windows (BlockActionWindowMaxCount entries over
// BlockActionWindowDuration): the dns lookup ring (dns_lookup.go), which the
// mux's lookup callback fills with every lookup a local app makes, and the
// block action window (updateBlockActions), which the multi client's epoch
// callback fills with one action per destination per epoch. Both keep their
// entries whether or not a screen listens, and both copy what an entry names
// into strings of their own: the addresses of a lookup's answer, and the
// addresses and names of an action's destination cluster. What they hold is
// counted in DeviceLocal.MemoryUsed, and no ledger refuses an entry, so the
// iOS policy bounds both the count (256 where the default is 1024) and what
// one entry holds (8 addresses a lookup, 16 addresses and 16 names an action,
// where the default keeps every one). With no listener, as here, the entries
// are packed (device_local_traffic_window_memory.go).

import (
	"fmt"
	"net/netip"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/urnetwork/connect"
)

// A device with what its traffic windows need, on the iOS device's settings.
func newMemoryBoundIosDeviceWindowsDevice() *DeviceLocal {
	return &DeviceLocal{
		log:                              connect.NewNoopLogger(),
		settings:                         memoryBoundIosDeviceSettings(),
		dnsLookupWindowChangeListeners:   connect.NewCallbackList[DnsLookupWindowChangeListener](),
		blockActionWindowChangeListeners: connect.NewCallbackList[BlockActionWindowChangeListener](),
		dnsResolver:                      newDnsResolverStatusTracker(),
	}
}

// The documentation addresses (192.0.2.0/24, 198.51.100.0/24,
// 203.0.113.0/24), by index.
func memoryBoundIosDeviceWindowsAddr(index int) netip.Addr {
	prefixes := [][3]byte{{192, 0, 2}, {198, 51, 100}, {203, 0, 113}}
	prefix := prefixes[(index/256)%len(prefixes)]
	return netip.AddrFrom4([4]byte{prefix[0], prefix[1], prefix[2], byte(index % 256)})
}

// The bytes of a string list that are the list's own: its slots and the
// bytes of each string (a lower bound: allocation rounding is left out).
func memoryBoundIosDeviceWindowsListByteCount(list *StringList, countStringBytes bool) int64 {
	if list == nil {
		return 0
	}
	byteCount := int64(16 * cap(list.values))
	if countStringBytes {
		for _, value := range list.values {
			byteCount += int64(len(value))
		}
	}
	return byteCount
}

// One round's measures, taken in its bubble and judged outside it, so a round
// past the bound does not hide the rounds after it.
type memoryBoundIosDeviceWindowsRound struct {
	inputCount int
	limit      int
	entryCount int
	// the addresses and names the entries copied
	itemCount int
	// the entries' own string slots and string bytes, a lower bound
	knownByteCount int64
	retained       memoryBoundIosRetained
}

func (self memoryBoundIosDeviceWindowsRound) retainedByteCount() int64 {
	return self.retained.heapByteCount + self.retained.stackByteCount
}

// Judges the rounds: the entries are exactly min(input, limit), nothing bounds
// them earlier, and what they retain, the cap times what one entry retains,
// and the cap times the entry's known bytes all fit the unledgered allowance.
func judgeMemoryBoundIosDeviceWindowsRounds(t *testing.T, window string, setting string, rounds []memoryBoundIosDeviceWindowsRound) {
	t.Helper()
	for _, round := range rounds {
		t.Logf("[memory-bound-ios] %s input=%d limit=%d entries=%d items=%d known=%d heap=%d stack=%d retained=%d per_entry=%d known_per_entry=%d limit_bound=%d allowance=%d",
			window, round.inputCount, round.limit, round.entryCount, round.itemCount, round.knownByteCount,
			round.retained.heapByteCount, round.retained.stackByteCount, round.retainedByteCount(),
			round.retainedByteCount()/int64(max(1, round.entryCount)), round.knownByteCount/int64(max(1, round.entryCount)),
			int64(round.limit)*round.retainedByteCount()/int64(max(1, round.entryCount)), memoryBoundIosUnledgeredByteCount)
	}
	for _, round := range rounds {
		if round.entryCount != min(round.inputCount, round.limit) {
			t.Errorf("%d %s entries for %d inputs under a cap of %d", round.entryCount, window, round.inputCount, round.limit)
		}
		if memoryBoundIosUnledgeredByteCount < round.retainedByteCount() {
			t.Errorf("%d %s entries retain %d bytes, past the %d an unledgered count may hold on iOS",
				round.entryCount, window, round.retainedByteCount(), memoryBoundIosUnledgeredByteCount)
		}
		if bound := int64(round.limit) * round.knownByteCount / int64(max(1, round.entryCount)); memoryBoundIosUnledgeredByteCount < bound {
			t.Errorf("%s %d allows %d known bytes of %s entries (%d each), past the %d an unledgered count may hold on iOS",
				setting, round.limit, bound, window, round.knownByteCount/int64(max(1, round.entryCount)), memoryBoundIosUnledgeredByteCount)
		}
		if bound := int64(round.limit) * round.retainedByteCount() / int64(max(1, round.entryCount)); memoryBoundIosUnledgeredByteCount < bound {
			t.Errorf("%s %d allows %d bytes of %s entries (%d each), past the %d an unledgered count may hold on iOS",
				setting, round.limit, bound, window, round.retainedByteCount()/int64(max(1, round.entryCount)), memoryBoundIosUnledgeredByteCount)
		}
	}
}

// The lookups a local app makes, each answered with what fills the 1232-byte
// payload of a dns answer over udp (the EDNS size the mux forwards): a
// 24-character name and 73 A records. The mux hands the device each epoch's
// lookups (DnsLookupFunction), and the device keeps the addresses of each, up
// to dnsLookupMaxAddrCount. Rounds of 64, 1024 and 2048 lookups: the ring
// holds exactly min(lookups, BlockActionWindowMaxCount), and what it retains
// must fit memoryBoundIosUnledgeredByteCount, as must the cap times what one
// lookup retains. Without the per-lookup bound an answer over tcp (up to 16
// KiB) held about ten times more than this one.
func TestMemoryBoundIosDeviceDnsLookupWindowFitsTheUnledgeredAllowance(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	connect.GetMessagePoolAggregateStats()
	const addrCount = 73
	const epochCount = 64
	rounds := []memoryBoundIosDeviceWindowsRound{}
	for _, lookupCount := range []int{64, 1024, 2048} {
		synctest.Test(t, func(t *testing.T) {
			device := newMemoryBoundIosDeviceWindowsDevice()
			before := readMemoryBoundIosRetained()
			for start := 0; start < lookupCount; start += epochCount {
				lookups := []*connect.DnsLookup{}
				for i := start; i < min(lookupCount, start+epochCount); i += 1 {
					addrs := make([]netip.Addr, 0, addrCount)
					for j := range addrCount {
						addrs = append(addrs, memoryBoundIosDeviceWindowsAddr(i*addrCount+j))
					}
					lookups = append(lookups, &connect.DnsLookup{
						Time:        time.Now(),
						Name:        fmt.Sprintf("l%08d.window.example", i),
						Type:        dnsmessage.TypeA,
						Answered:    true,
						Rcode:       dnsmessage.RCodeSuccess,
						Addrs:       addrs,
						AnswerCount: addrCount,
						Source:      connect.DnsLookupSourceResolver,
					})
				}
				device.updateDnsLookups(lookups)
			}
			after := readMemoryBoundIosRetained()
			round := memoryBoundIosDeviceWindowsRound{
				inputCount: lookupCount,
				limit:      device.settings.BlockActionWindowMaxCount,
				entryCount: device.dnsLookups.count,
				retained:   after.since(before),
			}
			for i := range device.dnsLookups.count {
				lookup := device.dnsLookups.entries[(device.dnsLookups.head+i)%len(device.dnsLookups.entries)].value()
				round.itemCount += len(lookup.Addrs.values)
				round.knownByteCount += int64(len(lookup.Name)) + memoryBoundIosDeviceWindowsListByteCount(lookup.Addrs, true)
			}
			rounds = append(rounds, round)
		})
	}
	judgeMemoryBoundIosDeviceWindowsRounds(t, "dns lookup", "BlockActionWindowMaxCount", rounds)
}

// The destinations a local app reaches in one cluster of the multi client's
// ip association, at its MaxComponentNodeCount of 256 addresses, each address
// seen with a name of its own: one action per destination per epoch, each
// carrying the whole cluster's addresses and names. The device copies each
// address it keeps (blockActionMaxIpCount) into a string of its own and each
// name it keeps (blockActionMaxHostCount) into a slot (the name's bytes stay
// shared with connect's). Rounds of 64, 1024 and 2048 actions: the window
// holds exactly min(actions, BlockActionWindowMaxCount), and what it retains
// must fit memoryBoundIosUnledgeredByteCount, as must the cap times what one
// action retains.
func TestMemoryBoundIosDeviceBlockActionWindowFitsTheUnledgeredAllowance(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	connect.GetMessagePoolAggregateStats()
	const clusterNodeCount = 256
	const epochCount = 64
	clusterIps := make([]netip.Addr, 0, clusterNodeCount)
	clusterHosts := make([]string, 0, clusterNodeCount)
	for i := range clusterNodeCount {
		clusterIps = append(clusterIps, memoryBoundIosDeviceWindowsAddr(2*256+i))
		clusterHosts = append(clusterHosts, fmt.Sprintf("n%03d.cluster.example", i))
	}
	rounds := []memoryBoundIosDeviceWindowsRound{}
	for _, actionCount := range []int{64, 1024, 2048} {
		synctest.Test(t, func(t *testing.T) {
			device := newMemoryBoundIosDeviceWindowsDevice()
			before := readMemoryBoundIosRetained()
			for start := 0; start < actionCount; start += epochCount {
				actions := []*connect.BlockAction{}
				for range min(actionCount, start+epochCount) - start {
					actions = append(actions, &connect.BlockAction{
						Time:        time.Now(),
						Ips:         clusterIps,
						Hosts:       clusterHosts,
						PacketCount: 1,
						ByteCount:   1500,
					})
				}
				device.updateBlockActions(actions)
			}
			after := readMemoryBoundIosRetained()
			round := memoryBoundIosDeviceWindowsRound{
				inputCount: actionCount,
				limit:      device.settings.BlockActionWindowMaxCount,
				entryCount: len(device.blockActions),
				retained:   after.since(before),
			}
			for _, entry := range device.blockActions {
				action := entry.value()
				round.itemCount += len(action.Ips.values) + len(action.Hosts.values)
				round.knownByteCount += memoryBoundIosDeviceWindowsListByteCount(action.Ips, true) +
					memoryBoundIosDeviceWindowsListByteCount(action.Hosts, false)
			}
			rounds = append(rounds, round)
		})
	}
	judgeMemoryBoundIosDeviceWindowsRounds(t, "block action", "BlockActionWindowMaxCount", rounds)
}

// What the iOS policy's per-entry bounds leave the screens. A block action
// lists the addresses and names an override matched first, then the others, at
// most 16 of each, and counts the rest, and the lists and counts cross the
// device rpc to the app and reach the split rules row; a dns lookup lists the
// first 8 addresses of its answer and still counts every record. A device on
// the default settings keeps every one.
func TestMemoryBoundIosDeviceTrafficWindowsListTheFirstValuesAndCountTheRest(t *testing.T) {
	clusterIps := []netip.Addr{}
	clusterHosts := []string{}
	for i := range 40 {
		clusterIps = append(clusterIps, memoryBoundIosDeviceWindowsAddr(i))
		clusterHosts = append(clusterHosts, fmt.Sprintf("n%02d.cluster.example", i))
	}
	matchedIps := []netip.Addr{}
	matchedHosts := []string{}
	for i := range 3 {
		matchedIps = append(matchedIps, memoryBoundIosDeviceWindowsAddr(256+i))
	}
	for i := range 20 {
		matchedHosts = append(matchedHosts, fmt.Sprintf("m%02d.cluster.example", i))
	}
	answerAddrs := []netip.Addr{}
	for i := range 20 {
		answerAddrs = append(answerAddrs, memoryBoundIosDeviceWindowsAddr(512+i))
	}
	strs := func(list *StringList) []string {
		if list == nil {
			return nil
		}
		return list.getAll()
	}
	addrStrs := func(addrs []netip.Addr) []string {
		values := []string{}
		for _, addr := range addrs {
			values = append(values, addr.String())
		}
		return values
	}
	equal := func(what string, got []string, want []string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", what, got, want)
		}
	}

	for _, c := range []struct {
		name     string
		settings *DeviceLocalSettings
		bounded  bool
	}{
		{name: "ios", settings: memoryBoundIosDeviceSettings(), bounded: true},
		{name: "default", settings: defaultDeviceLocalSettingsForPlatform("linux"), bounded: false},
	} {
		device := newMemoryBoundIosDeviceWindowsDevice()
		device.settings = c.settings
		device.updateBlockActions([]*connect.BlockAction{{
			Time:         time.Now(),
			Ips:          clusterIps,
			Hosts:        clusterHosts,
			MatchedIps:   matchedIps,
			MatchedHosts: matchedHosts,
			Block:        true,
			PacketCount:  1,
			ByteCount:    1500,
			Reason:       BlockActionReasonSecurityPort,
		}})
		device.updateDnsLookups([]*connect.DnsLookup{{
			Time:        time.Now(),
			Name:        "many.window.example",
			Type:        dnsmessage.TypeA,
			Answered:    true,
			Rcode:       dnsmessage.RCodeSuccess,
			Addrs:       answerAddrs,
			AnswerCount: len(answerAddrs),
			Source:      connect.DnsLookupSourceResolver,
		}})
		window := device.GetBlockActions()
		if window.BlockActions.Len() != 1 {
			t.Fatalf("%s: %d block actions, want 1", c.name, window.BlockActions.Len())
		}
		action := window.BlockActions.Get(0)
		row := blockActionRow(newBlockActionRpc(action).toBlockAction())
		lookups := device.GetDnsLookups().DnsLookups
		if lookups.Len() != 1 {
			t.Fatalf("%s: %d dns lookups, want 1", c.name, lookups.Len())
		}
		appLookup := newDnsLookupWindowRpc(device.GetDnsLookups()).toDnsLookupWindow().DnsLookups.Get(0)
		for _, got := range []*BlockAction{action, row} {
			if c.bounded {
				// the 3 matched addresses, then 13 of the others; the first 16
				// matched names, then none of the others
				equal(c.name+" matched ips", strs(got.MatchedIps), addrStrs(matchedIps))
				equal(c.name+" ips", strs(got.Ips), addrStrs(clusterIps[:13]))
				equal(c.name+" matched hosts", strs(got.MatchedHosts), matchedHosts[:16])
				equal(c.name+" hosts", strs(got.Hosts), []string{})
				if got.OmittedIpCount != 27 || got.OmittedHostCount != 44 {
					t.Errorf("%s: omitted %d ips and %d hosts, want 27 and 44", c.name, got.OmittedIpCount, got.OmittedHostCount)
				}
			} else {
				equal(c.name+" matched ips", strs(got.MatchedIps), addrStrs(matchedIps))
				equal(c.name+" ips", strs(got.Ips), addrStrs(clusterIps))
				equal(c.name+" matched hosts", strs(got.MatchedHosts), matchedHosts)
				equal(c.name+" hosts", strs(got.Hosts), clusterHosts)
				if got.OmittedIpCount != 0 || got.OmittedHostCount != 0 {
					t.Errorf("%s: omitted %d ips and %d hosts, want none", c.name, got.OmittedIpCount, got.OmittedHostCount)
				}
			}
		}
		if !row.SafetyRule || row.Reason != BlockActionReasonSecurityPort || row.PacketCount != 1 || row.ByteCount != 1500 {
			t.Errorf("%s: the row lost the action's reading: %+v", c.name, row)
		}
		for _, got := range []*DnsLookup{lookups.Get(0), appLookup} {
			want := addrStrs(answerAddrs)
			if c.bounded {
				want = want[:8]
			}
			equal(c.name+" lookup addrs", strs(got.Addrs), want)
			if got.AnswerCount != len(answerAddrs) || got.Result != DnsLookupResultAnswered {
				t.Errorf("%s: lookup answer count %d and result %s, want %d and %s",
					c.name, got.AnswerCount, got.Result, len(answerAddrs), DnsLookupResultAnswered)
			}
		}
	}
}
