package sdk

import (
	"context"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// TestToWindowStatusCarriesStallDiagnosis lives in
// device_local_window_status_test.go, where upstream carried it.

// TestDeviceLocalRpcWindowMonitorGenerationTag is the D10 stale-monitor
// hardening: a monitor callback subscribed under an older window generation
// must not forward its events to remote listeners — the local monitor was
// replaced (destination change) and the event belongs to the outgoing window.
func TestDeviceLocalRpcWindowMonitorGenerationTag(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rpc := &DeviceLocalRpc{
		ctx:                           ctx,
		sendPending:                   map[string]func(){},
		sendSignal:                    make(chan struct{}, 1),
		windowMonitorEventListenerIds: map[connect.Id]map[connect.Id]bool{},
		localWindowIds:                map[connect.Id]connect.Id{},
	}

	current := connect.NewId()
	stale := connect.NewId()
	rpc.localWindowId = current

	expand := &connect.WindowExpandEvent{TargetSize: 3}

	// an event through a subscription from the outgoing generation: dropped
	rpc.windowMonitorCallbackFor(stale)(expand, nil, false)
	rpc.sendMu.Lock()
	pendingAfterStale := len(rpc.sendPending)
	rpc.sendMu.Unlock()
	connect.AssertEqual(t, pendingAfterStale, 0)

	// the same event through the current generation: forwarded
	rpc.windowMonitorCallbackFor(current)(expand, nil, false)
	rpc.sendMu.Lock()
	pendingAfterCurrent := len(rpc.sendPending)
	rpc.sendMu.Unlock()
	connect.AssertEqual(t, pendingAfterCurrent, 1)
}

// A local destination generation can replace its physical window monitor while
// the browser retains one logical DeviceRemote window for the same location.
// DeviceLocalRpc must rebind that remote id to the new local generation and
// enqueue a reset snapshot; otherwise idempotent CVC replay would leave the
// retained grid permanently attached to the retired generation.
func TestDeviceLocalRpcSameLocationGenerationResetsRetainedRemoteGrid(t *testing.T) {
	initialMonitor := newTestingGridWindowMonitor()
	replacementMonitor := newTestingGridWindowMonitor()
	deviceLocal := &DeviceLocal{
		windowMonitorCache: initialMonitor,
	}
	rpc := &DeviceLocalRpc{
		ctx:                           t.Context(),
		deviceLocal:                   deviceLocal,
		windowMonitorEventListenerIds: map[connect.Id]map[connect.Id]bool{},
		localWindowIds:                map[connect.Id]connect.Id{},
		sendPending:                   map[string]func(){},
		sendSignal:                    make(chan struct{}, 1),
	}
	remoteWindowId := connect.NewId()
	remoteListenerId := connect.NewId()

	rpc.stateLock.Lock()
	rpc.addWindowMonitorEventListener(DeviceRemoteWindowListenerId{
		WindowId:   remoteWindowId,
		ListenerId: remoteListenerId,
	})
	previousLocalWindowId := rpc.localWindowId
	rpc.stateLock.Unlock()

	// Model the same logical location receiving a new local transport
	// generation: cachedWindowMonitorWithLock now returns an explicitly distinct,
	// non-zero-sized monitor. (Distinct pointers to Go zero-sized fixtures are
	// permitted to compare equal, so an emptyWindowMonitor is not an identity
	// proof.)
	deviceLocal.windowMonitorCacheLock.Lock()
	deviceLocal.windowMonitorCache = replacementMonitor
	deviceLocal.windowMonitorCacheLock.Unlock()
	rpc.ConnectLocationChanged(&ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
	})

	rpc.stateLock.Lock()
	currentLocalWindowId := rpc.localWindowId
	reboundLocalWindowId := rpc.localWindowIds[remoteWindowId]
	listenerRetained := rpc.windowMonitorEventListenerIds[remoteWindowId][remoteListenerId]
	rpc.stateLock.Unlock()
	if currentLocalWindowId == previousLocalWindowId {
		t.Fatal("local window generation did not change")
	}
	if reboundLocalWindowId != currentLocalWindowId {
		t.Fatal("retained remote window id was not rebound to the new local generation")
	}
	if !listenerRetained {
		t.Fatal("local generation replacement dropped the retained remote listener")
	}

	rpc.sendMu.Lock()
	resetEvent := rpc.sendWindowMonitorEvent
	rpc.sendMu.Unlock()
	if resetEvent == nil || !resetEvent.Reset {
		t.Fatalf("new local generation did not enqueue a reset snapshot: %+v", resetEvent)
	}
	if !resetEvent.WindowIds[remoteWindowId] {
		t.Fatal("reset snapshot did not address the retained remote grid")
	}
}
