//go:build js && wasm && sidecar_page

// The main on the sidecar_page leg, ur.io's page Worker's from M13a (DESIGN §18.10, owner decisions 794 and 816): the
// apps' leg of the root, its compute families, the full connect client and the storage service among it
// (leg_page_store_js.go). The Sidecar is the apps' NewSidecar, its compute components constructed as it
// starts (compute_sidecar.go). It takes no host component: the Harness's joins at first use (compute_js.go), and its
// network's sockets are sockets_js.go's.
//
// URnetwork's own hosts it reaches over HTTPS as the sidecar_http leg does (DESIGN-COMPUTE §7.5): api through the
// browser's fetch, net/http's js transport, since connect's client strategy dials sockets a page cannot open. Everything
// else goes over C4: the connect part (connect_js.go) puts the browser's WebSocket under the network's connections and
// sets the platform, a quick burner's too, whose mailbox on Community only evs/store reaches (D-SOCK-18). Where no part
// set one the network keeps this file's platform, which opens no client generation: nothing falls back to a socket.
//
// The network signs, seals and opens nothing until an answer named the browser's TLS group X25519MLKEM768 (§18.8's tls
// row; owner decision 821's answer 4): newPageSidecar puts the network's gate (sidecarworker's TlsGroupGate) under
// api's transport, which every service client of the Sidecar sends by, the compute broker's among them
// (SidecarComputePlatform), and holds the client generation and C4's carrier behind it. The browser's fetch carries both Sidecar service requests and connect's out-of-band control
// and egress mint requests through that transport. A browser hides WebSocket upgrade headers, so the carrier
// waits for a verified fetch response before opening.

package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"syscall/js"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/filedoc"
	"github.com/urnetwork/sidecar/timezone"
	"github.com/urnetwork/sidecar/urhelp"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// The leg this main was built for, as the boot test reads it.
const pageLegName = "sidecar_page"

var (
	// What a client generation answers where no part set a platform.
	errPageNoCarrier = errors.New("this network has no carrier for a client generation")
	// A platform a part set that does not carry api's requests, which a page sends only by its fetch.
	errPageNoApiTransport = errors.New("this network's platform carries no api transport")
)

// The session text a browser keeps of its own (SessionSettings.LocalCopyByteCount): 128 MiB and not a computer's 512,
// since a browser lets go of all that a site keeps once it is too much, the search index and the person's sign-in too.
const pageSessionCopyByteCount = 128 * 1024 * 1024

// This leg's settings: the root's defaults, which are the apps' connect legs', with the pass at §5.9's wasm cost, as an
// app's host adjusts its own (settings_pass_wasm.go), since js/wasm runs one thread in a Worker's working set, and less
// of the sessions' text kept.
func newPageSettings() *sidecar.SidecarSettings {
	settings := sidecar.DefaultSidecarSettings()
	settings.KeychainSettings.ApplyWasmPassCost()
	settings.Session.LocalCopyByteCount = min(settings.Session.LocalCopyByteCount, pageSessionCopyByteCount)
	// a person who has ur.io alone gives their network its time zone with the browser's (CO-265)
	settings.DeviceTimeZone = timezone.Device
	// the picker says of a local model that the person's computers run it (DESIGN-COMPUTE §40.16)
	infer := *settings.Infer
	infer.BrowserTab = true
	settings.Infer = &infer
	// the page's agents read the help that ur's daemon gives its own (sidecar DESIGN-COMPUTE.md section 7.11, CO-257)
	settings.Harness.CommandText = urhelp.AgentText
	// the page's launches, as every app's: once the server sells a cloud computer and the signed policy pins its image
	settings.Enclave.Client.Provision = sidecar.EnclaveBrokerProvision
	applyPageComputePolicyOrigin(settings, pageWorkerOrigin())
	return settings
}

// Where the key origin serves the signed compute policy and its freshness tickets: ur.io's own path for them
// (DESIGN-COMPUTE §5.4's Distribution; mmm's nginx.conf.j2), over the same files.
const pageComputePolicyPath = "/compute/policy/v1"

