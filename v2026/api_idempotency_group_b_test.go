package sdk

// The idempotency keys of group B's calls (the server's
// api/route_idempotency.go): a sign-in, a code redemption, an API key, a
// seedphrase, a WireGuard config, an OpenVPN profile, and an exit rotation of a
// proxy and of the device. One call is one operation: a request whose outcome
// is unknown (here the server's answer that another copy of it is in progress)
// is retried inside the call with the call's key, so a server that
// deduplicates answers the retry with what the first request did, and a call
// made again, as a user who tries again makes it, is a new operation with a new
// key. These tests name the header themselves and reach the device's rotation
// through its own loop, so they also run against an sdk without keys, where
// they fail.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Answers a request whose idempotency key the test server sees for the first
// time as the server's record answers a copy of a request in progress.
func writeApiIdempotencyTestInProgress(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	fmt.Fprint(w, `{"error":"synthetic","code":"idempotency_in_progress"}`)
}

// The retry inside the first call repeated its key, and the call made again
// carried a new one.
func requireApiIdempotencyTestRetryKeys(t *testing.T, name string, seen []string) {
	t.Helper()
	if len(seen) != 3 || seen[0] == "" || seen[1] != seen[0] || seen[2] == "" || seen[2] == seen[0] {
		t.Errorf("%s: keys %v, want the retry inside the call to repeat its key and the call made again to carry a new one", name, seen)
	}
}

func TestApiGroupBCallRetriesItsUnknownOutcomeWithItsKey(t *testing.T) {
	ctx := context.Background()
	// the network routes are sent with a network credential; the test server
	// reads none
	networkJwt := testingJwt(map[string]any{"network_id": connect.NewId().String(), "user_id": connect.NewId().String()})
	// the proxy every call names
	proxyClientId := NewId()
	for _, c := range []struct {
		path   string
		answer string
		call   func(api *Api) error
	}{
		{
			path:   "/auth/login",
			answer: `{"network":{"by_jwt":"synthetic"}}`,
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*AuthLoginResult](ctx)
				api.AuthLogin(&AuthLoginArgs{AuthJwt: "synthetic", AuthJwtType: "google"}, callback)
				return awaitApiResult(t, results, "the sign-in never answered").Error
			},
		},
		{
			path:   "/account/api-key",
			answer: `{"api_key":"urn_synthetic"}`,
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*CreateApiKeyResult](ctx)
				api.CreateApiKey(&CreateApiKeyArgs{Name: "synthetic"}, callback)
				return awaitApiResult(t, results, "the API key never answered").Error
			},
		},
		{
			path:   "/auth/generate-seedphrase",
			answer: `{"seedphrase":"synthetic"}`,
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*GenerateSeedphraseResult](ctx)
				api.GenerateSeedphrase(&GenerateSeedphraseArgs{}, callback)
				return awaitApiResult(t, results, "the seedphrase never answered").Error
			},
		},
		{
			path:   "/auth/regenerate-seedphrase",
			answer: `{"seedphrase":"synthetic"}`,
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*RegenerateSeedphraseResult](ctx)
				api.RegenerateSeedphrase(&RegenerateSeedphraseArgs{}, callback)
				return awaitApiResult(t, results, "the new seedphrase never answered").Error
			},
		},
		{
			path:   "/network/proxy/wg-config",
			answer: `{}`,
			call: func(api *Api) error {
				_, err := api.CreateProxyWgConfigSync(&CreateProxyWgConfigArgs{ClientId: proxyClientId})
				return err
			},
		},
		{
			path:   "/network/proxy/openvpn-profile",
			answer: `{}`,
			call: func(api *Api) error {
				_, err := api.CreateProxyOpenVpnProfileSync(&CreateProxyOpenVpnProfileArgs{ClientId: proxyClientId})
				return err
			},
		},
		{
			path:   "/network/proxy/rotate-exit",
			answer: `{}`,
			call: func(api *Api) error {
				_, err := api.RotateProxyExitSync(&RotateProxyExitArgs{ClientId: proxyClientId})
				return err
			},
		},
	} {
		keys := &apiIdempotencyTestKeys{}
		_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != c.path {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			io.Copy(io.Discard, r.Body)
			if keys.add(r.Header.Get(apiIdempotencyTestKeyHeader)) == 1 {
				writeApiIdempotencyTestInProgress(w)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, c.answer)
		}))
		api.SetByJwt(networkJwt)
		// each call reports on its own, so every call's keys are checked
		if err := c.call(api); err != nil {
			t.Errorf("%s: the call whose first request met a copy in progress failed: %v", c.path, err)
			continue
		}
		if err := c.call(api); err != nil {
			t.Errorf("%s: the call made again failed: %v", c.path, err)
			continue
		}
		requireApiIdempotencyTestRetryKeys(t, c.path, keys.seen())
	}
}

