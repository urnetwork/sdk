// The writes of a DeviceRemote, its setters and the commands that answer
// nothing, return at once while the device process holds a connect view's
// window monitor add, and reach the device process in the order the app made
// them (device_remote_write_queue.go). The apps call the setters on their main
// thread. A setter made its rpc there and held the remote's command lock
// across it, as the window monitor add does across its own, so a toggle froze
// the screen for as long as the device process took to answer whatever held
// the lock: up to the call timeout. The getters were fixed the same way
// (TestDeviceRemoteGettersAnswerWhileTheDeviceProcessHoldsAWindowMonitorAdd).
//
// The device process's answers are held at the transport, and the add's
// request has gone out before any write is made (the gate's barrier), so a
// write that waits on the add or on its own rpc does not return until the
// test opens the gate. The bound only ends a broken run.
package sdk

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// One write of a DeviceRemote, as an app makes it.
type deviceRemoteWriteCall struct {
	name string
	call func(remote *DeviceRemote)
}

// The exported methods of a DeviceRemote that answer nothing and do not write
// to its device process: its lifecycle, the sync request (a wake of the run
// loop), and the sn calls of the app process's own, which answer through
// callbacks. Also FlushGlog, a barrier: the log export that calls it zips the
// device process's files next, and needs its buffered lines in them.
var deviceRemoteNotWrites = []string{
	"Cancel",
	"Close",
	"Sync",
	"FlushGlog",
	"ClearSnWalletCache",
	"ConnectSnWallet",
	"SnClaim",
	"SnClaimNow",
	"SnClaimStatus",
	"SnClaims",
	"SnCtfClient",
	"SnGasBalance",
	"SnLedgerAccounts",
	"SnLedgerClaim",
	"SyncSnChainSettings",
	"SyncSnWallet",
}

// Every exported method of a DeviceRemote that answers nothing, other than
// deviceRemoteNotWrites and the closes of its view controllers, which its
// view controller manager gives it.
func deviceRemoteWriteNames() []string {
	remoteType := reflect.TypeOf((*DeviceRemote)(nil))
	var names []string
	for i := 0; i < remoteType.NumMethod(); i += 1 {
		method := remoteType.Method(i)
		if method.Type.NumOut() != 0 || slices.Contains(deviceRemoteNotWrites, method.Name) {
			continue
		}
		if strings.HasPrefix(method.Name, "Close") && strings.HasSuffix(method.Name, "ViewController") {
			continue
		}
		names = append(names, method.Name)
	}
	return names
}

