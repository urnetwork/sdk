//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http

// Desktop tray from a real controller over synthetic api and daemon responses.
package sdk

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// D2 joins standing pairings by id, never by name. D3 uses the same opening
// and same network. No click or confirmation is required for these reads.
func TestNetworkMenuDesktopDaemon(t *testing.T) {
	this, bound, other, peerId := NewId(), NewId(), NewId(), NewId()
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	networkId, ok := credentialNetworkId(api.GetByJwt())
	if !ok {
		t.Fatal("missing network")
	}
	paired := testingNetworkMenuClient(bound, "Tablet", "Android", 1, true)
	paired.SidecarIds = NewIdList()
	paired.SidecarIds.Add(peerId)
	server := &testingNetworkMenuServer{clients: []*NetworkClientInfo{
		testingNetworkMenuClient(this, "Desk", "Linux", 1, true), paired,
		testingNetworkMenuClient(other, "Tablet", "Android", 1, false),
	}}
	server.install(t, api)
	daemon := newTestRemoteDaemon(t, testRemoteSocketPath(t))
	daemon.networkId = sidecar.Id(networkId)
	daemon.set("online", "", 1)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.ThreadDaemonList:
			return testingNetworkMenuThreads(t), nil, true
		case sidecarControlMethodStorageStatus:
			return &sidecar.DaemonStorageReply{Storage: sidecar.NewDaemonStorageState(&sidecar.SidecarStorageState{
				Mode: "island", HolderThis: true, Paired: 1,
			})}, nil, true
		case sidecarControlMethodStoragePairings:
			return &sidecar.DaemonStoragePairReply{Pairings: &sidecar.IslandPairings{Pairings: []*sidecar.IslandPairing{
				{PeerId: sidecar.Id(peerId.id), State: sidecar.IslandPairingPaired, DeviceName: "Old name"},
			}}}, nil, true
		case sidecarControlMethodListenersView:
			return json.RawMessage(`{"v":1,"disclosure":"acknowledged","lists":"all","devices":[{"name":"Desk","whose":"this_device","entries":[{"kind":"socket","address":"192.0.2.1:80","badge":"listed"},{"kind":"socket","address":"192.0.2.1:81","badge":"this_device_only"}]},{"name":"Tablet","whose":"own","entries":[{"kind":"tls","address":"edge.example:443","badge":"reachable"}]}]}`), nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	vc := api.openNetworkMenuWithDaemon(nil, nil, sidecarRemoteOptions{dial: sidecarDaemonSocketDial(daemon.socketPath, testRemoteDaemonVersion)})
	defer vc.Close()
	listener := newTestingNetworkMenuListener()
	defer vc.AddNetworkMenuChangeListener(listener).Close()
	if len(daemon.seen()) != 0 {
		t.Fatal("daemon read before opening")
	}
	vc.MenuOpened()
	got := listener.until(t, "missing desktop sections", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.Loaded && snapshot.ShowPairDevice && snapshot.ListenersState == NetworkMenuListenersShown && snapshot.ThreadsState == NetworkMenuThreadsReady && snapshot.ThreadAmber && snapshot.ThreadWork == 3 && snapshot.ThreadQuestions == 2
	})
	if got.ShowSyncStatus || got.ThisDevice.Paired || got.Peers.Len() != 2 ||
		!got.Peers.Get(0).Paired || got.Peers.Get(1).Paired || got.Peers.Get(0).CopyText != bound.String() ||
		got.ListenerGroups.Len() != 2 || got.ListenerGroups.Get(0).Entries.Len() != 1 ||
		got.ListenerGroups.Get(0).Entries.Get(0).CopyText != "192.0.2.1:80" ||
		got.ListenerGroups.Get(1).Entries.Len() != 1 ||
		got.ListenerGroups.Get(1).Entries.Get(0).CopyText != "edge.example:443" {
		t.Fatalf("wrong menu: %+v", got)
	}
	for _, request := range daemon.seen() {
		if request.UrConfirmed {
			t.Fatalf("confirmed %s", request.Method)
		}
		switch request.Method {
		case sidecar.ThreadDaemonList, sidecarControlMethodStorageStatus, sidecarControlMethodStoragePairings, sidecarControlMethodListenersView:
			var params sidecarControlNetworkParams
			if json.Unmarshal(request.Params, &params) != nil || params.Network != networkId.String() {
				t.Fatalf("wrong network on %s", request.Method)
			}
		}
	}
	vc.MenuClosed()
	closed := vc.GetSnapshot()
	if closed.ThreadsState != "" || closed.ThreadVersion != 0 || closed.ThreadAmber || closed.Version <= got.Version || closed.ShowPairDevice || closed.Peers.Get(0).Paired || closed.ListenerGroups.Len() != 0 || closed.ProgramsState != NetworkMenuProgramsUnavailable {
		t.Fatalf("closed menu retained daemon state: %+v", closed)
	}
}

