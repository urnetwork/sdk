package sdk

// What a block action epoch costs the device as its window grows. The device
// keeps the recent routing decisions newest last, bounded by count
// (BlockActionWindowMaxCount) and age, and an epoch adds its actions and drops
// the oldest. The epoch's own actions cost the same whatever the window
// holds; what else an epoch allocates must not grow with the window: the
// window is trimmed in place, and the window handed to the listeners, which
// they share and keep, is built once an epoch and only when one listens.
//
// Each test measures in a fresh process of the test binary
// (scratchDeviceInFreshProcess), so no other test's goroutine allocates
// during the count, and compares two devices filled to windows of 8 and 256
// actions, each epoch one new action of the same cluster.

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A listener of the device's block action window that keeps the last window,
// as a screen does.
type testingBlockActionWindowRebuildListener struct {
	window *BlockActionWindow
	count  int
}

func (self *testingBlockActionWindowRebuildListener) BlockActionWindowChanged(blockActionWindow *BlockActionWindow) {
	self.window = blockActionWindow
	self.count += 1
}

// The bytes one block action epoch allocates on a device whose window is full
// at maxCount actions, the mean of 200 epochs, with a listener when listen.
func testingBlockActionEpochByteCount(t *testing.T, maxCount int, listen bool) float64 {
	t.Helper()
	device := scratchDeviceNewWindowsDevice()
	device.settings.BlockActionWindowMaxCount = maxCount
	device.settings.BlockActionWindowDuration = time.Hour
	var listener *testingBlockActionWindowRebuildListener
	if listen {
		listener = &testingBlockActionWindowRebuildListener{}
		device.AddBlockActionWindowChangeListener(listener)
	}
	ips := []netip.Addr{}
	hosts := []string{}
	for i := range 4 {
		ips = append(ips, netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}))
		hosts = append(hosts, fmt.Sprintf("n%02d.cluster.example", i))
	}
	epoch := func() {
		device.updateBlockActions([]*connect.BlockAction{{
			Time:        time.Now(),
			Ips:         ips,
			Hosts:       hosts,
			PacketCount: 1,
			ByteCount:   1500,
		}})
	}
	// fill, then once more so the window has dropped an action
	for range maxCount + 1 {
		epoch()
	}
	if len(device.blockActions) != maxCount {
		t.Fatalf("the window holds %d actions, want %d", len(device.blockActions), maxCount)
	}
	const count = 200
	byteCount, _ := scratchDeviceAllocationsPerCall(count, epoch)
	if listen {
		if listener.count != maxCount+1+count {
			t.Fatalf("the listener heard %d windows, want %d", listener.count, maxCount+1+count)
		}
		if listener.window.BlockActions.Len() != maxCount {
			t.Fatalf("the listener's window holds %d actions, want %d", listener.window.BlockActions.Len(), maxCount)
		}
	}
	return byteCount
}

// With no listener, an epoch on a full window of 256 actions allocates no
// more than on a full window of 8: nothing is copied or built for the window.
// It copied the window to trim it, and built the window for no one, about
// 4 KiB an epoch at 256.
func TestDeviceLocalBlockActionEpochDoesNotRebuildAnUnwatchedWindow(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	smallByteCount := testingBlockActionEpochByteCount(t, 8, false)
	largeByteCount := testingBlockActionEpochByteCount(t, 256, false)
	t.Logf("a block action epoch with no listener: %s at 8 actions, %s at 256",
		scratchDeviceKib(smallByteCount), scratchDeviceKib(largeByteCount))
	// the measure's own noise
	const slackByteCount = 256
	if smallByteCount+slackByteCount < largeByteCount {
		t.Errorf("an epoch with no listener allocates %.0f bytes at 256 actions, %.0f at 8: it grows with the window",
			largeByteCount, smallByteCount)
	}
}

// Keeps what testingBlockActionPointersByteCount makes on the heap.
var testingBlockActionPointers []*BlockAction

// The bytes a list of count actions' pointers allocates, as the runtime rounds
// it: past 512 bytes it adds a header of 8 and takes the next size class, so
// 256 pointers are 2,304 bytes, not 2,048.
func testingBlockActionPointersByteCount(count int) float64 {
	byteCount, _ := scratchDeviceAllocationsPerCall(200, func() {
		testingBlockActionPointers = make([]*BlockAction, count)
	})
	return byteCount
}

// With a listener, an epoch on a full window of 256 actions allocates one
// longer list of pointers than on a full window of 8 and nothing else: the
// window the listener gets, built once. It also copied the window to trim it,
// twice that.
func TestDeviceLocalBlockActionEpochBuildsAWatchedWindowOnce(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	smallByteCount := testingBlockActionEpochByteCount(t, 8, true)
	largeByteCount := testingBlockActionEpochByteCount(t, 256, true)
	listByteCount := testingBlockActionPointersByteCount(256) - testingBlockActionPointersByteCount(8)
	t.Logf("a block action epoch with a listener: %s at 8 actions, %s at 256, whose list is %.0f bytes longer",
		scratchDeviceKib(smallByteCount), scratchDeviceKib(largeByteCount), listByteCount)
	// the measure's own noise
	const slackByteCount = 256
	if bound := smallByteCount + listByteCount + slackByteCount; bound < largeByteCount {
		t.Errorf("an epoch with a listener allocates %.0f bytes at 256 actions, %.0f at 8: over one window's pointers more (%.0f)",
			largeByteCount, smallByteCount, bound)
	}
}

// The bytes one dns lookup epoch allocates on a device whose lookup window is
// full at maxCount lookups, the mean of 200 epochs, with no listener.
func testingDnsLookupEpochByteCount(t *testing.T, maxCount int) float64 {
	t.Helper()
	device := scratchDeviceNewWindowsDevice()
	device.settings.BlockActionWindowMaxCount = maxCount
	device.settings.BlockActionWindowDuration = time.Hour
	addrs := []netip.Addr{netip.AddrFrom4([4]byte{203, 0, 113, 1})}
	lookupIndex := 0
	epoch := func() {
		lookupIndex += 1
		device.updateDnsLookups([]*connect.DnsLookup{{
			Time:        time.Now(),
			Name:        fmt.Sprintf("l%08d.window.example", lookupIndex),
			Answered:    true,
			Addrs:       addrs,
			AnswerCount: len(addrs),
			Source:      connect.DnsLookupSourceResolver,
		}})
	}
	for range maxCount + 1 {
		epoch()
	}
	if device.dnsLookups.count != maxCount {
		t.Fatalf("the window holds %d lookups, want %d", device.dnsLookups.count, maxCount)
	}
	const count = 200
	byteCount, _ := scratchDeviceAllocationsPerCall(count, epoch)
	return byteCount
}

// With no listener, a dns lookup epoch on a full window of 256 lookups
// allocates no more than on a full window of 8: no window is built for no
// one. It built the window's list each epoch, about 2 KiB at 256.
func TestDeviceLocalDnsLookupEpochDoesNotBuildAnUnwatchedWindow(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	smallByteCount := testingDnsLookupEpochByteCount(t, 8)
	largeByteCount := testingDnsLookupEpochByteCount(t, 256)
	t.Logf("a dns lookup epoch with no listener: %s at 8 lookups, %s at 256",
		scratchDeviceKib(smallByteCount), scratchDeviceKib(largeByteCount))
	// the measure's own noise
	const slackByteCount = 256
	if smallByteCount+slackByteCount < largeByteCount {
		t.Errorf("a dns lookup epoch with no listener allocates %.0f bytes at 256 lookups, %.0f at 8: it grows with the window",
			largeByteCount, smallByteCount)
	}
}
