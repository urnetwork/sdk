//go:build !js

package sdk

import (
	"net/http"

	"github.com/urnetwork/connect/v2026"
)

// snHttpClient is snHttpGet's client. Its documents come from the operator's
// api host, and an operator service never goes through this process's tunnel
// (connect CODESTYLE.md, "Operator services are excluded from the tunnel"), so
// it dials through connect's dialer, not the default transport's: while this
// process provides a tunnel, the socket is bound to the egress interface
// (SetEgressInterfaceIndex) and the name resolves in-process (connect egress.go,
// egress_dial.go); otherwise the dial is an ordinary one. release closes the
// transport's idle connections once the read is done.
func snHttpClient() (client *http.Client, release func()) {
	return snHttpClientWithSettings(connect.DefaultConnectSettings())
}

func snHttpClientWithSettings(connectSettings *connect.ConnectSettings) (client *http.Client, release func()) {
	transport := &http.Transport{
		DialContext:         connectSettings.DialContext,
		TLSHandshakeTimeout: connectSettings.TlsTimeout,
		// a custom dialer turns HTTP/2 off unless asked for, and the default
		// transport this replaces used it
		ForceAttemptHTTP2: true,
	}
	client = &http.Client{
		Transport: transport,
		Timeout:   snArtifactFetchTimeout,
	}
	return client, transport.CloseIdleConnections
}
