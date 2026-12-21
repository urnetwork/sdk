//go:build !ios_extension

// The hotspot proxy's devices through the device api (hotspot_proxy_devices.go,
// PROXY-DEVICES.md): a device reaches the devices of the proxy its process
// attached, a remote reaches them across the device rpc with the notify
// setting queued while the device process is away, the local state keeps the
// owner's setting, labels and blocks as account state, and the proxy screen's
// controller never blocks its caller. The proxy here is a fake that records
// what reaches it; sdk/hotspot tests the proxy's devices themselves, and the
// controller on a real device and proxy.
package sdk

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Synthetic device ids: the fake proxy reads none of them.
const (
	testingProxyDeviceIdA = "192.0.2.20"
	testingProxyDeviceIdB = "192.0.2.21"
)

// One connected device and one blocked address.
func testingHotspotProxyDevices() *HotspotProxyDevices {
	devices := newEmptyHotspotProxyDevices()
	devices.Connected.Add(&HotspotProxyDevice{
		DeviceId:        testingProxyDeviceIdA,
		DisplayName:     "laptop.example",
		HostName:        "laptop.example",
		Address:         testingProxyDeviceIdA,
		FirstSeenTime:   1_700_000_000_000,
		LastActiveTime:  1_700_000_005_000,
		BytesUp:         1200,
		BytesDown:       34000,
		RateUp:          100,
		RateDown:        2000,
		ConnectionCount: 3,
	})
	devices.Blocked.Add(&HotspotProxyBlockedDevice{
		DeviceId:    testingProxyDeviceIdB,
		DisplayName: "Neighbor",
		Label:       "Neighbor",
		Address:     testingProxyDeviceIdB,
		BlockTime:   1_700_000_001_000,
	})
	devices.TotalBytesUp = 5200
	devices.TotalBytesDown = 94000
	devices.TotalRateUp = 100
	devices.TotalRateDown = 2000
	devices.MaxDeviceCount = 64
	return devices
}

// Records the devices and the events a device tells.
type testingHotspotProxyDevicesEvents struct {
	devices chan *HotspotProxyDevices
	events  chan *HotspotProxyDeviceEvent
}

func newTestingHotspotProxyDevicesEvents() *testingHotspotProxyDevicesEvents {
	return &testingHotspotProxyDevicesEvents{
		devices: make(chan *HotspotProxyDevices, 256),
		events:  make(chan *HotspotProxyDeviceEvent, 64),
	}
}

func (self *testingHotspotProxyDevicesEvents) HotspotProxyDevicesChanged(devices *HotspotProxyDevices) {
	select {
	case self.devices <- devices:
	default:
	}
}

func (self *testingHotspotProxyDevicesEvents) HotspotProxyDeviceEvent(event *HotspotProxyDeviceEvent) {
	self.events <- event
}

func (self *testingHotspotProxyDevicesEvents) nextEvent(t *testing.T) *HotspotProxyDeviceEvent {
	t.Helper()
	select {
	case event := <-self.events:
		return event
	case <-time.After(10 * time.Second):
		t.Fatal("no device event was told")
		return nil
	}
}

// Waits for told devices that match, the wait only a liveness bound. Reads
// the getter too, since a remote's getter read tells only on a change.
func (self *testingHotspotProxyDevicesEvents) waitForDevices(
	t *testing.T,
	read func() *HotspotProxyDevices,
	match func(devices *HotspotProxyDevices) bool,
) *HotspotProxyDevices {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		if devices := read(); match(devices) {
			return devices
		}
		select {
		case devices := <-self.devices:
			if match(devices) {
				return devices
			}
		case <-timeout:
			t.Fatalf("the devices never matched: %+v", read())
			return nil
		}
	}
}

// The next device action that reached the fake proxy.
func nextDeviceCall(t *testing.T, hotspotProxy *testingHotspotProxy) string {
	t.Helper()
	select {
	case call := <-hotspotProxy.deviceCalls:
		return call
	case <-time.After(30 * time.Second):
		t.Fatal("no device action reached the proxy")
		return ""
	}
}

