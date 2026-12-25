package sdk

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// A platform-auth policy with no pinned root, PQ-on or off: enough to say
// whether the client asks for the platform's signatures.
func newTestKeyHistoryPolicy(t *testing.T, postQuantum bool) *connect.PlatformAuthPolicy {
	t.Helper()
	roots, err := protocol.NewPlatformRoots()
	if err != nil {
		t.Fatal(err)
	}
	policy := connect.NewPlatformAuthPolicy(roots, nil, nil, "2026.12.10", connect.DefaultPlatformAuthSettings())
	policy.SetPostQuantum(postQuantum)
	return policy
}

// A history route that records the queries it was asked with.
type testKeyHistoryRoute struct {
	server    *httptest.Server
	stateLock sync.Mutex
	queries   []url.Values
}

func newTestKeyHistoryRoute(t *testing.T) *testKeyHistoryRoute {
	t.Helper()
	route := &testKeyHistoryRoute{}
	route.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/history") {
			http.NotFound(w, r)
			return
		}
		func() {
			route.stateLock.Lock()
			defer route.stateLock.Unlock()
			route.queries = append(route.queries, r.URL.Query())
		}()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(&connect.GetClientKeyHistoryResult{History: [][]byte{{1, 2, 3}}})
	}))
	t.Cleanup(route.server.Close)
	return route
}

// The queries it was asked with so far, in order. One read can ask more than
// once, as the strategy tries several dialers, and a copy can arrive after the
// read has its answer.
func (self *testKeyHistoryRoute) asked() []url.Values {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.queries)
}

// A device's client settings check the key history's post-quantum attestation
// with the strategy's policy (G6): the sessions read the whole history answer,
// which a PQ-on client asks to carry the attestation and a PQ-off client does
// not. Each client reads from a route of its own, so a late copy of the other
// client's read is not taken for its own.
func TestDeviceClientSettingsCheckKeyHistoryAttestations(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, postQuantum := range []bool{true, false} {
		route := newTestKeyHistoryRoute(t)
		policy := newTestKeyHistoryPolicy(t, postQuantum)
		strategySettings := connect.DefaultClientStrategySettings()
		strategySettings.PlatformAuthPolicy = policy
		strategy := connect.NewClientStrategy(ctx, strategySettings)
		defer strategy.Close()

		clientSettings := newDeviceClientSettings(connect.DefaultClientSettings(), route.server.URL, strategy)
		encryption := clientSettings.EncryptionSettings
		if encryption.PlatformAuthPolicy != policy {
			t.Fatalf("post quantum %t: the sessions do not check with the strategy's policy", postQuantum)
		}
		if encryption.NewPeerClientKeyHistoryResultFetcher == nil || encryption.NewPeerClientKeyHistoryFetcher == nil {
			t.Fatalf("post quantum %t: a history fetcher is missing", postQuantum)
		}
		result, err := encryption.NewPeerClientKeyHistoryResultFetcher(connect.NewId())(ctx)
		if err != nil || len(result.History) != 1 {
			t.Fatalf("post quantum %t: the history read: %v %v", postQuantum, result, err)
		}
		queries := route.asked()
		if len(queries) == 0 {
			t.Fatalf("post quantum %t: the read did not reach the route", postQuantum)
		}
		for _, query := range queries {
			if asks := query.Get(connect.PlatformSignatureRequestParameter) == connect.PlatformAuthRequestVersion; asks != postQuantum {
				t.Fatalf("post quantum %t: the read asked %t (%v)", postQuantum, asks, query)
			}
		}
	}
}

// A caller's own history fetcher is the one the sessions use: no default
// whole-answer fetcher is installed beside it.
func TestDeviceClientSettingsKeepACallersHistoryFetcher(t *testing.T) {
	settings := connect.DefaultClientSettings()
	settings.EncryptionSettings.NewPeerClientKeyHistoryFetcher = func(peerId connect.Id) func(context.Context) ([][]byte, error) {
		return func(ctx context.Context) ([][]byte, error) { return nil, nil }
	}
	clientSettings := newDeviceClientSettings(settings, "https://api.example", nil)
	if clientSettings.EncryptionSettings.NewPeerClientKeyHistoryResultFetcher != nil {
		t.Fatal("a default whole-answer fetcher replaced the caller's history fetcher")
	}
}

// A local api device reads the whole history answer through its own
// authority, never the api directly, asking for the attestation only when
// its settings' policy is PQ-on.
func TestHostedLocalKeyHistoryResultFetcherAsksThroughTheLocalApi(t *testing.T) {
	for _, postQuantum := range []bool{true, false} {
		local := &testKeyHistoryLocalApi{}
		settings := connect.DefaultClientSettings()
		settings.EncryptionSettings.PlatformAuthPolicy = newTestKeyHistoryPolicy(t, postQuantum)
		settings.EncryptionSettings.NewPeerClientKeyHistoryResultFetcher = func(peerId connect.Id) func(context.Context) (*connect.GetClientKeyHistoryResult, error) {
			return func(ctx context.Context) (*connect.GetClientKeyHistoryResult, error) {
				t.Error("the default fetcher read the api directly")
				return nil, nil
			}
		}
		applyLocalDeviceApiKeyFetchers(settings, local, "https://control.example")
		result, err := settings.EncryptionSettings.NewPeerClientKeyHistoryResultFetcher(connect.NewId())(t.Context())
		if err != nil || len(result.History) != 1 {
			t.Fatalf("post quantum %t: the history read: %v %v", postQuantum, result, err)
		}
		if asks := strings.Contains(local.lastUrl, connect.PlatformSignatureRequestParameter+"="+connect.PlatformAuthRequestVersion); asks != postQuantum {
			t.Fatalf("post quantum %t: the local read %q asked %t", postQuantum, local.lastUrl, asks)
		}
	}
}

// A local api that answers every history read and records its url.
type testKeyHistoryLocalApi struct {
	lastUrl string
}

func (self *testKeyHistoryLocalApi) Get(ctx context.Context, url string, token string) ([]byte, error) {
	self.lastUrl = url
	return json.Marshal(&connect.GetClientKeyHistoryResult{History: [][]byte{{1, 2, 3}}})
}

func (self *testKeyHistoryLocalApi) Post(context.Context, string, []byte, string) ([]byte, error) {
	return []byte(`{}`), nil
}
