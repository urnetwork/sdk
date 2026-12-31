//go:build js && wasm && sidecar_page

// The page leg's gate on the browser's TLS group (leg_page_js.go; §18.8's tls row, owner decision 821's answer 4), in
// Node under test/sidecarwasm_harness.mjs with the fake IndexedDB, a fake browser WebSocket and a fake api whose answers
// name a group or none, so nothing here reaches a network: the Worker enrolls, which signs, only once an answer named
// X25519MLKEM768, its probe carrying nothing of the Worker's; another group answers update_browser and a missing one
// unavailable, the key-origin document never asked to mint; a later answer naming another group stops the network;
// and the client generation and C4's carrier wait for the gate. test/sidecarwasm_tls_group.test.ts builds and runs
// them. TestPageWorkerReadsTheGroupInAPage runs in a page of a real browser instead, which leg_page_chrome_test.go
// opens, and is skipped here.

package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall/js"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// Ordinary shell tests use the reserved fixture origin and open a fresh keychain.
// Supply its startup probe locally. The Chrome test uses real loopback TLS.
func TestMain(m *testing.M) {
	transport := http.DefaultTransport
	http.DefaultTransport = pageFixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Hostname(), ".pagetest.example") {
			status := http.StatusNotFound
			if r.Method == http.MethodGet && r.URL.Path == "/hello" {
				status = http.StatusOK
			}
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{sidecarworker.TlsGroupHeader: {sidecarworker.TlsGroupRequired}},
				Body:       http.NoBody,
			}, nil
		}
		if address, err := netip.ParseAddr(r.URL.Hostname()); err != nil || !address.IsLoopback() {
			return nil, errors.New("the browser test fixture only serves local requests")
		}
		return transport.RoundTrip(r)
	})
	os.Exit(m.Run())
}

// What the fake api was sent of one request.
type testPageTlsGroupSent struct {
	method        string
	url           string
	path          string
	authorization string
	proof         string
	body          bool
	// what the browser's fetch was told of redirects and of the page's cookies
	redirect    string
	credentials string
}

// The fake api of one test: each answer names its group, none where it is empty, and each request is recorded.
type testPageTlsGroupApi struct {
	stateLock sync.Mutex
	group     string
	sent      []*testPageTlsGroupSent
}

// Puts the fake api under the browser's fetch until the test ends, answering with group.
func installTestPageTlsGroupApi(t *testing.T, group string) *testPageTlsGroupApi {
	t.Helper()
	self := &testPageTlsGroupApi{group: group}
	previousTransport := http.DefaultTransport
	http.DefaultTransport = pageFixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
		sent := &testPageTlsGroupSent{
			method:        r.Method,
			url:           r.URL.String(),
			path:          r.URL.Path,
			authorization: r.Header.Get("Authorization"),
			proof:         r.Header.Get("DPoP"),
			body:          r.Body != nil && r.Body != http.NoBody,
			redirect:      r.Header.Get("js.fetch:redirect"),
			credentials:   r.Header.Get("js.fetch:credentials"),
		}
		header := http.Header{"Content-Type": {"application/json"}}
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.sent = append(self.sent, sent)
			if self.group != "" {
				header.Set(sidecarworker.TlsGroupHeader, self.group)
			}
		}()
		status, body := http.StatusNotFound, "{}"
		if r.URL.Path == "/sidecar/bind" {
			status, body = http.StatusOK, `{"generation":1}`
		}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = previousTransport })
	return self
}

// From now, the fake api's answers name group.
func (self *testPageTlsGroupApi) setGroup(group string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.group = group
}

// What the fake api was sent, in order.
func (self *testPageTlsGroupApi) sentRequests() []*testPageTlsGroupSent {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]*testPageTlsGroupSent{}, self.sent...)
}

// Installs the key-origin document's mint for networkId until the test ends, answering a marked client whose token
// the bind carries, and counting the mints.
func installTestPageTlsGroupMint(t *testing.T, networkId sidecar.Id) (string, *atomic.Int32) {
	t.Helper()
	clientId := sidecar.NewId()
	claims := fmt.Sprintf(`{"network_id":%q,"user_id":%q,"client_id":%q,"device_id":%q,"iat":%d,"exp":%d,"strict_exp":true,"admin_refused":true,"declares_no_egress":true}`,
		networkId, testMemberId, clientId, sidecar.NewId(), time.Now().Unix(), time.Now().Add(7*24*time.Hour).Unix())
	encode := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	token := encode(`{"alg":"RS256"}`) + "." + encode(claims) + ".YQ"
	mints := &atomic.Int32{}
	mint := js.FuncOf(func(_ js.Value, args []js.Value) any {
		mints.Add(1)
		return js.Global().Get("Promise").Call("resolve", map[string]any{
			"client_id": clientId.String(), "by_client_jwt": token, "admin_refused": true, "strict_exp": true, "declares_no_egress": true,
		})
	})
	js.Global().Set("urnetworkSidecarMint", mint)
	t.Cleanup(func() {
		js.Global().Delete("urnetworkSidecarMint")
		mint.Release()
	})
	return token, mints
}