// Every write of `remote`, with synthetic arguments. The values that the
// device validates (the dns selection, the transport settings) start from what
// the remote answers, so the device takes them.
func deviceRemoteWriteCalls(remote *DeviceRemote) []deviceRemoteWriteCall {
	location := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{ClientId: NewId()},
		Name:              "synthetic write location",
	}
	specs := NewProviderSpecList()
	specs.Add(&ProviderSpec{ClientId: NewId()})
	hosts := NewStringList()
	hosts.Add("blocked.example")
	override := &BlockActionOverride{
		OverrideId:    NewId(),
		Hosts:         hosts,
		BlockOverride: &BlockOverride{Block: true},
	}
	overrides := NewBlockActionOverrideList()
	overrides.Add(override)
	dnsResolverSettings := remote.GetDnsResolverSettings()
	transportSettings := DefaultTransportSettings()
	providerTransportSettings := DefaultTransportSettings()
	reliabilitySettings := &ReliabilitySettings{
		UdpTeardownSignal:    true,
		QuicRebindOnExitLoss: true,
		DialFailureRerace:    true,
	}
	logVerbosity := GetLogVerbosity()
	controlIpFamilyPolicy := GetControlIpFamilyPolicy()
	return []deviceRemoteWriteCall{
		{name: "Optimize", call: func(r *DeviceRemote) { r.Optimize() }},
		{name: "SetAllowForeground", call: func(r *DeviceRemote) { r.SetAllowForeground(true) }},
		{name: "SetAlwaysUseExtenders", call: func(r *DeviceRemote) { r.SetAlwaysUseExtenders(false) }},
		{name: "SetAutomaticOptimize", call: func(r *DeviceRemote) { r.SetAutomaticOptimize(false) }},
		{name: "SetBlockActionOverrides", call: func(r *DeviceRemote) { r.SetBlockActionOverrides(overrides) }},
		{name: "AddBlockActionOverride", call: func(r *DeviceRemote) { r.AddBlockActionOverride(override) }},
		{name: "RemoveBlockActionOverride", call: func(r *DeviceRemote) { r.RemoveBlockActionOverride(override.OverrideId) }},
		{name: "SetBlockerEnabled", call: func(r *DeviceRemote) { r.SetBlockerEnabled(true) }},
		{name: "SetCanPromptIntroFunnel", call: func(r *DeviceRemote) { r.SetCanPromptIntroFunnel(false) }},
		{name: "SetCanRefer", call: func(r *DeviceRemote) { r.SetCanRefer(true) }},
		{name: "SetCanShowRatingDialog", call: func(r *DeviceRemote) { r.SetCanShowRatingDialog(false) }},
		{name: "SetConnectLocation", call: func(r *DeviceRemote) { r.SetConnectLocation(location) }},
		{name: "Reconnect", call: func(r *DeviceRemote) { r.Reconnect(location) }},
		{name: "SetDestination", call: func(r *DeviceRemote) { r.SetDestination(location, specs) }},
		{name: "RemoveDestination", call: func(r *DeviceRemote) { r.RemoveDestination() }},
		{name: "SetDefaultLocation", call: func(r *DeviceRemote) { r.SetDefaultLocation(location) }},
		{name: "SetControlIpFamilyPolicy", call: func(r *DeviceRemote) { r.SetControlIpFamilyPolicy(controlIpFamilyPolicy) }},
		{name: "SetDnsResolverSettings", call: func(r *DeviceRemote) { r.SetDnsResolverSettings(dnsResolverSettings) }},
		{name: "SetHotspotProxyEnabled", call: func(r *DeviceRemote) { r.SetHotspotProxyEnabled(false) }},
		{name: "RegenerateHotspotProxyCredentials", call: func(r *DeviceRemote) { r.RegenerateHotspotProxyCredentials() }},
		{name: "DisconnectHotspotProxyDevice", call: func(r *DeviceRemote) { r.DisconnectHotspotProxyDevice("192.0.2.20") }},
		{name: "AllowHotspotProxyDevice", call: func(r *DeviceRemote) { r.AllowHotspotProxyDevice("192.0.2.20") }},
		{name: "SetHotspotProxyDeviceLabel", call: func(r *DeviceRemote) { r.SetHotspotProxyDeviceLabel("192.0.2.20", "synthetic label") }},
		{name: "SetHotspotProxyNotifyOnJoin", call: func(r *DeviceRemote) { r.SetHotspotProxyNotifyOnJoin(false) }},
		{name: "SetLogVerbosity", call: func(r *DeviceRemote) { r.SetLogVerbosity(logVerbosity) }},
		{name: "SetMeasurementsEnabled", call: func(r *DeviceRemote) { r.SetMeasurementsEnabled(false) }},
		{name: "SetOffline", call: func(r *DeviceRemote) { r.SetOffline(false) }},
		{name: "SetVpnInterfaceWhileOffline", call: func(r *DeviceRemote) { r.SetVpnInterfaceWhileOffline(true) }},
		{name: "SetPerformanceProfile", call: func(r *DeviceRemote) { r.SetPerformanceProfile(DefaultPerformanceProfile()) }},
		{name: "SetProvideControlMode", call: func(r *DeviceRemote) { r.SetProvideControlMode(ProvideControlModeNever) }},
		{name: "SetProvideMode", call: func(r *DeviceRemote) { r.SetProvideMode(ProvideModeNone) }},
		{name: "SetProvidePaused", call: func(r *DeviceRemote) { r.SetProvidePaused(true) }},
		{name: "SetProvideNetworkMode", call: func(r *DeviceRemote) { r.SetProvideNetworkMode(ProvideNetworkModeWiFi) }},
		{name: "SetProvideExtender", call: func(r *DeviceRemote) { r.SetProvideExtender(false) }},
		{name: "SetProvideExtenderPortMapping", call: func(r *DeviceRemote) { r.SetProvideExtenderPortMapping(false) }},
		{name: "SetProvideShareLimits", call: func(r *DeviceRemote) { r.SetProvideShareLimits(NewProvideShareLimits(1024*1024, 0)) }},
		{name: "SetProvideShareMaxBytesPerSecond", call: func(r *DeviceRemote) { r.SetProvideShareMaxBytesPerSecond(2 * 1024 * 1024) }},
		{name: "SetProvideShareMonthlyByteCount", call: func(r *DeviceRemote) { r.SetProvideShareMonthlyByteCount(8 * 1024 * 1024 * 1024) }},
		{name: "SetTransportSettings", call: func(r *DeviceRemote) { r.SetTransportSettings(transportSettings) }},
		{name: "SetProviderTransportSettings", call: func(r *DeviceRemote) { r.SetProviderTransportSettings(providerTransportSettings) }},
		{name: "SetReliabilitySettings", call: func(r *DeviceRemote) { r.SetReliabilitySettings(reliabilitySettings) }},
		{name: "ResetReliabilitySettings", call: func(r *DeviceRemote) { r.ResetReliabilitySettings() }},
		{name: "ResetReliabilityMetrics", call: func(r *DeviceRemote) { r.ResetReliabilityMetrics() }},
		{name: "SetRouteLocal", call: func(r *DeviceRemote) { r.SetRouteLocal(true) }},
		{name: "SetTunnelStarted", call: func(r *DeviceRemote) { r.SetTunnelStarted(true) }},
		{name: "LoadProvideSecretKeys", call: func(r *DeviceRemote) { r.LoadProvideSecretKeys(NewProvideSecretKeyList()) }},
		{name: "InitProvideSecretKeys", call: func(r *DeviceRemote) { r.InitProvideSecretKeys() }},
		{name: "ResetExtenders", call: func(r *DeviceRemote) { r.ResetExtenders() }},
		{name: "Shuffle", call: func(r *DeviceRemote) { r.Shuffle() }},
		{name: "ShuffleExits", call: func(r *DeviceRemote) { r.ShuffleExits() }},
		{name: "SimulateNetworkChange", call: func(r *DeviceRemote) { r.SimulateNetworkChange() }},
		{name: "StopProbeSuite", call: func(r *DeviceRemote) { r.StopProbeSuite() }},
		{name: "RemoveConnectedProvider", call: func(r *DeviceRemote) { r.RemoveConnectedProvider(NewId()) }},
	}
}

