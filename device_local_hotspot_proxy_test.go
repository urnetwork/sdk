// The hotspot proxy through the device api (hotspot_proxy.go): a device
// reaches the proxy its process attached, and a remote reaches it across the
// device rpc, with the choice queued while the device process is away. The
// proxy here is a fake that records what reaches it; sdk/hotspot tests the
// proxy itself and its attach to a real device.
package sdk

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Stands in for the hotspot package's proxy: it answers the status and the
// devices it is given and records the calls that reach it.
type testingHotspotProxy struct {
	stateLock             sync.Mutex
	status                *HotspotProxyStatus
	devices               *HotspotProxyDevices
	enabledCalls          []bool
	regenerateCount       int
	closed                bool
	statusChangeListeners *connect.CallbackList[HotspotProxyStatusChangeListener]
	// told each SetEnabled, for a wait across the rpc
	enabledCalled chan bool

	devicesChangeListeners *connect.CallbackList[HotspotProxyDevicesChangeListener]
	deviceEventListeners   *connect.CallbackList[HotspotProxyDeviceEventListener]
	// each device action as "disconnect <id>", "allow <id>", "label <id> <label>"
	// or "notify <bool>", told as it reaches the proxy
	deviceCalls chan string
	// while not nil, a disconnect waits here: an action the device holds
	disconnectGate chan struct{}
}

func newTestingHotspotProxy(status *HotspotProxyStatus) *testingHotspotProxy {
	return &testingHotspotProxy{
		status:                 status,
		devices:                newEmptyHotspotProxyDevices(),
		statusChangeListeners:  connect.NewCallbackList[HotspotProxyStatusChangeListener](),
		enabledCalled:          make(chan bool, 16),
		devicesChangeListeners: connect.NewCallbackList[HotspotProxyDevicesChangeListener](),
		deviceEventListeners:   connect.NewCallbackList[HotspotProxyDeviceEventListener](),
		deviceCalls:            make(chan string, 64),
	}
}

func (self *testingHotspotProxy) GetDevices() *HotspotProxyDevices {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return copyHotspotProxyDevices(self.devices)
}

func (self *testingHotspotProxy) AddDevicesChangeListener(listener HotspotProxyDevicesChangeListener) Sub {
	callbackId := self.devicesChangeListeners.Add(listener)
	return newSub(func() {
		self.devicesChangeListeners.Remove(callbackId)
	})
}

func (self *testingHotspotProxy) AddDeviceEventListener(listener HotspotProxyDeviceEventListener) Sub {
	callbackId := self.deviceEventListeners.Add(listener)
	return newSub(func() {
		self.deviceEventListeners.Remove(callbackId)
	})
}

func (self *testingHotspotProxy) DisconnectDevice(deviceId string) {
	gate := func() chan struct{} {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.disconnectGate
	}()
	if gate != nil {
		<-gate
	}
	self.deviceCalls <- "disconnect " + deviceId
}

func (self *testingHotspotProxy) AllowDevice(deviceId string) {
	self.deviceCalls <- "allow " + deviceId
}

func (self *testingHotspotProxy) SetDeviceLabel(deviceId string, label string) {
	self.deviceCalls <- "label " + deviceId + " " + label
}

func (self *testingHotspotProxy) SetNotifyOnJoin(notifyOnJoin bool) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.devices.NotifyOnJoin = notifyOnJoin
	}()
	if notifyOnJoin {
		self.deviceCalls <- "notify true"
	} else {
		self.deviceCalls <- "notify false"
	}
	self.devicesChanged()
}

// Changes the devices as the real proxy does, and tells.
func (self *testingHotspotProxy) setDevices(update func(devices *HotspotProxyDevices)) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		update(self.devices)
	}()
	self.devicesChanged()
}

func (self *testingHotspotProxy) devicesChanged() {
	for _, listener := range self.devicesChangeListeners.Get() {
		listener.HotspotProxyDevicesChanged(self.GetDevices())
	}
}

