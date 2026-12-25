//go:build sidecar_http || sidecar_page || !js

package sidecarworker

// The gate on the browser's TLS group (tls_group.go; §18.8's tls row, owner decision 821's answer 4) over a fake fetch
// whose answers name a group or none, natively and on either js leg: the probe carries nothing of the Worker's, waiters
// share one probe, another group makes the gate weak for its life, a request waits for the gate and each answer of the
// network's hosts is read, and the Worker and the quick burner sign, seal and open nothing before X25519MLKEM768 and
// answer update_browser after another group. Every wait is a channel or a cancelled context: nothing sleeps.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The fake network's api, whose /hello the probe reads.
const testTlsGroupApiUrl = "https://api.tlstest.example"

// One request the fake fetch was sent.
type testTlsGroupSent struct {
	method string
	url    string
	header http.Header
	body   bool
}

// A fetch answering each request by answer, recording each request it was sent.
type testTlsGroupFetch struct {
	answer func(request *http.Request) (*http.Response, error)

	stateLock sync.Mutex
	sent      []*testTlsGroupSent
}

func (self *testTlsGroupFetch) RoundTrip(request *http.Request) (*http.Response, error) {
	sent := &testTlsGroupSent{
		method: request.Method,
		url:    request.URL.String(),
		header: request.Header.Clone(),
		body:   request.Body != nil && request.Body != http.NoBody,
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.sent = append(self.sent, sent)
	}()
	return self.answer(request)
}

// What the fetch was sent, in order.
func (self *testTlsGroupFetch) sentRequests() []*testTlsGroupSent {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]*testTlsGroupSent{}, self.sent...)
}

// The urls the fetch was sent, in order.
func (self *testTlsGroupFetch) sentUrls() []string {
	urls := []string{}
	for _, sent := range self.sentRequests() {
		urls = append(urls, sent.url)
	}
	return urls
}

// An answer's body that reports its close.
type testTlsGroupBody struct {
	io.Reader
	closed atomic.Bool
}

func (self *testTlsGroupBody) Close() error {
	self.closed.Store(true)
	return nil
}

// An answer whose Sidecar-Tls-Group names groups, one header line each; none names no group.
func testTlsGroupAnswer(groups ...string) (*http.Response, *testTlsGroupBody) {
	header := http.Header{"Content-Type": {"application/json"}}
	for _, group := range groups {
		header.Add(TlsGroupHeader, group)
	}
	body := &testTlsGroupBody{Reader: strings.NewReader("{}")}
	return &http.Response{StatusCode: http.StatusNotFound, Header: header, Body: body}, body
}

// A fetch whose every answer names groups.
func newTestTlsGroupFetch(groups ...string) *testTlsGroupFetch {
	return &testTlsGroupFetch{answer: func(request *http.Request) (*http.Response, error) {
		answer, _ := testTlsGroupAnswer(groups...)
		return answer, nil
	}}
}

// A gate over fetch for the fake network, whose evs is named with another case and a port.
func newTestTlsGroupGate(t *testing.T, fetch http.RoundTripper) *TlsGroupGate {
	t.Helper()
	gate, err := NewTlsGroupGate(t.Context(), &TlsGroupArgs{
		ApiUrl:      testTlsGroupApiUrl,
		ServiceUrls: []string{"https://auth.tlstest.example", "https://EVS.tlstest.example:8443", ""},
		Transport:   fetch,
	})
	if err != nil {
		t.Fatal(err)
	}
	return gate
}