// Adds a listener to the window monitor of `remote`, as a connect view does
// when it opens its grid, and returns once the add's request has gone out to
// the device process, whose answers the gate then holds. The channel takes the
// add's unsubscribe once the add returns.
func testingHoldWindowMonitorAdd(t *testing.T, remote *DeviceRemote, gate *deviceRpcAnswerGate) <-chan func() {
	t.Helper()
	addWritten := gate.requestWritten("DeviceLocalRpc.AddWindowMonitorEventListener")
	gate.hold()
	addReturned := make(chan func(), 1)
	go func() {
		addReturned <- remote.windowMonitor().AddMonitorEventCallback(func(
			windowExpandEvent *connect.WindowExpandEvent,
			providerEvents map[connect.Id]*connect.ProviderEvent,
			reset bool,
		) {
		})
	}()
	select {
	case <-addWritten:
	case <-time.After(deviceRemoteGetterTestBound):
		t.Fatal("the window monitor's add never reached the device process")
	}
	return addReturned
}

// Makes `calls` in order on one goroutine, as an app's main thread makes
// them. Returns the name of the call that has not returned once the bound ends
// a broken run, or "" when every call returned, and a channel closed once
// every call has returned.
func deviceRemoteWriteWaiting(remote *DeviceRemote, calls []deviceRemoteWriteCall) (string, <-chan struct{}) {
	var stateLock sync.Mutex
	returnedCount := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, call := range calls {
			call.call(remote)
			stateLock.Lock()
			returnedCount += 1
			stateLock.Unlock()
		}
	}()
	select {
	case <-done:
		return "", done
	case <-time.After(deviceRemoteGetterTestBound):
	}
	stateLock.Lock()
	defer stateLock.Unlock()
	if returnedCount == len(calls) {
		return "", done
	}
	return fmt.Sprintf("%s (%d of %d writes returned)", calls[returnedCount].name, returnedCount, len(calls)), done
}