// Tells an event as the real proxy does.
func (self *testingHotspotProxy) event(event *HotspotProxyDeviceEvent) {
	for _, listener := range self.deviceEventListeners.Get() {
		listener.HotspotProxyDeviceEvent(copyHotspotProxyDeviceEvent(event))
	}
}

func (self *testingHotspotProxy) SetEnabled(enabled bool) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.enabledCalls = append(self.enabledCalls, enabled)
		self.status.Enabled = enabled
	}()
	self.enabledCalled <- enabled
	self.changed()
}

func (self *testingHotspotProxy) RegenerateCredentials() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.regenerateCount += 1
		self.status.Password = "regenerated-password"
	}()
	self.changed()
}

func (self *testingHotspotProxy) GetStatus() *HotspotProxyStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return copyHotspotProxyStatus(self.status)
}

func (self *testingHotspotProxy) AddStatusChangeListener(listener HotspotProxyStatusChangeListener) Sub {
	callbackId := self.statusChangeListeners.Add(listener)
	return newSub(func() {
		self.statusChangeListeners.Remove(callbackId)
	})
}

func (self *testingHotspotProxy) Close() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closed = true
}

// Changes the status as the real proxy does on a hotspot change, and tells.
func (self *testingHotspotProxy) setStatus(update func(status *HotspotProxyStatus)) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		update(self.status)
	}()
	self.changed()
}

func (self *testingHotspotProxy) changed() {
	for _, listener := range self.statusChangeListeners.Get() {
		listener.HotspotProxyStatusChanged()
	}
}

func (self *testingHotspotProxy) isClosed() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.closed
}

// A status listening on one synthetic hotspot address.
func testingListeningHotspotProxyStatus() *HotspotProxyStatus {
	endpoints := NewHotspotProxyEndpointList()
	endpoints.Add(&HotspotProxyEndpoint{
		InterfaceName: "bridge100",
		Host:          "192.168.2.1",
		HttpPort:      8080,
		SocksPort:     1080,
		HttpProxyUrl:  "http://ur-test:test-password@192.168.2.1:8080",
		SocksProxyUrl: "socks5h://ur-test:test-password@192.168.2.1:1080",
	})
	return &HotspotProxyStatus{
		Available: true,
		Enabled:   true,
		Listening: true,
		Username:  "ur-test",
		Password:  "test-password",
		Endpoints: endpoints,
	}
}

// Counts the status changes a device tells.
type testingHotspotProxyStatusEvents struct {
	changes chan struct{}
}

func newTestingHotspotProxyStatusEvents() *testingHotspotProxyStatusEvents {
	return &testingHotspotProxyStatusEvents{
		changes: make(chan struct{}, 64),
	}
}

func (self *testingHotspotProxyStatusEvents) HotspotProxyStatusChanged() {
	select {
	case self.changes <- struct{}{}:
	default:
	}
}

// Waits for a told change after which read matches, the wait only a liveness
// bound.
func waitForHotspotProxyStatus(
	t *testing.T,
	events *testingHotspotProxyStatusEvents,
	read func() *HotspotProxyStatus,
	match func(status *HotspotProxyStatus) bool,
) *HotspotProxyStatus {
	t.Helper()
	timeout := time.After(testingScaled(10 * time.Second))
	for {
		if status := read(); match(status) {
			return status
		}
		select {
		case <-events.changes:
		case <-timeout:
			t.Fatalf("the status never matched: %+v", read())
			return nil
		}
	}
}

func hotspotProxyEndpointsEqual(a *HotspotProxyEndpointList, b *HotspotProxyEndpointList) bool {
	if a.Len() != b.Len() {
		return false
	}
	for i := range a.Len() {
		if *a.Get(i) != *b.Get(i) {
			return false
		}
	}
	return true
}

func newHotspotProxyTestDevice(t *testing.T, settings *DeviceLocalSettings) *DeviceLocal {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(device.Close)
	return device
}