func hotspotProxyDevicesEqual(a *HotspotProxyDevices, b *HotspotProxyDevices) bool {
	return reflect.DeepEqual(newHotspotProxyDevicesRpc(a), newHotspotProxyDevicesRpc(b))
}

// A device reaches the devices of the proxy its process attached: the getter
// answers them, the listeners hear their changes, the events and the attach
// and detach, and each action reaches the proxy. Without a proxy, none, and
// the actions are dropped.
func TestDeviceLocalHotspotProxyDevicesReachTheAttachedProxy(t *testing.T) {
	settings := DefaultDeviceLocalSettings()
	settings.Verbose = false
	device := newHotspotProxyTestDevice(t, settings)
	recorder := newTestingHotspotProxyDevicesEvents()
	devicesSub := device.AddHotspotProxyDevicesChangeListener(recorder)
	defer devicesSub.Close()
	eventSub := device.AddHotspotProxyDeviceEventListener(recorder)
	defer eventSub.Close()

	if devices := device.GetHotspotProxyDevices(); devices.Connected.Len() != 0 || devices.Blocked.Len() != 0 || devices.NotifyOnJoin {
		t.Fatalf("devices without a proxy = %+v", devices)
	}
	device.DisconnectHotspotProxyDevice(testingProxyDeviceIdA)
	device.SetHotspotProxyNotifyOnJoin(true)

	hotspotProxy := newTestingHotspotProxy(&HotspotProxyStatus{Endpoints: NewHotspotProxyEndpointList()})
	hotspotProxy.devices = testingHotspotProxyDevices()
	device.SetHotspotProxy(hotspotProxy)
	recorder.waitForDevices(t, device.GetHotspotProxyDevices, func(devices *HotspotProxyDevices) bool {
		return hotspotProxyDevicesEqual(devices, testingHotspotProxyDevices())
	})
	// a copy: changing it changes nothing the device answers
	device.GetHotspotProxyDevices().Connected.Get(0).BytesUp = 0
	if device.GetHotspotProxyDevices().Connected.Get(0).BytesUp != 1200 {
		t.Fatal("the devices share their entries with the proxy")
	}

	hotspotProxy.setDevices(func(devices *HotspotProxyDevices) {
		devices.Connected.Get(0).BytesUp = 9000
	})
	recorder.waitForDevices(t, device.GetHotspotProxyDevices, func(devices *HotspotProxyDevices) bool {
		return devices.Connected.Len() == 1 && devices.Connected.Get(0).BytesUp == 9000
	})

	joined := &HotspotProxyDeviceEvent{
		EventType: HotspotProxyDeviceEventJoined,
		Device:    &HotspotProxyDevice{DeviceId: testingProxyDeviceIdB, Address: testingProxyDeviceIdB},
		Notify:    true,
		Time:      1_700_000_010_000,
	}
	hotspotProxy.event(joined)
	if event := recorder.nextEvent(t); !reflect.DeepEqual(event, joined) {
		t.Fatalf("event = %+v, want %+v", event, joined)
	}

	device.DisconnectHotspotProxyDevice(testingProxyDeviceIdA)
	device.AllowHotspotProxyDevice(testingProxyDeviceIdB)
	device.SetHotspotProxyDeviceLabel(testingProxyDeviceIdA, "Laptop")
	device.SetHotspotProxyNotifyOnJoin(true)
	for _, want := range []string{
		"disconnect " + testingProxyDeviceIdA,
		"allow " + testingProxyDeviceIdB,
		"label " + testingProxyDeviceIdA + " Laptop",
		"notify true",
	} {
		if call := nextDeviceCall(t, hotspotProxy); call != want {
			t.Fatalf("action reaching the proxy = %q, want %q", call, want)
		}
	}

	// a replaced proxy's events no longer reach the device
	replacement := newTestingHotspotProxy(&HotspotProxyStatus{Endpoints: NewHotspotProxyEndpointList()})
	device.SetHotspotProxy(replacement)
	recorder.waitForDevices(t, device.GetHotspotProxyDevices, func(devices *HotspotProxyDevices) bool {
		return devices.Connected.Len() == 0
	})
	hotspotProxy.event(joined)
	left := &HotspotProxyDeviceEvent{
		EventType: HotspotProxyDeviceEventLeft,
		Reason:    HotspotProxyDeviceLeftIdle,
		Device:    &HotspotProxyDevice{DeviceId: testingProxyDeviceIdA},
		Time:      1_700_000_020_000,
	}
	replacement.event(left)
	if event := recorder.nextEvent(t); !reflect.DeepEqual(event, left) {
		t.Fatalf("event after the replacement = %+v, want the replacement's %+v", event, left)
	}

	replacement.setDevices(func(devices *HotspotProxyDevices) {
		devices.NotifyOnJoin = true
	})
	recorder.waitForDevices(t, device.GetHotspotProxyDevices, func(devices *HotspotProxyDevices) bool {
		return devices.NotifyOnJoin
	})
	device.RemoveHotspotProxy(replacement)
	recorder.waitForDevices(t, device.GetHotspotProxyDevices, func(devices *HotspotProxyDevices) bool {
		return !devices.NotifyOnJoin && devices.Connected.Len() == 0
	})
}

