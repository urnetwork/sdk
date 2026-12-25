package sdk

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/rpc"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/glog"

	"github.com/urnetwork/connect"
)

// FIXME start remote and local
// FIXME use a test JWT against a bogus network space, the client doesn't need to connect

// Settings, an in-process listener and unused native transports need no port.
func TestDeviceRpcDefaultAddressSettingsStaySocketFree(t *testing.T) {
	requests := testDeviceRpcDefaultAddressRequests.Load()
	allocations := testDeviceRpcDefaultAddressAllocations.Load()
	settings := defaultDeviceRpcSettings()
	if settings.Address != nil {
		t.Fatal("the settings captured a native endpoint before transport use")
	}
	var limits deviceRpcSettings
	if limits.maxFrameBytes() != settings.MuxMaxFrameBytes ||
		limits.maxQueuedBytes() != settings.MuxMaxQueuedBytes ||
		limits.httpMaxBodyBytes() != settings.HttpMaxBodyBytes ||
		limits.httpMaxConcurrent() != settings.HttpMaxConcurrent {
		t.Fatal("the settings changed the default transport limits")
	}
	hosted := NewHostedDeviceRpcListener(t.Context())
	defer hosted.Close()
	listener := NewWebsocketDeviceRpcListener(settings.Address, "", "", settings)
	defer listener.Close()
	dialer := NewWebsocketDeviceRpcDialer(settings.Address, "", "", settings)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if forward, reverse, err := listener.Accept(ctx); forward != nil || reverse != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled first accept returned (%v, %v, %v)", forward, reverse, err)
	}
	listener.stateLock.Lock()
	listenerChanged := listener.started || listener.closed || listener.httpServer != nil
	listener.stateLock.Unlock()
	if listenerChanged {
		t.Fatal("canceled first accept changed the listener's startup state")
	}
	if _, _, err := dialer.Dial(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled default dial returned %v", err)
	}
	_, _, err := dialer.dial(t.Context(), func(_ context.Context, _ string, address string) (net.Conn, error) {
		if address != deviceRpcDefaultAddress {
			t.Errorf("in-memory dial used endpoint %s", address)
		}
		return nil, io.ErrClosedPipe
	})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("in-memory default dial returned %v", err)
	}
	if testDeviceRpcDefaultAddressRequests.Load() != requests || testDeviceRpcDefaultAddressAllocations.Load() != allocations {
		t.Fatal("settings or an unused transport requested or allocated the native endpoint")
	}
}

// Caller-supplied endpoint values pass through the real dial construction.
func TestDeviceRpcDefaultAddressKeepsExplicitOverride(t *testing.T) {
	requests := testDeviceRpcDefaultAddressRequests.Load()
	for _, hostPort := range []string{"127.0.0.1:0", "[2001:db8::43]:1234"} {
		settings := defaultDeviceRpcSettings()
		settings.Address = requireRemoteAddress(hostPort)
		dialer := NewWebsocketDeviceRpcDialer(settings.Address, "", "", settings)
		var dialAddress string
		_, _, err := dialer.dial(t.Context(), func(_ context.Context, _ string, address string) (net.Conn, error) {
			dialAddress = address
			return nil, io.ErrClosedPipe
		})
		if !errors.Is(err, io.ErrClosedPipe) || dialAddress != hostPort {
			t.Fatalf("explicit endpoint %s reached %s with error %v", hostPort, dialAddress, err)
		}
	}
	if address, err := parseDeviceRemoteAddress(""); address != nil || err == nil {
		t.Fatal("an empty explicit endpoint was accepted")
	}
	if testDeviceRpcDefaultAddressRequests.Load() != requests {
		t.Fatal("an explicit endpoint consulted the native default")
	}
}

// Separate default settings rendezvous on the same real loopback endpoint.
func TestDeviceRpcDefaultAddressSharesNativeEndpoint(t *testing.T) {
	requests := testDeviceRpcDefaultAddressRequests.Load()
	listenerSettings := defaultDeviceRpcSettings()
	listener := NewWebsocketDeviceRpcListener(listenerSettings.Address, "", "", listenerSettings)
	defer listener.Close()
	if err := listener.ensureStarted(); err != nil {
		t.Fatalf("default listener could not start: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), testingScaled(5*time.Second))
	defer cancel()
	var firstHostPort string
	for range 2 {
		func() {
			dialerSettings := defaultDeviceRpcSettings()
			dialer := NewWebsocketDeviceRpcDialer(dialerSettings.Address, "", "", dialerSettings)
			forward, reverse, err := dialer.Dial(ctx)
			if err != nil {
				t.Fatalf("default dialer could not reach the listener: %v", err)
			}
			defer forward.Close()
			defer reverse.Close()
			acceptedForward, acceptedReverse, err := listener.Accept(ctx)
			if err != nil {
				t.Fatalf("default listener could not accept the dialer: %v", err)
			}
			defer acceptedForward.Close()
			defer acceptedReverse.Close()
			hostPort := forward.RemoteAddr().String()
			if hostPort == deviceRpcDefaultAddress || hostPort != acceptedForward.LocalAddr().String() {
				t.Fatal("the two sides did not share the test endpoint")
			}
			if firstHostPort == "" {
				firstHostPort = hostPort
			} else if hostPort != firstHostPort {
				t.Fatal("a fresh settings instance changed the default endpoint")
			}
		}()
	}
	if got := testDeviceRpcDefaultAddressRequests.Load() - requests; got < 3 {
		t.Fatalf("listener and dialers resolved the shared endpoint %d times", got)
	}
	if got := testDeviceRpcDefaultAddressAllocations.Load(); got != 1 {
		t.Fatalf("default loopback endpoint was allocated %d times, want one", got)
	}
}

type testingOptionalMethodRpc struct{}

func (*testingOptionalMethodRpc) Ping(_ bool, reply *bool) error {
	*reply = true
	return nil
}

// A new app can briefly talk to the previous extension process after an app
// update. Missing optional listener methods must not close that otherwise
// compatible RPC session; the current value remains available from sync/getter
// state until the extension process restarts on the new binary.
func TestRpcOptionalMissingMethodKeepsSessionAlive(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	server := rpc.NewServer()
	if err := server.RegisterName("Optional", &testingOptionalMethodRpc{}); err != nil {
		t.Fatal(err)
	}
	go server.ServeConn(serverConn)

	settings := defaultDeviceRpcSettings()
	service := &rpcClientWithTimeout{
		ctx:         context.Background(),
		log:         settings.logger(),
		timeout:     time.Second,
		closeClient: clientConn.Close,
		client:      newDeviceRpcClient(clientConn),
	}
	defer service.Close()

	cleanupCalled := false
	err := rpcCallVoidAllowMissingMethod(
		service,
		"Optional.AddFutureListener",
		true,
		func() {
			cleanupCalled = true
			clientConn.Close()
		},
	)
	if err == nil || !rpcMissingMethodError(err) {
		t.Fatalf("missing optional method error=%v", err)
	}
	if cleanupCalled {
		t.Fatal("missing optional method closed the RPC session")
	}

	var reply bool
	if err := service.Call("Optional.Ping", true, &reply); err != nil || !reply {
		t.Fatalf("RPC session did not survive optional method miss: reply=%t err=%v", reply, err)
	}
}

// Exercise the local device's ServeRequest loop over the original websocket.
// An extra sync here could retire the connection independently of the optional call.
func TestDeviceRemoteMissingMethodKeepsSessionAlive(t *testing.T) {
	deviceLocal, deviceRemote := testing_newSyncedDeviceLocalRemote(t, t.Context())
	reconnect := deviceRemote.reconnectMonitor.NotifyChannel()
	service := deviceRemote.getService()
	if service == nil {
		t.Fatal("device remote has no rpc service after sync")
	}

	// a newer app calling an optional method this local device predates. The
	// cleanup only records that it ran; a cleanup that closed the connection
	// itself would mask what the serve loop did with the session. These two
	// checks report without stopping so a regression run also shows the state
	// the session was left in below.
	cleanupCalled := false
	err := rpcCallVoidAllowMissingMethod(
		service,
		"DeviceLocalRpc.AddFutureOptionalChangeListener",
		true,
		func() {
			cleanupCalled = true
		},
	)
	if err == nil || !rpcMissingMethodError(err) {
		t.Errorf("missing optional method error=%v", err)
	}
	if cleanupCalled {
		t.Errorf("missing optional method closed the RPC session")
	}

	// the same service must still serve a method the local device does
	// implement; if run() broke out of its serve loop, the connection is gone
	// and this reports "connection is shut down"
	tunnelStarted, err := rpcCallNoArg[bool](
		service,
		"DeviceLocalRpc.GetTunnelStarted",
		func() {},
	)
	if err != nil {
		t.Fatalf("rpc session did not survive a missing optional method: err=%v", err)
	}
	connect.AssertEqual(t, tunnelStarted, deviceLocal.GetTunnelStarted())
	select {
	case <-reconnect:
		t.Fatal("the optional call or follow-up requested a new rpc session")
	default:
	}
	if !deviceRemote.GetRemoteConnected() || deviceRemote.getService() != service {
		t.Fatal("the original rpc service was replaced or disconnected")
	}
}

func TestDeviceRemoteSimple(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	// FIXME enable RPC
	deviceLocalSettings := DefaultDeviceLocalSettings()
	deviceLocalSettings.Verbose = false
	deviceLocalSettings.EnableRpc = true
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		deviceLocalSettings,
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		defaultDeviceRpcSettings(),
		clientId,
		testing_deviceRpcDialerDefault(),
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)
	deviceRemote.Sync()
	if !deviceRemote.waitForSync(10 * time.Second) {
		t.Fatal("device remote did not complete its initial sync")
	}

	connect.AssertEqual(t, true, deviceRemote.GetOffline())
	connect.AssertEqual(t, true, deviceLocal.GetOffline())

	deviceRemote.SetOffline(false)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	connect.AssertEqual(t, false, deviceRemote.GetOffline())
	connect.AssertEqual(t, false, deviceLocal.GetOffline())

	// a change the device makes reaches the getter once its read lands
	// (device_remote_getter_read.go)
	deviceLocal.SetOffline(true)
	connect.AssertEqual(t, true, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetOffline))
	connect.AssertEqual(t, true, deviceLocal.GetOffline())

	listener := &testing_offlineChangeListener{}
	sub := deviceRemote.AddOfflineChangeListener(listener)
	deviceRemote.SetOffline(false)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	// the write tells the listener itself once the device applied it, before
	// the device's report (device_remote_setting_state.go)
	listener.with(func() {
		connect.AssertEqual(t, true, listener.event)
		connect.AssertEqual(t, false, listener.eventOffline)
	})
	sub.Close()

}

// TestDeviceRemotePostQuantumIdentity mirrors the performance profile round
// trip for the post quantum identity surface: the remote getters read through
// to the local device (degrading to nil/""/empty when the service is
// unavailable), and the provider identity change listener bridges
// local -> remote over the reverse rpc.
func TestDeviceRemotePostQuantumIdentity(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	settings := defaultDeviceRpcSettings()

	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		testDeviceLocalSettingsRpc(),
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		settings,
		clientId,
		testing_deviceRpcDialer(settings),
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)
	deviceRemote.Sync()
	if !deviceRemote.waitForSync(10 * time.Second) {
		t.Fatal("device remote did not complete its initial sync")
	}

	// the local provider client exists (`AllowProvider`), so the public
	// identity key is available on both ends and hashes consistently
	localPublicKey := deviceLocal.GetPublicIdentityKey()
	connect.AssertEqual(t, len(localPublicKey), 32)
	remotePublicKey := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetPublicIdentityKey)
	connect.AssertEqual(t, true, bytes.Equal(localPublicKey, remotePublicKey))
	connect.AssertEqual(t, deviceLocal.GetPublicIdentityKeyHash(), PublicIdentityKeyHash(localPublicKey))
	connect.AssertEqual(t, deviceRemote.GetPublicIdentityKeyHash(), deviceLocal.GetPublicIdentityKeyHash())

	// disconnected: empty, never nil
	localProviderIdentities := deviceLocal.GetProviderIdentities()
	connect.AssertNotEqual(t, localProviderIdentities, nil)
	connect.AssertEqual(t, localProviderIdentities.Len(), 0)
	remoteProviderIdentities := deviceRemote.GetProviderIdentities()
	connect.AssertNotEqual(t, remoteProviderIdentities, nil)
	connect.AssertEqual(t, remoteProviderIdentities.Len(), 0)

	// the change listener bridges local -> remote over the reverse rpc
	providerIdentityChangeListener := &testing_providerIdentityChangeListener{}
	providerIdentityChangeListenerSub := deviceRemote.AddProviderIdentityChangeListener(providerIdentityChangeListener)
	defer providerIdentityChangeListenerSub.Close()

	// a destination change resets the established provider identity set and
	// fires the change once so consumers observe the (empty) current set: a
	// change to the remote, which here last knew a provider
	func() {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		deviceRemote.lastProviderIdentities = []*ProviderIdentity{{ClientId: NewId(), PublicKey: localPublicKey}}
	}()
	deviceLocal.RemoveDestination()

	// told on the remote's goroutines once the device's report lands
	if !providerIdentityChangeListener.waitEvent(30 * time.Second) {
		t.Fatal("the provider identity listener heard nothing")
	}
}

