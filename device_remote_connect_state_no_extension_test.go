//go:build !ios_extension

// The tests of device_remote_connect_state_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of device_remote_connect_state_test.go
// builds there.
package sdk

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// With no rpc, the tap reaches the listeners and the view before it returns.
func TestDeviceRemoteConnectTapNotifiesWithoutRpc(t *testing.T) {
	deviceRemote, recorder := testingConnectStateRemote(t)
	controller := deviceRemote.OpenConnectViewController()
	defer deviceRemote.CloseViewController(controller)

	location := testingConnectStateLocation("tapped")
	controller.Connect(location)

	connect.AssertEqual(t, recorder.get(), []string{"location:tapped", "connect:true"})
	if status := controller.GetConnectionStatus(); status != DestinationSet && status != Connecting {
		t.Fatalf("connection status after the tap = %s, want the connecting state", status)
	}
	connect.AssertEqual(t, deviceRemote.GetConnectEnabled(), true)
	connect.AssertEqual(t, deviceRemote.GetConnectLocation().Name, "tapped")

	controller.Disconnect()

	connect.AssertEqual(t, recorder.get(), []string{
		"location:tapped", "connect:true",
		"location:nil", "connect:false",
	})
	connect.AssertEqual(t, controller.GetConnectionStatus(), Disconnected)
	connect.AssertEqual(t, deviceRemote.GetConnectEnabled(), false)
}

// A report the device made before it had the pending tap (the replay of a
// sync that started before the tap) must not flip the view back. The tap
// stays shown until the device reports it applied it, and that report is not
// announced a second time.
func TestDeviceRemoteConnectTapSurvivesStaleDeviceReport(t *testing.T) {
	deviceRemote, recorder := testingConnectStateRemote(t)
	controller := deviceRemote.OpenConnectViewController()
	defer deviceRemote.CloseViewController(controller)

	location := testingConnectStateLocation("tapped")
	controller.Connect(location)
	connect.AssertEqual(t, recorder.get(), []string{"location:tapped", "connect:true"})

	// the device's state before the tap
	testingReportConnectState(t, deviceRemote, nil, false)

	connect.AssertEqual(t, recorder.get(), []string{"location:tapped", "connect:true"})
	if status := controller.GetConnectionStatus(); status != DestinationSet && status != Connecting {
		t.Fatalf("a stale device report flipped the connection status to %s", status)
	}
	connect.AssertEqual(t, deviceRemote.GetConnectEnabled(), true)
	connect.AssertEqual(t, deviceRemote.GetConnectLocation().Name, "tapped")

	// the sync delivers the tap; the device reports what it applied
	testingTakeConnectSync(t, deviceRemote)
	// while that sync is in flight the getters still answer with the tap
	connect.AssertEqual(t, deviceRemote.GetConnectEnabled(), true)
	connect.AssertEqual(t, deviceRemote.GetConnectLocation().Name, "tapped")
	testingReportConnectState(t, deviceRemote, location, true)

	connect.AssertEqual(t, recorder.get(), []string{"location:tapped", "connect:true"})
	connect.AssertEqual(t, deviceRemote.GetConnectEnabled(), true)
	connect.AssertEqual(t, deviceRemote.GetConnectLocation().Name, "tapped")
}

// The disconnect counterpart: a stale connected report must not undo the tap.
func TestDeviceRemoteDisconnectTapSurvivesStaleDeviceReport(t *testing.T) {
	deviceRemote, recorder := testingConnectStateRemote(t)
	controller := deviceRemote.OpenConnectViewController()
	defer deviceRemote.CloseViewController(controller)

	location := testingConnectStateLocation("connected")
	controller.Connect(location)
	controller.Disconnect()
	connect.AssertEqual(t, recorder.get(), []string{
		"location:connected", "connect:true",
		"location:nil", "connect:false",
	})

	// the device's state before the disconnect tap
	testingReportConnectState(t, deviceRemote, location, true)

	connect.AssertEqual(t, recorder.get(), []string{
		"location:connected", "connect:true",
		"location:nil", "connect:false",
	})
	connect.AssertEqual(t, controller.GetConnectionStatus(), Disconnected)
	connect.AssertEqual(t, deviceRemote.GetConnectEnabled(), false)
	if location := deviceRemote.GetConnectLocation(); location != nil {
		t.Fatalf("a stale device report restored the location %q", location.Name)
	}
}

