package hotspot

// The proxy of a platform that does not report its interfaces (apple,
// windows, linux): it reads the system's interfaces only while on, and binds
// what the system's rules find. And every proxy attaches to its device, whose
// api then reaches it.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// Stands in for the system's interfaces. Each read records whether the proxy
// was on, and answers the interfaces set last.
type testSystemInterfaces struct {
	stateLock    sync.Mutex
	hotspotProxy *HotspotProxy
	interfaces   []hotspotProxyInterface
	readsOn      []bool
}

func (self *testSystemInterfaces) setHotspotProxy(hotspotProxy *HotspotProxy) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.hotspotProxy = hotspotProxy
}

func (self *testSystemInterfaces) set(interfaces []hotspotProxyInterface) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.interfaces = interfaces
}

func (self *testSystemInterfaces) read() []hotspotProxyInterface {
	hotspotProxy := func() *HotspotProxy {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.hotspotProxy
	}()
	// the proxy's own lock, so not under this one
	on := hotspotProxy != nil && hotspotProxy.GetEnabled()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.readsOn = append(self.readsOn, on)
	return slices.Clone(self.interfaces)
}

func (self *testSystemInterfaces) reads() []bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.readsOn)
}

// Waits for a told change after which the proxy's status matches, the wait
// only a liveness bound.
func waitForProxyStatus(
	t *testing.T,
	changes chan struct{},
	hotspotProxy *HotspotProxy,
	match func(status *sdk.HotspotProxyStatus) bool,
) *sdk.HotspotProxyStatus {
	t.Helper()
	timeout := time.After(testIoTimeout)
	for {
		if status := hotspotProxy.GetStatus(); match(status) {
			return status
		}
		select {
		case <-changes:
		case <-timeout:
			t.Fatalf("the proxy's status never matched: %+v", hotspotProxy.GetStatus())
			return nil
		}
	}
}

func TestHotspotProxyReadsTheSystemInterfacesOnlyWhileOn(t *testing.T) {
	recorder := &testListenRecorder{source: testHotspotSource}
	system := &testSystemInterfaces{}
	system.set(darwinHotspotInterfaces([]systemInterface{
		{name: "en0", addresses: []string{"10.20.30.40/24"}},
		{name: "bridge100", addresses: []string{"192.168.43.1/24"}},
	}))
	settings := defaultHotspotProxySettings()
	settings.listen = recorder.listen
	settings.systemInterfaces = system.read
	// reads only when the choice changes, so the test drives every read
	settings.systemInterfacePollInterval = 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hotspotProxy := newHotspotProxy(ctx, settings, (&testTunnel{}).dial, nil, &memoryHotspotProxyStore{}, connect.NewNoopLogger())
	defer hotspotProxy.Close()
	system.setHotspotProxy(hotspotProxy)

	changes := make(chan struct{}, 64)
	sub := hotspotProxy.AddStatusChangeListener(testStatusChangeListener(func() {
		select {
		case changes <- struct{}{}:
		default:
		}
	}))
	defer sub.Close()

	// off, a read asked for reads nothing
	hotspotProxy.updateSystemInterfaces()
	hotspotProxy.SetEnabled(true)
	status := waitForProxyStatus(t, changes, hotspotProxy, func(status *sdk.HotspotProxyStatus) bool {
		return status.Listening
	})
	if status.Endpoints.Len() != 1 || status.Endpoints.Get(0).InterfaceName != "bridge100" || status.Endpoints.Get(0).Host != "192.168.43.1" {
		t.Fatalf("system status = %+v", status)
	}
	if requested := recorder.requestedAddresses(); !slices.Equal(requested, []string{"192.168.43.1:8080", "192.168.43.1:1080"}) {
		t.Fatalf("listened on %v", requested)
	}
	if reads := system.reads(); len(reads) == 0 || !reads[0] {
		t.Fatalf("the system's interfaces were read before the proxy was on: %v", reads)
	}

	// the sharing turned off is found at the next read
	system.set(nil)
	hotspotProxy.updateSystemInterfaces()
	waitForProxyStatus(t, changes, hotspotProxy, func(status *sdk.HotspotProxyStatus) bool {
		return !status.Listening && status.ErrorId == sdk.HotspotProxyErrorNoHotspot
	})

	// turned on again, it binds the interfaces read then
	hotspotProxy.SetEnabled(false)
	waitForProxyStatus(t, changes, hotspotProxy, func(status *sdk.HotspotProxyStatus) bool {
		return !status.Enabled
	})
	system.set(darwinHotspotInterfaces([]systemInterface{
		{name: "bridge100", addresses: []string{"192.168.2.1/24"}},
	}))
	hotspotProxy.SetEnabled(true)
	status = waitForProxyStatus(t, changes, hotspotProxy, func(status *sdk.HotspotProxyStatus) bool {
		return status.Listening
	})
	if status.Endpoints.Len() != 1 || status.Endpoints.Get(0).Host != "192.168.2.1" {
		t.Fatalf("status after turning on again = %+v", status)
	}
}

