// A window that a connect view adds to the remote's window monitor, or a
// listener that an app adds, while no session is up goes in a later sync
// request: a follow-up sync of the session, while there is one to make
// (SyncFollowUpMaxCount), or else the sync of a session that replaces it, which
// the change's wake asks for (DeviceRemote.run, resyncWithLock). The run loop
// armed that wake again only after it had taken its sync request and released
// the locks. A change made in between was not in the request, and its wake
// fired the channel the loop was about to drop. A follow-up still took the
// change, but after the last sync of a session none did: the session came up
// without it, and the device process did not have it until something else
// woke the loop. A connect view's grid heard none of the device's window
// events, and a listener none of its changes.
//
// The hook makes the change on the run loop just after it took each sync
// request of the first session, before the request is sent: the ordering that
// another goroutine's change gets when it lands in that gap. An app that keeps
// changing as each sync is taken uses up the follow-ups. The bound only ends a
// broken run.
package sdk

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The device rpc that the device process serves for each dial of a remote.
type testingServedDeviceLocalRpcs struct {
	stateLock sync.Mutex
	rpcs      []*DeviceLocalRpc
}

// The device rpc of the latest dial, or nil.
func (self *testingServedDeviceLocalRpcs) latest() *DeviceLocalRpc {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.rpcs) == 0 {
		return nil
	}
	return self.rpcs[len(self.rpcs)-1]
}

// A remote connected to a device process over pipes. On the remote's run
// loop, as each sync request of its first session is taken, `change` makes a
// change and returns whether a sync request carries it, until the session has
// no follow-up sync left. Waits for a later sync request that carries the
// change made as the last was taken, and for the session of that sync to come
// up. Returns the device rpc of that session.
func testingDeviceRemoteChangedAsEachSyncRequestIsTaken(
	t *testing.T,
	change func(remote *DeviceRemote) func(syncRequest *DeviceRemoteSyncRequest) bool,
	what string,
) *DeviceLocalRpc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	deviceSettings := testDeviceLocalSettingsRpc()
	// served over the pipes below
	deviceSettings.EnableRpc = false
	deviceLocal, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", instanceId, deviceSettings, clientId)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceLocal.Close)

	served := &testingServedDeviceLocalRpcs{}
	dialer := newTestingPipeDeviceRpcDialer(t, func(serverConn net.Conn, serverReverseConn net.Conn) func() {
		settings := defaultDeviceRpcSettings()
		settings.DisableLogging = true
		server := newDeviceLocalRpc(context.Background(), serverConn, serverReverseConn, deviceLocal, settings)
		served.stateLock.Lock()
		served.rpcs = append(served.rpcs, server)
		served.stateLock.Unlock()
		return func() {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer closeCancel()
			if err := server.CloseAndWait(closeCtx); err != nil {
				t.Error("the device rpc did not join")
			}
		}
	})

	type takenSyncRequest struct {
		syncRequest *DeviceRemoteSyncRequest
		// the change made as it was taken, or nil
		carried func(syncRequest *DeviceRemoteSyncRequest) bool
	}
	// the run loop starts as the remote is made, so its hook waits for it
	remoteReady := make(chan *DeviceRemote, 1)
	var remote *DeviceRemote
	takens := make(chan takenSyncRequest, 64)
	rpcSettings := defaultDeviceRpcSettings()
	rpcSettings.DisableLogging = true
	// the first session's sync and each of its follow-ups
	changeCount := rpcSettings.SyncFollowUpMaxCount + 1
	rpcSettings.testingAfterSyncRequestTaken = func(syncRequest *DeviceRemoteSyncRequest) {
		// only the run loop calls it
		taken := takenSyncRequest{syncRequest: syncRequest}
		if 0 < changeCount {
			changeCount -= 1
			if remote == nil {
				remote = <-remoteReady
			}
			taken.carried = change(remote)
		}
		takens <- taken
	}
	deviceRemote, err := newDeviceRemoteWithOverrides(networkSpace, byJwt, instanceId, rpcSettings, clientId, dialer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceRemote.Close)
	remoteReady <- deviceRemote

	// the changes, each made after the request it was made at was taken
	var carrieds []func(syncRequest *DeviceRemoteSyncRequest) bool
	for len(carrieds) < rpcSettings.SyncFollowUpMaxCount+1 {
		select {
		case taken := <-takens:
			if taken.carried == nil {
				t.Fatalf("a sync request was taken with no change made as it was, after %d", len(carrieds))
			}
			if taken.carried(taken.syncRequest) {
				t.Fatalf("sync request %d has %s made after it was taken", len(carrieds)+1, what)
			}
			carrieds = append(carrieds, taken.carried)
		case <-time.After(10 * time.Second):
			t.Fatalf("the remote took %d sync requests with a change made as each was taken, want %d: a follow-up did not take the change before it",
				len(carrieds), rpcSettings.SyncFollowUpMaxCount+1)
		}
	}
	last := carrieds[len(carrieds)-1]
	for {
		select {
		case taken := <-takens:
			if !last(taken.syncRequest) {
				continue
			}
			for i, carried := range carrieds {
				if !carried(taken.syncRequest) {
					t.Fatalf("the sync request that has the last %s lacks change %d", what, i+1)
				}
			}
			// the session of this request replaced the first, which closed
			// before it was dialed
			if !deviceRemote.waitForSync(10 * time.Second) {
				t.Fatalf("the sync that has the last %s did not come up", what)
			}
			return served.latest()
		case <-time.After(10 * time.Second):
			t.Fatalf("the last %s, made as the last sync of the session was taken, went in no later sync: the device process never has it", what)
		}
	}
}

