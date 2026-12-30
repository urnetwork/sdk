package sdk

// An api call that crosses the device rpc (an app's remote relays its POST to
// the device process, as the Apple app's calls do while the tunnel is up)
// fails with the kind and the wait a direct call would (SDK-A1): the server's
// Retry-After crosses with its answer, and a forwarded request still
// unanswered at the operation's deadline reads as in progress, since the
// device process's copy may still run, not as an outcome whose copy ended.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A relay of an app's remote to a device process over pipes, both against
// handler: the app's api, whose POSTs go only through the relay.
func newTestingRelayApi(t *testing.T, handler http.HandlerFunc) *Api {
	t.Helper()
	api, _, _ := newTestingRelay(t, handler)
	return api
}

// newTestingRelayApi's relay, with its remote and the dialer of its sessions.
func newTestingRelay(t *testing.T, handler http.HandlerFunc) (*Api, *DeviceRemote, *testingPipeDeviceRpcDialer) {
	t.Helper()
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	extension := testingAuthClientShapeSpaceWithApiUrl(t, ts.URL)
	extension.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, extension)
	dialer := newTestingPipeDeviceRpcDialer(t, testingServeDeviceLocalRpc(t, device))

	app := testingAuthClientShapeSpaceWithApiUrl(t, ts.URL)
	testingSignInAppSpace(t, app, extension)
	auth, err := app.localState.GetAuthStateSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	settings.RequireRemoteApi = true
	remote, err := newDeviceRemoteWithOverrides(
		app.networkSpace,
		auth.GetByClientJwt(),
		auth.GetInstanceId(),
		settings,
		connect.NewId(),
		dialer,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remote.Close)
	if !remote.waitForSync(15 * time.Second) {
		t.Fatal("the remote did not reach the device process")
	}
	return app.networkSpace.GetApi(), remote, dialer
}

func TestRelayedCallFailsWithTheKindAndWaitOfADirectCall(t *testing.T) {
	// the server holds a request until the test ends, so its copy is still
	// running at the operation's deadline
	held := make(chan struct{})
	cases := []struct {
		name   string
		answer func(w http.ResponseWriter, r *http.Request)
		// the call's operation, shortened
		timeout time.Duration
		kind    string
		millis  int64
	}{
		{
			name: "another copy in progress",
			answer: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "3600")
				w.WriteHeader(http.StatusConflict)
				io.WriteString(w, `{"error":"synthetic","code":"idempotency_in_progress"}`)
			},
			timeout: 5 * time.Second,
			kind:    ApiErrorKindInProgress,
			millis:  time.Hour.Milliseconds(),
		},
		{
			name: "busy",
			answer: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusServiceUnavailable)
				io.WriteString(w, `{"error":"synthetic","code":"idempotency_unavailable"}`)
			},
			timeout: 5 * time.Second,
			kind:    ApiErrorKindRetryShortly,
			millis:  2000,
		},
		{
			name: "unanswered at the deadline",
			answer: func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-held:
				case <-r.Context().Done():
				}
			},
			timeout: 500 * time.Millisecond,
			kind:    ApiErrorKindInProgress,
		},
	}
	for _, c := range cases {
		func() {
			api := newTestingRelayApi(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/network/auth-client" {
					// the device process's own api reads are not this test's
					http.NotFound(w, r)
					return
				}
				io.Copy(io.Discard, r.Body)
				c.answer(w, r)
			})
			api.idempotentOperationSettings.Timeout = c.timeout
			// a retry waits past the deadline, unless the server asks less
			api.idempotentOperationSettings.RetryInterval = 2 * c.timeout
			_, err := api.AuthNetworkClientSync(&AuthNetworkClientArgs{DeviceDescription: "relay", DeviceSpec: "relay"})
			if kind, millis := ApiErrorKindFor(err), ApiErrorRetryAfterMillisFor(err); kind != c.kind || millis != c.millis {
				t.Errorf("%s: the relayed call ended with %v, kind %q and wait %d ms; a direct call's are %q and %d ms", c.name, err, kind, millis, c.kind, c.millis)
			}
		}()
	}
	close(held)
}