// A desktop opens its sidecar as its token is renewed, and not once another device or network signed in meanwhile.
func TestDesktopSidecarOpensAcrossATokenRenewal(t *testing.T) {
	networkId, clientId, deviceId := sidecar.NewId().String(), NewId().String(), sidecar.NewId().String()
	tokenOf := func(user, network, client, device, issued string) string {
		t.Helper()
		signed, err := gojwt.NewWithClaims(gojwt.SigningMethodHS256, gojwt.MapClaims{
			"network_id": network, "user_id": user, "client_id": client, "device_id": device, "jti": issued,
		}).SignedString([]byte("synthetic-network-menu-key"))
		if err != nil {
			t.Fatal(err)
		}
		return signed
	}
	userId := sidecar.NewId().String()
	token := func(network, client, device, issued string) string {
		t.Helper()
		return tokenOf(userId, network, client, device, issued)
	}
	for _, c := range []struct {
		name  string
		next  string
		opens bool
	}{
		{name: "the same token", next: token(networkId, clientId, deviceId, "first"), opens: true},
		{name: "a renewed token", next: token(networkId, clientId, deviceId, "second"), opens: true},
		{name: "another client", next: token(networkId, NewId().String(), deviceId, "second")},
		{name: "another device", next: token(networkId, clientId, sidecar.NewId().String(), "second")},
		{name: "another person", next: tokenOf(sidecar.NewId().String(), networkId, clientId, deviceId, "second")},
		{name: "another network", next: token(sidecar.NewId().String(), clientId, deviceId, "second")},
		{name: "signed out", next: ""},
	} {
		api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
		holds := func(byJwt string) {
			api.mutex.Lock()
			defer api.mutex.Unlock()
			api.byJwt = byJwt
		}
		holds(token(networkId, clientId, deviceId, "first"))
		daemon := newTestRemoteDaemon(t, testRemoteSocketPath(t))
		id, err := sidecar.ParseId(networkId)
		if err != nil {
			t.Fatal(err)
		}
		daemon.networkId = id
		daemon.set("online", "", 1)
		daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
			if request.Method == sidecarControlMethodStatus {
				holds(c.next)
			}
			return nil, nil, false
		}
		daemon.start()
		app := api.openDesktopSidecar(t.Context(), nil, nil, sidecarRemoteOptions{dial: sidecarDaemonSocketDial(daemon.socketPath, testRemoteDaemonVersion)})
		opened := app != nil
		if opened {
			app.Close()
		}
		if opened != c.opens {
			t.Errorf("%s: opened %t, want %t", c.name, opened, c.opens)
		}
	}
}

// The daemon's first network can belong to a different signed-in account.
// Wait for the actual admission attempt before checking its refusal.
func TestNetworkMenuDesktopDaemonWrongNetwork(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	daemon := newTestRemoteDaemon(t, testRemoteSocketPath(t))
	daemon.set("online", "", 1)
	daemon.start()
	vc := api.openNetworkMenuWithDaemon(nil, nil, sidecarRemoteOptions{dial: sidecarDaemonSocketDial(daemon.socketPath, testRemoteDaemonVersion)})
	defer vc.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if vc.settings.openSections(ctx) != nil {
		t.Fatal("selected a different network")
	}
	if got := daemon.seenMethods(); len(got) != 1 || got[0] != "status" {
		t.Fatalf("unexpected calls: %v", got)
	}
}