// The probe is one GET of api's /hello with nothing of the Worker's in it: no token, no proof, no cookie, no header at
// all and no body. Its answer's group, whatever its status, makes the gate ready, after which nothing probes again.
func TestTlsGroupProbeCarriesNothingAndReadsTheGroup(t *testing.T) {
	fetch := newTestTlsGroupFetch(TlsGroupRequired)
	gate := newTestTlsGroupGate(t, fetch)
	if err := gate.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := gate.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	sent := fetch.sentRequests()
	if len(sent) != 1 {
		t.Fatalf("the gate sent %v", fetch.sentUrls())
	}
	probe := sent[0]
	parsed, err := url.Parse(probe.url)
	if err != nil || parsed.Scheme+"://"+parsed.Host+parsed.Path != testTlsGroupApiUrl+"/hello" || parsed.Query().Get("tls_probe") == "" {
		t.Fatalf("TLS probe URL: %s", probe.url)
	}
	if runtime.GOOS == "js" {
		if probe.header.Get("js.fetch:redirect") != "error" || probe.header.Get("js.fetch:credentials") != "omit" {
			t.Fatalf("unexpected probe fetch options: %v", probe.header)
		}
		probe.header.Del("js.fetch:redirect")
		probe.header.Del("js.fetch:credentials")
	}
	if probe.method != http.MethodGet || len(probe.header) != 0 || probe.body {
		t.Errorf("the probe: %s %s with %v, a body %t", probe.method, probe.url, probe.header, probe.body)
	}
	if gate.Weak() {
		t.Error("a gate that read X25519MLKEM768 reads weak")
	}
}

// While a probe is in flight, a second waiter joins it rather than sending another; once it answers, both go on.
func TestTlsGroupWaitersShareOneProbe(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	fetch := &testTlsGroupFetch{answer: func(request *http.Request) (*http.Response, error) {
		close(started)
		select {
		case <-release:
		case <-request.Context().Done():
			return nil, request.Context().Err()
		}
		answer, _ := testTlsGroupAnswer(TlsGroupRequired)
		return answer, nil
	}}
	gate := newTestTlsGroupGate(t, fetch)
	first, err := gate.waitOn(t.Context())
	if first == nil || err != nil {
		t.Fatalf("an unread gate answered %v", err)
	}
	<-started
	second, err := gate.waitOn(t.Context())
	if second != first || err != nil {
		t.Fatal("a second waiter did not join the probe in flight")
	}
	ready := make(chan error, 2)
	for range 2 {
		go func() {
			ready <- gate.Ready(t.Context())
		}()
	}
	close(release)
	for range 2 {
		if err := <-ready; err != nil {
			t.Fatal(err)
		}
	}
	if urls := fetch.sentUrls(); len(urls) != 1 {
		t.Fatalf("the waiters sent %v", urls)
	}
}

// An answer naming another group makes the gate weak for its life: every later wait answers weak without a request,
// a request through its transport is refused unsent with its body closed, and an answer naming X25519MLKEM768 after
// undoes nothing. Any group but that one is weak, the classical hybrids and a header line beside it included.
func TestTlsGroupOtherGroupIsWeakForTheGatesLife(t *testing.T) {
	for _, groups := range [][]string{
		{"X25519"},
		{"secp256r1"},
		{"x25519mlkem768"},
		{"SecP256r1MLKEM768"},
		{"0x11eb"},
		{"0x001d"},
		{TlsGroupRequired, "X25519"},
		{"X25519MLKEM768, X25519"},
		{"0x11ec, X25519"},
	} {
		fetch := newTestTlsGroupFetch(groups...)
		gate := newTestTlsGroupGate(t, fetch)
		if err := gate.Ready(t.Context()); !errors.Is(err, ErrTlsGroupWeak) || !gate.Weak() {
			t.Fatalf("an answer naming %q: %v", groups, err)
		}
		if err := gate.Ready(t.Context()); !errors.Is(err, ErrTlsGroupWeak) {
			t.Fatalf("a second wait after %q: %v", groups, err)
		}
		body := &testTlsGroupBody{Reader: strings.NewReader(`{"token":"synthetic"}`)}
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, testTlsGroupApiUrl+"/sidecar/bind", body)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := gate.Transport(fetch).RoundTrip(request); !errors.Is(err, ErrTlsGroupWeak) || !body.closed.Load() {
			t.Fatalf("a request after %q: %v, its body closed %t", groups, err, body.closed.Load())
		}
		if urls := fetch.sentUrls(); len(urls) != 1 {
			t.Fatalf("after %q the gate sent %v", groups, urls)
		}
		answer, _ := testTlsGroupAnswer(TlsGroupRequired)
		if err := gate.read(request.URL, answer); !errors.Is(err, ErrTlsGroupWeak) || !gate.Weak() {
			t.Fatalf("X25519MLKEM768 after %q undid weak: %v", groups, err)
		}
	}
}

