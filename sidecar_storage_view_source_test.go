//go:build !ios_extension && !js

package sdk

// What Account > Storage and Paired devices read from Storage(), over a backend
// in memory and over a core.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// A storage over backend that has read every part.
func readTestStorage(t *testing.T, backend *testStorageBackend) *SidecarStorage {
	t.Helper()
	storage := newTestStorage(t, backend, nil)
	refreshTestStorage(t, storage)
	return storage
}

func refreshTestStorage(t *testing.T, storage *SidecarStorage) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testSidecarTimeout)
	defer cancel()
	if err := storage.refresh(ctx); err != nil {
		t.Fatal(err)
	}
}

// The backup is of the store that this phone holds, and is said to be on only once the
// phone's backup took it.
func TestSidecarStorageViewReadsTheBackup(t *testing.T) {
	backend := newTestStorageBackend()
	storage := readTestStorage(t, backend)
	reading := sidecarStorageReadingOf(storage.view())
	connect.AssertEqual(t, reading.backup == nil, true)
	connect.AssertEqual(t, reading.canPair, true)

	storage.phone = true
	storage.storeRoot = func() string { return "/state/store/network" }
	host := &testStorageBackupHost{code: 1}
	storage.SetBackupHost(host)
	connect.AssertEqual(t, *sidecarStorageReadingOf(storage.view()).backup, SidecarStorageBackup{On: true})
	host.setCode(0)
	storage.SetBackupHost(host)
	connect.AssertEqual(t, *sidecarStorageReadingOf(storage.view()).backup, SidecarStorageBackup{On: true, Applied: true})

	// it gives its island to the store indexer it named, and holds it until then
	storage.applyStatus(&SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "phone", HolderThis: true, Backup: true})
	connect.AssertEqual(t, sidecarStorageReadingOf(storage.view()).backup.On, true)
	storage.applyStatus(&SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "phone", HolderThis: true, Backup: true, Clearable: true})
	connect.AssertEqual(t, sidecarStorageReadingOf(storage.view()).backup == nil, true)

	storage.applyStatus(&SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "nas"})
	reading = sidecarStorageReadingOf(storage.view())
	connect.AssertEqual(t, reading.backup == nil, true)
	connect.AssertEqual(t, reading.canPair, false)

	// the phone gives its island to the store that the network named, and holds it still
	storage.applyStatus(&SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, HolderThis: true, Backup: true})
	connect.AssertEqual(t, sidecarStorageReadingOf(storage.view()).backup != nil, true)
}

// A part that does not read is named, and what it said before stays.
func TestSidecarStorageViewReadsWhatIsUnread(t *testing.T) {
	backend := newTestStorageBackend()
	storage := readTestStorage(t, backend)
	backend.setErr("status", &sidecarStorageRefusal{code: SidecarCodeUnavailable, message: "why"})
	backend.setErr("migrations", errSidecarRemoteOffline)
	refreshTestStorage(t, storage)
	view := storage.view()
	reading := sidecarStorageReadingOf(view)
	connect.AssertEqual(t, reading.unreadPartIds, []string{sidecarStoragePartStatus, sidecarStoragePartMigrations})
	connect.AssertEqual(t, reading.status.Holder, "phone")
	connect.AssertEqual(t, reading.canPair, false)
	connect.AssertEqual(t, sidecarIsOffline(view.readError(sidecarStoragePartMigrations)), true)
	connect.AssertEqual(t, sidecarIsOffline(view.readError(sidecarStoragePartStatus)), false)
	connect.AssertEqual(t, view.readError(sidecarStoragePartPairings) == nil, true)
}

// A store that is no island has no pairings to list, which is an answer: every new network's is hosted.
func TestSidecarStorageViewTakesRefusedPairingsForNone(t *testing.T) {
	for _, mode := range []string{SidecarStorageStoreHosted, SidecarStorageStoreNetwork} {
		backend := newTestStorageBackend()
		backend.setStatus(&SidecarStorageStatus{Mode: mode})
		backend.setErr("pairings", &sidecarStorageRefusal{code: sidecarStorageRefused, message: "a hosted network pairs no islands"})
		storage := readTestStorage(t, backend)
		view := storage.view()
		connect.AssertEqual(t, len(sidecarStorageReadingOf(view).unreadPartIds), 0)
		connect.AssertEqual(t, view.readError(sidecarStoragePartPairings) == nil, true)
		connect.AssertEqual(t, sidecarPairingReadingOf(view).reasonId, map[string]string{
			SidecarStorageStoreHosted: SidecarPairingReasonHosted, SidecarStorageStoreNetwork: SidecarPairingReasonIndexer,
		}[mode])

		// a fault is none, whatever the store
		backend.setErr("pairings", errSidecarRemoteOffline)
		refreshTestStorage(t, storage)
		view = storage.view()
		connect.AssertEqual(t, sidecarStorageReadingOf(view).unreadPartIds, []string{sidecarStoragePartPairings})
		connect.AssertEqual(t, sidecarIsOffline(view.readError(sidecarStoragePartPairings)), true)
	}
}