// The app's remote reaches the devices of the proxy in the device process:
// they cross the rpc whole and are pushed while the remote follows them, the
// events arrive in order, and the actions reach the proxy in call order.
func TestDeviceRemoteHotspotProxyDevicesThroughTheDeviceRpc(t *testing.T) {
	deviceLocal, deviceRemote := newHotspotProxyTestRemote(t)
	hotspotProxy := newTestingHotspotProxy(&HotspotProxyStatus{Endpoints: NewHotspotProxyEndpointList()})
	hotspotProxy.devices = testingHotspotProxyDevices()
	deviceLocal.SetHotspotProxy(hotspotProxy)

	deviceRemote.Sync()
	if !deviceRemote.waitForSync(10 * time.Second) {
		t.Fatal("device remote did not complete its initial sync")
	}
	recorder := newTestingHotspotProxyDevicesEvents()
	devicesSub := deviceRemote.AddHotspotProxyDevicesChangeListener(recorder)
	defer devicesSub.Close()
	eventSub := deviceRemote.AddHotspotProxyDeviceEventListener(recorder)
	defer eventSub.Close()

	recorder.waitForDevices(t, deviceRemote.GetHotspotProxyDevices, func(devices *HotspotProxyDevices) bool {
		return hotspotProxyDevicesEqual(devices, testingHotspotProxyDevices())
	})

	// pushed while the remote follows them
	hotspotProxy.setDevices(func(devices *HotspotProxyDevices) {
		devices.Connected.Get(0).BytesDown = 99000
		devices.TotalBytesDown = 159000
	})
	pushed := recorder.waitForDevices(t, func() *HotspotProxyDevices {
		// the cache the push fills, without a read through
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		return copyHotspotProxyDevices(deviceRemote.lastHotspotProxyDevices)
	}, func(devices *HotspotProxyDevices) bool {
		return devices.Connected.Len() == 1 && devices.Connected.Get(0).BytesDown == 99000
	})
	if pushed.TotalBytesDown != 159000 || pushed.Blocked.Len() != 1 || pushed.Blocked.Get(0).Label != "Neighbor" {
		t.Fatalf("pushed devices = %+v", pushed)
	}

	// the events in order, none coalesced away
	events := []*HotspotProxyDeviceEvent{}
	for i, eventType := range []string{HotspotProxyDeviceEventJoined, HotspotProxyDeviceEventLeft, HotspotProxyDeviceEventJoined} {
		event := &HotspotProxyDeviceEvent{
			EventType:       eventType,
			Device:          &HotspotProxyDevice{DeviceId: testingProxyDeviceIdA, Address: testingProxyDeviceIdA},
			Notify:          i == 0,
			Rejoin:          i == 2,
			Link:            HotspotProxyDeviceLink(testingProxyDeviceIdA),
			NotificationTag: HotspotProxyDeviceNotificationTag(testingProxyDeviceIdA),
			Time:            int64(1_700_000_030_000 + i),
		}
		if eventType == HotspotProxyDeviceEventLeft {
			event.Reason = HotspotProxyDeviceLeftIdle
		}
		events = append(events, event)
		hotspotProxy.event(event)
	}
	for _, want := range events {
		if event := recorder.nextEvent(t); !reflect.DeepEqual(event, want) {
			t.Fatalf("event across the rpc = %+v %+v, want %+v", event, event.Device, want)
		}
	}

	deviceRemote.SetHotspotProxyDeviceLabel(testingProxyDeviceIdA, "Laptop")
	deviceRemote.DisconnectHotspotProxyDevice(testingProxyDeviceIdA)
	deviceRemote.AllowHotspotProxyDevice(testingProxyDeviceIdB)
	deviceRemote.SetHotspotProxyNotifyOnJoin(true)
	for _, want := range []string{
		"label " + testingProxyDeviceIdA + " Laptop",
		"disconnect " + testingProxyDeviceIdA,
		"allow " + testingProxyDeviceIdB,
		"notify true",
	} {
		if call := nextDeviceCall(t, hotspotProxy); call != want {
			t.Fatalf("action across the rpc = %q, want %q", call, want)
		}
	}
	recorder.waitForDevices(t, deviceRemote.GetHotspotProxyDevices, func(devices *HotspotProxyDevices) bool {
		return devices.NotifyOnJoin
	})
}