func TestDeviceRemoteFull(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	for range 10 {
		func() {

			clientId := connect.NewId()
			instanceId := NewId()

			settings := defaultDeviceRpcSettings()

			// enable rpc
			deviceLocal, err := newDeviceLocalWithOverrides(
				networkSpace,
				byJwt,
				"",
				"",
				"",
				instanceId,
				testDeviceLocalSettingsRpc(),
				clientId,
			)
			if err != nil {
				panic(err)
			}
			defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

			deviceRemote, err := newDeviceRemoteWithOverrides(
				networkSpace,
				byJwt,
				instanceId,
				settings,
				clientId,
				testing_deviceRpcDialer(settings),
			)
			if err != nil {
				panic(err)
			}
			defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)
			deviceRemote.Sync()
			if !deviceRemote.waitForSync(10 * time.Second) {
				t.Fatal("device remote did not complete its initial sync")
			}

			// add all listeners

			provideChangeListener := &testing_provideChangeListener{}
			providePausedChangeListener := &testing_providePausedChangeListener{}
			offlineChangeListener := &testing_offlineChangeListener{}
			connectChangeListener := &testing_connectChangeListener{}
			routeLocalChangeListener := &testing_routeLocalChangeListener{}
			connectLocationChangeListener := &testing_connectLocationChangeListener{}
			provideSecretKeysListener := &testing_provideSecretKeysListener{}
			performanceProfileChangeListener := &testing_performanceProfileChangeListener{}
			monitorEventListener := &testing_monitorEventListener{}

			provideChangeListenerSub := deviceRemote.AddProvideChangeListener(provideChangeListener)
			defer provideChangeListenerSub.Close()

			providePausedChangeListenerSub := deviceRemote.AddProvidePausedChangeListener(providePausedChangeListener)
			defer providePausedChangeListenerSub.Close()

			offlineChangeListenerSub := deviceRemote.AddOfflineChangeListener(offlineChangeListener)
			defer offlineChangeListenerSub.Close()

			connectChangeSub := deviceRemote.AddConnectChangeListener(connectChangeListener)
			defer connectChangeSub.Close()

			routeLocalChangeListenerSub := deviceRemote.AddRouteLocalChangeListener(routeLocalChangeListener)
			defer routeLocalChangeListenerSub.Close()

			connectLocationChangeListenerSub := deviceRemote.AddConnectLocationChangeListener(connectLocationChangeListener)
			defer connectLocationChangeListenerSub.Close()

			provideSecretKeysListenerSub := deviceRemote.AddProvideSecretKeysListener(provideSecretKeysListener)
			defer provideSecretKeysListenerSub.Close()

			performanceProfileChangeListenerSub := deviceRemote.AddPerformanceProfileChangeListener(performanceProfileChangeListener)
			defer performanceProfileChangeListenerSub.Close()

			windowMonitor := deviceRemote.windowMonitor()
			windowExpandEvent, providerEvents := windowMonitor.Events()
			connect.AssertNotEqual(t, windowExpandEvent, nil)
			connect.AssertNotEqual(t, providerEvents, nil)

			monitorEventCallbackSub := windowMonitor.AddMonitorEventCallback(monitorEventListener.MonitorEventCallback)
			defer monitorEventCallbackSub()

			location := &ConnectLocation{
				ConnectLocationId: &ConnectLocationId{
					ClientId:        NewId(),
					LocationId:      NewId(),
					LocationGroupId: NewId(),
					BestAvailable:   true,
				},
				// pin the rpc mirror round trip for the same-network peer
				// flag and the country id (both were dropped historically)
				NetworkPeer:       true,
				CountryLocationId: NewId(),
			}

			// set all properties

			deviceRemote.InitProvideSecretKeys()
			deviceRemote.LoadProvideSecretKeys(NewProvideSecretKeyList())
			deviceRemote.SetCanShowRatingDialog(true)
			deviceRemote.SetCanRefer(true)
			deviceRemote.SetRouteLocal(!settings.DefaultRouteLocal)
			deviceRemote.SetPerformanceProfile(&PerformanceProfile{})
			deviceRemote.SetProvideMode(ProvideModeStream)
			deviceRemote.SetProvidePaused(true)
			deviceRemote.SetOffline(true)
			deviceRemote.SetVpnInterfaceWhileOffline(true)
			deviceRemote.RemoveDestination()
			deviceRemote.SetConnectLocation(location)
			deviceRemote.SetDestination(location, NewProviderSpecList())
			deviceRemote.Shuffle()

			// the device's reports of the burst of writes above can land after
			// them, each told and kept as it lands, the last one last: every
			// answer settles, and until then any of them can be an earlier one
			type answers struct {
				canShowRatingDialog      bool
				canRefer                 bool
				routeLocal               bool
				hasPerformanceProfile    bool
				provideMode              ProvideMode
				providePaused            bool
				offline                  bool
				vpnInterfaceWhileOffline bool
				connectLocation          *ConnectLocation
			}
			remoteAnswers := func() answers {
				return answers{
					canShowRatingDialog:      deviceRemote.GetCanShowRatingDialog(),
					canRefer:                 deviceRemote.GetCanRefer(),
					routeLocal:               deviceRemote.GetRouteLocal(),
					hasPerformanceProfile:    deviceRemote.GetPerformanceProfile() != nil,
					provideMode:              deviceRemote.GetProvideMode(),
					providePaused:            deviceRemote.GetProvidePaused(),
					offline:                  deviceRemote.GetOffline(),
					vpnInterfaceWhileOffline: deviceRemote.GetVpnInterfaceWhileOffline(),
					connectLocation:          deviceRemote.GetConnectLocation(),
				}
			}
			written := answers{
				canShowRatingDialog:      true,
				canRefer:                 true,
				routeLocal:               !settings.DefaultRouteLocal,
				hasPerformanceProfile:    true,
				provideMode:              ProvideModeStream,
				providePaused:            true,
				offline:                  true,
				vpnInterfaceWhileOffline: true,
				connectLocation:          location,
			}
			remoteAnswersWritten := func() {
				if !testingDeviceRemoteConverges(remoteAnswers, written) {
					t.Fatalf("the remote answered %+v, want what was written: %+v", remoteAnswers(), written)
				}
			}
			remoteAnswersWritten()

			// the writes reach the device in the background, in order
			testingDeviceRemoteWritesDelivered(t, deviceRemote)

			connect.AssertEqual(t, deviceLocal.GetCanShowRatingDialog(), true)
			connect.AssertEqual(t, deviceLocal.GetCanRefer(), true)
			connect.AssertEqual(t, deviceLocal.GetRouteLocal(), !settings.DefaultRouteLocal)
			connect.AssertNotEqual(t, deviceLocal.GetPerformanceProfile(), nil)
			connect.AssertEqual(t, deviceLocal.GetProvideMode(), ProvideModeStream)
			connect.AssertEqual(t, deviceLocal.GetProvidePaused(), true)
			connect.AssertEqual(t, deviceLocal.GetOffline(), true)
			connect.AssertEqual(t, deviceLocal.GetVpnInterfaceWhileOffline(), true)
			connect.AssertEqual(t, deviceLocal.GetConnectLocation(), location)

			remoteAnswersWritten()

			// each listener hears its change, told on the remote's goroutines
			for _, heard := range []struct {
				name     string
				listener *testing_listener
			}{
				{name: "provide", listener: &provideChangeListener.testing_listener},
				{name: "provide paused", listener: &providePausedChangeListener.testing_listener},
				{name: "offline", listener: &offlineChangeListener.testing_listener},
				{name: "connect", listener: &connectChangeListener.testing_listener},
				{name: "route local", listener: &routeLocalChangeListener.testing_listener},
				{name: "connect location", listener: &connectLocationChangeListener.testing_listener},
				{name: "provide secret keys", listener: &provideSecretKeysListener.testing_listener},
				{name: "performance profile", listener: &performanceProfileChangeListener.testing_listener},
			} {
				if !heard.listener.waitEvent(30 * time.Second) {
					t.Fatalf("the %s listener heard nothing", heard.name)
				}
			}
			performanceProfileChangeListener.with(func() {
				connect.AssertNotEqual(t, performanceProfileChangeListener.performanceProfile, nil)
			})
			// FIXME one difference with remote sync later versus now is that the monitor doesn't getted called with empty events
			// monitorEventListener.with(func() {
			// 	connect.AssertEqual(t, monitorEventListener.event, true)
			// })

		}()

		// FIXME once TLS certs are in place remote this
		select {
		case <-time.After(200 * time.Millisecond):
		}
	}

}

func TestDeviceRemoteFullSync(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	for range 10 {
		func() {

			clientId := connect.NewId()
			instanceId := NewId()

			settings := defaultDeviceRpcSettings()

			deviceRemote, err := newDeviceRemoteWithOverrides(
				networkSpace,
				byJwt,
				instanceId,
				settings,
				clientId,
				testing_deviceRpcDialer(settings),
			)
			if err != nil {
				panic(err)
			}
			defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

			// add all listeners

			provideChangeListener := &testing_provideChangeListener{}
			providePausedChangeListener := &testing_providePausedChangeListener{}
			offlineChangeListener := &testing_offlineChangeListener{}
			connectChangeListener := &testing_connectChangeListener{}
			routeLocalChangeListener := &testing_routeLocalChangeListener{}
			connectLocationChangeListener := &testing_connectLocationChangeListener{}
			provideSecretKeysListener := &testing_provideSecretKeysListener{}
			monitorEventListener := &testing_monitorEventListener{}
			networkModeListener := &testing_networkModeChangeListener{}

			provideChangeListenerSub := deviceRemote.AddProvideChangeListener(provideChangeListener)
			defer provideChangeListenerSub.Close()

			providePausedChangeListenerSub := deviceRemote.AddProvidePausedChangeListener(providePausedChangeListener)
			defer providePausedChangeListenerSub.Close()

			offlineChangeListenerSub := deviceRemote.AddOfflineChangeListener(offlineChangeListener)
			defer offlineChangeListenerSub.Close()

			connectChangeSub := deviceRemote.AddConnectChangeListener(connectChangeListener)
			defer connectChangeSub.Close()

			routeLocalChangeListenerSub := deviceRemote.AddRouteLocalChangeListener(routeLocalChangeListener)
			defer routeLocalChangeListenerSub.Close()

			connectLocationChangeListenerSub := deviceRemote.AddConnectLocationChangeListener(connectLocationChangeListener)
			defer connectLocationChangeListenerSub.Close()

			provideSecretKeysListenerSub := deviceRemote.AddProvideSecretKeysListener(provideSecretKeysListener)
			defer provideSecretKeysListenerSub.Close()

			networkModeListenerSub := deviceRemote.AddProvideNetworkModeChangeListener(networkModeListener)
			defer networkModeListenerSub.Close()

			windowMonitor := deviceRemote.windowMonitor()
			windowExpandEvent, providerEvents := windowMonitor.Events()
			connect.AssertNotEqual(t, windowExpandEvent, nil)
			connect.AssertNotEqual(t, providerEvents, nil)

			monitorEventCallbackSub := windowMonitor.AddMonitorEventCallback(monitorEventListener.MonitorEventCallback)
			defer monitorEventCallbackSub()

			location := &ConnectLocation{
				ConnectLocationId: &ConnectLocationId{
					ClientId:        NewId(),
					LocationId:      NewId(),
					LocationGroupId: NewId(),
					BestAvailable:   true,
				},
				// pin the rpc mirror round trip for the same-network peer
				// flag and the country id (both were dropped historically)
				NetworkPeer:       true,
				CountryLocationId: NewId(),
			}

			// set all properties

			deviceRemote.InitProvideSecretKeys()
			deviceRemote.LoadProvideSecretKeys(NewProvideSecretKeyList())
			deviceRemote.SetCanShowRatingDialog(true)
			deviceRemote.SetCanRefer(true)
			deviceRemote.SetRouteLocal(!settings.DefaultRouteLocal)
			deviceRemote.SetPerformanceProfile(&PerformanceProfile{})
			deviceRemote.SetProvideMode(ProvideModeStream)
			deviceRemote.SetProvideNetworkMode(ProvideNetworkModeWiFi)
			deviceRemote.SetProvidePaused(true)
			deviceRemote.SetOffline(true)
			deviceRemote.SetVpnInterfaceWhileOffline(true)
			deviceRemote.RemoveDestination()
			deviceRemote.SetConnectLocation(location)
			deviceRemote.SetDestination(location, NewProviderSpecList())
			deviceRemote.Shuffle()

			// the device's reports of the burst of writes above can land after
			// them, each told and kept as it lands, the last one last
			testingDeviceRemoteConverges(deviceRemote.GetConnectLocation, location)
			connect.AssertEqual(t, deviceRemote.GetCanShowRatingDialog(), true)
			connect.AssertEqual(t, deviceRemote.GetCanRefer(), true)
			connect.AssertEqual(t, deviceRemote.GetRouteLocal(), !settings.DefaultRouteLocal)
			connect.AssertNotEqual(t, deviceRemote.GetPerformanceProfile(), nil)
			connect.AssertEqual(t, deviceRemote.GetProvideMode(), ProvideModeStream)
			connect.AssertEqual(t, deviceRemote.GetProvidePaused(), true)
			connect.AssertEqual(t, deviceRemote.GetOffline(), true)
			connect.AssertEqual(t, deviceRemote.GetVpnInterfaceWhileOffline(), true)
			connect.AssertEqual(t, deviceRemote.GetConnectLocation(), location)
			connect.AssertEqual(t, deviceRemote.GetProvideNetworkMode(), ProvideNetworkModeWiFi)

			// sync

			// enable rpc
			deviceLocal, err := newDeviceLocalWithOverrides(
				networkSpace,
				byJwt,
				"",
				"",
				"",
				instanceId,
				testDeviceLocalSettingsRpc(),
				clientId,
			)
			if err != nil {
				panic(err)
			}
			defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

			deviceRemote.Sync()

			// the device applies the sync's state before it answers, and the
			// remote is synced once it has the answer
			if !deviceRemote.waitForSync(60 * time.Second) {
				t.Fatal("the remote did not sync")
			}

			connect.AssertEqual(t, deviceLocal.GetCanShowRatingDialog(), true)
			connect.AssertEqual(t, deviceLocal.GetCanRefer(), true)
			connect.AssertEqual(t, deviceLocal.GetRouteLocal(), !settings.DefaultRouteLocal)
			connect.AssertNotEqual(t, deviceLocal.GetPerformanceProfile(), nil)
			connect.AssertEqual(t, deviceLocal.GetProvideMode(), ProvideModeStream)
			connect.AssertEqual(t, deviceLocal.GetProvidePaused(), true)
			connect.AssertEqual(t, deviceLocal.GetOffline(), true)
			connect.AssertEqual(t, deviceLocal.GetVpnInterfaceWhileOffline(), true)
			connect.AssertEqual(t, deviceLocal.GetConnectLocation(), location)

			// the device's reports of the burst of writes above can land after
			// them, each told and kept as it lands, the last one last
			testingDeviceRemoteConverges(deviceRemote.GetConnectLocation, location)
			connect.AssertEqual(t, deviceRemote.GetCanShowRatingDialog(), true)
			connect.AssertEqual(t, deviceRemote.GetCanRefer(), true)
			connect.AssertEqual(t, deviceRemote.GetRouteLocal(), !settings.DefaultRouteLocal)
			connect.AssertNotEqual(t, deviceRemote.GetPerformanceProfile(), nil)
			connect.AssertEqual(t, deviceRemote.GetProvideMode(), ProvideModeStream)
			connect.AssertEqual(t, deviceRemote.GetProvidePaused(), true)
			connect.AssertEqual(t, deviceRemote.GetOffline(), true)
			connect.AssertEqual(t, deviceRemote.GetVpnInterfaceWhileOffline(), true)
			connect.AssertEqual(t, deviceRemote.GetConnectLocation(), location)
			connect.AssertEqual(t, deviceRemote.GetProvideNetworkMode(), ProvideNetworkModeWiFi)

			// each listener hears its change, told on the remote's goroutines
			for _, heard := range []struct {
				name     string
				listener *testing_listener
			}{
				{name: "provide", listener: &provideChangeListener.testing_listener},
				{name: "provide paused", listener: &providePausedChangeListener.testing_listener},
				{name: "offline", listener: &offlineChangeListener.testing_listener},
				{name: "connect", listener: &connectChangeListener.testing_listener},
				{name: "route local", listener: &routeLocalChangeListener.testing_listener},
				{name: "connect location", listener: &connectLocationChangeListener.testing_listener},
				{name: "provide secret keys", listener: &provideSecretKeysListener.testing_listener},
				{name: "monitor event", listener: &monitorEventListener.testing_listener},
				{name: "provide network mode", listener: &networkModeListener.testing_listener},
			} {
				if !heard.listener.waitEvent(30 * time.Second) {
					t.Fatalf("the %s listener heard nothing", heard.name)
				}
			}

		}()

		// FIXME once TLS certs are in place remote this
		select {
		case <-time.After(200 * time.Millisecond):
		}
	}

}

