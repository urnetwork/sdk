//go:build !js && !ios_extension

package sdk

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// ---- the decision, over every input ----------------------------------------

func testingAppProviderIdentity(instanceId string, clientId string) appProviderIdentity {
	return appProviderIdentity{
		networkSpaceJson: `{"key":{"host_name":"test","env_name":"test"}}`,
		byClientJwt:      "jwt-" + clientId,
		instanceId:       instanceId,
		clientId:         clientId,
	}
}

// The view of an app that should provide: signed in, auto, the VPN off.
func testingAppProviderWantedView() appProviderView {
	return appProviderView{
		inputs: appProviderInputs{
			identity:           testingAppProviderIdentity("instance-a", "client-a"),
			rpc:                appProviderRpc{hostPort: "127.0.0.1:12042"},
			provideControlMode: ProvideControlModeAuto,
			tunnelStatus:       AppProviderTunnelStatusDisconnected,
		},
		now:      time.Unix(1_800_000_000, 0),
		settings: defaultAppProviderSettings(),
	}
}

func testingAppProviderRunningView() appProviderView {
	view := testingAppProviderWantedView()
	view.deviceRunning = true
	view.deviceIdentity = view.inputs.identity
	view.deviceRpc = view.inputs.rpc
	return view
}

func TestAppProviderModeProvidesWhileTheVpnIsOff(t *testing.T) {
	for _, c := range []struct {
		mode     ProvideControlMode
		provides bool
	}{
		{ProvideControlModeAlways, true},
		{ProvideControlModeNetwork, true},
		{ProvideControlModeAuto, true},
		{ProvideControlModeNever, false},
		{ProvideControlModeManual, false},
		{ProvideControlMode("other"), false},
		{ProvideControlMode(""), false},
	} {
		connect.AssertEqual(t, appProviderModeProvides(c.mode), c.provides)
	}
}

func TestAppProviderTunnelOffOnlyWhenNoTunnelRuns(t *testing.T) {
	for _, c := range []struct {
		status string
		off    bool
	}{
		{AppProviderTunnelStatusInvalid, true},
		{AppProviderTunnelStatusDisconnected, true},
		{AppProviderTunnelStatusUnknown, false},
		{AppProviderTunnelStatusConnecting, false},
		{AppProviderTunnelStatusConnected, false},
		{AppProviderTunnelStatusReasserting, false},
		{AppProviderTunnelStatusDisconnecting, false},
	} {
		connect.AssertEqual(t, appProviderTunnelOff(c.status), c.off)
	}
}

// The VPN off with the provider in the app: take the lease, then build.
func TestAppProviderNextTakesTheLeaseThenStarts(t *testing.T) {
	view := testingAppProviderWantedView()
	connect.AssertEqual(t, view.next(), appProviderActionAcquire)
	connect.AssertEqual(t, view.status(), AppProviderStatusWaiting)
	view.holdHeld = true
	view.holdIdentity = view.inputs.identity
	connect.AssertEqual(t, view.next(), appProviderActionStartDevice)
	connect.AssertEqual(t, view.status(), AppProviderStatusStarting)
}

// Every reason the running device stops: the VPN connecting, the tunnel
// asking, the app wanting the tunnel, a mode that does not provide, a sign-out
// and another client.
func TestAppProviderNextStopsTheDeviceForEveryReason(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(view *appProviderView)
	}{
		{"tunnel connecting", func(view *appProviderView) { view.inputs.tunnelStatus = AppProviderTunnelStatusConnecting }},
		{"tunnel connected", func(view *appProviderView) { view.inputs.tunnelStatus = AppProviderTunnelStatusConnected }},
		{"tunnel reasserting", func(view *appProviderView) { view.inputs.tunnelStatus = AppProviderTunnelStatusReasserting }},
		{"tunnel disconnecting", func(view *appProviderView) { view.inputs.tunnelStatus = AppProviderTunnelStatusDisconnecting }},
		{"tunnel unknown", func(view *appProviderView) { view.inputs.tunnelStatus = AppProviderTunnelStatusUnknown }},
		{"tunnel asked", func(view *appProviderView) { view.releaseRequested = true }},
		{"tunnel wanted", func(view *appProviderView) { view.inputs.tunnelWanted = true }},
		{"never", func(view *appProviderView) { view.inputs.provideControlMode = ProvideControlModeNever }},
		{"manual", func(view *appProviderView) { view.inputs.provideControlMode = ProvideControlModeManual }},
		{"signed out", func(view *appProviderView) { view.inputs.identity = appProviderIdentity{} }},
		{"another instance", func(view *appProviderView) {
			view.inputs.identity = testingAppProviderIdentity("instance-b", "client-a")
		}},
		{"another client", func(view *appProviderView) {
			view.inputs.identity = testingAppProviderIdentity("instance-a", "client-b")
		}},
		{"another space", func(view *appProviderView) {
			view.inputs.identity.networkSpaceJson = `{"key":{"host_name":"other","env_name":"test"}}`
		}},
	} {
		view := testingAppProviderRunningView()
		c.change(&view)
		if action := view.next(); action != appProviderActionStopDevice {
			t.Errorf("%s: action %d, want stop", c.name, action)
		}
	}
}

