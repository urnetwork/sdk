//go:build !js

package sdk

// The native dial of a hosted device's rpc offers TLS 1.3 only
// (device_rpc_platform_native.go), as every dial to the platform's servers.

import (
	"context"
	"crypto/tls"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A proxy host that speaks nothing newer than TLS 1.2 is refused for its
// version, at its first answer, before its certificate is read. Before the
// change the dial took TLS 1.2 and failed only on the certificate.
func TestDialDeviceRpcWsTakesTls13Only(t *testing.T) {
	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.TLS = &tls.Config{MaxVersion: tls.VersionTLS12}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	settings := defaultDeviceRpcSettings()
	settings.RpcConnectTimeout = 5 * time.Second
	ws, err := dialDeviceRpcWs(ctx, server.URL, "synthetic-proxy-id", settings)
	if err == nil {
		ws.Close()
		t.Fatal("the dial completed over TLS 1.2")
	}
	if !strings.Contains(err.Error(), "protocol version") {
		t.Fatalf("the dial failed with %v, want a refusal of its version", err)
	}
}