// Opens the gate, and returns once the window monitor's add and the calls of
// deviceRemoteWriteWaiting have returned.
func testingReleaseWindowMonitorAdd(t *testing.T, gate *deviceRpcAnswerGate, addReturned <-chan func(), callsDone <-chan struct{}) {
	t.Helper()
	gate.open()
	select {
	case unsub := <-addReturned:
		unsub()
	case <-time.After(deviceRemoteGetterTestBound):
		t.Fatal("the window monitor's add did not return once the device process answered it")
	}
	select {
	case <-callsDone:
	case <-time.After(deviceRemoteGetterTestBound):
		t.Fatal("the writes did not return once the device process answered")
	}
}

func TestDeviceRemoteWritesReturnWhileTheDeviceProcessHoldsAWindowMonitorAdd(t *testing.T) {
	_, deviceRemote, gate := newGatedDeviceRemote(t)
	calls := deviceRemoteWriteCalls(deviceRemote)
	var callNames []string
	for _, call := range calls {
		callNames = append(callNames, call.name)
	}
	writeNames := deviceRemoteWriteNames()
	for _, name := range []string{"SetRouteLocal", "SetConnectLocation", "RemoveDestination", "Shuffle"} {
		if !slices.Contains(writeNames, name) {
			t.Fatalf("the writes found do not include %s: the enumeration is broken", name)
		}
	}
	for _, name := range writeNames {
		if !slices.Contains(callNames, name) {
			t.Fatalf("%s writes to the device process and the test does not make it: add its call, or name it in deviceRemoteNotWrites", name)
		}
	}

	addReturned := testingHoldWindowMonitorAdd(t, deviceRemote, gate)

	waiting, callsDone := deviceRemoteWriteWaiting(deviceRemote, calls)
	select {
	case <-addReturned:
		t.Fatal("the window monitor's add returned before the device process answered it")
	default:
	}
	if waiting != "" {
		t.Errorf("a write waited while the device process held the window monitor's add: %s", waiting)
	}
	testingReleaseWindowMonitorAdd(t, gate, addReturned, callsDone)
	// the device applies the writes before the test ends
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
}

// The device's settings as its rpc applies them, in order.
type deviceAppliedSettings struct {
	applied chan string
}

func (self *deviceAppliedSettings) RouteLocalChanged(routeLocal bool) {
	self.applied <- fmt.Sprintf("route local %t", routeLocal)
}

func (self *deviceAppliedSettings) BlockerEnabledChanged(blockerEnabled bool) {
	self.applied <- fmt.Sprintf("blocker %t", blockerEnabled)
}

func (self *deviceAppliedSettings) CanReferChanged(canRefer bool) {
	self.applied <- fmt.Sprintf("can refer %t", canRefer)
}