// A refreshed credential of the same client keeps the device; live inputs are
// applied to it.
func TestAppProviderNextKeepsTheDeviceForARefreshedCredential(t *testing.T) {
	view := testingAppProviderRunningView()
	view.inputs.identity.byClientJwt = "jwt-client-a-refreshed"
	connect.AssertEqual(t, view.next(), appProviderActionNone)
	connect.AssertEqual(t, view.status(), AppProviderStatusRunning)

	view.inputs.providePaused = true
	connect.AssertEqual(t, view.next(), appProviderActionApply)
	view = testingAppProviderRunningView()
	view.inputs.rpc = appProviderRpc{hostPort: "127.0.0.1:12043"}
	connect.AssertEqual(t, view.next(), appProviderActionApply)
}

func TestAppProviderNextReleasesAHoldItCannotUse(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(view *appProviderView)
	}{
		{"tunnel asked", func(view *appProviderView) { view.releaseRequested = true }},
		{"tunnel wanted", func(view *appProviderView) { view.inputs.tunnelWanted = true }},
		{"tunnel connecting", func(view *appProviderView) { view.inputs.tunnelStatus = AppProviderTunnelStatusConnecting }},
		{"never", func(view *appProviderView) { view.inputs.provideControlMode = ProvideControlModeNever }},
		{"signed out", func(view *appProviderView) { view.inputs.identity = appProviderIdentity{} }},
		{"another client", func(view *appProviderView) {
			view.inputs.identity = testingAppProviderIdentity("instance-b", "client-b")
		}},
	} {
		view := testingAppProviderWantedView()
		view.holdHeld = true
		view.holdIdentity = view.inputs.identity
		c.change(&view)
		if action := view.next(); action != appProviderActionReleaseHold {
			t.Errorf("%s: action %d, want release", c.name, action)
		}
	}
}

// Storage work happens only with no device running and no hold kept back.
func TestAppProviderNextOrdersStorageWork(t *testing.T) {
	view := testingAppProviderWantedView()
	view.inputs.identity = appProviderIdentity{}
	view.signOutPending = true
	connect.AssertEqual(t, view.next(), appProviderActionSignOut)

	view = testingAppProviderRunningView()
	view.inputs.identity = appProviderIdentity{}
	view.signOutPending = true
	// the device closes before its storage is wiped
	connect.AssertEqual(t, view.next(), appProviderActionStopDevice)

	view = testingAppProviderWantedView()
	view.adoptPending = true
	view.identityUnread = true
	connect.AssertEqual(t, view.next(), appProviderActionAdoptIdentity)
	view.adoptPending = false
	connect.AssertEqual(t, view.next(), appProviderActionReadIdentity)

	view = testingAppProviderRunningView()
	view.adoptPending = true
	// adopted only once the device has stopped
	connect.AssertEqual(t, view.next(), appProviderActionNone)
}

// After the tunnel took the client, a status from before the request does not
// bring it back; a later one or the end of the holdoff does.
func TestAppProviderNextHoldsOffAfterAHandoff(t *testing.T) {
	view := testingAppProviderWantedView()
	view.inputs.tunnelStatusGeneration = 4
	view.handoff = appProviderHandoff{at: view.now.Add(-time.Second), tunnelStatusGeneration: 4}
	connect.AssertEqual(t, view.next(), appProviderActionNone)
	connect.AssertEqual(t, view.status(), AppProviderStatusWaiting)

	later := view
	later.inputs.tunnelStatusGeneration = 5
	connect.AssertEqual(t, later.next(), appProviderActionAcquire)

	elapsed := view
	elapsed.now = view.handoff.at.Add(view.settings.ReleaseHoldoff)
	connect.AssertEqual(t, elapsed.next(), appProviderActionAcquire)
}

func TestAppProviderNextWaitsOutTheRestartBackoff(t *testing.T) {
	view := testingAppProviderWantedView()
	view.restartAfter = view.now.Add(time.Second)
	connect.AssertEqual(t, view.next(), appProviderActionNone)
	connect.AssertEqual(t, view.status(), AppProviderStatusWaiting)
	view.now = view.restartAfter
	connect.AssertEqual(t, view.next(), appProviderActionAcquire)
}