func TestDeviceRemoteApi(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	// enable rpc
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		testDeviceLocalSettingsRpc(),
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		defaultDeviceRpcSettings(),
		clientId,
		testing_deviceRpcDialerDefault(),
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	// a local stand-in for the api: what is under test is the http bridge
	// (remote request -> rpc -> local strategy fetch -> reverse response), and
	// a live endpoint made the assertions depend on external network conditions
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.Write([]byte(`{"message":"hello"}`))
		case http.MethodPost:
			requestBodyBytes, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Write(requestBodyBytes)
		default:
			http.Error(w, "unsupported method", http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()

	// sync first so the requests deterministically take the rpc bridge rather
	// than racing the background connect into the local fallback
	deviceRemote.Sync()
	connect.AssertEqual(t, deviceRemote.waitForSync(15*time.Second), true)

	bodyBytes, err := deviceRemote.httpGetRaw(ctx, server.URL+"/hello", "")
	connect.AssertEqual(t, err, nil)
	connect.AssertNotEqual(t, bodyBytes, nil)
	glog.Infof("response body=%s", string(bodyBytes))
	connect.AssertEqual(t, string(bodyBytes), `{"message":"hello"}`)

	postBodyBytes, err := deviceRemote.httpPostRaw(ctx, server.URL+"/hello", []byte(`{"echo":true}`), "")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, string(postBodyBytes), `{"echo":true}`)
}

func TestDeviceRemoteBlockAndDns(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	// enable rpc
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		testDeviceLocalSettingsRpc(),
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		defaultDeviceRpcSettings(),
		clientId,
		testing_deviceRpcDialerDefault(),
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	deviceRemote.Sync()
	connect.AssertEqual(t, deviceRemote.waitForSync(15*time.Second), true)

	localOverridesListener := &testing_blockActionOverridesChangeListener{}
	localOverridesSub := deviceLocal.AddBlockActionOverridesChangeListener(localOverridesListener)
	defer localOverridesSub.Close()

	remoteOverridesListener := &testing_blockActionOverridesChangeListener{}
	remoteOverridesSub := deviceRemote.AddBlockActionOverridesChangeListener(remoteOverridesListener)
	defer remoteOverridesSub.Close()

	remoteDnsListener := &testing_dnsResolverSettingsChangeListener{}
	remoteDnsSub := deviceRemote.AddDnsResolverSettingsChangeListener(remoteDnsListener)
	defer remoteDnsSub.Close()

	// (a) set overrides on the remote; the local and remote lists match

	hosts := NewStringList()
	hosts.addAll("example.com", "**.example.org")
	appIds := NewStringList()
	appIds.addAll("com.example.app")
	override := &BlockActionOverride{
		OverrideId:    NewId(),
		Hosts:         hosts,
		AppIds:        appIds,
		BlockOverride: &BlockOverride{Block: true},
		RouteOverride: &RouteOverride{Local: true},
	}
	overrides := NewBlockActionOverrideList()
	overrides.Add(override)
	deviceRemote.SetBlockActionOverrides(overrides)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)

	localOverrides := deviceLocal.GetBlockActionOverrides()
	connect.AssertEqual(t, localOverrides.Len(), 1)
	remoteOverrides := deviceRemote.GetBlockActionOverrides()
	connect.AssertEqual(t, remoteOverrides.Len(), 1)
	connect.AssertEqual(t, remoteOverrides, localOverrides)
	connect.AssertEqual(t, remoteOverrides.Get(0).OverrideId, override.OverrideId)
	connect.AssertEqual(t, remoteOverrides.Get(0).Hosts.getAll(), []string{"example.com", "**.example.org"})
	connect.AssertEqual(t, remoteOverrides.Get(0).AppIds.getAll(), []string{"com.example.app"})
	connect.AssertEqual(t, remoteOverrides.Get(0).BlockOverride, &BlockOverride{Block: true})
	connect.AssertEqual(t, remoteOverrides.Get(0).RouteOverride, &RouteOverride{Local: true})

	// setting via the remote fires the local overrides listener
	connect.AssertEqual(t, testing_waitFor(5*time.Second, func() bool {
		event := false
		localOverridesListener.with(func() {
			event = localOverridesListener.event
		})
		return event
	}), true)

	// (f) the local override app ids are derived from the synced overrides
	localAppIds := deviceLocal.GetLocalOverrideAppIds()
	remoteAppIds := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetLocalOverrideAppIds)
	connect.AssertNotEqual(t, remoteAppIds, nil)
	connect.AssertEqual(t, remoteAppIds, localAppIds)
	connect.AssertEqual(t, remoteAppIds.Included.Contains("com.example.app"), true)
	connect.AssertEqual(t, remoteAppIds.Excluded.Len(), 0)

	// (b) add/remove round trip

	hosts2 := NewStringList()
	hosts2.addAll("10.0.0.0/8")
	override2 := &BlockActionOverride{
		OverrideId:    NewId(),
		Hosts:         hosts2,
		BlockOverride: &BlockOverride{Block: false},
	}
	remoteOverridesListener.clear()
	deviceRemote.AddBlockActionOverride(override2)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)

	connect.AssertEqual(t, deviceLocal.GetBlockActionOverrides().Len(), 2)
	// the device's report of the list before the add can land after the add,
	// as it could land after a setter's rpc before. The device reports in
	// order: once the remote heard the list with the add, none from before it
	// can land after
	testingRemoteHeardBlockActionOverrides(t, remoteOverridesListener, 2)
	remoteOverrides = deviceRemote.GetBlockActionOverrides()
	connect.AssertEqual(t, remoteOverrides.Len(), 2)
	connect.AssertEqual(t, remoteOverrides, deviceLocal.GetBlockActionOverrides())
	connect.AssertEqual(t, remoteOverrides.Get(1).OverrideId, override2.OverrideId)
	connect.AssertEqual(t, remoteOverrides.Get(1).BlockOverride, &BlockOverride{Block: false})

	remoteOverridesListener.clear()
	deviceRemote.RemoveBlockActionOverride(override2.OverrideId)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)

	connect.AssertEqual(t, deviceLocal.GetBlockActionOverrides().Len(), 1)
	// as for the add: once the remote heard the list with the remove, no
	// report from before it can land after
	testingRemoteHeardBlockActionOverrides(t, remoteOverridesListener, 1)
	remoteOverrides = deviceRemote.GetBlockActionOverrides()
	connect.AssertEqual(t, remoteOverrides.Len(), 1)
	connect.AssertEqual(t, remoteOverrides.Get(0).OverrideId, override.OverrideId)

	// (c) the remote overrides listener fires when changed via the local

	hosts3 := NewStringList()
	hosts3.addAll("blocked.example.net")
	override3 := &BlockActionOverride{
		OverrideId:    NewId(),
		Hosts:         hosts3,
		BlockOverride: &BlockOverride{Block: true},
	}
	deviceLocal.AddBlockActionOverride(override3)

	// wait for the reverse notification with the latest full list
	connect.AssertEqual(t, testing_waitFor(10*time.Second, func() bool {
		found := false
		remoteOverridesListener.with(func() {
			found = remoteOverridesListener.event &&
				remoteOverridesListener.blockActionOverrides != nil &&
				remoteOverridesListener.blockActionOverrides.Len() == 2
		})
		return found
	}), true)

	// and the local listener fires when changed via the remote
	localOverridesListener.clear()
	deviceRemote.RemoveBlockActionOverride(override3.OverrideId)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	connect.AssertEqual(t, testing_waitFor(10*time.Second, func() bool {
		found := false
		localOverridesListener.with(func() {
			found = localOverridesListener.event &&
				localOverridesListener.blockActionOverrides != nil &&
				localOverridesListener.blockActionOverrides.Len() == 1
		})
		return found
	}), true)

	// (d) set dns resolver settings on the remote; the local and remote match

	remoteDohUrlsIpv4 := NewStringList()
	remoteDohUrlsIpv4.addAll("https://1.1.1.1/dns-query")
	localDnsIpv4 := NewStringList()
	localDnsIpv4.addAll("192.168.1.1")
	dnsResolverSettings := &DnsResolverSettings{
		EnableRemoteDoh:       true,
		EnableLocalDns:        true,
		DnsUpgradeMaskAddress: "65.49.70.66",
		RemoteDohUrlsIpv4:     remoteDohUrlsIpv4,
		LocalDnsIpv4:          localDnsIpv4,
		EnableFallback:        true,
	}
	deviceRemote.SetDnsResolverSettings(dnsResolverSettings)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)

	localDns := deviceLocal.GetDnsResolverSettings()
	connect.AssertNotEqual(t, localDns, nil)
	connect.AssertEqual(t, localDns.EnableRemoteDoh, true)
	connect.AssertEqual(t, localDns.EnableLocalDns, true)
	connect.AssertEqual(t, localDns.EnableLocalDoh, false)
	connect.AssertEqual(t, localDns.EnableRemoteDns, false)
	connect.AssertEqual(t, localDns.EnableFallback, true)
	connect.AssertEqual(t, localDns.DnsUpgradeMaskAddress, "65.49.70.66")
	connect.AssertEqual(t, localDns.RemoteDohUrlsIpv4.getAll(), []string{"https://1.1.1.1/dns-query"})
	connect.AssertEqual(t, localDns.LocalDnsIpv4.getAll(), []string{"192.168.1.1"})

	remoteDns := deviceRemote.GetDnsResolverSettings()
	connect.AssertNotEqual(t, remoteDns, nil)
	connect.AssertEqual(t, remoteDns, localDns)

	// setting via the remote fires the remote dns listener (reverse notified)
	connect.AssertEqual(t, testing_waitFor(10*time.Second, func() bool {
		found := false
		remoteDnsListener.with(func() {
			found = remoteDnsListener.event &&
				remoteDnsListener.dnsResolverSettings != nil &&
				remoteDnsListener.dnsResolverSettings.EnableLocalDns &&
				remoteDnsListener.dnsResolverSettings.RemoteDohUrlsIpv4.Contains("https://1.1.1.1/dns-query")
		})
		return found
	}), true)

	// (e) the stats getters return non-nil while connected

	// each once its first read lands (device_remote_getter_read.go)
	connect.AssertNotEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetPacketStats), nil)
	connect.AssertNotEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetBlockStats), nil)
	connect.AssertNotEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetEgressContractStats), nil)
	connect.AssertNotEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetIngressContractStats), nil)
	connect.AssertNotEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetBlockActions), nil)
	connect.AssertNotEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetEgressContractDetails), nil)
	connect.AssertNotEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetIngressContractDetails), nil)

	// (g) block actions round trip with the deciding override id

	blockActionOverrideId := connect.NewId()
	deviceLocal.updateBlockActions([]*connect.BlockAction{
		{
			Time:            time.Now(),
			Ips:             []netip.Addr{netip.MustParseAddr("203.0.113.9")},
			Hosts:           []string{"blocked.example.org"},
			Block:           true,
			BlockOverrideId: &blockActionOverrideId,
			PacketCount:     1,
			ByteCount:       10,
		},
	})
	remoteWindow := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetBlockActions)
	connect.AssertEqual(t, remoteWindow.BlockActions.Len(), 1)
	remoteAction := remoteWindow.BlockActions.Get(0)
	connect.AssertEqual(t, remoteAction.Block, true)
	connect.AssertEqual(t, remoteAction.Hosts.Contains("blocked.example.org"), true)
	connect.AssertNotEqual(t, remoteAction.OverrideId, nil)
	connect.AssertEqual(t, remoteAction.OverrideId.Cmp(newId(blockActionOverrideId)), 0)
}