// The header is a list, as a browser's fetch joins repeated lines with commas: repeated X25519MLKEM768, in one line or
// two, with spaces or an empty element beside it, makes the gate ready, as does its codepoint as nginx prints it, in
// either case, and a header whose every element is empty names no group and leaves it unread. Another group among
// them is weak (TestTlsGroupOtherGroupIsWeakForTheGatesLife).
func TestTlsGroupHeaderIsAList(t *testing.T) {
	for _, groups := range [][]string{
		{"X25519MLKEM768, X25519MLKEM768"},
		{TlsGroupRequired, TlsGroupRequired},
		{" X25519MLKEM768 ,"},
		{"", TlsGroupRequired},
		{"0x11ec"},
		{"0x11EC", TlsGroupRequired},
	} {
		gate := newTestTlsGroupGate(t, newTestTlsGroupFetch(groups...))
		if err := gate.Ready(t.Context()); err != nil || gate.Weak() {
			t.Errorf("an answer naming %q: %v", groups, err)
		}
	}
	for _, groups := range [][]string{
		{""},
		{" , ", ","},
	} {
		gate := newTestTlsGroupGate(t, newTestTlsGroupFetch(groups...))
		if err := gate.Ready(t.Context()); !errors.Is(err, ErrTlsGroupUnread) || gate.Weak() {
			t.Errorf("an answer naming %q: %v", groups, err)
		}
	}
}

// A probe whose answer names no group, or that gets no answer, leaves the gate unread: the wait answers unread, never
// cancelled, even where the fetch failed for a deadline, and the next wait probes again.
func TestTlsGroupUnnamedAnswerLeavesItUnread(t *testing.T) {
	answers := []func() (*http.Response, error){
		func() (*http.Response, error) {
			answer, _ := testTlsGroupAnswer()
			return answer, nil
		},
		func() (*http.Response, error) {
			return nil, fmt.Errorf("fetch failed: %w", context.DeadlineExceeded)
		},
		func() (*http.Response, error) {
			answer, _ := testTlsGroupAnswer(TlsGroupRequired)
			return answer, nil
		},
	}
	fetch := &testTlsGroupFetch{}
	fetch.answer = func(request *http.Request) (*http.Response, error) {
		return answers[len(fetch.sentRequests())-1]()
	}
	gate := newTestTlsGroupGate(t, fetch)
	for i := range 2 {
		err := gate.Ready(t.Context())
		if !errors.Is(err, ErrTlsGroupUnread) || errors.Is(err, context.DeadlineExceeded) || gate.Weak() {
			t.Fatalf("probe %d: %v", i, err)
		}
		if code := codeOf(err); code != CodeUnavailable {
			t.Fatalf("probe %d answers %s", i, code)
		}
	}
	if err := gate.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	if urls := fetch.sentUrls(); len(urls) != 3 {
		t.Fatalf("the gate sent %v", urls)
	}
}