// The probe is a GET of api's /hello carrying no token, no proof and no body.
func checkTestPageTlsGroupProbe(t *testing.T, sent *testPageTlsGroupSent) {
	t.Helper()
	if sent.method != http.MethodGet || !strings.HasPrefix(sent.url, testPageServiceUrls().Api+"/hello?tls_probe=") || sent.authorization != "" || sent.proof != "" || sent.body {
		t.Errorf("the probe: %+v", sent)
	}
}

// Opens an unenrolled network over a fake api answering the startup probe with group, and
// asks it to enroll: the reply, what the api was sent, the bind's token and the mints.
func testPageTlsGroupEnroll(t *testing.T, group string) (*pageWorker, *sidecarworker.Reply, *testPageTlsGroupApi, string, *atomic.Int32) {
	t.Helper()
	installTestPageWebSocket(t)
	api := installTestPageTlsGroupApi(t, group)
	networkId := sidecar.NewId()
	token, mints := installTestPageTlsGroupMint(t, networkId)
	worker := testPageWorker(t)
	testOpenNetwork(t, worker, networkId)
	if sent := api.sentRequests(); len(sent) != 1 {
		t.Fatalf("opening the Worker sent %d requests, want one TLS probe", len(sent))
	}
	reply := testPageReply(t, worker, `{"op":"enroll","id":"e","code":"one-time"}`)
	if len(api.sentRequests()) == 0 {
		t.Fatalf("enroll sent nothing: %+v", reply)
	}
	checkTestPageTlsGroupProbe(t, api.sentRequests()[0])
	return worker, reply, api, token, mints
}

// The page Worker enrolls, which mints and binds and so signs, only once an answer named X25519MLKEM768: its first
// request is the probe, carrying nothing of the Worker's, and the bind follows it with the minted token.
func TestPageWorkerEnrollsOnceAnAnswerNamedTheGroup(t *testing.T) {
	_, reply, api, token, mints := testPageTlsGroupEnroll(t, sidecarworker.TlsGroupRequired)
	if !reply.Ok || reply.Admission == nil || reply.Admission.State != "waiting" || mints.Load() != 1 {
		t.Fatalf("enroll: %+v, %d mints", reply, mints.Load())
	}
	binds := 0
	for _, request := range api.sentRequests()[1:] {
		if request.path == "/hello" {
			t.Errorf("a second probe: %+v", request)
		}
		if request.path == "/sidecar/bind" && request.authorization == "Bearer "+token {
			binds += 1
		}
	}
	if binds == 0 {
		t.Error("no bind followed the probe")
	}
}

// Where the probe's answer names another group, enroll answers update_browser and every operation after it too, its
// sign-out and a second enroll included: the key-origin document is never asked to mint, and nothing but the probe is
// sent.
func TestPageWorkerAsksForAnUpdateOnAnOlderGroup(t *testing.T) {
	worker, reply, api, _, mints := testPageTlsGroupEnroll(t, "X25519")
	if reply.Ok || reply.Id != "e" || reply.Code != sidecarworker.CodeUpdateBrowser || mints.Load() != 0 {
		t.Fatalf("enroll: %+v, %d mints", reply, mints.Load())
	}
	for _, request := range []string{
		`{"op":"admission_status","id":"a2"}`,
		`{"op":"enroll","id":"e2","code":"one-time"}`,
		`{"op":"sign_out","id":"o"}`,
	} {
		if reply := testPageReply(t, worker, request); reply.Ok || reply.Code != sidecarworker.CodeUpdateBrowser {
			t.Errorf("%s after another group: %+v", request, reply)
		}
	}
	if sent := api.sentRequests(); len(sent) != 1 || mints.Load() != 0 {
		t.Errorf("after another group the Worker sent %d requests and minted %d times", len(sent), mints.Load())
	}
}