// While the device process is away, the remote keeps the notify setting,
// answers it, and replays it at the next sync; a disconnect is not queued.
// The blocked addresses and the setting it last knew stay, with no connected
// device.
func TestDeviceRemoteHotspotProxyNotifyOnJoinQueuedWhileTheDeviceProcessIsAway(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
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
	recorder := newTestingHotspotProxyDevicesEvents()
	devicesSub := deviceRemote.AddHotspotProxyDevicesChangeListener(recorder)
	defer devicesSub.Close()

	if devices := deviceRemote.GetHotspotProxyDevices(); devices.NotifyOnJoin || devices.Connected.Len() != 0 {
		t.Fatalf("devices before any device process = %+v", devices)
	}
	deviceRemote.SetHotspotProxyNotifyOnJoin(true)
	recorder.waitForDevices(t, deviceRemote.GetHotspotProxyDevices, func(devices *HotspotProxyDevices) bool {
		return devices.NotifyOnJoin
	})
	// not queued: only a running proxy can apply it
	deviceRemote.DisconnectHotspotProxyDevice(testingProxyDeviceIdA)

	deviceLocal, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", instanceId, testDeviceLocalSettingsRpc(), clientId)
	if err != nil {
		t.Fatal(err)
	}
	defer deviceLocal.Close()
	hotspotProxy := newTestingHotspotProxy(&HotspotProxyStatus{Endpoints: NewHotspotProxyEndpointList()})
	hotspotProxy.devices = testingHotspotProxyDevices()
	deviceLocal.SetHotspotProxy(hotspotProxy)

	deviceRemote.Sync()
	if call := nextDeviceCall(t, hotspotProxy); call != "notify true" {
		t.Fatalf("replayed at the sync: %q, want the setting only", call)
	}
	devices := recorder.waitForDevices(t, deviceRemote.GetHotspotProxyDevices, func(devices *HotspotProxyDevices) bool {
		return devices.NotifyOnJoin && devices.Connected.Len() == 1
	})
	if devices.Blocked.Len() != 1 {
		t.Fatalf("devices after the sync = %+v", devices)
	}
	select {
	case call := <-hotspotProxy.deviceCalls:
		t.Fatalf("an action made while away was replayed: %q", call)
	default:
	}

	// the device process goes away: no connected device and no usage, with
	// the blocks and the setting last known
	deviceLocal.Close()
	away := recorder.waitForDevices(t, deviceRemote.GetHotspotProxyDevices, func(devices *HotspotProxyDevices) bool {
		return devices.Connected.Len() == 0
	})
	if away.TotalBytesUp != 0 || away.Blocked.Len() != 1 || !away.NotifyOnJoin || away.MaxDeviceCount != 64 {
		t.Fatalf("devices while the device process is away = %+v", away)
	}
}