// A request through the gate's transport waits for the gate before it leaves: one whose context ends while the probe
// is in flight is never sent, and one after the probe read X25519MLKEM768 goes out and its answer is opened.
func TestTlsGroupTransportHoldsRequestsUntilRead(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	fetch := &testTlsGroupFetch{}
	fetch.answer = func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/hello" {
			close(started)
			select {
			case <-release:
			case <-request.Context().Done():
				return nil, request.Context().Err()
			}
		}
		answer, _ := testTlsGroupAnswer(TlsGroupRequired)
		return answer, nil
	}
	gate := newTestTlsGroupGate(t, fetch)
	transport := gate.Transport(fetch)
	ctx, cancel := context.WithCancel(t.Context())
	held, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://evs.tlstest.example:8443/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	heldDone := make(chan error, 1)
	go func() {
		_, err := transport.RoundTrip(held)
		heldDone <- err
	}()
	select {
	case <-started:
	case err := <-heldDone:
		t.Fatalf("a request answered %v before the gate probed, the fetch sent %v", err, fetch.sentUrls())
	}
	cancel()
	if err := <-heldDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("a request whose context ended while the gate was unread: %v", err)
	}
	if urls := fetch.sentUrls(); len(urls) != 1 || !strings.HasPrefix(urls[0], testTlsGroupApiUrl+"/hello?tls_probe=") {
		t.Fatalf("before the probe answered the gate sent %v", urls)
	}
	close(release)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://evs.tlstest.example:8443/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := transport.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	if content, err := io.ReadAll(response.Body); err != nil || string(content) != "{}" {
		t.Fatalf("the opened answer: %q, %v", content, err)
	}
	if urls := fetch.sentUrls(); len(urls) != 2 || urls[1] != "https://evs.tlstest.example:8443/repo" {
		t.Fatalf("the gate sent %v", urls)
	}
}

// Each answer from the network's hosts is read as it arrives, their origins compared as hosts are, case aside: one
// naming no group is dropped and leaves the gate as it was, one naming another group is dropped and makes the gate weak,
// and an answer from another origin, which no lb of the network's ends, is not read.
func TestTlsGroupTransportReadsEachAnswer(t *testing.T) {
	type answerCase struct {
		url    string
		groups []string
		err    error
		weak   bool
	}
	for _, c := range []answerCase{
		{url: testTlsGroupApiUrl + "/network/config", groups: []string{TlsGroupRequired}},
		{url: "https://AUTH.tlstest.example/auth/refresh", groups: []string{TlsGroupRequired}},
		{url: "https://evs.tlstest.example:8443/repo", err: ErrTlsGroupUnread},
		{url: "https://auth.tlstest.example/auth/refresh", groups: []string{"X25519"}, err: ErrTlsGroupWeak, weak: true},
		{url: "https://auth.tlstest.example:443/auth/refresh", err: ErrTlsGroupUnread},
		{url: "https://evs.tlstest.example/repo", groups: []string{"X25519"}},
		{url: "https://models.tlstest.example/model.gguf"},
	} {
		fetch := &testTlsGroupFetch{}
		var body *testTlsGroupBody
		fetch.answer = func(request *http.Request) (*http.Response, error) {
			if request.URL.Path == "/hello" {
				answer, _ := testTlsGroupAnswer(TlsGroupRequired)
				return answer, nil
			}
			var answer *http.Response
			answer, body = testTlsGroupAnswer(c.groups...)
			return answer, nil
		}
		gate := newTestTlsGroupGate(t, fetch)
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, c.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := gate.Transport(fetch).RoundTrip(request)
		switch {
		case c.err == nil && (err != nil || response == nil || body.closed.Load()):
			t.Errorf("%s naming %q: %v", c.url, c.groups, err)
		case c.err != nil && (!errors.Is(err, c.err) || response != nil || !body.closed.Load()):
			t.Errorf("%s naming %q: %v, want %v with its body closed", c.url, c.groups, err, c.err)
		case gate.Weak() != c.weak:
			t.Errorf("after %s naming %q the gate reads weak %t", c.url, c.groups, gate.Weak())
		case !c.weak && gate.Ready(t.Context()) != nil:
			t.Errorf("after %s naming %q the gate is no longer ready", c.url, c.groups)
		}
	}
}