// A device whose process attached no proxy answers unavailable and drops the
// setters rather than failing.
func TestDeviceLocalHotspotProxyUnavailableWithoutAProxy(t *testing.T) {
	settings := DefaultDeviceLocalSettings()
	settings.Verbose = false
	device := newHotspotProxyTestDevice(t, settings)

	status := device.GetHotspotProxyStatus()
	if status.Available || status.Enabled || status.Listening || status.Endpoints == nil || status.Endpoints.Len() != 0 {
		t.Fatalf("status without a proxy = %+v", status)
	}
	device.SetHotspotProxyEnabled(true)
	device.RegenerateHotspotProxyCredentials()
	if status := device.GetHotspotProxyStatus(); status.Available || status.Enabled {
		t.Fatalf("a device without a proxy took the choice: %+v", status)
	}
}

// The device reaches the attached proxy, its listeners hear the proxy's
// changes and the attach and detach, and a proxy attached later replaces and
// closes the one before.
func TestDeviceLocalHotspotProxyReachesTheAttachedProxy(t *testing.T) {
	settings := DefaultDeviceLocalSettings()
	settings.Verbose = false
	device := newHotspotProxyTestDevice(t, settings)
	events := newTestingHotspotProxyStatusEvents()
	sub := device.AddHotspotProxyStatusChangeListener(events)
	defer sub.Close()

	hotspotProxy := newTestingHotspotProxy(&HotspotProxyStatus{Endpoints: NewHotspotProxyEndpointList()})
	device.SetHotspotProxy(hotspotProxy)
	status := waitForHotspotProxyStatus(t, events, device.GetHotspotProxyStatus, func(status *HotspotProxyStatus) bool {
		return status.Available
	})
	if status.Enabled || status.Listening {
		t.Fatalf("attached status = %+v", status)
	}

	device.SetHotspotProxyEnabled(true)
	device.RegenerateHotspotProxyCredentials()
	func() {
		hotspotProxy.stateLock.Lock()
		defer hotspotProxy.stateLock.Unlock()
		if len(hotspotProxy.enabledCalls) != 1 || !hotspotProxy.enabledCalls[0] || hotspotProxy.regenerateCount != 1 {
			t.Fatalf("calls reaching the proxy: enabled %v, regenerated %d", hotspotProxy.enabledCalls, hotspotProxy.regenerateCount)
		}
	}()

	listening := testingListeningHotspotProxyStatus()
	hotspotProxy.setStatus(func(status *HotspotProxyStatus) {
		*status = *copyHotspotProxyStatus(listening)
	})
	status = waitForHotspotProxyStatus(t, events, device.GetHotspotProxyStatus, func(status *HotspotProxyStatus) bool {
		return status.Listening
	})
	if !status.Available || status.Username != "ur-test" || !hotspotProxyEndpointsEqual(status.Endpoints, listening.Endpoints) {
		t.Fatalf("listening status = %+v", status)
	}
	// a copy: changing it changes nothing the device answers
	status.Endpoints.Get(0).Host = "192.0.2.1"
	if device.GetHotspotProxyStatus().Endpoints.Get(0).Host != "192.168.2.1" {
		t.Fatal("the status shares its endpoints with the proxy")
	}

	// a detach of another proxy changes nothing
	device.RemoveHotspotProxy(newTestingHotspotProxy(&HotspotProxyStatus{}))
	if !device.GetHotspotProxyStatus().Available {
		t.Fatal("a detach of another proxy detached this one")
	}

	replacement := newTestingHotspotProxy(&HotspotProxyStatus{Endpoints: NewHotspotProxyEndpointList()})
	device.SetHotspotProxy(replacement)
	if !hotspotProxy.isClosed() {
		t.Fatal("the replaced proxy is still open")
	}
	status = waitForHotspotProxyStatus(t, events, device.GetHotspotProxyStatus, func(status *HotspotProxyStatus) bool {
		return status.Available && !status.Listening
	})
	// the replaced proxy's changes no longer reach the device
	hotspotProxy.SetEnabled(false)
	if status := device.GetHotspotProxyStatus(); status.Listening || status.Enabled {
		t.Fatalf("the replaced proxy reached the device: %+v", status)
	}

	device.RemoveHotspotProxy(replacement)
	waitForHotspotProxyStatus(t, events, device.GetHotspotProxyStatus, func(status *HotspotProxyStatus) bool {
		return !status.Available
	})
}

