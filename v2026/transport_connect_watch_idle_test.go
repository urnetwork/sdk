package sdk

// One watcher observes every window transport (the 2026-12-16 idle goroutine
// inventory: a watcher per transport, 5 on the phone at idle).

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/urnetwork/connect/v2026"
)

const transportConnectWatcherFrame = "github.com/urnetwork/sdk/v2026.(*transportConnectWindow).watchCarrier"

// Whether the window holds the transport, and whether it read it connected.
func transportConnectHeld(window *transportConnectWindow, carrier transportConnectCarrier) (held bool, connected bool) {
	window.stateLock.Lock()
	defer window.stateLock.Unlock()
	carrierState := window.carrierStates[carrier]
	return carrierState != nil, carrierState != nil && carrierState.connected
}

// Five tracked transports have one watcher, which follows each of them; it
// runs while one is watched and starts again for the next tracked one, and a
// closed window joins it.
func TestTransportConnectOneWatcherWatchesEveryTransport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		window := newTransportConnectWindow(context.Background(), testTransportDelaySettings(), nil)
		window.reset(1)
		carriers := []*testingTransportConnectCarrier{}
		for range 5 {
			carrier := newTestingTransportConnectCarrier()
			carriers = append(carriers, carrier)
			window.track(1, carrier)
		}
		synctest.Wait()
		if count, waitFrames := idleGoroutinesWaitingIn(transportConnectWatcherFrame); count != 1 {
			t.Errorf("%d watchers for 5 transports, want one: %v", count, waitFrames)
		}

		for i, carrier := range carriers {
			carrier.set(connect.PlatformTransportStateConnected, connect.TransportModeH1)
			synctest.Wait()
			if held, connected := transportConnectHeld(window, carrier); !held || !connected {
				t.Fatalf("transport %d: held %t connected %t, want the watcher to read its connect", i, held, connected)
			}
		}
		carriers[2].set(connect.PlatformTransportStateConnecting, connect.TransportModeNone)
		synctest.Wait()
		if held, connected := transportConnectHeld(window, carriers[2]); !held || connected {
			t.Fatalf("held %t connected %t, want the watcher to read the lost connection", held, connected)
		}

		for i, carrier := range carriers {
			carrier.close()
			synctest.Wait()
			if held, _ := transportConnectHeld(window, carrier); held {
				t.Fatalf("transport %d closed and the window still holds it", i)
			}
		}
		if count, _ := idleGoroutinesWaitingIn(transportConnectWatcherFrame); count != 0 {
			t.Errorf("%d watchers with no transport to watch, want none", count)
		}

		next := newTestingTransportConnectCarrier()
		window.track(1, next)
		synctest.Wait()
		if count, _ := idleGoroutinesWaitingIn(transportConnectWatcherFrame); count != 1 {
			t.Errorf("%d watchers for the next transport, want one", count)
		}
		next.set(connect.PlatformTransportStateConnected, connect.TransportModeH1)
		synctest.Wait()
		if _, connected := transportConnectHeld(window, next); !connected {
			t.Fatal("the next transport's watcher missed its connect")
		}

		// a reset drops the retired generation's transports from the watch
		window.reset(2)
		renewed := newTestingTransportConnectCarrier()
		window.track(2, renewed)
		next.set(connect.PlatformTransportStateConnecting, connect.TransportModeNone)
		renewed.set(connect.PlatformTransportStateConnected, connect.TransportModeH1)
		synctest.Wait()
		if held, _ := transportConnectHeld(window, next); held {
			t.Fatal("the reset kept a retired transport")
		}
		if _, connected := transportConnectHeld(window, renewed); !connected {
			t.Fatal("the watcher missed the new generation's connect")
		}

		window.close()
		window.wait()
		if count, _ := idleGoroutinesWaitingIn(transportConnectWatcherFrame); count != 0 {
			t.Errorf("%d watchers after the closed window joined, want none", count)
		}
	})
}
