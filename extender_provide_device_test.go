package sdk

import (
	"context"
	"net"
	"net/rpc"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The provider extender status and setting across the device rpc (EXTENDER.md
// N2, N6): the remote reports what the device process derived, the last value
// stands while the device is out of contact, a device process too old to
// answer reports the role unsupported, and the setting round trips.

// A device process that answers the provider extender surface, for the cases
// that need the remote pointed at something other than a real DeviceLocalRpc.
type testingExtenderProvideRpc struct {
	stateLock       sync.Mutex
	status          *ExtenderProvideStatus
	provideExtender bool
	setCount        int
}

func (self *testingExtenderProvideRpc) Ping(_ bool, reply *bool) error {
	*reply = true
	return nil
}

func (self *testingExtenderProvideRpc) GetExtenderProvideStatus(
	_ RpcNoArg,
	status **ExtenderProvideStatus,
) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	*status = cloneExtenderProvideStatus(self.status)
	return nil
}

func (self *testingExtenderProvideRpc) GetProvideExtender(
	_ RpcNoArg,
	provideExtender *bool,
) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	*provideExtender = self.provideExtender
	return nil
}

func (self *testingExtenderProvideRpc) SetProvideExtender(
	provideExtender bool,
	_ RpcVoid,
) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.provideExtender = provideExtender
	self.setCount += 1
	return nil
}

func (self *testingExtenderProvideRpc) sets() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.setCount
}

// A device process that answers the extender stats, for the read-through
// cases the real device cannot produce without a running role.
type testingExtenderStatsRpc struct {
	stateLock sync.Mutex
	stats     *ExtenderStats
}

func (self *testingExtenderStatsRpc) Ping(_ bool, reply *bool) error {
	*reply = true
	return nil
}

func (self *testingExtenderStatsRpc) GetExtenderStats(
	_ RpcNoArg,
	stats **DeviceRemoteExtenderStats,
) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	var copied *ExtenderStats
	if self.stats != nil {
		statsCopy := *self.stats
		copied = &statsCopy
	}
	*stats = &DeviceRemoteExtenderStats{ExtenderStats: copied}
	return nil
}

func (self *testingExtenderStatsRpc) setStats(stats *ExtenderStats) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.stats = stats
}

// Points a device remote at an in-process rpc server serving deviceProcess as
// DeviceLocalRpc, the way the ios app process reaches the tunnel extension.
// Mirrors TestDeviceRemoteControlIpFamilyStatusIsTheDeviceProcessAnswer.
func testExtenderProvideDeviceProcess(
	t *testing.T,
	deviceRemote *DeviceRemote,
	deviceProcess any,
) *rpcClientWithTimeout {
	t.Helper()

	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		clientConn.Close()
		serverConn.Close()
	})

	server := rpc.NewServer()
	if err := server.RegisterName("DeviceLocalRpc", deviceProcess); err != nil {
		t.Fatal(err)
	}
	go server.ServeConn(serverConn)

	settings := defaultDeviceRpcSettings()
	service := &rpcClientWithTimeout{
		ctx:         context.Background(),
		log:         settings.logger(),
		timeout:     settings.RpcCallTimeout,
		closeClient: clientConn.Close,
		client:      newDeviceRpcClient(clientConn),
	}
	t.Cleanup(func() { service.Close() })

	deviceRemote.stateLock.Lock()
	defer deviceRemote.stateLock.Unlock()
	deviceRemote.service = service
	deviceRemote.remoteConnected = true
	return service
}

// A remote built before its device process exists -- an app started while the
// daemon is down -- and the function that brings the device up on the
// remote's address and waits for the sync that follows.
func testExtenderProvideRemoteBeforeLocal(
	t *testing.T,
	networkSpace *NetworkSpace,
) (*DeviceRemote, func() *DeviceLocal) {
	t.Helper()

	clientId := connect.NewId()
	instanceId := NewId()
	settings := defaultDeviceRpcSettings()
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace, "", instanceId, settings, clientId, testing_deviceRpcDialer(settings),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testingCloseAndJoin(t, "deviceRemote", deviceRemote) })
	if deviceRemote.GetRemoteConnected() {
		t.Fatal("the remote found a device process before one was started")
	}

	bringUp := func() *DeviceLocal {
		t.Helper()
		localSettings := testExtenderStatusDeviceSettings()
		localSettings.EnableRpc = true
		deviceLocal, err := newDeviceLocalWithOverrides(
			networkSpace, "", "", "", "", instanceId, localSettings, clientId,
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { testingCloseAndJoin(t, "deviceLocal", deviceLocal) })
		deviceRemote.Sync()
		if !deviceRemote.waitForSync(30 * time.Second) {
			t.Fatal("the device remote did not sync after the device came up")
		}
		return deviceLocal
	}
	return deviceRemote, bringUp
}