// Where the probe's answer names no group, as over plain http or past an lb that does not name it, enroll answers
// unavailable, the key-origin document is never asked to mint, and the next enroll probes again.
func TestPageWorkerWaitsWhereNoAnswerNamesTheGroup(t *testing.T) {
	worker, reply, api, _, mints := testPageTlsGroupEnroll(t, "")
	if reply.Ok || reply.Id != "e" || reply.Code != sidecarworker.CodeUnavailable || mints.Load() != 0 {
		t.Fatalf("enroll: %+v, %d mints", reply, mints.Load())
	}
	if reply := testPageReply(t, worker, `{"op":"enroll","id":"e2","code":"one-time"}`); reply.Code != sidecarworker.CodeUnavailable || mints.Load() != 0 {
		t.Fatalf("a second enroll: %+v, %d mints", reply, mints.Load())
	}
	sent := api.sentRequests()
	if len(sent) != 3 {
		t.Fatalf("the Worker sent %d requests, want a probe at startup and at each enroll", len(sent))
	}
	for _, request := range sent {
		checkTestPageTlsGroupProbe(t, request)
	}
}

// Fresh and persisted keychains both stay locked when the browser cannot confirm the
// group. A later valid answer unlocks the same instance on the next operation.
func TestPageWorkerWaitsToOpenItsKeychain(t *testing.T) {
	installTestPageWebSocket(t)
	api := installTestPageTlsGroupApi(t, "")
	control := testFakeIndexedDb(t)
	prefix := testDatabaseNamePrefix(t)
	networkId := sidecar.NewId()
	name := indexedDbMemberName(prefix, networkId, testMemberId)
	worker := testPageWorkerUnder(t, prefix)
	testOpenNetwork(t, worker, networkId)
	if state, _ := worker.current().instance.State(); state != sidecar.SidecarInstanceLocked {
		t.Fatalf("fresh instance after an unread answer: %v", state)
	}
	if !control.Call("raw", name, indexedDbKeysStore, webCryptoRootKeyName).IsUndefined() ||
		!control.Call("raw", name, indexedDbFilesStore, "unlock.wrap").IsUndefined() {
		t.Fatal("the fresh instance wrote a key before the group was confirmed")
	}
	api.setGroup(sidecarworker.TlsGroupRequired)
	if reply := testPageReply(t, worker, `{"op":"admission_status","id":"retry"}`); !reply.Ok ||
		reply.Admission == nil || reply.Admission.State != "unenrolled" {
		t.Fatalf("retry after the TLS group was confirmed: %+v", reply)
	}
	if state, _ := worker.current().instance.State(); state != sidecar.SidecarInstanceOpen ||
		control.Call("raw", name, indexedDbFilesStore, "unlock.wrap").IsUndefined() {
		t.Fatalf("expected an open, persisted keychain after retry, state %v", state)
	}
	if err := worker.close(t.Context()); err != nil {
		t.Fatal(err)
	}
	api.setGroup("X25519")
	testOpenNetwork(t, worker, networkId)
	if state, _ := worker.current().instance.State(); state != sidecar.SidecarInstanceLocked {
		t.Fatalf("reopened a persisted keychain on an older TLS group: %v", state)
	}
	if reply := testPageReply(t, worker, `{"op":"admission_status","id":"reopen"}`); reply.Code != sidecarworker.CodeUpdateBrowser {
		t.Fatalf("reopening on an older TLS group: %+v", reply)
	}

	burner := testPageWorker(t)
	if _, err := burner.open(&pageOpenConfig{NetworkId: sidecar.NewId().String(), Urls: testPageServiceUrls(), Burner: true}); err != nil {
		t.Fatal(err)
	}
	if state, _ := burner.current().instance.State(); state != sidecar.SidecarInstanceLocked {
		t.Fatalf("burner opened its in-memory keychain on an older TLS group: %v", state)
	}
}

