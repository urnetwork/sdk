package sdk

// Versioned registration against a local api that refuses with 429 and
// Retry-After, through RegisterNetworkClientSyncWithContext and the API's real
// request seam and strategy. The rate limit's waits run on a clock the test
// moves by hand, which records each wait the limit asks for: the waits are
// asserted, never slept. A registration that reaches the server while the test
// expects a wait fails the test at once.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A clock the test moves by hand. Each wait asked of it goes to waits, and its
// timer fires once the clock reaches its end.
type registrationTestClock struct {
	stateLock sync.Mutex
	now       time.Time
	timers    []*registrationTestTimer
	waits     chan time.Duration
}

type registrationTestTimer struct {
	endTime time.Time
	c       chan time.Time
}

func newRegistrationTestClock() *registrationTestClock {
	return &registrationTestClock{
		now:   time.Now(),
		waits: make(chan time.Duration, 1024),
	}
}

func (self *registrationTestClock) Now() time.Time {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.now
}

func (self *registrationTestClock) After(wait time.Duration) <-chan time.Time {
	c := make(chan time.Time, 1)
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		timer := &registrationTestTimer{endTime: self.now.Add(wait), c: c}
		if timer.endTime.After(self.now) {
			self.timers = append(self.timers, timer)
		} else {
			c <- self.now
		}
	}()
	self.waits <- wait
	return c
}

// Moves the clock by d and fires the timers it reaches.
func (self *registrationTestClock) Advance(d time.Duration) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.now = self.now.Add(d)
	pendingTimers := []*registrationTestTimer{}
	for _, timer := range self.timers {
		if timer.endTime.After(self.now) {
			pendingTimers = append(pendingTimers, timer)
		} else {
			timer.c <- self.now
		}
	}
	self.timers = pendingTimers
}

// A local api whose registration route answers each request from its script,
// by its count (from 1), and reports each request's registration id.
type registrationTestServer struct {
	url       string
	requests  chan string
	stateLock sync.Mutex
	count     int
}

func newRegistrationTestServer(t *testing.T, answer func(count int, w http.ResponseWriter, body []byte)) *registrationTestServer {
	t.Helper()
	server := &registrationTestServer{requests: make(chan string, 1024)}
	httpServer := httptest.NewServer(testApiHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
		if err != nil || r.URL.Path != "/network/register-client-v1" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var args RegisterNetworkClientArgs
		if err := json.Unmarshal(body, &args); err != nil {
			t.Errorf("unreadable registration: %v", err)
		}
		count := func() int {
			server.stateLock.Lock()
			defer server.stateLock.Unlock()
			server.count += 1
			return server.count
		}()
		server.requests <- args.RegistrationId
		answer(count, w, body)
	})))
	t.Cleanup(httpServer.Close)
	server.url = httpServer.URL
	return server
}

func (self *registrationTestServer) requestCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.count
}

// The registration id of the next request at the server.
func (self *registrationTestServer) nextRequest(t *testing.T) string {
	t.Helper()
	select {
	case registrationId := <-self.requests:
		return registrationId
	case <-time.After(10 * time.Second):
		t.Fatalf("no registration reached the server")
	}
	return ""
}

// The next wait asked of the clock. Fails when a registration reaches the
// server first: it was sent without its wait.
func (self *registrationTestClock) nextWait(t *testing.T, server *registrationTestServer) time.Duration {
	t.Helper()
	select {
	case wait := <-self.waits:
		return wait
	case <-server.requests:
		t.Fatalf("a registration reached the server without waiting for its turn")
	case <-time.After(10 * time.Second):
		t.Fatalf("no wait was asked for")
	}
	return 0
}

// Answers 429 with a Retry-After of retryAfterSeconds.
func registrationTestRefuse(w http.ResponseWriter, retryAfterSeconds int) {
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds))
	http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
}

// Answers the registration in body with its synthetic identity.
func registrationTestRegister(t *testing.T, w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(networkClientRegistrationTestResponse(t, body))
}

// An API with a strategy of its own on the test's clock, signed in with
// byJwt, as each worker of a registering process builds one.
func newRegistrationTestApi(t *testing.T, apiUrl string, clock *registrationTestClock, byJwt string) *Api {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	settings := connect.DefaultClientStrategySettings()
	settings.EnableNormal = true
	settings.EnableResilient = false
	settings.HttpRateLimitSettings.Now = clock.Now
	settings.HttpRateLimitSettings.After = clock.After
	clientStrategy := connect.NewClientStrategy(ctx, settings)
	api := NewApi(ctx, clientStrategy, apiUrl)
	t.Cleanup(func() {
		api.Close()
		cancel()
		_ = api.CloseAndWait(context.Background())
		clientStrategy.Close()
	})
	api.SetByJwt(byJwt)
	return api
}

