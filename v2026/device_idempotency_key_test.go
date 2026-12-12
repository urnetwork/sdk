// An api POST's idempotency key (connect api_idempotency.go) reaches the
// server by every transport a device gives the api: the device rpc relay,
// from an app's remote to the device process that sends the POST, and a
// hosted device's local api, which the server dispatches in process
// (server localclient). One call of the api is one operation: its first
// request gets no answer the operation can know, so the call retries it with
// its key, and a call made again, as a user who tries again makes it, carries
// a new key. The orderings are answers, never timings.
package sdk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The header the server reads the key from (connect.UrIdempotencyKeyHeader),
// named here so the tests also build against an sdk whose relay predates it.
const deviceIdempotencyTestKeyHeader = "X-UR-Idempotency-Key"

// The keys the POSTs of the operations carried, in order.
type deviceIdempotencyTestKeys struct {
	stateLock sync.Mutex
	keys      []string
}

func (self *deviceIdempotencyTestKeys) add(key string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.keys = append(self.keys, key)
	return len(self.keys)
}

func (self *deviceIdempotencyTestKeys) seen() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.keys...)
}

// Fails the test unless the call's retry repeated its first request's key and
// the call made again carried a new one.
func deviceIdempotencyTestCheckKeys(t *testing.T, seen []string) {
	t.Helper()
	if len(seen) != 3 || seen[0] == "" || seen[1] != seen[0] || seen[2] == "" || seen[2] == seen[0] {
		t.Fatalf("keys %q: want the call's retry to repeat its key and the call made again to carry a new one", seen)
	}
}

// An app mints a client through its remote, which relays the POST to the
// device process (DeviceLocalRpc.HttpPostRaw), and the device process sends
// it. The first answer is that another copy is in progress, which crosses the
// relay as the server's answer, so the app's call retries with its key, and a
// server that deduplicates answers the retry with the first mint's client.
// Before the relay carried the key, the device process sent every POST
// without one, and a retry minted again.
func TestDeviceRemoteRelayCarriesTheIdempotencyKey(t *testing.T) {
	posts := &deviceIdempotencyTestKeys{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/network/auth-client" {
			// the device process's own api reads are not this test's
			http.NotFound(w, r)
			return
		}
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		if posts.add(r.Header.Get(deviceIdempotencyTestKeyHeader)) == 1 {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"error":"synthetic","code":"idempotency_in_progress"}`)
			return
		}
		fmt.Fprint(w, `{"by_client_jwt":"synthetic"}`)
	}))
	defer ts.Close()

	// the device process, serving the production device rpc over pipes
	extension := testingAuthClientShapeSpaceWithApiUrl(t, ts.URL)
	extension.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, extension)
	dialer := newTestingPipeDeviceRpcDialer(t, testingServeDeviceLocalRpc(t, device))

	// the app, whose api requests go only through the remote's relay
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

	api := app.networkSpace.GetApi()
	args := &AuthNetworkClientArgs{DeviceDescription: "relay", DeviceSpec: "relay"}
	if result, err := api.AuthNetworkClientSync(args); err != nil || result.ByClientJwt != "synthetic" {
		t.Fatalf("the mint whose first request met a copy in progress failed: %v", err)
	}
	if _, err := api.AuthNetworkClientSync(args); err != nil {
		t.Fatalf("the mint made again failed: %v", err)
	}
	deviceIdempotencyTestCheckKeys(t, posts.seen())
}

// Records the key each local mint carries; the first one's answer is lost.
type localDeviceApiIdempotencyTest struct {
	keys *deviceIdempotencyTestKeys
}

// Answers the device's own refresh as localDeviceApiTest does.
func (self *localDeviceApiIdempotencyTest) Get(ctx context.Context, url, token string) ([]byte, error) {
	return []byte(`{"by_jwt":"synthetic-refreshed-token"}`), nil
}

func (self *localDeviceApiIdempotencyTest) Post(ctx context.Context, url string, body []byte, token string) ([]byte, error) {
	if !strings.HasSuffix(url, "/network/auth-client") {
		return nil, errors.New("synthetic local api: unsupported operation")
	}
	key, _ := connect.IdempotencyKeyFromContext(ctx)
	if self.keys.add(key) == 1 {
		// no status: the operation cannot know whether the mint ran
		return nil, errors.New("synthetic local answer lost")
	}
	return []byte(`{"by_client_jwt":"synthetic"}`), nil
}

// A hosted device's api posts through its local api, which the server runs
// in process (server localclient Authority.Post) under the route's record of
// the key: the key the call's operation chose reaches the local api with the
// request, the same for the call's retry of a mint whose answer was lost, and
// new for the call made again.
func TestHostedLocalApiCarriesTheIdempotencyKey(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	strategy := connect.DefaultClientStrategySettings()
	strategy.EnableResilient = false
	// the budget of a call, its retry after the lost answer included
	strategy.RequestTimeout = 10 * time.Second
	// no api is reachable: the hosted device's requests never leave by http
	space := NewNetworkSpaceWithUrls(ctx, "http://127.0.0.1:1", "ws://127.0.0.1:1", strategy)
	defer space.close()
	local := &localDeviceApiIdempotencyTest{keys: &deviceIdempotencyTestKeys{}}
	settings := DefaultDeviceLocalSettings()
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.HostedIncompatible = true
	settings.LocalApi = local
	device, err := newDeviceLocalWithOverrides(space, "synthetic-device-token", "test", "test", "test", NewId(), settings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	defer device.CloseAndWait(context.Background())

	api := device.GetApi()
	args := &AuthNetworkClientArgs{DeviceDescription: "hosted", DeviceSpec: "hosted"}
	if result, err := api.AuthNetworkClientSyncWithContext(ctx, args); err != nil || result.ByClientJwt != "synthetic" {
		t.Fatalf("the local mint whose answer was lost failed: %v", err)
	}
	if _, err := api.AuthNetworkClientSyncWithContext(ctx, args); err != nil {
		t.Fatalf("the local mint made again failed: %v", err)
	}
	deviceIdempotencyTestCheckKeys(t, local.keys.seen())
}
