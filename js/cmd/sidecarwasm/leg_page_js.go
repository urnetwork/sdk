//go:build js && wasm && sidecar_page

// The main on the sidecar_page leg, ur.io's page Worker's from M13a (DESIGN §18.10, owner decision 794): the apps' leg
// of the root, its compute families and the full connect client among it, with the server engines' hosts left out
// (host_*.go carries !sidecar_page). The Sidecar is the apps' NewSidecar, its compute components constructed as it
// starts (compute_sidecar.go). It takes no host component: the Harness's joins at first use (compute_js.go).
//
// URnetwork's own hosts it reaches over HTTPS as the sidecar_http leg does (DESIGN-COMPUTE §7.5): api through the
// browser's fetch, net/http's js transport, since connect's client strategy dials sockets a page cannot open. Everything
// else goes over C4: the connect part (connect_js.go) puts the browser's WebSocket under the network's connections and
// sets the platform. A quick burner takes no part, so it keeps this file's platform, which opens no client generation:
// it makes no connection to the platform, and nothing falls back to a socket.

package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/urnetwork/sidecar"
)

// The leg this main was built for, as the boot test reads it.
const pageLegName = "sidecar_page"

// What a client generation answers where no part set a platform: a quick burner's.
var errPageNoCarrier = errors.New("this network has no carrier for a client generation")

// This leg's settings: the root's defaults, which are the apps' connect legs', with the pass at §5.9's wasm cost, as an
// app's host adjusts its own (settings_pass_wasm.go), since js/wasm runs one thread in a Worker's working set.
func newPageSettings() *sidecar.SidecarSettings {
	settings := sidecar.DefaultSidecarSettings()
	settings.KeychainSettings.ApplyWasmPassCost()
	return settings
}

// The network's Sidecar on host, the apps' NewSidecar with no host component, on the platform a part configured or
// else this leg's own.
func newPageSidecar(ctx context.Context, host sidecar.SidecarHost, settings *sidecar.SidecarSettings) (*sidecar.Sidecar, error) {
	if settings.Connect.Platform == nil {
		settings.Connect.Platform = pageFetchPlatform{}
	}
	return sidecar.NewSidecar(ctx, host, nil, settings)
}

// The page leg's platform where no part set one: api over the browser's fetch, and no client generation.
type pageFetchPlatform struct{}

var _ sidecar.SidecarApiPlatform = pageFetchPlatform{}

// The browser's fetch, read at each request, as the sidecar_http leg's SidecarApi reaches api.
func (self pageFetchPlatform) ApiTransport() http.RoundTripper {
	return pageFetchTransport{}
}

// Refuses: no part put a carrier under this network's connections.
func (self pageFetchPlatform) OpenClient(ctx context.Context, args *sidecar.SidecarPlatformClientArgs) (*sidecar.SidecarPlatformClient, error) {
	return nil, errPageNoCarrier
}

// net/http's default transport, which on js carries no custom dialer and so goes out as one fetch.
type pageFetchTransport struct{}

// One request, through the default transport as it stands now.
func (self pageFetchTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return http.DefaultTransport.RoundTrip(request)
}