func newHotspotProxyTestRemote(t *testing.T) (*DeviceLocal, *DeviceRemote) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	rpcSettings := defaultDeviceRpcSettings()
	deviceLocal, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", instanceId, testDeviceLocalSettingsRpc(), clientId)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceLocal.Close)
	deviceRemote, err := newDeviceRemoteWithOverrides(networkSpace, byJwt, instanceId, rpcSettings, clientId, testing_deviceRpcDialer(rpcSettings))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceRemote.Close)
	return deviceLocal, deviceRemote
}

// The app's remote reaches the proxy in the device process: the status with
// its endpoints and credentials crosses the rpc, the choice and new
// credentials reach the proxy, and the proxy's changes are pushed.
func TestDeviceRemoteHotspotProxyThroughTheDeviceRpc(t *testing.T) {
	deviceLocal, deviceRemote := newHotspotProxyTestRemote(t)
	hotspotProxy := newTestingHotspotProxy(&HotspotProxyStatus{Endpoints: NewHotspotProxyEndpointList()})
	deviceLocal.SetHotspotProxy(hotspotProxy)

	deviceRemote.Sync()
	if !deviceRemote.waitForSync(10 * time.Second) {
		t.Fatal("device remote did not complete its initial sync")
	}
	events := newTestingHotspotProxyStatusEvents()
	sub := deviceRemote.AddHotspotProxyStatusChangeListener(events)
	defer sub.Close()

	if status := deviceRemote.GetHotspotProxyStatus(); !status.Available || status.Enabled || status.ErrorId != "" {
		t.Fatalf("remote status before the choice = %+v", status)
	}

	deviceRemote.SetHotspotProxyEnabled(true)
	select {
	case enabled := <-hotspotProxy.enabledCalled:
		if !enabled {
			t.Fatal("the remote turned the proxy off")
		}
	case <-time.After(testingScaled(10 * time.Second)):
		t.Fatal("the choice never reached the proxy")
	}
	// a choice still being delivered is answered as not running
	// (hotspotProxyStatusWithLock), and a read can learn the listening status
	// before the delivery ends
	testingDeviceRemoteWritesDelivered(t, deviceRemote)

	listening := testingListeningHotspotProxyStatus()
	hotspotProxy.setStatus(func(status *HotspotProxyStatus) {
		*status = *copyHotspotProxyStatus(listening)
	})
	pushed := waitForHotspotProxyStatus(t, events, func() *HotspotProxyStatus {
		// the cache the push fills, without a read through
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		return copyHotspotProxyStatus(deviceRemote.lastHotspotProxyStatus)
	}, func(status *HotspotProxyStatus) bool {
		return status.Listening
	})
	if !hotspotProxyEndpointsEqual(pushed.Endpoints, listening.Endpoints) || pushed.Password != "test-password" {
		t.Fatalf("pushed status = %+v", pushed)
	}
	read := deviceRemote.GetHotspotProxyStatus()
	if !read.Available || !read.Listening || !hotspotProxyEndpointsEqual(read.Endpoints, listening.Endpoints) {
		t.Fatalf("remote status read = %+v", read)
	}

	deviceRemote.RegenerateHotspotProxyCredentials()
	waitForHotspotProxyStatus(t, events, deviceRemote.GetHotspotProxyStatus, func(status *HotspotProxyStatus) bool {
		return status.Password == "regenerated-password"
	})
}

// A proxy that listens before SetEnabled returns, as the real one does
// (hotspot.HotspotProxy.SetEnabled).
type testingPromptHotspotProxy struct {
	*testingHotspotProxy
}

func (self *testingPromptHotspotProxy) SetEnabled(enabled bool) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.status = testingListeningHotspotProxyStatus()
	}()
	self.changed()
}

