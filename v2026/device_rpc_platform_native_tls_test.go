//go:build !js

package sdk

// The native dial of a hosted device's rpc holds the platform's own proxy
// hosts to TLS 1.3, and keeps Go's floor, TLS 1.2, for another operator's
// (deviceRpcWsTlsConfig).

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A proxy host of the platform's own, a name under bringyour.com or
// ur.network, is dialed with TLS 1.3 at least; any other host, an address or
// a name that only ends like one of them, with Go's floor.
func TestDeviceRpcWsTlsConfigHoldsPlatformNamesToTls13(t *testing.T) {
	cases := []struct {
		proxyHost  string
		minVersion uint16
	}{
		{proxyHost: "proxy-a.crisp.bringyour.com", minVersion: tls.VersionTLS13},
		{proxyHost: "API.BringYour.com.", minVersion: tls.VersionTLS13},
		{proxyHost: "bringyour.com", minVersion: tls.VersionTLS13},
		{proxyHost: "proxy-a.ur.network", minVersion: tls.VersionTLS13},
		{proxyHost: "proxy-a.operator.example", minVersion: tls.VersionTLS12},
		{proxyHost: "notbringyour.com", minVersion: tls.VersionTLS12},
		{proxyHost: "bringyour.com.operator.example", minVersion: tls.VersionTLS12},
		{proxyHost: "127.0.0.1", minVersion: tls.VersionTLS12},
		{proxyHost: "", minVersion: tls.VersionTLS12},
	}
	for _, c := range cases {
		if minVersion := deviceRpcWsTlsConfig(c.proxyHost).MinVersion; minVersion != c.minVersion {
			t.Errorf("%q: oldest version %#x, want %#x", c.proxyHost, minVersion, c.minVersion)
		}
	}
}

// A proxy host of another operator that speaks nothing newer than TLS 1.2 is
// not refused for its version: the dial completes TLS 1.2 and fails only on
// its certificate, which no root trusts here. Before the change every proxy
// host was held to TLS 1.3 and the dial ended at its version.
func TestDialDeviceRpcWsKeepsGoFloorForAnotherOperatorsHost(t *testing.T) {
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
		t.Fatal("the dial completed without a trusted certificate")
	}
	if strings.Contains(err.Error(), "protocol version") {
		t.Fatalf("the dial was refused for its version: %v", err)
	}
	var unknownAuthorityErr *tls.CertificateVerificationError
	if !errors.As(err, &unknownAuthorityErr) {
		t.Fatalf("the dial failed with %v, want a refusal of its certificate", err)
	}
}