// ST2's two states, absence, refused reads and a retired pairing.
func TestNetworkMenuStorageReadout(t *testing.T) {
	for _, c := range []struct {
		state string
		want  networkMenuStorage
	}{
		{state: `{"status":{"mode":"network","holder":"test store","holder_reachable":true,"queued_count":12}}`, want: networkMenuStorage{showSync: true, holder: "test store", waitingCount: 12}},
		{state: `{"status":{"mode":"network","holder":"test store","queued_count":2}}`, want: networkMenuStorage{showSync: true, offline: true, holder: "test store", waitingCount: 2}},
		{state: `{"status":{"mode":"network","holder":"test store"}}`, want: networkMenuStorage{showSync: true, offline: true, holder: "test store"}},
		{state: `{"status":{"mode":"network","holder":"test store","holder_reachable":true}}`},
		// this device moves to that store, which is no lost connection
		{state: `{"status":{"mode":"network","holder":"test store","queued_count":2,"switching":true}}`},
		{state: `{"status":{"mode":"network","holder":"test store","switching":true,"switching_waits":true}}`},
		{state: `{"status":{"mode":"network","holder":"test store","holder_reachable":true,"queued_count":2,"switching":true}}`, want: networkMenuStorage{showSync: true, holder: "test store", waitingCount: 2}},
		{state: `{"status":{"mode":"network","holder":"test store","holder_unasked":true,"queued_count":2}}`, want: networkMenuStorage{showSync: true, holder: "test store", waitingCount: 2}},
		{state: `{"status":{"mode":"network","holder":"test store","holder_unasked":true}}`},
		{state: `{"status":{"mode":"network","holder":"test store","holder_this":true}}`},
		{state: `{"status":{"mode":"hosted","holder":"test store","queued_count":1}}`},
		{state: `{"status":{"mode":"island","holder_this":true},"unavailable":[{"part":"status"}]}`},
		{state: `{"status":{"mode":"island","holder_this":true},"unavailable":[{"part":"pairings"}]}`, want: networkMenuStorage{showPair: true}},
		{state: `{"status":{"mode":"island","holder_this":true,"paired_count":1},"pairings":[{"state":"retired"}]}`, want: networkMenuStorage{showPair: true}},
		{state: `{}`},
	} {
		if got := networkMenuStorageOf(c.state); !got.equal(c.want) {
			t.Errorf("%s: %+v, want %+v", c.state, got, c.want)
		}
	}
}

// Ambiguous bindings on two pages are unusable, even if only one device
// fits on the menu. An older server carries no sidecar id.
func TestNetworkMenuBindingAmbiguity(t *testing.T) {
	id := NewId()
	list := NewNetworkClientInfoList()
	list.Add(testingNetworkMenuClient(NewId(), "Desk", "Linux", 1, true))
	for range 3 {
		row := testingNetworkMenuClient(NewId(), "Tablet", "Android", 1, false)
		row.SidecarIds = NewIdList()
		row.SidecarIds.Add(id)
		list.Add(row)
	}
	if got := networkMenuBindings(&NetworkClientsResult{Clients: list}); len(got) != 0 {
		t.Fatalf("ambiguous id accepted: %v", got)
	}
	connect.AssertEqual(t, len(networkMenuBindings(nil)), 0)
}

// D1 updates while open, clears as soon as a holder catches up, and
// never republishes the previous opening's status.
func TestNetworkMenuSyncSnapshot(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	updates := make(chan func(networkMenuStorage), 1)
	settings := defaultNetworkMenuSettings()
	settings.followStorage = func(ctx context.Context, publish func(networkMenuStorage)) {
		updates <- publish
	}
	vc := newNetworkMenuViewController(api.ctx, api, nil, nil, settings)
	defer vc.Close()
	vc.MenuOpened()
	update := <-updates
	check := func(holder string, count int32, offline bool) {
		t.Helper()
		s := vc.GetSnapshot()
		if s.ShowPairDevice || s.ShowSyncStatus != (holder != "") ||
			s.SyncHolder != holder || s.SyncWaitingCount != count || s.SyncOffline != offline {
			t.Fatalf("stale or incorrect sync status: %+v", s)
		}
	}
	waiting := networkMenuStorage{showSync: true, holder: "test store", waitingCount: 12}
	update(waiting)
	check("test store", 12, false)
	waiting.offline = true
	update(waiting)
	check("test store", 12, true)
	update(networkMenuStorage{})
	check("", 0, false)
	vc.MenuClosed()
	vc.MenuOpened()
	update(waiting)
	check("", 0, false)
}