func TestDeviceRemoteWindowMonitorAddedAsASyncRequestIsTakenReachesTheDevice(t *testing.T) {
	var windowIds []connect.Id
	rpc := testingDeviceRemoteChangedAsEachSyncRequestIsTaken(t, func(remote *DeviceRemote) func(syncRequest *DeviceRemoteSyncRequest) bool {
		window := remote.windowMonitor().(*deviceRemoteWindowMonitor)
		windowIds = append(windowIds, window.windowId)
		// no session is up, so this waits for a sync
		window.AddMonitorEventCallback(func(
			windowExpandEvent *connect.WindowExpandEvent,
			providerEvents map[connect.Id]*connect.ProviderEvent,
			reset bool,
		) {
		})
		return func(syncRequest *DeviceRemoteSyncRequest) bool {
			return 0 < len(syncRequest.WindowMonitorEventListenerIds[window.windowId])
		}
	}, "window monitor's add")

	rpc.stateLock.Lock()
	defer rpc.stateLock.Unlock()
	for i, windowId := range windowIds {
		if listenerCount := len(rpc.windowMonitorEventListenerIds[windowId]); listenerCount != 1 {
			t.Errorf("the device process holds %d listeners of window %d, want 1", listenerCount, i+1)
		}
	}
}

type testingRouteLocalChangeListener struct{}

func (self *testingRouteLocalChangeListener) RouteLocalChanged(routeLocal bool) {
}

func TestDeviceRemoteListenerAddedAsASyncRequestIsTakenReachesTheDevice(t *testing.T) {
	addCount := 0
	rpc := testingDeviceRemoteChangedAsEachSyncRequestIsTaken(t, func(remote *DeviceRemote) func(syncRequest *DeviceRemoteSyncRequest) bool {
		// no session is up, so this waits for a sync
		remote.AddRouteLocalChangeListener(&testingRouteLocalChangeListener{})
		addCount += 1
		listenerCount := addCount
		return func(syncRequest *DeviceRemoteSyncRequest) bool {
			return listenerCount <= len(syncRequest.RouteLocalChangeListenerIds)
		}
	}, "route local listener's add")

	rpc.stateLock.Lock()
	defer rpc.stateLock.Unlock()
	if listenerCount := len(rpc.routeLocalChangeListenerIds); listenerCount != addCount {
		t.Fatalf("the device process holds %d route local listeners, want %d", listenerCount, addCount)
	}
}
