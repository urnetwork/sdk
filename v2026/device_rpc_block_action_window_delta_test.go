package sdk

// The block action window deltas' rules (device_rpc_block_action_window.go):
// the device sends the whole window first on a reverse service, then only
// what entered and left; the whole window again for any other change, an
// action without an id, a remote that holds another window, or a new
// service; and nothing for no change. The remote applies a delta only to the
// window it names. Compatible both ways: a remote that does not ask for
// deltas is sent the whole window as before, and a device that sends none
// is taken as before.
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

// The app's end of the reverse service, recording each block action window
// method before the production DeviceRemoteRpc takes it. refuseNextDelta
// answers the next delta not applied without taking it, as a remote holding
// another window does.
type testingBlockActionWindowReverse struct {
	rpc *DeviceRemoteRpc

	stateLock       sync.Mutex
	methods         []string
	refuseNextDelta bool
}

func (self *testingBlockActionWindowReverse) record(method string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.methods = append(self.methods, method)
}

func (self *testingBlockActionWindowReverse) refuseTheNextDelta() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.refuseNextDelta = true
}

// The methods called since the last take.
func (self *testingBlockActionWindowReverse) takeMethods() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	methods := self.methods
	self.methods = nil
	return methods
}

func (self *testingBlockActionWindowReverse) BlockActionWindowChanged(event *DeviceRemoteBlockActionWindow, void RpcVoid) error {
	self.record("BlockActionWindowChanged")
	return self.rpc.BlockActionWindowChanged(event, void)
}

func (self *testingBlockActionWindowReverse) BlockActionWindowDeltaChanged(delta *DeviceRemoteBlockActionWindowDelta, applied *bool) error {
	refuse := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		refuse := self.refuseNextDelta
		self.refuseNextDelta = false
		return refuse
	}()
	if refuse {
		self.record("BlockActionWindowDeltaChanged refused")
		*applied = false
		return nil
	}
	self.record("BlockActionWindowDeltaChanged")
	return self.rpc.BlockActionWindowDeltaChanged(delta, applied)
}

