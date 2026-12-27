//go:build !ios_extension && !js && !ios && !android

// Local app reports and windows use one lifecycle, and remote calls carry the same controls on the wire.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A phone leaves child refresh to its client generation, even if enrollment installed a child session in the SDK.
func TestSdkSidecarForegroundUsesGenerationTokenRefresh(t *testing.T) {
	ctx, api := newTestApi(t, newTestSessionServer(func(testSessionRequest) (int, any) {
		return http.StatusNotFound, nil
	}))
	session := newSidecarApiSession(api.newSession(ctx))
	t.Cleanup(session.close)
	token := testSidecarChildToken(t, credentialTestNetworkId, credentialTestClientId, 0)
	if !session.install(token) {
		t.Fatal("the fixture did not install its child token")
	}
	host := &sdkSidecarHost{session: session}
	phone := &sdkSidecarLifecycleHost{sdkSidecarHost: host, foreground: sidecar.SidecarForegroundSettings{ForegroundOnly: true}}
	desktop := &sdkSidecarLifecycleHost{sdkSidecarHost: host}
	if phone.TokenSource() != nil || desktop.TokenSource() != session {
		t.Fatal("the SDK refreshed a foreground-only child's token outside its generation")
	}
}

// A clock for the app role. The local core will run no network calls in this unenrolled fixture.
func openForegroundTestSdk(t *testing.T, hostClass string, initiallyPaused bool) (*Sidecar, *testingForwardClock) {
	t.Helper()
	world := newTestSidecarWorld(t)
	clock := newTestingForwardClock(time.Now())
	settings := DefaultSidecarSettings()
	settings.HostClass = hostClass
	settings.InitiallyPaused = initiallyPaused
	local := world.openWith(t, settings, &sidecarLocalOptions{
		adjustCoreSettings:   func(core *sidecar.SidecarSettings) { core.Clock = clock },
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
	return local, clock
}

// Waits for a callback with a test-only hang bound.
func awaitForegroundSdkResult(t *testing.T, results <-chan *SidecarResult) *SidecarResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	select {
	case result := <-results:
		return result
	case <-ctx.Done():
		t.Fatal("the foreground callback did not run")
		return nil
	}
}

// The app-wide signal fans out its visibility to the existing Search and Harness surfaces. VPN state does not enter
// the host class's decision and the grace lets the picker keep the underlying role up.
func TestSdkSidecarForegroundReportsAndPickerGrace(t *testing.T) {
	local, clock := openForegroundTestSdk(t, SidecarHostClassAndroid, false)
	harnessHost := &sidecarHarnessHost{mobile: true, foreground: true}
	local.foregroundHarness = newSidecarHarnessOver(local.computeArgs(), nil, harnessHost, clock)
	local.SetForeground(true)
	if foreground, _ := local.Core().SearchForeground(); !foreground || !local.searchHost.mayRun(false) || !harnessHost.Foreground() {
		t.Fatal("the foreground report did not reach both surfaces")
	}
	local.SetForeground(false)
	if foreground, _ := local.Core().SearchForeground(); foreground || local.searchHost.mayRun(false) || harnessHost.Foreground() {
		t.Fatal("the background report did not reach both surfaces")
	}
	if local.GetPaused() || local.hostClass.mayRun(false, false, false, true) || local.hostClass.mayRun(false, false, false, false) {
		t.Fatal("the grace or VPN independence is wrong")
	}
	clock.Advance(500 * time.Millisecond)
	picker, completed := testSidecarResultCallback()
	local.RunWindow(sidecar.SidecarWindowPicker, 2_000, picker)
	clock.Advance(500 * time.Millisecond)
	if local.GetPaused() {
		t.Fatal("the grace deadline paused the live picker")
	}
	select {
	case <-completed:
		t.Fatal("the picker completed before the app returned")
	default:
	}
	local.SetForeground(true)
	if result := awaitForegroundSdkResult(t, completed); !result.Ok || local.GetPaused() || !harnessHost.Foreground() {
		t.Fatalf("the picker return is %+v, paused=%t", result, local.GetPaused())
	}
}

// Existing surface calls control visibility before the app's first report. Later stale reports cannot resume
// native Harness work or advertise Search foreground while the app is paused.
func TestSdkSidecarForegroundLegacyReportsRespectAppPause(t *testing.T) {
	local, clock := openForegroundTestSdk(t, SidecarHostClassAndroid, false)
	search := newSidecarSearch(local.ctx, &sidecarSearchCoreBackend{local: local.Core()}, defaultSidecarSearchSettings(), local.searchHost)
	t.Cleanup(search.close)
	harness := newSidecarHarnessTestWorld(t, nil, false)
	local.foregroundHarness = harness.view
	listener := newSidecarHarnessTestListener()
	sub := harness.view.AddListener(listener)
	defer sub.Close()
	agentId, err := harness.view.NewAgent(`{"model":"` + sidecarHarnessTestModel + `"}`)
	if err != nil {
		t.Fatal(err)
	}
	awaitStop := func(want string) {
		t.Helper()
		events, _ := listener.until(t, sidecar.HarnessEventAgentSettled)
		if reason := events[len(events)-1].StopReason; reason != want {
			t.Fatalf("agent stopped %s, want %s", reason, want)
		}
	}
	harness.router.script(sidecarHarnessTestText("First."), sidecarHarnessTestText("Second."))
	if err := harness.view.Prompt(agentId, "first"); err != nil {
		t.Fatal(err)
	}
	awaitStop(sidecar.HarnessStopBackgrounded)
	search.SetForeground(true)
	harness.view.SetForeground(true)
	awaitStop(sidecar.HarnessStopEnded)
	if visible, _ := local.Core().SearchForeground(); !visible || harness.router.callCount() != 1 {
		t.Fatal("legacy calls lost their behavior before the app's first report")
	}
	local.SetForeground(false)
	clock.Advance(time.Duration(local.settings.ForegroundPauseGraceMillis) * time.Millisecond)
	if err := harness.view.Prompt(agentId, "second"); err != nil {
		t.Fatal(err)
	}
	awaitStop(sidecar.HarnessStopBackgrounded)
	search.SetForeground(true)
	harness.view.SetForeground(true)
	if visible, _ := local.Core().SearchForeground(); visible || harness.view.host.Foreground() || !local.GetPaused() || harness.router.callCount() != 1 {
		t.Fatal("a stale surface reported or resumed foreground outside the app role")
	}
	local.SetForeground(true)
	awaitStop(sidecar.HarnessStopEnded)
	if visible, _ := local.Core().SearchForeground(); !visible || harness.router.callCount() != 2 {
		t.Fatal("the app return did not resume its surfaces")
	}
}

// The inline fill can begin without a foreground report, and the window's budget and handle close both end grants.
func TestSdkSidecarForegroundColdFillAndClose(t *testing.T) {
	local, clock := openForegroundTestSdk(t, SidecarHostClassIos, true)
	if !local.GetPaused() {
		t.Fatal("a cold OS open started outside a granted window")
	}
	fill, completed := testSidecarResultCallback()
	local.RunWindow(sidecar.SidecarWindowFill, 150, fill)
	if local.GetPaused() {
		t.Fatal("RunWindow did not publish the fill grant before returning")
	}
	clock.Advance(150 * time.Millisecond)
	if result := awaitForegroundSdkResult(t, completed); !result.Ok || !local.GetPaused() {
		t.Fatalf("the fill answered %+v, paused=%t", result, local.GetPaused())
	}
	wake, ended := testSidecarResultCallback()
	local.RunWindow(sidecar.SidecarWindowWake, 150, wake)
	local.Close()
	if result := awaitForegroundSdkResult(t, ended); !result.Ok || !local.GetPaused() {
		t.Fatalf("the closing role answered %+v, paused=%t", result, local.GetPaused())
	}
	late, refused := testSidecarResultCallback()
	local.RunWindow(sidecar.SidecarWindowWake, 150, late)
	if result := awaitForegroundSdkResult(t, refused); result.Ok {
		t.Fatalf("the closed role accepted a new grant: %+v", result)
	}
}

// Holds each native callback worker while it sets its call timeout, before it calls Mail.
type testForegroundMailDispatchContext struct {
	context.Context
	started chan struct{}
	resume  chan struct{}
}

// A mail call's worker asks for it as it bounds its work (sidecar.WithRequestTimeout), before it asks the backend.
func (self *testForegroundMailDispatchContext) Err() error {
	select {
	case self.started <- struct{}{}:
	default:
	}
	select {
	case <-self.resume:
	case <-self.Context.Done():
	}
	return self.Context.Err()
}

// A signed child can reopen the existing store for a fill. Native callbacks keep their original grant through
// dispatch, and an attached Mail without verified configuration cannot release vault data.
func TestSdkSidecarForegroundEnrolledColdFillAttachesMailWithinGrant(t *testing.T) {
	world := newTestSidecarWorld(t)
	clock := newTestingForwardClock(time.Now())
	childId := sidecar.NewId()
	child := testSidecarChildToken(t, credentialTestNetworkId, childId.String(), 0)
	coreUrl := newTestTlsCoreServer(t, childId.String())
	apiCtx, device := newTestApi(t, newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/network/auth-client":
			if testSidecarMintHasDeviceParent(request) {
				return http.StatusOK, map[string]any{"by_client_jwt": child, "client_id": childId.String(), "admin_refused": true, "strict_exp": true}
			}
		case "/auth/refresh":
			return http.StatusOK, map[string]string{"by_jwt": child}
		}
		return http.StatusNotFound, nil
	}))
	ctx, cancel := context.WithTimeout(apiCtx, testSidecarTimeout)
	defer cancel()
	device.SetByJwt(dpopTestClientToken(t))
	settings := DefaultSidecarSettings()
	settings.HostClass = SidecarHostClassIos
	settings.Components.Add(SidecarComponentMail)
	settings.Components.Add(SidecarComponentEvs)
	options := func(attached chan struct{}) *sidecarLocalOptions {
		return &sidecarLocalOptions{
			adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
				settings.Clock = clock
				settings.ApiUrl, settings.EvsUrl, settings.GkmUrl = coreUrl, coreUrl, coreUrl
				settings.PlatformUrl = "wss://127.0.0.1:1"
			},
			hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
			deferredComponentsBuilt: func() {
				if attached != nil {
					close(attached)
				}
			},
		}
	}
	warm := world.openWith(t, settings, options(nil))
	awaitTestSidecarState(t, warm, sidecar.SidecarStateUnenrolled, "")
	if _, err := warm.enrollWithDeviceApi(ctx, device); err != nil {
		t.Fatal(err)
	}
	identity := warm.Core().Identity()
	if identity == nil || identity.ClientId != childId {
		t.Fatal("the fixture did not bind its signed child")
	}
	world.close(t, warm)

	settings.InitiallyPaused = true
	attached := make(chan struct{})
	cold := world.openWith(t, settings, options(attached))
	awaitTestSidecarState(t, cold, sidecar.SidecarStateOffline, "")
	if enrolled := cold.Core().Identity(); enrolled == nil || enrolled.SidecarId != identity.SidecarId || !cold.GetPaused() {
		t.Fatal("the cold provider did not retain its paused enrollment")
	}
	fill, ended := testSidecarResultCallback()
	const budget = 200
	cold.RunWindow(sidecar.SidecarWindowFill, budget, fill)
	select {
	case <-attached:
	case <-ended:
		t.Fatal("the fill ended before Mail attached")
	case <-ctx.Done():
		t.Fatal("the enrolled cold provider did not attach its components")
	}
	mail := cold.GetMail()
	if mail == nil || cold.GetEvs() == nil || cold.GetPaused() {
		t.Fatal("the open OS window did not expose its enrolled Mail and EVS wrappers")
	}
	mailSettings := *mail.settings
	// The fixture's answer wait ends before the worker timeout can stand in for the first grant's expiry.
	mailSettings.CallTimeout = 2 * testSidecarTimeout
	mail = newSidecarMail(mail.ctx, mail.backend, &mailSettings)
	defer mail.close()
	dispatch := &testForegroundMailDispatchContext{
		Context: mail.ctx, started: make(chan struct{}, 2), resume: make(chan struct{}),
	}
	mail.ctx = dispatch
	listed := newTestEvsCallback[*SidecarVaultEntries]()
	coded := newTestEvsCallback[*SidecarOneTimeCodes]()
	mail.GetVaultEntries(listed)
	mail.GetOneTimeCodes(0, coded)
	for range 2 {
		select {
		case <-dispatch.started:
		case <-ctx.Done():
			t.Fatal("a native callback worker did not reach its dispatch barrier")
		}
	}
	overlap, overlapEnded := testSidecarResultCallback()
	cold.RunWindow(sidecar.SidecarWindowFill, 2*budget, overlap)
	clock.Advance(budget * time.Millisecond)
	if reply := awaitForegroundSdkResult(t, ended); !reply.Ok || cold.GetPaused() {
		t.Fatalf("the first fill answered %+v, paused=%t", reply, cold.GetPaused())
	}
	close(dispatch.resume)
	if reply, err := listed.await(t); err != nil || reply == nil || reply.Ok || reply.Code != sidecarMailCodeUnavailable || reply.Entries != nil {
		t.Fatalf("the native list did not stop with its own fill: %v", err)
	}
	if reply, err := coded.await(t); err != nil || reply == nil || reply.Ok || reply.Code != sidecarMailCodeUnavailable || reply.Codes != nil {
		t.Fatalf("the native codes did not stop with their own fill: %v", err)
	}

	readBook := func(read func() (string, error)) <-chan error {
		result := make(chan error, 1)
		go func() {
			encoded, err := read()
			if err != nil {
				result <- err
				return
			}
			var reply sidecarMailBookAnswer
			if err := json.Unmarshal([]byte(encoded), &reply); err != nil {
				result <- err
				return
			}
			if reply.Ok || reply.Code != sidecarMailCodeUnavailable || len(reply.Codes) != 0 || reply.Entry != nil {
				result <- errors.New("Book returned data without verified Mail")
				return
			}
			result <- nil
		}()
		return result
	}
	book := mail.Book()
	readEntry := readBook(func() (string, error) { return book.Entry(sidecar.NewId().String()) })
	readCodes := readBook(func() (string, error) { return book.Codes(0) })
	clock.Advance(budget * time.Millisecond)
	if reply := awaitForegroundSdkResult(t, overlapEnded); !reply.Ok || !cold.GetPaused() {
		t.Fatalf("the later fill answered %+v, paused=%t", reply, cold.GetPaused())
	}
	for _, result := range []<-chan error{readEntry, readCodes} {
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("an unverified Book read outlived its fill")
		}
	}
	world.close(t, cold)
}