// Makes the choice, and holds its delivery where a read can overtake it: the
// device has answered the write, and the remote has not settled it. `delivered`
// closes there, and the delivery ends once `release` closes.
func testingHoldHotspotProxyChoice(t *testing.T, deviceRemote *DeviceRemote, enabled bool, delivered chan struct{}, release chan struct{}) {
	t.Helper()
	// the writer takes the write with commandLock
	deviceRemote.commandLock.Lock()
	defer deviceRemote.commandLock.Unlock()
	deviceRemote.SetHotspotProxyEnabled(enabled)
	deviceRemote.stateLock.Lock()
	defer deviceRemote.stateLock.Unlock()
	for _, write := range deviceRemote.writes.queue {
		if write.key == "HotspotProxyEnabled" {
			call := write.call
			write.call = func(rpcService *rpcClient, rpcCleanup func()) error {
				err := call(rpcService, rpcCleanup)
				close(delivered)
				<-release
				return err
			}
			return
		}
	}
	t.Fatal("the choice was not queued")
}

// Reads the status in each call, as an app's screen does, and keeps what it
// read.
type testingHotspotProxyStatusReader struct {
	read     func() *HotspotProxyStatus
	statuses chan *HotspotProxyStatus
}

func (self *testingHotspotProxyStatusReader) HotspotProxyStatusChanged() {
	self.statuses <- self.read()
}

// While a choice is being delivered the remote answers it as not running, also
// when a read has learned the listening status meanwhile. The device answers one
// call at a time, so that read is answered after the write, and its answer can
// be recorded before the write's settles. A listener that reads then is told
// again once the choice is delivered: the device's report of the status waits
// for the delivery (hotspotProxyStatusChanged takes commandLock), so no screen
// keeps the answer from before it.
func TestDeviceRemoteHotspotProxyTellsTheStatusLearnedBeforeTheChoiceSettles(t *testing.T) {
	deviceLocal, deviceRemote := newHotspotProxyTestRemote(t)
	// a read that the choice overtakes ends and is made again, rather than wait
	// for the reports, which wait for the held choice
	func() {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		deviceRemote.settings.GetterReadOvertakenRetryCount = 0
	}()
	hotspotProxy := &testingPromptHotspotProxy{
		testingHotspotProxy: newTestingHotspotProxy(&HotspotProxyStatus{Endpoints: NewHotspotProxyEndpointList()}),
	}
	deviceLocal.SetHotspotProxy(hotspotProxy)
	deviceRemote.Sync()
	if !deviceRemote.waitForSync(10 * time.Second) {
		t.Fatal("device remote did not complete its initial sync")
	}
	reader := &testingHotspotProxyStatusReader{
		read:     deviceRemote.GetHotspotProxyStatus,
		statuses: make(chan *HotspotProxyStatus, 64),
	}
	sub := deviceRemote.AddHotspotProxyStatusChangeListener(reader)
	defer sub.Close()
	delivered := make(chan struct{})
	released := make(chan struct{})
	release := sync.OnceFunc(func() {
		close(released)
	})
	// before the listener's removal, which waits for the choice's delivery
	defer release()

	testingHoldHotspotProxyChoice(t, deviceRemote, true, delivered, released)
	select {
	case <-delivered:
	case <-time.After(10 * time.Second):
		t.Fatal("the device never answered the choice")
	}
	answered := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetHotspotProxyStatus)
	learned, pending := func() (*HotspotProxyStatus, bool) {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		return copyHotspotProxyStatus(deviceRemote.lastHotspotProxyStatus), deviceRemote.state.HotspotProxyEnabled.IsSet
	}()
	if !learned.Listening || !pending {
		t.Fatalf("the read did not come before the choice settled: learned = %+v, pending = %t", learned, pending)
	}
	if answered.Listening {
		t.Fatalf("status with the choice undelivered = %+v", answered)
	}

	release()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case status := <-reader.statuses:
			if status.Listening && status.Enabled && status.ErrorId == "" {
				return
			}
		case <-timeout:
			t.Fatalf("the listener was not told the status after the delivery; the getter answers %+v", deviceRemote.GetHotspotProxyStatus())
		}
	}
}

