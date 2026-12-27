//go:build js && wasm && sidecar_page

// The page Worker's connect part (connect_js.go; HARN-M13-03), in Node under test/sidecarwasm_harness.mjs with the fake
// IndexedDB and a fake browser WebSocket, so nothing here reaches a network: the part registers, its configure puts the
// browser's WebSocket under every connection, an opened network holds the page's connect parts until it closes, an
// enrolled one opens the platform's WebSocket and sends its own token first, and an overlay link is refused unless it is
// one device's of this network. test/sidecarwasm_boot.test.ts builds and runs them.

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"syscall/js"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	connectprotocol "github.com/urnetwork/connect/protocol"
	"github.com/urnetwork/sidecar/harnesslink"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/device"
	"github.com/urnetwork/sidecar/protocol/bridge"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// Bounds every wait here, which only a failure reaches.
const testPageConnectTimeout = 30 * time.Second

// What the fake platform saw of one browser WebSocket: its url, and the Auth its client sent first.
type testPageSocket struct {
	url  string
	auth *connectprotocol.Auth
}

// Replaces the browser's WebSocket until the test ends with one that opens at once and answers the first message, the
// in-band auth, by echoing it. Each socket is sent on the channel once its auth came.
func installTestPageWebSocket(t *testing.T) <-chan *testPageSocket {
	t.Helper()
	sockets := make(chan *testPageSocket, 16)
	funcs := []js.Func{}
	later := func(run func()) {
		var callback js.Func
		callback = js.FuncOf(func(this js.Value, args []js.Value) any {
			callback.Release()
			run()
			return nil
		})
		js.Global().Call("setTimeout", callback, 0)
	}
	constructor := js.FuncOf(func(this js.Value, args []js.Value) any {
		socket := &testPageSocket{url: args[0].String()}
		listeners := map[string]js.Value{}
		fire := func(event string, value map[string]any) {
			if listener, ok := listeners[event]; ok {
				listener.Invoke(js.ValueOf(value))
			}
		}
		addEventListener := js.FuncOf(func(this js.Value, args []js.Value) any {
			listeners[args[0].String()] = args[1]
			return nil
		})
		removeEventListener := js.FuncOf(func(this js.Value, args []js.Value) any {
			delete(listeners, args[0].String())
			return nil
		})
		send := js.FuncOf(func(this js.Value, args []js.Value) any {
			if socket.auth != nil {
				return nil
			}
			message := make([]byte, args[0].Get("length").Int())
			js.CopyBytesToGo(message, args[0])
			decoded, err := connect.DecodeFrame(message)
			if err != nil {
				return nil
			}
			auth, ok := decoded.(*connectprotocol.Auth)
			if !ok {
				return nil
			}
			socket.auth = auth
			echo := js.Global().Get("Uint8Array").New(len(message))
			js.CopyBytesToJS(echo, message)
			later(func() { fire("message", map[string]any{"data": echo.Get("buffer")}) })
			sockets <- socket
			return nil
		})
		closeSocket := js.FuncOf(func(this js.Value, args []js.Value) any { return nil })
		funcs = append(funcs, addEventListener, removeEventListener, send, closeSocket)
		this.Set("addEventListener", addEventListener)
		this.Set("removeEventListener", removeEventListener)
		this.Set("send", send)
		this.Set("close", closeSocket)
		this.Set("bufferedAmount", 0)
		later(func() { fire("open", map[string]any{}) })
		return nil
	})
	funcs = append(funcs, constructor)
	original := js.Global().Get("WebSocket")
	js.Global().Set("WebSocket", constructor)
	t.Cleanup(func() {
		js.Global().Set("WebSocket", original)
		for _, f := range funcs {
			f.Release()
		}
	})
	return sockets
}

// The connect part is registered, and its configure puts a carrier under every connection and a platform of its own in
// settings, once: settings that already hold a platform are refused, which fails the open.
func TestPageLegRegistersItsConnectPart(t *testing.T) {
	names := []string{}
	for _, registration := range pageComponentRegistrations {
		names = append(names, registration.name)
	}
	if !slices.Contains(names, pageConnectPartName) {
		t.Fatalf("the page leg's parts are %v, without %s", names, pageConnectPartName)
	}
	settings := newPageSettings()
	if err := configurePageConnect(settings); err != nil {
		t.Fatal(err)
	}
	if settings.Connect.ClientStrategySettings.WebSocketCarrier == nil || settings.Connect.Platform == nil {
		t.Error("configure left the settings with no carrier or no platform")
	}
	if err := configurePageConnect(settings); !errors.Is(err, sidecar.ErrPageConnectArgs) {
		t.Errorf("a second configure: %v", err)
	}
}