// Linux launches with a network credential before binding a tunnel. The
// saved client can identify this desktop only on that very network.
func TestNetworkMenuDesktopRestoredDevice(t *testing.T) {
	clientId := NewId()
	client := testingNetworkMenuClientToken(t, clientId)
	networkId, ok := credentialNetworkId(client)
	if !ok {
		t.Fatal("no network")
	}
	account, err := gojwt.NewWithClaims(gojwt.SigningMethodHS256, gojwt.MapClaims{
		"network_id": networkId.String(),
		"user_id":    credentialTestUserId,
	}).SignedString([]byte("synthetic-network-menu-key"))
	if err != nil {
		t.Fatal(err)
	}
	local := newLocalState(t.Context(), t.TempDir())
	if _, ok := desktopClientId(account, local); ok {
		t.Fatal("recognized missing local device")
	}
	if err := local.SetByClientJwt(client); err != nil {
		t.Fatal(err)
	}
	if id, ok := desktopClientId(account, local); !ok || id != clientId.id {
		t.Fatal("missed a restored device on this network")
	}
	if err := local.SetByClientJwt(testingNetworkMenuClientToken(t, NewId())); err != nil {
		t.Fatal(err)
	}
	if _, ok := desktopClientId(account, local); ok {
		t.Fatal("matched a different network")
	}
	// another member of the team left their client here
	other := testingSidecarPersonToken(t, networkId, clientId, testingSidecarMember{userId: NewId(), memberId: NewId()})
	if err := local.SetByClientJwt(other); err != nil {
		t.Fatal(err)
	}
	if _, ok := desktopClientId(account, local); ok {
		t.Fatal("matched another person's client")
	}
}

// Both backends carry that a pairing waits for its admission to land, and that it never did.
func TestSidecarPairingCarriesItsFiling(t *testing.T) {
	for _, filed := range []bool{false, true} {
		local := sidecarStoragePairingOfCore(&sidecar.IslandPairing{PairingId: sidecar.NewId(), PeerId: sidecar.NewId(), FilingPending: !filed, NotFiled: filed, NotFiledByPeer: filed})
		remote := (&sidecarControlStoragePairing{PairingId: NewId(), PeerId: NewId(), FilingPending: !filed, NotFiled: filed, NotFiledByPeer: filed}).bound()
		for _, pairing := range []*SidecarPairing{local, remote} {
			if pairing.FilingPending == filed || pairing.NotFiled != filed || pairing.NotFiledByPeer != filed {
				t.Fatalf("filed %t: %+v", filed, pairing)
			}
		}
	}
}

// The app reads its choices from Storage. No pending or stale row can
// offer a number comparison after the pairing window closes.
func TestNetworkMenuPairedDevicesControls(t *testing.T) {
	peer, id := NewId(), NewId()
	pair := &SidecarPairing{PairingId: id, PeerId: peer, State: sidecar.IslandPairingIncoming}
	state := &sidecarStorageState{
		Status:      &SidecarStorageStatus{Mode: SidecarStorageStoreIsland, HolderThis: true},
		PairingOpen: true, PairingOpenUntilMillis: 10,
		Pairings:   []*SidecarPairing{pair},
		Candidates: []*SidecarDevice{{SidecarId: NewId(), State: sidecarStorageDeviceLive}, {SidecarId: NewId(), State: "offline"}},
	}
	check := func(now int64, want string) {
		t.Helper()
		controls := state.pairingControls(now)
		if controls == nil || controls.Actions[id.String()] != want || controls.Open != (now < 10) ||
			(controls.Open && len(controls.Candidates) != 1) || (!controls.Open && len(controls.Candidates) != 0) {
			t.Fatalf("controls %+v, want %q at %d", controls, want, now)
		}
	}
	check(9, "start")
	check(10, "")
	pair.State = sidecar.IslandPairingConfirming
	pair.Number = "12345"
	check(9, "")
	pair.Number = sidecar.FormatSafetyNumber("123456789012345678901234567890123456789012345678901234567890")
	check(9, "compare")
	check(10, "")
	// No event need arrive between showing the number and the click.
	storage := newSidecarStorageIdle(t.Context(), nil, nil, defaultSidecarStorageSettings())
	defer storage.close()
	now := int64(9)
	storage.now = func() time.Time { return time.UnixMilli(now) }
	storage.state = *state
	storage.stateJson = storage.encodeWithLock()
	for _, expected := range []string{"compare", ""} {
		var read sidecarStorageState
		if json.Unmarshal([]byte(storage.State()), &read) != nil || read.PairingControls == nil ||
			read.PairingControls.Actions[id.String()] != expected {
			t.Fatalf("action after %d, want %q", now, expected)
		}
		now++
	}
	pair.Confirmed = true
	check(9, "")
	// both persons confirmed, and this island's admission has not landed: nothing is left to answer, and they are not paired
	pair.PeerConfirmed, pair.FilingPending, pair.Number = true, true, ""
	check(9, "")
	pair.FilingPending = false
	pair.State = sidecar.IslandPairingPaired
	check(10, "unpair")
	pair.State = sidecar.IslandPairingEnded
	check(10, "")
	// it never landed, which the person reads and takes away
	pair.NotFiled = true
	check(10, "unpair")
	pair.NotFiled = false
	pair.UnpairedByPeer = true
	check(10, "unpair")
	pair.UnpairedByPeer = false
	pair.UnpairNeedsConfirmation = true
	check(10, "unpair")
	pair.HandOffPending = true
	check(10, "")
	state.Unavailable = []*sidecarStorageUnavailable{{Part: sidecarStoragePartPairings}}
	if state.pairingControls(9) != nil {
		t.Fatal("stale pairings offered")
	}
	state.Unavailable = nil
	state.Status.Mode = SidecarStorageStoreNetwork
	if state.pairingControls(9) != nil {
		t.Fatal("pairing on network storage")
	}
}

