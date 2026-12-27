package sdk

// connect says that a call was not sent also when the call only waited too long
// for its turn. Signing in again does not help such a call, so its kind is not
// ApiErrorKindNotSent, directly and across the device rpc.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

func TestApiCallHeldBackByTheRateLimitDoesNotAskToSignInAgain(t *testing.T) {
	requestCount := atomic.Int64{}
	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/network/auth-client" {
			http.NotFound(w, r)
			return
		}
		io.Copy(io.Discard, r.Body)
		requestCount.Add(1)
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusTooManyRequests)
	}

	direct := func(t *testing.T) *Api {
		ts := httptest.NewServer(http.HandlerFunc(handler))
		t.Cleanup(ts.Close)
		space := testingAuthClientShapeSpaceWithApiUrl(t, ts.URL)
		space.seedDistinctLogin(t)
		// a limit is kept per credential, so the call carries one
		api := space.networkSpace.GetApi()
		api.SetByJwt(space.adminJwt)
		return api
	}
	relayed := func(t *testing.T) *Api {
		return newTestingRelayApi(t, handler)
	}
	for _, c := range []struct {
		name string
		api  func(t *testing.T) *Api
	}{
		{name: "direct", api: direct},
		{name: "relayed", api: relayed},
	} {
		t.Run(c.name, func(t *testing.T) {
			requestCount.Store(0)
			api := c.api(t)
			// the server refuses the first call, and the limit holds back
			// the second without sending it
			for i := range 2 {
				_, err := api.AuthNetworkClientSync(&AuthNetworkClientArgs{DeviceDescription: "limit", DeviceSpec: "limit"})
				if kind := ApiErrorKindFor(err); kind != ApiErrorKindFailed {
					t.Errorf("call %d ended with %v, kind %q, want %q", i, err, kind, ApiErrorKindFailed)
				}
				if millis := ApiErrorRetryAfterMillisFor(err); millis != (600 * time.Second).Milliseconds() {
					t.Errorf("call %d ended with %v, wait %d ms", i, err, millis)
				}
			}
			if count := requestCount.Load(); count != 1 {
				t.Errorf("the server saw %d requests, want 1", count)
			}
		})
	}
}

// connect marks a request that ended while it waited for its turn as not sent.
// It is a wait and not a refusal for want of a credential, here and across the
// device rpc: the rate limit's refusal crosses with its status and wait, and a
// deadline as a timeout, which a keyed call retries.
func TestApiCallThatWaitedForItsTurnIsNoRefusalToSignIn(t *testing.T) {
	limited := &connect.HttpRateLimitedError{
		RetryAfter: 2 * time.Second,
		Refusal: &connect.HttpStatusError{
			StatusCode: http.StatusTooManyRequests,
			Status:     "429 Too Many Requests",
			Body:       []byte("Too Many Requests\n"),
			RetryAfter: 3 * time.Second,
		},
	}
	for _, c := range []struct {
		name string
		// what connect's marker holds
		cause    error
		status   int
		millis   int64
		timedOut bool
		notSent  bool
	}{
		{name: "the rate limit", cause: limited, status: http.StatusTooManyRequests, millis: 3000},
		{name: "the deadline", cause: context.DeadlineExceeded, timedOut: true},
		// the tree of connect.HttpRequestExhaustedError
		{name: "the deadline, among an exhausted request's causes", cause: errors.Join(context.DeadlineExceeded), timedOut: true},
		{name: "the caller's cancel", cause: context.Canceled},
		{name: "no credential", cause: fmt.Errorf("%w: POST /synthetic", ErrNetworkCredentialRequired), notSent: true},
	} {
		failure := &connect.RequestNotSentError{Err: c.cause}
		crossed := gobRoundTrip(t, newDeviceRemoteHttpResponse(connect.NewId(), nil, failure)).toError()
		for _, err := range []error{failure, crossed} {
			kind := ApiErrorKindFailed
			if c.notSent {
				kind = ApiErrorKindNotSent
			}
			if got := ApiErrorKindFor(err); got != kind {
				t.Errorf("%s: %#v reads as %q, want %q", c.name, err, got, kind)
			}
			if apiErrorNotSent(err) != c.notSent {
				t.Errorf("%s: %#v reads as not sent %t", c.name, err, !c.notSent)
			}
			if apiErrorTimedOut(err) != c.timedOut {
				t.Errorf("%s: %#v reads as timed out %t", c.name, err, !c.timedOut)
			}
			if got := ApiErrorRetryAfterMillisFor(err); got != c.millis {
				t.Errorf("%s: %#v waits %d ms, want %d", c.name, err, got, c.millis)
			}
			var status *connect.HttpStatusError
			if errors.As(err, &status) != (c.status != 0) || status != nil && status.StatusCode != c.status {
				t.Errorf("%s: %#v holds the status %v, want %d", c.name, err, status, c.status)
			}
		}
	}

	// a marker that holds a nil limit has nothing to read
	nilLimit := &connect.RequestNotSentError{Err: (*connect.HttpRateLimitedError)(nil)}
	if kind := ApiErrorKindFor(nilLimit); kind != ApiErrorKindFailed {
		t.Errorf("a nil limit reads as %q", kind)
	}
}