// The origin this Worker's script came from, the key origin's, or "" where the program runs under none, as a test in
// Node does. https alone, as a policy's serving path is.
func pageWorkerOrigin() string {
	location := js.Global().Get("location")
	if location.Type() != js.TypeObject {
		return ""
	}
	origin := location.Get("origin")
	if origin.Type() != js.TypeString || !strings.HasPrefix(origin.String(), "https://") {
		return ""
	}
	return origin.String()
}

// Has the network fetch the compute policy and its tickets from origin, the Worker's own: a policy that turns a plan or a
// provider off, or takes the place of one that ran out, then reaches a page as it reaches every device. The key origin's
// policy names no other host that serves them, ur.io among them, so the browser refuses the apps' path (§18.8). What
// arrives is trusted by its signature alone. "" leaves settings as they are.
func applyPageComputePolicyOrigin(settings *sidecar.SidecarSettings, origin string) {
	if origin == "" {
		return
	}
	attest := sidecar.DefaultAttestSettings()
	if settings.Attest != nil {
		copied := *settings.Attest
		attest = &copied
	}
	attest.FetchBaseUrls = []string{origin + pageComputePolicyPath}
	settings.Attest = attest
}

// The network's Sidecar on host, the apps' NewSidecar with no host component, on the platform a part configured or
// else this leg's own, behind the network's TLS group gate (the file's comment), which the Worker's operations take
// too. settings.Connect becomes a copy that holds the gate, so the connect settings it named are left as they were.
func newPageSidecar(ctx context.Context, host sidecar.SidecarHost, settings *sidecar.SidecarSettings) (*sidecar.Sidecar, *sidecarworker.TlsGroupGate, error) {
	if settings == nil || settings.Connect == nil {
		return nil, nil, errPageNoApiTransport
	}
	var platform sidecar.SidecarApiPlatform = pageFetchPlatform{}
	if settings.Connect.Platform != nil {
		var ok bool
		if platform, ok = settings.Connect.Platform.(sidecar.SidecarApiPlatform); !ok {
			return nil, nil, errPageNoApiTransport
		}
	}
	transport := platform.ApiTransport()
	if transport == nil {
		return nil, nil, errPageNoApiTransport
	}
	gate, err := sidecarworker.NewTlsGroupGate(ctx, &sidecarworker.TlsGroupArgs{
		ApiUrl:      settings.ApiUrl,
		ServiceUrls: pageTlsGroupServiceUrls(settings),
		Transport:   transport,
	})
	if err != nil {
		return nil, nil, err
	}
	connectSettings := *settings.Connect
	gatedTransport := gate.Transport(transport)
	connectSettings.Platform = &pageTlsGroupPlatform{platform: platform, transport: gatedTransport, gate: gate}
	if strategySettings := connectSettings.ClientStrategySettings; strategySettings != nil {
		gated := *strategySettings
		gated.BrowserHttpTransport = gatedTransport
		if strategySettings.WebSocketCarrier != nil {
			gated.WebSocketCarrier = &pageTlsGroupCarrier{carrier: strategySettings.WebSocketCarrier, gate: gate}
		}
		connectSettings.ClientStrategySettings = &gated
	}
	settings.Connect = &connectSettings
	settings.FileDocuments = filedoc.NewTools(nil)
	local, err := sidecar.NewSidecar(ctx, host, nil, settings)
	if err != nil {
		return nil, nil, err
	}
	if err := setPageSkills(local); err != nil {
		local.Close()
		return nil, nil, err
	}
	return local, gate, nil
}

// Puts the compute broker's base url in settings, a copy of their inference settings taking it: the Harness's remote
// models, BAL and web search reach the broker through the gate (pageTlsGroupPlatform's ComputeTransport). Empty leaves
// every remote model, enclave and web search unavailable while local inference runs on.
func applyPageComputeUrl(settings *sidecar.SidecarSettings, computeUrl string) {
	infer := sidecar.DefaultInferSettings()
	if settings.Infer != nil {
		copied := *settings.Infer
		infer = &copied
	}
	infer.ComputeServiceUrl = computeUrl
	settings.Infer = infer
}

