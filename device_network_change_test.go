package sdk

// device_network_change_test.go -- the network changes the host reports
// (device_network_change.go): the events each report makes, NoNetwork on the
// transport delay, which follows only the host's own report, the transport
// quality starting over when the network comes back, and the events crossing
// the device rpc, also to a device process that predates them.

import (
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Queues each network change it hears.
type testingNetworkChangeListener struct {
	changes chan networkChange
}

func newTestingNetworkChangeListener() *testingNetworkChangeListener {
	return &testingNetworkChangeListener{
		changes: make(chan networkChange, 64),
	}
}

func (self *testingNetworkChangeListener) networkChanged(change networkChange) {
	self.changes <- change
}

func (self *testingNetworkChangeListener) next(t *testing.T, message string) networkChange {
	t.Helper()
	select {
	case change := <-self.changes:
		return change
	case <-time.After(30 * time.Second):
		t.Fatal(message)
		return ""
	}
}

// Fails if a change is already queued. For changes reported on the caller's
// goroutine, which are queued by the time the report returns.
func (self *testingNetworkChangeListener) requireNone(t *testing.T, message string) {
	t.Helper()
	select {
	case change := <-self.changes:
		t.Fatalf("%s: %s", message, change)
	default:
	}
}

// A device whose destinations build multi clients with no transports, as the
// transport delay tests use.
func testNetworkChangeDevice(t *testing.T) *DeviceLocal {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatalf("network space: %v", err)
	}
	settings := DefaultDeviceLocalSettings()
	testTransportDelayDeviceSettings(settings)
	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId())
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	t.Cleanup(device.Close)
	return device
}

// Each report of the host is one change: the network coming back and going
// away, a move to another network, and a change of quality. A report that
// changes nothing is no change.
func TestDeviceLocalNetworkChanges(t *testing.T) {
	device := testNetworkChangeDevice(t)
	listener := newTestingNetworkChangeListener()
	sub := device.addNetworkChangeListener(listener)
	defer sub.Close()

	// the default is offline, so a first report of offline changes nothing
	device.SetOffline(true)
	listener.requireNone(t, "the first report of the default made a change")
	device.SetOffline(false)
	connect.AssertEqual(t, listener.next(t, "the network came back with no change"), networkChangeBack)
	device.SetOffline(false)
	listener.requireNone(t, "a repeated report made a change")
	device.SetOffline(true)
	connect.AssertEqual(t, listener.next(t, "the network went away with no change"), networkChangeLost)

	device.NetworkQualityChanged()
	connect.AssertEqual(t, listener.next(t, "the quality changed with no change"), networkChangeQuality)
	// a move is delivered on the device's own goroutine
	device.NetworkChanged()
	connect.AssertEqual(t, listener.next(t, "the device moved with no change"), networkChangePath)

	sub.Close()
	device.NetworkQualityChanged()
	listener.requireNone(t, "a closed listener heard a change")
}

// NoNetwork is the host's own report: false while the device's offline state
// is only its default, and then what the host last said. The listeners hear
// it change.
func TestDeviceLocalNoNetworkFollowsTheHostReport(t *testing.T) {
	device := testNetworkChangeDevice(t)
	if !device.GetOffline() {
		t.Fatal("the device does not start offline")
	}
	if device.GetTransportDelay().NoNetwork {
		t.Fatal("a device whose host never reported the network says there is none")
	}
	listener := newTestingTransportDelayListener()
	sub := device.AddTransportDelayChangeListener(listener)
	defer sub.Close()

	// the host's first report is the default value
	device.SetOffline(true)
	connect.AssertEqual(t, listener.next(t, "the report of no network reached no listener"), &TransportDelay{NoNetwork: true})
	connect.AssertEqual(t, device.GetTransportDelay(), &TransportDelay{NoNetwork: true})

	device.SetOffline(false)
	connect.AssertEqual(t, listener.next(t, "the network's return reached no listener"), noneTransportDelay())
	connect.AssertEqual(t, device.GetTransportDelay(), noneTransportDelay())
}

// A slow connection, then no network: the readout says no network and keeps
// the levels. When the network comes back, what was measured before says
// nothing about it: the readout starts over from normal operation, so the
// apps do not call the connection slow the moment it returns.
func TestDeviceLocalNetworkBackStartsTheTransportQualityOver(t *testing.T) {
	device := testNetworkChangeDevice(t)
	device.SetOffline(false)
	testTransportDelayConnect(device)
	multi, generation := testTransportDelayMultiClient(t, device)
	listener := newTestingTransportDelayListener()
	sub := device.AddTransportDelayChangeListener(listener)
	defer sub.Close()

	testTransportDelayFeedBad(device, generation, multi, connect.NewId(), time.Now())
	connect.AssertEqual(t, listener.next(t, "the bad seconds reached no listener"), testTransportDelayBad)

	device.SetOffline(true)
	noNetwork := *testTransportDelayBad
	noNetwork.NoNetwork = true
	connect.AssertEqual(t, listener.next(t, "no network reached no listener"), &noNetwork)

	device.SetOffline(false)
	connect.AssertEqual(t, listener.next(t, "the network's return reached no listener"), noneTransportDelay())
	connect.AssertEqual(t, device.GetTransportDelay(), noneTransportDelay())

	// the transports go on measuring the network that is back
	testTransportDelayFeedBad(device, generation, multi, connect.NewId(), time.Now())
	connect.AssertEqual(t, listener.next(t, "the new network's seconds reached no listener"), testTransportDelayBad)
}

