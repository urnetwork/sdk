//go:build !js

package sdk

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/gorilla/websocket"
	"github.com/urnetwork/connect/v2026"
)

// Native callers can safely perform synchronous rpc reads and writes; keeping
// the live service available also preserves cross-remote state visibility.
const platformDeviceRpcBrowserStateOnly = false

// dialDeviceRpcWs opens the proxy-host binary message carrier. Native auth is
// the signed proxy id in Authorization. An enabled cohort prefers FramerXl and
// falls back to a fresh Gorilla WebSocket on capability failure. No auth frame
// is needed after101, so the mux starts immediately. A bare host defaults to wss.
func dialDeviceRpcWs(ctx context.Context, proxyUrl string, signedProxyId string, settings *deviceRpcSettings) (deviceRpcWs, error) {
	s, err := deviceRpcUrl(proxyUrl, signedProxyId)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	// Native clients can use a header, keeping bearer credentials out of
	// request targets and intermediary access logs. Browser URLs retain the
	// existing query form because their WebSocket API cannot set headers.
	u.RawQuery = ""
	header := http.Header{"Authorization": []string{"Bearer " + signedProxyId}}

	dialer := &websocket.Dialer{
		HandshakeTimeout: settings.RpcConnectTimeout,
		NetDialContext:   deviceRpcProxyHostConnectSettings(settings).DialContext,
	}
	if u.Scheme == "wss" {
		dialer.TLSClientConfig = deviceRpcWsTlsConfig(u.Hostname())
	}

	carrier, err := connect.DialH1Messages(ctx, u.String(), header, dialer, connect.H1FramerXlProtocol, int(settings.maxFrameBytes()), settings.EnableH1Plus, settings.H1PlusStats)
	if err != nil {
		return nil, err
	}
	ws := carrier.(deviceRpcWs)
	// clear any handshake deadlines; the mux manages its own
	ws.SetWriteDeadline(time.Time{})
	ws.SetReadDeadline(time.Time{})
	return ws, nil
}

// The dial of the proxy host. The proxy host is an operator service, which
// never goes through this process's tunnel (connect CODESTYLE.md, "Operator
// services are excluded from the tunnel"), so the socket comes from connect's
// dialer: while this process provides a tunnel it is bound to the egress
// interface (SetEgressInterfaceIndex) and the name resolves in-process (connect
// egress.go, egress_dial.go); otherwise the dial is an ordinary one. The
// connect timeout and keepalive are the rpc's own.
func deviceRpcProxyHostConnectSettings(settings *deviceRpcSettings) *connect.ConnectSettings {
	connectSettings := connect.DefaultConnectSettings()
	connectSettings.ConnectTimeout = settings.RpcConnectTimeout
	// as in the plain dialer this replaced; the keepalive config is enabled,
	// which leaves the plain interval unused anyway
	connectSettings.KeepAliveTimeout = 0
	connectSettings.KeepAliveConfig = deviceRpcKeepAliveConfig(settings)
	return connectSettings
}

// interface assertion is here (native) because the js build has no gorilla type
var _ deviceRpcWs = (*websocket.Conn)(nil)