// Waits until the remote has noticed the device process is gone. A closed
// device's rpc session dies asynchronously, and a session still open would
// answer for the closed device, so a read before this is not the unreachable
// path.
func testWaitRemoteDisconnected(t *testing.T, deviceRemote *DeviceRemote) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for deviceRemote.GetRemoteConnected() {
		if !time.Now().Before(deadline) {
			t.Fatal("the remote never noticed the device process was gone")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Waits until the local device reports the state.
func testWaitExtenderProvideState(t *testing.T, deviceLocal *DeviceLocal, state string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for deviceLocal.GetExtenderProvideStatus().State != state {
		if !time.Now().Before(deadline) {
			t.Fatalf(
				"the device never reported %s, last = %+v",
				state,
				deviceLocal.GetExtenderProvideStatus(),
			)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func testQueuedProvideExtender(deviceRemote *DeviceRemote) deviceRemoteValue[bool] {
	deviceRemote.stateLock.Lock()
	defer deviceRemote.stateLock.Unlock()
	return deviceRemote.state.ProvideExtender
}

// The status a remote reads is the one the device process derived, State and
// Reason included: the rule of N3 runs once, where the role is (N2).
func TestDeviceRemoteExtenderProvideStatus(t *testing.T) {
	_, networkSpace := testExtenderStatusSpace(t)
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemote(t, networkSpace)

	local := deviceLocal.GetExtenderProvideStatus()
	// the device derived a state rather than leaving the field for the app
	if local.State == "" {
		t.Fatal("the local device reported no provider extender state")
	}
	connect.AssertEqual(t, local.Supported, extenderProvideSupported)
	// once the getter's read in the background lands
	// (device_remote_getter_read.go)
	connect.AssertEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetExtenderProvideStatus), local)

	// the setting is the half of N3 the user owns, and it crosses as the
	// derived state, not as the raw fields: off whatever else is true
	deviceLocal.SetProvideExtender(false)
	connect.AssertEqual(
		t,
		deviceLocal.GetExtenderProvideStatus().State,
		ExtenderProvideStateOff,
	)
	connect.AssertEqual(
		t,
		testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetExtenderProvideStatus).State,
		ExtenderProvideStateOff,
	)
	connect.AssertEqual(t, deviceRemote.GetExtenderProvideStatus(), deviceLocal.GetExtenderProvideStatus())
}

// The setting reads and writes through the rpc, in both directions (N2, N4).
func TestDeviceRemoteProvideExtenderSetting(t *testing.T) {
	_, networkSpace := testExtenderStatusSpace(t)
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemote(t, networkSpace)

	// default on, for desktop and the miner alike (N4)
	connect.AssertEqual(t, deviceRemote.GetProvideExtender(), true)

	deviceRemote.SetProvideExtender(false)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	// the device process persisted it, which is what makes it survive a
	// restart of the app process
	connect.AssertEqual(t, deviceLocal.GetProvideExtender(), false)
	connect.AssertEqual(t, deviceRemote.GetProvideExtender(), false)

	// and a change made on the device is what the remote reads back, once
	// the getter's read in the background lands (device_remote_getter_read.go)
	deviceLocal.SetProvideExtender(true)
	connect.AssertEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetProvideExtender), true)
}

