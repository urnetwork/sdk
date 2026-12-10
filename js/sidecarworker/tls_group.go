//go:build sidecar_http || sidecar_page || !js

// The gate on the browser's TLS group (§18.8's tls row; owner decision 821's answer 4; D-PROTO-29): a browser
// negotiates its own TLS, which a page cannot see, so the lb names the group of each connection it ended in the
// Sidecar-Tls-Group header of each answer (warp's lb, which exposes it to the key origin by CORS), and the page Worker
// signs, seals and opens nothing until it has read X25519MLKEM768 there. Where an answer names another group the
// browser offers no ML-KEM key exchange, and the page asks the person to update the browser.
//
//	probe     the first request waits for one probe, a GET of api's public /hello carrying no token, no proof and no
//	          body, so nothing signed or sealed leaves before the group is read; whatever its status, its answer's
//	          group makes the gate ready or weak, and an answer naming none, or no answer, leaves it unread for the
//	          next request to probe again
//	answers   each answer from the network's own hosts is read as it arrives: X25519MLKEM768 passes, another group
//	          makes the gate weak and the answer is dropped unopened, and an answer naming none is dropped too; an
//	          answer from another origin, a host no lb of the network's ends, carries no group and is not read
//	list      the header is read as a list, since a browser's fetch joins repeated lines with commas: every group it
//	          names must be X25519MLKEM768, by its name or by the codepoint nginx prints for it, and empty elements
//	          name none
//	requests  a request through the gate's transport waits for the gate before it leaves, and is refused once weak
//	weak      for the gate's life: a browser does not offer ML-KEM again while its Worker runs, and the next Worker
//	          reads anew
//
// The Worker's operations wait for the gate too (worker.go), and the page leg holds its client generation and its C4
// carrier behind it (sdk/js/cmd/sidecarwasm's leg_page_js.go). A native leg's own TLS refuses another group itself
// (§6.9), so nothing there takes a gate.
//
// Safe for concurrent use.

package sidecarworker

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"
)

// The header the lb names its TLS group in, and the one group a page Worker takes. Format values: warp's lb writes the
// header from nginx's $ssl_curve, which names a group as OpenSSL does, and sends none over plain http.
const (
	TlsGroupHeader   = "Sidecar-Tls-Group"
	TlsGroupRequired = "X25519MLKEM768"
)

// X25519MLKEM768's codepoint (IANA's TLS Supported Groups, 4588) as nginx's $ssl_curve prints a group OpenSSL has no
// NID for, "0x%04x", which may be how an lb on OpenSSL 3.5 names it: the same group, so the gate takes it too.
const tlsGroupRequiredCodepoint = "0x11ec"

// api's public path the probe reads, which takes no token (server's route_authz.go: GET /hello).
const tlsGroupProbePath = "/hello"

var (
	// An answer named another TLS group than X25519MLKEM768: the browser offers no ML-KEM key exchange, so the person
	// updates it.
	ErrTlsGroupWeak = errors.New("the browser's TLS has no ML-KEM key exchange: update the browser")
	// No answer has named the TLS group yet: the probe failed or its answer named none, or an answer from the
	// network's hosts named none.
	ErrTlsGroupUnread = errors.New("no answer named the browser's TLS group")
)

// What the gate is bounded by.
type TlsGroupSettings struct {
	// How long one probe may take before it answers unread: 30 s, as long as one api round trip on a slow link; the
	// next request or operation probes again. Non-positive bounds it by the gate's context alone.
	ProbeTimeout time.Duration
}

// The defaults.
func DefaultTlsGroupSettings() *TlsGroupSettings {
	return &TlsGroupSettings{
		ProbeTimeout: 30 * time.Second,
	}
}

// What a gate reads.
type TlsGroupArgs struct {
	// api's url: the probe GETs its /hello, and its origin's answers are read.
	ApiUrl string
	// The network's other service urls, auth's, evs', gkm's, sockets' and dns', whose origins' answers are read too.
	// An empty one is left out.
	ServiceUrls []string
	// What the probe goes through: the browser's fetch. Required.
	Transport http.RoundTripper
	// Nil is the defaults.
	Settings *TlsGroupSettings
}

// What the gate has read.
type tlsGroupState int