// A tab nobody used for a while: the idle time closes the Worker's keychain, and the page's next operation opens it.
func TestPageOperationOpensAKeychainThatTheIdleTimeClosed(t *testing.T) {
	testFakeIndexedDb(t)
	database, err := openIndexedDb(indexedDbNetworkName(testDatabaseNamePrefix(t), sidecar.NewId()))
	if err != nil {
		t.Fatal(err)
	}
	keyStore := newWebCryptoKeyStore(database)
	settings := newPageSettings()
	settings.KeychainSettings.AutoLockTimeout = 2 * time.Second
	if err := applyPageServiceUrls(settings, testPageServiceUrls()); err != nil {
		t.Fatal(err)
	}
	instance, err := sidecar.NewSidecarInstance(t.Context(), &sidecar.SidecarInstanceArgs{
		Backend:  newIndexedDbStoreBackend(database),
		KeyStore: keyStore,
		Settings: settings,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	local, _, err := newPageSidecar(t.Context(), &pageHost{instance: instance, keyStore: keyStore}, settings)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	network := &pageNetwork{ctx: t.Context(), instance: instance, local: local}
	await := func(state sidecar.SidecarInstanceState) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			now, _ := instance.State()
			if now == state {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the keychain stayed %v", now)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	for range 2 {
		if err := network.Ready(t.Context()); err != nil {
			t.Fatal(err)
		}
		await(sidecar.SidecarInstanceOpen)
		await(sidecar.SidecarInstanceLocked)
	}
}

// Once enrolled, a later answer from one of the network's hosts naming another group stops the network: that answer is
// refused through the api transport the Sidecar sends by, and every operation after answers update_browser, its
// sign-out included, which would sign.
func TestPageWorkerStopsAtALaterOlderGroup(t *testing.T) {
	installTestPageWebSocket(t)
	api := installTestPageTlsGroupApi(t, sidecarworker.TlsGroupRequired)
	networkId := sidecar.NewId()
	installTestPageTlsGroupMint(t, networkId)
	worker := testPageWorker(t)
	testOpenNetwork(t, worker, networkId)
	if reply := testPageReply(t, worker, `{"op":"enroll","id":"e","code":"one-time"}`); !reply.Ok {
		t.Fatalf("enroll: %+v", reply)
	}
	waitTestPageIdentity(t, worker.current())
	if reply := testPageReply(t, worker, `{"op":"admission_status","id":"a"}`); !reply.Ok {
		t.Fatalf("admission_status once enrolled: %+v", reply)
	}
	api.setGroup("X25519")
	platform, ok := worker.current().settings.Connect.Platform.(sidecar.SidecarApiPlatform)
	if !ok {
		t.Fatal("the network's platform carries no api transport")
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, testPageServiceUrls().Evs+"/sidecar/evs", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := platform.ApiTransport().RoundTrip(request); !errors.Is(err, sidecarworker.ErrTlsGroupWeak) {
		t.Fatalf("an answer naming another group: %v", err)
	}
	for _, request := range []string{
		`{"op":"admission_status","id":"a2"}`,
		`{"op":"config_view","id":"c"}`,
		`{"op":"sign_out","id":"o"}`,
	} {
		if reply := testPageReply(t, worker, request); reply.Ok || reply.Code != sidecarworker.CodeUpdateBrowser {
			t.Errorf("%s after another group: %+v", request, reply)
		}
	}
	if worker.current().local.Identity() == nil || len(worker.current().instance.Networks()) != 1 {
		t.Error("a sign-out refused for the browser's TLS group wiped the network")
	}
}

// Both connect strategy paths inspect the response before receiving its body.
func TestPageConnectStrategyChecksTheTlsGroup(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			installTestPageWebSocket(t)
			api := installTestPageTlsGroupApi(t, sidecarworker.TlsGroupRequired)
			worker := testPageWorker(t)
			testOpenNetwork(t, worker, sidecar.NewId())
			strategy := connect.NewClientStrategy(t.Context(), worker.current().settings.Connect.ClientStrategySettings)
			t.Cleanup(strategy.Close)
			api.setGroup("X25519")
			var err error
			endpoint := testPageServiceUrls().Api + "/control"
			if method == http.MethodGet {
				_, err = connect.HttpGetWithStrategyRaw(t.Context(), strategy, endpoint, "")
			} else {
				_, err = connect.HttpPostWithStrategyRaw(t.Context(), strategy, endpoint, []byte("{}"), "")
			}
			if !errors.Is(err, sidecarworker.ErrTlsGroupWeak) || !worker.current().Weak() {
				t.Fatalf("connect %s on an older TLS group: %v", method, err)
			}
			sent := api.sentRequests()
			if len(sent) != 2 || sent[1].method != method || sent[1].url != endpoint {
				t.Fatalf("connect %s did not use the Worker's service transport: %+v", method, sent)
			}
		})
	}
}

