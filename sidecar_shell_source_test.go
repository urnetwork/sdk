//go:build !ios_extension && !js

package sdk

import (
	"context"
	"sync"
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The gate reads the server's decision for one sign-in: signed out there is none to read for, and another sign-in on
// the same network is another.
func TestSidecarShellReadsTheHeldSignIn(t *testing.T) {
	api := newTestSidecarAvailabilityApi(t)
	source := &sidecarShellApiSource{api: api}
	connect.AssertEqual(t, source.signInId(), int64(0))
	if _, err := source.available(t.Context(), 0); err == nil {
		t.Fatal("read the availability signed out")
	}

	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(networkJwt)
	requests := 0
	api.setHttpGetRaw(func(_ context.Context, requestUrl string, byJwt string) ([]byte, error) {
		requests += 1
		connect.AssertEqual(t, requestUrl, "https://api.example/sidecar/availability")
		connect.AssertEqual(t, byJwt, networkJwt)
		return []byte(testSidecarAvailabilityOpen), nil
	})
	signInId := source.signInId()
	if signInId == 0 {
		t.Fatal("no sign-in is named")
	}
	available, err := source.available(t.Context(), signInId)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, available, true)
	connect.AssertEqual(t, requests, 1)

	// the same network signed in again is another sign-in, and the earlier one reads nothing
	api.SetByJwt(networkJwt)
	if source.signInId() == signInId {
		t.Fatal("a sign-in kept the id of the one before")
	}
	if _, err := source.available(t.Context(), signInId); err == nil {
		t.Fatal("read the availability for an earlier sign-in")
	}
	connect.AssertEqual(t, requests, 1)
	api.SetByJwt("")
	connect.AssertEqual(t, source.signInId(), int64(0))
}

// The two pages that say what waits use the same words, though no build of ur.io has both.
func TestSidecarShellSyncIsTheStoragesOwn(t *testing.T) {
	connect.AssertEqual(t, SidecarShellSyncWaiting, SidecarStorageSyncWaiting)
	connect.AssertEqual(t, SidecarShellSyncOffline, SidecarStorageSyncOffline)
}

// The yes is kept with the account's settings: another account's shell does not read it, and a sign-out removes it.
func TestSidecarShellKeepsItsAnswerWithTheAccount(t *testing.T) {
	storageDir := t.TempDir()
	started := func(networkId string) (*sidecarShellApiSource, *LocalState) {
		api := newTestSidecarAvailabilityApi(t)
		localState := newLocalState(t.Context(), storageDir)
		api.setSignUpStore(localState)
		api.SetByJwt(credentialTestNetworkJwt(t, networkId))
		return &sidecarShellApiSource{api: api}, localState
	}
	source, _ := started(credentialTestNetworkId)
	connect.AssertEqual(t, source.remembered(source.signInId()), false)
	source.remember(source.signInId(), true)
	connect.AssertEqual(t, source.remembered(source.signInId()), true)
	// an answer of a sign-in that is not held keeps nothing
	source.remember(source.signInId()+1, false)
	connect.AssertEqual(t, source.remembered(source.signInId()), true)

	restarted, localState := started(credentialTestNetworkId)
	connect.AssertEqual(t, restarted.remembered(restarted.signInId()), true)
	other, _ := started(connect.NewId().String())
	connect.AssertEqual(t, other.remembered(other.signInId()), false)
	// a team is one network: the yes is one person's, whatever claim names them
	signedIn := gojwt.MapClaims{"network_id": credentialTestNetworkId, "user_id": credentialTestUserId}
	for memberId, want := range map[string]bool{credentialTestUserId: true, connect.NewId().String(): false, "x": false} {
		signedIn["member_id"] = memberId
		other.api.SetByJwt(credentialTestJwt(t, signedIn))
		connect.AssertEqual(t, other.remembered(other.signInId()), want)
	}

	connect.AssertEqual(t, localState.Logout(), nil)
	connect.AssertEqual(t, restarted.remembered(restarted.signInId()), false)
	// an answer still out for the sign-in that ended
	restarted.remember(restarted.signInId(), true)
	connect.AssertEqual(t, restarted.remembered(restarted.signInId()), false)

	again, _ := started(credentialTestNetworkId)
	connect.AssertEqual(t, again.remembered(again.signInId()), false)
	again.remember(again.signInId(), true)
	again.remember(again.signInId(), false)
	connect.AssertEqual(t, again.remembered(again.signInId()), false)

	// an api with no local state remembers nothing
	bare := &sidecarShellApiSource{api: newTestSidecarAvailabilityApi(t)}
	bare.api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	bare.remember(bare.signInId(), true)
	connect.AssertEqual(t, bare.remembered(bare.signInId()), false)
}

