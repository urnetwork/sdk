//go:build js

// Optimize through a page's own device remote, over the extension's transport,
// to a hosted device. A browser remote sends in its own way (sdk
// deviceRpcSettings.BrowserStateOnly), so these calls are followed to the
// device, which here lives beside the page's half, over frames in memory.
package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"syscall/js"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// The host's end of the page's connection.
type testingHostedPageWs struct {
	// a frame to the page
	deliver js.Value
	receive chan []byte
	done    chan struct{}
	close   sync.Once
}

func (self *testingHostedPageWs) WriteMessage(messageType int, data []byte) error {
	select {
	case <-self.done:
		return io.ErrClosedPipe
	default:
	}
	frame := js.Global().Get("Uint8Array").New(len(data))
	js.CopyBytesToJS(frame, data)
	self.deliver.Invoke(frame)
	return nil
}

func (self *testingHostedPageWs) WriteControl(messageType int, data []byte, deadline time.Time) error {
	return nil
}

func (self *testingHostedPageWs) NextReader() (int, io.Reader, error) {
	select {
	case <-self.done:
		return 0, nil, io.EOF
	case message := <-self.receive:
		return sdk.DeviceRpcWsBinary, bytes.NewReader(message), nil
	}
}

func (self *testingHostedPageWs) SetReadLimit(limit int64)                    {}
func (self *testingHostedPageWs) SetReadDeadline(t time.Time) error           { return nil }
func (self *testingHostedPageWs) SetWriteDeadline(t time.Time) error          { return nil }
func (self *testingHostedPageWs) SetPongHandler(h func(appData string) error) {}
func (self *testingHostedPageWs) LocalAddr() net.Addr                         { return &net.IPAddr{} }
func (self *testingHostedPageWs) RemoteAddr() net.Addr                        { return &net.IPAddr{} }
func (self *testingHostedPageWs) Close() error {
	self.close.Do(func() { close(self.done) })
	return nil
}

// A page's device and the hosted device it controls, connected.
type testingHostedPage struct {
	hosted *sdk.DeviceLocal
	device js.Value

	stateLock sync.Mutex
	// what the page sent
	sent bytes.Buffer
}

func newTestingHostedPage(t *testing.T) *testingHostedPage {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace := sdk.NewNetworkSpaceWithUrls(ctx, "http://127.0.0.1:1", "ws://127.0.0.1:1", connect.DefaultClientStrategySettings())
	t.Cleanup(networkSpace.Close)
	byJwt := consentTestJwt(fmt.Sprintf(`{"client_id":"%s"}`, connect.NewId()))
	instanceId := sdk.NewId()
	settings := sdk.DefaultLowMemoryDeviceLocalSettings()
	settings.DisableLogging = true
	settings.HostedIncompatible = true
	hosted, err := sdk.NewPlatformDeviceLocal(nil, networkSpace, byJwt, "hosted page", "test", "0", instanceId, settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hosted.Close)
	listener := sdk.NewHostedDeviceRpcListener(ctx)
	hosted.StartHostedRpc(listener, connect.NewId().String())

	self := &testingHostedPage{hosted: hosted}
	open := js.FuncOf(func(this js.Value, args []js.Value) any {
		callbacks := args[0]
		ws := &testingHostedPageWs{deliver: callbacks.Get("message"), receive: make(chan []byte, 4096), done: make(chan struct{})}
		go func() {
			listener.ServeWs(ws)
			ws.Close()
		}()
		connection := js.Global().Get("Object").New()
		connection.Set("send", js.FuncOf(func(this js.Value, args []js.Value) any {
			frame := make([]byte, args[0].Get("byteLength").Int())
			js.CopyBytesToGo(frame, args[0])
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				self.sent.Write(frame)
			}()
			select {
			case ws.receive <- frame:
			default:
				ws.Close()
			}
			return nil
		}))
		connection.Set("close", js.FuncOf(func(this js.Value, args []js.Value) any {
			ws.Close()
			return nil
		}))
		callbacks.Get("opened").Invoke()
		return connection
	})
	transport := js.Global().Get("Object").New()
	transport.Set("open", open)
	remote, err := sdk.NewExtensionDeviceRemote(networkSpace, byJwt, instanceId, transport)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remote.Close)
	self.device = jsDeviceRemote(remote)
	self.wait(t, "the page to reach its device", func() bool {
		return self.device.Call("getRemoteConnected").Bool()
	})
	return self
}

func (self *testingHostedPage) wait(t *testing.T, what string, reached func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !reached(); time.Sleep(10 * time.Millisecond) {
		if end.Before(time.Now()) {
			t.Fatalf("waited for %s", what)
		}
	}
}

func (self *testingHostedPage) hasSent(name string) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return bytes.Contains(self.sent.Bytes(), []byte(name))
}

// The device's status comes to a page that listens.
func TestOptimizeWasmStatusComesFromTheHostedDevice(t *testing.T) {
	page := newTestingHostedPage(t)
	callback := js.FuncOf(func(this js.Value, args []js.Value) any { return nil })
	defer callback.Release()
	unsubscribe := page.device.Call("addOptimizeStatusChangeListener", callback)
	defer unsubscribe.Invoke()
	page.wait(t, "the device's status", func() bool {
		return page.device.Call("getOptimizeStatus").Get("supported").Bool()
	})
}

// A tap leaves the page for the device.
func TestOptimizeWasmTapReachesTheHostedDevice(t *testing.T) {
	page := newTestingHostedPage(t)
	if page.hasSent("DeviceLocalRpc.Optimize") {
		t.Fatal("a run was asked for before the tap")
	}
	page.device.Call("optimize")
	page.wait(t, "the tap to leave the page", func() bool { return page.hasSent("DeviceLocalRpc.Optimize") })
}

// The switch of the automatic runs moves on the device, off and on again.
func TestOptimizeWasmSwitchReachesTheHostedDevice(t *testing.T) {
	page := newTestingHostedPage(t)
	for _, automatic := range []bool{false, true} {
		page.device.Call("setAutomaticOptimize", automatic)
		page.wait(t, fmt.Sprintf("the device's switch at %t", automatic), func() bool {
			return page.hosted.GetAutomaticOptimize() == automatic
		})
	}
}