// Turned off while the daemon is down, the setting reads back off at once and
// reaches the device at the next sync, as the provide mode does (N2).
func TestDeviceRemoteQueuesTheProvideExtenderSettingWhileUnreachable(t *testing.T) {
	_, networkSpace := testExtenderStatusSpace(t)
	deviceRemote, bringUp := testExtenderProvideRemoteBeforeLocal(t, networkSpace)

	deviceRemote.SetProvideExtender(false)
	// the toggle does not snap back while the daemon is down
	connect.AssertEqual(t, deviceRemote.GetProvideExtender(), false)
	if queued := testQueuedProvideExtender(deviceRemote); !queued.IsSet || queued.Value {
		t.Fatalf("queued = %+v, expected off queued for replay", queued)
	}

	deviceLocal := bringUp()

	// the remote never writes the setting itself, so an off on the device can
	// only have come across the sync
	connect.AssertEqual(t, deviceLocal.GetProvideExtender(), false)
	if queued := testQueuedProvideExtender(deviceRemote); queued.IsSet {
		t.Fatalf("queued = %+v after the sync, expected nothing left to replay", queued)
	}
	connect.AssertEqual(t, deviceRemote.GetProvideExtender(), false)
}

// With the device process gone the remote reads the last value it read or
// wrote, not the default, so a setting the user turned off stays off in the
// ui while the daemon restarts (N2).
func TestDeviceRemoteProvideExtenderLastKnownWhileUnreachable(t *testing.T) {
	_, networkSpace := testExtenderStatusSpace(t)
	var startupReconnect <-chan struct{}
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(
		t, networkSpace, nil, func(remote *DeviceRemote) {
			if !remote.waitForSync(30*time.Second) || remote.getService() == nil {
				t.Fatal("automatic startup did not publish a forward RPC service")
			}
			startupReconnect = remote.reconnectMonitor.NotifyChannel()
		},
	)
	// A redundant Sync closes this exact channel synchronously, even if the
	// RPC owner has yet to retire the already-published service.
	select {
	case <-startupReconnect:
		t.Fatal("local-first fixture requested another sync after publishing its first RPC service")
	default:
	}

	deviceRemote.SetProvideExtender(false)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	connect.AssertEqual(t, deviceLocal.GetProvideExtender(), false)
	if queued := testQueuedProvideExtender(deviceRemote); queued.IsSet {
		t.Fatalf("queued = %+v, expected a write the device took to leave nothing queued", queued)
	}

	testingCloseAndJoin(t, "deviceLocal", deviceLocal)
	testWaitRemoteDisconnected(t, deviceRemote)

	// the default is on, so reading off here is the last known value
	connect.AssertEqual(t, deviceRemote.GetProvideExtender(), false)
}

// The last known value the sync seeds is what a remote that never read or wrote
// the setting answers once the device process is gone (N2): with no read and no
// write, the sync response is its only writer.
func TestDeviceRemoteProvideExtenderSeededBySync(t *testing.T) {
	_, networkSpace := testExtenderStatusSpace(t)
	// off on the device before the remote first syncs
	if err := networkSpace.asyncLocalState.GetLocalState().SetProvideExtender(false); err != nil {
		t.Fatal(err)
	}
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemote(t, networkSpace)
	connect.AssertEqual(t, deviceLocal.GetProvideExtender(), false)

	testingCloseAndJoin(t, "deviceLocal", deviceLocal)
	testWaitRemoteDisconnected(t, deviceRemote)

	// the default is on and nothing was queued, so off can only be the seed
	if queued := testQueuedProvideExtender(deviceRemote); queued.IsSet {
		t.Fatalf("queued = %+v, expected nothing queued", queued)
	}
	connect.AssertEqual(t, deviceRemote.GetProvideExtender(), false)
}

// A change on the device reaches the remote's listener, through the local
// device's coalesced callback and the rpc listener registry (N2, N6).
func TestDeviceRemoteExtenderProvideStatusListener(t *testing.T) {
	_, networkSpace := testExtenderStatusSpace(t)
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemote(t, networkSpace)

	statuses := make(chan *ExtenderProvideStatus, 8)
	sub := deviceRemote.AddExtenderProvideStatusChangeListener(
		extenderProvideStatusChangeListenerFunc(func(status *ExtenderProvideStatus) {
			select {
			case statuses <- status:
			default:
			}
		}),
	)
	defer sub.Close()

	deviceLocal.SetProvideExtender(false)

	deadline := time.After(60 * time.Second)
	for {
		select {
		case changed := <-statuses:
			if changed == nil {
				t.Fatal("the remote was handed no status")
			}
			if changed.State == ExtenderProvideStateOff {
				return
			}
		case <-deadline:
			t.Fatal("the provider extender status never crossed the rpc to the remote")
		}
	}
}