func TestAppProviderNextDoesNothingWhenNotWanted(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(view *appProviderView)
	}{
		{"never", func(view *appProviderView) { view.inputs.provideControlMode = ProvideControlModeNever }},
		{"tunnel connected", func(view *appProviderView) { view.inputs.tunnelStatus = AppProviderTunnelStatusConnected }},
		{"tunnel unknown", func(view *appProviderView) { view.inputs.tunnelStatus = AppProviderTunnelStatusUnknown }},
		{"tunnel wanted", func(view *appProviderView) { view.inputs.tunnelWanted = true }},
		{"signed out", func(view *appProviderView) { view.inputs.identity = appProviderIdentity{} }},
	} {
		view := testingAppProviderWantedView()
		c.change(&view)
		if action := view.next(); action != appProviderActionNone {
			t.Errorf("%s: action %d, want none", c.name, action)
		}
		if status := view.status(); status != AppProviderStatusOff {
			t.Errorf("%s: status %s, want off", c.name, status)
		}
	}
}

func TestAppProviderShouldRegisterLoginItem(t *testing.T) {
	for _, c := range []struct {
		provides, enabled, registeredBefore bool
		register                            bool
	}{
		{provides: true, enabled: false, registeredBefore: false, register: true},
		{provides: true, enabled: true, registeredBefore: false, register: false},
		// the user turned it off after the app turned it on: their choice stands
		{provides: true, enabled: false, registeredBefore: true, register: false},
		{provides: false, enabled: false, registeredBefore: false, register: false},
	} {
		connect.AssertEqual(t, AppProviderShouldRegisterLoginItem(c.provides, c.enabled, c.registeredBefore), c.register)
	}
}

// ---- the run loop, with a fake host and real leases --------------------------

type testingAppProviderDevice struct {
	identity appProviderIdentity

	stateLock      sync.Mutex
	paused         bool
	rpc            appProviderRpc
	closeRequested bool
	closeRequest   chan struct{}
	// nil completes a close at once; else the close completes when it closes
	closeGate chan struct{}
	doneChan  chan struct{}
	doneOnce  sync.Once
}

func (self *testingAppProviderDevice) setProvidePaused(providePaused bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.paused = providePaused
}

func (self *testingAppProviderDevice) setRpc(rpc appProviderRpc) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.rpc = rpc
	return nil
}

func (self *testingAppProviderDevice) clientIdentity() (*clientIdentityDocument, error) {
	return &clientIdentityDocument{Version: clientIdentityDocumentVersion, ClientKeySeed: testingSeed(9)}, nil
}

func (self *testingAppProviderDevice) close() {
	first := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closeRequested {
			return false
		}
		self.closeRequested = true
		return true
	}()
	if !first {
		return
	}
	close(self.closeRequest)
	if self.closeGate == nil {
		self.finish()
		return
	}
	go func() {
		<-self.closeGate
		self.finish()
	}()
}

// The device closes, as it would on its own.
func (self *testingAppProviderDevice) finish() {
	self.doneOnce.Do(func() { close(self.doneChan) })
}

func (self *testingAppProviderDevice) done() <-chan struct{} {
	return self.doneChan
}

type testingAppProviderHost struct {
	stateLock sync.Mutex
	// the order of the host's calls
	events  []string
	devices []*testingAppProviderDevice
	// when set, startDevice reports to startWaiting and waits for it
	startGate    chan struct{}
	startWaiting chan struct{}
	startErr     error
	// when set, each device's close completes only once it closes
	closeGate chan struct{}
	stored    *clientIdentityDocument
	adopted   []*clientIdentityDocument
	signOuts  []appProviderIdentity
	closed    bool
	started   chan *testingAppProviderDevice
}

func newTestingAppProviderHost() *testingAppProviderHost {
	return &testingAppProviderHost{
		startWaiting: make(chan struct{}, 16),
		started:      make(chan *testingAppProviderDevice, 16),
	}
}

func (self *testingAppProviderHost) event(event string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.events = append(self.events, event)
}

func (self *testingAppProviderHost) eventList() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.events...)
}

func (self *testingAppProviderHost) startDevice(identity appProviderIdentity, rpc appProviderRpc, providePaused bool) (appProviderDevice, error) {
	self.event("start " + identity.clientId)
	startGate, startErr, closeGate := func() (chan struct{}, error, chan struct{}) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.startGate, self.startErr, self.closeGate
	}()
	if startGate != nil {
		self.startWaiting <- struct{}{}
		<-startGate
	}
	if startErr != nil {
		return nil, startErr
	}
	device := &testingAppProviderDevice{
		identity:     identity,
		paused:       providePaused,
		rpc:          rpc,
		closeRequest: make(chan struct{}),
		closeGate:    closeGate,
		doneChan:     make(chan struct{}),
	}
	self.stateLock.Lock()
	self.devices = append(self.devices, device)
	self.stateLock.Unlock()
	self.started <- device
	return device, nil
}

func (self *testingAppProviderHost) storedClientIdentity(identity appProviderIdentity) (*clientIdentityDocument, error) {
	self.event("read " + identity.clientId)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.stored, nil
}