// A synthetic client jwt: a device reads its client id from the jwt without
// verifying it, and nothing here reaches a server.
func testClientJwt(t *testing.T) string {
	t.Helper()
	encode := func(value map[string]string) string {
		valueBytes, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(valueBytes)
	}
	return encode(map[string]string{"alg": "HS256", "typ": "JWT"}) + "." +
		encode(map[string]string{"client_id": connect.NewId().String()}) + "." +
		base64.RawURLEncoding.EncodeToString([]byte("test-signature"))
}

// A proxy attaches to its device: the device's api answers for it, its
// setters reach it, and its close detaches it.
func TestHotspotProxyAttachesToItsDevice(t *testing.T) {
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

	changes := make(chan struct{}, 64)
	sub := device.AddHotspotProxyStatusChangeListener(testStatusChangeListener(func() {
		select {
		case changes <- struct{}{}:
		default:
		}
	}))
	defer sub.Close()
	if status := device.GetHotspotProxyStatus(); status.Available {
		t.Fatalf("a device without a proxy answers %+v", status)
	}
	waitForDeviceStatus := func(match func(status *sdk.HotspotProxyStatus) bool) *sdk.HotspotProxyStatus {
		t.Helper()
		timeout := time.After(testIoTimeout)
		for {
			if status := device.GetHotspotProxyStatus(); match(status) {
				return status
			}
			select {
			case <-changes:
			case <-timeout:
				t.Fatalf("the device's status never matched: %+v", device.GetHotspotProxyStatus())
				return nil
			}
		}
	}

	recorder := &testListenRecorder{source: testHotspotSource}
	settings := defaultHotspotProxySettings()
	settings.listen = recorder.listen
	hotspotProxy := newDeviceHotspotProxy(device, settings)
	waitForDeviceStatus(func(status *sdk.HotspotProxyStatus) bool {
		return status.Available && !status.Enabled
	})

	device.SetHotspotProxyEnabled(true)
	if !hotspotProxy.GetEnabled() {
		t.Fatal("the device's choice did not reach the proxy")
	}
	hotspotProxy.SetInterfaces(testHotspotInterfaces())
	status := waitForDeviceStatus(func(status *sdk.HotspotProxyStatus) bool {
		return status.Listening
	})
	if status.Username == "" || status.Endpoints.Len() != 1 || status.Endpoints.Get(0).Host != "192.168.43.1" {
		t.Fatalf("the device's status of a listening proxy = %+v", status)
	}
	password := status.Password
	device.RegenerateHotspotProxyCredentials()
	if hotspotProxy.GetStatus().Password == password {
		t.Fatal("new credentials through the device did not reach the proxy")
	}

	hotspotProxy.Close()
	waitForDeviceStatus(func(status *sdk.HotspotProxyStatus) bool {
		return !status.Available
	})
}