// A network credential no other test sends: the rate limits are the
// process's.
func registrationTestNetworkJwt(t *testing.T) string {
	return "synthetic-network-credential-" + t.Name() + "-" + NewId().String()
}

// A registration of its own, for the worker of index i.
func registrationTestArgs(i int) *RegisterNetworkClientArgs {
	args := networkClientRegistrationTestArgs()
	args.RegistrationId = strings.Repeat(strconv.Itoa(i%10), 2) + args.RegistrationId[2:]
	return args
}

type registrationTestResult struct {
	result *RegisterNetworkClientResult
	err    error
}

func registrationTestRegisterAsync(ctx context.Context, api *Api, args *RegisterNetworkClientArgs) chan registrationTestResult {
	c := make(chan registrationTestResult, 1)
	go func() {
		result, err := api.RegisterNetworkClientSyncWithContext(ctx, args)
		c <- registrationTestResult{result: result, err: err}
	}()
	return c
}

func registrationTestAwait(t *testing.T, c chan registrationTestResult) registrationTestResult {
	t.Helper()
	select {
	case r := <-c:
		return r
	case <-time.After(10 * time.Second):
		t.Fatalf("the registration did not return")
	}
	return registrationTestResult{}
}

// The refusal's 429 and Retry-After, when the registration was left
// unresolved for a replay.
func registrationTestRefusal(err error) (*connect.HttpStatusError, bool) {
	var unavailable *NetworkClientRegistrationUnavailableError
	var statusErr *connect.HttpStatusError
	if !errors.As(err, &unavailable) || !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusTooManyRequests {
		return nil, false
	}
	return statusErr, true
}

// A registration the server refused for the network credential's rate is
// left unresolved for a replay, and the replay is not sent until the
// refusal's Retry-After has passed.
func TestNetworkClientRegistrationReplayWaitsRetryAfter(t *testing.T) {
	clock := newRegistrationTestClock()
	server := newRegistrationTestServer(t, func(count int, w http.ResponseWriter, body []byte) {
		if count == 1 {
			registrationTestRefuse(w, 4)
			return
		}
		registrationTestRegister(t, w, body)
	})
	api := newRegistrationTestApi(t, server.url, clock, registrationTestNetworkJwt(t))
	args := networkClientRegistrationTestArgs()

	first := registrationTestAwait(t, registrationTestRegisterAsync(t.Context(), api, args))
	if statusErr, ok := registrationTestRefusal(first.err); !ok || statusErr.RetryAfter != 4*time.Second {
		t.Fatalf("the refused registration = %v, want it unresolved on a 429 that asks for 4s", first.err)
	}
	server.nextRequest(t)

	replay := registrationTestRegisterAsync(t.Context(), api, args)
	wait := clock.nextWait(t, server)
	if wait < 4*time.Second {
		t.Fatalf("the replay waits %s, less than the Retry-After of 4s", wait)
	}
	clock.Advance(wait - time.Millisecond)
	if count := server.requestCount(); count != 1 {
		t.Fatalf("%d registrations reached the server before the Retry-After passed", count)
	}
	clock.Advance(time.Millisecond)
	server.nextRequest(t)
	r := registrationTestAwait(t, replay)
	if r.err != nil || r.result == nil || r.result.Error != nil || r.result.ClientId.String() != "00000000-0000-0000-0000-000000000101" {
		t.Fatalf("the replay after the wait = %+v, %v", r.result, r.err)
	}
}

// Refusals in a row back off: each replay waits at least the upper half of a
// nominal wait that doubles from a second, and never less than Retry-After.
func TestNetworkClientRegistrationConsecutiveRefusalsBackOff(t *testing.T) {
	clock := newRegistrationTestClock()
	server := newRegistrationTestServer(t, func(count int, w http.ResponseWriter, body []byte) {
		registrationTestRefuse(w, 1)
	})
	api := newRegistrationTestApi(t, server.url, clock, registrationTestNetworkJwt(t))
	args := networkClientRegistrationTestArgs()

	if r := registrationTestAwait(t, registrationTestRegisterAsync(t.Context(), api, args)); r.err == nil {
		t.Fatal("the refused registration succeeded")
	}
	server.nextRequest(t)
	minBackoff := connect.DefaultHttpRateLimitSettings().MinBackoff
	for refusalCount := 1; refusalCount <= 5; refusalCount += 1 {
		replay := registrationTestRegisterAsync(t.Context(), api, args)
		wait := clock.nextWait(t, server)
		nominal := minBackoff << (refusalCount - 1)
		if wait < max(nominal/2, time.Second) || max(nominal, time.Second) < wait {
			t.Fatalf("the replay after %d refusals in a row waits %s, want [%s, %s]", refusalCount, wait, max(nominal/2, time.Second), max(nominal, time.Second))
		}
		clock.Advance(wait)
		server.nextRequest(t)
		if r := registrationTestAwait(t, replay); r.err == nil {
			t.Fatalf("refusal %d succeeded", refusalCount+1)
		} else if _, ok := registrationTestRefusal(r.err); !ok {
			t.Fatalf("refusal %d = %v, want it unresolved on a 429", refusalCount+1, r.err)
		}
	}
}