// The devices cross the rpc whole, and empty lists survive as empty lists.
func TestHotspotProxyDevicesRpcRoundTrip(t *testing.T) {
	devices := testingHotspotProxyDevices()
	devices.NotifyOnJoin = true
	roundTrip := newHotspotProxyDevicesRpc(devices).toHotspotProxyDevices()
	if !reflect.DeepEqual(roundTrip, devices) {
		t.Fatalf("round trip = %+v, want %+v", roundTrip, devices)
	}
	for _, empty := range []*HotspotProxyDevices{nil, {}} {
		roundTrip := newHotspotProxyDevicesRpc(empty).toHotspotProxyDevices()
		if roundTrip.Connected == nil || roundTrip.Blocked == nil || roundTrip.Connected.Len() != 0 || roundTrip.Blocked.Len() != 0 {
			t.Fatalf("empty round trip = %+v", roundTrip)
		}
	}
	if roundTrip := (*HotspotProxyDevicesRpc)(nil).toHotspotProxyDevices(); roundTrip.Connected == nil {
		t.Fatal("a nil rpc form has no list")
	}
}

// The setting, the labels and the blocks are account state: off with none by
// default, kept, removed by a sign-out, a late write while signed out
// dropped, and a damaged file reads as the default.
func TestLocalStateHotspotProxyDevicePreferencesAreAccountState(t *testing.T) {
	space := testingAuthClientShapeSpace(t)
	space.seedDistinctLogin(t)
	localState := space.localState

	if preferences := localState.GetHotspotProxyDevicePreferences(); preferences.NotifyOnJoin ||
		preferences.Labels.Len() != 0 || preferences.Blocked.Len() != 0 {
		t.Fatalf("a new space's device preferences = %+v", preferences)
	}
	stored := NewHotspotProxyDevicePreferences()
	stored.NotifyOnJoin = true
	stored.Labels.Add(&HotspotProxyDeviceLabel{Address: testingProxyDeviceIdA, Label: "Laptop", UpdateTime: 1_700_000_000_000})
	stored.Blocked.Add(&HotspotProxyBlockedDevice{DeviceId: testingProxyDeviceIdB, Address: testingProxyDeviceIdB, BlockTime: 1_700_000_001_000})
	stored.JoinedAddresses.Add(testingProxyDeviceIdA)
	if err := localState.SetHotspotProxyDevicePreferences(stored); err != nil {
		t.Fatal(err)
	}
	if preferences := localState.GetHotspotProxyDevicePreferences(); !reflect.DeepEqual(preferences, stored) {
		t.Fatalf("stored %+v, want %+v", preferences, stored)
	}

	if err := localState.Logout(); err != nil {
		t.Fatal(err)
	}
	if preferences := localState.GetHotspotProxyDevicePreferences(); preferences.NotifyOnJoin || preferences.Blocked.Len() != 0 {
		t.Fatalf("after the sign-out the device preferences = %+v", preferences)
	}
	// a proxy of the signed-out account writes late
	if err := localState.SetHotspotProxyDevicePreferences(stored); err != nil {
		t.Fatal(err)
	}
	space.seedDistinctLogin(t)
	if preferences := localState.GetHotspotProxyDevicePreferences(); preferences.NotifyOnJoin || preferences.Labels.Len() != 0 {
		t.Fatalf("a late write of the signed-out account reached the next sign-in: %+v", preferences)
	}

	for _, contents := range []string{`{"notify_on_join": true, "labels": [`, "notify", ""} {
		if err := os.WriteFile(filepath.Join(localState.localStorageDir, hotspotProxyDevicesFileName), []byte(contents), LocalStorageFilePermissions); err != nil {
			t.Fatal(err)
		}
		if preferences := localState.GetHotspotProxyDevicePreferences(); preferences.NotifyOnJoin || preferences.Labels == nil ||
			preferences.Blocked == nil || preferences.JoinedAddresses == nil {
			t.Errorf("file %q reads as %+v, want the default", contents, preferences)
		}
	}
}