// A code redemption is one operation whose key is its request id: a request
// whose outcome is unknown is retried inside the call with the same id, which
// the server redeems the code once for, and a redemption made again carries a
// new id. A caller's own id is sent as it is. Before, each call drew an id but
// nothing retried inside the call, so the caller's retry, under another id,
// redeemed the code again: a single-use code was refused as used, and a code of
// several uses spent another use on another session.
func TestApiAuthCodeLoginRetriesItsUnknownOutcomeWithItsRequestId(t *testing.T) {
	requestIds := &apiIdempotencyTestKeys{}
	headerKeys := &apiIdempotencyTestKeys{}
	_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/code-login" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body struct {
			AuthCode  string `json:"auth_code"`
			RequestId string `json:"request_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.AuthCode == "" {
			http.Error(w, "unreadable", http.StatusBadRequest)
			return
		}
		headerKeys.add(r.Header.Get(apiIdempotencyTestKeyHeader))
		if requestIds.add(body.RequestId) == 1 {
			writeApiIdempotencyTestInProgress(w)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"by_jwt":"synthetic"}`)
	}))
	args := &AuthCodeLoginArgs{AuthCode: "synthetic-code"}

	if _, err := api.AuthCodeLoginSyncWithContext(context.Background(), args); err != nil {
		t.Fatalf("the redemption whose first request met a copy in progress failed: %v", err)
	}
	if _, err := api.AuthCodeLoginSyncWithContext(context.Background(), args); err != nil {
		t.Fatalf("the redemption made again failed: %v", err)
	}
	seen := requestIds.seen()
	requireApiIdempotencyTestRetryKeys(t, "/auth/code-login request ids", seen)
	if keys := headerKeys.seen(); len(keys) != 3 || keys[0] != seen[0] || keys[2] != seen[2] {
		t.Errorf("request ids %v under keys %v: want each call's request id to be its key", seen, keys)
	}
	if args.RequestId != nil {
		t.Errorf("the caller's args were changed: request id %v", args.RequestId)
	}

	callerRequestId := NewId()
	if _, err := api.AuthCodeLoginSyncWithContext(context.Background(), &AuthCodeLoginArgs{AuthCode: "synthetic-code", RequestId: callerRequestId}); err != nil {
		t.Fatalf("the redemption with the caller's request id failed: %v", err)
	}
	if seen := requestIds.seen(); len(seen) != 4 || seen[3] != callerRequestId.String() {
		t.Errorf("request ids %v: want the caller's %s sent as it is", seen, callerRequestId.String())
	}
}

// The device's rotation (RotateUniqueIp) is one operation per rotate signal its
// loop takes: a rotate request whose outcome is unknown is retried with the
// rotation's key, which a server that deduplicates answers with the exit it
// moved to, and the next signal carries a new key.
func TestDeviceUniqueExitRotationRetriesItsUnknownOutcomeWithItsKey(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clientJwt := testingJwt(map[string]any{"network_id": connect.NewId().String(), "client_id": connect.NewId().String()})
	keys := &apiIdempotencyTestKeys{}
	rotateRequests := make(chan struct{}, 16)
	providerClientId := connect.NewId()
	_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		switch r.URL.Path {
		case "/network/client-exit/rotate":
			n := keys.add(r.Header.Get(apiIdempotencyTestKeyHeader))
			rotateRequests <- struct{}{}
			if n == 1 {
				writeApiIdempotencyTestInProgress(w)
				return
			}
		case "/network/client-exit":
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		exitProviderClientId := providerClientId
		if r.URL.Path == "/network/client-exit/rotate" {
			exitProviderClientId = connect.NewId()
		}
		fmt.Fprintf(w, `{"exit":{"exit_id":%q,"provider_client_id":%q,"state":"assigned","replace_mode":"auto"}}`, connect.NewId().String(), exitProviderClientId.String())
	}))
	device := &DeviceLocal{api: api, byJwt: clientJwt}
	rotationStates := make(chan string, 16)
	controller := newDeviceUniqueExit(ctx, defaultDeviceUniqueExitSettings(), &deviceUniqueExitApi{device: device}, nil, nil, nil, func(rotationState string) func() {
		rotationStates <- rotationState
		return nil
	})
	controller.update(uniqueExitWant{uniqueIp: true, enabled: true, locationId: connect.NewId()})
	waitRotateRequest := func(name string) {
		t.Helper()
		select {
		case <-rotateRequests:
		case <-time.After(10 * time.Second):
			t.Fatalf("the server received no %s", name)
		}
	}
	waitRotationState := func(want string) {
		t.Helper()
		timeout := time.After(10 * time.Second)
		for {
			select {
			case rotationState := <-rotationStates:
				if rotationState == want {
					return
				}
			case <-timeout:
				t.Fatalf("the rotation state did not become %q", want)
			}
		}
	}

	// there is an exit to move once the first one came
	waitRotationState(UniqueIpRotationStateReady)
	if !controller.rotate() {
		t.Fatal("the loop took no rotation")
	}
	waitRotateRequest("rotation")
	waitRotateRequest("retry of the rotation whose outcome was unknown")
	// a rotation asked for before the answer is the one that runs
	waitRotationState(UniqueIpRotationStateChanged)
	if !controller.rotate() {
		t.Fatal("the loop took no second rotation")
	}
	waitRotateRequest("second rotation")

	requireApiIdempotencyTestRetryKeys(t, "/network/client-exit/rotate", keys.seen())
}
