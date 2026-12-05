package sdk

// The local device rpc's tls takes TLS 1.3 only on both ends
// (device_rpc_transport.go): the app and its tunnel process are both this sdk.

import (
	"crypto/tls"
	"net"
	"strings"
	"testing"
	"time"
)

// Runs one handshake between a server of serverConfig and a client of
// clientConfig over a pipe. The client's view of the connection and its error,
// and the server's error.
func exchangeTestDeviceRpcTls(serverConfig *tls.Config, clientConfig *tls.Config) (tls.ConnectionState, error, error) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()
	deadline := time.Now().Add(10 * time.Second)
	serverConn.SetDeadline(deadline)
	clientConn.SetDeadline(deadline)
	serverErrs := make(chan error, 1)
	go func() {
		tlsServerConn := tls.Server(serverConn, serverConfig)
		err := tlsServerConn.Handshake()
		if err != nil {
			serverConn.Close()
		}
		serverErrs <- err
	}()
	tlsClientConn := tls.Client(clientConn, clientConfig)
	clientErr := tlsClientConn.Handshake()
	if clientErr != nil {
		clientConn.Close()
	}
	serverErr := <-serverErrs
	return tlsClientConn.ConnectionState(), clientErr, serverErr
}

// The pinned client and server of the local device rpc negotiate TLS 1.3 with
// each other; the server refuses a client of TLS 1.2 at most, and the client
// refuses a server of TLS 1.2 at most, each for its version. Before the change
// both took TLS 1.2.
func TestDeviceRpcTlsTakesTls13Only(t *testing.T) {
	keyMaterial, err := GenerateDeviceRpcKeyMaterial()
	if err != nil {
		t.Fatal(err)
	}
	settings := defaultDeviceRpcSettings()
	newServerConfig := func() *tls.Config {
		config, err := serverTlsConfig(settings.logger(), keyMaterial.GetServerPem(), keyMaterial.GetClientCertPem())
		if err != nil {
			t.Fatal(err)
		}
		return config
	}
	newClientConfig := func() *tls.Config {
		config, err := clientTlsConfig(settings.logger(), keyMaterial.GetServerCertPem(), keyMaterial.GetClientPem())
		if err != nil {
			t.Fatal(err)
		}
		return config
	}

	state, clientErr, serverErr := exchangeTestDeviceRpcTls(newServerConfig(), newClientConfig())
	if clientErr != nil || serverErr != nil {
		t.Fatalf("the pinned ends failed: client %v, server %v", clientErr, serverErr)
	}
	if state.Version != tls.VersionTLS13 {
		t.Fatalf("the pinned ends negotiated %#x", state.Version)
	}

	tls12ClientConfig := newClientConfig()
	tls12ClientConfig.MinVersion = 0
	tls12ClientConfig.MaxVersion = tls.VersionTLS12
	_, clientErr, serverErr = exchangeTestDeviceRpcTls(newServerConfig(), tls12ClientConfig)
	if clientErr == nil || serverErr == nil || !strings.Contains(serverErr.Error(), "unsupported versions") {
		t.Fatalf("a TLS 1.2 client: client %v, server %v; want the server to refuse its version", clientErr, serverErr)
	}

	tls12ServerConfig := newServerConfig()
	tls12ServerConfig.MinVersion = 0
	tls12ServerConfig.MaxVersion = tls.VersionTLS12
	_, clientErr, _ = exchangeTestDeviceRpcTls(tls12ServerConfig, newClientConfig())
	if clientErr == nil || !strings.Contains(clientErr.Error(), "protocol version") {
		t.Fatalf("a TLS 1.2 server: client %v; want a refusal of its version", clientErr)
	}
}
