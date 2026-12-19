package sdk

// The dns lookup window deltas' rules (device_rpc_dns_lookup_window.go): the
// device sends the whole window first on a reverse service, then only what
// entered and left; the whole window again for any other change, a lookup
// without an id, a remote that holds another window, or a new service; and
// nothing for no change. The remote applies a delta only to the window it
// names. Compatible both ways: a remote that does not ask for deltas is sent
// the whole window as before, and a device that sends none is taken as before.
//
// The device's sends run against the production DeviceRemoteRpc of a remote
// that holds no connection of its own, served on one end of a pipe, which
// records the methods called.

import (
	"context"
	"fmt"
	"net"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The app's end of the reverse service, recording each dns lookup window
// method before the production DeviceRemoteRpc takes it. refuseNextDelta
// answers the next delta not applied without taking it, as a remote holding
// another window does.
type testingDnsLookupWindowReverse struct {
	rpc *DeviceRemoteRpc

	stateLock       sync.Mutex
	methods         []string
	refuseNextDelta bool
}

func (self *testingDnsLookupWindowReverse) record(method string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.methods = append(self.methods, method)
}

func (self *testingDnsLookupWindowReverse) refuseTheNextDelta() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.refuseNextDelta = true
}

// The methods called since the last take.
func (self *testingDnsLookupWindowReverse) takeMethods() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	methods := self.methods
	self.methods = nil
	return methods
}

func (self *testingDnsLookupWindowReverse) DnsLookupWindowChanged(event *DeviceRemoteDnsLookupWindow, void RpcVoid) error {
	self.record("DnsLookupWindowChanged")
	return self.rpc.DnsLookupWindowChanged(event, void)
}

func (self *testingDnsLookupWindowReverse) DnsLookupWindowDeltaChanged(delta *DeviceRemoteDnsLookupWindowDelta, applied *bool) error {
	refuse := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		refuse := self.refuseNextDelta
		self.refuseNextDelta = false
		return refuse
	}()
	if refuse {
		self.record("DnsLookupWindowDeltaChanged refused")
		*applied = false
		return nil
	}
	self.record("DnsLookupWindowDeltaChanged")
	return self.rpc.DnsLookupWindowDeltaChanged(delta, applied)
}

// Waits until the remote's listeners heard every window the rpc took.
func (self *testingDnsLookupWindowReverse) await(t *testing.T) {
	t.Helper()
	handled := make(chan struct{})
	self.rpc.dispatch(func() {
		close(handled)
	})
	select {
	case <-handled:
	case <-time.After(15 * time.Second):
		t.Fatal("the remote did not handle the window")
	}
}

// A remote with a dns lookup window listener and no connection of its own.
func newTestingDnsLookupWindowRemote(t *testing.T) (*DeviceRemote, *testingDnsLookupWindowRpcListener) {
	t.Helper()
	deviceRemote := testingConnectStateRemoteWithoutListeners(t)
	listener := &testingDnsLookupWindowRpcListener{}
	sub := deviceRemote.AddDnsLookupWindowChangeListener(listener)
	t.Cleanup(sub.Close)
	return deviceRemote, listener
}

// A reverse service from the device to deviceRemote: the production
// DeviceRemoteRpc served on one end of a pipe, the device's client on the
// other.
func newTestingDnsLookupWindowService(t *testing.T, deviceRemote *DeviceRemote) (*rpcClient, *testingDnsLookupWindowReverse) {
	t.Helper()
	deviceRemoteRpc := newDeviceRemoteRpc(context.Background(), deviceRemote)
	t.Cleanup(deviceRemoteRpc.Close)
	reverse := &testingDnsLookupWindowReverse{rpc: deviceRemoteRpc}
	server := newDeviceRpcServer("DeviceRemoteRpc", reverse, newDeviceRpcMethods(map[string]any{
		"DnsLookupWindowChanged":      (*testingDnsLookupWindowReverse).DnsLookupWindowChanged,
		"DnsLookupWindowDeltaChanged": (*testingDnsLookupWindowReverse).DnsLookupWindowDeltaChanged,
	}))
	deviceConn, appConn := net.Pipe()
	go server.ServeConn(appConn)
	t.Cleanup(func() {
		deviceConn.Close()
		appConn.Close()
	})
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	service := &rpcClientWithTimeout{
		ctx:         context.Background(),
		log:         settings.logger(),
		timeout:     settings.RpcCallTimeout,
		closeClient: deviceConn.Close,
		client:      newDeviceRpcClient(deviceConn),
	}
	return service, reverse
}