// A desktop app keeps no sign-in to the account over a restart, only its device's client: the shell stays as it was for
// that account, and the server is asked by that client, and by the account's sign-in once the person signs in.
func TestSidecarShellGoesByTheDevicesClient(t *testing.T) {
	storageDir := t.TempDir()
	started := func(networkId string) (*sidecarShellApiSource, *LocalState) {
		api := newTestSidecarAvailabilityApi(t)
		localState := newTestSealedLocalState(t, storageDir, nil, true)
		if err := localState.SetByClientJwt(credentialTestClientJwt(t, networkId, "device")); err != nil {
			t.Fatal(err)
		}
		api.setSignUpStore(localState)
		api.restoreAuthorization(localState)
		return &sidecarShellApiSource{api: api}, localState
	}
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	source, localState := started(credentialTestNetworkId)
	clientJwt := source.api.signedIn().byJwt
	var asked []string
	source.api.setHttpGetRaw(func(_ context.Context, requestUrl string, byJwt string) ([]byte, error) {
		connect.AssertEqual(t, requestUrl, "https://api.example/sidecar/availability")
		asked = append(asked, byJwt)
		return []byte(testSidecarAvailabilityOpen), nil
	})
	signInId := source.signInId()
	if signInId == 0 {
		t.Fatal("a device's client names no sign-in")
	}
	connect.AssertEqual(t, source.remembered(signInId), false)
	available, err := source.available(t.Context(), signInId)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, available, true)
	connect.AssertEqual(t, asked, []string{clientJwt})

	connect.AssertEqual(t, source.api.keepAccountSignIn(networkJwt, localState), AccountSignInKept)
	connect.AssertEqual(t, source.signInId(), signInId)
	available, err = source.available(t.Context(), signInId)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, available, true)
	connect.AssertEqual(t, asked, []string{clientJwt, networkJwt})
	source.remember(signInId, available)

	restarted, _ := started(credentialTestNetworkId)
	connect.AssertEqual(t, restarted.remembered(restarted.signInId()), true)
	restarted.api.SetByJwt("")
	connect.AssertEqual(t, restarted.signInId(), int64(0))
	other, _ := started(credentialTestOtherNetworkId)
	connect.AssertEqual(t, other.remembered(other.signInId()), false)

	// a person who signs out while the server answers their client gets no answer
	source, _ = started(credentialTestNetworkId)
	source.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		source.api.SetByJwt("")
		return []byte(testSidecarAvailabilityOpen), nil
	})
	if available, err := source.available(t.Context(), source.signInId()); err == nil || available {
		t.Fatalf("available = %t after the sign-in ended", available)
	}
}

// The one line of ur.io's page, in place of a local state.
type testShellKeep struct {
	stateLock sync.Mutex
	account   string
}

func (self *testShellKeep) getSidecarAvailable(account string) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return account != "" && self.account == account
}

func (self *testShellKeep) setSidecarAvailable(account string, available bool) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.account = ""
	if available {
		self.account = account
	}
	return nil
}