// The storage tells of what changed, and of nothing when a read found the same.
func TestSidecarStorageTellsOnlyOfChanges(t *testing.T) {
	backend := newTestStorageBackend()
	storage := readTestStorage(t, backend)
	listener := newTestStorageListener()
	storage.AddListener(listener)
	refreshTestStorage(t, storage)
	select {
	case <-listener.changed:
		t.Fatal("a read that found nothing new told of a change")
	default:
	}
	backend.setStatus(&SidecarStorageStatus{Mode: SidecarStorageStoreIsland, Holder: "phone", HolderThis: true, Backup: true, StoreByteCount: 1})
	refreshTestStorage(t, storage)
	listener.awaitState(t, storage, func(state *testStorageState) bool { return state.Status.StoreByteCount == 1 })
}

func TestSidecarStoragePairingReads(t *testing.T) {
	now := time.Now()
	number := sidecar.FormatSafetyNumber(strings.Repeat("0123456789", 6))
	pairing := func(name string, change func(pairing *SidecarPairing)) *SidecarPairing {
		pairing := &SidecarPairing{PairingId: NewId(), PeerId: NewId(), Peer: name, State: sidecar.IslandPairingPaired, SinceMillis: now.UnixMilli()}
		if change != nil {
			change(pairing)
		}
		return pairing
	}
	ended := func(since time.Duration, change func(pairing *SidecarPairing)) func(pairing *SidecarPairing) {
		return func(pairing *SidecarPairing) {
			pairing.State = sidecar.IslandPairingEnded
			pairing.SinceMillis = now.Add(-since).UnixMilli()
			if change != nil {
				change(pairing)
			}
		}
	}
	const week = 7 * 24 * time.Hour
	incoming := pairing("incoming", func(pairing *SidecarPairing) { pairing.State = sidecar.IslandPairingIncoming })
	again := pairing("ended before", ended(time.Hour, nil))
	backend := newTestStorageBackend()
	backend.pairingsValue = &sidecarStoragePairings{
		open: true, openUntilMillis: now.Add(time.Hour).UnixMilli(),
		pairings: []*SidecarPairing{
			again,
			pairing("ended long ago", ended(2*week, nil)),
			pairing("ended by the other", ended(2*week, func(pairing *SidecarPairing) { pairing.UnpairedByPeer = true })),
			pairing("still ending", ended(2*week, func(pairing *SidecarPairing) { pairing.HandOffPending, pairing.UnpairedByPeer = true, true })),
			pairing("paired", func(pairing *SidecarPairing) { pairing.Receiver = true }),
			pairing("b compares", func(pairing *SidecarPairing) { pairing.State, pairing.Number = sidecar.IslandPairingConfirming, number }),
			pairing("a part of a number", func(pairing *SidecarPairing) {
				pairing.State, pairing.Number = sidecar.IslandPairingConfirming, number[:23]
			}),
			incoming,
			{Peer: "of no id", State: sidecar.IslandPairingPaired},
		},
		candidates: []*SidecarDevice{
			{SidecarId: again.PeerId, Name: "ended before", State: sidecarStorageDeviceLive},
			{SidecarId: incoming.PeerId, Name: "incoming", State: sidecarStorageDeviceLive},
			{SidecarId: NewId(), Name: "new", State: sidecarStorageDeviceLive},
			{SidecarId: NewId(), Name: "revoked", State: SidecarDeviceRevoked},
		},
	}
	storage := readTestStorage(t, backend)
	reading := sidecarPairingReadingOf(storage.view())
	lines := []string{}
	for _, row := range reading.rows {
		lines = append(lines, strings.Join([]string{row.GroupId, row.DeviceName, row.ActionId}, ": "))
	}
	connect.AssertEqual(t, lines, []string{
		"waiting: a part of a number: ",
		"waiting: b compares: compare",
		"waiting: incoming: offer",
		"paired: paired: unpair",
		"candidate: ended before: offer",
		"candidate: new: offer",
		"ended: ended before: ",
		"ended: ended by the other: unpair",
		"ended: still ending: ",
	})
	connect.AssertEqual(t, len(reading.keyNumbers), 1)
	connect.AssertEqual(t, reading.keyNumbers[reading.rows[1].Key], "01234 56789 01234 56789\n01234 56789 01234 56789\n01234 56789 01234 56789")
	connect.AssertEqual(t, reading.openUntilMillis, backend.pairingsValue.openUntilMillis)
	connect.AssertEqual(t, reading.rows[3].ReceivesMail, true)
	connect.AssertEqual(t, reading.rows[7].UnpairAgain, true)
	connect.AssertEqual(t, reading.rows[8].EndingWaits, true)

	// once it closed the rows stay, and none of them is picked or compared
	func() {
		storage.stateLock.Lock()
		defer storage.stateLock.Unlock()
		storage.now = func() time.Time { return now.Add(2 * time.Hour) }
	}()
	reading = sidecarPairingReadingOf(storage.view())
	connect.AssertEqual(t, reading.openUntilMillis, int64(0))
	connect.AssertEqual(t, len(reading.keyNumbers), 0)
	for _, row := range reading.rows {
		if row.ActionId == SidecarPairingActionOffer || row.GroupId == SidecarPairingGroupCandidate {
			t.Errorf("%s is offered while pairing is closed", row.DeviceName)
		}
	}

	// pairings that did not read are shown as they were, and nothing is offered
	backend.setErr("pairings", errSidecarRemoteOffline)
	refreshTestStorage(t, storage)
	reading = sidecarPairingReadingOf(storage.view())
	connect.AssertEqual(t, reading.reasonId, SidecarPairingReasonUnread)
	connect.AssertEqual(t, reading.canPair, false)
	for _, row := range reading.rows {
		connect.AssertEqual(t, row.ActionId, SidecarPairingActionNone)
	}
}