// Waits until the remote's listeners heard every window the rpc took.
func (self *testingBlockActionWindowReverse) await(t *testing.T) {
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

// A remote with a block action window listener and no connection of its own.
func newTestingBlockActionWindowRemote(t *testing.T) (*DeviceRemote, *testingBlockActionWindowListener) {
	t.Helper()
	deviceRemote := testingConnectStateRemoteWithoutListeners(t)
	listener := &testingBlockActionWindowListener{}
	sub := deviceRemote.AddBlockActionWindowChangeListener(listener)
	t.Cleanup(sub.Close)
	return deviceRemote, listener
}

// A reverse service from the device to deviceRemote: the production
// DeviceRemoteRpc served on one end of a pipe, the device's client on the
// other.
func newTestingBlockActionWindowService(t *testing.T, deviceRemote *DeviceRemote) (*rpcClient, *testingBlockActionWindowReverse) {
	t.Helper()
	deviceRemoteRpc := newDeviceRemoteRpc(context.Background(), deviceRemote)
	t.Cleanup(deviceRemoteRpc.Close)
	reverse := &testingBlockActionWindowReverse{rpc: deviceRemoteRpc}
	server := newDeviceRpcServer("DeviceRemoteRpc", reverse, newDeviceRpcMethods(map[string]any{
		"BlockActionWindowChanged":      (*testingBlockActionWindowReverse).BlockActionWindowChanged,
		"BlockActionWindowDeltaChanged": (*testingBlockActionWindowReverse).BlockActionWindowDeltaChanged,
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
func newTestingBlockActionWindowLocalRpc(service *rpcClient) *DeviceLocalRpc {
	return &DeviceLocalRpc{
		ctx:                     context.Background(),
		service:                 service,
		blockActionWindowDeltas: true,
	}
}

// A block action as the device makes one: its own id, and a value in each
// list.
func testingBlockActionWindowAction(name string) *BlockAction {
	list := func(value string) *StringList {
		list := NewStringList()
		list.Add(value)
		return list
	}
	return &BlockAction{
		BlockActionId: NewId(),
		Time:          time.Now().UnixMilli(),
		Ips:           list("192.0.2.1"),
		Hosts:         list(name + ".example"),
		MatchedIps:    list("192.0.2.2"),
		MatchedHosts:  list("matched." + name + ".example"),
		Block:         true,
		PacketCount:   1,
		ByteCount:     100,
		Reason:        "test",
	}
}

func testingBlockActionWindowActions(count int) []*BlockAction {
	blockActions := []*BlockAction{}
	for i := range count {
		blockActions = append(blockActions, testingBlockActionWindowAction(fmt.Sprintf("a%d", i)))
	}
	return blockActions
}

func testingBlockActionWindowOf(blockActions ...*BlockAction) *BlockActionWindow {
	list := NewBlockActionList()
	list.addAll(blockActions...)
	return &BlockActionWindow{BlockActions: list}
}

// Sends window from local and checks that the remote called the methods
// named and that its listener heard window.
func testingBlockActionWindowSend(
	t *testing.T,
	local *DeviceLocalRpc,
	reverse *testingBlockActionWindowReverse,
	listener *testingBlockActionWindowListener,
	window *BlockActionWindow,
	wantMethods ...string,
) {
	t.Helper()
	local.sendBlockActionWindow(window)
	reverse.await(t)
	if methods := reverse.takeMethods(); !slices.Equal(methods, wantMethods) {
		t.Fatalf("the device called %v, want %v", methods, wantMethods)
	}
	if heard, _ := listener.heard(); !reflect.DeepEqual(heard, newBlockActionWindowRpc(window)) {
		t.Fatalf("the remote heard a window of %d actions, not the device's %d", len(heard.BlockActions), window.BlockActions.Len())
	}
}

// The whole window first, then only what changed: actions that entered, the
// oldest that left, and all of them leaving. A window the remote holds is not
// sent again.
func TestDeviceLocalRpcSendsBlockActionWindowDeltasAfterTheWholeWindow(t *testing.T) {
	deviceRemote, listener := newTestingBlockActionWindowRemote(t)
	service, reverse := newTestingBlockActionWindowService(t, deviceRemote)
	local := newTestingBlockActionWindowLocalRpc(service)
	actions := testingBlockActionWindowActions(8)

	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[:3]...),
		"BlockActionWindowChanged")
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[1:5]...),
		"BlockActionWindowDeltaChanged")
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[1:6]...),
		"BlockActionWindowDeltaChanged")
	_, heardCount := listener.heard()
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[1:6]...))
	if _, count := listener.heard(); count != heardCount {
		t.Fatalf("the remote heard %d windows for a window it holds", count-heardCount)
	}
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[4:8]...),
		"BlockActionWindowDeltaChanged")
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(),
		"BlockActionWindowDeltaChanged")
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[7]),
		"BlockActionWindowDeltaChanged")
}

// A window that changed other than at its ends, or that holds an action
// without an id, is sent whole. What enters at the newest end is sent as it
// is, whatever it is.
func TestDeviceLocalRpcSendsTheWholeBlockActionWindowForAnyOtherChange(t *testing.T) {
	deviceRemote, listener := newTestingBlockActionWindowRemote(t)
	service, reverse := newTestingBlockActionWindowService(t, deviceRemote)
	local := newTestingBlockActionWindowLocalRpc(service)
	actions := testingBlockActionWindowActions(6)
	withoutId := testingBlockActionWindowAction("without-id")
	withoutId.BlockActionId = nil

	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[:3]...),
		"BlockActionWindowChanged")
	// two swapped
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[0], actions[2], actions[1]),
		"BlockActionWindowChanged")
	// one taken from the middle
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[0], actions[1], actions[3]),
		"BlockActionWindowChanged")
	// the newest gone
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[0], actions[1]),
		"BlockActionWindowChanged")
	// an action without an id, sent whole until it leaves
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[0], actions[1], withoutId),
		"BlockActionWindowChanged")
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[1], withoutId, actions[4]),
		"BlockActionWindowChanged")
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[4]),
		"BlockActionWindowChanged")
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[4], actions[5]),
		"BlockActionWindowDeltaChanged")
	// the oldest gone and older actions entering after the rest
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[5], actions[0], actions[4]),
		"BlockActionWindowDeltaChanged")
}