// The app's writes queue while the device process holds the window monitor's
// add, each the getters' answer at once, and the device then applies every
// one of them in the order the app made them: each in its turn, also those a
// later write of the same setting replaced, and none after a later one.
func TestDeviceRemoteWritesReachTheDeviceInTheirOrderAfterAWindowMonitorAdd(t *testing.T) {
	deviceLocal, deviceRemote, gate := newGatedDeviceRemote(t)
	appliedSettings := &deviceAppliedSettings{
		applied: make(chan string, 64),
	}
	routeLocalSub := deviceLocal.AddRouteLocalChangeListener(appliedSettings)
	defer routeLocalSub.Close()
	blockerEnabledSub := deviceLocal.AddBlockerEnabledChangeListener(appliedSettings)
	defer blockerEnabledSub.Close()
	canReferSub := deviceLocal.AddCanReferChangeListener(appliedSettings)
	defer canReferSub.Close()

	routeLocal := deviceLocal.GetRouteLocal()
	blockerEnabled := deviceLocal.GetBlockerEnabled()
	canRefer := deviceLocal.GetCanRefer()
	calls := []deviceRemoteWriteCall{
		{name: "SetRouteLocal", call: func(r *DeviceRemote) { r.SetRouteLocal(!routeLocal) }},
		{name: "SetBlockerEnabled", call: func(r *DeviceRemote) { r.SetBlockerEnabled(!blockerEnabled) }},
		{name: "SetRouteLocal", call: func(r *DeviceRemote) { r.SetRouteLocal(routeLocal) }},
		{name: "SetCanRefer", call: func(r *DeviceRemote) { r.SetCanRefer(!canRefer) }},
		{name: "SetBlockerEnabled", call: func(r *DeviceRemote) { r.SetBlockerEnabled(blockerEnabled) }},
		{name: "SetRouteLocal", call: func(r *DeviceRemote) { r.SetRouteLocal(!routeLocal) }},
	}
	wantApplied := []string{
		fmt.Sprintf("route local %t", !routeLocal),
		fmt.Sprintf("blocker %t", !blockerEnabled),
		fmt.Sprintf("route local %t", routeLocal),
		fmt.Sprintf("can refer %t", !canRefer),
		fmt.Sprintf("blocker %t", blockerEnabled),
		fmt.Sprintf("route local %t", !routeLocal),
	}

	addReturned := testingHoldWindowMonitorAdd(t, deviceRemote, gate)

	waiting, callsDone := deviceRemoteWriteWaiting(deviceRemote, calls)
	if waiting != "" {
		t.Errorf("a write waited while the device process held the window monitor's add: %s", waiting)
		testingReleaseWindowMonitorAdd(t, gate, addReturned, callsDone)
		return
	}
	// each write is the getters' answer before the device has it
	if answered := deviceRemote.GetRouteLocal(); answered != !routeLocal {
		t.Errorf("route local answered %t right after the write of %t", answered, !routeLocal)
	}
	if answered := deviceRemote.GetBlockerEnabled(); answered != blockerEnabled {
		t.Errorf("the blocker answered %t right after the write of %t", answered, blockerEnabled)
	}
	if answered := deviceRemote.GetCanRefer(); answered != !canRefer {
		t.Errorf("can refer answered %t right after the write of %t", answered, !canRefer)
	}
	select {
	case applied := <-appliedSettings.applied:
		t.Fatalf("the device applied %q while it held the window monitor's add", applied)
	default:
	}

	testingReleaseWindowMonitorAdd(t, gate, addReturned, callsDone)

	var gotApplied []string
	for len(gotApplied) < len(wantApplied) {
		select {
		case applied := <-appliedSettings.applied:
			gotApplied = append(gotApplied, applied)
		case <-time.After(deviceRemoteGetterTestBound):
			t.Fatalf("the device applied %d of %d writes: %s", len(gotApplied), len(wantApplied), strings.Join(gotApplied, ", "))
		}
	}
	if !slices.Equal(gotApplied, wantApplied) {
		t.Fatalf("the device applied the writes as\n\t%s\nwant the order the app made them\n\t%s",
			strings.Join(gotApplied, ", "), strings.Join(wantApplied, ", "))
	}
	if deviceLocal.GetRouteLocal() != !routeLocal || deviceLocal.GetBlockerEnabled() != blockerEnabled || deviceLocal.GetCanRefer() != !canRefer {
		t.Fatalf("the device holds route local %t, the blocker %t and can refer %t, want the last writes %t, %t and %t",
			deviceLocal.GetRouteLocal(), deviceLocal.GetBlockerEnabled(), deviceLocal.GetCanRefer(),
			!routeLocal, blockerEnabled, !canRefer)
	}
}