// A probe takes fresh evidence on every retry. A response delivered by a
// different origin supplies no evidence for the requested service.
func TestTlsGroupRequiresFreshEvidenceFromTheRequestedService(t *testing.T) {
	other, err := http.NewRequest(http.MethodGet, "https://other.tlstest.example/answer", nil)
	if err != nil {
		t.Fatal(err)
	}
	fetch := &testTlsGroupFetch{answer: func(request *http.Request) (*http.Response, error) {
		response, _ := testTlsGroupAnswer(TlsGroupRequired)
		response.Request = other
		return response, nil
	}}
	gate := newTestTlsGroupGate(t, fetch)
	for range 2 {
		if err := gate.Ready(t.Context()); !errors.Is(err, ErrTlsGroupUnread) {
			t.Fatalf("redirected probe: %v", err)
		}
	}
	urls := fetch.sentUrls()
	if len(urls) != 2 || urls[0] == urls[1] {
		t.Fatalf("the probe reused cacheable evidence: %v", urls)
	}
	fetch.answer = newTestTlsGroupFetch(TlsGroupRequired).answer
	if err := gate.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	response, body := testTlsGroupAnswer(TlsGroupRequired)
	response.Request = other
	fetch.answer = func(request *http.Request) (*http.Response, error) {
		if request.Header.Get("Cache-Control") != "no-cache, no-store" {
			t.Errorf("service read omitted cache control")
		}
		return response, nil
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, testTlsGroupApiUrl+"/read", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Transport(fetch).RoundTrip(request); !errors.Is(err, ErrTlsGroupUnread) || !body.closed.Load() {
		t.Fatalf("redirected service response: %v; closed %t", err, body.closed.Load())
	}
}

// A gate needs api's absolute url and a fetch, and a service url it can compare.
func TestTlsGroupGateRefusesArgsItCannotRead(t *testing.T) {
	fetch := newTestTlsGroupFetch(TlsGroupRequired)
	for name, args := range map[string]*TlsGroupArgs{
		"no args":                 nil,
		"no fetch":                {ApiUrl: testTlsGroupApiUrl},
		"no api url":              {Transport: fetch},
		"a plaintext api url":     {ApiUrl: "http://api.tlstest.example", Transport: fetch},
		"a plaintext service url": {ApiUrl: testTlsGroupApiUrl, ServiceUrls: []string{"http://evs.tlstest.example"}, Transport: fetch},
		"a relative api url":      {ApiUrl: "/api", Transport: fetch},
		"a relative service url":  {ApiUrl: testTlsGroupApiUrl, ServiceUrls: []string{"evs.tlstest.example"}, Transport: fetch},
		"a service url not a url": {ApiUrl: testTlsGroupApiUrl, ServiceUrls: []string{"https://evs.tlstest.example:x"}, Transport: fetch},
	} {
		if _, err := NewTlsGroupGate(t.Context(), args); err == nil {
			t.Errorf("a gate on %s", name)
		}
	}
	if len(fetch.sentRequests()) != 0 {
		t.Fatal("a refused gate probed")
	}
}

// A Worker's sidecar for the gate's tests: enrolled or not as the test makes it, counting its sign-outs.
type testTlsGroupSidecar struct {
	stateLock   sync.Mutex
	identity    *sidecar.SidecarIdentity
	logoutCount int
}

func (self *testTlsGroupSidecar) Identity() *sidecar.SidecarIdentity {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.identity
}

func (self *testTlsGroupSidecar) Status() sidecar.SidecarStatus {
	return sidecar.SidecarStatus{State: sidecar.SidecarStateOnline, Generation: 1}
}

func (self *testTlsGroupSidecar) Logout(ctx context.Context) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.logoutCount += 1
	return nil
}

func (self *testTlsGroupSidecar) logouts() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.logoutCount
}

// A Worker behind gate, enrolled or not, and how many times an operation reached each of its seams.
type testTlsGroupWorker struct {
	worker  *Worker
	sidecar *testTlsGroupSidecar
	seams   atomic.Int32
	enrolls atomic.Int32
}