// The hosts besides api whose answers the gate reads: the network's services, and the compute broker, which the
// Harness's remote models, BAL and web search reach by the same fetch (pageTlsGroupPlatform's ComputeTransport).
func pageTlsGroupServiceUrls(settings *sidecar.SidecarSettings) []string {
	urls := []string{settings.AuthUrl, settings.EvsUrl, settings.GkmUrl, settings.SocketsUrl, settings.DnsUrl}
	if settings.Infer != nil && settings.Infer.ComputeServiceUrl != "" {
		urls = append(urls, settings.Infer.ComputeServiceUrl)
	}
	return urls
}

// The page leg's platform where no part set one: api over the browser's fetch, and no client generation.
type pageFetchPlatform struct{}

var _ sidecar.SidecarApiPlatform = pageFetchPlatform{}

// The browser's fetch, read at each request, as the sidecar_http leg's SidecarApi reaches api.
func (self pageFetchPlatform) ApiTransport() http.RoundTripper {
	return newPageFetchTransport(defaultPageFetchSettings())
}

// Refuses: no part put a carrier under this network's connections.
func (self pageFetchPlatform) OpenClient(ctx context.Context, args *sidecar.SidecarPlatformClientArgs) (*sidecar.SidecarPlatformClient, error) {
	return nil, errPageNoCarrier
}

// A platform behind the network's TLS group gate: api through the gate's transport, and a client generation opened
// only once the gate has read X25519MLKEM768.
type pageTlsGroupPlatform struct {
	platform  sidecar.SidecarApiPlatform
	transport http.RoundTripper
	gate      *sidecarworker.TlsGroupGate
}

var _ sidecar.SidecarApiPlatform = (*pageTlsGroupPlatform)(nil)
var _ sidecar.SidecarComputePlatform = (*pageTlsGroupPlatform)(nil)

// See SidecarApiPlatform: the browser's fetch behind the gate.
func (self *pageTlsGroupPlatform) ApiTransport() http.RoundTripper {
	return self.transport
}

// See SidecarComputePlatform: the same fetch behind the gate, so the compute service client signs nothing for the
// broker before an answer named X25519MLKEM768, and the broker's answers are read as api's are.
func (self *pageTlsGroupPlatform) ComputeTransport() http.RoundTripper {
	return self.transport
}

// See SidecarPlatform: the platform's own client, once the gate has read X25519MLKEM768.
func (self *pageTlsGroupPlatform) OpenClient(ctx context.Context, args *sidecar.SidecarPlatformClientArgs) (*sidecar.SidecarPlatformClient, error) {
	if err := self.gate.Ready(ctx); err != nil {
		return nil, err
	}
	return self.platform.OpenClient(ctx, args)
}

// C4's carrier behind the network's TLS group gate: a browser shows a page no header of a WebSocket's upgrade, so a
// connection opens only once a fetch's answer named X25519MLKEM768, and none opens once one named another group.
type pageTlsGroupCarrier struct {
	carrier connect.WebSocketCarrier
	gate    *sidecarworker.TlsGroupGate
}

var _ connect.WebSocketCarrier = (*pageTlsGroupCarrier)(nil)

// See connect.WebSocketCarrier: the carrier's own, once the gate has read X25519MLKEM768.
func (self *pageTlsGroupCarrier) DialWebSocket(ctx context.Context, target string) (connect.H1MessageConn, error) {
	endpoint, err := url.Parse(target)
	if err != nil || endpoint.Scheme != "wss" || endpoint.Hostname() == "" || endpoint.User != nil {
		return nil, sidecarworker.ErrTlsGroupUnread
	}
	if err := self.gate.Ready(ctx); err != nil {
		return nil, err
	}
	return self.carrier.DialWebSocket(ctx, target)
}