// A remote that holds another window than the one a delta names takes
// nothing from it, and the device sends the whole window at once.
func TestDeviceLocalRpcSendsTheWholeBlockActionWindowWhenTheRemoteHoldsAnother(t *testing.T) {
	deviceRemote, listener := newTestingBlockActionWindowRemote(t)
	service, reverse := newTestingBlockActionWindowService(t, deviceRemote)
	local := newTestingBlockActionWindowLocalRpc(service)
	actions := testingBlockActionWindowActions(4)

	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[:2]...),
		"BlockActionWindowChanged")
	reverse.refuseTheNextDelta()
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[:3]...),
		"BlockActionWindowDeltaChanged refused", "BlockActionWindowChanged")
	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[1:4]...),
		"BlockActionWindowDeltaChanged")
}

// A new reverse service, as a new connection or a reverse sync makes, starts
// with the whole window: its remote holds none.
func TestDeviceLocalRpcSendsTheWholeBlockActionWindowOnANewService(t *testing.T) {
	deviceRemote, listener := newTestingBlockActionWindowRemote(t)
	service, reverse := newTestingBlockActionWindowService(t, deviceRemote)
	local := newTestingBlockActionWindowLocalRpc(service)
	actions := testingBlockActionWindowActions(4)

	testingBlockActionWindowSend(t, local, reverse, listener, testingBlockActionWindowOf(actions[:2]...),
		"BlockActionWindowChanged")
	nextService, nextReverse := newTestingBlockActionWindowService(t, deviceRemote)
	local.stateLock.Lock()
	local.service = nextService
	local.stateLock.Unlock()
	testingBlockActionWindowSend(t, local, nextReverse, listener, testingBlockActionWindowOf(actions[:3]...),
		"BlockActionWindowChanged")
	testingBlockActionWindowSend(t, local, nextReverse, listener, testingBlockActionWindowOf(actions[:4]...),
		"BlockActionWindowDeltaChanged")
	if methods := reverse.takeMethods(); len(methods) != 0 {
		t.Fatalf("the old service was called %v", methods)
	}
}