func (self *testingAppProviderHost) adoptClientIdentity(identity appProviderIdentity, document *clientIdentityDocument) error {
	self.event("adopt " + identity.clientId)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.adopted = append(self.adopted, document)
	self.stored = document
	return nil
}

func (self *testingAppProviderHost) signOut(identity appProviderIdentity) error {
	self.event("sign out " + identity.clientId)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.signOuts = append(self.signOuts, identity)
	self.stored = nil
	return nil
}

func (self *testingAppProviderHost) close() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closed = true
}

func (self *testingAppProviderHost) waitStarted(t *testing.T) *testingAppProviderDevice {
	t.Helper()
	select {
	case device := <-self.started:
		return device
	case <-time.After(testingScaled(10 * time.Second)):
		t.Fatal("no device started")
		return nil
	}
}

func (self *testingAppProviderHost) assertNoStart(t *testing.T) {
	t.Helper()
	select {
	case <-self.started:
		t.Fatal("a device started")
	default:
	}
}

type testingAppProviderFixture struct {
	t           *testing.T
	settings    *appProviderSettings
	host        *testingAppProviderHost
	provider    *AppProvider
	instanceId  *Id
	clientId    connect.Id
	byClientJwt string
	// the provider's leases, by instance, as the provider made them
	leaseLock sync.Mutex
	leases    map[string]*ClientLease
	// every action the loop took, in order
	actions chan appProviderAction
}

func newTestingAppProviderFixture(t *testing.T, host *testingAppProviderHost) *testingAppProviderFixture {
	t.Helper()
	settings := defaultAppProviderSettings()
	settings.LeaseSettings = testingClientLeaseSettings(t)
	settings.AcquireRetryInterval = 5 * time.Millisecond
	settings.RestartBackoff = 5 * time.Millisecond
	settings.RestartBackoffMax = 20 * time.Millisecond
	settings.ReleaseHoldoff = time.Hour
	settings.CloseTimeout = 10 * time.Second
	return newTestingAppProviderFixtureWithSettings(t, host, settings)
}

func newTestingAppProviderFixtureWithSettings(t *testing.T, host *testingAppProviderHost, settings *appProviderSettings) *testingAppProviderFixture {
	t.Helper()
	fixture := &testingAppProviderFixture{
		t:          t,
		settings:   settings,
		host:       host,
		instanceId: NewId(),
		clientId:   connect.NewId(),
		leases:     map[string]*ClientLease{},
		actions:    make(chan appProviderAction, 4096),
	}
	fixture.byClientJwt = testingByJwt(fixture.clientId)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	fixture.provider = newAppProvider(
		ctx,
		settings,
		host,
		func(instanceId *Id) (*ClientLease, error) {
			lease, err := newClientLease(ctx, instanceId, ClientLeaseRoleApp, settings.LeaseSettings)
			if err == nil {
				fixture.leaseLock.Lock()
				fixture.leases[instanceId.String()] = lease
				fixture.leaseLock.Unlock()
			}
			return lease, err
		},
		func(action appProviderAction) {
			if action == appProviderActionNone {
				return
			}
			select {
			case fixture.actions <- action:
			default:
			}
		},
	)
	t.Cleanup(fixture.provider.Close)
	return fixture
}

// The tunnel of the same install: a lease on the same port and key.
func (self *testingAppProviderFixture) tunnelLease(instanceId *Id) *ClientLease {
	return testingClientLease(self.t, instanceId, ClientLeaseRoleTunnel, self.settings.LeaseSettings)
}

func (self *testingAppProviderFixture) signIn() {
	self.provider.SetIdentity(`{"key":{"host_name":"test","env_name":"test"}}`, self.byClientJwt, self.instanceId)
	self.provider.SetRpcServer("server", "client", "127.0.0.1:12042")
	self.provider.SetProvideControlMode(ProvideControlModeAuto)
}

func (self *testingAppProviderFixture) waitStatus(status string) {
	self.t.Helper()
	deadline := time.After(testingScaled(10 * time.Second))
	for {
		value, changed := self.provider.status.Get()
		if value == status {
			return
		}
		select {
		case <-changed:
		case <-deadline:
			self.t.Fatalf("status %s, want %s", value, status)
		}
	}
}

// Waits for a tunnel's request that the loop has not taken yet. Only a loop that
// is held keeps it long enough to be seen.
func (self *testingAppProviderFixture) waitReleaseRequested() {
	self.t.Helper()
	deadline := time.After(10 * time.Second)
	for !func() bool {
		self.provider.stateLock.Lock()
		defer self.provider.stateLock.Unlock()
		return self.provider.releaseRequested
	}() {
		select {
		case <-deadline:
			self.t.Fatal("the request did not reach the app")
		case <-time.After(time.Millisecond):
		}
	}
}

