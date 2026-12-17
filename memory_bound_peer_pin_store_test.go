package sdk

// The bounded peer identity pin store (peer_client_key_pin_store_bounded.go)
// as peers churn: a phone meets new providers for as long as it runs, and
// each verified one is pinned. The store is one fixed owner: 256 entries, one
// file of at most 128 KiB, and a 1-MiB claim on the device's transfer root,
// made once when it opens. A new peer in a full store evicts the least recent
// one.
//
// TestBoundedPeerPinStoreFullStoreAdmitsNewPeerAndEvictsLeastRecent pins the
// first eviction and its order, and TestBoundedPeerPinStoreLoadAllocationEnvelope
// the claim against what a full load allocates. This test drives the store
// with many times its capacity in new peers and holds every measure to the
// fixed bound.

import (
	"os"
	"strings"
	"testing"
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
		if used := budget.UsedByteCount(); used != peerPinStoreMemoryByteCount {
			t.Fatalf("after %d peers the store claims %d of the root, want its fixed %d", admitted, used, peerPinStoreMemoryByteCount)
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