// An opened network holds the page's connect parts, its overlay refusing every dial while the network's config is not
// known, and closing the network ends them.
func TestPageLegWorkerOpensWithItsConnect(t *testing.T) {
	installTestPageWebSocket(t)
	worker := testPageWorker(t)
	status := testOpenNetwork(t, worker, sidecar.NewId())
	running := false
	for _, view := range status.Components {
		if view.Name == pageConnectPartName {
			running = view.State == pageComponentStateRunning
		}
	}
	if !running {
		t.Fatalf("the network's parts: %+v", status.Components)
	}
	local := worker.current().local
	overlay, err := local.PageOverlay()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := overlay.DialContext(t.Context(), "tcp", sidecar.NewId(), netip.MustParseAddrPort("100.64.7.9:22")); !errors.Is(err, sidecar.ErrPageOverlayUnavailable) {
		t.Errorf("a dial with no config: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testPageConnectTimeout)
	defer cancel()
	if err := worker.close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := local.PageOverlay(); !errors.Is(err, sidecar.ErrPageConnectUnavailable) {
		t.Errorf("after the network closed: %v", err)
	}
}

// Opens networkId on worker and enrolls it, over an api that binds any client: the token it was minted.
func testEnrollNetwork(t *testing.T, worker *pageWorker, networkId sidecar.Id) string {
	t.Helper()
	clientId := sidecar.NewId()
	claims := fmt.Sprintf(`{"network_id":%q,"user_id":%q,"client_id":%q,"device_id":%q,"iat":%d,"exp":%d,"strict_exp":true,"admin_refused":true,"declares_no_egress":true}`,
		networkId, testMemberId, clientId, sidecar.NewId(), time.Now().Unix(), time.Now().Add(7*24*time.Hour).Unix())
	encode := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	token := encode(`{"alg":"RS256"}`) + "." + encode(claims) + ".YQ"
	previousTransport := http.DefaultTransport
	http.DefaultTransport = pageFixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
		status, body := 404, "{}"
		if r.URL.Path == "/sidecar/bind" {
			status, body = 200, `{"generation":1}`
		}
		// every answer names the group of the connection, as the lb's do (§18.8's tls row)
		header := http.Header{"Content-Type": {"application/json"}, sidecarworker.TlsGroupHeader: {sidecarworker.TlsGroupRequired}}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = previousTransport })
	mint := js.FuncOf(func(_ js.Value, args []js.Value) any {
		return js.Global().Get("Promise").Call("resolve", map[string]any{
			"client_id": clientId.String(), "by_client_jwt": token, "admin_refused": true, "strict_exp": true, "declares_no_egress": true,
		})
	})
	js.Global().Set("urnetworkSidecarMint", mint)
	t.Cleanup(func() {
		js.Global().Delete("urnetworkSidecarMint")
		mint.Release()
	})
	testOpenNetwork(t, worker, networkId)
	if reply := testPageReply(t, worker, `{"op":"enroll","id":"1","code":"one-time"}`); !reply.Ok {
		raw, _ := json.Marshal(reply)
		t.Fatalf("enroll: %s", raw)
	}
	return token
}

// An enrolled network's client generation opens the browser's WebSocket at the platform's url, and the first message it
// sends is its own token, in band.
func TestPageConnectOpensTheBrowsersSocket(t *testing.T) {
	sockets := installTestPageWebSocket(t)
	token := testEnrollNetwork(t, testPageWorker(t), sidecar.NewId())
	select {
	case socket := <-sockets:
		if socket.url != testPageServiceUrls().Platform {
			t.Errorf("the browser opened %q", socket.url)
		}
		if socket.auth.ByJwt != token {
			t.Error("the first message is not the network's own token")
		}
	case <-time.After(testPageConnectTimeout):
		t.Fatal("the enrolled network opened no WebSocket")
	}
}