// Desktop role state does not follow the UI. Invalid windows are refused on the local backend too.
func TestSdkSidecarForegroundDesktopIgnoresReports(t *testing.T) {
	local, _ := openForegroundTestSdk(t, SidecarHostClassDesktop, true)
	local.SetForeground(false)
	if local.GetPaused() {
		t.Fatal("a desktop paused on an app report")
	}
	callback, completed := testSidecarResultCallback()
	local.RunWindow(sidecar.SidecarWindowBackgroundSync, 100, callback)
	if result := awaitForegroundSdkResult(t, completed); !result.Ok {
		t.Fatalf("desktop window: %+v", result)
	}
	for _, args := range []struct {
		kind   string
		budget int64
	}{
		{kind: "unknown", budget: 100},
		{kind: sidecar.SidecarWindowFill, budget: 0},
	} {
		callback, completed := testSidecarResultCallback()
		local.RunWindow(args.kind, args.budget, callback)
		if result := awaitForegroundSdkResult(t, completed); result.Ok {
			t.Fatalf("invalid grant: %+v", result)
		}
	}
}

// All wire calls use the network a fresh remote handle follows. Reports and grants require control confirmation.
func TestSdkSidecarForegroundScopesRemoteCalls(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.set("online", "", 7)
	daemon.statusExtra = map[string]any{"networks": []map[string]any{
		{"network_id": daemon.networkId, "sidecar_id": daemon.sidecarId, "state": "online", "generation": 7},
		{"network_id": sidecar.NewId(), "sidecar_id": sidecar.NewId(), "state": "offline", "generation": 2},
	}}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodSidecarPaused:
			return map[string]bool{"paused": false}, nil, true
		case sidecar.DaemonMethodSidecarForeground, sidecar.DaemonMethodSidecarRunWindow:
			return nil, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	if remote.GetPaused() {
		t.Fatal("the running daemon read paused")
	}
	remote.SetForeground(false)
	fill, ended := testSidecarResultCallback()
	remote.RunWindow(sidecar.SidecarWindowFill, 240, fill)
	if result := awaitForegroundSdkResult(t, ended); !result.Ok {
		t.Fatalf("remote window: %+v", result)
	}
	requests := daemon.seen()
	if len(requests) != 4 || requests[0].Method != sidecarControlMethodStatus {
		t.Fatalf("the foreground methods did not follow the initial status: %d requests", len(requests))
	}
	for i, method := range []string{sidecar.DaemonMethodSidecarPaused, sidecar.DaemonMethodSidecarForeground, sidecar.DaemonMethodSidecarRunWindow} {
		request := requests[i+1]
		var params sidecar.SidecarForegroundParams
		if request.Method != method || request.UrConfirmed != (i != 0) || json.Unmarshal(request.Params, &params) != nil ||
			params.Network != daemon.networkId.String() {
			t.Fatalf("the %s request lost its scope or confirmation", method)
		}
		switch method {
		case sidecar.DaemonMethodSidecarForeground:
			if params.On == nil || *params.On {
				t.Fatal("the remote report did not carry false")
			}
		case sidecar.DaemonMethodSidecarRunWindow:
			if params.Kind != sidecar.SidecarWindowFill || params.BudgetMillis != 240 {
				t.Fatal("the remote grant changed the kind or budget")
			}
		}
	}
	daemon.stateLock.Lock()
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method == sidecar.DaemonMethodSidecarPaused {
			return map[string]bool{}, nil, true
		}
		return nil, nil, false
	}
	daemon.stateLock.Unlock()
	if !remote.GetPaused() {
		t.Fatal("a daemon that could not report admission was read as running")
	}
}