func newTestTlsGroupWorker(t *testing.T, gate *TlsGroupGate, enrolled bool) *testTlsGroupWorker {
	t.Helper()
	self := &testTlsGroupWorker{sidecar: &testTlsGroupSidecar{}}
	if enrolled {
		self.sidecar.identity = &sidecar.SidecarIdentity{NetworkId: sidecar.NewId(), SidecarId: sidecar.NewId(), ClientId: sidecar.NewId(), Generation: 1}
	}
	worker, err := NewWorker(&WorkerArgs{
		Sidecar: self.sidecar,
		Enroll: func(ctx context.Context, code string) error {
			self.enrolls.Add(1)
			return nil
		},
		Admission: func() *AdmissionView {
			return &AdmissionView{State: "waiting"}
		},
		Repo: func(repoId sidecar.Id) (WorkerRepo, error) {
			self.seams.Add(1)
			return nil, sidecar.ErrSidecarNoIdentity
		},
		Records: func() (WorkerRecords, error) {
			self.seams.Add(1)
			return nil, sidecar.ErrSidecarNoIdentity
		},
		TlsGroup: gate,
	})
	if err != nil {
		t.Fatal(err)
	}
	self.worker = worker
	return self
}

// A list of a repo, which reaches the repo seam where the gate lets it.
func testTlsGroupList(id string) *Request {
	return &Request{Id: id, Operation: OperationList, RepoId: sidecar.NewId().String()}
}

// An enrolled Worker's operations wait for the gate: after another group each answers update_browser with its fixed
// message and reaches no seam, sign_out signing nothing, and only search_cancel, which ends a search the Worker holds,
// goes on, never waiting; where no answer named a group they answer unavailable, where the caller left first cancelled,
// and once the gate read X25519MLKEM768 they reach their seams.
func TestTlsGroupWorkerOpensNothingBeforeTheGroup(t *testing.T) {
	weak := newTestTlsGroupWorker(t, newTestTlsGroupGate(t, newTestTlsGroupFetch("X25519")), true)
	for _, request := range []*Request{
		testTlsGroupList("l"),
		{Id: "r", Operation: OperationRecordView, LogId: sidecar.NewId().String()},
		{Id: "a", Operation: OperationAdmissionStatus},
		{Id: "o", Operation: OperationSignOut},
	} {
		reply := weak.worker.Handle(t.Context(), request)
		if reply.Ok || reply.Id != request.Id || reply.Code != CodeUpdateBrowser || reply.Message != codeMessages[CodeUpdateBrowser] {
			t.Errorf("%s after another group: %+v", request.Operation, reply)
		}
	}
	if weak.seams.Load() != 0 || weak.sidecar.logouts() != 0 {
		t.Fatalf("after another group operations reached %d seams and %d sign-outs", weak.seams.Load(), weak.sidecar.logouts())
	}
	// a context already ended: an operation that waited would answer cancelled
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if reply := weak.worker.Handle(ended, &Request{Id: "c", Operation: OperationSearchCancel, SearchId: strings.Repeat("a", 32)}); !reply.Ok {
		t.Errorf("search_cancel after another group: %+v", reply)
	}

	unread := newTestTlsGroupWorker(t, newTestTlsGroupGate(t, newTestTlsGroupFetch()), true)
	if reply := unread.worker.Handle(t.Context(), testTlsGroupList("u")); reply.Code != CodeUnavailable || unread.seams.Load() != 0 {
		t.Errorf("a list while no answer named a group: %+v, %d seams", reply, unread.seams.Load())
	}
	if reply := unread.worker.Handle(ended, testTlsGroupList("e")); reply.Code != CodeCancelled || unread.seams.Load() != 0 {
		t.Errorf("a list whose caller left: %+v, %d seams", reply, unread.seams.Load())
	}

	ready := newTestTlsGroupWorker(t, newTestTlsGroupGate(t, newTestTlsGroupFetch(TlsGroupRequired)), true)
	if reply := ready.worker.Handle(t.Context(), testTlsGroupList("g")); reply.Code != CodeNotEnrolled || ready.seams.Load() != 1 {
		t.Errorf("a list once the gate read X25519MLKEM768: %+v, %d seams", reply, ready.seams.Load())
	}
	if reply := ready.worker.Handle(t.Context(), &Request{Id: "o", Operation: OperationSignOut}); !reply.Ok || ready.sidecar.logouts() != 1 {
		t.Errorf("sign_out once the gate read X25519MLKEM768: %+v", reply)
	}
}