// A listener added while the daemon is down is carried by the next sync, and
// the device replays the current status to it, so a row opened before the
// daemon came up fills in without waiting for a change (N2). Closing its sub
// removes the device's subscription over the rpc.
func TestDeviceRemoteExtenderProvideStatusListenerReplaysAtSync(t *testing.T) {
	_, networkSpace := testExtenderStatusSpace(t)
	deviceRemote, bringUp := testExtenderProvideRemoteBeforeLocal(t, networkSpace)

	statuses := make(chan *ExtenderProvideStatus, 8)
	sub := deviceRemote.AddExtenderProvideStatusChangeListener(
		extenderProvideStatusChangeListenerFunc(func(status *ExtenderProvideStatus) {
			select {
			case statuses <- status:
			default:
			}
		}),
	)

	deviceLocal := bringUp()

	select {
	case status := <-statuses:
		// nothing changes on the device, so the level it replayed is what it
		// reports now
		connect.AssertEqual(t, status, deviceLocal.GetExtenderProvideStatus())
	case <-time.After(60 * time.Second):
		t.Fatal("the device never replayed the status to a listener added before it came up")
	}
	// the listener id crossed in the sync: the device holds one subscription
	// for the rpc
	connect.AssertEqual(t, len(deviceLocal.extenderProvideStatusChangeListeners.Get()), 1)

	sub.Close()
	connect.AssertEqual(t, len(deviceLocal.extenderProvideStatusChangeListeners.Get()), 0)
}

// The last status the remote read, not only the last one pushed, stands while
// the device process is gone (N2, K5).
func TestDeviceRemoteExtenderProvideStatusReadCacheSurvivesServiceLoss(t *testing.T) {
	if !extenderProvideSupported {
		t.Skip("a build with no role answers off in every state")
	}
	_, networkSpace := testExtenderStatusSpace(t)
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(
		t,
		networkSpace,
		func(settings *DeviceLocalSettings) {
			settings.AllowProvider = true
		},
	)

	// providing with no role (the suite runs none) is setting_up, which a
	// closed device cannot answer: a session still open after the close would
	// answer not_providing, so the cache and a live read differ
	deviceLocal.SetProvideMode(ProvideModePublic)
	testWaitExtenderProvideState(t, deviceLocal, ExtenderProvideStateSettingUp)

	// no listener is registered, so nothing is pushed: the getter's read in
	// the background is the only writer of the cache here
	read := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetExtenderProvideStatus)
	connect.AssertEqual(t, read.State, ExtenderProvideStateSettingUp)

	testingCloseAndJoin(t, "deviceLocal", deviceLocal)
	testWaitRemoteDisconnected(t, deviceRemote)

	connect.AssertEqual(t, deviceRemote.GetExtenderProvideStatus(), read)
}

// With the device process down the remote answers the last readout it saw, and
// the unsupported status when it has never seen one (N2).
func TestDeviceRemoteExtenderProvideStatusCachesTheLastValue(t *testing.T) {
	deviceRemote := newTestDeviceRemoteWithNoService(t)

	// never observed: unsupported, never nil, so the row is hidden rather
	// than drawn dead (N1)
	status := deviceRemote.GetExtenderProvideStatus()
	if status == nil {
		t.Fatal("a remote with no service reported no status")
	}
	connect.AssertEqual(t, status.Supported, false)
	connect.AssertEqual(t, status.State, ExtenderProvideStateOff)
	// the setting reads the local default, which is on (N4)
	connect.AssertEqual(t, deviceRemote.GetProvideExtender(), true)

	// the device process publishes one before it goes away
	published := &ExtenderProvideStatus{
		Supported:           true,
		State:               ExtenderProvideStateActive,
		Reason:              "the operator refused the activation",
		Enabled:             true,
		Listening:           true,
		ActivatedV4:         true,
		Ipv4:                "192.0.2.10",
		LastActivationTime:  1757000000000,
		LastActivationError: "the operator refused the activation",
		DnsPorts:            "53,4053",
		ConnectionCount:     3,
	}
	deviceRemote.extenderProvideStatusChanged(published)

	// the service is still down, and the getter answers what was published
	cached := deviceRemote.GetExtenderProvideStatus()
	connect.AssertEqual(t, cached, published)
	// the cache hands back a copy, so a caller that mutates its status does
	// not rewrite what the next reader sees
	cached.State = ExtenderProvideStateOff
	cached.Ipv4 = "203.0.113.1"
	connect.AssertEqual(
		t,
		deviceRemote.GetExtenderProvideStatus().State,
		ExtenderProvideStateActive,
	)
	connect.AssertEqual(t, deviceRemote.GetExtenderProvideStatus().Ipv4, "192.0.2.10")
}