// A device that predates deltas sends the whole window numbered 0: the
// remote's listeners hear it as before, and the remote keeps nothing a delta
// could apply to.
func TestDeviceRemoteRpcTakesTheWholeBlockActionWindowFromADeviceWithoutDeltas(t *testing.T) {
	deviceRemote, listener := newTestingBlockActionWindowRemote(t)
	_, reverse := newTestingBlockActionWindowService(t, deviceRemote)
	actions := testingBlockActionWindowActions(3)
	window := testingBlockActionWindowOf(actions...)

	err := reverse.rpc.BlockActionWindowChanged(&DeviceRemoteBlockActionWindow{
		BlockActionWindow: newBlockActionWindowRpc(window),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	reverse.await(t)
	if heard, _ := listener.heard(); !reflect.DeepEqual(heard, newBlockActionWindowRpc(window)) {
		t.Fatal("the remote did not hear the whole window")
	}
	_, heardCount := listener.heard()
	applied := true
	err = reverse.rpc.BlockActionWindowDeltaChanged(&DeviceRemoteBlockActionWindowDelta{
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
func TestDeviceRemoteRpcAppliesABlockActionWindowDeltaOnlyToTheWindowItNames(t *testing.T) {
	deviceRemote, listener := newTestingBlockActionWindowRemote(t)
	_, reverse := newTestingBlockActionWindowService(t, deviceRemote)
	actions := testingBlockActionWindowActions(4)
	newRpcs := func(blockActions ...*BlockAction) []*BlockActionRpc {
		return newBlockActionWindowRpc(testingBlockActionWindowOf(blockActions...)).BlockActions
	}

	err := reverse.rpc.BlockActionWindowChanged(&DeviceRemoteBlockActionWindow{
		BlockActionWindow: newBlockActionWindowRpc(testingBlockActionWindowOf(actions[:2]...)),
		Sequence:          5,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	refused := []*DeviceRemoteBlockActionWindowDelta{
		{BaseSequence: 4, Sequence: 6, BlockActions: newRpcs(actions[2])},
		{BaseSequence: 5, Sequence: 6, DropCount: 3},
		{BaseSequence: 5, Sequence: 6, DropCount: -1},
		nil,
	}
	for _, delta := range refused {
		applied := true
		if err := reverse.rpc.BlockActionWindowDeltaChanged(delta, &applied); err != nil {
			t.Fatal(err)
		}
		if applied {
			t.Fatalf("the remote applied %+v to the window numbered 5", delta)
		}
	}
	applied := false
	err = reverse.rpc.BlockActionWindowDeltaChanged(&DeviceRemoteBlockActionWindowDelta{
		BaseSequence: 5,
		Sequence:     6,
		DropCount:    1,
		BlockActions: newRpcs(actions[2], actions[3]),
	}, &applied)
	if err != nil {
		t.Fatal(err)
	}
	reverse.await(t)
	if !applied {
		t.Fatal("the remote did not apply a delta to the window it holds")
	}
	if heard, _ := listener.heard(); !reflect.DeepEqual(heard, newBlockActionWindowRpc(testingBlockActionWindowOf(actions[1:4]...))) {
		t.Fatalf("the remote heard a window of %d actions, want 3", len(heard.BlockActions))
	}
	applied = true
	err = reverse.rpc.BlockActionWindowDeltaChanged(&DeviceRemoteBlockActionWindowDelta{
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
// serves only BlockActionWindowChanged and records the windows.
type testingBlockActionWindowOldReverse struct {
	stateLock sync.Mutex
	events    []*DeviceRemoteBlockActionWindow
}

func (self *testingBlockActionWindowOldReverse) BlockActionWindowChanged(event *DeviceRemoteBlockActionWindow, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.events = append(self.events, event)
	return nil
}

func (self *testingBlockActionWindowOldReverse) last() (*DeviceRemoteBlockActionWindow, int) {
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
func TestDeviceLocalRpcSendsTheWholeBlockActionWindowToARemoteWithoutDeltas(t *testing.T) {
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
	reverse := &testingBlockActionWindowOldReverse{}
	server := newDeviceRpcServer("DeviceRemoteRpc", reverse, newDeviceRpcMethods(map[string]any{
		"BlockActionWindowChanged": (*testingBlockActionWindowOldReverse).BlockActionWindowChanged,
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
	if err := client.Call("DeviceLocalRpc.AddBlockActionWindowChangeListener", connect.NewId(), &void); err != nil {
		t.Fatal(err)
	}

	for epoch := range 3 {
		_, countBefore := reverse.last()
		device.updateBlockActions([]*connect.BlockAction{{
			Time:        time.Now(),
			Hosts:       []string{fmt.Sprintf("e%d.example", epoch)},
			PacketCount: 1,
			ByteCount:   100,
		}})
		want := newBlockActionWindowRpc(device.GetBlockActions())
		var event *DeviceRemoteBlockActionWindow
		if !testing_waitFor(30*time.Second, func() bool {
			var count int
			event, count = reverse.last()
			return countBefore < count &&
				reflect.DeepEqual(newBlockActionWindowRpc(event.BlockActionWindow.toBlockActionWindow()), want)
		}) {
			t.Fatalf("epoch %d: the remote was not sent the whole window of %d actions", epoch, len(want.BlockActions))
		}
		if event.Sequence != 0 {
			t.Fatalf("epoch %d: the window was numbered %d for a remote without deltas", epoch, event.Sequence)
		}
	}
}
