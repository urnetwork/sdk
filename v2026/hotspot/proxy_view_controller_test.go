//go:build !ios_extension

package hotspot

// The proxy screen's controller (sdk proxy_view_controller.go) on a real
// device with its real proxy, as an app opens it: through the device's view
// controller api, with synthetic clients on the proxy's local listener. Every
// action the screen takes reaches the proxy through the device api, and every
// change comes back through the controller's getters and listeners.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// Counts the controller's changes, and records its events in order.
type testProxyViewControllerListener struct {
	changes chan struct{}
	events  chan *sdk.HotspotProxyDeviceEvent
}

func newTestProxyViewControllerListener() *testProxyViewControllerListener {
	return &testProxyViewControllerListener{
		changes: make(chan struct{}, 1),
		events:  make(chan *sdk.HotspotProxyDeviceEvent, 64),
	}
}

func (self *testProxyViewControllerListener) ProxyDevicesChanged() {
	select {
	case self.changes <- struct{}{}:
	default:
	}
}

func (self *testProxyViewControllerListener) ProxyDeviceEvent(event *sdk.HotspotProxyDeviceEvent) {
	self.events <- event
}

func (self *testProxyViewControllerListener) nextEvent(t *testing.T) *sdk.HotspotProxyDeviceEvent {
	t.Helper()
	select {
	case event := <-self.events:
		return event
	case <-time.After(testIoTimeout):
		t.Fatal("the controller told no event")
		return nil
	}
}

// Waits for a told change after which match holds, the wait only a liveness
// bound.
func (self *testProxyViewControllerListener) waitFor(t *testing.T, what string, match func() bool) {
	t.Helper()
	timeout := time.After(testIoTimeout)
	for !match() {
		select {
		case <-self.changes:
		case <-timeout:
			t.Fatalf("the controller never showed %s", what)
		}
	}
}