// An app updated ahead of the device process it is attached to reads the
// unsupported status and the default setting, and keeps its rpc session: the
// row is hidden, and losing rpc control of the tunnel over a settings row
// would be a much worse trade (N1, N2).
func TestDeviceRemoteExtenderProvideWithoutTheMethods(t *testing.T) {
	deviceRemote := newTestDeviceRemoteWithNoService(t)
	// a device process that has the rest of the surface but none of these
	// methods
	service := testExtenderProvideDeviceProcess(t, deviceRemote, &testingOptionalMethodRpc{})

	status := deviceRemote.GetExtenderProvideStatus()
	connect.AssertEqual(t, status.Supported, false)
	connect.AssertEqual(t, status.State, ExtenderProvideStateOff)
	connect.AssertEqual(t, deviceRemote.GetProvideExtender(), true)
	// the setter is a write to a method that is not there, and is dropped
	// rather than queued, or it would replay on every reconnect
	deviceRemote.SetProvideExtender(false)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	if queued := testQueuedProvideExtender(deviceRemote); queued.IsSet {
		t.Fatalf("queued = %+v, expected a write the device process cannot take to be dropped", queued)
	}
	connect.AssertEqual(t, deviceRemote.GetProvideExtender(), true)
	// the listener add goes the same way
	sub := deviceRemote.AddExtenderProvideStatusChangeListener(
		extenderProvideStatusChangeListenerFunc(func(status *ExtenderProvideStatus) {}),
	)
	defer sub.Close()

	if !deviceRemote.GetRemoteConnected() {
		t.Fatal("the missing provider extender methods tore the rpc session down")
	}
	var reply bool
	if err := service.Call("DeviceLocalRpc.Ping", true, &reply); err != nil || !reply {
		t.Fatalf("the rpc session did not survive: reply = %t err = %v", reply, err)
	}
}

// A daemon downgraded under a running app answers the missing method, and the
// remote reports the role unsupported even though it holds a status from the
// newer process, so the row is hidden rather than left with a toggle that
// reaches nothing (N1, N2).
func TestDeviceRemoteExtenderProvideStatusMissingMethodDropsTheCache(t *testing.T) {
	deviceRemote := newTestDeviceRemoteWithNoService(t)
	deviceRemote.extenderProvideStatusChanged(&ExtenderProvideStatus{
		Supported:   true,
		State:       ExtenderProvideStateActive,
		Enabled:     true,
		Listening:   true,
		ActivatedV4: true,
		Ipv4:        "192.0.2.10",
	})
	// with no service the cached status stands
	connect.AssertEqual(
		t,
		deviceRemote.GetExtenderProvideStatus().State,
		ExtenderProvideStateActive,
	)

	testExtenderProvideDeviceProcess(t, deviceRemote, &testingOptionalMethodRpc{})

	connect.AssertEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetExtenderProvideStatus), unsupportedExtenderProvideStatus())
	deviceRemote.stateLock.Lock()
	cached := deviceRemote.lastExtenderProvideStatus
	deviceRemote.stateLock.Unlock()
	if cached != nil {
		t.Fatalf("cached = %+v, expected the newer process's status to be dropped", cached)
	}
	if !deviceRemote.GetRemoteConnected() {
		t.Fatal("the missing method tore the rpc session down")
	}
}

