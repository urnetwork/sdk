package sdk

// The window monitor's read of the device's client, which a destination
// change replaces under stateLock (DeviceLocal.windowMonitor). The callers
// hold no lock of the device: the provider locations
// (GetConnectedProviderLocations, from the apps and the provider locations
// view controller) and the device's rpc (DeviceLocalRpc.updateWindowMonitor,
// under the rpc's own lock). Each test makes one change the way
// applyDestination and closeRemoteUserNatClientWithLock make it while one
// caller asks for the monitor. The go statement is the only ordering between
// the two, so under the race detector (test.sh runs every test with -race) a
// read that skips stateLock is reported whichever of the two runs first; no
// timing decides it.

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// One destination change on the device: the old client closed (nil) and the
// new one set, in one hold of stateLock as applyDestination does.
func windowMonitorRaceTestChange(deviceLocal *DeviceLocal, client connect.UserNatClient) {
	deviceLocal.stateLock.Lock()
	defer deviceLocal.stateLock.Unlock()
	deviceLocal.remoteUserNatClient = nil
	deviceLocal.remoteUserNatClient = client
}

func TestDeviceLocalConnectedProviderLocationsReadTheClientUnderTheStateLock(t *testing.T) {
	if !raceEnabled {
		t.Skip("the unlocked read is a data race, which only the race detector reports: run with -race, as test.sh does")
	}
	deviceLocal := &DeviceLocal{
		remoteUserNatClient: &tunnelOnlyTestRemote{},
	}

	done := make(chan *ConnectedProviderLocationList)
	go func() {
		done <- deviceLocal.GetConnectedProviderLocations()
	}()
	windowMonitorRaceTestChange(deviceLocal, &tunnelOnlyTestRemote{})
	locations := <-done

	// neither client has a window: no provider, before or after the change
	if locations == nil || locations.Len() != 0 {
		t.Fatalf("connected provider locations of a client without a window: %v", locations)
	}
}

func TestDeviceLocalRpcWindowMonitorReadsTheClientUnderTheStateLock(t *testing.T) {
	if !raceEnabled {
		t.Skip("the unlocked read is a data race, which only the race detector reports: run with -race, as test.sh does")
	}
	before := &tunnelOnlyTestRemote{}
	after := &tunnelOnlyTestRemote{}
	deviceLocal := &DeviceLocal{
		remoteUserNatClient: before,
	}
	rpc := &DeviceLocalRpc{
		ctx:                           t.Context(),
		deviceLocal:                   deviceLocal,
		windowMonitorEventListenerIds: map[connect.Id]map[connect.Id]bool{},
		localWindowIds:                map[connect.Id]connect.Id{},
		sendPending:                   map[string]func(){},
		sendSignal:                    make(chan struct{}, 1),
	}

	done := make(chan windowMonitor)
	go func() {
		rpc.stateLock.Lock()
		defer rpc.stateLock.Unlock()
		rpc.updateWindowMonitor()
		done <- rpc.localWindowMonitor
	}()
	windowMonitorRaceTestChange(deviceLocal, after)
	monitor := <-done

	// the rpc bound the monitor of one whole client: the one from before the
	// change or the one after, cached for that client
	deviceLocal.windowMonitorCacheLock.Lock()
	cachedClient := deviceLocal.windowMonitorCacheClient
	cachedMonitor := deviceLocal.windowMonitorCache
	deviceLocal.windowMonitorCacheLock.Unlock()
	if monitor == nil || monitor != cachedMonitor {
		t.Fatalf("the rpc bound %v, not the device's cached monitor %v", monitor, cachedMonitor)
	}
	if cachedClient != connect.UserNatClient(before) && cachedClient != connect.UserNatClient(after) {
		t.Fatalf("the monitor was made for %v, neither the client before the change nor after it", cachedClient)
	}
}