// An overlay link is one device's of this network: a link the rules do not hold whole, a share's and one with no
// generation to mint under are refused, and what it would have signed is never a share's or another size's. One that
// opens names its device's client from the start, carries the Network mode, and refuses a packet it cannot carry.
func TestPageOverlayLinkIsOneDevices(t *testing.T) {
	links := &harnesslink.Links{Settings: device.MobileBridgeSettings()}
	receive := func(source connect.TransferPath, provideMode connectprotocol.ProvideMode, ipPath *connect.IpPath, packet []byte) {
	}
	whole := func() *bridge.BridgeRuleLink {
		return &bridge.BridgeRuleLink{
			TargetClientId:          sidecar.NewId().Bytes(),
			TargetSidecarId:         sidecar.NewId().Bytes(),
			TargetIdentityKeySha256: make([]byte, 32),
		}
	}
	args := func(link *bridge.BridgeRuleLink) *sidecar.PageOverlayLinkArgs {
		return &sidecar.PageOverlayLinkArgs{
			NetworkId: sidecar.NewId(), SidecarId: sidecar.NewId(), ClientId: sidecar.NewId(), Link: link,
			Sign: func(request *sidecar.BridgeDelegationRequest) ([]byte, error) {
				return nil, sidecar.ErrBridgeDelegationRefused
			},
			Binding: func(ctx context.Context, clientId sidecar.Id) ([]byte, error) {
				return nil, sidecar.ErrPageOverlayUnavailable
			},
		}
	}
	for name, edit := range map[string]func(link *bridge.BridgeRuleLink){
		"a short client id":         func(link *bridge.BridgeRuleLink) { link.TargetClientId = []byte{1} },
		"a short sidecar id":        func(link *bridge.BridgeRuleLink) { link.TargetSidecarId = nil },
		"a short identity key hash": func(link *bridge.BridgeRuleLink) { link.TargetIdentityKeySha256 = make([]byte, 31) },
		"a share's":                 func(link *bridge.BridgeRuleLink) { link.ShareId = sidecar.NewId().Bytes() },
		"a short client key":        func(link *bridge.BridgeRuleLink) { link.TargetClientPublicKey = []byte{1} },
	} {
		link := whole()
		edit(link)
		if _, err := links.OpenLink(t.Context(), args(link), receive); !errors.Is(err, harnesslink.ErrLink) {
			t.Errorf("%s link: %v", name, err)
		}
	}
	host := &harnesslink.Host{Settings: device.MobileBridgeSettings(), Receive: receive}
	if _, err := host.NewBridgeLink(t.Context(), connect.NewId(), connect.NewId(), nil, nil); !errors.Is(err, harnesslink.ErrLink) {
		t.Errorf("a link with no generation: %v", err)
	}
	if _, err := host.NewBridgeLink(t.Context(), connect.NewId(), connect.NewId(), []netip.Prefix{}, nil); !errors.Is(err, harnesslink.ErrLink) {
		t.Errorf("a share's link: %v", err)
	}
	delegation := &bridge.WindowDelegation{
		NetworkId: sidecar.NewId().Bytes(), SubjectSidecarId: sidecar.NewId().Bytes(), WindowClientId: sidecar.NewId().Bytes(),
		TargetSidecarId: sidecar.NewId().Bytes(), WindowClientPublicKey: make([]byte, 32), NotAfterMs: time.Now().UnixMilli(),
	}
	request, err := harnesslink.DelegationRequest(delegation)
	if err != nil || string(request.TargetSidecarId.Bytes()) != string(delegation.TargetSidecarId) ||
		request.NotAfter.UnixMilli() != delegation.NotAfterMs {
		t.Errorf("a whole delegation reads as %+v: %v", request, err)
	}
	delegation.ShareId = sidecar.NewId().Bytes()
	if _, err := harnesslink.DelegationRequest(delegation); !errors.Is(err, sidecar.ErrBridgeDelegationRefused) {
		t.Errorf("a share's delegation: %v", err)
	}
	delegation.ShareId, delegation.TargetSidecarId = nil, []byte{1}
	if _, err := harnesslink.DelegationRequest(delegation); !errors.Is(err, sidecar.ErrBridgeDelegationRefused) {
		t.Errorf("a delegation with a short id: %v", err)
	}

	link := whole()
	linkArgs := args(link)
	opened, err := links.OpenLink(t.Context(), linkArgs, receive)
	if err != nil {
		t.Fatal(err)
	}
	clientId, country, known, _ := opened.Exit()
	if !known || country != "" || string(clientId.Bytes()) != string(link.TargetClientId) {
		t.Errorf("the link names %s, %q, %t", clientId, country, known)
	}
	if opened.ProvideMode() != connectprotocol.ProvideMode_Network || opened.Source() != connect.SourceId(connect.Id(linkArgs.ClientId)) {
		t.Error("the link is not the page's own, in the Network mode")
	}
	if opened.SendPacket(opened.Source(), opened.ProvideMode(), []byte{0x45}, 0) {
		t.Error("a link that cannot build took a packet")
	}
	opened.Close()
	opened.Close()
}

// connect's log, which tells of the panic of an opening that connect.HandleError ended.
type testOpeningPanicLog struct {
	connect.Logger
	told chan struct{}
}

func (self *testOpeningPanicLog) Warningf(format string, args ...any) {
	if strings.Contains(fmt.Sprintf(format, args...), "openReplica") {
		select {
		case self.told <- struct{}{}:
		default:
		}
	}
	self.Logger.Warningf(format, args...)
}

// A panic while the network's member replica opens ends that opening alone: the part stands until its close. Unguarded,
// it ended the page Worker's whole program, which nothing starts again.
func TestPageConnectOutlivesAnOpeningThatPanicked(t *testing.T) {
	installTestPageWebSocket(t)
	worker := testPageWorker(t)
	networkId := sidecar.NewId()
	testOpenNetwork(t, worker, networkId)
	local := worker.current().local
	// the opened network's own part gives its place to the test's
	for _, entry := range worker.current().components {
		if entry.name == pageConnectPartName {
			entry.component.Close()
		}
	}
	log := &testOpeningPanicLog{Logger: connect.DefaultLogger(), told: make(chan struct{}, 1)}
	connect.SetDefaultLogger(log)
	defer connect.SetDefaultLogger(nil)

	network := &pageNetwork{ctx: t.Context(), networkId: networkId, local: local}
	part, err := startPageConnect(network)
	if err != nil {
		t.Fatal(err)
	}
	defer part.Close()
	// no core behind the network, so the opening that the start asked for panics. It runs on this leg's one thread once
	// this goroutine waits
	network.local = nil
	<-log.told
}