// A page keeps the yes in its own storage, for the account that was answered.
func TestSidecarShellKeepsItsAnswerWithThePage(t *testing.T) {
	keep := &testShellKeep{}
	started := func(networkId string) *sidecarShellApiSource {
		source := &sidecarShellApiSource{api: newTestSidecarAvailabilityApi(t), keep: keep}
		source.api.SetByJwt(credentialTestNetworkJwt(t, networkId))
		return source
	}
	source := started(credentialTestNetworkId)
	connect.AssertEqual(t, source.remembered(source.signInId()), false)
	source.remember(source.signInId(), true)
	reloaded := started(credentialTestNetworkId)
	connect.AssertEqual(t, reloaded.remembered(reloaded.signInId()), true)
	other := started(connect.NewId().String())
	connect.AssertEqual(t, other.remembered(other.signInId()), false)

	// a sign-in that ended keeps nothing
	signInId := reloaded.signInId()
	reloaded.api.SetByJwt("")
	reloaded.remember(signInId, false)
	connect.AssertEqual(t, source.remembered(source.signInId()), true)
	source.remember(source.signInId(), false)
	connect.AssertEqual(t, source.remembered(source.signInId()), false)
}

func TestSidecarShellNamesItsApi(t *testing.T) {
	api := newTestSidecarAvailabilityApi(t)
	vc := api.OpenSidecarShellViewController()
	defer vc.Close()
	connect.AssertEqual(t, vc.ReadsApi(api), true)
	connect.AssertEqual(t, vc.ReadsApi(newTestSidecarAvailabilityApi(t)), false)
	connect.AssertEqual(t, vc.ReadsApi(nil), false)
}

func TestSidecarShellUnreadOf(t *testing.T) {
	count := func(count int64) *int64 { return &count }
	partial, complete := false, true
	for _, test := range []struct {
		name   string
		reply  sidecarBadgesReply
		unread sidecarShellUnread
	}{
		{"what did not read is unknown", sidecarBadgesReply{}, sidecarShellUnread{}},
		{
			"both",
			sidecarBadgesReply{BurnerUnread: count(4), BurnerUnreadComplete: &complete, SupportUnread: count(0)},
			sidecarShellUnread{burner: sidecarShellCount{known: true, count: 4}, support: sidecarShellCount{known: true}},
		},
		{
			"a count that stopped at its bound",
			sidecarBadgesReply{BurnerUnread: count(4), BurnerUnreadComplete: &partial},
			sidecarShellUnread{burner: sidecarShellCount{known: true, count: 4, partial: true}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			connect.AssertEqual(t, sidecarShellUnreadOf(&test.reply), test.unread)
		})
	}
}

func TestSidecarShellAreasOf(t *testing.T) {
	areas := sidecarShellAreasOf(&sidecar.SidecarAreasView{Areas: []*sidecar.SidecarAreaView{
		{Area: "burner", State: "open"},
		nil,
		{Area: "support", State: "off", Reason: "not_released"},
		{Area: "team", State: "not_built", Reason: "not_built"},
		{Area: "bridge", State: "half_open", Reason: "new"},
	}})
	connect.AssertEqual(t, areas, []SidecarShellArea{
		{Id: "burner", StateId: SidecarShellAreaOpen},
		{Id: "support", StateId: SidecarShellAreaOff, ReasonId: "not_released"},
		{Id: "team", StateId: SidecarShellAreaNotBuilt, ReasonId: "not_built"},
		{Id: "bridge", StateId: SidecarShellAreaUnknown, ReasonId: "new"},
	})
	// the ids Account's rows name are the core's
	for _, row := range testShellOpen.accountRows() {
		switch row.areaId {
		case "", sidecar.SidecarAreaCompute, sidecar.SidecarAreaTeam, sidecar.SidecarAreaBridge, sidecar.SidecarAreaConnectedApps, sidecar.SidecarAreaStorage:
		default:
			t.Errorf("row %s names no area: %s", row.id, row.areaId)
		}
	}
}