// The device's end: a DeviceLocalRpc of a remote that took deltas, on service.
func newTestingDnsLookupWindowLocalRpc(service *rpcClient) *DeviceLocalRpc {
	return &DeviceLocalRpc{
		ctx:                   context.Background(),
		service:               service,
		dnsLookupWindowDeltas: true,
	}
}

// A lookup as the device makes one: its own id and an answer.
func testingDnsLookupWindowLookup(name string) *DnsLookup {
	addrs := NewStringList()
	addrs.Add("203.0.113.1")
	return &DnsLookup{
		DnsLookupId:   NewId(),
		Time:          time.Now().UnixMilli(),
		Name:          name + ".example",
		Type:          "A",
		Result:        DnsLookupResultAnswered,
		Rcode:         "NOERROR",
		Addrs:         addrs,
		AnswerCount:   1,
		Source:        DnsLookupSourceResolver,
		LatencyMillis: 12,
	}
}

func testingDnsLookupWindowLookups(count int) []*DnsLookup {
	dnsLookups := []*DnsLookup{}
	for i := range count {
		dnsLookups = append(dnsLookups, testingDnsLookupWindowLookup(fmt.Sprintf("l%d", i)))
	}
	return dnsLookups
}

func testingDnsLookupWindowOf(dnsLookups ...*DnsLookup) *DnsLookupWindow {
	list := NewDnsLookupList()
	list.addAll(dnsLookups...)
	return &DnsLookupWindow{DnsLookups: list}
}

// Sends window from local and checks that the remote called the methods
// named and that its listener heard window.
func testingDnsLookupWindowSend(
	t *testing.T,
	local *DeviceLocalRpc,
	reverse *testingDnsLookupWindowReverse,
	listener *testingDnsLookupWindowRpcListener,
	window *DnsLookupWindow,
	wantMethods ...string,
) {
	t.Helper()
	local.sendDnsLookupWindow(window)
	reverse.await(t)
	if methods := reverse.takeMethods(); !slices.Equal(methods, wantMethods) {
		t.Fatalf("the device called %v, want %v", methods, wantMethods)
	}
	if heard, _ := listener.heard(); !reflect.DeepEqual(heard, newDnsLookupWindowRpc(window)) {
		t.Fatalf("the remote heard a window of %d lookups, not the device's %d", len(heard.DnsLookups), window.DnsLookups.Len())
	}
}

// The whole window first, then only what changed: lookups that entered, the
// oldest that left, and all of them leaving. A window the remote holds is not
// sent again.
func TestDeviceLocalRpcSendsDnsLookupWindowDeltasAfterTheWholeWindow(t *testing.T) {
	deviceRemote, listener := newTestingDnsLookupWindowRemote(t)
	service, reverse := newTestingDnsLookupWindowService(t, deviceRemote)
	local := newTestingDnsLookupWindowLocalRpc(service)
	lookups := testingDnsLookupWindowLookups(8)

	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[:3]...),
		"DnsLookupWindowChanged")
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[1:5]...),
		"DnsLookupWindowDeltaChanged")
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[1:6]...),
		"DnsLookupWindowDeltaChanged")
	_, heardCount := listener.heard()
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[1:6]...))
	if _, count := listener.heard(); count != heardCount {
		t.Fatalf("the remote heard %d windows for a window it holds", count-heardCount)
	}
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[4:8]...),
		"DnsLookupWindowDeltaChanged")
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(),
		"DnsLookupWindowDeltaChanged")
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[7]),
		"DnsLookupWindowDeltaChanged")
}