// A registration the API completed is answered again from its result, never
// sent again, and a caller of the same request while it is out waits for it
// rather than sending it too. Another registration still goes.
func TestNetworkClientRegistrationSuccessIsNotReplayed(t *testing.T) {
	clock := newRegistrationTestClock()
	release := make(chan struct{})
	server := newRegistrationTestServer(t, func(count int, w http.ResponseWriter, body []byte) {
		if count == 1 {
			<-release
		}
		registrationTestRegister(t, w, body)
	})
	api := newRegistrationTestApi(t, server.url, clock, registrationTestNetworkJwt(t))
	args := networkClientRegistrationTestArgs()

	first := registrationTestRegisterAsync(t.Context(), api, args)
	server.nextRequest(t)
	// the same request while the first is out
	concurrent := registrationTestRegisterAsync(t.Context(), api, networkClientRegistrationTestArgs())
	close(release)
	for _, c := range []chan registrationTestResult{first, concurrent} {
		r := registrationTestAwait(t, c)
		if r.err != nil || r.result == nil || r.result.Error != nil || r.result.ByClientJwt != "synthetic-client-credential" {
			t.Fatalf("a registration = %+v, %v", r.result, r.err)
		}
	}
	again := registrationTestAwait(t, registrationTestRegisterAsync(t.Context(), api, networkClientRegistrationTestArgs()))
	if again.err != nil || again.result == nil || again.result.ClientId.String() != "00000000-0000-0000-0000-000000000101" || again.result.DeviceId.String() != "00000000-0000-0000-0000-000000000202" {
		t.Fatalf("the completed registration asked again = %+v, %v", again.result, again.err)
	}
	if count := server.requestCount(); count != 1 {
		t.Fatalf("a completed registration was sent %d times", count)
	}

	other := registrationTestAwait(t, registrationTestRegisterAsync(t.Context(), api, registrationTestArgs(7)))
	if other.err != nil || server.requestCount() != 2 {
		t.Fatalf("another registration = %v after %d requests", other.err, server.requestCount())
	}
}

// The workers of one network credential, each with its API and strategy as a
// provider's proxied slots have, share the credential's limit on the route:
// after a refusal none sends until the Retry-After has passed, and then they
// go one at a time, a Retry-After apart.
func TestNetworkClientRegistrationConcurrentCallersShareTheLimit(t *testing.T) {
	clock := newRegistrationTestClock()
	server := newRegistrationTestServer(t, func(count int, w http.ResponseWriter, body []byte) {
		if count == 1 {
			registrationTestRefuse(w, 2)
			return
		}
		registrationTestRegister(t, w, body)
	})
	byJwt := registrationTestNetworkJwt(t)
	workerCount := 4
	apis := []*Api{}
	for i := 0; i < workerCount; i += 1 {
		apis = append(apis, newRegistrationTestApi(t, server.url, clock, byJwt))
	}

	if r := registrationTestAwait(t, registrationTestRegisterAsync(t.Context(), apis[0], registrationTestArgs(0))); r.err == nil {
		t.Fatal("the refused registration succeeded")
	}
	server.nextRequest(t)

	results := []chan registrationTestResult{}
	for i, api := range apis {
		results = append(results, registrationTestRegisterAsync(t.Context(), api, registrationTestArgs(i)))
	}
	for i := 0; i < workerCount; i += 1 {
		if wait := clock.nextWait(t, server); wait < 2*time.Second {
			t.Fatalf("a worker waits %s, less than the Retry-After of 2s", wait)
		}
	}
	for sentCount := 1; sentCount <= workerCount; sentCount += 1 {
		clock.Advance(2 * time.Second)
		server.nextRequest(t)
		for i := 0; i < workerCount-sentCount; i += 1 {
			if wait := clock.nextWait(t, server); wait != 2*time.Second {
				t.Fatalf("a waiting worker waits %s for the next turn, want 2s", wait)
			}
		}
	}
	for _, c := range results {
		if r := registrationTestAwait(t, c); r.err != nil || r.result == nil || r.result.Error != nil {
			t.Fatalf("a worker's registration = %+v, %v", r.result, r.err)
		}
	}
	if count := server.requestCount(); count != 1+workerCount {
		t.Fatalf("%d registrations reached the server, want %d", count, 1+workerCount)
	}
}
