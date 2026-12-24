package sdk

// The bounded peer identity pin store (peer_client_key_pin_store_bounded.go)
// as peers churn: a phone meets new providers for as long as it runs, and
// each verified one is pinned. The store is one fixed owner: 256 entries, one
// file of at most 128 KiB, and a 36-KiB claim on the device's transfer root,
// made once when it opens, beside which each load and commit is counted while it
// runs. A new peer in a full store evicts the least recent one.
//
// TestBoundedPeerPinStoreFullStoreAdmitsNewPeerAndEvictsLeastRecent pins the
// first eviction and its order, and TestBoundedPeerPinStoreLoadAllocationEnvelope
// the claim and the count against what a full load allocates. This test drives the store
// with many times its capacity in new peers and holds every measure to the
// fixed bound.

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"unsafe"
)

// Peers past the store's capacity, 1, 2 and 4 times over: the entries, the
// root claim, the file and the directory stay at the store's fixed bound, and
// every peer past the first 256 evicts exactly one. After a restart the store
// loads at the same bound.
func TestMemoryBoundPeerPinStoreEntriesAndBytesStayCappedAsPeersChurn(t *testing.T) {
	state, budget := pinStoreTestOwner(t)
	store, err := newBoundedPeerClientKeyPinStore(state, nil, budget)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	// the signed history a required session sets before its first pin
	store.SetSignedHistorySeen()

	check := func(store *boundedPeerClientKeyPinStore, admitted int) {
		t.Helper()
		stats := store.Stats()
		wantPeers := min(admitted, peerPinStoreMaxPeerCount)
		wantEvictions := uint64(max(0, admitted-peerPinStoreMaxPeerCount))
		if stats.PeerCount != wantPeers || stats.Evictions != wantEvictions {
			t.Fatalf("after %d peers the store holds %d (want %d) with %d evictions (want %d)",
				admitted, stats.PeerCount, wantPeers, stats.Evictions, wantEvictions)
		}
		if used, counted := budget.UsedByteCount(), budget.CountedByteCount(); used != peerPinStoreMemoryByteCount || counted != 0 {
			t.Fatalf("after %d peers the store claims %d of the root and counts %d, want its fixed %d and nothing between commits",
				admitted, used, counted, peerPinStoreMemoryByteCount)
		}
		info, err := os.Stat(store.path)
		if err != nil || peerPinStoreMaxFileByteCount < info.Size() {
			t.Fatalf("after %d peers the pin file is %v (%v), want at most %d bytes", admitted, info, err, peerPinStoreMaxFileByteCount)
		}
		// no staged copy outlives its commit
		entries, err := os.ReadDir(state.localStorageDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if name := entry.Name(); name != peerClientKeyPinsFileName && strings.HasPrefix(name, peerClientKeyPinsFileName) {
				t.Fatalf("after %d peers the store left %q beside its file", admitted, name)
			}
		}
	}

	admitted := 0
	for _, capacities := range []int{1, 2, 4} {
		for admitted < capacities*peerPinStoreMaxPeerCount {
			admitBoundedPin(t, store, admitted)
			admitted += 1
		}
		check(store, admitted)
		// the newest peer is pinned, and the peer a full capacity before it is
		// already gone
		requireBoundedPinned(t, store, admitted-1, true)
		if peerPinStoreMaxPeerCount < admitted {
			requireBoundedPinned(t, store, admitted-peerPinStoreMaxPeerCount-1, false)
		}
	}

	store.Close()
	if used := budget.UsedByteCount(); used != 0 {
		t.Fatalf("a closed store still claims %d of the root", used)
	}
	restored, err := newBoundedPeerClientKeyPinStore(state, nil, budget)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restored.Close)
	if stats := restored.Stats(); stats.PeerCount != peerPinStoreMaxPeerCount || budget.UsedByteCount() != peerPinStoreMemoryByteCount {
		t.Fatalf("after %d peers a restart loads %d pins claiming %d", admitted, stats.PeerCount, budget.UsedByteCount())
	}
	t.Logf("%d peers through a %d-entry store: the file stays under %d bytes and the claim at %d", admitted,
		peerPinStoreMaxPeerCount, peerPinStoreMaxFileByteCount, peerPinStoreMemoryByteCount)
}

// What an open store keeps between its loads and commits, in a fresh
// process: its entries and nothing sized by the file. A device opens one at
// construction, before it has met any peer, so on main its 129-KiB file
// buffer was 160 KiB kept from the start, beside a claim that already covers
// the load's and the commit's input and output while they run. Opened with
// no pins and with a full file of 256, and after a commit, the store keeps
// (what its close frees) at most its entries and a page of slack, and no more
// than it claims of the root.
func TestMemoryBoundPeerPinStoreKeepsOnlyItsEntriesBetweenLoadsAndCommits(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	entriesByteCount := int64(unsafe.Sizeof(boundedPeerPinData{}.entries))
	// the heap's size class above the entries, and a page
	const slackByteCount = 8 * 1024
	keptBound := entriesByteCount + slackByteCount
	liveHeap := func() int64 {
		runtime.GC()
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return int64(stats.HeapAlloc)
	}
	for _, pinCount := range []int{0, peerPinStoreMaxPeerCount} {
		state, budget := pinStoreTestOwner(t)
		if 0 < pinCount {
			seedBoundedPins(t, state, pinCount)
		}
		store, err := newBoundedPeerClientKeyPinStore(state, nil, budget)
		if err != nil {
			t.Fatal(err)
		}
		opened := liveHeap()
		peer, pin := testBoundedPin(pinCount + 1)
		if err := store.CommitPeerClientKeyPin(peer, pin); err != nil {
			t.Fatal(err)
		}
		committed := liveHeap()
		store.Close()
		closed := liveHeap()
		t.Logf("%d pins: the open store keeps %d bytes, %d after a commit (entries %d)",
			pinCount, opened-closed, committed-closed, entriesByteCount)
		if keptBound < opened-closed {
			t.Errorf("a store opened with %d pins keeps %d bytes, past its entries' %d and %d of slack",
				pinCount, opened-closed, entriesByteCount, slackByteCount)
		}
		if keptBound < committed-closed {
			t.Errorf("a store of %d pins keeps %d bytes after a commit, past its entries' %d and %d of slack",
				pinCount, committed-closed, entriesByteCount, slackByteCount)
		}
		if kept := max(opened-closed, committed-closed); peerPinStoreMemoryByteCount < kept {
			t.Errorf("a store of %d pins keeps %d bytes and claims only %d of the root", pinCount, kept, peerPinStoreMemoryByteCount)
		}
	}
}