// A window that changed other than at its ends, as when a lookup handed over
// late ages out behind a newer one, or that holds a lookup without an id, is
// sent whole. What enters at the newest end is sent as it is, whatever it is.
func TestDeviceLocalRpcSendsTheWholeDnsLookupWindowForAnyOtherChange(t *testing.T) {
	deviceRemote, listener := newTestingDnsLookupWindowRemote(t)
	service, reverse := newTestingDnsLookupWindowService(t, deviceRemote)
	local := newTestingDnsLookupWindowLocalRpc(service)
	lookups := testingDnsLookupWindowLookups(6)
	withoutId := testingDnsLookupWindowLookup("without-id")
	withoutId.DnsLookupId = nil

	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[:3]...),
		"DnsLookupWindowChanged")
	// two swapped
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[0], lookups[2], lookups[1]),
		"DnsLookupWindowChanged")
	// one aged out of the middle
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[0], lookups[1], lookups[3]),
		"DnsLookupWindowChanged")
	// the newest gone
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[0], lookups[1]),
		"DnsLookupWindowChanged")
	// a lookup without an id, sent whole until it leaves
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[0], lookups[1], withoutId),
		"DnsLookupWindowChanged")
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[1], withoutId, lookups[4]),
		"DnsLookupWindowChanged")
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[4]),
		"DnsLookupWindowChanged")
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[4], lookups[5]),
		"DnsLookupWindowDeltaChanged")
	// the oldest gone and older lookups entering after the rest
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[5], lookups[0], lookups[4]),
		"DnsLookupWindowDeltaChanged")
}

// A remote that holds another window than the one a delta names takes
// nothing from it, and the device sends the whole window at once.
func TestDeviceLocalRpcSendsTheWholeDnsLookupWindowWhenTheRemoteHoldsAnother(t *testing.T) {
	deviceRemote, listener := newTestingDnsLookupWindowRemote(t)
	service, reverse := newTestingDnsLookupWindowService(t, deviceRemote)
	local := newTestingDnsLookupWindowLocalRpc(service)
	lookups := testingDnsLookupWindowLookups(4)

	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[:2]...),
		"DnsLookupWindowChanged")
	reverse.refuseTheNextDelta()
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[:3]...),
		"DnsLookupWindowDeltaChanged refused", "DnsLookupWindowChanged")
	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[1:4]...),
		"DnsLookupWindowDeltaChanged")
}

// A new reverse service, as a new connection or a reverse sync makes, starts
// with the whole window: its remote holds none.
func TestDeviceLocalRpcSendsTheWholeDnsLookupWindowOnANewService(t *testing.T) {
	deviceRemote, listener := newTestingDnsLookupWindowRemote(t)
	service, reverse := newTestingDnsLookupWindowService(t, deviceRemote)
	local := newTestingDnsLookupWindowLocalRpc(service)
	lookups := testingDnsLookupWindowLookups(4)

	testingDnsLookupWindowSend(t, local, reverse, listener, testingDnsLookupWindowOf(lookups[:2]...),
		"DnsLookupWindowChanged")
	nextService, nextReverse := newTestingDnsLookupWindowService(t, deviceRemote)
	local.stateLock.Lock()
	local.service = nextService
	local.stateLock.Unlock()
	testingDnsLookupWindowSend(t, local, nextReverse, listener, testingDnsLookupWindowOf(lookups[:3]...),
		"DnsLookupWindowChanged")
	testingDnsLookupWindowSend(t, local, nextReverse, listener, testingDnsLookupWindowOf(lookups[:4]...),
		"DnsLookupWindowDeltaChanged")
	if methods := reverse.takeMethods(); len(methods) != 0 {
		t.Fatalf("the old service was called %v", methods)
	}
}