// The transports tried for a minute with no network. When it comes back the
// stall starts over: a transport that connects promptly on the new network
// leaves the level at 0, where the minute would have read as the worst level
// for the evidence window after it.
func TestTransportConnectWindowRestartStalls(t *testing.T) {
	connectWindow, delayWindow := testTransportConnectWindows()
	base := testTransportConnectBase()
	carriers := testTransportConnectAdd(t, connectWindow, base, 2)
	testTransportConnectExpectLevel(t, connectWindow, delayWindow, base, 60, 1)

	connectWindow.restartStalls(testTransportConnectAt(base, 60))
	testTransportConnectExpectLevel(t, connectWindow, delayWindow, base, 60, 0)
	testTransportConnectExpectLevel(t, connectWindow, delayWindow, base, 62, 0)
	for _, carrier := range carriers {
		testTransportConnectConnect(t, connectWindow, carrier, connect.TransportModeH1, testTransportConnectAt(base, 62))
	}
	testTransportConnectExpectLevel(t, connectWindow, delayWindow, base, 63, 0)
	if score, _ := connectWindow.evaluate(testTransportConnectAt(base, 63)); score.stall != 0 || len(connectWindow.endedStalls) != 0 {
		t.Fatalf("the restart kept the stall from before: %+v ended %+v", score, connectWindow.endedStalls)
	}

	// a stall on the new network still counts
	testTransportConnectLose(t, connectWindow, carriers[0], testTransportConnectAt(base, 70))
	testTransportConnectLose(t, connectWindow, carriers[1], testTransportConnectAt(base, 70))
	testTransportConnectExpectLevel(t, connectWindow, delayWindow, base, 90, 1)
}

// The device process's changes cross the device rpc, and so does NoNetwork.
func TestDeviceRemoteNetworkChanges(t *testing.T) {
	_, networkSpace := testExtenderStatusSpace(t)
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(
		t,
		networkSpace,
		testTransportDelayDeviceSettings,
	)
	listener := newTestingNetworkChangeListener()
	sub := deviceRemote.addNetworkChangeListener(listener)
	defer sub.Close()

	deviceLocal.SetOffline(false)
	connect.AssertEqual(t, listener.next(t, "the network's return reached no remote listener"), networkChangeBack)
	if deviceRemote.GetTransportDelay().NoNetwork {
		t.Fatal("the remote reads no network while there is one")
	}

	deviceLocal.SetOffline(true)
	connect.AssertEqual(t, listener.next(t, "no network reached no remote listener"), networkChangeLost)
	if !deviceRemote.GetTransportDelay().NoNetwork {
		t.Fatal("the remote does not read no network")
	}

	deviceLocal.NetworkQualityChanged()
	connect.AssertEqual(t, listener.next(t, "the quality change reached no remote listener"), networkChangeQuality)
	deviceLocal.NetworkChanged()
	connect.AssertEqual(t, listener.next(t, "the move reached no remote listener"), networkChangePath)

	// a resync keeps the listener: the new sync carries it to the device
	synced := deviceRemote.syncMonitor.NotifyChannel()
	deviceRemote.Sync()
	select {
	case <-synced:
	case <-time.After(30 * time.Second):
		t.Fatal("the device remote did not sync again")
	}
	deviceLocal.NetworkQualityChanged()
	connect.AssertEqual(t, listener.next(t, "the resync lost the remote listener"), networkChangeQuality)
}

// An app updated ahead of the device process it is attached to keeps its rpc
// session: the device process answers no network change listener.
func TestDeviceRemoteNetworkChangesWithoutTheMethods(t *testing.T) {
	deviceRemote := newTestDeviceRemoteWithNoService(t)
	service := testExtenderProvideDeviceProcess(t, deviceRemote, &testingOptionalMethodRpc{})

	sub := deviceRemote.addNetworkChangeListener(newTestingNetworkChangeListener())
	defer sub.Close()

	if !deviceRemote.GetRemoteConnected() {
		t.Fatal("the missing network change methods tore the rpc session down")
	}
	var reply bool
	if err := service.Call("DeviceLocalRpc.Ping", true, &reply); err != nil || !reply {
		t.Fatalf("the rpc session did not survive: reply = %t err = %v", reply, err)
	}
}