// The screen's controller shows the devices the proxy serves, with their
// usage and the session total, tells their joins and leaves, and its
// actions reach the proxy: a label, the notify setting, a disconnect that
// blocks, and an allow. Its getters answer the controller's copy, so none of
// them waits on the device.
func TestProxyViewControllerShowsTheHotspotDevices(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	strategySettings := connect.DefaultClientStrategySettings()
	strategySettings.Log = connect.NewNoopLogger()
	networkSpace := sdk.NewNetworkSpaceWithUrls(
		ctx,
		"https://api.hotspot.example",
		"wss://platform.hotspot.example",
		strategySettings,
	)
	defer networkSpace.Close()
	device, err := sdk.NewDeviceLocalWithDefaults(networkSpace, testClientJwt(t), "test", "test", "test", sdk.NewId(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()

	origin := newTestOrigin(t)
	sources := newTestSources()
	listen := &testSourcesListen{sources: sources}
	tunnel := &testTunnel{target: origin.address}
	tunnel.connected.Store(true)
	settings := defaultHotspotProxySettings()
	settings.listen = listen.listen
	settings.httpProxySettings.StatsLogInterval = 0
	settings.socksProxySettings.StatsLogInterval = 0
	settings.deviceSampleInterval = 5 * time.Millisecond
	hotspotProxy := newDeviceHotspotProxy(device, settings)
	defer hotspotProxy.Close()
	// the device's tunnel stands in for a connected one
	hotspotProxy.dial = tunnel.dial

	vc := device.OpenProxyViewController()
	defer device.CloseProxyViewController(vc)
	listener := newTestProxyViewControllerListener()
	devicesSub := vc.AddProxyDevicesListener(listener)
	defer devicesSub.Close()
	eventSub := vc.AddProxyDeviceEventListener(listener)
	defer eventSub.Close()
	vc.Start()

	vc.SetEnabled(true)
	hotspotProxy.SetInterfaces(testHotspotInterfaces())
	listener.waitFor(t, "the proxy listening", func() bool {
		return vc.GetStatus().Listening
	})
	status := vc.GetStatus()
	if vc.GetNotifyOnJoin() || vc.GetDeviceCount() != 0 || vc.GetMaxDeviceCount() != 64 {
		t.Fatalf("controller before any device: notify %t, %d of %d devices", vc.GetNotifyOnJoin(), vc.GetDeviceCount(), vc.GetMaxDeviceCount())
	}

	proxy := &testDevicesProxy{
		hotspotProxy: hotspotProxy,
		listen:       listen,
		sources:      sources,
		tunnel:       tunnel,
		origin:       origin,
		httpAddress:  listen.actualAddress(t, "192.168.43.1:8080"),
		socksAddress: listen.actualAddress(t, "192.168.43.1:1080"),
		status:       status,
	}
	conn, reader := proxy.connect(t, testDeviceA)
	joined := listener.nextEvent(t)
	if joined.EventType != sdk.HotspotProxyDeviceEventJoined || joined.Device.Address != "192.168.43.20" || joined.Notify {
		t.Fatalf("controller join = %+v %+v", joined, joined.Device)
	}
	// the notification's link opens the screen on the device
	if !vc.OpenLink(joined.Link) || vc.GetFocusDeviceId() != joined.Device.DeviceId {
		t.Fatalf("the join's link %q opened focus %q", joined.Link, vc.GetFocusDeviceId())
	}
	if vc.OpenLink("urnetwork://top200/sign") || vc.GetFocusDeviceId() != joined.Device.DeviceId {
		t.Fatal("another screen's link changed the focus")
	}
	pingPong(t, conn, reader)
	listener.waitFor(t, "the device with its usage", func() bool {
		devices := vc.GetDevices()
		return devices.Len() == 1 && devices.Get(0).DeviceId == joined.Device.DeviceId &&
			0 < devices.Get(0).BytesUp && 0 < vc.GetTotalBytesUp() && 0 < vc.GetTotalBytesDown()
	})

	vc.SetNotifyOnJoin(true)
	vc.SetDeviceLabel(joined.Device.DeviceId, "Laptop")
	listener.waitFor(t, "the label and the setting", func() bool {
		devices := vc.GetDevices()
		return vc.GetNotifyOnJoin() && devices.Len() == 1 && devices.Get(0).DisplayName == "Laptop"
	})
	if !device.GetHotspotProxyDevices().NotifyOnJoin {
		t.Fatal("the setting did not reach the device")
	}

	vc.DisconnectDevice(joined.Device.DeviceId)
	left := listener.nextEvent(t)
	if left.EventType != sdk.HotspotProxyDeviceEventLeft || left.Reason != sdk.HotspotProxyDeviceLeftDisconnected ||
		left.Device.DisplayName != "Laptop" {
		t.Fatalf("controller leave = %+v %+v", left, left.Device)
	}
	listener.waitFor(t, "the device blocked", func() bool {
		blocked := vc.GetBlockedDevices()
		return vc.GetDeviceCount() == 0 && blocked.Len() == 1 && blocked.Get(0).DisplayName == "Laptop"
	})
	refused := dialFrom(t, sources, proxy.httpAddress, testDeviceA)
	refused.Write([]byte("CONNECT origin.example:443 HTTP/1.1\r\n\r\n"))
	expectClosedWithoutAnswer(t, refused, "the blocked device")

	vc.AllowDevice(joined.Device.DeviceId)
	listener.waitFor(t, "the block allowed", func() bool {
		return vc.GetBlockedDevices().Len() == 0
	})
	rejoinConn := dialFrom(t, sources, proxy.httpAddress, testDeviceA)
	if response, _ := httpConnectOn(t, rejoinConn, "origin.example:443", proxy.authorization()); response.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT after allow = %d", response.StatusCode)
	}
	rejoined := listener.nextEvent(t)
	if rejoined.EventType != sdk.HotspotProxyDeviceEventJoined || !rejoined.Notify || rejoined.Device.DisplayName != "Laptop" {
		t.Fatalf("controller join after allow = %+v %+v", rejoined, rejoined.Device)
	}

	// off: every device leaves as stopped, and the session's usage is gone
	vc.SetEnabled(false)
	if stopped := listener.nextEvent(t); stopped.Reason != sdk.HotspotProxyDeviceLeftStopped {
		t.Fatalf("controller leave as the proxy stopped = %+v", stopped)
	}
	listener.waitFor(t, "the usage cleared", func() bool {
		return vc.GetDeviceCount() == 0 && vc.GetTotalBytesUp() == 0 && !vc.GetStatus().Enabled
	})
}