// Waits for the loop to take `action`.
func (self *testingAppProviderFixture) waitAction(action appProviderAction) {
	self.t.Helper()
	deadline := time.After(testingScaled(10 * time.Second))
	for {
		select {
		case taken := <-self.actions:
			if taken == action {
				return
			}
		case <-deadline:
			self.t.Fatalf("the loop did not take action %d", action)
		}
	}
}

// Waits for `ready` to close. The bound only fails a broken test, so a
// guarantee that breaks fails here rather than hanging; it orders nothing.
func testingAwait(t *testing.T, ready <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ready:
	case <-time.After(testingScaled(10 * time.Second)):
		t.Fatalf("%s did not happen", what)
	}
}

// Waits for an asynchronous Acquire to answer, bounded as testingAwait.
func testingAwaitHold(t *testing.T, acquired chan *ClientLeaseHold) *ClientLeaseHold {
	t.Helper()
	select {
	case hold := <-acquired:
		return hold
	case <-time.After(testingScaled(10 * time.Second)):
		t.Fatal("the tunnel did not take the client")
		return nil
	}
}

func testingAcquireAsync(lease *ClientLease, timeout time.Duration) chan *ClientLeaseHold {
	acquired := make(chan *ClientLeaseHold, 1)
	go func() {
		hold, err := lease.acquire(timeout)
		if err != nil {
			hold = nil
		}
		acquired <- hold
	}()
	return acquired
}

func TestAppProviderRunsTheClientWhileTheVpnIsOff(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	// not before the VPN status is known: the tunnel may be running
	fixture.waitAction(appProviderActionReadIdentity)
	host.assertNoStart(t)
	connect.AssertEqual(t, fixture.provider.GetStatus(), AppProviderStatusOff)

	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	device := host.waitStarted(t)
	fixture.waitStatus(AppProviderStatusRunning)
	connect.AssertEqual(t, device.identity.clientId, fixture.clientId.String())
	connect.AssertEqual(t, device.rpc.hostPort, "127.0.0.1:12042")
	connect.AssertEqual(t, fixture.provider.GetProvidesWhileVpnOff(), true)
	// the app holds the client: the tunnel cannot take it unasked
	connect.AssertEqual(t, fixture.tunnelLease(fixture.instanceId).TryAcquire() == nil, true)
	// the identity the tunnel will be given is the running client's
	connect.AssertNotEqual(t, fixture.provider.GetClientIdentityJson(), "")
}

// VPN connecting: the tunnel asks, the app closes its device, and only then
// does the tunnel get the client.
func TestAppProviderHandsTheClientToTheTunnelAfterItsDeviceCloses(t *testing.T) {
	host := newTestingAppProviderHost()
	closeGate := make(chan struct{})
	host.closeGate = closeGate
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	device := host.waitStarted(t)
	fixture.waitStatus(AppProviderStatusRunning)

	tunnel := fixture.tunnelLease(fixture.instanceId)
	tunnelAcquired := testingAcquireAsync(tunnel, testingScaled(10*time.Second))
	testingAwait(t, device.closeRequest, "the device's close")
	fixture.waitStatus(AppProviderStatusStopping)
	// the app's client is still closing: the tunnel's must not start
	connect.AssertEqual(t, tunnel.GetHeld(), false)
	select {
	case <-tunnelAcquired:
		t.Fatal("the tunnel took the client before the app's device closed")
	default:
	}

	close(closeGate)
	hold := testingAwaitHold(t, tunnelAcquired)
	connect.AssertEqual(t, hold != nil, true)
	connect.AssertEqual(t, tunnel.GetHeld(), true)
	// the status the app had before the request does not bring it back
	fixture.waitStatus(AppProviderStatusWaiting)
	host.assertNoStart(t)
}

// VPN disconnecting: the tunnel lets the lease go after its device closes, the
// status changes, and the app takes the client back.
func TestAppProviderTakesTheClientBackWhenTheVpnDisconnects(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusConnected)

	// the tunnel runs the client
	tunnel := fixture.tunnelLease(fixture.instanceId)
	tunnelHold := tunnel.TryAcquire()
	tunnelDeviceDone := make(chan struct{})
	tunnelHold.bindDone(tunnelDeviceDone)
	fixture.waitAction(appProviderActionReadIdentity)
	connect.AssertEqual(t, fixture.provider.GetStatus(), AppProviderStatusOff)

	// the system reports the VPN off while the tunnel's device still closes:
	// the app waits for the lease
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	fixture.waitAction(appProviderActionAcquire)
	fixture.waitStatus(AppProviderStatusWaiting)
	host.assertNoStart(t)

	close(tunnelDeviceDone)
	host.waitStarted(t)
	fixture.waitStatus(AppProviderStatusRunning)
}