// TestDeviceRemotePacketAndProviderStats threads the packet stats and the
// provider stats surfaces over rpc: the getters, the add listeners with their
// reverse notifications, and the initial fire on the sync reverse.
func TestDeviceRemotePacketAndProviderStats(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		defaultDeviceRpcSettings(),
		clientId,
		testing_deviceRpcDialerDefault(),
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	// a provider listener added before the local connects is carried by the
	// sync request and receives the initial state on the sync reverse
	initialProviderPacketStatsListener := &testing_packetStatsChangeListener{}
	initialProviderPacketStatsSub := deviceRemote.AddProviderPacketStatsChangeListener(initialProviderPacketStatsListener)
	defer initialProviderPacketStatsSub.Close()

	// enable rpc (the default settings allow the provider)
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		testDeviceLocalSettingsRpc(),
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	deviceRemote.Sync()
	connect.AssertEqual(t, deviceRemote.waitForSync(15*time.Second), true)

	connect.AssertEqual(t, testing_waitFor(10*time.Second, func() bool {
		fired := false
		initialProviderPacketStatsListener.with(func() {
			fired = initialProviderPacketStatsListener.event &&
				initialProviderPacketStatsListener.packetStats != nil
		})
		return fired
	}), true)

	// (a) the getters return non-nil (zero) values while connected

	// each once its first read lands (device_remote_getter_read.go)
	providerPacketStats := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetProviderPacketStats)
	connect.AssertNotEqual(t, providerPacketStats, nil)
	connect.AssertEqual(t, providerPacketStats.RemoteEgressPacketCount, int64(0))
	connect.AssertNotEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetProviderEgressContractStats), nil)
	connect.AssertNotEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetProviderIngressContractStats), nil)
	providerEgressDetails := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetProviderEgressContractDetails)
	connect.AssertNotEqual(t, providerEgressDetails, nil)
	connect.AssertEqual(t, providerEgressDetails.Len(), 0)
	providerIngressDetails := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetProviderIngressContractDetails)
	connect.AssertNotEqual(t, providerIngressDetails, nil)
	connect.AssertEqual(t, providerIngressDetails.Len(), 0)

	// (b) the client packet stats listener receives the reverse notification

	packetStatsListener := &testing_packetStatsChangeListener{}
	packetStatsSub := deviceRemote.AddPacketStatsChangeListener(packetStatsListener)
	defer packetStatsSub.Close()

	deviceLocal.updatePacketStats(&connect.PacketStats{
		RemoteEgressPacketCount: 10,
		RemoteEgressByteCount:   1000,
	})
	connect.AssertEqual(t, testing_waitFor(10*time.Second, func() bool {
		found := false
		packetStatsListener.with(func() {
			found = packetStatsListener.packetStats != nil &&
				packetStatsListener.packetStats.RemoteEgressByteCount == 1000
		})
		return found
	}), true)

	// (c) the provider packet stats listener receives the reverse notification

	providerPacketStatsListener := &testing_packetStatsChangeListener{}
	providerPacketStatsSub := deviceRemote.AddProviderPacketStatsChangeListener(providerPacketStatsListener)
	defer providerPacketStatsSub.Close()

	deviceLocal.updateProviderPacketStats(&connect.PacketStats{
		RemoteIngressPacketCount: 7,
		RemoteIngressByteCount:   700,
	})
	connect.AssertEqual(t, testing_waitFor(10*time.Second, func() bool {
		found := false
		providerPacketStatsListener.with(func() {
			found = providerPacketStatsListener.packetStats != nil &&
				providerPacketStatsListener.packetStats.RemoteIngressByteCount == 700
		})
		return found
	}), true)

	// the client packet stats listener must not see the provider event
	packetStatsListener.with(func() {
		connect.AssertEqual(t, packetStatsListener.packetStats.RemoteIngressByteCount, ByteCount(0))
	})

	// (d) the provider contract stats and details listeners receive the
	// reverse notifications

	providerIngressStatsListener := &testing_contractStatsChangeListener{}
	providerIngressStatsSub := deviceRemote.AddProviderIngressContractStatsChangeListener(providerIngressStatsListener)
	defer providerIngressStatsSub.Close()

	providerIngressDetailsListener := &testing_contractDetailsChangeListener{}
	providerIngressDetailsSub := deviceRemote.AddProviderIngressContractDetailsChangeListener(providerIngressDetailsListener)
	defer providerIngressDetailsSub.Close()

	us := connect.NewId()
	peer := connect.NewId()
	stream := connect.NewId()
	ingressContractId := connect.NewId()
	companionContractId := connect.NewId()

	deviceLocal.updateProviderContractStatsEvents([]*connect.ContractStatsEvent{
		{
			ContractId:         ingressContractId,
			Receive:            true,
			Path:               connect.TransferPath{SourceId: peer, DestinationId: us, StreamId: stream},
			TransferByteCount:  10000,
			UsedByteCount:      1000,
			UsedByteCountDelta: 1000,
			Open:               true,
		},
		{
			ContractId:         companionContractId,
			Receive:            false,
			Companion:          true,
			Path:               connect.TransferPath{SourceId: us, DestinationId: peer, StreamId: stream},
			TransferByteCount:  20000,
			UsedByteCount:      500,
			UsedByteCountDelta: 500,
			Open:               true,
		},
	})

	connect.AssertEqual(t, testing_waitFor(10*time.Second, func() bool {
		found := false
		providerIngressStatsListener.with(func() {
			found = providerIngressStatsListener.contractStats != nil &&
				providerIngressStatsListener.contractStats.ContractUsedByteCount == 1000 &&
				providerIngressStatsListener.contractStats.CompanionContractUsedByteCount == 500
		})
		return found
	}), true)

	connect.AssertEqual(t, testing_waitFor(10*time.Second, func() bool {
		found := false
		providerIngressDetailsListener.with(func() {
			found = providerIngressDetailsListener.contractDetails != nil &&
				providerIngressDetailsListener.contractDetails.ContractId != nil &&
				providerIngressDetailsListener.contractDetails.ContractId.Cmp(newId(ingressContractId)) == 0
		})
		return found
	}), true)

	// (e) the getters over rpc reflect the local state

	// once the getters' reads in the background land
	// (device_remote_getter_read.go)
	remoteIngressStats := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetProviderIngressContractStats)
	connect.AssertEqual(t, remoteIngressStats, deviceLocal.GetProviderIngressContractStats())
	connect.AssertEqual(t, remoteIngressStats.ContractUsedByteCount, ByteCount(1000))
	remoteIngressDetails := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetProviderIngressContractDetails)
	connect.AssertEqual(t, remoteIngressDetails.Len(), 1)
	connect.AssertEqual(t, remoteIngressDetails.Get(0).ContractUsedByteCount, ByteCount(1000))
	connect.AssertEqual(t, remoteIngressDetails.Get(0).Status, ContractStatusOpen)
	if p := remoteIngressDetails.Get(0).ContractTransferPath; p == nil || p.SourceId == nil || p.SourceId.Cmp(newId(peer)) != 0 {
		t.Fatalf("expected the contract transfer path over rpc, got %+v", p)
	}
}

// TestDeviceRemoteProviderStatsNoProvider pins the noop provider surface over
// rpc: when the local device has no provider the getters return nil and the
// sync does not fire the provider listeners.
func TestDeviceRemoteProviderStatsNoProvider(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		defaultDeviceRpcSettings(),
		clientId,
		testing_deviceRpcDialerDefault(),
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	// the listeners are added before the device is up, so the sync carries
	// them and its reverse pass tells each one the device has state for
	providerPacketStatsListener := &testing_packetStatsChangeListener{}
	providerPacketStatsSub := deviceRemote.AddProviderPacketStatsChangeListener(providerPacketStatsListener)
	defer providerPacketStatsSub.Close()

	providerEgressStatsListener := &testing_contractStatsChangeListener{}
	providerEgressStatsSub := deviceRemote.AddProviderEgressContractStatsChangeListener(providerEgressStatsListener)
	defer providerEgressStatsSub.Close()

	// told by the pass right after the provider listeners
	dnsResolverSettingsListener := &testing_dnsResolverSettingsChangeListener{}
	dnsResolverSettingsSub := deviceRemote.AddDnsResolverSettingsChangeListener(dnsResolverSettingsListener)
	defer dnsResolverSettingsSub.Close()

	settings := testDeviceLocalSettingsRpc()
	settings.AllowProvider = false
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		settings,
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer deviceLocal.Close()

	deviceRemote.Sync()
	if !deviceRemote.waitForSync(60 * time.Second) {
		t.Fatal("the remote did not sync")
	}

	if packetStats := deviceRemote.GetProviderPacketStats(); packetStats != nil {
		t.Fatalf("expected nil provider packet stats without a provider, got %+v", packetStats)
	}
	if contractStats := deviceRemote.GetProviderEgressContractStats(); contractStats != nil {
		t.Fatalf("expected nil provider egress stats without a provider, got %+v", contractStats)
	}
	if contractStats := deviceRemote.GetProviderIngressContractStats(); contractStats != nil {
		t.Fatalf("expected nil provider ingress stats without a provider, got %+v", contractStats)
	}
	if details := deviceRemote.GetProviderEgressContractDetails(); details != nil {
		t.Fatalf("expected nil provider egress details without a provider, got %+v", details)
	}
	if details := deviceRemote.GetProviderIngressContractDetails(); details != nil {
		t.Fatalf("expected nil provider ingress details without a provider, got %+v", details)
	}

	// the device's reports arrive in the order it made them and are told in
	// that order, so once the pass's dns resolver settings are heard any
	// provider report the pass made has been told; the provider listeners have
	// no state and must not be
	if !dnsResolverSettingsListener.waitEvent(30 * time.Second) {
		t.Fatal("the sync's reverse pass did not reach the dns resolver settings listener")
	}
	providerPacketStatsListener.with(func() {
		connect.AssertEqual(t, providerPacketStatsListener.event, false)
	})
	providerEgressStatsListener.with(func() {
		connect.AssertEqual(t, providerEgressStatsListener.event, false)
	})
}

func TestDeviceRemoteLastKnownValues(t *testing.T) {
	// sync
	// then close local
	// remote should retain the values

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	settings := defaultDeviceRpcSettings()

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		settings,
		clientId,
		testing_deviceRpcDialer(settings),
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	// set all properties

	location := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{
			ClientId:        NewId(),
			LocationId:      NewId(),
			LocationGroupId: NewId(),
			BestAvailable:   true,
		},
	}

	deviceRemote.SetProvideControlMode(ProvideControlModeManual)
	deviceRemote.SetCanShowRatingDialog(true)
	deviceRemote.SetCanRefer(true)
	deviceRemote.SetRouteLocal(!settings.DefaultRouteLocal)
	deviceRemote.SetPerformanceProfile(&PerformanceProfile{})
	deviceRemote.SetProvideMode(ProvideModeStream)
	deviceRemote.SetProvidePaused(true)
	deviceRemote.SetOffline(true)
	deviceRemote.SetVpnInterfaceWhileOffline(true)
	deviceRemote.RemoveDestination()
	deviceRemote.SetConnectLocation(location)
	deviceRemote.SetDestination(location, NewProviderSpecList())
	// deviceRemote.SetProvideNetworkMode(ProvideNetworkModeAll)
	deviceRemote.Shuffle()

	// sync

	// enable rpc
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		testDeviceLocalSettingsRpc(),
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	deviceRemote.Sync()

	// the device applies the sync's state before it answers, and the remote
	// keeps the answer as its last known state before it is synced
	if !deviceRemote.waitForSync(60 * time.Second) {
		t.Fatal("the remote did not sync")
	}

	connect.AssertEqual(t, deviceLocal.GetProvideControlMode(), ProvideControlModeManual)
	connect.AssertEqual(t, deviceLocal.GetCanShowRatingDialog(), true)
	connect.AssertEqual(t, deviceLocal.GetCanRefer(), true)
	connect.AssertEqual(t, deviceLocal.GetRouteLocal(), !settings.DefaultRouteLocal)
	connect.AssertNotEqual(t, deviceLocal.GetPerformanceProfile(), nil)
	connect.AssertEqual(t, deviceLocal.GetProvideMode(), ProvideModeStream)
	connect.AssertEqual(t, deviceLocal.GetProvidePaused(), true)
	connect.AssertEqual(t, deviceLocal.GetOffline(), true)
	connect.AssertEqual(t, deviceLocal.GetVpnInterfaceWhileOffline(), true)
	connect.AssertEqual(t, deviceLocal.GetConnectLocation(), location)

	connect.AssertEqual(t, deviceRemote.GetProvideControlMode(), ProvideControlModeManual)
	connect.AssertEqual(t, deviceRemote.GetCanShowRatingDialog(), true)
	connect.AssertEqual(t, deviceRemote.GetCanRefer(), true)
	connect.AssertEqual(t, deviceRemote.GetRouteLocal(), !settings.DefaultRouteLocal)
	connect.AssertNotEqual(t, deviceLocal.GetPerformanceProfile(), nil)
	connect.AssertEqual(t, deviceRemote.GetProvideMode(), ProvideModeStream)
	connect.AssertEqual(t, deviceRemote.GetProvidePaused(), true)
	connect.AssertEqual(t, deviceRemote.GetOffline(), true)
	connect.AssertEqual(t, deviceRemote.GetVpnInterfaceWhileOffline(), true)
	connect.AssertEqual(t, deviceRemote.GetConnectLocation(), location)
	// connect.AssertEqual(t, deviceRemote.GetProvideNetworkMode(), ProvideNetworkModeAll)

	testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	// make sure the remote value retains the last know state

	connect.AssertEqual(t, deviceRemote.GetProvideControlMode(), ProvideControlModeManual)
	connect.AssertEqual(t, deviceRemote.GetCanShowRatingDialog(), true)
	connect.AssertEqual(t, deviceRemote.GetCanRefer(), true)
	connect.AssertEqual(t, deviceRemote.GetRouteLocal(), !settings.DefaultRouteLocal)
	connect.AssertNotEqual(t, deviceRemote.GetPerformanceProfile(), nil)
	connect.AssertEqual(t, deviceRemote.GetProvideMode(), ProvideModeStream)
	connect.AssertEqual(t, deviceRemote.GetProvidePaused(), true)
	connect.AssertEqual(t, deviceRemote.GetOffline(), true)
	connect.AssertEqual(t, deviceRemote.GetVpnInterfaceWhileOffline(), true)
	connect.AssertEqual(t, deviceRemote.GetConnectLocation(), location)
	// connect.AssertEqual(t, deviceRemote.GetProvideNetworkMode(), ProvideNetworkModeAll)

}