const (
	// no answer has named the group
	tlsGroupUnread tlsGroupState = iota
	// an answer named X25519MLKEM768, and none another group
	tlsGroupReady
	// an answer named another group
	tlsGroupWeak
)

// The gate on the browser's TLS group (the file's comment).
type TlsGroupGate struct {
	ctx       context.Context
	probeUrl  string
	origins   map[string]bool
	transport http.RoundTripper
	settings  *TlsGroupSettings

	stateLock sync.Mutex
	state     tlsGroupState
	// the probe in flight, nil for none
	probe *tlsGroupProbe
}

// One probe: done closes once it has answered, err what it answered where it read no group.
type tlsGroupProbe struct {
	done chan struct{}
	err  error
}

// A gate on args, its probes ending with ctx. Refuses args without an absolute api url or a transport, or with a
// service url that cannot attest a TLS connection.
func NewTlsGroupGate(ctx context.Context, args *TlsGroupArgs) (*TlsGroupGate, error) {
	if args == nil || args.Transport == nil {
		return nil, errors.New("a TLS group gate needs api's url and a transport")
	}
	apiOrigin, ok := tlsGroupOrigin(args.ApiUrl)
	if !ok {
		return nil, errors.New("a TLS group gate needs api's HTTPS url")
	}
	origins := map[string]bool{apiOrigin: true}
	for _, serviceUrl := range args.ServiceUrls {
		if serviceUrl == "" {
			continue
		}
		origin, ok := tlsGroupOrigin(serviceUrl)
		if !ok {
			return nil, fmt.Errorf("a TLS group gate's service url must use HTTPS")
		}
		origins[origin] = true
	}
	settings := args.Settings
	if settings == nil {
		settings = DefaultTlsGroupSettings()
	}
	return &TlsGroupGate{
		ctx:       ctx,
		probeUrl:  strings.TrimSuffix(args.ApiUrl, "/") + tlsGroupProbePath,
		origins:   origins,
		transport: args.Transport,
		settings:  settings,
	}, nil
}

// The HTTPS origin that can attest its TLS connection.
func tlsGroupOrigin(rawUrl string) (string, bool) {
	parsed, err := url.Parse(rawUrl)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return "", false
	}
	return tlsGroupUrlOrigin(parsed), true
}

// A parsed url's origin: its scheme and host, port included, in lowercase.
func tlsGroupUrlOrigin(parsed *url.URL) string {
	host := strings.ToLower(parsed.Host)
	if parsed.Scheme == "https" {
		host = strings.TrimSuffix(host, ":443")
	}
	return parsed.Scheme + "://" + host
}

// Waits until the gate has read X25519MLKEM768, probing where nothing has yet, and answers nil then; ErrTlsGroupWeak
// once an answer named another group; ErrTlsGroupUnread where the probe read no group; or ctx's error. Waiters share
// one probe, which runs on the gate's context, so a waiter that leaves ends it for no one else, and a caller whose ctx
// ended before starts none.
func (self *TlsGroupGate) Ready(ctx context.Context) error {
	probe, err := self.waitOn(ctx)
	if probe == nil {
		return err
	}
	select {
	case <-probe.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	switch self.state {
	case tlsGroupReady:
		return nil
	case tlsGroupWeak:
		return ErrTlsGroupWeak
	}
	return probe.err
}

// Whether an answer named another group than X25519MLKEM768, which no later answer undoes.
func (self *TlsGroupGate) Weak() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.state == tlsGroupWeak
}

// The probe to wait on, started where none is in flight; nil, with what Ready answers, once the gate is ready or weak,
// or where ctx ended before the wait.
func (self *TlsGroupGate) waitOn(ctx context.Context) (*tlsGroupProbe, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	switch {
	case self.state == tlsGroupReady:
		return nil, nil
	case self.state == tlsGroupWeak:
		return nil, ErrTlsGroupWeak
	case ctx.Err() != nil:
		return nil, ctx.Err()
	}
	if self.probe == nil {
		probe := &tlsGroupProbe{done: make(chan struct{})}
		self.probe = probe
		go self.runProbe(probe)
	}
	return self.probe, nil
}

// Runs probe to its answer, then wakes its waiters.
func (self *TlsGroupGate) runProbe(probe *tlsGroupProbe) {
	err := self.probeOnce()
	self.stateLock.Lock()
	probe.err = err
	self.probe = nil
	self.stateLock.Unlock()
	close(probe.done)
}