// A tunnel that dies frees the lease with its process, and the app takes the
// client once the VPN reads off.
func TestAppProviderTakesTheClientAfterTheTunnelCrashes(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusConnected)
	tunnel := fixture.tunnelLease(fixture.instanceId)
	tunnelHold := tunnel.TryAcquire()
	// its device never closes: the process dies under it
	tunnelHold.bindDone(make(chan struct{}))

	tunnel.Close()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	host.waitStarted(t)
	fixture.waitStatus(AppProviderStatusRunning)
}

// An app that dies frees the lease with its process, and the tunnel starts.
func TestAppProviderCrashLetsTheTunnelStart(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	host.waitStarted(t)
	fixture.waitStatus(AppProviderStatusRunning)

	fixture.leaseLock.Lock()
	appLease := fixture.leases[fixture.instanceId.String()]
	fixture.leaseLock.Unlock()
	// the process dies: its listener closes with it, the device unclosed
	appLease.Close()
	tunnel := fixture.tunnelLease(fixture.instanceId)
	hold, err := tunnel.Acquire(10000)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, hold != nil, true)
	connect.AssertEqual(t, tunnel.GetHeld(), true)
}

// The tunnel asks while the app's device is still being built: the device is
// stopped as soon as it exists, and the tunnel gets the client after it closes.
func TestAppProviderReleaseRequestDuringStartStopsAfterTheStart(t *testing.T) {
	host := newTestingAppProviderHost()
	startGate := make(chan struct{})
	host.startGate = startGate
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	// the status is "starting" before the build begins, and a request that
	// arrives before then is answered without a start
	testingAwait(t, host.startWaiting, "the build")
	fixture.waitStatus(AppProviderStatusStarting)

	tunnel := fixture.tunnelLease(fixture.instanceId)
	tunnelAcquired := testingAcquireAsync(tunnel, testingScaled(10*time.Second))
	// the request is answered while the build waits
	fixture.waitReleaseRequested()
	connect.AssertEqual(t, tunnel.GetHeld(), false)

	close(startGate)
	device := host.waitStarted(t)
	testingAwait(t, device.closeRequest, "the device's close")
	hold := testingAwaitHold(t, tunnelAcquired)
	connect.AssertEqual(t, hold != nil, true)
	fixture.waitStatus(AppProviderStatusWaiting)
}

// Holds the provider's loop where it reports `status`, until `proceed`.
type testingAppProviderStatusGate struct {
	status  string
	reached chan struct{}
	proceed chan struct{}
}

func (self *testingAppProviderStatusGate) AppProviderStatusChanged(status string) {
	if status == self.status {
		self.reached <- struct{}{}
		<-self.proceed
	}
}

// The app reports "starting" once it has the lease, before the build begins. A
// tunnel that asks in between gets the client at once: nothing is built.
func TestAppProviderReleaseRequestBeforeTheStartHandsTheClientOver(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	gate := &testingAppProviderStatusGate{
		status:  AppProviderStatusStarting,
		reached: make(chan struct{}, 16),
		proceed: make(chan struct{}),
	}
	proceed := sync.OnceFunc(func() { close(gate.proceed) })
	defer proceed()
	fixture.provider.AddStatusChangeListener(gate)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	testingAwait(t, gate.reached, "the status before the build")

	tunnel := fixture.tunnelLease(fixture.instanceId)
	tunnelAcquired := testingAcquireAsync(tunnel, 10*time.Second)
	fixture.waitReleaseRequested()
	connect.AssertEqual(t, tunnel.GetHeld(), false)

	proceed()
	hold := testingAwaitHold(t, tunnelAcquired)
	connect.AssertEqual(t, hold != nil, true)
	fixture.waitStatus(AppProviderStatusWaiting)
	connect.AssertEqual(t, slices.Contains(host.eventList(), "start "+fixture.clientId.String()), false)
}

// The app's VPN manager wanting the tunnel gives the client up before the
// tunnel asks.
func TestAppProviderTunnelWantedGivesTheClientUp(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	device := host.waitStarted(t)
	fixture.waitStatus(AppProviderStatusRunning)

	fixture.provider.SetTunnelWanted(true)
	testingAwait(t, device.closeRequest, "the device's close")
	fixture.waitStatus(AppProviderStatusOff)
	tunnel := fixture.tunnelLease(fixture.instanceId)
	testingWaitHeldFree(t, tunnel)
}

// Waits until `lease` can take the lease unasked.
func testingWaitHeldFree(t *testing.T, lease *ClientLease) *ClientLeaseHold {
	t.Helper()
	deadline := time.After(testingScaled(10 * time.Second))
	for {
		if hold := lease.TryAcquire(); hold != nil {
			return hold
		}
		select {
		case <-deadline:
			t.Fatal("the lease was not let go")
			return nil
		case <-time.After(time.Millisecond):
		}
	}
}