// A device that predates deltas sends the whole window numbered 0: the
// remote's listeners hear it as before, and the remote keeps nothing a delta
// could apply to.
func TestDeviceRemoteRpcTakesTheWholeDnsLookupWindowFromADeviceWithoutDeltas(t *testing.T) {
	deviceRemote, listener := newTestingDnsLookupWindowRemote(t)
	_, reverse := newTestingDnsLookupWindowService(t, deviceRemote)
	window := testingDnsLookupWindowOf(testingDnsLookupWindowLookups(3)...)

	err := reverse.rpc.DnsLookupWindowChanged(&DeviceRemoteDnsLookupWindow{
		DnsLookupWindow: newDnsLookupWindowRpc(window),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	reverse.await(t)
	if heard, _ := listener.heard(); !reflect.DeepEqual(heard, newDnsLookupWindowRpc(window)) {
		t.Fatal("the remote did not hear the whole window")
	}
	_, heardCount := listener.heard()
	applied := true
	err = reverse.rpc.DnsLookupWindowDeltaChanged(&DeviceRemoteDnsLookupWindowDelta{
		BaseSequence: 0,
		Sequence:     1,
		DropCount:    1,
	}, &applied)
	if err != nil {
		t.Fatal(err)
	}
	reverse.await(t)
	if applied {
		t.Fatal("the remote applied a delta to a window numbered 0")
	}
	if _, count := listener.heard(); count != heardCount {
		t.Fatal("the remote's listeners heard a delta it did not apply")
	}
}

// The remote applies a delta only to the window it names, and to no window
// it could not have come from.
func TestDeviceRemoteRpcAppliesADnsLookupWindowDeltaOnlyToTheWindowItNames(t *testing.T) {
	deviceRemote, listener := newTestingDnsLookupWindowRemote(t)
	_, reverse := newTestingDnsLookupWindowService(t, deviceRemote)
	lookups := testingDnsLookupWindowLookups(4)
	newRpcs := func(dnsLookups ...*DnsLookup) []*DnsLookupRpc {
		return newDnsLookupWindowRpc(testingDnsLookupWindowOf(dnsLookups...)).DnsLookups
	}

	err := reverse.rpc.DnsLookupWindowChanged(&DeviceRemoteDnsLookupWindow{
		DnsLookupWindow: newDnsLookupWindowRpc(testingDnsLookupWindowOf(lookups[:2]...)),
		Sequence:        5,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	refused := []*DeviceRemoteDnsLookupWindowDelta{
		{BaseSequence: 4, Sequence: 6, DnsLookups: newRpcs(lookups[2])},
		{BaseSequence: 5, Sequence: 6, DropCount: 3},
		{BaseSequence: 5, Sequence: 6, DropCount: -1},
		nil,
	}
	for _, delta := range refused {
		applied := true
		if err := reverse.rpc.DnsLookupWindowDeltaChanged(delta, &applied); err != nil {
			t.Fatal(err)
		}
		if applied {
			t.Fatalf("the remote applied %+v to the window numbered 5", delta)
		}
	}
	applied := false
	err = reverse.rpc.DnsLookupWindowDeltaChanged(&DeviceRemoteDnsLookupWindowDelta{
		BaseSequence: 5,
		Sequence:     6,
		DropCount:    1,
		DnsLookups:   newRpcs(lookups[2], lookups[3]),
	}, &applied)
	if err != nil {
		t.Fatal(err)
	}
	reverse.await(t)
	if !applied {
		t.Fatal("the remote did not apply a delta to the window it holds")
	}
	if heard, _ := listener.heard(); !reflect.DeepEqual(heard, newDnsLookupWindowRpc(testingDnsLookupWindowOf(lookups[1:4]...))) {
		t.Fatalf("the remote heard a window of %d lookups, want 3", len(heard.DnsLookups))
	}
	applied = true
	err = reverse.rpc.DnsLookupWindowDeltaChanged(&DeviceRemoteDnsLookupWindowDelta{
		BaseSequence: 5,
		Sequence:     7,
		DropCount:    1,
	}, &applied)
	if err != nil {
		t.Fatal(err)
	}
	if applied {
		t.Fatal("the remote applied a second delta to the window numbered 5")
	}
}

// The app's end of a reverse service for a remote that predates deltas: it
// serves only DnsLookupWindowChanged and records the windows.
type testingDnsLookupWindowOldReverse struct {
	stateLock sync.Mutex
	events    []*DeviceRemoteDnsLookupWindow
}

func (self *testingDnsLookupWindowOldReverse) DnsLookupWindowChanged(event *DeviceRemoteDnsLookupWindow, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.events = append(self.events, event)
	return nil
}

func (self *testingDnsLookupWindowOldReverse) last() (*DeviceRemoteDnsLookupWindow, int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.events) == 0 {
		return nil, 0
	}
	return self.events[len(self.events)-1], len(self.events)
}

// A remote that does not ask for deltas, as an app that predates them, is
// sent the whole window at every epoch, numbered 0, and never a delta, which
// it could not serve.
func TestDeviceLocalRpcSendsTheWholeDnsLookupWindowToARemoteWithoutDeltas(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings := testDeviceLocalSettingsRpc()
	settings.EnableRpc = false
	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	keyMaterial, err := GenerateDeviceRpcKeyMaterial()
	if err != nil {
		t.Fatal(err)
	}
	hostPort := testing_freeHostPort()
	if err := device.SetRpcServer(keyMaterial.GetServerPem(), keyMaterial.GetClientCertPem(), hostPort); err != nil {
		t.Fatal(err)
	}
	rpcSettings := defaultDeviceRpcSettings()
	rpcSettings.DisableLogging = true
	dialer := NewWebsocketDeviceRpcDialer(
		requireRemoteAddress(hostPort), keyMaterial.GetClientPem(), keyMaterial.GetServerCertPem(), rpcSettings,
	)
	// the listener starts behind SetRpcServer
	var forward net.Conn
	var reverseConn net.Conn
	if !testing_waitFor(30*time.Second, func() bool {
		forward, reverseConn, err = dialer.Dial(ctx)
		return err == nil
	}) {
		t.Fatal(err)
	}
	defer forward.Close()
	defer reverseConn.Close()
	client := newDeviceRpcClient(forward)
	defer client.Close()
	reverse := &testingDnsLookupWindowOldReverse{}
	server := newDeviceRpcServer("DeviceRemoteRpc", reverse, newDeviceRpcMethods(map[string]any{
		"DnsLookupWindowChanged": (*testingDnsLookupWindowOldReverse).DnsLookupWindowChanged,
	}))
	go server.ServeConn(reverseConn)

	var syncResponse *DeviceRemoteSyncResponse
	if err := client.Call("DeviceLocalRpc.Sync", &DeviceRemoteSyncRequest{RpcVersion: DeviceRpcVersion}, &syncResponse); err != nil {
		t.Fatal(err)
	}
	if syncResponse.Error != "" {
		t.Fatal(syncResponse.Error)
	}
	var void RpcVoid
	if err := client.Call("DeviceLocalRpc.SyncReverse", RpcNoArg(0), &void); err != nil {
		t.Fatal(err)
	}
	if err := client.Call("DeviceLocalRpc.AddDnsLookupWindowChangeListener", connect.NewId(), &void); err != nil {
		t.Fatal(err)
	}

	for epoch := range 3 {
		_, countBefore := reverse.last()
		device.updateDnsLookups([]*connect.DnsLookup{{
			Time:     time.Now(),
			Name:     fmt.Sprintf("e%d.example", epoch),
			Answered: true,
			Source:   connect.DnsLookupSourceResolver,
		}})
		want := newDnsLookupWindowRpc(device.GetDnsLookups())
		var event *DeviceRemoteDnsLookupWindow
		if !testing_waitFor(30*time.Second, func() bool {
			var count int
			event, count = reverse.last()
			return countBefore < count &&
				reflect.DeepEqual(newDnsLookupWindowRpc(event.DnsLookupWindow.toDnsLookupWindow()), want)
		}) {
			t.Fatalf("epoch %d: the remote was not sent the whole window of %d lookups", epoch, len(want.DnsLookups))
		}
		if event.Sequence != 0 {
			t.Fatalf("epoch %d: the window was numbered %d for a remote without deltas", epoch, event.Sequence)
		}
	}
}