func TestSidecarShellBarOf(t *testing.T) {
	bar, ok := sidecarShellBarOf(`{"v":1,"kind":"moving","repos":3,"bytes":1200,"moved_bytes":400,"holder_name":"sam-phone",` +
		`"destination_name":"nas","skipped_repos":["notes"],"ends_at_millis":0}`)
	connect.AssertEqual(t, ok, true)
	connect.AssertEqual(t, bar, sidecarShellBarState{
		kindId: "moving", repoCount: 3, byteCount: 1200, movedByteCount: 400, holderName: "sam-phone", destinationName: "nas",
		skippedRepoNames: []string{"notes"},
	})
	// no answer, another format's, and what does not read each leave the bar as it was
	for _, barJson := range []string{"", `{"v":2,"kind":"none"}`, `{`} {
		_, ok := sidecarShellBarOf(barJson)
		connect.AssertEqual(t, ok, false)
	}
}

// Over a Sidecar that is not enrolled yet: its areas are read, and closing it leaves the shell with nothing to hear.
func TestSidecarShellAttachesASidecar(t *testing.T) {
	world := newTestSidecarWorld(t)
	settings := DefaultSidecarSettings()
	settings.HostClass = SidecarHostClassAndroid
	local := world.openWith(t, settings, &sidecarLocalOptions{})
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")

	owner := newSidecarShellOwner(local)
	subs := owner.listen(sidecarShellChanged{
		unread:  func(unread sidecarShellUnread) {},
		areas:   func(areas []SidecarShellArea) {},
		bar:     func() {},
		sync:    func() {},
		warning: func() {},
		update:  func() {},
	})
	defer func() {
		for _, sub := range subs {
			sub.Close()
		}
	}()
	areas, err := owner.areas(t.Context())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(areas), 8)
	if _, err := owner.unread(t.Context()); err != nil {
		t.Fatal(err)
	}
	// the storage is not there before the evs component is
	_, ok := owner.bar(t.Context())
	connect.AssertEqual(t, ok, false)
	_, ok = owner.sync(t.Context())
	connect.AssertEqual(t, ok, false)
}

func TestSidecarShellSyncOf(t *testing.T) {
	for name, c := range map[string]struct {
		status SidecarStorageStatus
		shown  SidecarShellSync
	}{
		"caught up": {
			status: SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "nas", HolderReachable: true},
			shown:  SidecarShellSync{StateId: SidecarShellSyncNone},
		},
		"waiting": {
			status: SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "nas", HolderReachable: true, QueuedCount: 12},
			shown:  SidecarShellSync{StateId: SidecarShellSyncWaiting, HolderName: "nas", QueuedCount: 12},
		},
		"out of reach": {
			status: SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "nas"},
			shown:  SidecarShellSync{StateId: SidecarShellSyncOffline, HolderName: "nas"},
		},
		"out of reach while this device moves there": {
			status: SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "nas", QueuedCount: 12, Switching: true, SwitchingWaits: true},
			shown:  SidecarShellSync{StateId: SidecarShellSyncNone},
		},
		"full elsewhere": {
			status: SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "nas", HolderReachable: true, Full: true},
			shown:  SidecarShellSync{StateId: SidecarShellSyncNone, FullHolderName: "nas"},
		},
		"full here": {
			status: SidecarStorageStatus{Mode: SidecarStorageStoreIsland, Holder: "sam-phone", HolderThis: true, Full: true},
			shown:  SidecarShellSync{StateId: SidecarShellSyncNone, FullHolderName: "sam-phone", FullHere: true},
		},
	} {
		shown, ok := sidecarShellSyncOf(&c.status)
		if !ok || shown != c.shown {
			t.Errorf("%s: %+v", name, shown)
		}
	}
	_, ok := sidecarShellSyncOf(nil)
	connect.AssertEqual(t, ok, false)
}