// The screen's controller answers its getters and returns from its actions
// while the device holds an action: the actions run in call order on the
// controller's own goroutine, and the result shows once the device has it.
func TestProxyViewControllerNeverBlocksItsCaller(t *testing.T) {
	settings := DefaultDeviceLocalSettings()
	settings.Verbose = false
	device := newHotspotProxyTestDevice(t, settings)
	hotspotProxy := newTestingHotspotProxy(testingListeningHotspotProxyStatus())
	hotspotProxy.devices = testingHotspotProxyDevices()
	gate := make(chan struct{})
	hotspotProxy.disconnectGate = gate
	device.SetHotspotProxy(hotspotProxy)

	vc := device.OpenProxyViewController()
	defer device.CloseProxyViewController(vc)
	changes := make(chan struct{}, 1)
	sub := vc.AddProxyDevicesListener(testingProxyDevicesListener(func() {
		select {
		case changes <- struct{}{}:
		default:
		}
	}))
	defer sub.Close()
	vc.Start()
	waitFor := func(what string, match func() bool) {
		t.Helper()
		timeout := time.After(10 * time.Second)
		for !match() {
			select {
			case <-changes:
			case <-timeout:
				t.Fatalf("the controller never showed %s", what)
			}
		}
	}
	waitFor("the devices", func() bool {
		return vc.GetDeviceCount() == 1 && vc.GetBlockedDevices().Len() == 1 && vc.GetStatus().Listening
	})
	if vc.GetTotalBytesUp() != 5200 || vc.GetTotalBytesDown() != 94000 || vc.GetTotalRateDown() != 2000 ||
		vc.GetMaxDeviceCount() != 64 || vc.GetDevices().Get(0).DisplayName != "laptop.example" {
		t.Fatalf("controller getters: up %d down %d rate %d max %d", vc.GetTotalBytesUp(), vc.GetTotalBytesDown(), vc.GetTotalRateDown(), vc.GetMaxDeviceCount())
	}

	// the device holds the disconnect: every call still returns at once
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		vc.DisconnectDevice(testingProxyDeviceIdA)
		vc.SetNotifyOnJoin(true)
		vc.SetDeviceLabel(testingProxyDeviceIdA, "Laptop")
		vc.GetDevices()
		vc.GetBlockedDevices()
		vc.GetStatus()
		vc.GetNotifyOnJoin()
		vc.Stop()
		vc.Start()
	}()
	select {
	case <-returned:
	case <-time.After(10 * time.Second):
		t.Fatal("a controller call waited on the device")
	}
	select {
	case call := <-hotspotProxy.deviceCalls:
		t.Fatalf("an action ran ahead of the held disconnect: %q", call)
	default:
	}
	if vc.GetNotifyOnJoin() {
		t.Fatal("the setting shows before the device has it")
	}

	close(gate)
	for _, want := range []string{
		"disconnect " + testingProxyDeviceIdA,
		"notify true",
		"label " + testingProxyDeviceIdA + " Laptop",
	} {
		if call := nextDeviceCall(t, hotspotProxy); call != want {
			t.Fatalf("action = %q, want %q in call order", call, want)
		}
	}
	waitFor("the setting", vc.GetNotifyOnJoin)
}

type testingProxyDevicesListener func()

func (self testingProxyDevicesListener) ProxyDevicesChanged() {
	self()
}

