//go:build darwin

package sdk

// While this process provides a tunnel, connect binds its own sockets to the
// egress interface (SetEgressInterfaceIndex, IP_BOUND_IF on macOS), so an
// operator service never goes through the tunnel. A socket that takes the
// binding fails closed when the interface does not exist, and connects to the
// loopback server when the interface is the loopback; a plain dial ignores the
// binding and connects either way. So the reads of the claims documents
// (snHttpGet) and the hosted device's rpc dial (dialDeviceRpcWs) take it.
//
// The egress index is process-wide: these tests do not run in parallel, and
// each restores the index it found.

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/urnetwork/connect/v2026"
)

// An interface index no interface of this host has.
func operatorEgressMissingInterfaceIndex(t *testing.T) uint32 {
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	maxIndex := 0
	for _, iface := range interfaces {
		maxIndex = max(maxIndex, iface.Index)
	}
	return uint32(maxIndex + 1000)
}

func operatorEgressLoopbackIndex(t *testing.T) uint32 {
	loopback, err := net.InterfaceByName("lo0")
	if err != nil {
		t.Fatal(err)
	}
	return uint32(loopback.Index)
}

// Runs f with the ipv4 egress index set to index4, then restores the index.
func withOperatorEgressIndex(t *testing.T, index4 uint32, f func()) {
	previous4, previous6 := connect.EgressInterfaceIndex()
	connect.SetEgressInterfaceIndex(index4, 0)
	defer connect.SetEgressInterfaceIndex(previous4, previous6)
	f()
}

func TestSnHttpGetTakesTheEgressBinding(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("{}"))
	}))
	defer server.Close()

	withOperatorEgressIndex(t, operatorEgressMissingInterfaceIndex(t), func() {
		_, err := snHttpGet(t.Context(), server.URL+"/", "the payout artifact")
		if err == nil || !strings.Contains(err.Error(), "egress interface") {
			t.Fatalf("bound to an interface that does not exist, the read ended with %v, want the binding's refusal", err)
		}
		// the control: a plain client, as snHttpGet had, ignores the binding
		res, err := (&http.Client{Timeout: 10 * time.Second}).Get(server.URL + "/")
		if err != nil {
			t.Fatalf("a plain client failed under the binding: %v", err)
		}
		res.Body.Close()
	})

	withOperatorEgressIndex(t, operatorEgressLoopbackIndex(t), func() {
		raw, err := snHttpGet(t.Context(), server.URL+"/", "the payout artifact")
		if err != nil || string(raw) != "{}" {
			t.Fatalf("bound to the loopback interface: %q, %v", raw, err)
		}
	})
}

func TestDialDeviceRpcWsTakesTheEgressBinding(t *testing.T) {
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		conn.Close()
	}))
	defer server.Close()

	settings := defaultDeviceRpcSettings()
	settings.EnableH1Plus = false
	settings.RpcConnectTimeout = 5 * time.Second

	withOperatorEgressIndex(t, operatorEgressMissingInterfaceIndex(t), func() {
		ws, err := dialDeviceRpcWs(t.Context(), server.URL, "synthetic-proxy-id", settings)
		if err == nil {
			ws.Close()
			t.Fatal("bound to an interface that does not exist, the proxy host's dial connected")
		}
		if !strings.Contains(err.Error(), "egress interface") {
			t.Fatalf("bound to an interface that does not exist, the dial ended with %v, want the binding's refusal", err)
		}
	})

	withOperatorEgressIndex(t, operatorEgressLoopbackIndex(t), func() {
		ws, err := dialDeviceRpcWs(t.Context(), server.URL, "synthetic-proxy-id", settings)
		if err != nil {
			t.Fatalf("bound to the loopback interface: %v", err)
		}
		ws.Close()
	})
}