// Why a device pairs with none.
func TestSidecarStoragePairingReadsElsewhere(t *testing.T) {
	for mode, reasonId := range map[string]string{
		SidecarStorageStoreNetwork: SidecarPairingReasonIndexer,
		SidecarStorageStoreHosted:  SidecarPairingReasonHosted,
	} {
		backend := newTestStorageBackend()
		backend.setStatus(&SidecarStorageStatus{Mode: mode, Holder: "nas"})
		reading := sidecarPairingReadingOf(readTestStorage(t, backend).view())
		connect.AssertEqual(t, reading.canPair, false)
		connect.AssertEqual(t, reading.reasonId, reasonId)
		connect.AssertEqual(t, len(reading.rows), 0)
	}
}

// The page over a core: its storage is followed, a refusal comes as an answer,
// and closed it asks nothing.
func TestSidecarStorageViewSourceOverACore(t *testing.T) {
	bare := newTestSidecarWorld(t).open(t)
	if reading, err := (&sidecarStoragePageSource{sidecarStorageCoreSource{owner: bare}, sidecarStorageRepositoriesSource{owner: bare}, sidecarStorageKeptCoreSource{owner: bare}}).reading(); reading != nil || err == nil {
		t.Errorf("a core with no storage read %v %v", reading, err)
	}

	local := openTestStorageLocal(t, newTestSidecarWorld(t))
	source := &sidecarStoragePageSource{sidecarStorageCoreSource{owner: local}, sidecarStorageRepositoriesSource{owner: local}, sidecarStorageKeptCoreSource{owner: local}}
	ctx, cancel := context.WithTimeout(context.Background(), testSidecarTimeout)
	defer cancel()
	changed := make(chan struct{}, 1)
	source.follow(ctx, func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	<-changed
	if err := source.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	reading, err := source.reading()
	if err != nil || reading == nil || reading.status.Mode != string(local.Core().StorageStatus().ShownMode()) {
		t.Fatalf("the core's storage: %+v %v", reading, err)
	}
	// a desktop holds no island in a phone's backup
	result, err := source.setBackup(ctx, false)
	if err != nil || result.Ok || result.Code != sidecarStorageRefused {
		t.Fatalf("a desktop's backup switch: %+v %v", result, err)
	}
	pairing := &sidecarStoragePairingSource{sidecarStorageCoreSource{owner: local}}
	if result, err := pairing.offer(ctx, &SidecarStoragePairingRow{peerId: NewId().String()}); err == nil && result.Ok {
		t.Fatalf("an offer to no one: %+v", result)
	}

	end, stop := context.WithCancel(ctx)
	stop()
	if result, err := source.setCap(end, SidecarStoragePartStore, 0); err == nil {
		t.Fatalf("an act of a page that ended answered %+v", result)
	}
}