// Waits until network's Sidecar holds the identity enroll bound, which its run loop adopts after enroll answers.
func waitTestPageIdentity(t *testing.T, network *pageNetwork) {
	t.Helper()
	changed := make(chan struct{}, 1)
	unsubscribe := network.local.AddEventCallback(func(sidecar.SidecarEvent) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	defer unsubscribe()
	for network.local.Identity() == nil {
		select {
		case <-changed:
		case <-time.After(testPageConnectTimeout):
			t.Fatalf("the enrolled network holds no identity: %+v", network.local.Status())
		}
	}
}

// A carrier that counts its opens and opens nothing.
type testPageTlsGroupCarrier struct {
	dials atomic.Int32
}

// What the counting carrier and platform answer.
var errTestPageTlsGroupOpened = errors.New("opened past the gate")

func (self *testPageTlsGroupCarrier) DialWebSocket(ctx context.Context, url string) (connect.H1MessageConn, error) {
	self.dials.Add(1)
	return nil, errTestPageTlsGroupOpened
}

// A platform that counts its clients and opens none.
type testPageTlsGroupPlatform struct {
	opens atomic.Int32
}

func (self *testPageTlsGroupPlatform) ApiTransport() http.RoundTripper {
	return newPageFetchTransport(defaultPageFetchSettings())
}

func (self *testPageTlsGroupPlatform) OpenClient(ctx context.Context, args *sidecar.SidecarPlatformClientArgs) (*sidecar.SidecarPlatformClient, error) {
	self.opens.Add(1)
	return nil, errTestPageTlsGroupOpened
}

// C4's carrier and the client generation wait for the gate: a carrier open whose context ends while the probe is in
// flight never reaches the browser's WebSocket, and after another group neither the carrier nor the platform opens
// anything; once the gate read X25519MLKEM768 both open.
func TestPageCarrierAndGenerationWaitForTheGroup(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	weakApi := pageFixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		header := http.Header{sidecarworker.TlsGroupHeader: {"X25519"}}
		return &http.Response{StatusCode: http.StatusNotFound, Header: header, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	weak, err := sidecarworker.NewTlsGroupGate(t.Context(), &sidecarworker.TlsGroupArgs{ApiUrl: testPageServiceUrls().Api, Transport: weakApi})
	if err != nil {
		t.Fatal(err)
	}
	inner := &testPageTlsGroupCarrier{}
	carrier := &pageTlsGroupCarrier{carrier: inner, gate: weak}
	innerPlatform := &testPageTlsGroupPlatform{}
	platform := &pageTlsGroupPlatform{platform: innerPlatform, transport: weak.Transport(weakApi), gate: weak}
	ctx, cancel := context.WithCancel(t.Context())
	held := make(chan error, 1)
	go func() {
		_, err := carrier.DialWebSocket(ctx, testPageServiceUrls().Platform)
		held <- err
	}()
	select {
	case <-started:
	case err := <-held:
		t.Fatalf("the carrier answered %v before the gate probed", err)
	}
	cancel()
	if err := <-held; !errors.Is(err, context.Canceled) || inner.dials.Load() != 0 {
		t.Fatalf("a carrier open whose context ended while the gate was unread: %v, %d opens", err, inner.dials.Load())
	}
	close(release)
	if err := weak.Ready(t.Context()); !errors.Is(err, sidecarworker.ErrTlsGroupWeak) {
		t.Fatalf("the probe naming another group: %v", err)
	}
	if _, err := carrier.DialWebSocket(t.Context(), testPageServiceUrls().Platform); !errors.Is(err, sidecarworker.ErrTlsGroupWeak) || inner.dials.Load() != 0 {
		t.Errorf("a carrier open after another group: %v, %d opens", err, inner.dials.Load())
	}
	if _, err := platform.OpenClient(t.Context(), &sidecar.SidecarPlatformClientArgs{}); !errors.Is(err, sidecarworker.ErrTlsGroupWeak) || innerPlatform.opens.Load() != 0 {
		t.Errorf("a client generation after another group: %v, %d opens", err, innerPlatform.opens.Load())
	}

	readyApi := pageFixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
		header := http.Header{sidecarworker.TlsGroupHeader: {sidecarworker.TlsGroupRequired}}
		return &http.Response{StatusCode: http.StatusNotFound, Header: header, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	ready, err := sidecarworker.NewTlsGroupGate(t.Context(), &sidecarworker.TlsGroupArgs{ApiUrl: testPageServiceUrls().Api, Transport: readyApi})
	if err != nil {
		t.Fatal(err)
	}
	carrier = &pageTlsGroupCarrier{carrier: inner, gate: ready}
	if _, err := carrier.DialWebSocket(t.Context(), "ws://connect.pagetest.example"); !errors.Is(err, sidecarworker.ErrTlsGroupUnread) || inner.dials.Load() != 0 {
		t.Fatalf("plain WebSocket reached the carrier: %v, %d opens", err, inner.dials.Load())
	}
	platform = &pageTlsGroupPlatform{platform: innerPlatform, transport: ready.Transport(readyApi), gate: ready}
	if _, err := carrier.DialWebSocket(t.Context(), testPageServiceUrls().Platform); !errors.Is(err, errTestPageTlsGroupOpened) || inner.dials.Load() != 1 {
		t.Errorf("a carrier open once the gate read X25519MLKEM768: %v, %d opens", err, inner.dials.Load())
	}
	if _, err := platform.OpenClient(t.Context(), &sidecar.SidecarPlatformClientArgs{}); !errors.Is(err, errTestPageTlsGroupOpened) || innerPlatform.opens.Load() != 1 {
		t.Errorf("a client generation once the gate read X25519MLKEM768: %v, %d opens", err, innerPlatform.opens.Load())
	}
}

// An opened network's Sidecar is behind its gate: its platform carries api through the gate's transport around the
// browser's fetch, and the connect part's carrier is the gate's around the browser's WebSocket; a quick burner's are the
// same, with no engine, no disk and no part but its stores'. A platform that carries no api transport is refused.
func TestPageSidecarIsBehindTheGate(t *testing.T) {
	installTestPageWebSocket(t)
	worker := testPageWorker(t)
	testOpenNetwork(t, worker, sidecar.NewId())
	connectSettings := worker.current().settings.Connect
	platform, ok := connectSettings.Platform.(*pageTlsGroupPlatform)
	if !ok {
		t.Fatalf("the network's platform is %T", connectSettings.Platform)
	}
	if _, ok := platform.platform.ApiTransport().(pageFetchTransport); !ok {
		t.Errorf("the gate's platform is around %T", platform.platform)
	}
	if _, fetch := platform.ApiTransport().(pageFetchTransport); fetch || platform.ApiTransport() == nil {
		t.Error("api's transport is the browser's fetch outside the gate")
	}
	carrier, ok := connectSettings.ClientStrategySettings.WebSocketCarrier.(*pageTlsGroupCarrier)
	if !ok || carrier.carrier == nil || carrier.gate != platform.gate {
		t.Errorf("the network's carrier is %T", connectSettings.ClientStrategySettings.WebSocketCarrier)
	}

	burner := testPageWorker(t)
	if _, err := burner.open(&pageOpenConfig{NetworkId: sidecar.NewId().String(), Urls: testPageServiceUrls(), Burner: true}); err != nil {
		t.Fatal(err)
	}
	burnerSettings := burner.current().settings.Connect
	burnerPlatform, ok := burnerSettings.Platform.(*pageTlsGroupPlatform)
	if !ok {
		t.Fatalf("the burner's platform is %T", burnerSettings.Platform)
	}
	burnerCarrier, ok := burnerSettings.ClientStrategySettings.WebSocketCarrier.(*pageTlsGroupCarrier)
	if _, unset := burnerPlatform.platform.(pageFetchPlatform); unset || !ok || burnerCarrier.carrier == nil || burnerCarrier.gate != burnerPlatform.gate {
		t.Errorf("the burner's platform is around %T, its carrier %T", burnerPlatform.platform, burnerSettings.ClientStrategySettings.WebSocketCarrier)
	}
	if burnerSettings.StorageEngines != nil || burnerSettings.StorageKeeper != nil || burnerSettings.StorageFs != nil {
		t.Error("the burner may hold a store")
	}
	if entries := burner.current().components; len(entries) != 1 || entries[0].name != pageSocketsPartName || !entries[0].started {
		t.Errorf("the burner runs %+v", pageComponentViews(entries))
	}

	settings := newPageSettings()
	connectOnly := *settings.Connect
	connectOnly.Platform = testPageTlsGroupConnectOnlyPlatform{}
	settings.Connect = &connectOnly
	if _, _, err := newPageSidecar(t.Context(), nil, settings); !errors.Is(err, errPageNoApiTransport) {
		t.Errorf("a platform with no api transport: %v", err)
	}
}

// Where no part configured a platform, the gate is around this leg's own, whose api goes by the browser's fetch too: a
// large body is no copy in the Worker's heap there either.
func TestPageWithNoConfiguredPlatformIsBehindTheGate(t *testing.T) {
	settings := newPageSettings()
	if err := applyPageServiceUrls(settings, testPageServiceUrls()); err != nil {
		t.Fatal(err)
	}
	if settings.Connect.Platform != nil {
		t.Fatalf("a page's settings name the platform %T before any part", settings.Connect.Platform)
	}
	instance, err := newBurnerInstance(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	local, gate, err := newPageSidecar(t.Context(), &pageHost{instance: instance}, settings)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	platform, ok := settings.Connect.Platform.(*pageTlsGroupPlatform)
	if !ok || platform.gate != gate {
		t.Fatalf("the network's platform is %T", settings.Connect.Platform)
	}
	transport := platform.platform.ApiTransport()
	if _, ok := transport.(pageFetchTransport); !ok {
		t.Errorf("the gate's platform sends by %T", transport)
	}
}

// The compute broker is one of the network's hosts behind the gate (HARN-M13-04): the staged config's compute url, else
// §18.9's table's, becomes the Sidecar's broker, which its compute service client reaches by the gate's transport, and
// the gate reads the broker's answers as api's: one naming another group stops the network, its answer dropped, and
// nothing more goes to the broker. A compute url that is no https origin is refused.
func TestPageComputeBrokerIsBehindTheGate(t *testing.T) {
	installTestPageWebSocket(t)
	api := installTestPageTlsGroupApi(t, sidecarworker.TlsGroupRequired)
	worker := testPageWorker(t)
	urls := testPageServiceUrls()
	urls.Compute = "https://compute.pagetest.example"
	if _, err := worker.open(&pageOpenConfig{NetworkId: sidecar.NewId().String(), MemberId: testMemberId.String(), Urls: urls}); err != nil {
		t.Fatal(err)
	}
	settings := worker.current().settings
	if settings.Infer == nil || settings.Infer.ComputeServiceUrl != urls.Compute {
		t.Fatalf("the network's broker is not the staged one: %+v", settings.Infer)
	}
	platform, ok := settings.Connect.Platform.(*pageTlsGroupPlatform)
	if !ok {
		t.Fatalf("the network's platform is %T", settings.Connect.Platform)
	}
	if platform.ComputeTransport() == nil || platform.ComputeTransport() != platform.ApiTransport() {
		t.Fatal("the broker is not reached by the gate's transport")
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, urls.Compute+"/v1/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	api.setGroup("X25519")
	sentBefore := len(api.sentRequests())
	if _, err := platform.ComputeTransport().RoundTrip(request); !errors.Is(err, sidecarworker.ErrTlsGroupWeak) || !worker.current().Weak() {
		t.Fatalf("a broker answer naming an older group: %v", err)
	}
	sent := api.sentRequests()
	if len(sent) != sentBefore+1 || sent[len(sent)-1].url != urls.Compute+"/v1/models" {
		t.Fatalf("the broker request did not go by the browser's fetch: %+v", sent[sentBefore:])
	}
	if _, err := platform.ComputeTransport().RoundTrip(request.Clone(t.Context())); !errors.Is(err, sidecarworker.ErrTlsGroupWeak) ||
		len(api.sentRequests()) != len(sent) {
		t.Errorf("a broker request after the gate went weak: %v", err)
	}

	for _, refused := range []string{"http://compute.pagetest.example", "https://compute.pagetest.example/v1", "https://user@compute.pagetest.example",
		"https://compute.pagetest.example?x=1", "https://compute.pagetest.example#f", "compute.pagetest.example"} {
		bad := testPageServiceUrls()
		bad.Compute = refused
		if err := applyPageServiceUrls(newPageSettings(), bad); err == nil {
			t.Errorf("the compute url %q was taken", refused)
		}
	}
	none := newPageSettings()
	if err := applyPageServiceUrls(none, testPageServiceUrls()); err != nil || none.Infer.ComputeServiceUrl != "" {
		t.Errorf("urls naming no broker: %q %v", none.Infer.ComputeServiceUrl, err)
	}
	table := newPageSettings()
	list, err := sidecar.SidecarHostListV1()
	if err != nil {
		t.Fatal(err)
	}
	if err := applyPageServiceUrls(table, nil); err != nil || table.Infer.ComputeServiceUrl != list.ComputeUrl() {
		t.Errorf("the table's broker: %q %v", table.Infer.ComputeServiceUrl, err)
	}
	if gated := pageTlsGroupServiceUrls(table); gated[len(gated)-1] != list.ComputeUrl() {
		t.Errorf("the gate does not read the table's broker: %v", gated)
	}
}

// The key origin's policy lets a page connect to no host of the compute policy's but the key origin itself (§18.8), so the
// page Worker fetches the policy and its tickets from its own origin, by the browser's fetch behind the gate, with no
// token, no cookie and no redirect followed. A Worker with no https origin keeps the apps' path.
func TestPageFetchesThePolicyFromItsOwnOrigin(t *testing.T) {
	const origin = "https://sidecar.pagetest.example"
	installTestPageWebSocket(t)
	api := installTestPageTlsGroupApi(t, sidecarworker.TlsGroupRequired)
	previous := js.Global().Get("location")
	defer func() {
		if previous.IsUndefined() {
			js.Global().Delete("location")
			return
		}
		js.Global().Set("location", previous)
	}()
	apps := sidecar.DefaultAttestSettings().FetchBaseUrls
	for _, elsewhere := range []any{js.Undefined(), "https://text.example", map[string]any{}, map[string]any{"origin": "null"}, map[string]any{"origin": "http://127.0.0.1"}} {
		js.Global().Set("location", elsewhere)
		if fetched := newPageSettings().Attest.FetchBaseUrls; !slices.Equal(fetched, apps) {
			t.Errorf("a Worker at %v fetches the policy from %v", elsewhere, fetched)
		}
	}

	js.Global().Set("location", map[string]any{"origin": origin})
	worker := testPageWorker(t)
	testOpenNetwork(t, worker, sidecar.NewId())
	gate, err := worker.current().local.ComputePolicyGate()
	if err != nil {
		t.Fatal(err)
	}
	before := len(api.sentRequests())
	// nothing serves a policy here, so the Worker asks for the days' tickets and the first version, and holds none
	if _, err := gate.FetchCurrent(t.Context()); !errors.Is(err, sidecar.ErrComputePolicyNotCurrent) {
		t.Fatalf("a policy nobody serves: %v", err)
	}
	asked := []string{}
	for _, sent := range api.sentRequests()[before:] {
		// the network's own requests to api go out beside these
		if !strings.Contains(sent.url, "/compute/policy/") {
			continue
		}
		if !strings.HasPrefix(sent.url, origin+"/compute/policy/v1/") {
			t.Errorf("the Worker asked %s", sent.url)
			continue
		}
		asked = append(asked, strings.TrimPrefix(sent.url, origin+"/compute/policy/v1/"))
		if sent.method != http.MethodGet || sent.authorization != "" || sent.proof != "" || sent.body || sent.redirect != "error" || sent.credentials != "omit" {
			t.Errorf("the Worker's request for the policy: %+v", sent)
		}
	}
	if !slices.Contains(asked, sidecar.ComputePolicyFileName(1)) || !slices.ContainsFunc(asked, func(name string) bool { return strings.HasPrefix(name, "tickets/") }) {
		t.Errorf("the Worker asked its origin for %v", asked)
	}
}

// A platform that opens clients and carries no api transport.
type testPageTlsGroupConnectOnlyPlatform struct{}

func (self testPageTlsGroupConnectOnlyPlatform) OpenClient(ctx context.Context, args *sidecar.SidecarPlatformClientArgs) (*sidecar.SidecarPlatformClient, error) {
	return nil, errTestPageTlsGroupOpened
}

// In a page of a real browser, on its own IndexedDB, WebCrypto and fetch, the page Worker reads the group the browser's
// TLS negotiated with each of three fake apis, which leg_page_chrome_test.go serves and opens Chrome on: with one
// offering X25519MLKEM768 enroll goes on, with one offering X25519 alone it answers update_browser, and with one that
// names its group without exposing it to the page, which the browser then hides, it answers unavailable. What each api
// was sent the driver checks. Elsewhere it is skipped.
func TestPageWorkerReadsTheGroupInAPage(t *testing.T) {
	current, older, hidden := os.Getenv(testPageTlsGroupPageCurrentEnv), os.Getenv(testPageTlsGroupPageOlderEnv), os.Getenv(testPageTlsGroupPageHiddenEnv)
	if current == "" || older == "" || hidden == "" {
		t.Skip("leg_page_chrome_test.go runs this in a page")
	}
	installTestPageWebSocket(t)
	for _, c := range []struct {
		api  string
		code string
	}{
		{api: current},
		{api: older, code: sidecarworker.CodeUpdateBrowser},
		{api: hidden, code: sidecarworker.CodeUnavailable},
	} {
		networkId := sidecar.NewId()
		_, mints := installTestPageTlsGroupMint(t, networkId)
		worker := newPageWorker(context.Background())
		worker.databaseNamePrefix = "test-" + t.Name() + "-"
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), testPageConnectTimeout)
			defer cancel()
			worker.close(ctx)
		})
		urls := &pageServiceUrls{
			Api: c.api, Auth: c.api, Evs: c.api, Gkm: c.api, Sockets: c.api, Dns: c.api,
			Platform: "wss://" + strings.TrimPrefix(c.api, "https://"),
		}
		if _, err := worker.open(&pageOpenConfig{NetworkId: networkId.String(), MemberId: testMemberId.String(), Urls: urls}); err != nil {
			t.Fatal(err)
		}
		reply := testPageReply(t, worker, `{"op":"enroll","id":"e","code":"one-time"}`)
		switch {
		case c.code == "" && (!reply.Ok || reply.Admission == nil || reply.Admission.State != "waiting" || mints.Load() != 1):
			t.Errorf("%s: enroll %+v, %d mints", c.api, reply, mints.Load())
		case c.code != "" && (reply.Ok || reply.Code != c.code || mints.Load() != 0):
			t.Errorf("%s: enroll %+v, %d mints, want %s", c.api, reply, mints.Load(), c.code)
		}
	}
	t.Logf("in %s", js.Global().Get("navigator").Get("userAgent").String())
}

// An agent of the page's own core that asks ur help of a command reads its text, as one on ur's daemon does.
func TestPageAgentReadsUrsHelp(t *testing.T) {
	text := newPageSettings().Harness.CommandText([]string{"mail", "list"}, "ur mail list [--unread] [--alias <address>]")
	if !strings.HasPrefix(text, "ur mail list: ") || !strings.Contains(text, "\n  --unread ") {
		t.Errorf("the help in the page's run is %q", text)
	}
}