// End to end over the device rpc: a tap while the first sync is in flight
// shows at once, the device applies it on the next sync, and the listeners
// hear the tap once, with no revert to the device's older state in between.
func TestDeviceRemoteConnectTapDuringSyncReachesDevice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true

	held := testingNewHeldSyncConn()
	releaseSync := sync.OnceFunc(func() { close(held.release) })
	defer releaseSync()
	dialer := &testingHeldSyncDialer{
		dialer: testing_deviceRpcDialer(settings),
		helds:  []*testingHeldSyncConn{held},
	}
	deviceRemote, err := newDeviceRemoteWithOverrides(networkSpace, byJwt, instanceId, settings, clientId, dialer)
	if err != nil {
		t.Fatal(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	recorder := &testingConnectStateRecorder{}
	connectLocationSub := deviceRemote.AddConnectLocationChangeListener(recorder)
	defer connectLocationSub.Close()
	connectSub := deviceRemote.AddConnectChangeListener(recorder)
	defer connectSub.Close()
	barrier := &testingDefaultLocationBarrier{reached: make(chan struct{})}
	barrierSub := deviceRemote.AddDefaultLocationChangeListener(barrier)
	defer barrierSub.Close()
	controller := deviceRemote.OpenConnectViewController()
	defer deviceRemote.CloseViewController(controller)

	deviceLocalSettings := testDeviceLocalSettingsRpc()
	deviceLocalSettings.DisableLogging = true
	deviceLocal, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", instanceId, deviceLocalSettings, clientId)
	if err != nil {
		t.Fatal(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)
	// the joins above wait on the remote's held sync write, so it is released first
	defer releaseSync()
	deviceRemote.Sync()

	select {
	case <-held.entered:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the first sync never started")
	}
	location := testingConnectStateLocation("tapped")
	controller.Connect(location)
	connect.AssertEqual(t, recorder.get(), []string{"location:tapped", "connect:true"})
	releaseSync()

	applied := testing_waitFor(30*time.Second, func() bool {
		deviceLocation := deviceLocal.GetConnectLocation()
		return deviceRemote.GetRemoteConnected() &&
			deviceLocation != nil && deviceLocation.Name == "tapped"
	})
	if !applied {
		t.Fatal("the device never applied the tap")
	}
	// The device replays its state to the remote's listeners as each sync
	// finishes, before the remote publishes the service. Its pushes keep their
	// first-queued order and the default location is replayed after the
	// connect state, so once the remote hears this later default location the
	// replay has been handled.
	deviceLocal.SetDefaultLocation(testingConnectStateLocation("barrier"))
	select {
	case <-barrier.reached:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the remote never heard the device's later default location")
	}
	connect.AssertEqual(t, deviceRemote.GetConnectEnabled(), true)
	connect.AssertEqual(t, deviceRemote.GetConnectLocation().Name, "tapped")
	connect.AssertEqual(t, recorder.get(), []string{"location:tapped", "connect:true"})
	if status := controller.GetConnectionStatus(); status == Disconnected {
		t.Fatalf("the connection status reverted to %s", status)
	}
}

// End to end over the device rpc. The device is connected. A disconnect tap
// lands while the first sync is in flight, so it is pending and the first
// sync's replay is dropped. The first sync's reply (still connected) must not
// replace the pending tap as last known: the next sync takes the tap, and while
// it is in flight a view opened then seeds itself from the getters. The
// device's replay of the applied disconnect equals what the listeners were
// told and is not told again, so the view must already seed disconnected.
func TestDeviceRemoteViewOpenedDuringFollowUpSyncEndsDisconnected(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	// the write goes in the sync of a second session, which the test holds
	settings.SyncFollowUpMaxCount = 0

	firstSync := testingNewHeldSyncConn()
	followUpSync := testingNewHeldSyncConn()
	releaseFirstSync := sync.OnceFunc(func() { close(firstSync.release) })
	defer releaseFirstSync()
	releaseFollowUpSync := sync.OnceFunc(func() { close(followUpSync.release) })
	defer releaseFollowUpSync()
	dialer := &testingHeldSyncDialer{
		dialer: testing_deviceRpcDialer(settings),
		helds:  []*testingHeldSyncConn{firstSync, followUpSync},
	}
	deviceRemote, err := newDeviceRemoteWithOverrides(networkSpace, byJwt, instanceId, settings, clientId, dialer)
	if err != nil {
		t.Fatal(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	recorder := &testingConnectStateRecorder{}
	connectLocationSub := deviceRemote.AddConnectLocationChangeListener(recorder)
	defer connectLocationSub.Close()
	connectSub := deviceRemote.AddConnectChangeListener(recorder)
	defer connectSub.Close()
	barrier := &testingDefaultLocationBarrier{reached: make(chan struct{})}
	barrierSub := deviceRemote.AddDefaultLocationChangeListener(barrier)
	defer barrierSub.Close()

	deviceLocalSettings := testDeviceLocalSettingsRpc()
	deviceLocalSettings.DisableLogging = true
	deviceLocal, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", instanceId, deviceLocalSettings, clientId)
	if err != nil {
		t.Fatal(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)
	// the joins above wait on the remote's held sync writes, so they are released first
	defer releaseFollowUpSync()
	defer releaseFirstSync()
	deviceLocal.SetConnectLocation(testingConnectStateLocation("connected"))
	deviceRemote.Sync()

	select {
	case <-firstSync.entered:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the first sync never started")
	}
	// the disconnect tap, while the first sync is in flight
	deviceRemote.SetConnectLocation(nil)
	releaseFirstSync()

	select {
	case <-followUpSync.entered:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the follow-up sync never started")
	}
	// the follow-up sync took the tap and is in flight
	connect.AssertEqual(t, deviceRemote.GetConnectEnabled(), false)
	if location := deviceRemote.GetConnectLocation(); location != nil {
		t.Fatalf("during the follow-up sync the remote answers the location %q", location.Name)
	}
	controller := deviceRemote.OpenConnectViewController()
	defer deviceRemote.CloseViewController(controller)
	releaseFollowUpSync()

	applied := testing_waitFor(30*time.Second, func() bool {
		return deviceRemote.GetRemoteConnected() && deviceLocal.GetConnectLocation() == nil
	})
	if !applied {
		t.Fatal("the device never applied the disconnect")
	}
	// the device's pushes keep their first-queued order and the default
	// location is replayed after the connect state, so once the remote hears
	// this later default location the replay has been handled
	deviceLocal.SetDefaultLocation(testingConnectStateLocation("barrier"))
	select {
	case <-barrier.reached:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the remote never heard the device's later default location")
	}
	if controller.GetConnected() {
		t.Fatalf("the view shows connected (status %s) while the device is disconnected", controller.GetConnectionStatus())
	}
	connect.AssertEqual(t, controller.GetConnectionStatus(), Disconnected)
	testingAssertConnectStateLastHeard(t, deviceRemote, recorder, "nil", false)
}

// End to end over the device rpc: across an rpc reconnect, the device's replay
// of the connect location it already told is not told again, so the view keeps
// its grid, and the device's reset snapshot at the end of the sync reaches the
// kept grid's window.
func TestDeviceRemoteConnectGridKeptAcrossRpcReconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	deviceLocal, deviceRemote := testing_newSyncedDeviceLocalRemote(t, ctx)
	// the recorder registers after the sync's replays: it hears the connect
	testingDeviceRemoteAfterSyncReplays(t, deviceLocal, deviceRemote)
	recorder := &testingConnectStateRecorder{}
	connectLocationSub := deviceRemote.AddConnectLocationChangeListener(recorder)
	defer connectLocationSub.Close()
	barrier := &testingDefaultLocationBarrier{reached: make(chan struct{})}
	barrierSub := deviceRemote.AddDefaultLocationChangeListener(barrier)
	defer barrierSub.Close()
	controller := deviceRemote.OpenConnectViewController()
	defer deviceRemote.CloseViewController(controller)

	location := testingConnectStateLocation("connected")
	controller.Connect(location)
	// the connect's writes, delivered in the background
	// (device_remote_write_queue.go), before the device's own later change
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	grid := controller.GetGrid()
	if grid == nil {
		t.Fatal("the connect built no grid")
	}
	// the device's echo of the connect is handled before its later default
	// location (see TestDeviceRemoteConnectTapDuringSyncReachesDevice)
	deviceLocal.SetDefaultLocation(testingConnectStateLocation("barrier"))
	select {
	case <-barrier.reached:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the remote never heard the device's later default location")
	}
	connect.AssertEqual(t, recorder.get(), []string{"location:connected"})
	if controller.GetGrid() != grid {
		t.Fatal("the device's echo of the connect replaced the grid")
	}

	log := &testingRpcReconnectLog{}
	remoteSub := deviceRemote.AddRemoteChangeListener(log)
	defer remoteSub.Close()
	unsubscribeWindow := grid.windowMonitor.AddMonitorEventCallback(func(
		windowExpandEvent *connect.WindowExpandEvent,
		providerEvents map[connect.Id]*connect.ProviderEvent,
		reset bool,
	) {
		if reset {
			log.add("window:reset")
		}
	})
	defer unsubscribeWindow()

	// a change the live session lacks tears its rpc down and syncs again
	deviceRemote.resync()
	if !testing_waitFor(30*time.Second, log.resetAfterReconnect) {
		t.Fatalf("no window reset after the rpc reconnect: %v", log.get())
	}

	if controller.GetGrid() != grid {
		t.Fatal("the view replaced its grid across the rpc reconnect")
	}
	connect.AssertEqual(t, recorder.get(), []string{"location:connected"})
	connect.AssertEqual(t, deviceRemote.GetConnectLocation().Name, "connected")
}