// One GET of api's /hello with nothing of the Worker's in it, its answer read as every answer is. Its failure is
// unread alone, never its cause's class: a probe that timed out did not cancel the operation waiting on it.
func (self *TlsGroupGate) probeOnce() error {
	ctx := self.ctx
	if 0 < self.settings.ProbeTimeout {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, self.settings.ProbeTimeout)
		defer cancel()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, self.probeUrl, nil)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrTlsGroupUnread, err)
	}
	// A fresh URL makes the browser contact the lb even if an earlier probe's
	// response is still cacheable. The value contains no Worker information.
	request.URL.RawQuery = "tls_probe=" + rand.Text()
	if runtime.GOOS == "js" {
		request.Header.Set("js.fetch:redirect", "error")
		request.Header.Set("js.fetch:credentials", "omit")
	}
	response, err := self.transport.RoundTrip(request)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrTlsGroupUnread, err)
	}
	response.Body.Close()
	return self.read(request.URL, response)
}

// Reads the group the answer to requestUrl named: nil where the answer may be opened, ErrTlsGroupWeak where it or an
// answer before named another group, ErrTlsGroupUnread where an answer from the network's hosts named none.
func (self *TlsGroupGate) read(requestUrl *url.URL, response *http.Response) error {
	origin := tlsGroupUrlOrigin(requestUrl)
	own := self.origins[origin]
	groups := tlsGroupNames(response.Header)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.state == tlsGroupWeak {
		return ErrTlsGroupWeak
	}
	// Fetch can follow redirects inside RoundTrip. A service's evidence
	// must belong to the service that was called.
	if final := response.Request; final != nil {
		if final.URL == nil {
			return ErrTlsGroupUnread
		}
		finalOrigin := tlsGroupUrlOrigin(final.URL)
		if finalOrigin != origin && (own || self.origins[finalOrigin]) {
			return ErrTlsGroupUnread
		}
	}
	switch {
	case !own && self.state == tlsGroupReady:
		return nil
	case !own || len(groups) == 0:
		return ErrTlsGroupUnread
	}
	for _, group := range groups {
		if group != TlsGroupRequired && !strings.EqualFold(group, tlsGroupRequiredCodepoint) {
			self.state = tlsGroupWeak
			return ErrTlsGroupWeak
		}
	}
	self.state = tlsGroupReady
	return nil
}

// The groups header names (the file's comment): its lines' comma-separated elements, trimmed, empty ones left out.
func tlsGroupNames(header http.Header) []string {
	groups := []string{}
	for _, value := range header.Values(TlsGroupHeader) {
		for _, group := range strings.Split(value, ",") {
			if group = strings.TrimSpace(group); group != "" {
				groups = append(groups, group)
			}
		}
	}
	return groups
}

// A transport that sends each request through inner once the gate is ready, and reads each answer (the file's
// comment).
func (self *TlsGroupGate) Transport(inner http.RoundTripper) http.RoundTripper {
	return &tlsGroupTransport{gate: self, inner: inner}
}

// The gate's transport over inner.
type tlsGroupTransport struct {
	gate  *TlsGroupGate
	inner http.RoundTripper
}

// Closes a refused request's body and a refused answer's, as http.RoundTripper asks.
func (self *tlsGroupTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if err := self.gate.Ready(request.Context()); err != nil {
		if request.Body != nil {
			request.Body.Close()
		}
		return nil, err
	}
	if self.gate.origins[tlsGroupUrlOrigin(request.URL)] {
		request = request.Clone(request.Context())
		if request.Header == nil {
			request.Header = make(http.Header)
		}
		if request.Method == http.MethodGet || request.Method == http.MethodHead {
			request.Header.Set("Cache-Control", "no-cache, no-store")
		}
		if runtime.GOOS == "js" {
			// net/http consumes this fetch option before it sends headers.
			request.Header.Set("js.fetch:redirect", "error")
		}
	}
	response, err := self.inner.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	if err := self.gate.read(request.URL, response); err != nil {
		response.Body.Close()
		return nil, err
	}
	return response, nil
}

// Drops the idle connections of the transport below, where it keeps any, as http.Client's own CloseIdleConnections
// asks of a transport.
func (self *tlsGroupTransport) CloseIdleConnections() {
	if closer, ok := self.inner.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}