func TestAppProviderNeverStopsTheClient(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusInvalid)
	device := host.waitStarted(t)
	fixture.waitStatus(AppProviderStatusRunning)

	fixture.provider.SetProvideControlMode(ProvideControlModeNever)
	testingAwait(t, device.closeRequest, "the device's close")
	fixture.waitStatus(AppProviderStatusOff)
	connect.AssertEqual(t, fixture.provider.GetProvidesWhileVpnOff(), false)
	testingWaitHeldFree(t, fixture.tunnelLease(fixture.instanceId))
}

// A sign-out closes the device first, then wipes the provider's storage, and
// forgets the identity it hands the tunnel.
func TestAppProviderSignOutClosesThenWipes(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	device := host.waitStarted(t)
	fixture.waitStatus(AppProviderStatusRunning)

	fixture.provider.SignOut()
	fixture.waitAction(appProviderActionSignOut)
	testingAwait(t, device.closeRequest, "the device's close")
	events := host.eventList()
	connect.AssertEqual(t, events[len(events)-1], "sign out "+fixture.clientId.String())
	connect.AssertEqual(t, fixture.provider.GetClientIdentityJson(), "")
	connect.AssertEqual(t, fixture.provider.GetStatus(), AppProviderStatusOff)
	testingWaitHeldFree(t, fixture.tunnelLease(fixture.instanceId))
}

// Another client restarts under its own lease, after the old device closed.
func TestAppProviderAnotherClientRestartsUnderItsOwnLease(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	first := host.waitStarted(t)

	nextInstanceId := NewId()
	nextClientId := connect.NewId()
	fixture.provider.SetIdentity(`{"key":{"host_name":"test","env_name":"test"}}`, testingByJwt(nextClientId), nextInstanceId)
	testingAwait(t, first.closeRequest, "the device's close")
	second := host.waitStarted(t)
	testingAwait(t, first.done(), "the device's close completing")
	connect.AssertEqual(t, second.identity.clientId, nextClientId.String())
	// the test leases share one port, so the leases are read from the app's
	// side: the old instance's is let go, the new one's is held
	fixture.leaseLock.Lock()
	firstLease := fixture.leases[fixture.instanceId.String()]
	secondLease := fixture.leases[nextInstanceId.String()]
	fixture.leaseLock.Unlock()
	connect.AssertEqual(t, firstLease.GetHeld(), false)
	connect.AssertEqual(t, secondLease.GetHeld(), true)
}

// The client of testingByJwt, issued later.
func testingRefreshedByJwt(clientId connect.Id) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(
		`{"client_id":"%s","device_id":"00000000-0000-0000-0000-000000000002","network_id":"%s","user_id":"00000000-0000-0000-0000-000000000003","iat":1800000000}`,
		clientId,
		testingByJwtNetworkId,
	)))
	return fmt.Sprintf("%s.%s.", header, payload)
}

func TestAppProviderRefreshedCredentialKeepsTheDevice(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	device := host.waitStarted(t)
	fixture.waitStatus(AppProviderStatusRunning)

	// the same client, a newer credential
	fixture.provider.SetIdentity(`{"key":{"host_name":"test","env_name":"test"}}`, testingRefreshedByJwt(fixture.clientId), fixture.instanceId)
	fixture.provider.SetProvidePaused(true)
	fixture.waitAction(appProviderActionApply)
	select {
	case <-device.closeRequest:
		t.Fatal("a refreshed credential restarted the device")
	default:
	}
	device.stateLock.Lock()
	paused := device.paused
	device.stateLock.Unlock()
	connect.AssertEqual(t, paused, true)

	fixture.provider.SetRpcServer("server", "client", "127.0.0.1:12043")
	fixture.waitAction(appProviderActionApply)
	device.stateLock.Lock()
	rpc := device.rpc
	device.stateLock.Unlock()
	connect.AssertEqual(t, rpc.hostPort, "127.0.0.1:12043")
	host.assertNoStart(t)
}

// A device that closes on its own lets its hold go and starts again after the
// backoff.
func TestAppProviderDeviceThatClosesOnItsOwnRestarts(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	first := host.waitStarted(t)

	first.finish()
	second := host.waitStarted(t)
	connect.AssertNotEqual(t, second, first)
	fixture.waitStatus(AppProviderStatusRunning)
}

// A device that fails to build lets the lease go at once, so the tunnel is
// never kept waiting by a client that does not run.
func TestAppProviderStartFailureLetsTheLeaseGo(t *testing.T) {
	host := newTestingAppProviderHost()
	host.startErr = errors.New("synthetic start failure")
	settings := defaultAppProviderSettings()
	settings.LeaseSettings = testingClientLeaseSettings(t)
	settings.AcquireRetryInterval = 5 * time.Millisecond
	// long enough that the test sees the lease free between attempts
	settings.RestartBackoff = time.Hour
	settings.RestartBackoffMax = time.Hour
	fixture := newTestingAppProviderFixtureWithSettings(t, host, settings)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	fixture.waitAction(appProviderActionStartDevice)
	testingWaitHeldFree(t, fixture.tunnelLease(fixture.instanceId))
	fixture.waitStatus(AppProviderStatusWaiting)
}