// While the device process is away, the remote keeps the choice, answers it
// as not running, and replays it at the next sync; new credentials are not
// queued.
func TestDeviceRemoteHotspotProxyChoiceQueuedWhileTheDeviceProcessIsAway(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	rpcSettings := defaultDeviceRpcSettings()
	// the remote first, with no device process to reach
	deviceRemote, err := newDeviceRemoteWithOverrides(networkSpace, byJwt, instanceId, rpcSettings, clientId, testing_deviceRpcDialer(rpcSettings))
	if err != nil {
		t.Fatal(err)
	}
	defer deviceRemote.Close()
	events := newTestingHotspotProxyStatusEvents()
	sub := deviceRemote.AddHotspotProxyStatusChangeListener(events)
	defer sub.Close()

	if status := deviceRemote.GetHotspotProxyStatus(); !status.Available || status.Enabled || status.ErrorId != "" {
		t.Fatalf("status before any device process = %+v", status)
	}
	deviceRemote.SetHotspotProxyEnabled(true)
	status := waitForHotspotProxyStatus(t, events, deviceRemote.GetHotspotProxyStatus, func(status *HotspotProxyStatus) bool {
		return status.Enabled
	})
	if !status.Available || status.Listening || status.ErrorId != HotspotProxyErrorNotRunning {
		t.Fatalf("queued status = %+v", status)
	}
	// not queued: nothing to replay it to
	deviceRemote.RegenerateHotspotProxyCredentials()

	deviceLocal, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", instanceId, testDeviceLocalSettingsRpc(), clientId)
	if err != nil {
		t.Fatal(err)
	}
	defer deviceLocal.Close()
	hotspotProxy := newTestingHotspotProxy(&HotspotProxyStatus{Endpoints: NewHotspotProxyEndpointList()})
	deviceLocal.SetHotspotProxy(hotspotProxy)

	deviceRemote.Sync()
	select {
	case enabled := <-hotspotProxy.enabledCalled:
		if !enabled {
			t.Fatal("the replay turned the proxy off")
		}
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the queued choice was never replayed to the proxy")
	}
	waitForHotspotProxyStatus(t, events, deviceRemote.GetHotspotProxyStatus, func(status *HotspotProxyStatus) bool {
		return status.Enabled && status.ErrorId == ""
	})
	func() {
		hotspotProxy.stateLock.Lock()
		defer hotspotProxy.stateLock.Unlock()
		if hotspotProxy.regenerateCount != 0 {
			t.Fatal("new credentials asked for while away were replayed")
		}
	}()
}

// The status crosses the rpc whole, and an empty list survives the trip as
// an empty list.
func TestHotspotProxyStatusRpcRoundTrip(t *testing.T) {
	listening := testingListeningHotspotProxyStatus()
	listening.ErrorId = HotspotProxyErrorListenFailed
	roundTrip := newHotspotProxyStatusRpc(listening).toHotspotProxyStatus()
	if roundTrip.Available != listening.Available || roundTrip.Enabled != listening.Enabled ||
		roundTrip.Listening != listening.Listening || roundTrip.ErrorId != listening.ErrorId ||
		roundTrip.Username != listening.Username || roundTrip.Password != listening.Password ||
		!hotspotProxyEndpointsEqual(roundTrip.Endpoints, listening.Endpoints) {
		t.Fatalf("round trip = %+v, want %+v", roundTrip, listening)
	}
	empty := newHotspotProxyStatusRpc(&HotspotProxyStatus{}).toHotspotProxyStatus()
	if empty.Endpoints == nil || empty.Endpoints.Len() != 0 {
		t.Fatalf("empty round trip = %+v", empty)
	}
	if nilStatus := newHotspotProxyStatusRpc(nil).toHotspotProxyStatus(); nilStatus.Available || nilStatus.Endpoints == nil {
		t.Fatalf("nil round trip = %+v", nilStatus)
	}
}