func TestDeviceRemoteLastKnownValuesListeners(t *testing.T) {
	// sync
	// then close local
	// remote should retain the values

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	settings := defaultDeviceRpcSettings()

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		settings,
		clientId,
		testing_deviceRpcDialer(settings),
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	// add all listeners

	provideChangeListener := &testing_provideChangeListener{}
	providePausedChangeListener := &testing_providePausedChangeListener{}
	offlineChangeListener := &testing_offlineChangeListener{}
	connectChangeListener := &testing_connectChangeListener{}
	routeLocalChangeListener := &testing_routeLocalChangeListener{}
	connectLocationChangeListener := &testing_connectLocationChangeListener{}
	provideSecretKeysListener := &testing_provideSecretKeysListener{}
	monitorEventListener := &testing_monitorEventListener{}

	provideChangeListenerSub := deviceRemote.AddProvideChangeListener(provideChangeListener)
	defer provideChangeListenerSub.Close()

	providePausedChangeListenerSub := deviceRemote.AddProvidePausedChangeListener(providePausedChangeListener)
	defer providePausedChangeListenerSub.Close()

	offlineChangeListenerSub := deviceRemote.AddOfflineChangeListener(offlineChangeListener)
	defer offlineChangeListenerSub.Close()

	connectChangeSub := deviceRemote.AddConnectChangeListener(connectChangeListener)
	defer connectChangeSub.Close()

	routeLocalChangeListenerSub := deviceRemote.AddRouteLocalChangeListener(routeLocalChangeListener)
	defer routeLocalChangeListenerSub.Close()

	connectLocationChangeListenerSub := deviceRemote.AddConnectLocationChangeListener(connectLocationChangeListener)
	defer connectLocationChangeListenerSub.Close()

	provideSecretKeysListenerSub := deviceRemote.AddProvideSecretKeysListener(provideSecretKeysListener)
	defer provideSecretKeysListenerSub.Close()

	windowMonitor := deviceRemote.windowMonitor()
	windowExpandEvent, providerEvents := windowMonitor.Events()
	connect.AssertNotEqual(t, windowExpandEvent, nil)
	connect.AssertNotEqual(t, providerEvents, nil)

	monitorEventCallbackSub := windowMonitor.AddMonitorEventCallback(monitorEventListener.MonitorEventCallback)
	defer monitorEventCallbackSub()

	location := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{
			ClientId:        NewId(),
			LocationId:      NewId(),
			LocationGroupId: NewId(),
			BestAvailable:   true,
		},
	}

	// set all properties

	deviceRemote.SetCanShowRatingDialog(true)
	deviceRemote.SetCanRefer(true)
	deviceRemote.SetRouteLocal(!settings.DefaultRouteLocal)
	deviceRemote.SetPerformanceProfile(&PerformanceProfile{})
	deviceRemote.SetProvideMode(ProvideModeStream)
	deviceRemote.SetProvidePaused(true)
	deviceRemote.SetOffline(true)
	deviceRemote.SetVpnInterfaceWhileOffline(true)
	deviceRemote.RemoveDestination()
	deviceRemote.SetConnectLocation(location)
	deviceRemote.SetDestination(location, NewProviderSpecList())
	deviceRemote.Shuffle()

	// sync

	// enable rpc
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		testDeviceLocalSettingsRpc(),
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	deviceRemote.Sync()

	// the device applies the sync's state before it answers, and the remote
	// is synced once it has the answer
	if !deviceRemote.waitForSync(60 * time.Second) {
		t.Fatal("the remote did not sync")
	}

	connect.AssertEqual(t, deviceLocal.GetCanShowRatingDialog(), true)
	connect.AssertEqual(t, deviceLocal.GetCanRefer(), true)
	connect.AssertEqual(t, deviceLocal.GetRouteLocal(), !settings.DefaultRouteLocal)
	connect.AssertNotEqual(t, deviceLocal.GetPerformanceProfile(), nil)
	connect.AssertEqual(t, deviceLocal.GetProvideMode(), ProvideModeStream)
	connect.AssertEqual(t, deviceLocal.GetProvidePaused(), true)
	connect.AssertEqual(t, deviceLocal.GetOffline(), true)
	connect.AssertEqual(t, deviceLocal.GetVpnInterfaceWhileOffline(), true)
	connect.AssertEqual(t, deviceLocal.GetConnectLocation(), location)

	// each listener hears the device's report, told on the remote's goroutines
	for _, heard := range []struct {
		name     string
		listener *testing_listener
	}{
		{name: "provide", listener: &provideChangeListener.testing_listener},
		{name: "provide paused", listener: &providePausedChangeListener.testing_listener},
		{name: "offline", listener: &offlineChangeListener.testing_listener},
		{name: "connect", listener: &connectChangeListener.testing_listener},
		{name: "route local", listener: &routeLocalChangeListener.testing_listener},
		{name: "connect location", listener: &connectLocationChangeListener.testing_listener},
		{name: "provide secret keys", listener: &provideSecretKeysListener.testing_listener},
		{name: "monitor event", listener: &monitorEventListener.testing_listener},
	} {
		if !heard.listener.waitEvent(30 * time.Second) {
			t.Fatalf("the %s listener heard nothing", heard.name)
		}
	}

	testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	// make sure the remote value retains the last know state
	// the last known state was set in the listeners

	connect.AssertEqual(t, deviceRemote.GetCanShowRatingDialog(), true)
	connect.AssertEqual(t, deviceRemote.GetCanRefer(), true)
	connect.AssertEqual(t, deviceRemote.GetRouteLocal(), !settings.DefaultRouteLocal)
	connect.AssertNotEqual(t, deviceRemote.GetPerformanceProfile(), nil)
	connect.AssertEqual(t, deviceRemote.GetProvideMode(), ProvideModeStream)
	connect.AssertEqual(t, deviceRemote.GetProvidePaused(), true)
	connect.AssertEqual(t, deviceRemote.GetOffline(), true)
	connect.AssertEqual(t, deviceRemote.GetVpnInterfaceWhileOffline(), true)
	connect.AssertEqual(t, deviceRemote.GetConnectLocation(), location)

}

func TestDeviceRemoteSecurityPolicyStats(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	// FIXME enable RPC
	deviceLocalSettings := DefaultDeviceLocalSettings()
	deviceLocalSettings.Verbose = false
	deviceLocalSettings.EnableRpc = true
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		deviceLocalSettings,
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		defaultDeviceRpcSettings(),
		clientId,
		testing_deviceRpcDialerDefault(),
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	deviceRemote.Sync()
	// with no session the stats answer empty and read nothing
	if !deviceRemote.waitForSync(60 * time.Second) {
		t.Fatal("the remote did not sync")
	}

	deviceRemote.egressSecurityPolicy().Stats(false)
	deviceRemote.ingressSecurityPolicy().Stats(false)

	deviceRemote.egressSecurityPolicy().Stats(true)
	deviceRemote.ingressSecurityPolicy().Stats(true)

}

func TestDeviceRemoteSelfSignedCert(t *testing.T) {
	// the device remote dials the device local over wss, pinning a self-signed
	// certificate generated for this session

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	keyMaterial, err := GenerateDeviceRpcKeyMaterial()
	connect.AssertEqual(t, err, nil)
	clientPem := keyMaterial.GetClientPem()
	clientCertPem := keyMaterial.GetClientCertPem()
	serverPem := keyMaterial.GetServerPem()
	serverCertPem := keyMaterial.GetServerCertPem()
	connect.AssertNotEqual(t, len(clientPem), 0)
	connect.AssertNotEqual(t, len(serverPem), 0)

	settings := defaultDeviceRpcSettings()

	// device local with its built-in rpc disabled; attach a manager backed by a
	// tls listener using the generated server pem
	deviceLocalSettings := DefaultDeviceLocalSettings()
	deviceLocalSettings.Verbose = false
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		deviceLocalSettings,
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	listener := NewWebsocketDeviceRpcListener(settings.Address, serverPem, clientCertPem, settings)
	rpcManager := newDeviceLocalRpcManager(deviceLocal.ctx, deviceLocal, settings, listener)
	defer testingCloseAndJoin(t, "rpcManager", rpcManager)

	// device remote presents its client cert and pins the server cert (mTLS)
	dialer := NewWebsocketDeviceRpcDialer(settings.Address, clientPem, serverCertPem, settings)
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		settings,
		clientId,
		dialer,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	deviceRemote.Sync()
	synced := deviceRemote.waitForSync(5 * time.Second)
	connect.AssertEqual(t, synced, true)

	// state propagates over the tls connection in both directions
	deviceRemote.SetOffline(false)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	connect.AssertEqual(t, deviceRemote.GetOffline(), false)
	connect.AssertEqual(t, deviceLocal.GetOffline(), false)

	// a change the device makes reaches the getter once its read lands
	deviceLocal.SetOffline(true)
	connect.AssertEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetOffline), true)
	connect.AssertEqual(t, deviceLocal.GetOffline(), true)
}

// testing_mtlsPinMismatch runs an mTLS session where one side's pin is wrong and
// asserts the handshake fails so sync never completes.
func testing_mtlsPinMismatch(t *testing.T, serverPem string, clientCertPem string, clientPem string, serverCertPem string) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	settings := defaultDeviceRpcSettings()

	deviceLocalSettings := DefaultDeviceLocalSettings()
	deviceLocalSettings.Verbose = false
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		deviceLocalSettings,
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	listener := NewWebsocketDeviceRpcListener(settings.Address, serverPem, clientCertPem, settings)
	rpcManager := newDeviceLocalRpcManager(deviceLocal.ctx, deviceLocal, settings, listener)
	defer testingCloseAndJoin(t, "rpcManager", rpcManager)

	dialer := NewWebsocketDeviceRpcDialer(settings.Address, clientPem, serverCertPem, settings)
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		settings,
		clientId,
		dialer,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	deviceRemote.Sync()
	// the pin does not match, so the handshake fails and sync never completes
	synced := deviceRemote.waitForSync(2 * time.Second)
	connect.AssertEqual(t, synced, false)
}

// TestDeviceRemoteSelfSignedCertServerPinMismatch verifies the dialer rejects a
// server presenting a certificate other than the pinned one.
func TestDeviceRemoteSelfSignedCertServerPinMismatch(t *testing.T) {
	km, err := GenerateDeviceRpcKeyMaterial()
	connect.AssertEqual(t, err, nil)
	wrong, err := GenerateDeviceRpcKeyMaterial()
	connect.AssertEqual(t, err, nil)

	// dialer pins the wrong server cert
	testing_mtlsPinMismatch(t, km.GetServerPem(), km.GetClientCertPem(), km.GetClientPem(), wrong.GetServerCertPem())
}

// TestDeviceRemoteSelfSignedCertClientPinMismatch verifies the listener rejects a
// client presenting a certificate other than the pinned one (mTLS).
func TestDeviceRemoteSelfSignedCertClientPinMismatch(t *testing.T) {
	km, err := GenerateDeviceRpcKeyMaterial()
	connect.AssertEqual(t, err, nil)
	wrong, err := GenerateDeviceRpcKeyMaterial()
	connect.AssertEqual(t, err, nil)

	// dialer presents the wrong client identity
	testing_mtlsPinMismatch(t, km.GetServerPem(), km.GetClientCertPem(), wrong.GetClientPem(), km.GetServerCertPem())
}

// TestDeviceRemoteSetRpcServerReset verifies that SetRpcServer swaps the
// transport at runtime and reconnects.
func TestDeviceRemoteSetRpcServerReset(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	keyMaterial, err := GenerateDeviceRpcKeyMaterial()
	connect.AssertEqual(t, err, nil)

	hostPort := testing_freeHostPort()
	settings := defaultDeviceRpcSettings()

	// local with built-in rpc disabled; start a tls listener via SetRpcServer
	deviceLocalSettings := DefaultDeviceLocalSettings()
	deviceLocalSettings.Verbose = false
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		deviceLocalSettings,
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	err = deviceLocal.SetRpcServer(keyMaterial.GetServerPem(), keyMaterial.GetClientCertPem(), hostPort)
	connect.AssertEqual(t, err, nil)

	// remote starts pointed at a dead port (reserved then released, so nothing
	// listens on it), so it cannot connect
	deadDialer := NewWebsocketDeviceRpcDialer(requireRemoteAddress(testing_freeHostPort()), "", "", settings)
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		settings,
		clientId,
		deadDialer,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	connect.AssertEqual(t, deviceRemote.waitForSync(500*time.Millisecond), false)

	// reset the transport to the tls listener; this should connect
	err = deviceRemote.SetRpcServer(keyMaterial.GetClientPem(), keyMaterial.GetServerCertPem(), hostPort)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, deviceRemote.waitForSync(5*time.Second), true)

	deviceRemote.SetOffline(false)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	connect.AssertEqual(t, deviceRemote.GetOffline(), false)
	connect.AssertEqual(t, deviceLocal.GetOffline(), false)
}

// TestDeviceLocalSetRpcServerRebind verifies that calling SetRpcServer again
// closes the old listener and binds a new one on the same port. A dialer using
// the new session's material connecting successfully proves the new listener
// (which pins the new client cert) is the one bound — the old listener pinned a
// different client cert and would reject it.
func TestDeviceLocalSetRpcServerRebind(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	hostPort := testing_freeHostPort()
	settings := defaultDeviceRpcSettings()

	deviceLocalSettings := DefaultDeviceLocalSettings()
	deviceLocalSettings.Verbose = false
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		deviceLocalSettings,
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	// bind once
	km1, err := GenerateDeviceRpcKeyMaterial()
	connect.AssertEqual(t, err, nil)
	err = deviceLocal.SetRpcServer(km1.GetServerPem(), km1.GetClientCertPem(), hostPort)
	connect.AssertEqual(t, err, nil)

	// rebind on the SAME port with fresh material
	km2, err := GenerateDeviceRpcKeyMaterial()
	connect.AssertEqual(t, err, nil)
	err = deviceLocal.SetRpcServer(km2.GetServerPem(), km2.GetClientCertPem(), hostPort)
	connect.AssertEqual(t, err, nil)

	// a remote using the new material must connect to the rebound listener
	dialer := NewWebsocketDeviceRpcDialer(requireRemoteAddress(hostPort), km2.GetClientPem(), km2.GetServerCertPem(), settings)
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		settings,
		clientId,
		dialer,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	connect.AssertEqual(t, deviceRemote.waitForSync(5*time.Second), true)
	deviceRemote.SetOffline(false)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	connect.AssertEqual(t, deviceLocal.GetOffline(), false)
}

type testing_remoteChangeCounter struct {
	stateLock    sync.Mutex
	connectCount int
}

func (self *testing_remoteChangeCounter) RemoteChanged(remoteConnected bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if remoteConnected {
		self.connectCount++
	}
}

func (self *testing_remoteChangeCounter) count() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.connectCount
}

// TestDeviceRemoteStaysConnected verifies that once synced the session stays
// connected (no tight sync/reconnect loop).
func TestDeviceRemoteStaysConnected(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	settings := defaultDeviceRpcSettings()

	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		testDeviceLocalSettingsRpc(),
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		settings,
		clientId,
		testing_deviceRpcDialer(settings),
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	counter := &testing_remoteChangeCounter{}
	sub := deviceRemote.AddRemoteChangeListener(counter)
	defer sub.Close()

	deviceRemote.Sync()
	connect.AssertEqual(t, deviceRemote.waitForSync(5*time.Second), true)

	// hold; a healthy session stays connected (one connect event), a tight loop
	// produces many
	select {
	case <-time.After(3 * time.Second):
	}

	c := counter.count()
	glog.Infof("[test]remote connect count = %d", c)
	connect.AssertEqual(t, c <= 1, true)
}

// TestDeviceRpcSetRpcServerIdempotent verifies that re-applying the same rpc
// server (on both the remote dialer and the local listener) does not reset a
// live connection — i.e. no tight resync loop when the app re-applies the same
// transport on every state change.
func TestDeviceRpcSetRpcServerIdempotent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	settings := defaultDeviceRpcSettings()
	// the default transport, restated explicitly: SetRpcServer with the address
	// already in use must be a no-op on both sides
	hostPort := deviceRpcHostPort(settings.Address)

	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		testDeviceLocalSettingsRpc(),
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	// the remote dials nothing until its transport is set, as an app's
	// (NewDeviceRemoteWithDefaults)
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		settings,
		clientId,
		nil,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	counter := &testing_remoteChangeCounter{}
	sub := deviceRemote.AddRemoteChangeListener(counter)
	defer sub.Close()

	// record the transport config on both sides before the session starts: the
	// device's first rebinds its listener, and the remote's first sets its
	// dialer, so the session the remote syncs is the one the test watches
	connect.AssertEqual(t, deviceLocal.SetRpcServer("", "", hostPort), nil)
	connect.AssertEqual(t, deviceRemote.SetRpcServer("", "", hostPort), nil)
	deviceRemote.Sync()
	if !deviceRemote.waitForSync(60 * time.Second) {
		t.Fatal("the remote did not sync")
	}
	// the session's connect is told after the sync is published
	if !testing_waitFor(30*time.Second, func() bool {
		return 0 < counter.count()
	}) {
		t.Fatal("the remote did not tell its connect")
	}

	baseline := counter.count()

	// re-applying the same transport repeatedly must be a no-op (no reconnects)
	for range 10 {
		connect.AssertEqual(t, deviceLocal.SetRpcServer("", "", hostPort), nil)
		connect.AssertEqual(t, deviceRemote.SetRpcServer("", "", hostPort), nil)
		select {
		case <-time.After(100 * time.Millisecond):
		}
	}
	select {
	case <-time.After(500 * time.Millisecond):
	}

	glog.Infof("[test]connect count baseline=%d final=%d", baseline, counter.count())
	connect.AssertEqual(t, counter.count(), baseline)
}