// A second copy of the app never takes the client from the first.
func TestAppProviderSecondAppWaitsForTheFirst(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	first := host.waitStarted(t)
	fixture.waitStatus(AppProviderStatusRunning)

	otherHost := newTestingAppProviderHost()
	other := newTestingAppProviderFixtureWithSettings(t, otherHost, fixture.settings)
	other.instanceId = fixture.instanceId
	other.clientId = fixture.clientId
	other.byClientJwt = fixture.byClientJwt
	other.signIn()
	other.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	other.waitAction(appProviderActionAcquire)
	other.waitStatus(AppProviderStatusWaiting)
	otherHost.assertNoStart(t)
	select {
	case <-first.closeRequest:
		t.Fatal("the second app took the client")
	default:
	}

	fixture.provider.SetProvideControlMode(ProvideControlModeNever)
	otherHost.waitStarted(t)
	other.waitStatus(AppProviderStatusRunning)
}

// The tunnel's identity is written before the app's next device starts, and
// is what the app hands the next tunnel.
func TestAppProviderAdoptsTheTunnelIdentityBeforeItsNextStart(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusConnected)
	fixture.waitAction(appProviderActionReadIdentity)
	connect.AssertEqual(t, fixture.provider.GetClientIdentityJson(), "")

	document := &clientIdentityDocument{
		Version:       clientIdentityDocumentVersion,
		NetworkId:     testingByJwtNetworkId,
		ClientKeySeed: testingSeed(11),
	}
	documentJson, err := document.toJson()
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, fixture.provider.AdoptClientIdentityJson(documentJson), nil)
	fixture.waitAction(appProviderActionAdoptIdentity)
	connect.AssertEqual(t, fixture.provider.GetClientIdentityJson(), documentJson)

	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	host.waitStarted(t)
	events := host.eventList()
	adoptAt, startAt := -1, -1
	for i, event := range events {
		switch event {
		case "adopt " + fixture.clientId.String():
			adoptAt = i
		case "start " + fixture.clientId.String():
			if startAt < 0 {
				startAt = i
			}
		}
	}
	connect.AssertEqual(t, 0 <= adoptAt && adoptAt < startAt, true)

	connect.AssertNotEqual(t, fixture.provider.AdoptClientIdentityJson("not a document"), nil)
}

// A request that reached the lease as its last hold ended is not left pending:
// the next VPN status brings the client back.
func TestAppProviderStaleReleaseRequestDoesNotBlock(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusConnected)
	fixture.waitAction(appProviderActionReadIdentity)

	(&appProviderReleaseRequest{provider: fixture.provider}).ClientLeaseReleaseRequested()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	host.waitStarted(t)
	fixture.waitStatus(AppProviderStatusRunning)
}

// The provider's close never lets the lease go under a client that is still
// closing.
func TestAppProviderCloseKeepsTheLeaseUntilTheDeviceCloses(t *testing.T) {
	host := newTestingAppProviderHost()
	closeGate := make(chan struct{})
	host.closeGate = closeGate
	settings := defaultAppProviderSettings()
	settings.LeaseSettings = testingClientLeaseSettings(t)
	settings.AcquireRetryInterval = 5 * time.Millisecond
	settings.CloseTimeout = 10 * time.Millisecond
	fixture := newTestingAppProviderFixtureWithSettings(t, host, settings)
	fixture.signIn()
	fixture.provider.SetTunnelStatus(AppProviderTunnelStatusDisconnected)
	device := host.waitStarted(t)
	fixture.waitStatus(AppProviderStatusRunning)

	fixture.provider.Close()
	testingAwait(t, device.closeRequest, "the device's close")
	tunnel := fixture.tunnelLease(fixture.instanceId)
	connect.AssertEqual(t, tunnel.TryAcquire() == nil, true)

	close(closeGate)
	testingWaitHeldFree(t, tunnel)
	host.stateLock.Lock()
	closed := host.closed
	host.stateLock.Unlock()
	connect.AssertEqual(t, closed, true)
}

func TestAppProviderUnrecognizedTunnelStatusIsUnknown(t *testing.T) {
	host := newTestingAppProviderHost()
	fixture := newTestingAppProviderFixture(t, host)
	fixture.signIn()
	fixture.provider.SetTunnelStatus("sideways")
	fixture.waitAction(appProviderActionReadIdentity)
	host.assertNoStart(t)
	fixture.provider.stateLock.Lock()
	status := fixture.provider.inputs.tunnelStatus
	fixture.provider.stateLock.Unlock()
	connect.AssertEqual(t, status, AppProviderTunnelStatusUnknown)
}
