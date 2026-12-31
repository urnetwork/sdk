//go:build !js

package sdk

// The claims documents (snHttpGet) and the hosted device's rpc
// (dialDeviceRpcWs) are read from operator hosts, so their sockets come from
// connect's dialer, which binds each one to the egress interface while this
// process provides a tunnel. The settings' DialControl runs on each socket
// that dialer creates, beside the egress binding (connect egress.go
// egressDialer); a plain dialer never runs it.

import (
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Records the address of each socket connect's dialer creates.
type operatorEgressDialRecorder struct {
	stateLock sync.Mutex
	addresses []string
}

func (self *operatorEgressDialRecorder) control(network string, address string, c syscall.RawConn) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addresses = append(self.addresses, address)
	return nil
}

func (self *operatorEgressDialRecorder) dialed(address string) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Contains(self.addresses, address)
}

// snHttpGet's client dials the document's host through connect's dialer, not
// the default transport's, and still reads the document and its status.
func TestSnHttpClientDialsThroughConnectsEgressDialer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.Error(w, "No payout artifact has this hash.", http.StatusNotFound)
			return
		}
		w.Write([]byte("{}"))
	}))
	defer server.Close()

	recorder := &operatorEgressDialRecorder{}
	connectSettings := connect.DefaultConnectSettings()
	connectSettings.DialControl = recorder.control
	client, release := snHttpClientWithSettings(connectSettings)
	defer release()

	if client.Timeout != snArtifactFetchTimeout {
		t.Fatalf("timeout %s, want %s", client.Timeout, snArtifactFetchTimeout)
	}
	raw, err := snHttpGetWithClient(t.Context(), client, server.URL+"/", "the payout artifact")
	if err != nil || string(raw) != "{}" {
		t.Fatalf("200: %q, %v", raw, err)
	}
	if !recorder.dialed(server.Listener.Addr().String()) {
		t.Fatalf("the read of %s did not dial through connect's dialer (its dials: %v)", server.URL, recorder.addresses)
	}
	if _, err := snHttpGetWithClient(t.Context(), client, server.URL+"/missing", "the payout artifact"); !snHttpNotFound(err) || err.Error() != "http 404 fetching the payout artifact" {
		t.Fatalf("404: %v", err)
	}
}

// The proxy host's dial is connect's dialer with the rpc's own connect
// timeout and keepalive.
func TestDeviceRpcProxyHostDialsThroughConnectsEgressDialer(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()

	settings := defaultDeviceRpcSettings()
	settings.RpcConnectTimeout = 7 * time.Second
	connectSettings := deviceRpcProxyHostConnectSettings(settings)
	if connectSettings.ConnectTimeout != settings.RpcConnectTimeout {
		t.Fatalf("connect timeout %s, want the rpc's %s", connectSettings.ConnectTimeout, settings.RpcConnectTimeout)
	}
	if connectSettings.KeepAliveConfig != deviceRpcKeepAliveConfig(settings) {
		t.Fatalf("keepalive %+v, want the rpc's %+v", connectSettings.KeepAliveConfig, deviceRpcKeepAliveConfig(settings))
	}

	recorder := &operatorEgressDialRecorder{}
	connectSettings.DialControl = recorder.control
	conn, err := connectSettings.DialContext(t.Context(), "tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if !recorder.dialed(listener.Addr().String()) {
		t.Fatalf("the proxy host's dial did not go through connect's dialer (its dials: %v)", recorder.addresses)
	}
}