// TestDeviceRpcSyncRejectsInstanceMismatch: a remote must only pair with the
// device instance it was built for. The rpc address can be reused (a stale
// process still bound to the port, another app on the same machine), so the
// local rejects a sync carrying a different instance id — before applying any
// of the remote's cached state — and the remote stays unsynced instead of
// silently driving (and being driven by) the wrong device.
func TestDeviceRpcSyncRejectsInstanceMismatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	settings := defaultDeviceRpcSettings()

	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace, byJwt, "", "", "", NewId(), testDeviceLocalSettingsRpc(), clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	// the remote expects a different instance on the same address. seed a
	// cached write while offline: a rejected sync must never apply it.
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace, byJwt, NewId(), settings, clientId, testing_deviceRpcDialer(settings),
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	localRouteLocal := deviceLocal.GetRouteLocal()
	deviceRemote.SetRouteLocal(!localRouteLocal)

	deviceRemote.Sync()
	connect.AssertEqual(t, deviceRemote.waitForSync(2*time.Second), false)
	connect.AssertEqual(t, deviceLocal.GetRouteLocal(), localRouteLocal)

	// a remote built for the local's instance syncs on the same address
	matchedRemote, err := newDeviceRemoteWithOverrides(
		networkSpace, byJwt, deviceLocal.GetInstanceId(), settings, clientId, testing_deviceRpcDialer(settings),
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "matchedRemote", matchedRemote)

	matchedRemote.Sync()
	connect.AssertEqual(t, matchedRemote.waitForSync(5*time.Second), true)
}

// TestDeviceRpcKeyMaterialStrings verifies the generated PEM strings are
// well-formed and complete an mTLS handshake when used verbatim — the app and
// extension carry them through unchanged, so all encoding lives in the SDK.
func TestDeviceRpcKeyMaterialStrings(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()

	keyMaterial, err := GenerateDeviceRpcKeyMaterial()
	connect.AssertEqual(t, err, nil)

	clientPem := keyMaterial.GetClientPem()
	clientCertPem := keyMaterial.GetClientCertPem()
	serverPem := keyMaterial.GetServerPem()
	serverCertPem := keyMaterial.GetServerCertPem()

	// the values are opaque PEM strings, carried verbatim by the app/extension
	connect.AssertEqual(t, strings.Contains(serverCertPem, "BEGIN CERTIFICATE"), true)
	connect.AssertEqual(t, strings.Contains(serverPem, "BEGIN CERTIFICATE"), true)
	connect.AssertEqual(t, strings.Contains(serverPem, "PRIVATE KEY"), true)
	connect.AssertEqual(t, strings.Contains(clientCertPem, "BEGIN CERTIFICATE"), true)
	connect.AssertEqual(t, strings.Contains(clientPem, "PRIVATE KEY"), true)

	settings := defaultDeviceRpcSettings()

	deviceLocalSettings := DefaultDeviceLocalSettings()
	deviceLocalSettings.Verbose = false
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		deviceLocalSettings,
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	err = deviceLocal.SetRpcServer(serverPem, clientCertPem, deviceRpcHostPort(settings.Address))
	connect.AssertEqual(t, err, nil)

	dialer := NewWebsocketDeviceRpcDialer(settings.Address, clientPem, serverCertPem, settings)
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		settings,
		clientId,
		dialer,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	deviceRemote.Sync()
	connect.AssertEqual(t, deviceRemote.waitForSync(5*time.Second), true)

	deviceRemote.SetOffline(false)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	connect.AssertEqual(t, deviceRemote.GetOffline(), false)
	connect.AssertEqual(t, deviceLocal.GetOffline(), false)
}

type testing_listener struct {
	stateLock sync.Mutex
	event     bool
	// closes at the first event since the last clear; nil until one is
	// marked or waited for
	heard chan struct{}
}

func (self *testing_listener) clear() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.event = false
	self.heard = nil
}

// Marks an event. Must be called with stateLock.
func (self *testing_listener) markEventWithLock() {
	self.event = true
	if self.heard == nil {
		self.heard = make(chan struct{})
	}
	select {
	case <-self.heard:
	default:
		close(self.heard)
	}
}

// Waits for an event since the last clear, and reports whether one came
// within timeout.
func (self *testing_listener) waitEvent(timeout time.Duration) bool {
	heard := func() chan struct{} {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.heard == nil {
			self.heard = make(chan struct{})
		}
		return self.heard
	}()
	select {
	case <-heard:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (self *testing_listener) with(c func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	c()
}

// Waits until the listener has had an event. The bound only ends a test whose event never comes: the caller asserts it.
func (self *testing_listener) await() bool {
	return testing_waitFor(testingScaled(30*time.Second), func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		return self.event
	})
}

type testing_provideChangeListener struct {
	testing_listener
	provideEnabled bool
}

func (self *testing_provideChangeListener) ProvideChanged(provideEnabled bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.provideEnabled = provideEnabled
}

type testing_providePausedChangeListener struct {
	testing_listener
	providePaused bool
}

func (self *testing_providePausedChangeListener) ProvidePausedChanged(providePaused bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.providePaused = providePaused
}

type testing_offlineChangeListener struct {
	testing_listener
	eventOffline                  bool
	eventVpnInterfaceWhileOffline bool
}

func (self *testing_offlineChangeListener) OfflineChanged(offline bool, vpnInterfaceWhileOffline bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.eventOffline = offline
	self.eventVpnInterfaceWhileOffline = vpnInterfaceWhileOffline
}

type testing_connectChangeListener struct {
	testing_listener
	connectEnabled bool
}

func (self *testing_connectChangeListener) ConnectChanged(connectEnabled bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.connectEnabled = connectEnabled
}

type testing_routeLocalChangeListener struct {
	testing_listener
	routeLocal bool
}

func (self *testing_routeLocalChangeListener) RouteLocalChanged(routeLocal bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.routeLocal = routeLocal
}

type testing_connectLocationChangeListener struct {
	testing_listener
	location *ConnectLocation
}

func (self *testing_connectLocationChangeListener) ConnectLocationChanged(location *ConnectLocation) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.location = location
}

type testing_provideSecretKeysListener struct {
	testing_listener
	provideSecretKeyList *ProvideSecretKeyList
}

func (self *testing_provideSecretKeysListener) ProvideSecretKeysChanged(provideSecretKeyList *ProvideSecretKeyList) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.provideSecretKeyList = provideSecretKeyList
}

type testing_performanceProfileChangeListener struct {
	testing_listener
	performanceProfile *PerformanceProfile
}

func (self *testing_performanceProfileChangeListener) PerformanceProfileChanged(performanceProfile *PerformanceProfile) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.performanceProfile = performanceProfile
}

type testing_providerIdentityChangeListener struct {
	testing_listener
}

func (self *testing_providerIdentityChangeListener) ProviderIdentitiesChanged() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
}

type testing_monitorEventListener struct {
	testing_listener
	windowExpandEvent *connect.WindowExpandEvent
	providerEvents    map[connect.Id]*connect.ProviderEvent
}

func (self *testing_monitorEventListener) MonitorEventCallback(windowExpandEvent *connect.WindowExpandEvent, providerEvents map[connect.Id]*connect.ProviderEvent, reset bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.windowExpandEvent = windowExpandEvent
	self.providerEvents = providerEvents
}

type testing_networkModeChangeListener struct {
	testing_listener
	provideNetworkMode *ProvideNetworkMode
}

func (self *testing_networkModeChangeListener) ProvideNetworkModeChanged(provideNetworkMode ProvideNetworkMode) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.provideNetworkMode = &provideNetworkMode
}

type testing_blockActionOverridesChangeListener struct {
	testing_listener
	blockActionOverrides *BlockActionOverrideList
}

func (self *testing_blockActionOverridesChangeListener) BlockActionOverridesChanged(blockActionOverrides *BlockActionOverrideList) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.blockActionOverrides = blockActionOverrides
}

// Returns once the remote's listener, since it was cleared, has heard the
// device's report of a list of `count` overrides. The bound ends a broken run.
func testingRemoteHeardBlockActionOverrides(t *testing.T, listener *testing_blockActionOverridesChangeListener, count int) {
	t.Helper()
	heard := testing_waitFor(10*time.Second, func() bool {
		heard := false
		listener.with(func() {
			heard = listener.event &&
				listener.blockActionOverrides != nil &&
				listener.blockActionOverrides.Len() == count
		})
		return heard
	})
	if !heard {
		t.Fatalf("the remote never heard the device's report of its %d overrides", count)
	}
}

type testing_dnsResolverSettingsChangeListener struct {
	testing_listener
	dnsResolverSettings *DnsResolverSettings
}

func (self *testing_dnsResolverSettingsChangeListener) DnsResolverSettingsChanged(dnsResolverSettings *DnsResolverSettings) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.dnsResolverSettings = dnsResolverSettings
}

type testing_packetStatsChangeListener struct {
	testing_listener
	packetStats *PacketStats
}

func (self *testing_packetStatsChangeListener) PacketStatsChanged(packetStats *PacketStats) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.packetStats = packetStats
}

type testing_contractStatsChangeListener struct {
	testing_listener
	contractStats *ContractStats
}

func (self *testing_contractStatsChangeListener) ContractStatsChanged(contractStats *ContractStats) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.contractStats = contractStats
}

type testing_contractDetailsChangeListener struct {
	testing_listener
	contractDetails *ContractDetails
}

func (self *testing_contractDetailsChangeListener) ContractDetailsChanged(contractDetails *ContractDetails) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.markEventWithLock()
	self.contractDetails = contractDetails
}