// The next request for `serviceMethod` breaks the stream it is sent on, as
// when the device process goes away as the request is sent: the device
// process never has it, and the call fails. A request on a stream dialed later
// passes.
func (self *deviceRpcAnswerGate) failWrite(serviceMethod string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.failServiceMethods == nil {
		self.failServiceMethods = map[string]bool{}
	}
	self.failServiceMethods[serviceMethod] = true
}

func (self *deviceRpcAnswerGate) failsWrite(b []byte) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for serviceMethod := range self.failServiceMethods {
		if bytes.Contains(b, []byte(serviceMethod)) {
			delete(self.failServiceMethods, serviceMethod)
			return true
		}
	}
	return false
}

type remoteConnectedChanges struct {
	changes chan bool
}

func (self *remoteConnectedChanges) RemoteChanged(remoteConnected bool) {
	self.changes <- remoteConnected
}

// A write whose rpc fails ends as it did when the setter made the rpc itself:
// the connection to the device process closes, which the remote's listeners
// hear, the write stays the getters' answer, pending, and the next sync
// carries it to the device. Here the device process never has the write
// before that sync.
func TestDeviceRemoteWriteWhoseRpcFailsIsCarriedByTheNextSync(t *testing.T) {
	deviceLocal, deviceRemote, gate := newGatedDeviceRemote(t)
	connectedChanges := &remoteConnectedChanges{
		changes: make(chan bool, 16),
	}
	remoteSub := deviceRemote.AddRemoteChangeListener(connectedChanges)
	defer remoteSub.Close()
	appliedSettings := &deviceAppliedSettings{
		applied: make(chan string, 16),
	}
	routeLocalSub := deviceLocal.AddRouteLocalChangeListener(appliedSettings)
	defer routeLocalSub.Close()

	routeLocal := deviceLocal.GetRouteLocal()
	gate.failWrite("DeviceLocalRpc.SetRouteLocal")
	waiting, callsDone := deviceRemoteWriteWaiting(deviceRemote, []deviceRemoteWriteCall{
		{name: "SetRouteLocal", call: func(r *DeviceRemote) { r.SetRouteLocal(!routeLocal) }},
	})
	if waiting != "" {
		t.Fatalf("the write waited: %s", waiting)
	}
	<-callsDone
	if answered := deviceRemote.GetRouteLocal(); answered != !routeLocal {
		t.Fatalf("right after the write route local answered %t, want the write %t", answered, !routeLocal)
	}

	disconnected := false
	for !disconnected {
		select {
		case remoteConnected := <-connectedChanges.changes:
			disconnected = !remoteConnected
		case <-time.After(deviceRemoteGetterTestBound):
			t.Fatal("the remote never told its listeners the connection the failed write closed")
		}
	}
	select {
	case applied := <-appliedSettings.applied:
		if applied != fmt.Sprintf("route local %t", !routeLocal) {
			t.Fatalf("the device applied %q, want the write's route local %t", applied, !routeLocal)
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("the next sync did not carry the write: the device holds route local %t", deviceLocal.GetRouteLocal())
	}
	if answered := deviceRemote.GetRouteLocal(); answered != !routeLocal {
		t.Fatalf("after the sync route local answered %t, want the write %t", answered, !routeLocal)
	}
}

// Returns once the writes queued on `remote` have been delivered or settled,
// with what their results call for run (device_remote_write_queue.go): for a
// test that checks the device, or the listeners, after a write made while the
// rpc is live. The writer notifies as it ends; the bound ends a broken run.
func testingDeviceRemoteWritesDelivered(t *testing.T, remote *DeviceRemote) {
	t.Helper()
	for {
		writing, notify := func() (bool, chan struct{}) {
			remote.stateLock.Lock()
			defer remote.stateLock.Unlock()
			if remote.writes.idleMonitor == nil {
				remote.writes.idleMonitor = connect.NewMonitor()
			}
			return remote.writes.writing, remote.writes.idleMonitor.NotifyChannel()
		}()
		if !writing {
			return
		}
		select {
		case <-notify:
		case <-time.After(deviceRemoteGetterTestBound):
			t.Fatal("the remote's queued writes were not delivered")
		}
	}
}