// An unenrolled Worker holds no key to sign or open with, so its operations probe nothing and answer as before, a bare
// enroll invalid among them, until enroll reaches its mint, which signs and so waits for the gate: after another group
// it answers update_browser and the key-origin document is never asked to redeem the code, and once the gate read
// X25519MLKEM768 it enrolls. After another group every operation answers update_browser.
func TestTlsGroupUnenrolledWorkerWaitsOnlyToEnroll(t *testing.T) {
	fetch := newTestTlsGroupFetch("X25519")
	weak := newTestTlsGroupWorker(t, newTestTlsGroupGate(t, fetch), false)
	if reply := weak.worker.Handle(t.Context(), testTlsGroupList("l")); reply.Code != CodeNotEnrolled || weak.seams.Load() != 1 {
		t.Errorf("an unenrolled list: %+v", reply)
	}
	if reply := weak.worker.Handle(t.Context(), &Request{Id: "a", Operation: OperationAdmissionStatus}); !reply.Ok {
		t.Errorf("an unenrolled admission_status: %+v", reply)
	}
	if reply := weak.worker.Handle(t.Context(), &Request{Id: "b", Operation: OperationEnroll}); reply.Code != CodeInvalid {
		t.Errorf("a bare enroll: %+v", reply)
	}
	if urls := fetch.sentUrls(); len(urls) != 0 {
		t.Fatalf("an unenrolled Worker's reads sent %v", urls)
	}
	if reply := weak.worker.Handle(t.Context(), &Request{Id: "e", Operation: OperationEnroll, Code: "synthetic-one-time-code"}); reply.Code != CodeUpdateBrowser || weak.enrolls.Load() != 0 {
		t.Errorf("enroll after another group: %+v, %d enrollments", reply, weak.enrolls.Load())
	}
	if reply := weak.worker.Handle(t.Context(), &Request{Id: "a2", Operation: OperationAdmissionStatus}); reply.Code != CodeUpdateBrowser {
		t.Errorf("admission_status after another group: %+v", reply)
	}

	ready := newTestTlsGroupWorker(t, newTestTlsGroupGate(t, newTestTlsGroupFetch(TlsGroupRequired)), false)
	if reply := ready.worker.Handle(t.Context(), &Request{Id: "e", Operation: OperationEnroll, Code: "synthetic-one-time-code"}); !reply.Ok || ready.enrolls.Load() != 1 {
		t.Errorf("enroll once the gate read X25519MLKEM768: %+v, %d enrollments", reply, ready.enrolls.Load())
	}
}

