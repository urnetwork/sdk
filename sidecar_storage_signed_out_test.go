//go:build !ios_extension && !sidecar_http && !js && !ios && !android && !windows

package sdk

import (
	"context"
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The page of a removed device shows where the storage is and exports it. It has nothing else of the network, and nothing
// that a caller asks of it changes the storage.
func TestSidecarSignedOutStorageShowsTheExportAlone(t *testing.T) {
	keeps := func(change func(status *SidecarStorageStatus)) *sidecarStorageReading {
		reading := testNetworkReading(func(status *SidecarStorageStatus) {
			status.HolderThis, status.Holder, status.Apart = true, "Desk", SidecarStorageApartSignedOut
			status.StoreByteCount, status.CapByteCount, status.PairedCount, status.QueuedCount = 10, 20, 2, 3
			status.CopiesOffered, status.CanMoveHome, status.ConflictCount = true, true, 1
			if change != nil {
				change(status)
			}
		})
		reading.canPair, reading.backup, reading.unreadPartIds = true, &SidecarStorageBackup{On: true}, []string{sidecarStoragePartPairings}
		return reading
	}
	testStoragePageShown(t, keeps(nil), func(t *testing.T, page *testStoragePage) {
		// an ordinary page of the same storage has all of it
		connect.AssertEqual(t, page.settled().Part != nil, true)
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testStoragePageSource{value: keeps(nil), owner: true, result: &SidecarResult{Ok: true}}
		member := &testShownMember{}
		page := newSidecarStorageViewController(ownerCtx, member, &sidecarSignedOutStorageSource{sidecarStorageViewSource: source}, defaultSidecarViewSettings())
		defer page.Close()
		page.Start()
		sidecarViewSettle()
		snapshot := page.GetSnapshot()
		connect.AssertEqual(t, snapshot.ApartId, SidecarStorageApartSignedOut)
		connect.AssertEqual(t, snapshot.Where.HolderThis, true)
		connect.AssertEqual(t, snapshot.CanExport, true)
		connect.AssertEqual(t, snapshot.Part == nil && snapshot.Backup == nil && snapshot.Moving == nil && snapshot.PlanEnd == nil, true)
		connect.AssertEqual(t, snapshot.CanPair || snapshot.CanBringBack || snapshot.CanKeepCopies || snapshot.CanChooseIndexer ||
			snapshot.CanMoveToDevice || snapshot.CanMoveToHosted || snapshot.CanMoveHome, false)
		connect.AssertEqual(t, snapshot.PairedCount+snapshot.ConflictCount+snapshot.CopyCount, int64(0))
		connect.AssertEqual(t, snapshot.UnreadPartIds.Len(), 0)
		connect.AssertEqual(t, snapshot.Repositories.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.Repositories.Rows.Len(), 0)

		page.SaveCap(SidecarStoragePartStore, 0)
		page.SetBackupOn(false)
		page.MakeRepository("notes", false)
		page.SetRepositoryKeptOffline("key", true)
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.acts), 0)
		page.StartExport("folder")
		sidecarViewSettle()
		connect.AssertEqual(t, source.acts, []string{"export folder"})
		connect.AssertEqual(t, page.GetSnapshot().Export.StateId, SidecarStorageExportRunning)

		// once this device keeps none, as after its sign-out, there is no page
		source.show(testNetworkReading(nil), nil)
		sidecarViewSettle()
		snapshot = page.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.CanExport || snapshot.ApartId != "" || snapshot.Where != nil, false)
	})
}

// A computer that is out of the network and keeps its storage: the app gets the storage's page and no Sidecar, for the person
// whose device it was, until that storage is gone or somebody else signs in.
func TestSidecarDaemonOpensASignedOutStorage(t *testing.T) {
	for _, c := range []struct {
		name   string
		state  string
		why    string
		reason string
	}{
		{"removed by the network's log", "revoked", "signed", SidecarDaemonReasonRevoked},
		{"refused by our servers", "unenrolled", "refused", SidecarDaemonReasonNotPaired},
	} {
		t.Run(c.name, func(t *testing.T) { testSidecarDaemonSignedOutStorage(t, c.state, c.why, c.reason) })
	}
}

