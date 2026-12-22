//go:build sidecar_testhooks && linux && !android && !sdk_mobile_bind && !ios_extension && !sidecar_http

package sdk

import (
	"context"
	"testing"
)

// A desktop app over settings' daemon on networkId, chosen before the first status read as OpenDesktopSidecar chooses the
// signed-in device's. A test's daemon hosts a sidecar no app of the test signed in for.
func NewSidecarRemoteOnNetworkForTest(t testing.TB, settings *SidecarSettings, networkId *Id) *Sidecar {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarRemoteOnNetworkForTest runs only in a test binary")
	}
	if networkId == nil {
		t.Fatal("a desktop app needs the network it signed in to")
	}
	app, err := newSidecarRemote(context.Background(), nil, settings, &sidecarRemoteOptions{menuNetworkId: networkId})
	if err != nil {
		t.Fatalf("open the desktop app on its network: %v", err)
	}
	t.Cleanup(app.Close)
	return app
}