// A quick burner mints only once the gate read X25519MLKEM768: after another group quick_burner answers
// update_browser, no mint runs and no close capability reaches the document; an enrolled burner's reads ask for the
// mailbox only once the gate let them; and a malformed request, or one with no code, still answers invalid, probing
// nothing.
func TestTlsGroupQuickBurnerEnrollsOnlyOnceRead(t *testing.T) {
	newBurner := func(groups []string, enrolled bool) (*QuickBurner, *atomic.Int32, *atomic.Int32, *atomic.Int32) {
		mints, closes, mailboxReads := &atomic.Int32{}, &atomic.Int32{}, &atomic.Int32{}
		burnerSidecar := &testTlsGroupSidecar{}
		if enrolled {
			burnerSidecar.identity = &sidecar.SidecarIdentity{NetworkId: sidecar.NewId(), SidecarId: sidecar.NewId(), Generation: 1}
		}
		burner, err := NewQuickBurner(&WorkerArgs{
			Sidecar:  burnerSidecar,
			Repo:     func(repoId sidecar.Id) (WorkerRepo, error) { return nil, sidecar.ErrSidecarNoIdentity },
			Records:  func() (WorkerRecords, error) { return nil, sidecar.ErrSidecarNoIdentity },
			TlsGroup: newTestTlsGroupGate(t, newTestTlsGroupFetch(groups...)),
		}, &QuickBurnerArgs{
			Enroll: func(ctx context.Context, code string) (string, error) {
				mints.Add(1)
				return "synthetic-close-capability", nil
			},
			HandClose: func(closeCapability string) {
				closes.Add(1)
			},
			SharedMailbox: func() (sidecar.Id, bool) {
				mailboxReads.Add(1)
				return sidecar.Id{}, false
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return burner, mints, closes, mailboxReads
	}
	weak, mints, closes, _ := newBurner([]string{"X25519"}, false)
	for _, request := range []*Request{
		{Id: "i", Operation: OperationQuickBurner, Path: "x"},
		{Id: "b", Operation: OperationQuickBurner},
	} {
		if reply := weak.Handle(t.Context(), request); reply.Code != CodeInvalid || weak.worker.args.TlsGroup.Weak() {
			t.Errorf("quick_burner %+v: %+v", request, reply)
		}
	}
	if reply := weak.Handle(t.Context(), &Request{Id: "q", Operation: OperationQuickBurner, Code: "synthetic-one-time-code"}); reply.Code != CodeUpdateBrowser || reply.Id != "q" {
		t.Errorf("quick_burner after another group: %+v", reply)
	}
	if mints.Load() != 0 || closes.Load() != 0 {
		t.Fatalf("after another group the burner minted %d times and handed %d close capabilities", mints.Load(), closes.Load())
	}

	enrolledWeak, _, _, mailboxReads := newBurner([]string{"X25519"}, true)
	if reply := enrolledWeak.Handle(t.Context(), testTlsGroupList("l")); reply.Code != CodeUpdateBrowser || mailboxReads.Load() != 0 {
		t.Errorf("an enrolled burner's list after another group: %+v, %d mailbox reads", reply, mailboxReads.Load())
	}

	ready, mints, closes, _ := newBurner([]string{TlsGroupRequired}, false)
	if reply := ready.Handle(t.Context(), &Request{Id: "q", Operation: OperationQuickBurner, Code: "synthetic-one-time-code"}); !reply.Ok || mints.Load() != 1 || closes.Load() != 1 {
		t.Errorf("quick_burner once the gate read X25519MLKEM768: %+v, %d mints, %d closes", reply, mints.Load(), closes.Load())
	}
}

// What the root wraps the gate's refusal in still answers by its class: update_browser for another group, unavailable
// where none was named.
func TestTlsGroupRefusalsKeepTheirCodeWrapped(t *testing.T) {
	if code := codeOf(fmt.Errorf("evs read: %w", fmt.Errorf("api: %w", ErrTlsGroupWeak))); code != CodeUpdateBrowser {
		t.Errorf("a wrapped weak refusal answers %s", code)
	}
	if code := searchCodeOf(fmt.Errorf("search: %w", ErrTlsGroupWeak)); code != CodeUpdateBrowser {
		t.Errorf("a search's weak refusal answers %s", code)
	}
	if code := codeOf(fmt.Errorf("gkm: %w", ErrTlsGroupUnread)); code != CodeUnavailable {
		t.Errorf("a wrapped unread refusal answers %s", code)
	}
}

// The first device of a Team that isn't paid for: the page says so, and no other refusal of the binding is that.
func TestTeamUnpaidIsACodeOfItsOwn(t *testing.T) {
	unpaid := fmt.Errorf("bind: %w", &sidecar.SidecarApiError{Status: http.StatusConflict, Code: sidecar.SidecarApiCodeTeamUnpaid})
	if reply := errorReply(unpaid); reply.Ok || reply.Code != CodeTeamUnpaid {
		t.Errorf("it answers %+v", reply)
	}
	if code := codeOf(&sidecar.SidecarApiError{Status: http.StatusConflict, Code: sidecar.SidecarApiCodeClientBound}); code != CodeFailed {
		t.Errorf("another conflict answers %s", code)
	}
}