// The status crosses whole, with the state the device derived (N2). A device
// process that reports a state the app cannot compute for itself -- an
// activated family, a bind failure -- must arrive with it intact, which the
// getter answers once its read in the background lands
// (device_remote_getter_read.go).
func TestDeviceRemoteExtenderProvideStatusCrossesUnchanged(t *testing.T) {
	deviceRemote := newTestDeviceRemoteWithNoService(t)
	deviceProcess := &testingExtenderProvideRpc{
		provideExtender: true,
		status: &ExtenderProvideStatus{
			Supported:          true,
			State:              ExtenderProvideStateError,
			ErrorCase:          ExtenderProvideErrorListen,
			Reason:             "tcp: bind refused; quic: bind refused; dns: bind refused",
			Enabled:            true,
			ListenError:        "tcp: bind refused; quic: bind refused; dns: bind refused",
			LastActivationTime: 1757000000000,
			RevokedTime:        1757000001000,
			ConnectionCount:    7,
		},
	}
	testExtenderProvideDeviceProcess(t, deviceRemote, deviceProcess)

	connect.AssertEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetExtenderProvideStatus), deviceProcess.status)

	// and the setting round trips to the device process
	deviceRemote.SetProvideExtender(false)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	connect.AssertEqual(t, deviceProcess.sets(), 1)
	connect.AssertEqual(t, deviceRemote.GetProvideExtender(), false)
}

// A hosted device never runs the role (G1), so the setter never reaches it,
// on either side of the rpc.
func TestProvideExtenderHostedGuard(t *testing.T) {
	deviceRemote := newTestDeviceRemoteWithNoService(t)
	deviceProcess := &testingExtenderProvideRpc{provideExtender: true}
	testExtenderProvideDeviceProcess(t, deviceRemote, deviceProcess)
	deviceRemote.settings.DisableHostedIncompatible = true

	deviceRemote.SetProvideExtender(false)
	connect.AssertEqual(t, deviceProcess.sets(), 0)
	if queued := testQueuedProvideExtender(deviceRemote); queued.IsSet {
		t.Fatalf("queued = %+v, expected the hosted guard to queue nothing", queued)
	}

	// the rpc layer blocks it independently, for a local object that was not
	// constructed with the DeviceLocal guard
	_, networkSpace := testExtenderStatusSpace(t)
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace, "", "", "", "", NewId(), testExtenderStatusDeviceSettings(), connect.NewId(),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)
	localRpc := &DeviceLocalRpc{
		deviceLocal: deviceLocal,
		settings:    &deviceRpcSettings{DisableHostedIncompatible: true},
	}
	connect.AssertEqual(t, localRpc.SetProvideExtender(false, nil), nil)
	connect.AssertEqual(t, deviceLocal.GetProvideExtender(), true)

	// and the device itself refuses it when it is hosted, for a caller in the
	// same process that never crosses the rpc
	_, hostedSpace := testExtenderStatusSpace(t)
	hostedSettings := testExtenderStatusDeviceSettings()
	hostedSettings.HostedIncompatible = true
	hostedDevice, err := newDeviceLocalWithOverrides(
		hostedSpace, "", "", "", "", NewId(), hostedSettings, connect.NewId(),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer testingCloseAndJoin(t, "hostedDevice", hostedDevice)
	hostedDevice.SetProvideExtender(false)
	connect.AssertEqual(t, hostedDevice.GetProvideExtender(), true)
	// a hosted device cannot provide, so what it reports is not providing
	connect.AssertEqual(
		t,
		hostedDevice.GetExtenderProvideStatus().State,
		ExtenderProvideStateNotProviding,
	)
}

