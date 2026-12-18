//go:build !ios_extension && !js

// Bridge status and tunnel reports may arrive during the remote getter’s
// first read. The app must retain the newer state without blocking the UI.

package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A report received during a blocked read reaches both the listener and the
// next caller. Neither can edit what the other sees.
func TestDeviceRemoteBridgeStatusFollowsReportsDuringAHeldRead(t *testing.T) {
	_, remote, gate := newGatedDeviceRemote(t)
	changed := make(chan *BridgeStatus, 4)
	sub := remote.AddBridgeStatusChangeListener(&testingBridgeStatusListener{changed: changed})
	defer sub.Close()

	reports := func() *DeviceRemoteRpc {
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		return remote.reports
	}()
	if reports == nil {
		t.Fatal("the synced device has no dispatcher")
	}
	written := gate.requestWritten(deviceRemoteBridgeStatusMethod)
	runs := deviceRemoteBackgroundRuns(remote, deviceRemoteBridgeStatusMethod)
	gate.hold()
	defer gate.open()
	seed := make(chan *BridgeStatus, 1)
	go func() {
		seed <- remote.GetBridgeStatus()
	}()
	select {
	case status := <-seed:
		if status.State != "legacy" || status.Networks.Len() != 0 {
			t.Fatalf("unexpected initial status %s with %d networks", status.State, status.Networks.Len())
		}
	case <-time.After(deviceRemoteGetterTestBound):
		t.Fatal("the initial status waited for the VPN component")
	}
	waitDeviceRemoteBackgroundRun(t, written, "the getter never requested a refresh")

	update := &DeviceRemoteBridgeStatus{
		State:            "pending",
		ListedGeneration: 17,
		Networks: []*DeviceRemoteBridgeNetworkStatus{
			{NetworkId: connect.NewId(), KeySet: deviceForwardKeySetGenerated},
		},
	}
	if err := reports.BridgeStatusChanged(update, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(deviceRemoteGetterTestBound)
	for {
		select {
		case observed := <-changed:
			if observed.listedGeneration != 17 {
				continue
			}
			observed.Networks.Get(0).KeySet = "edited"
			status := remote.GetBridgeStatus()
			if status.State != "pending" || status.Networks.Len() != 1 || status.Networks.Get(0).KeySet != deviceForwardKeySetGenerated {
				t.Fatalf("the getter lost the report or shared its result with the listener: %+v", status)
			}
			status.Networks.Get(0).KeySet = "edited again"
			if remote.GetBridgeStatus().Networks.Get(0).KeySet != deviceForwardKeySetGenerated {
				t.Fatal("a caller changed the cached status")
			}
			gate.open()
			waitDeviceRemoteBackgroundRun(t, runs, "the getter did not refresh after the gate opened")
			if current := remote.GetBridgeStatus(); current.Networks.Len() != 0 || current.listedGeneration != 0 {
				t.Fatal("the background read did not restore the component's own status")
			}
			return
		case <-deadline:
			t.Fatal("the listener did not receive the report")
		}
	}
}

// A setup worker must check a live key even when the UI last saw a generated
// key. An earlier connection cannot seed the current display.
func TestDeviceRemoteBridgeStatusSeparatesDisplayFromSetup(t *testing.T) {
	_, remote, gate := newGatedDeviceRemote(t)
	reports := func() *DeviceRemoteRpc {
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		return remote.reports
	}()
	if reports == nil {
		t.Fatal("the synced device has no dispatcher")
	}
	networkId := connect.NewId()
	remote.bridgeStatusChanged(reports, &DeviceRemoteBridgeStatus{
		State: "pending",
		Networks: []*DeviceRemoteBridgeNetworkStatus{
			{NetworkId: networkId, Lapsed: true},
		},
	})
	remote.bridgeStatusChanged(&DeviceRemoteRpc{}, &DeviceRemoteBridgeStatus{State: "obsolete"})
	cached := func() *BridgeStatus {
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		return remote.bridgeStatusWithLock()
	}()
	if cached.State != "pending" || cached.Networks.Len() != 1 || !cached.Networks.Get(0).Lapsed {
		t.Fatal("the current connection lost its own report")
	}
	written := gate.requestWritten(deviceRemoteBridgeStatusMethod)
	if forwardingDeviceNeedsHandOff(remote, sidecar.Id(networkId)) {
		t.Fatal("a stale display triggered an unnecessary hand-off")
	}
	select {
	case <-written:
	default:
		t.Fatal("setup made its decision without asking the component")
	}
}

// The initial read can return after the refresh it started reached the host.
func TestSidecarListenersAppHostKeepsAReportDuringItsFirstRead(t *testing.T) {
	device := &testingBridgeReportDuringRead{testingListenersDevice: newTestingListenersDevice()}
	device.tunnel = true
	host := newSidecarListenersAppHost(device, func() {}, nil, nil)
	defer host.close()
	if !host.overlay() || len(host.listenersStatus().Addresses) != 1 {
		t.Fatal("the initial legacy value replaced the live report")
	}
}

// Simulate a synchronous notification while the first snapshot is in flight.
type testingBridgeReportDuringRead struct {
	*testingListenersDevice
	listener BridgeStatusChangeListener
}

// Keep the listener only for the subscription's lifetime.
func (self *testingBridgeReportDuringRead) AddBridgeStatusChangeListener(listener BridgeStatusChangeListener) Sub {
	self.listener = listener
	return newSub(func() { self.listener = nil })
}

// Deliver a newer address before returning the old snapshot.
func (self *testingBridgeReportDuringRead) GetBridgeStatus() *BridgeStatus {
	if self.listener != nil {
		self.listener.BridgeStatusChanged(&BridgeStatus{
			State:     "pending",
			Addresses: stringListFromStrings([]string{"192.0.2.31"}),
		})
	}
	return self.testingListenersDevice.GetBridgeStatus()
}

// Starting and stopping the tunnel during the initial read must both win
// over the older value returned to the host.
func TestSidecarListenersAppHostKeepsTunnelChangesDuringItsFirstRead(t *testing.T) {
	for _, started := range []bool{true, false} {
		device := &testingTunnelChangeDuringRead{testingListenersDevice: newTestingListenersDevice()}
		device.setStatus(&BridgeStatus{State: "pending"})
		device.tunnel = !started
		host := newSidecarListenersAppHost(device, func() {}, nil, nil)
		if host.overlay() != started {
			host.close()
			t.Errorf("lost the tunnel change to %t during startup", started)
			continue
		}
		device.listener.TunnelChanged(!started)
		if host.overlay() == started {
			t.Error("failed to observe the next tunnel change")
		}
		host.close()
		if device.listener != nil {
			t.Error("the closing host left its tunnel listener subscribed")
		}
	}
}

// The getter returns the state from before a refresh delivered a notification.
type testingTunnelChangeDuringRead struct {
	*testingListenersDevice
	listener TunnelChangeListener
}

// Keep the subscription observable through host shutdown.
func (self *testingTunnelChangeDuringRead) AddTunnelChangeListener(listener TunnelChangeListener) Sub {
	self.listener = listener
	return newSub(func() { self.listener = nil })
}

// The notification can only be observed if the host subscribed before reading.
func (self *testingTunnelChangeDuringRead) GetTunnelStarted() bool {
	started := self.testingListenersDevice.GetTunnelStarted()
	if self.listener != nil {
		self.listener.TunnelChanged(!started)
	}
	return started
}