// polls until the condition holds or the timeout elapses
func testing_waitFor(timeout time.Duration, condition func() bool) bool {
	endTime := time.Now().Add(timeout)
	for {
		if condition() {
			return true
		}
		if time.Now().After(endTime) {
			return false
		}
		select {
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func testing_deviceRpcDialer(settings *deviceRpcSettings) deviceRpcDialer {
	return NewWebsocketDeviceRpcDialer(settings.Address, "", "", settings)
}

func testing_deviceRpcDialerDefault() deviceRpcDialer {
	settings := defaultDeviceRpcSettings()
	return NewWebsocketDeviceRpcDialer(settings.Address, "", "", settings)
}

// rpc test device settings: rpc enabled, security policy monitor off
func testDeviceLocalSettingsRpc() *DeviceLocalSettings {
	settings := DefaultDeviceLocalSettings()
	settings.Verbose = false
	settings.EnableRpc = true
	return settings
}

// TestDeviceLocalRpcReverseCoalesceLastValue exercises the reverse-notification
// queue directly. While one delivery is stuck — standing in for a disconnected /
// suspended remote that has stopped reading — a burst of updates must coalesce
// per key to the latest value, keep the queue bounded, and never block the
// producer. When delivery resumes, each key is delivered once, in first-seen
// order, carrying the latest value.
func TestDeviceLocalRpcReverseCoalesceLastValue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rpc := &DeviceLocalRpc{
		ctx:         ctx,
		sendPending: map[string]func(){},
		sendSignal:  make(chan struct{}, 1),
	}
	go rpc.sendLoop()

	var mu sync.Mutex
	var statusVals, provideVals []int
	recordStatus := func(v int) func() {
		return func() {
			mu.Lock()
			statusVals = append(statusVals, v)
			mu.Unlock()
		}
	}
	recordProvide := func(v int) func() {
		return func() {
			mu.Lock()
			provideVals = append(provideVals, v)
			mu.Unlock()
		}
	}

	// the gate op parks the send loop, simulating a remote that has stopped
	// reading; everything enqueued behind it must coalesce
	entered := make(chan struct{})
	release := make(chan struct{})
	rpc.enqueueReverse("gate", func() {
		close(entered)
		<-release
	})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("send loop never started the gate delivery")
	}

	// fire a burst for two keys while delivery is stuck
	const n = 100
	for i := 0; i < n; i++ {
		rpc.enqueueReverse("status", recordStatus(i))
		rpc.enqueueReverse("provide", recordProvide(i))
	}

	// the queue holds exactly one coalesced op per key, in first-seen order
	rpc.sendMu.Lock()
	pendingLen := len(rpc.sendPending)
	order := append([]string{}, rpc.sendOrder...)
	rpc.sendMu.Unlock()
	connect.AssertEqual(t, pendingLen, 2)
	connect.AssertEqual(t, order, []string{"status", "provide"})

	// resume delivery; only the latest value for each key is delivered
	close(release)

	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		sv := append([]int{}, statusVals...)
		pv := append([]int{}, provideVals...)
		mu.Unlock()
		if len(sv) == 1 && len(pv) == 1 {
			connect.AssertEqual(t, sv, []int{n - 1})
			connect.AssertEqual(t, pv, []int{n - 1})
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected one coalesced delivery per key, got status=%v provide=%v", sv, pv)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestDeviceLocalRpcReverseNotifyKeys verifies the real notification methods
// coalesce by their rpc method name: repeated updates collapse to a single
// queued entry per method, in first-seen order.
func TestDeviceLocalRpcReverseNotifyKeys(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rpc := &DeviceLocalRpc{
		ctx:         ctx,
		sendPending: map[string]func(){},
		sendSignal:  make(chan struct{}, 1),
	}
	// no send loop is started: inspect the coalesced queue directly

	for i := 0; i < 10; i++ {
		rpc.tunnelChanged(i%2 == 0)
		rpc.provideChanged(i%2 == 0)
		rpc.connectChanged(i%2 == 0)
		rpc.routeLocalChanged(i%2 == 0)
	}

	rpc.sendMu.Lock()
	order := append([]string{}, rpc.sendOrder...)
	pendingLen := len(rpc.sendPending)
	rpc.sendMu.Unlock()

	connect.AssertEqual(t, order, []string{
		"DeviceRemoteRpc.TunnelChanged",
		"DeviceRemoteRpc.ProvideChanged",
		"DeviceRemoteRpc.ConnectChanged",
		"DeviceRemoteRpc.RouteLocalChanged",
	})
	connect.AssertEqual(t, pendingLen, 4)
}

// TestDeviceLocalRpcWindowMonitorMerge verifies window monitor events coalesce
// by merging rather than replacing: provider events are last-value per clientId
// (no transition dropped), window ids union, the expand event is last-value, and
// a reset replaces the accumulated state.
func TestDeviceLocalRpcWindowMonitorMerge(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rpc := &DeviceLocalRpc{
		ctx:         ctx,
		sendPending: map[string]func(){},
		sendSignal:  make(chan struct{}, 1),
	}

	w1 := connect.NewId()
	w2 := connect.NewId()
	cA := connect.NewId()
	cB := connect.NewId()
	expand1 := &connect.WindowExpandEvent{TargetSize: 4}
	expand2 := &connect.WindowExpandEvent{TargetSize: 7}

	// first (non-reset) event seeds the accumulator
	rpc.enqueueWindowMonitorEvent(&DeviceRemoteWindowMonitorEvent{
		WindowIds:         map[connect.Id]bool{w1: true},
		WindowExpandEvent: expand1,
		ProviderEvents: map[connect.Id]*connect.ProviderEvent{
			cA: &connect.ProviderEvent{ClientId: cA, State: connect.ProviderStateInEvaluation},
		},
	})
	// second event merges: new clientId, new window id, newer expand
	rpc.enqueueWindowMonitorEvent(&DeviceRemoteWindowMonitorEvent{
		WindowIds:         map[connect.Id]bool{w2: true},
		WindowExpandEvent: expand2,
		ProviderEvents: map[connect.Id]*connect.ProviderEvent{
			cB: &connect.ProviderEvent{ClientId: cB, State: connect.ProviderStateInEvaluation},
		},
	})
	// third event updates cA to a newer state (last value per clientId wins)
	rpc.enqueueWindowMonitorEvent(&DeviceRemoteWindowMonitorEvent{
		WindowIds:         map[connect.Id]bool{w1: true},
		WindowExpandEvent: expand2,
		ProviderEvents: map[connect.Id]*connect.ProviderEvent{
			cA: &connect.ProviderEvent{ClientId: cA, State: connect.ProviderStateAdded},
		},
	})

	rpc.sendMu.Lock()
	merged := rpc.sendWindowMonitorEvent
	order := append([]string{}, rpc.sendOrder...)
	pendingLen := len(rpc.sendPending)
	rpc.sendMu.Unlock()

	connect.AssertEqual(t, order, []string{"DeviceRemoteRpc.WindowMonitorEventCallback"})
	connect.AssertEqual(t, pendingLen, 1)
	if merged == nil {
		t.Fatal("expected a merged window monitor event")
	}
	connect.AssertEqual(t, merged.Reset, false)
	connect.AssertEqual(t, merged.WindowExpandEvent, expand2)
	connect.AssertEqual(t, merged.WindowIds, map[connect.Id]bool{w1: true, w2: true})
	connect.AssertEqual(t, len(merged.ProviderEvents), 2)
	connect.AssertEqual(t, merged.ProviderEvents[cA].State, connect.ProviderStateAdded)
	connect.AssertEqual(t, merged.ProviderEvents[cB].State, connect.ProviderStateInEvaluation)

	// a reset event discards the accumulated state
	cC := connect.NewId()
	rpc.enqueueWindowMonitorEvent(&DeviceRemoteWindowMonitorEvent{
		WindowIds:         map[connect.Id]bool{w2: true},
		WindowExpandEvent: expand1,
		ProviderEvents: map[connect.Id]*connect.ProviderEvent{
			cC: &connect.ProviderEvent{ClientId: cC, State: connect.ProviderStateInEvaluation},
		},
		Reset: true,
	})

	rpc.sendMu.Lock()
	merged = rpc.sendWindowMonitorEvent
	rpc.sendMu.Unlock()
	if merged == nil {
		t.Fatal("expected a window monitor event after reset")
	}
	connect.AssertEqual(t, merged.Reset, true)
	connect.AssertEqual(t, merged.WindowIds, map[connect.Id]bool{w2: true})
	connect.AssertEqual(t, len(merged.ProviderEvents), 1)
	connect.AssertEqual(t, merged.ProviderEvents[cC].State, connect.ProviderStateInEvaluation)
}

type testing_blockingRouteLocalListener struct {
	stateLock sync.Mutex
	count     int
	last      bool
	blocked   bool
	entered   chan struct{}
	release   chan struct{}
}

func (self *testing_blockingRouteLocalListener) RouteLocalChanged(routeLocal bool) {
	self.stateLock.Lock()
	self.count += 1
	self.last = routeLocal
	first := !self.blocked
	self.blocked = true
	self.stateLock.Unlock()

	// the first callback parks here, simulating a remote that has stopped
	// draining reverse callbacks (suspended / disconnected app)
	if first {
		close(self.entered)
		<-self.release
	}
}

// Closes told once the remote tells it want. It marks the end of a run of
// reverse notifications: the remote delivers its callbacks serially in the
// order the local sent them, so a marker sent after the run is told only once
// every notification of the run has been delivered.
type testing_blockerEnabledMarkerListener struct {
	want     bool
	told     chan struct{}
	toldOnce sync.Once
}

func (self *testing_blockerEnabledMarkerListener) BlockerEnabledChanged(blockerEnabled bool) {
	if blockerEnabled == self.want {
		self.toldOnce.Do(func() { close(self.told) })
	}
}

// TestDeviceLocalRpcReverseStalledRemote drives a real remote into a stalled
// state (its callback drain is parked in a listener) and fires a burst of state
// changes on the local device. Because reverse delivery is async and coalescing,
// the local setters must not block on the stalled remote, and once the remote
// resumes it must converge to the final value having seen far fewer events than
// were fired.
//
// Each step waits on the event it needs, not on how soon it comes, so a loaded
// machine makes the test slower and never fails it: the burst must return while
// the remote is still parked, and the remote has drained once a marker sent
// after the burst is delivered. It used to require the burst within a second
// and read the listener two seconds after the release, and a loaded machine
// took longer than the second.
func TestDeviceLocalRpcReverseStalledRemote(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()
	settings := defaultDeviceRpcSettings()

	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace, byJwt, "", "", "", instanceId, testDeviceLocalSettingsRpc(), clientId,
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace, byJwt, instanceId, settings, clientId, testing_deviceRpcDialer(settings),
	)
	if err != nil {
		panic(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	listener := &testing_blockingRouteLocalListener{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	var releaseOnce sync.Once
	doRelease := func() { releaseOnce.Do(func() { close(listener.release) }) }
	defer doRelease()

	sub := deviceRemote.AddRouteLocalChangeListener(listener)
	defer sub.Close()

	deviceRemote.Sync()
	guard := testingWaitGuard(t, time.Minute)
	if !deviceRemote.waitForSync(guard) {
		t.Fatalf("the remote did not sync in %v", guard)
	}

	// force a change to drive the remote listener, then wait until it is parked
	initial := deviceLocal.GetRouteLocal()
	final := !initial
	deviceLocal.SetRouteLocal(final)
	guard = testingWaitGuard(t, time.Minute)
	select {
	case <-listener.entered:
	case <-time.After(guard):
		t.Fatalf("remote listener never received the initial update in %v", guard)
	}

	// with the remote stalled, fire a burst. each setter only enqueues a reverse
	// notification, so the burst returns while the remote stays parked. the old
	// synchronous path would block a setter once the remote's callback buffer
	// filled, until the release that only comes after the burst, so the burst
	// must outrun that buffer.
	const burst = 100
	if 2*burst <= settings.CallbackBufferSize+1 {
		t.Fatalf("a burst of %d updates does not outrun the remote's callback buffer of %d", 2*burst, settings.CallbackBufferSize)
	}
	burstDone := make(chan struct{})
	go func() {
		defer close(burstDone)
		for i := 0; i < burst; i++ {
			deviceLocal.SetRouteLocal(initial)
			deviceLocal.SetRouteLocal(final)
		}
	}()
	guard = testingWaitGuard(t, time.Minute)
	select {
	case <-burstDone:
	case <-time.After(guard):
		t.Fatalf("the burst of %d route local updates did not return in %v while the remote was parked: a setter waits on the stalled remote", 2*burst, guard)
	}

	// resume the remote and wait for it to drain: a marker goes out on the same
	// reverse queue after the burst's last notification, so once it is delivered
	// every route local delivery has ended. its listener is added only after the
	// burst, so the marker's key is first queued then: the queue keeps a key
	// where it was first queued, and one queued before the burst's last
	// notification would carry the marker ahead of it.
	doRelease()
	marker := &testing_blockerEnabledMarkerListener{
		want: !deviceLocal.GetBlockerEnabled(),
		told: make(chan struct{}),
	}
	markerSub := deviceRemote.AddBlockerEnabledChangeListener(marker)
	defer markerSub.Close()
	deviceLocal.SetBlockerEnabled(marker.want)
	guard = testingWaitGuard(t, time.Minute)
	select {
	case <-marker.told:
	case <-time.After(guard):
		t.Fatalf("the remote did not deliver the marker sent after the burst in %v", guard)
	}

	listener.stateLock.Lock()
	last := listener.last
	count := listener.count
	listener.stateLock.Unlock()

	// converged to the final value, and coalescing collapsed the burst far below
	// the number of updates fired (1 initial + 2*burst)
	if last != final {
		t.Fatalf("the remote's listener was last told %t, not the final %t", last, final)
	}
	if 1+2*burst <= count {
		t.Fatalf("the remote's listener was told %d times for %d updates: the burst did not coalesce", count, 1+2*burst)
	}
}

// testing_blockingReverseRpc stands in for the app side of the reverse rpc. The
// first Notify call parks until released — a slow but live app that has not
// drained the call — while later calls return immediately.
type testing_blockingReverseRpc struct {
	enteredOnce *sync.Once
	entered     chan struct{}
	release     chan struct{}
}

func (self *testing_blockingReverseRpc) Notify(_ bool, _ RpcVoid) error {
	first := false
	self.enteredOnce.Do(func() {
		first = true
		close(self.entered)
	})
	if first {
		<-self.release
	}
	return nil
}

// testing_newReverseService wires a DeviceLocalRpc whose reverse service is a
// real net/rpc client to server over an in-memory pipe. Returns the rpc, the
// service, and the local conn (close it to simulate the connection breaking).
func testing_newReverseService(t *testing.T, ctx context.Context, server *testing_blockingReverseRpc) (*DeviceLocalRpc, *rpcClientWithTimeout, net.Conn) {
	localConn, appConn := net.Pipe()
	t.Cleanup(func() { localConn.Close() })
	t.Cleanup(func() { appConn.Close() })

	appServer := rpc.NewServer()
	if err := appServer.RegisterName("DeviceRemoteRpc", server); err != nil {
		t.Fatal(err)
	}
	go appServer.ServeConn(appConn)

	settings := defaultDeviceRpcSettings()
	service := &rpcClientWithTimeout{
		ctx:         ctx,
		log:         settings.logger(),
		timeout:     settings.RpcCallTimeout, // unused: reverse delivery blocks
		closeClient: localConn.Close,
		client:      newDeviceRpcClient(localConn),
	}
	localRpc := &DeviceLocalRpc{
		ctx:     ctx,
		service: service,
	}
	return localRpc, service, localConn
}

// TestDeviceLocalRpcReverseBlocksAsBackPressure asserts that a reverse delivery
// to a slow but live app BLOCKS (back pressure) instead of failing, and does not
// tear down the reverse rpc. Failing here is the root cause of the extra tunnel
// disconnects: tearing down closes reverseConn, which unblocks the app's
// ServeConn, fires tunnelChanged(false), and forces a reconnect. A transiently
// slow app (the connection is fine, only the app's callback drain is parked) must
// apply back pressure, not flap the tunnel.
func TestDeviceLocalRpcReverseBlocksAsBackPressure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	server := &testing_blockingReverseRpc{
		enteredOnce: &sync.Once{},
		entered:     make(chan struct{}),
		release:     make(chan struct{}),
	}
	var releaseOnce sync.Once
	doRelease := func() { releaseOnce.Do(func() { close(server.release) }) }
	defer doRelease()

	localRpc, service, _ := testing_newReverseService(t, ctx, server)

	// deliver on a goroutine; the app parks in the handler, so this must block
	done := make(chan struct{})
	go func() {
		localRpc.reverseCall("DeviceRemoteRpc.Notify", true)
		close(done)
	}()

	select {
	case <-server.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("app reverse handler never received the call")
	}

	// while the app is parked the delivery blocks (back pressure) and does NOT
	// tear down — a transiently slow app must not flap the tunnel
	select {
	case <-done:
		t.Fatal("reverseCall returned while the app was parked (should block as back pressure)")
	case <-time.After(500 * time.Millisecond):
	}
	localRpc.stateLock.Lock()
	serviceWhileBlocked := localRpc.service
	localRpc.stateLock.Unlock()
	if serviceWhileBlocked != service {
		t.Fatal("reverse service was torn down while merely blocked on a slow app")
	}

	// once the app drains, the delivery completes — still no teardown
	doRelease()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("reverseCall did not complete after the app drained")
	}
	localRpc.stateLock.Lock()
	serviceAfter := localRpc.service
	localRpc.stateLock.Unlock()
	if serviceAfter != service {
		t.Fatal("reverse service was torn down after a successful delivery")
	}
}

// TestDeviceLocalRpcReverseTearsDownOnTransportError asserts the other half: a
// real transport error (a dead/suspended app reaped by the keepalive, modeled by
// the connection breaking under the blocked call) DOES tear down the reverse rpc
// so the tunnel reconnects. Blocking sheds transient slowness; only a dead tunnel
// reconnects.
func TestDeviceLocalRpcReverseTearsDownOnTransportError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	server := &testing_blockingReverseRpc{
		enteredOnce: &sync.Once{},
		entered:     make(chan struct{}),
		release:     make(chan struct{}),
	}
	defer func() {
		// release any parked handler goroutine at cleanup
		var once sync.Once
		once.Do(func() { close(server.release) })
	}()

	localRpc, _, localConn := testing_newReverseService(t, ctx, server)

	done := make(chan struct{})
	go func() {
		localRpc.reverseCall("DeviceRemoteRpc.Notify", true)
		close(done)
	}()

	select {
	case <-server.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("app reverse handler never received the call")
	}

	// the connection breaks under the blocked call
	localConn.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("reverseCall did not return after the connection broke")
	}
	localRpc.stateLock.Lock()
	serviceAfter := localRpc.service
	localRpc.stateLock.Unlock()
	if serviceAfter != nil {
		t.Fatal("reverse service was not torn down on a real transport error")
	}
}

// Builds a local and remote pair over the loopback rpc transport. The remote
// must have a live service when the fixture returns. Both are closed via t.Cleanup.
func testing_newSyncedDeviceLocalRemote(t *testing.T, ctx context.Context) (*DeviceLocal, *DeviceRemote) {
	t.Helper()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()
	settings := defaultDeviceRpcSettings()

	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace, byJwt, "", "", "", instanceId, testDeviceLocalSettingsRpc(), clientId,
	)
	if err != nil {
		t.Fatal(err)
	}

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace, byJwt, instanceId, settings, clientId, testing_deviceRpcDialer(settings),
	)
	if err != nil {
		testingCloseAndJoin(t, "deviceLocal", deviceLocal)
		t.Fatal(err)
	}

	t.Cleanup(func() {
		testingCloseAndJoin(t, "deviceRemote", deviceRemote)
		testingCloseAndJoin(t, "deviceLocal", deviceLocal)
	})

	// the run loop syncs on its own once it reaches the device. No Sync()
	// here: one made after that first sync asks for a second, which can land
	// while the test runs, and the device replays the connection state the
	// remote follows after each sync (device_remote_getter_read.go), which a
	// listener added meanwhile hears
	// The constructor starts the initial connection. A forced sync during
	// startup can retire that service just after it becomes ready.
	startupReconnect := deviceRemote.reconnectMonitor.NotifyChannel()
	guard := max(0, testingWaitGuard(t, 5*time.Second))
	if !deviceRemote.waitForSync(guard) {
		if syncError := deviceRemote.GetSyncError(); syncError != "" {
			t.Fatalf("device remote initial sync was rejected (%s)", deviceRpcSyncRejectionResult(syncError))
		}
		t.Fatalf("device remote did not complete its automatic sync within %v", guard)
	}
	select {
	case <-startupReconnect:
		t.Fatal("device remote requested a reconnect during fixture startup")
	default:
	}
	if !deviceRemote.GetRemoteConnected() {
		t.Fatal("device remote lost its connection after automatic sync")
	}
	return deviceLocal, deviceRemote
}