// A device's notification opens the devices screen on the device: its link
// parses back to the device, the screen's own link to no device, and no other
// link is the screen's.
func TestHotspotProxyDevicesLink(t *testing.T) {
	link := HotspotProxyDeviceLink(testingProxyDeviceIdA)
	if link != "urnetwork://hotspot-proxy/devices?device_id=192.0.2.20" {
		t.Fatalf("device link = %q", link)
	}
	if target := ParseHotspotProxyDevicesLink(link); target == nil || target.DeviceId != testingProxyDeviceIdA {
		t.Fatalf("device link parsed = %+v", target)
	}
	for _, screenLink := range []string{HotspotProxyDevicesLink, HotspotProxyDevicesLink + "/", HotspotProxyDeviceLink("")} {
		if target := ParseHotspotProxyDevicesLink(screenLink); target == nil || target.DeviceId != "" {
			t.Errorf("screen link %q parsed = %+v", screenLink, target)
		}
	}
	for _, other := range []string{
		"urnetwork://top200/sign",
		"urnetwork://hotspot-proxy/devices/192.0.2.20",
		"https://hotspot-proxy/devices?device_id=192.0.2.20",
		"urnetwork://checkout",
		"%",
		"",
	} {
		if target := ParseHotspotProxyDevicesLink(other); target != nil {
			t.Errorf("link %q parsed as the devices screen's: %+v", other, target)
		}
	}
	if tag := HotspotProxyDeviceNotificationTag(testingProxyDeviceIdA); tag != "hotspot-proxy-device:192.0.2.20" {
		t.Fatalf("notification tag = %q", tag)
	}
}

// The screen opened from a notification shows its device first, and warns
// while the setting is on and the system blocks notifications; each change
// tells the listeners.
func TestProxyViewControllerLinkFocusAndBlockedNotifications(t *testing.T) {
	settings := DefaultDeviceLocalSettings()
	settings.Verbose = false
	device := newHotspotProxyTestDevice(t, settings)
	hotspotProxy := newTestingHotspotProxy(testingListeningHotspotProxyStatus())
	hotspotProxy.devices = testingHotspotProxyDevices()
	device.SetHotspotProxy(hotspotProxy)

	vc := device.OpenProxyViewController()
	defer device.CloseProxyViewController(vc)
	changes := make(chan struct{}, 1)
	sub := vc.AddProxyDevicesListener(testingProxyDevicesListener(func() {
		select {
		case changes <- struct{}{}:
		default:
		}
	}))
	defer sub.Close()
	waitForChange := func(what string) {
		t.Helper()
		select {
		case <-changes:
		case <-time.After(10 * time.Second):
			t.Fatalf("no change was told for %s", what)
		}
	}
	vc.Start()
	for vc.GetDeviceCount() != 1 {
		waitForChange("the devices")
	}
	// drain what the seed told
	select {
	case <-changes:
	default:
	}

	if vc.GetFocusDeviceId() != "" || vc.GetNotificationsBlocked() {
		t.Fatalf("a new controller: focus %q, blocked %t", vc.GetFocusDeviceId(), vc.GetNotificationsBlocked())
	}
	if !vc.OpenLink(HotspotProxyDeviceLink(testingProxyDeviceIdA)) {
		t.Fatal("the device link is not the screen's")
	}
	waitForChange("the focus")
	if vc.GetFocusDeviceId() != testingProxyDeviceIdA {
		t.Fatalf("focus = %q", vc.GetFocusDeviceId())
	}
	if vc.OpenLink("urnetwork://top200/sign") || vc.GetFocusDeviceId() != testingProxyDeviceIdA {
		t.Fatal("another screen's link changed the focus")
	}
	vc.SetFocusDeviceId("")
	waitForChange("the focus cleared")

	// blocked only while the setting is on
	vc.SetSystemNotificationsAllowed(false)
	waitForChange("notifications blocked")
	if vc.GetNotificationsBlocked() {
		t.Fatal("blocked with the setting off")
	}
	vc.SetNotifyOnJoin(true)
	for !vc.GetNotifyOnJoin() {
		waitForChange("the setting")
	}
	if !vc.GetNotificationsBlocked() {
		t.Fatal("not blocked with the setting on and the system blocking")
	}
	vc.SetSystemNotificationsAllowed(true)
	waitForChange("notifications allowed")
	if vc.GetNotificationsBlocked() {
		t.Fatal("blocked once the system allows notifications")
	}
}