// The tray cannot present or acknowledge a disclosure. Watching the list
// must leave the first prompt for the app that can actually show it.
func TestNetworkMenuLeavesDisclosureForTheApp(t *testing.T) {
	world := newTestingListenersWorld(t, testingListenersVerdict(2, 0))
	listeners := world.wrapper()
	menu := &networkMenuListeners{SidecarListeners: listeners}
	watch := menu.addChangeCallback(func() {})
	if watch == nil {
		t.Fatal("no menu subscription")
	}
	defer watch.Close()
	prompted := func() bool {
		listeners.stateLock.Lock()
		defer listeners.stateLock.Unlock()
		return listeners.startPrompted
	}()
	if prompted {
		t.Fatal("the menu spent the app's disclosure prompt")
	}
	app := newTestingListenersListener()
	sub, err := listeners.AddListener(app)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if request := app.expectRequest(t); request["disclosureId"] != sidecar.ListenersDisclosureId || request["disclosureVersion"] != 2.0 {
		t.Fatalf("app received the wrong disclosure: %v", request)
	}
}

// Cursor creation and subsequent polls must use the same published view.
// The app's private rows and disclosure requests have no place in the tray.
func TestNetworkMenuWatchesOnlyPublishedListeners(t *testing.T) {
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, method string, data json.RawMessage, confirmed bool) (any, error) {
		if method != sidecarControlMethodListenersWatch || confirmed {
			return nil, context.Canceled
		}
		var params sidecarControlListenersWatchParams
		if err := json.Unmarshal(data, &params); err != nil {
			return nil, err
		}
		switch params.Cursor {
		case "":
			return &sidecarControlListenersWatchReply{Cursor: "first"}, nil
		case "first":
			return &sidecarControlListenersWatchReply{Cursor: "second", Changed: true}, nil
		default:
			<-ctx.Done()
			return nil, ctx.Err()
		}
	}
	listeners := newSidecarListeners(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	menu := &networkMenuListeners{SidecarListeners: listeners}
	changed := make(chan struct{}, 1)
	watch := menu.addChangeCallback(func() { changed <- struct{}{} })
	if watch == nil {
		t.Fatal("no menu subscription")
	}
	defer watch.Close()
	select {
	case <-changed:
	case <-time.After(testListenersWait):
		t.Fatal("the menu missed a published change")
	}
	for _, call := range daemon.taken() {
		var params sidecarControlListenersWatchParams
		if call.method != sidecarControlMethodListenersWatch || call.confirmed ||
			json.Unmarshal(call.params, &params) != nil || params.IncludeOwnView {
			t.Fatalf("unexpected menu call: %s %s", call.method, call.params)
		}
	}
}

// A sandboxed app names the directory of its app-group socket, where the daemon serves the same menu.
func TestNetworkMenuDaemonSocketDirectory(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	networkId, ok := credentialNetworkId(api.GetByJwt())
	if !ok {
		t.Fatal("missing network")
	}
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	settings := DefaultSidecarSettings()
	socketPath := testRemoteSocketPath(t)
	settings.DaemonSocketDir = filepath.Dir(socketPath)
	socketPath, err := sidecarDaemonSocketPath(settings)
	if err != nil {
		t.Fatal(err)
	}
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.networkId = sidecar.Id(networkId)
	daemon.start()
	dialed := make(chan struct{}, 8)
	daemon.onConnect = func() { dialed <- struct{}{} }
	vc := api.OpenNetworkMenuViewControllerWithDaemonSettings(nil, settings)
	defer vc.Close()
	vc.MenuOpened()
	select {
	case <-dialed:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the menu did not reach the daemon in the named directory")
	}
}