// The stats read through to the device process, where the role runs (O2): nil
// with no role over the real transport, and whatever the process answers,
// value or nil, when it has one.
func TestDeviceRemoteExtenderStats(t *testing.T) {
	_, networkSpace := testExtenderStatusSpace(t)
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemote(t, networkSpace)

	// the suite runs no role
	if stats := deviceLocal.GetExtenderStats(); stats != nil {
		t.Fatalf("local stats = %+v, expected nil", stats)
	}
	if stats := deviceRemote.GetExtenderStats(); stats != nil {
		t.Fatalf("remote stats = %+v, expected nil", stats)
	}
	if !deviceRemote.GetRemoteConnected() {
		t.Fatal("a nil answer tore the rpc session down")
	}

	remote := newTestDeviceRemoteWithNoService(t)
	deviceProcess := &testingExtenderStatsRpc{
		stats: &ExtenderStats{
			IngressByteCount: 1,
			IngressReadCount: 2,
			EgressByteCount:  3,
			EgressReadCount:  4,
		},
	}
	testExtenderProvideDeviceProcess(t, remote, deviceProcess)
	// once the getter's read in the background lands
	// (device_remote_getter_read.go)
	connect.AssertEqual(t, testingDeviceRemoteGetAfterRead(t, remote, remote.GetExtenderStats), &ExtenderStats{
		IngressByteCount: 1,
		IngressReadCount: 2,
		EgressByteCount:  3,
		EgressReadCount:  4,
	})
	deviceProcess.setStats(nil)
	if stats := testingDeviceRemoteGetAfterRead(t, remote, remote.GetExtenderStats); stats != nil {
		t.Fatalf("stats = %+v after the role stopped, expected nil", stats)
	}
}

// A device process from before the method answers nil and keeps its rpc
// session: the section is hidden for it anyway (N1), and losing rpc control of
// the tunnel over a chart would be the wrong trade.
func TestDeviceRemoteExtenderStatsWithoutTheMethod(t *testing.T) {
	deviceRemote := newTestDeviceRemoteWithNoService(t)
	service := testExtenderProvideDeviceProcess(t, deviceRemote, &testingOptionalMethodRpc{})

	if stats := deviceRemote.GetExtenderStats(); stats != nil {
		t.Fatalf("stats = %+v, expected nil", stats)
	}
	if !deviceRemote.GetRemoteConnected() {
		t.Fatal("the missing stats method tore the rpc session down")
	}
	var reply bool
	if err := service.Call("DeviceLocalRpc.Ping", true, &reply); err != nil || !reply {
		t.Fatalf("the rpc session did not survive: reply = %t err = %v", reply, err)
	}
}

// Unlike the status, the stats keep no last value: a device process out of
// contact answers nil, whatever it answered before (O2).
func TestDeviceRemoteExtenderStatsIsNilWhenUnreachable(t *testing.T) {
	deviceRemote := newTestDeviceRemoteWithNoService(t)
	if stats := deviceRemote.GetExtenderStats(); stats != nil {
		t.Fatalf("stats = %+v with no service, expected nil", stats)
	}

	testExtenderProvideDeviceProcess(t, deviceRemote, &testingExtenderStatsRpc{
		stats: &ExtenderStats{
			IngressByteCount: 64,
			IngressReadCount: 1,
			EgressByteCount:  96,
			EgressReadCount:  1,
		},
	})
	if stats := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetExtenderStats); stats == nil {
		t.Fatal("the device process's stats did not cross")
	}

	// the device process goes away
	func() {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		deviceRemote.service = nil
		deviceRemote.remoteConnected = false
	}()
	if stats := deviceRemote.GetExtenderStats(); stats != nil {
		t.Fatalf("stats = %+v with the device process gone, expected nil", stats)
	}
}

// Every field of the stats survives the rpc wire inside its wrapper, and no
// running role crosses as nil.
func TestRpcGobExtenderStatsComplete(t *testing.T) {
	seed := 0
	stats := &ExtenderStats{}
	fillNonZero(t, reflect.ValueOf(stats), &seed)

	wired := gobRoundTrip(t, &DeviceRemoteExtenderStats{ExtenderStats: stats})
	connect.AssertEqual(t, wired.ExtenderStats, stats)

	empty := gobRoundTrip(t, &DeviceRemoteExtenderStats{})
	if empty.ExtenderStats != nil {
		t.Fatalf("no stats crossed as %+v, expected nil", empty.ExtenderStats)
	}
}

// Every field of the status survives the rpc wire. It crosses as it stands
// rather than through a hand-written mirror, so this guards a future field
// gob cannot carry -- the defect device_rpc_mirror_test.go exists for.
func TestRpcGobExtenderProvideStatusComplete(t *testing.T) {
	seed := 0
	status := &ExtenderProvideStatus{}
	fillNonZero(t, reflect.ValueOf(status), &seed)

	wired := gobRoundTrip(t, status)
	connect.AssertEqual(t, wired, status)
}