func testSidecarDaemonSignedOutStorage(t *testing.T, state string, why string, reason string) {
	api := testingSidecarDaemonApi(t)
	networkId, ok := credentialNetworkId(api.GetByJwt())
	if !ok {
		t.Fatal("the device's client names no network")
	}
	func() {
		api.mutex.Lock()
		defer api.mutex.Unlock()
		// the account's sign-in of the client's own person, whom the page asks for: the one that the api comes with names nobody
		api.networkByJwt = credentialTestJwt(t, gojwt.MapClaims{"network_id": networkId.String(), "user_id": credentialTestUserId})
	}()
	test := newTestingSidecarDaemon(t, api, nil)
	defer test.close()
	apart := SidecarStorageApartSignedOut
	test.daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodStorageStatus {
			return nil, nil, false
		}
		return &sidecar.DaemonStorageReply{Storage: sidecar.NewDaemonStorageState(&sidecar.SidecarStorageState{
			Mode: "network", HolderThis: true, Holder: "Desk", Apart: apart,
		})}, nil, true
	}
	keeps := func(value string) {
		test.daemon.stateLock.Lock()
		defer test.daemon.stateLock.Unlock()
		apart = value
	}
	told := func(what string, signedOut bool) {
		t.Helper()
		snapshot := test.until(what, func(snapshot *SidecarDaemonSnapshot) bool {
			return snapshot.Reason == reason && snapshot.SignedOutStorage == signedOut
		})
		if snapshot.State != SidecarDaemonStateUnavailable || test.hold.GetSidecar() != nil {
			t.Fatalf("%s: a Sidecar of a network it is out of: %+v", what, snapshot)
		}
	}
	test.daemon.set(state, why, 1)
	test.daemon.start()
	test.hold.start()
	told("the storage it keeps", true)

	page := test.hold.OpenSignedOutStorageViewController(test.api)
	if page == nil {
		t.Fatal("no page for the storage it keeps")
	}
	defer page.Close()
	page.Start()
	test.eventually("the page", func() bool {
		snapshot := page.GetSnapshot()
		return snapshot.Read.State == SidecarReadContent && snapshot.ApartId == SidecarStorageApartSignedOut && snapshot.CanExport && snapshot.Part == nil
	})
	owner := func() *Sidecar {
		test.hold.stateLock.Lock()
		defer test.hold.stateLock.Unlock()
		return test.hold.signedOut.owner
	}()
	// every other page asks for this member, who has none there
	if newSidecarViewMember(owner, test.api).current() || !newSidecarViewRemovedMember(owner, test.api).current() {
		t.Fatal("a removed device's member has more than its storage")
	}

	// the looks go on, and the page stays
	_, before := test.daemon.loudAndQuiet(sidecarControlMethodStatus)
	test.eventually("more looks", func() bool {
		_, quiet := test.daemon.loudAndQuiet(sidecarControlMethodStatus)
		return before+3 <= quiet
	})
	if page.GetSnapshot().Read.State != SidecarReadContent {
		t.Fatalf("a look ended the page: %+v", page.GetSnapshot().Read)
	}

	keeps("")
	told("nothing kept", false)
	test.eventually("its page ends", func() bool { return page.GetSnapshot().Read.State == SidecarReadNotAllowed })
	if test.hold.OpenSignedOutStorageViewController(test.api) != nil {
		t.Fatal("a page for a storage that isn't there")
	}

	keeps(SidecarStorageApartSignedOut)
	told("it keeps one again", true)
	test.api.SetByJwt(testingNetworkMenuClientToken(t, NewId()))
	if test.hold.OpenSignedOutStorageViewController(test.api) != nil {
		t.Fatal("another person's sign-in opened it")
	}
	test.until("another person", func(snapshot *SidecarDaemonSnapshot) bool { return !snapshot.SignedOutStorage })
}