// TestDeviceRemoteMultipleToOneLocal verifies that several DeviceRemotes can
// control one DeviceLocal at the same time (e.g. the same hosted device open in
// multiple browser tabs). The deviceLocalRpcManager accepts each remote's
// connection and serves it with its own DeviceLocalRpc against the shared
// DeviceLocal, so every remote syncs, a local change fans out to all of them,
// and a change from any one remote applies to the local and reaches the others.
func TestDeviceRemoteMultipleToOneLocal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}

	clientId := connect.NewId()
	instanceId := NewId()
	settings := defaultDeviceRpcSettings()

	// one hosted DeviceLocal with its rpc manager listening; its accept loop
	// serves every remote that dials settings.Address
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace, byJwt, "", "", "", instanceId, testDeviceLocalSettingsRpc(), clientId,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	// a known starting point the remotes sync to
	deviceLocal.SetOffline(true)

	const remoteCount = 3
	remotes := make([]*DeviceRemote, 0, remoteCount)
	for i := 0; i < remoteCount; i += 1 {
		remote, err := newDeviceRemoteWithOverrides(
			networkSpace, byJwt, instanceId, settings, clientId, testing_deviceRpcDialer(settings),
		)
		if err != nil {
			t.Fatal(err)
		}
		defer testingCloseAndJoin(t, "remote", remote)
		remote.Sync()
		remotes = append(remotes, remote)
	}

	// every remote syncs and connects against the one local, and each reflects
	// the local's current state
	for i, remote := range remotes {
		if !remote.waitForSync(5 * time.Second) {
			t.Fatalf("remote %d did not sync", i)
		}
		connect.AssertEqual(t, remote.GetRemoteConnected(), true)
		connect.AssertEqual(t, remote.GetOffline(), true)
	}

	waitOffline := func(remote *DeviceRemote, want bool) bool {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if remote.GetOffline() == want {
				return true
			}
			time.Sleep(50 * time.Millisecond)
		}
		return remote.GetOffline() == want
	}

	// a change on the local fans out to every remote's reverse channel
	deviceLocal.SetOffline(false)
	for i, remote := range remotes {
		if !waitOffline(remote, false) {
			t.Fatalf("remote %d did not observe local offline=false", i)
		}
	}

	// a change from one remote applies to the local and reaches the other remotes
	remotes[0].SetOffline(true)
	if !waitOffline(remotes[0], true) {
		t.Fatal("remote 0 did not apply offline=true")
	}
	// the local reflects the remote's change
	localDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(localDeadline) && !deviceLocal.GetOffline() {
		time.Sleep(50 * time.Millisecond)
	}
	connect.AssertEqual(t, deviceLocal.GetOffline(), true)
	// and the other remotes observe it via their own reverse channels
	for i := 1; i < len(remotes); i += 1 {
		if !waitOffline(remotes[i], true) {
			t.Fatalf("remote %d did not observe remote-0-driven offline=true", i)
		}
	}
}

// TestDeviceRpcHttpOverRpc exercises the full http-over-rpc round trip: the remote
// forwards the request to the local (DeviceLocalRpc.HttpPostRaw / HttpGetRaw), the
// local performs the http call, and the body is returned to the remote via the
// reverse DeviceRemoteRpc.HttpResponse. Covers get, post (with a body), and a
// non-200 error.
func TestDeviceRpcHttpOverRpc(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte("boom"))
			return
		}
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(r.Method + ":" + r.URL.Path + ":" + string(body)))
	}))
	defer ts.Close()

	_, deviceRemote := testing_newSyncedDeviceLocalRemote(t, ctx)

	getBody, err := deviceRemote.httpGetRaw(ctx, ts.URL+"/ok", "")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, string(getBody), "GET:/ok:")

	postBody, err := deviceRemote.httpPostRaw(ctx, ts.URL+"/ok", []byte("payload"), "")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, string(postBody), "POST:/ok:payload")

	// a non-200 is surfaced as an error carried back over the reverse rpc
	_, err = deviceRemote.httpGetRaw(ctx, ts.URL+"/fail", "")
	connect.AssertNotEqual(t, err, nil)
}

// TestDeviceRpcHttpOverRpcConcurrent fires many http requests at once. Each
// response is delivered directly on its own goroutine (not via the coalescing
// state-notification queue), so this checks that concurrent responses are routed
// back to the correct caller by request id with no cross-talk.
func TestDeviceRpcHttpOverRpcConcurrent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// echo the id query param so each response is unique to its request
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(r.URL.Query().Get("id")))
	}))
	defer ts.Close()

	_, deviceRemote := testing_newSyncedDeviceLocalRemote(t, ctx)

	const n = 50
	results := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("%d", i)
			url := ts.URL + "?id=" + id
			var body []byte
			var err error
			if i%2 == 0 {
				body, err = deviceRemote.httpGetRaw(ctx, url, "")
			} else {
				body, err = deviceRemote.httpPostRaw(ctx, url, []byte(id), "")
			}
			results[i] = string(body)
			errs[i] = err
		}(i)
	}
	wg.Wait()

	for i := 0; i < n; i++ {
		connect.AssertEqual(t, errs[i], nil)
		// each request got its own response, not another request's
		connect.AssertEqual(t, results[i], fmt.Sprintf("%d", i))
	}
}

// A response can be handed over after its request registered the response
// channel and before the caller waits on it: the reverse rpc's delivery waits
// on stateLock while the request holds it to register, and runs the moment the
// request lets go. The handover never waits, so on an unbuffered channel it
// found no receiver, dropped the response and closed the channel, and the
// caller got Done with its transport standing; under load
// TestDeviceRpcHttpOverRpcConcurrent saw one of its 50 requests do that. Here
// each request is held between registering and waiting until the local's own
// response has been handed over, for a get and a post.
func TestDeviceRpcHttpResponseHandedOverBeforeTheCallerWaits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(r.URL.Query().Get("id")))
	}))
	defer ts.Close()

	_, deviceRemote := testing_newSyncedDeviceLocalRemote(t, ctx)

	// Each request waits for its own response's handover, whichever of the
	// two hooks runs first. The hooks are set before the first request takes
	// stateLock, and a delivery reads its hook only after taking the channel
	// under it.
	var stateLock sync.Mutex
	requestIdDelivered := map[connect.Id]chan struct{}{}
	deliveredFor := func(requestId connect.Id) chan struct{} {
		stateLock.Lock()
		defer stateLock.Unlock()
		delivered, ok := requestIdDelivered[requestId]
		if !ok {
			delivered = make(chan struct{})
			requestIdDelivered[requestId] = delivered
		}
		return delivered
	}
	deviceRemote.testingAfterHttpResponseDelivered = func(requestId connect.Id) {
		close(deliveredFor(requestId))
	}
	var heldCount atomic.Int64
	deviceRemote.testingAfterHttpResponseRegistered = func(requestId connect.Id) {
		heldCount.Add(1)
		select {
		case <-deliveredFor(requestId):
		case <-time.After(10 * time.Second):
			// bounds a missing premise only; the caller then returns Done
			t.Error("the local's response was never handed over")
			cancel()
		}
	}

	body, err := deviceRemote.httpGetRaw(ctx, ts.URL+"?id=get", "")
	if err != nil || string(body) != "get" {
		t.Fatalf("a get answered before its caller waited: body=%q err=%v", body, err)
	}
	body, err = deviceRemote.httpPostRaw(ctx, ts.URL+"?id=post", []byte("post"), "")
	if err != nil || string(body) != "post" {
		t.Fatalf("a post answered before its caller waited: body=%q err=%v", body, err)
	}
	if heldCount.Load() < 2 {
		t.Fatalf("held %d requests between registering and waiting, expected the get and the post", heldCount.Load())
	}
}

// testing_httpAndStateReverseRpc is an app-side reverse server whose state
// notification (TunnelChanged) parks until released, while HttpResponse always
// returns immediately and records what it received.
type testing_httpAndStateReverseRpc struct {
	tunnelOnce    *sync.Once
	tunnelEntered chan struct{}
	release       chan struct{}
	httpReceived  chan *DeviceRemoteHttpResponse
}

func (self *testing_httpAndStateReverseRpc) TunnelChanged(_ bool, _ RpcVoid) error {
	self.tunnelOnce.Do(func() { close(self.tunnelEntered) })
	<-self.release
	return nil
}

func (self *testing_httpAndStateReverseRpc) HttpResponse(httpResponse *DeviceRemoteHttpResponse, _ RpcVoid) error {
	self.httpReceived <- httpResponse
	return nil
}

// TestDeviceLocalRpcHttpResponseNotBlockedByStuckNotification asserts the split:
// http responses are delivered directly (see HttpPostRaw / HttpGetRaw), not via
// sendLoop, so a state notification stuck in the coalescing queue does not
// head-of-line block an http response (and vice versa). With sendLoop blocked
// (back pressure) inside a state-notification delivery to a parked app, a
// directly delivered http response must still arrive, and its delivery
// return, while the notification stays stuck: one that waited behind it would
// do neither before the release, which only comes at the end. It used to
// require both within a second, which a loaded machine can take longer than.
func TestDeviceLocalRpcHttpResponseNotBlockedByStuckNotification(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	localConn, appConn := net.Pipe()
	defer localConn.Close()
	defer appConn.Close()

	server := &testing_httpAndStateReverseRpc{
		tunnelOnce:    &sync.Once{},
		tunnelEntered: make(chan struct{}),
		release:       make(chan struct{}),
		httpReceived:  make(chan *DeviceRemoteHttpResponse, 1),
	}
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(server.release) })

	appServer := rpc.NewServer()
	if err := appServer.RegisterName("DeviceRemoteRpc", server); err != nil {
		t.Fatal(err)
	}
	go appServer.ServeConn(appConn)

	settings := defaultDeviceRpcSettings()
	service := &rpcClientWithTimeout{
		ctx:         ctx,
		log:         settings.logger(),
		timeout:     settings.RpcCallTimeout, // unused: reverse delivery blocks
		closeClient: localConn.Close,
		client:      newDeviceRpcClient(localConn),
	}
	defer service.Close()

	localRpc := &DeviceLocalRpc{
		ctx:         ctx,
		service:     service,
		sendPending: map[string]func(){},
		sendSignal:  make(chan struct{}, 1),
	}
	go localRpc.sendLoop()

	// park sendLoop inside a state-notification delivery (the app handler blocks)
	localRpc.reverseNotify("DeviceRemoteRpc.TunnelChanged", true)
	guard := testingWaitGuard(t, time.Minute)
	select {
	case <-server.tunnelEntered:
	case <-time.After(guard):
		t.Fatalf("sendLoop never delivered the state notification in %v", guard)
	}

	// with sendLoop stuck, an http response delivered directly must still arrive
	httpResponse := newDeviceRemoteHttpResponse(connect.NewId(), []byte("ok"), nil)
	delivered := make(chan struct{})
	go func() {
		defer close(delivered)
		localRpc.reverseCall("DeviceRemoteRpc.HttpResponse", httpResponse)
	}()

	guard = testingWaitGuard(t, time.Minute)
	select {
	case got := <-server.httpReceived:
		connect.AssertEqual(t, got.RequestId, httpResponse.RequestId)
		connect.AssertEqual(t, string(got.BodyBytes), "ok")
	case <-time.After(guard):
		t.Fatalf("http response was not delivered in %v while a state notification was stuck in sendLoop", guard)
	}
	// and its delivery returned, i.e. it did not wait behind the state
	// notification that is blocking sendLoop
	guard = testingWaitGuard(t, time.Minute)
	select {
	case <-delivered:
	case <-time.After(guard):
		t.Fatalf("the http response's delivery did not return in %v while a state notification was stuck in sendLoop", guard)
	}
}

// testing_panicRpc has a served method that panics, to exercise the forward
// serve loop's panic recovery.
type testing_panicRpc struct {
	pinged chan struct{}
}

func (self *testing_panicRpc) Panic(_ bool, _ RpcVoid) error {
	panic("boom")
}

func (self *testing_panicRpc) Ping(_ bool, _ RpcVoid) error {
	select {
	case self.pinged <- struct{}{}:
	default:
	}
	return nil
}

// TestDeviceLocalRpcServedPanicRecovered mirrors run()'s serial serve loop and
// asserts that a panic in a served method does NOT crash the process (the server
// does not recover handler panics — without the HandleError wrapper this test
// binary would crash) and that serving continues with later calls.
func TestDeviceLocalRpcServedPanicRecovered(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	srv := &testing_panicRpc{pinged: make(chan struct{}, 1)}
	server := newDeviceRpcServer("T", srv, newDeviceRpcMethods(map[string]any{
		"Panic": (*testing_panicRpc).Panic,
		"Ping":  (*testing_panicRpc).Ping,
	}))

	// the exact serve loop from DeviceLocalRpc.run()
	go func() {
		codec := newGobServerCodec(serverConn)
		for ctx.Err() == nil {
			var serveErr error
			connect.HandleError(func() {
				serveErr = server.ServeRequest(codec)
			})
			if serveErr != nil {
				return
			}
		}
	}()

	client := newDeviceRpcClient(clientConn)
	defer client.Close()

	var void RpcVoid
	// fire the panicking call; the handler panics before writing a response, so
	// this call never completes — we only need the server to have processed it
	client.Go("T.Panic", true, &void, make(chan *deviceRpcCall, 1))

	// serving must continue after the recovered panic: a later call still succeeds
	done := make(chan error, 1)
	go func() { done <- client.Call("T.Ping", true, &void) }()
	select {
	case err := <-done:
		connect.AssertEqual(t, err, nil)
	case <-time.After(5 * time.Second):
		t.Fatal("server did not continue serving after a recovered handler panic")
	}
	select {
	case <-srv.pinged:
	case <-time.After(time.Second):
		t.Fatal("ping handler did not run")
	}
}

// Encodes one type and decodes it as another, as two rpc peers of different
// versions do.
func gobRoundTripAs[T any](t *testing.T, value any) T {
	t.Helper()
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(value); err != nil {
		t.Fatal(err)
	}
	var out T
	if err := gob.NewDecoder(&buf).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}
