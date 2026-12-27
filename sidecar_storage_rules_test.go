//go:build !ios_extension && (!js || sidecar_page)

package sdk

// What the storage's status means, ported from Android's
// StoragePresentationTest and StorageSyncStatusPresentationTest.

import (
	"reflect"
	"slices"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A status, with what change makes of it.
func testStorageStatus(mode string, change func(status *SidecarStorageStatus)) *SidecarStorageStatus {
	status := &SidecarStorageStatus{Mode: mode}
	switch mode {
	case SidecarStorageStoreIsland:
		status.Holder = "fixture-phone"
		status.HolderThis = true
		status.HolderReachable = true
	case SidecarStorageStoreNetwork:
		status.Holder = "fixture-store"
	}
	if change != nil {
		change(status)
	}
	return status
}

func testNetworkStatus(change func(status *SidecarStorageStatus)) *SidecarStorageStatus {
	return testStorageStatus(SidecarStorageStoreNetwork, change)
}

// Until api told the plan, the core's own rules read hosted. The page says nothing then, or a free network would read that
// it has a hosted copy.
func TestSidecarStorageWhereWaitsForThePlan(t *testing.T) {
	state := &sidecar.SidecarStorageState{Mode: "hosted", ModeUnknown: true}
	if where := sidecarStorageWhereOf(sidecarStorageStatusOf(state)); where != nil {
		t.Errorf("no plan known, and the page says %+v", where)
	}
	state.ModeUnknown = false
	if where := sidecarStorageWhereOf(sidecarStorageStatusOf(state)); where == nil || where.Id != SidecarStorageWhereHosted {
		t.Errorf("a hosted plan: %+v", where)
	}
}

func TestSidecarStorageWhere(t *testing.T) {
	for name, test := range map[string]struct {
		status *SidecarStorageStatus
		where  SidecarStorageWhere
	}{
		"each device its own": {
			testStorageStatus(SidecarStorageStoreIsland, nil),
			SidecarStorageWhere{Id: SidecarStorageWhereIsland, HolderThis: true, HolderReachable: true},
		},
		"a store indexer": {
			testNetworkStatus(func(status *SidecarStorageStatus) { status.Holder = "\u202efixture\nstore\u202c" }),
			SidecarStorageWhere{Id: SidecarStorageWhereIndexer, HolderName: "fixture store"},
		},
		"a store indexer that nobody asked yet": {
			testNetworkStatus(func(status *SidecarStorageStatus) { status.HolderUnasked = true }),
			SidecarStorageWhere{Id: SidecarStorageWhereIndexer, HolderName: "fixture-store", HolderReachable: true},
		},
		"a VM in the person's cloud": {
			testNetworkStatus(func(status *SidecarStorageStatus) {
				status.HolderCloud, status.HolderAccount = "gcp", "fixture-project"
			}),
			SidecarStorageWhere{Id: SidecarStorageWhereCloudVm, HolderName: "fixture-store", CloudId: "gcp", AccountName: "fixture-project"},
		},
		"a provider's enclave whose balance ran out": {
			testNetworkStatus(func(status *SidecarStorageStatus) {
				status.HolderEnclave, status.HolderProvider, status.HolderEndMillis = true, "fixture-provider", 1_700_000_000_000
			}),
			SidecarStorageWhere{Id: SidecarStorageWhereProviderEnclave, HolderName: "fixture-store", ProviderName: "fixture-provider", EndsAtMillis: 1_700_000_000_000},
		},
		"a confidential VM in the person's cloud": {
			testNetworkStatus(func(status *SidecarStorageStatus) {
				status.Holder, status.HolderEnclave, status.HolderCloud, status.HolderAccount = "", true, "aws", "fixture-account"
			}),
			SidecarStorageWhere{Id: SidecarStorageWhereCloudEnclave, CloudId: "aws", AccountName: "fixture-account"},
		},
		"hosted, with a date that belongs to nothing": {
			testStorageStatus(SidecarStorageStoreHosted, func(status *SidecarStorageStatus) { status.GraceEndMillis = 5 }),
			SidecarStorageWhere{Id: SidecarStorageWhereHosted},
		},
		"hosted after a plan ended": {
			testStorageStatus(SidecarStorageStoreHosted, func(status *SidecarStorageStatus) { status.GraceKind, status.GraceEndMillis = "lapse", 9 }),
			SidecarStorageWhere{Id: SidecarStorageWhereHosted, GraceId: "lapse", GraceEndsAtMillis: 9},
		},
	} {
		if where := sidecarStorageWhereOf(test.status); where == nil || !reflect.DeepEqual(*where, test.where) {
			t.Errorf("%s: %+v", name, where)
		}
	}
}

// The sentence has no hole in it.
func TestSidecarStorageWhereNamesNoHolderItWasNotGiven(t *testing.T) {
	for name, status := range map[string]*SidecarStorageStatus{
		"nothing":               nil,
		"a mode no one knows":   testStorageStatus("cluster", nil),
		"no name":               testNetworkStatus(func(status *SidecarStorageStatus) { status.Holder = "" }),
		"a name of marks alone": testNetworkStatus(func(status *SidecarStorageStatus) { status.Holder = " \u202e\u2066 " }),
		"a cloud no one knows": testNetworkStatus(func(status *SidecarStorageStatus) {
			status.HolderCloud, status.HolderAccount = "azure", "fixture-project"
		}),
		"a cloud with no account":  testNetworkStatus(func(status *SidecarStorageStatus) { status.HolderCloud = "gcp" }),
		"an enclave of no one":     testNetworkStatus(func(status *SidecarStorageStatus) { status.HolderEnclave = true }),
		"an enclave of no account": testNetworkStatus(func(status *SidecarStorageStatus) { status.HolderEnclave, status.HolderCloud = true, "gcp" }),
	} {
		if where := sidecarStorageWhereOf(status); where != nil {
			t.Errorf("%s: %+v", name, *where)
		}
	}
}

func TestSidecarStorageCapChoices(t *testing.T) {
	const gigabyte = 1_000_000_000
	for name, test := range map[string]struct {
		cap, disk int64
		choices   []int64
	}{
		"no cap, a small disk":       {0, 12 * gigabyte, []int64{0, 1 * gigabyte, 2 * gigabyte, 5 * gigabyte, 10 * gigabyte}},
		"a cap of its own":           {3 * gigabyte, 5 * gigabyte, []int64{0, 1 * gigabyte, 2 * gigabyte, 3 * gigabyte, 5 * gigabyte}},
		"one of the sizes, once":     {2 * gigabyte, 2 * gigabyte, []int64{0, 1 * gigabyte, 2 * gigabyte}},
		"a cap larger than its disk": {5 * gigabyte, 2 * gigabyte, []int64{0, 1 * gigabyte, 2 * gigabyte, 5 * gigabyte}},
		"a disk with room for none":  {0, 100, []int64{0}},
		"a phone's cache, its disk not known": {2 << 30, 0, []int64{
			0, 1 * gigabyte, 2 * gigabyte, 2 << 30, 5 * gigabyte, 10 * gigabyte, 20 * gigabyte, 50 * gigabyte, 100 * gigabyte,
			200 * gigabyte, 500 * gigabyte, 1000 * gigabyte,
		}},
	} {
		if choices := sidecarStorageCapChoices(test.cap, test.disk); !slices.Equal(choices, test.choices) {
			t.Errorf("%s: %v", name, choices)
		}
	}
}

func TestSidecarStoragePartAndCaps(t *testing.T) {
	store := sidecarStoragePartOf(testStorageStatus(SidecarStorageStoreIsland, func(status *SidecarStorageStatus) {
		status.StoreByteCount, status.DiskByteCount, status.DiskFreeByteCount, status.CacheByteCount = 10, 100, 40, 3
	}))
	connect.AssertEqual(t, *store, SidecarStoragePart{Id: SidecarStoragePartStore, UsedByteCount: 10, DiskByteCount: 100, DiskFreeByteCount: 40, CapChoices: store.CapChoices})
	connect.AssertEqual(t, store.capEffect(0), SidecarStorageCapFits)
	connect.AssertEqual(t, store.capEffect(11), SidecarStorageCapFits)
	connect.AssertEqual(t, store.capEffect(10), SidecarStorageCapRefuses)

	cache := sidecarStoragePartOf(testNetworkStatus(func(status *SidecarStorageStatus) {
		status.StoreByteCount, status.CacheByteCount, status.CacheCapByteCount = 10, 5, 2048
	}))
	connect.AssertEqual(t, *cache, SidecarStoragePart{Id: SidecarStoragePartCache, UsedByteCount: 5, CapByteCount: 2048, CapChoices: cache.CapChoices, HasUsualCap: true})
	// its usual size is a choice of a cache alone, and nothing is said of what it leaves out
	connect.AssertEqual(t, []bool{cache.takesCap(SidecarStorageCapUsual), store.takesCap(SidecarStorageCapUsual), cache.takesCap(-2), store.takesCap(0)}, []bool{true, false, false, true})
	connect.AssertEqual(t, cache.capEffect(SidecarStorageCapUsual), SidecarStorageCapFits)
	connect.AssertEqual(t, cache.CapChoices.getAll()[:3], []int64{0, 2048, 1_000_000_000})
	connect.AssertEqual(t, cache.capEffect(5), SidecarStorageCapLetsGo)

	holder := sidecarStoragePartOf(testNetworkStatus(func(status *SidecarStorageStatus) { status.HolderThis = true }))
	connect.AssertEqual(t, holder.Id, SidecarStoragePartStore)
	for name, status := range map[string]*SidecarStorageStatus{
		"nothing":              nil,
		"the hosted store":     testStorageStatus(SidecarStorageStoreHosted, func(status *SidecarStorageStatus) { status.HolderThis = true }),
		"another one's island": testStorageStatus(SidecarStorageStoreIsland, func(status *SidecarStorageStatus) { status.HolderThis = false }),
	} {
		if part := sidecarStoragePartOf(status); part != nil {
			t.Errorf("%s: %+v", name, *part)
		}
	}
}

func TestSidecarStorageSync(t *testing.T) {
	for name, test := range map[string]struct {
		change func(status *SidecarStorageStatus)
		sync   SidecarStorageSync
	}{
		"changes wait": {
			func(status *SidecarStorageStatus) { status.HolderReachable, status.QueuedCount = true, 12 },
			SidecarStorageSync{StateId: SidecarStorageSyncWaiting, HolderName: "fixture-store", QueuedCount: 12},
		},
		"changes wait for room": {
			func(status *SidecarStorageStatus) {
				status.HolderReachable, status.QueuedCount, status.QueueWaitsId = true, 12, SidecarStorageWaitsFull
			},
			SidecarStorageSync{StateId: SidecarStorageSyncWaiting, HolderName: "fixture-store", QueuedCount: 12, WaitsId: SidecarStorageWaitsFull},
		},
		"it is away, and was full": {
			func(status *SidecarStorageStatus) {
				status.QueuedCount, status.QueueWaitsId = 12, SidecarStorageWaitsFull
			},
			SidecarStorageSync{StateId: SidecarStorageSyncOffline, HolderName: "fixture-store", QueuedCount: 12},
		},
		"it is away with changes": {
			func(status *SidecarStorageStatus) { status.QueuedCount = 12 },
			SidecarStorageSync{StateId: SidecarStorageSyncOffline, HolderName: "fixture-store", QueuedCount: 12},
		},
		"it is away": {
			func(status *SidecarStorageStatus) { status.Holder = " \u202efixture\u202c\nholder\u2069 " },
			SidecarStorageSync{StateId: SidecarStorageSyncOffline, HolderName: "fixture holder"},
		},
	} {
		if sync := sidecarStorageSyncOf(testNetworkStatus(test.change)); sync == nil || *sync != test.sync {
			t.Errorf("%s: %+v", name, sync)
		}
	}
	queued := func(status *SidecarStorageStatus) { status.QueuedCount = 3 }
	for name, status := range map[string]*SidecarStorageStatus{
		"nothing":               nil,
		"it is there, no queue": testNetworkStatus(func(status *SidecarStorageStatus) { status.HolderReachable = true }),
		"a count below none":    testNetworkStatus(func(status *SidecarStorageStatus) { status.QueuedCount = -1 }),
		"no name":               testNetworkStatus(func(status *SidecarStorageStatus) { status.Holder = " \t " }),
		"this one holds it":     testNetworkStatus(func(status *SidecarStorageStatus) { status.HolderThis, status.QueuedCount = true, 3 }),
		"an island":             testStorageStatus(SidecarStorageStoreIsland, queued),
		"hosted":                testStorageStatus(SidecarStorageStoreHosted, queued),
		// this device moves to that store and has no connection to it yet
		"it moves":             testNetworkStatus(func(status *SidecarStorageStatus) { status.Switching, status.QueuedCount = true, 3 }),
		"it moves, no queue":   testNetworkStatus(func(status *SidecarStorageStatus) { status.Switching = true }),
		"its move has to wait": testNetworkStatus(func(status *SidecarStorageStatus) { status.Switching, status.SwitchingWaits = true, true }),
	} {
		if sync := sidecarStorageSyncOf(status); sync != nil {
			t.Errorf("%s: %+v", name, *sync)
		}
	}
	// changes for a store that answers wait as ever
	waiting := func(status *SidecarStorageStatus) {
		status.Switching, status.HolderReachable, status.QueuedCount = true, true, 3
	}
	if sync := sidecarStorageSyncOf(testNetworkStatus(waiting)); sync == nil || sync.StateId != SidecarStorageSyncWaiting {
		t.Errorf("while it moves, with the store there: %+v", sync)
	}
}

func TestSidecarStorageMoving(t *testing.T) {
	for name, test := range map[string]struct {
		change func(status *SidecarStorageStatus)
		moving SidecarStorageMoving
	}{
		"it moves": {
			func(status *SidecarStorageStatus) { status.Switching = true },
			SidecarStorageMoving{StateId: "storage_moving"},
		},
		"the last writes are answered first": {
			func(status *SidecarStorageStatus) { status.Switching, status.FinishingWrites = true, true },
			SidecarStorageMoving{StateId: "storage_finishing_writes"},
		},
		"the store's device is away": {
			func(status *SidecarStorageStatus) {
				status.Switching, status.SwitchingWaits, status.FinishingWrites, status.Holder = true, true, true, " \u202efixture\u202c\nholder\u2069 "
			},
			SidecarStorageMoving{StateId: "storage_moving_waits", HolderName: "fixture holder"},
		},
		"and has no name": {
			func(status *SidecarStorageStatus) {
				status.Switching, status.SwitchingWaits, status.Holder = true, true, " \t "
			},
			SidecarStorageMoving{StateId: "storage_moving_waits_unnamed"},
		},
	} {
		if moving := sidecarStorageMovingOf(testNetworkStatus(test.change)); moving == nil || *moving != test.moving {
			t.Errorf("%s: %+v", name, moving)
		}
	}
	// a wait of a move that is over says nothing
	over := testNetworkStatus(func(status *SidecarStorageStatus) { status.SwitchingWaits, status.FinishingWrites = true, true })
	if moving := sidecarStorageMovingOf(over); moving != nil || sidecarStorageMovingOf(nil) != nil {
		t.Errorf("with no move: %+v", moving)
	}
}

// A device that goes on with its own storage says why, by the core's own names; an app that is older than its core says
// nothing of a name that it doesn't know.
func TestSidecarStorageApart(t *testing.T) {
	for apart, want := range map[string]string{
		sidecar.StorageApartKeeps: SidecarStorageApartKeeps, sidecar.StorageApartOutside: SidecarStorageApartOutside,
		"": "", "a later one": "",
	} {
		status := sidecarStorageStatusOf(&sidecar.SidecarStorageState{Mode: "island", Apart: apart})
		if got := sidecarStorageApartOf(status); got != want {
			t.Errorf("%q is shown as %q", apart, got)
		}
		status.Switching = true
		if got := sidecarStorageApartOf(status); got != "" {
			t.Errorf("%q is shown as %q while the storage moves", apart, got)
		}
	}
	if got := sidecarStorageApartOf(nil); got != "" {
		t.Errorf("with no status: %q", got)
	}
}

func TestSidecarStorageFullHolder(t *testing.T) {
	full := func(status *SidecarStorageStatus) { status.Full = true }
	connect.AssertEqual(t, sidecarStorageFullHolder(testNetworkStatus(full)), "fixture-store")
	connect.AssertEqual(t, sidecarStorageFullHolder(testNetworkStatus(nil)), "")
	connect.AssertEqual(t, sidecarStorageFullHolder(testStorageStatus(SidecarStorageStoreHosted, full)), "")
	connect.AssertEqual(t, sidecarStorageFullHolder(nil), "")
}
