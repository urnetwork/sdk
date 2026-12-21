package sdk

// The agent key calls of the api (api_agent_key.go) and the agent policy of
// the api key calls, against a local server that answers in the server's
// shapes: what each call sends (its method, path, credential, body or query,
// and an idempotency key on the create alone) and what each decodes.
// TestAgentKeyWireMatchesTheServer reads the server's types, handler and
// routes beside the sdk, and holds the sdk's types, the answers below and the
// requests the tests expect to them, so a field, query parameter or route the
// server gains, drops or renames fails there.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

const (
	agentKeyTestKeyId      = "0193d6c0-0000-7000-8000-000000000001"
	agentKeyTestOtherKeyId = "0193d6c0-0000-7000-8000-000000000003"
	agentKeyTestLocationId = "0193d6c1-0000-7000-8000-000000000002"
	// a synthetic agent key, which the api sends as the network credential
	agentKeyTestApiKey = "urn_synthetic-agent-key"
)

// The route of each call, as the server registers it (server api/api.go).
var agentKeyTestRoutes = map[string]string{
	"/account/api-key":        http.MethodPost,
	"/account/api-keys":       http.MethodGet,
	"/account/api-key/revoke": http.MethodPost,
	"/account/api-key/policy": http.MethodPost,
	"/account/usage":          http.MethodGet,
}

// The query a usage read with every argument sends, as the server's handler
// reads it (server api/handlers/agent_handlers.go GetApiKeyUsage).
var agentKeyTestUsageQueryKeys = []string{"from", "key", "to"}

// The query of a usage read with every argument set.
var agentKeyTestFullUsageQuery = url.Values{"key": {agentKeyTestKeyId}, "from": {"2026-11-21"}, "to": {"2026-12-21"}}

// A policy with every field, as the server writes one (server AgentKeyPolicy).
// The day spend cap is $0: a cap, not none.
const agentKeyTestPolicyJson = `{
	"api_key_id": "` + agentKeyTestKeyId + `",
	"spend_cap_day_nano_usd": 0,
	"spend_cap_month_nano_usd": 25000000000,
	"byte_cap_day": 1073741824,
	"byte_cap_month": 32212254720,
	"locations": ["us", "` + agentKeyTestLocationId + `"],
	"expire_time": "2027-01-21T00:00:00Z",
	"revoke_time": "2026-12-21T10:00:00.123456Z",
	"payment_cap_nano_usd": 2000000000,
	"update_time": "2026-12-21T09:00:00.5Z"
}`

// A policy with no caps, locations, expiry or revoke: what the server keeps
// after a policy update that sets none.
const agentKeyTestEmptyPolicyJson = `{
	"api_key_id": "` + agentKeyTestKeyId + `",
	"update_time": "2026-12-21T09:00:00.5Z"
}`

// The answers of the server's results, each field in one of them at least.
const (
	agentKeyTestRevokeJson        = `{"revoke_time": "2026-12-21T10:00:00.123456Z", "removed_client_count": 2}`
	agentKeyTestRevokeRefusalJson = `{"removed_client_count": 0, "error": {"message": "No such key."}}`
	agentKeyTestPolicyResultJson  = `{"policy": ` + agentKeyTestPolicyJson + `}`
	agentKeyTestPolicyRefusalJson = `{"error": {"message": "The expiry must be in the future."}}`
	agentKeyTestUsageJson         = `{
		"from": "2026-11-21",
		"to": "2026-12-21",
		"days": [
			{
				"key": "` + agentKeyTestKeyId + `",
				"day": "2026-12-20",
				"byte_count": 1048576,
				"enclave_hours": 0.5,
				"model_calls": 7,
				"charge_usd": 0.25,
				"searches": 3,
				"purchase_count": 1,
				"purchase_usd": 1.5,
				"purchases": [
					{"transaction_id": "synthetic-settlement-1", "sku_id": "synthetic-sku", "amount_usd": 1.5}
				]
			},
			{
				"key": "` + agentKeyTestOtherKeyId + `",
				"day": "2026-12-21",
				"byte_count": 0,
				"enclave_hours": 0,
				"model_calls": 0,
				"charge_usd": 0,
				"searches": 1,
				"purchase_count": 0,
				"purchase_usd": 0
			}
		]
	}`
	agentKeyTestUsageRefusalJson = `{"days": null, "error": {"message": "A key sees its own usage only."}}`
	agentKeyTestCreateJson       = `{
		"id": "` + agentKeyTestKeyId + `",
		"api_key": "urn_synthetic-new-key",
		"name": "synthetic agent",
		"agent": ` + agentKeyTestPolicyJson + `
	}`
	agentKeyTestCreateRefusalJson = `{"error": {"message": "payment_cap_usd must be more than $0 and at most $100, x402's largest payment."}}`
	agentKeyTestListJson          = `{
		"api_keys": [
			{"id": "` + agentKeyTestKeyId + `", "name": "synthetic agent", "create_time": "2026-12-20T08:00:00Z", "agent": ` + agentKeyTestPolicyJson + `},
			{"id": "` + agentKeyTestOtherKeyId + `", "name": "synthetic key", "create_time": "2026-12-19T08:00:00Z"}
		]
	}`
	agentKeyTestListRefusalJson = `{"api_keys": null, "error": {"message": "Error getting account api keys"}}`
)

// A request as the test server read it.
type agentKeyTestRequest struct {
	method         string
	path           string
	query          url.Values
	authorization  string
	idempotencyKey string
	// nil for a request without a body
	body map[string]any
}

// The server's answer to a route.
type agentKeyTestAnswer struct {
	status int
	body   string
}

// A test api whose credential is credential, and whose server reads each
// request to a path it has an answer for and answers it; any other path is 404.
func newAgentKeyTestApi(t *testing.T, credential string, answers map[string]agentKeyTestAnswer) (*Api, chan *agentKeyTestRequest) {
	t.Helper()
	requests := make(chan *agentKeyTestRequest, 16)
	_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer, ok := answers[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		request := &agentKeyTestRequest{
			method:         r.Method,
			path:           r.URL.Path,
			query:          r.URL.Query(),
			authorization:  r.Header.Get("Authorization"),
			idempotencyKey: r.Header.Get(apiIdempotencyTestKeyHeader),
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("%s: unreadable body: %v", r.URL.Path, err)
		}
		if 0 < len(body) {
			if err := json.Unmarshal(body, &request.body); err != nil {
				t.Errorf("%s: body is not a json object: %v: %s", r.URL.Path, err, body)
			}
		}
		requests <- request
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(answer.status)
		fmt.Fprint(w, answer.body)
	}))
	api.SetByJwt(credential)
	return api, requests
}

// The result of a call made with a callback.
func agentKeyTestAwait[R any](t *testing.T, call func(callback connect.ApiCallback[R])) (R, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	callback, results := connect.NewBlockingApiCallback[R](ctx)
	call(callback)
	select {
	case result := <-results:
		return result.Result, result.Error
	case <-time.After(time.Minute):
		var empty R
		return empty, errors.New("the call never called back")
	}
}

// The one request a call sent: to path with its route's method and credential,
// with exactly wantBody (nil for none), and a key only when wantKey.
func requireAgentKeyTestRequest(t *testing.T, name string, requests chan *agentKeyTestRequest, path string, credential string, wantBody map[string]any, wantKey bool) *agentKeyTestRequest {
	t.Helper()
	var request *agentKeyTestRequest
	select {
	case request = <-requests:
	default:
		t.Errorf("%s: the server read no request", name)
		return nil
	}
	select {
	case extra := <-requests:
		t.Errorf("%s: the server read a second request: %+v", name, extra)
	default:
	}
	if request.method != agentKeyTestRoutes[path] || request.path != path {
		t.Errorf("%s: %s %s, want %s %s", name, request.method, request.path, agentKeyTestRoutes[path], path)
	}
	if request.authorization != "Bearer "+credential {
		t.Errorf("%s: authorization %q, want the network credential %q", name, request.authorization, "Bearer "+credential)
	}
	if !reflect.DeepEqual(request.body, wantBody) {
		t.Errorf("%s: body %v, want %v", name, request.body, wantBody)
	}
	if wantKey != (request.idempotencyKey != "") {
		t.Errorf("%s: idempotency key %q, want one=%t", name, request.idempotencyKey, wantKey)
	}
	return request
}

func agentKeyTestId(t *testing.T, value string) *Id {
	t.Helper()
	id, err := ParseId(value)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func agentKeyTestTime(t *testing.T, value string) *Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t.Fatal(err)
	}
	return newTime(parsed)
}

func agentKeyTestStrings(list *StringList) []string {
	if list == nil {
		return nil
	}
	return list.getAll()
}

// Fails unless policy is agentKeyTestPolicyJson, every cap set.
func testAssertFullAgentKeyPolicy(t *testing.T, name string, policy *AgentKeyPolicy) {
	t.Helper()
	if policy == nil {
		t.Errorf("%s: the policy was dropped on decode", name)
		return
	}
	if policy.ApiKeyId == nil || policy.ApiKeyId.String() != agentKeyTestKeyId {
		t.Errorf("%s: api_key_id %v", name, policy.ApiKeyId)
	}
	for _, c := range []struct {
		field string
		has   bool
		value int64
		want  int64
	}{
		{"spend_cap_day_nano_usd", policy.HasSpendCapDayNanoUsd, policy.SpendCapDayNanoUsd, 0},
		{"spend_cap_month_nano_usd", policy.HasSpendCapMonthNanoUsd, policy.SpendCapMonthNanoUsd, 25_000_000_000},
		{"byte_cap_day", policy.HasByteCapDay, policy.ByteCapDay, 1024 * 1024 * 1024},
		{"byte_cap_month", policy.HasByteCapMonth, policy.ByteCapMonth, 30 * 1024 * 1024 * 1024},
		{"payment_cap_nano_usd", policy.HasPaymentCapNanoUsd, policy.PaymentCapNanoUsd, 2_000_000_000},
	} {
		if !c.has || c.value != c.want {
			t.Errorf("%s: %s set=%t %d, want set %d", name, c.field, c.has, c.value, c.want)
		}
	}
	if locations := agentKeyTestStrings(policy.Locations); !slices.Equal(locations, []string{"us", agentKeyTestLocationId}) {
		t.Errorf("%s: locations %v", name, locations)
	}
	for _, c := range []struct {
		field string
		value *Time
		want  string
	}{
		{"expire_time", policy.ExpireTime, "2027-01-21T00:00:00Z"},
		{"revoke_time", policy.RevokeTime, "2026-12-21T10:00:00.123456Z"},
		{"update_time", policy.UpdateTime, "2026-12-21T09:00:00.5Z"},
	} {
		if c.value == nil || !c.value.toTime().Equal(agentKeyTestTime(t, c.want).toTime()) {
			t.Errorf("%s: %s %v, want %s", name, c.field, c.value, c.want)
		}
	}
}

// Fails unless policy sets no cap, location, expiry or revoke.
func testAssertEmptyAgentKeyPolicy(t *testing.T, name string, policy *AgentKeyPolicy) {
	t.Helper()
	if policy == nil {
		t.Errorf("%s: the policy was dropped on decode", name)
		return
	}
	if policy.HasSpendCapDayNanoUsd || policy.HasSpendCapMonthNanoUsd || policy.HasByteCapDay ||
		policy.HasByteCapMonth || policy.HasPaymentCapNanoUsd || policy.Locations != nil ||
		policy.ExpireTime != nil || policy.RevokeTime != nil {
		t.Errorf("%s: a policy without caps decoded as %+v", name, policy)
	}
	if policy.ApiKeyId == nil || policy.ApiKeyId.String() != agentKeyTestKeyId || policy.UpdateTime == nil {
		t.Errorf("%s: api_key_id %v, update_time %v", name, policy.ApiKeyId, policy.UpdateTime)
	}
}

// Every part of a policy set, the day spend cap at $0.
func agentKeyTestFullPolicyArgs(t *testing.T) *AgentKeyPolicyArgs {
	locations := NewStringList()
	locations.Add("us")
	locations.Add(agentKeyTestLocationId)
	return &AgentKeyPolicyArgs{
		HasSpendCapDayUsd:   true,
		SpendCapDayUsd:      0,
		HasSpendCapMonthUsd: true,
		SpendCapMonthUsd:    25,
		HasByteCapDayGib:    true,
		ByteCapDayGib:       1,
		HasByteCapMonthGib:  true,
		ByteCapMonthGib:     30,
		Locations:           locations,
		ExpireTime:          agentKeyTestTime(t, "2027-01-21T00:00:00Z"),
		HasPaymentCapUsd:    true,
		PaymentCapUsd:       2,
	}
}

// agentKeyTestFullPolicyArgs as the server reads it.
var agentKeyTestFullPolicyArgsBody = map[string]any{
	"spend_cap_day_usd":   float64(0),
	"spend_cap_month_usd": float64(25),
	"byte_cap_day_gib":    float64(1),
	"byte_cap_month_gib":  float64(30),
	"locations":           []any{"us", agentKeyTestLocationId},
	"expire_time":         "2027-01-21T00:00:00Z",
	"payment_cap_usd":     float64(2),
}

// A revoke sends the key's id and nothing else, with no idempotency key (a
// repeat keeps the first revoke), and decodes when the key was revoked and
// how many of its clients went with it, or the refusal. An agent key may
// revoke itself, so the api sends an API key as the network credential.
func TestRevokeApiKeyCallRoundTrip(t *testing.T) {
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	for _, c := range []struct {
		name       string
		credential string
		answer     string
		check      func(t *testing.T, name string, result *RevokeApiKeyResult)
	}{
		{
			name:       "the network revokes a key",
			credential: networkJwt,
			answer:     agentKeyTestRevokeJson,
			check: func(t *testing.T, name string, result *RevokeApiKeyResult) {
				if result.Error != nil || result.RemovedClientCount != 2 || result.RevokeTime == nil ||
					!result.RevokeTime.toTime().Equal(agentKeyTestTime(t, "2026-12-21T10:00:00.123456Z").toTime()) {
					t.Errorf("%s: %+v", name, result)
				}
			},
		},
		{
			name:       "an agent key revokes a key the network does not have",
			credential: agentKeyTestApiKey,
			answer:     agentKeyTestRevokeRefusalJson,
			check: func(t *testing.T, name string, result *RevokeApiKeyResult) {
				if result.Error == nil || result.Error.Message != "No such key." || result.RevokeTime != nil || result.RemovedClientCount != 0 {
					t.Errorf("%s: %+v", name, result)
				}
			},
		},
	} {
		api, requests := newAgentKeyTestApi(t, c.credential, map[string]agentKeyTestAnswer{
			"/account/api-key/revoke": {status: http.StatusOK, body: c.answer},
		})
		result, err := agentKeyTestAwait(t, func(callback connect.ApiCallback[*RevokeApiKeyResult]) {
			api.RevokeApiKey(&RevokeApiKeyArgs{ApiKeyId: agentKeyTestId(t, agentKeyTestKeyId)}, callback)
		})
		if err != nil || result == nil {
			t.Errorf("%s: result %+v, err %v", c.name, result, err)
			continue
		}
		request := requireAgentKeyTestRequest(t, c.name, requests, "/account/api-key/revoke", c.credential, map[string]any{"id": agentKeyTestKeyId}, false)
		if request != nil && len(request.query) != 0 {
			t.Errorf("%s: a revoke sent a query: %v", c.name, request.query)
		}
		c.check(t, c.name, result)
	}
}

// A policy update sends the key's id and the whole policy, each cap exactly
// when it is set (a $0 cap included), with no idempotency key (the policy
// replaces the one before), and decodes the policy the server keeps, or the
// refusal. An API key that sets a policy is sent, and the server's 403 comes
// back as the status.
func TestSetApiKeyPolicyCallRoundTrip(t *testing.T) {
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	for _, c := range []struct {
		name       string
		credential string
		policy     *AgentKeyPolicyArgs
		wantPolicy map[string]any
		answer     agentKeyTestAnswer
		check      func(t *testing.T, name string, result *SetApiKeyPolicyResult, err error)
	}{
		{
			name:       "every part of the policy",
			credential: networkJwt,
			policy:     agentKeyTestFullPolicyArgs(t),
			wantPolicy: agentKeyTestFullPolicyArgsBody,
			answer:     agentKeyTestAnswer{status: http.StatusOK, body: agentKeyTestPolicyResultJson},
			check: func(t *testing.T, name string, result *SetApiKeyPolicyResult, err error) {
				if err != nil || result == nil || result.Error != nil {
					t.Errorf("%s: result %+v, err %v", name, result, err)
					return
				}
				testAssertFullAgentKeyPolicy(t, name, result.Policy)
			},
		},
		{
			name:       "a policy without caps removes them",
			credential: networkJwt,
			policy:     &AgentKeyPolicyArgs{},
			wantPolicy: map[string]any{},
			answer:     agentKeyTestAnswer{status: http.StatusOK, body: `{"policy": ` + agentKeyTestEmptyPolicyJson + `}`},
			check: func(t *testing.T, name string, result *SetApiKeyPolicyResult, err error) {
				if err != nil || result == nil || result.Error != nil {
					t.Errorf("%s: result %+v, err %v", name, result, err)
					return
				}
				testAssertEmptyAgentKeyPolicy(t, name, result.Policy)
			},
		},
		{
			name:       "a refused policy",
			credential: networkJwt,
			policy:     &AgentKeyPolicyArgs{ExpireTime: agentKeyTestTime(t, "2026-01-01T00:00:00Z")},
			wantPolicy: map[string]any{"expire_time": "2026-01-01T00:00:00Z"},
			answer:     agentKeyTestAnswer{status: http.StatusOK, body: agentKeyTestPolicyRefusalJson},
			check: func(t *testing.T, name string, result *SetApiKeyPolicyResult, err error) {
				if err != nil || result == nil || result.Policy != nil || result.Error == nil ||
					result.Error.Message != "The expiry must be in the future." {
					t.Errorf("%s: result %+v, err %v", name, result, err)
				}
			},
		},
		{
			name:       "an agent key cannot set a policy",
			credential: agentKeyTestApiKey,
			policy:     &AgentKeyPolicyArgs{HasPaymentCapUsd: true, PaymentCapUsd: 100},
			wantPolicy: map[string]any{"payment_cap_usd": float64(100)},
			answer:     agentKeyTestAnswer{status: http.StatusForbidden, body: "An API key cannot manage keys; sign in as the network."},
			check: func(t *testing.T, name string, result *SetApiKeyPolicyResult, err error) {
				var statusErr *connect.HttpStatusError
				if result != nil || !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusForbidden {
					t.Errorf("%s: result %+v, err %v; want the server's 403", name, result, err)
				}
			},
		},
	} {
		api, requests := newAgentKeyTestApi(t, c.credential, map[string]agentKeyTestAnswer{
			"/account/api-key/policy": c.answer,
		})
		result, err := agentKeyTestAwait(t, func(callback connect.ApiCallback[*SetApiKeyPolicyResult]) {
			api.SetApiKeyPolicy(&SetApiKeyPolicyArgs{ApiKeyId: agentKeyTestId(t, agentKeyTestKeyId), Policy: c.policy}, callback)
		})
		requireAgentKeyTestRequest(t, c.name, requests, "/account/api-key/policy", c.credential, map[string]any{
			"id":     agentKeyTestKeyId,
			"policy": c.wantPolicy,
		}, false)
		c.check(t, c.name, result, err)
	}
}

// A usage read sends its key and range as the query the server reads, and
// nothing for an argument left out, and decodes each key's day with its
// purchases, or the refusal. An agent key reads its own usage, so the api
// sends an API key as the network credential.
func TestGetApiKeyUsageCallRoundTrip(t *testing.T) {
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	for _, c := range []struct {
		name       string
		credential string
		args       *GetApiKeyUsageArgs
		wantQuery  url.Values
		answer     string
		check      func(t *testing.T, name string, result *GetApiKeyUsageResult)
	}{
		{
			name:       "one key over a range",
			credential: networkJwt,
			args:       &GetApiKeyUsageArgs{ApiKeyId: agentKeyTestId(t, agentKeyTestKeyId), From: "2026-11-21", To: "2026-12-21"},
			wantQuery:  agentKeyTestFullUsageQuery,
			answer:     agentKeyTestUsageJson,
			check: func(t *testing.T, name string, result *GetApiKeyUsageResult) {
				if result.Error != nil || result.From != "2026-11-21" || result.To != "2026-12-21" || result.Days == nil || result.Days.Len() != 2 {
					t.Errorf("%s: %+v", name, result)
					return
				}
				day := result.Days.Get(0)
				if day.ApiKeyId == nil || day.ApiKeyId.String() != agentKeyTestKeyId || day.Day != "2026-12-20" ||
					day.ByteCount != 1024*1024 || day.EnclaveHours != 0.5 || day.ModelCalls != 7 || day.ChargeUsd != 0.25 ||
					day.Searches != 3 || day.PurchaseCount != 1 || day.PurchaseUsd != 1.5 {
					t.Errorf("%s: day %+v", name, day)
				}
				if day.Purchases == nil || day.Purchases.Len() != 1 {
					t.Errorf("%s: purchases %+v", name, day.Purchases)
				} else if purchase := day.Purchases.Get(0); purchase.TransactionId != "synthetic-settlement-1" ||
					purchase.SkuId != "synthetic-sku" || purchase.AmountUsd != 1.5 {
					t.Errorf("%s: purchase %+v", name, purchase)
				}
				other := result.Days.Get(1)
				if other.ApiKeyId == nil || other.ApiKeyId.String() != agentKeyTestOtherKeyId || other.Day != "2026-12-21" ||
					other.Searches != 1 || other.Purchases != nil {
					t.Errorf("%s: day %+v", name, other)
				}
			},
		},
		{
			name:       "every key the caller may see over the server's default range",
			credential: agentKeyTestApiKey,
			args:       nil,
			wantQuery:  url.Values{},
			answer:     agentKeyTestUsageJson,
			check: func(t *testing.T, name string, result *GetApiKeyUsageResult) {
				if result.Error != nil || result.Days == nil || result.Days.Len() != 2 {
					t.Errorf("%s: %+v", name, result)
				}
			},
		},
		{
			name:       "an agent key asks for another key's usage",
			credential: agentKeyTestApiKey,
			args:       &GetApiKeyUsageArgs{ApiKeyId: agentKeyTestId(t, agentKeyTestOtherKeyId)},
			wantQuery:  url.Values{"key": {agentKeyTestOtherKeyId}},
			answer:     agentKeyTestUsageRefusalJson,
			check: func(t *testing.T, name string, result *GetApiKeyUsageResult) {
				if result.Error == nil || result.Error.Message != "A key sees its own usage only." || result.Days != nil {
					t.Errorf("%s: %+v", name, result)
				}
			},
		},
	} {
		api, requests := newAgentKeyTestApi(t, c.credential, map[string]agentKeyTestAnswer{
			"/account/usage": {status: http.StatusOK, body: c.answer},
		})
		result, err := agentKeyTestAwait(t, func(callback connect.ApiCallback[*GetApiKeyUsageResult]) {
			api.GetApiKeyUsage(c.args, callback)
		})
		if err != nil || result == nil {
			t.Errorf("%s: result %+v, err %v", c.name, result, err)
			continue
		}
		request := requireAgentKeyTestRequest(t, c.name, requests, "/account/usage", c.credential, nil, false)
		if request != nil && !reflect.DeepEqual(request.query, c.wantQuery) {
			t.Errorf("%s: query %v, want %v", c.name, request.query, c.wantQuery)
		}
		c.check(t, c.name, result)
	}

	// the read with every argument, checked above, sends every parameter the
	// server reads
	if keys := slices.Sorted(maps.Keys(agentKeyTestFullUsageQuery)); !slices.Equal(keys, agentKeyTestUsageQueryKeys) {
		t.Errorf("a read with every argument sends %v, want %v", keys, agentKeyTestUsageQueryKeys)
	}
}

// A usage answer over the response cap (connect MaxHttpResponseBodyBytes)
// fails, and the error names the cap and says what reads less: a narrower
// range or one key (owner 2026-12-21). It holds connect's error, read
// directly and through a remote device, whose rpc carries the device
// process's failure; any other failure is as it was. The transport tries an
// answer over its cap three times, about 15 seconds, before it fails.
func TestGetApiKeyUsageOverTheCapSaysWhatReadsLess(t *testing.T) {
	maxByteCount := connect.DefaultClientStrategySettings().MaxHttpResponseBodyBytes
	var answer strings.Builder
	answer.WriteString(`{"from": "2026-11-21", "to": "2026-12-21", "days": [`)
	for i := 0; int64(answer.Len()) <= maxByteCount; i += 1 {
		if 0 < i {
			answer.WriteString(",")
		}
		fmt.Fprintf(&answer, `{"key": "%s", "day": "2026-12-20", "byte_count": %d, "enclave_hours": 0, "model_calls": 0, "charge_usd": 0, "searches": 0, "purchase_count": 0, "purchase_usd": 0}`, agentKeyTestKeyId, i)
	}
	answer.WriteString(`]}`)

	requireSaysWhatReadsLess := func(name string, result *GetApiKeyUsageResult, err error) {
		t.Helper()
		if result != nil || err == nil {
			t.Errorf("%s: result %+v, err %v; want the cap's failure", name, result, err)
			return
		}
		for _, text := range []string{"over the 2 MiB response cap", "a narrower range (From, To)", "one key (ApiKeyId)"} {
			if !strings.Contains(err.Error(), text) {
				t.Errorf("%s: the error %q does not say %q", name, err, text)
			}
		}
		if !errors.Is(err, connect.ErrHttpResponseBodyTooLarge) {
			t.Errorf("%s: %v does not hold connect.ErrHttpResponseBodyTooLarge", name, err)
		}
	}

	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api, requests := newAgentKeyTestApi(t, networkJwt, map[string]agentKeyTestAnswer{
		"/account/usage": {status: http.StatusOK, body: answer.String()},
	})
	result, err := agentKeyTestAwait(t, func(callback connect.ApiCallback[*GetApiKeyUsageResult]) {
		api.GetApiKeyUsage(&GetApiKeyUsageArgs{From: "2026-11-21", To: "2026-12-21"}, callback)
	})
	requireSaysWhatReadsLess("read directly", result, err)
	if len(requests) == 0 {
		t.Error("read directly: the server read no request")
	}
	// the transport's own failure, as the device process's api has it
	directFailure := errors.Unwrap(err)
	if directFailure == nil {
		t.Fatalf("read directly: %v wraps no failure", err)
	}

	otherFailure := errors.New("synthetic failure")
	for _, c := range []struct {
		name    string
		failure error
	}{
		// the device process's failure, across the rpc's wire
		{"through a remote device", gobRoundTrip(t, newDeviceRemoteHttpResponse(connect.NewId(), nil, directFailure)).toError()},
		{"another failure", otherFailure},
	} {
		_, api := newTestApi(t, http.NotFoundHandler())
		api.SetByJwt(networkJwt)
		api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
			return nil, c.failure
		})
		result, err := agentKeyTestAwait(t, func(callback connect.ApiCallback[*GetApiKeyUsageResult]) {
			api.GetApiKeyUsage(nil, callback)
		})
		if c.failure == otherFailure {
			if result != nil || err != otherFailure {
				t.Errorf("%s: result %+v, err %v; want the failure as it was", c.name, result, err)
			}
			continue
		}
		requireSaysWhatReadsLess(c.name, result, err)
	}
}

// A key created with a policy sends it as agent, with the create's
// idempotency key as before, and decodes the policy the server keeps; a key
// created without one sends what it sent before the policy, its name alone.
func TestCreateApiKeyAgentPolicyRoundTrip(t *testing.T) {
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	for _, c := range []struct {
		name     string
		args     *CreateApiKeyArgs
		wantBody map[string]any
		answer   string
		check    func(t *testing.T, name string, result *CreateApiKeyResult)
	}{
		{
			name:     "an agent key",
			args:     &CreateApiKeyArgs{Name: "synthetic agent", Agent: agentKeyTestFullPolicyArgs(t)},
			wantBody: map[string]any{"name": "synthetic agent", "agent": agentKeyTestFullPolicyArgsBody},
			answer:   agentKeyTestCreateJson,
			check: func(t *testing.T, name string, result *CreateApiKeyResult) {
				if result.Error != nil || result.ApiKey != "urn_synthetic-new-key" || result.Name != "synthetic agent" ||
					result.Id == nil || result.Id.String() != agentKeyTestKeyId {
					t.Errorf("%s: %+v", name, result)
				}
				testAssertFullAgentKeyPolicy(t, name, result.Agent)
			},
		},
		{
			name:     "an api key without a policy",
			args:     &CreateApiKeyArgs{Name: "synthetic key"},
			wantBody: map[string]any{"name": "synthetic key"},
			answer:   `{"id": "` + agentKeyTestOtherKeyId + `", "api_key": "urn_synthetic-plain-key", "name": "synthetic key"}`,
			check: func(t *testing.T, name string, result *CreateApiKeyResult) {
				if result.Error != nil || result.ApiKey != "urn_synthetic-plain-key" || result.Agent != nil {
					t.Errorf("%s: %+v", name, result)
				}
			},
		},
		{
			name:     "a refused policy",
			args:     &CreateApiKeyArgs{Name: "synthetic agent", Agent: &AgentKeyPolicyArgs{HasPaymentCapUsd: true, PaymentCapUsd: 0}},
			wantBody: map[string]any{"name": "synthetic agent", "agent": map[string]any{"payment_cap_usd": float64(0)}},
			answer:   agentKeyTestCreateRefusalJson,
			check: func(t *testing.T, name string, result *CreateApiKeyResult) {
				if result.Error == nil || !strings.HasPrefix(result.Error.Message, "payment_cap_usd") || result.ApiKey != "" || result.Agent != nil {
					t.Errorf("%s: %+v", name, result)
				}
			},
		},
	} {
		api, requests := newAgentKeyTestApi(t, networkJwt, map[string]agentKeyTestAnswer{
			"/account/api-key": {status: http.StatusOK, body: c.answer},
		})
		result, err := agentKeyTestAwait(t, func(callback connect.ApiCallback[*CreateApiKeyResult]) {
			api.CreateApiKey(c.args, callback)
		})
		if err != nil || result == nil {
			t.Errorf("%s: result %+v, err %v", c.name, result, err)
			continue
		}
		requireAgentKeyTestRequest(t, c.name, requests, "/account/api-key", networkJwt, c.wantBody, true)
		c.check(t, c.name, result)
	}
}

// The listing decodes an agent key's policy beside its name, and a key
// without one has none.
func TestListApiKeysDecodesTheAgentPolicy(t *testing.T) {
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api, requests := newAgentKeyTestApi(t, networkJwt, map[string]agentKeyTestAnswer{
		"/account/api-keys": {status: http.StatusOK, body: agentKeyTestListJson},
	})
	result, err := agentKeyTestAwait(t, func(callback connect.ApiCallback[*ListApiKeysResult]) {
		api.ListApiKeys(callback)
	})
	if err != nil || result == nil || result.Error != nil || result.ApiKeys == nil || result.ApiKeys.Len() != 2 {
		t.Fatalf("result %+v, err %v", result, err)
	}
	requireAgentKeyTestRequest(t, "ListApiKeys", requests, "/account/api-keys", networkJwt, nil, false)
	agentKey := result.ApiKeys.Get(0)
	if agentKey.Name != "synthetic agent" || agentKey.CreateTime == nil {
		t.Errorf("agent key %+v", agentKey)
	}
	testAssertFullAgentKeyPolicy(t, "ListApiKeys", agentKey.Agent)
	if plainKey := result.ApiKeys.Get(1); plainKey.Name != "synthetic key" || plainKey.Agent != nil {
		t.Errorf("plain key %+v", plainKey)
	}
}

// The json of each type with flagged numbers is the server's: a number on
// the wire exactly when its flag is set, 0 included, and none when no flag
// is, with the names of the type's json tags. Decoding sets each flag of a
// number present and no other, so a value that crosses a json boundary (the
// C ABI) and back is the same json.
func TestAgentKeyPolicyJsonCarriesExactlyTheSetNumbers(t *testing.T) {
	encode := func(value any) map[string]any {
		t.Helper()
		b, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		decoded := map[string]any{}
		if err := json.Unmarshal(b, &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}

	if encoded := encode(&AgentKeyPolicyArgs{}); len(encoded) != 0 {
		t.Errorf("a policy without caps sends %v, want none", encoded)
	}
	full := agentKeyTestFullPolicyArgs(t)
	if encoded := encode(full); !reflect.DeepEqual(encoded, agentKeyTestFullPolicyArgsBody) {
		t.Errorf("every part of a policy sends %v, want %v", encoded, agentKeyTestFullPolicyArgsBody)
	}
	// a value marshals as its pointer does, as a field of args does
	if encoded := encode(*full); !reflect.DeepEqual(encoded, agentKeyTestFullPolicyArgsBody) {
		t.Errorf("a policy value sends %v, want %v", encoded, agentKeyTestFullPolicyArgsBody)
	}
	if names := slices.Sorted(maps.Keys(encode(full))); !slices.Equal(names, testJsonTagNames(reflect.TypeFor[AgentKeyPolicyArgs]())) {
		t.Errorf("a policy sends %v, its json tags name %v", names, testJsonTagNames(reflect.TypeFor[AgentKeyPolicyArgs]()))
	}
	// each cap alone sets its own flag alone
	for _, name := range testJsonTagNames(reflect.TypeFor[AgentKeyPolicyArgs]()) {
		value, ok := agentKeyTestFullPolicyArgsBody[name]
		if !ok {
			t.Fatalf("the full policy body has no %s", name)
		}
		b, err := json.Marshal(map[string]any{name: value})
		if err != nil {
			t.Fatal(err)
		}
		var decoded AgentKeyPolicyArgs
		if err := json.Unmarshal(b, &decoded); err != nil {
			t.Fatal(err)
		}
		if encoded := encode(&decoded); !reflect.DeepEqual(encoded, map[string]any{name: value}) {
			t.Errorf("%s alone round trips as %v", name, encoded)
		}
	}
	var decodedArgs AgentKeyPolicyArgs
	if err := json.Unmarshal([]byte(`{"spend_cap_day_usd": 0, "payment_cap_usd": 2}`), &decodedArgs); err != nil {
		t.Fatal(err)
	}
	if !decodedArgs.HasSpendCapDayUsd || decodedArgs.SpendCapDayUsd != 0 || !decodedArgs.HasPaymentCapUsd || decodedArgs.PaymentCapUsd != 2 ||
		decodedArgs.HasSpendCapMonthUsd || decodedArgs.HasByteCapDayGib || decodedArgs.HasByteCapMonthGib {
		t.Errorf("decoded args %+v", decodedArgs)
	}

	var policy AgentKeyPolicy
	if err := json.Unmarshal([]byte(agentKeyTestPolicyJson), &policy); err != nil {
		t.Fatal(err)
	}
	testAssertFullAgentKeyPolicy(t, "AgentKeyPolicy", &policy)
	var fixture map[string]any
	if err := json.Unmarshal([]byte(agentKeyTestPolicyJson), &fixture); err != nil {
		t.Fatal(err)
	}
	if encoded := encode(&policy); !reflect.DeepEqual(encoded, fixture) {
		t.Errorf("a policy round trips as %v, want %v", encoded, fixture)
	}
	if encoded := encode(policy); !reflect.DeepEqual(encoded, fixture) {
		t.Errorf("a policy value round trips as %v, want %v", encoded, fixture)
	}
	if names := slices.Sorted(maps.Keys(fixture)); !slices.Equal(names, testJsonTagNames(reflect.TypeFor[AgentKeyPolicy]())) {
		t.Errorf("a full policy has %v, the json tags name %v", names, testJsonTagNames(reflect.TypeFor[AgentKeyPolicy]()))
	}
	var empty AgentKeyPolicy
	if err := json.Unmarshal([]byte(agentKeyTestEmptyPolicyJson), &empty); err != nil {
		t.Fatal(err)
	}
	testAssertEmptyAgentKeyPolicy(t, "AgentKeyPolicy", &empty)
	var emptyFixture map[string]any
	if err := json.Unmarshal([]byte(agentKeyTestEmptyPolicyJson), &emptyFixture); err != nil {
		t.Fatal(err)
	}
	if encoded := encode(&empty); !reflect.DeepEqual(encoded, emptyFixture) {
		t.Errorf("a policy without caps round trips as %v, want %v", encoded, emptyFixture)
	}
}

// The json names of a struct's tagged fields, sorted; "-" is none.
func testJsonTagNames(structType reflect.Type) []string {
	names := []string{}
	for i := 0; i < structType.NumField(); i += 1 {
		field := structType.Field(i)
		if !field.IsExported() || field.Anonymous {
			continue
		}
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = field.Name
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// The json names of the keys of the objects at path in each answer, merged
// and sorted. A path element "[]" walks every element of an array.
func testAnswerJsonNames(t *testing.T, path []string, answers ...string) []string {
	t.Helper()
	names := map[string]bool{}
	var walk func(node any, path []string)
	walk = func(node any, path []string) {
		if len(path) == 0 {
			object, ok := node.(map[string]any)
			if !ok {
				t.Fatalf("the answer has no object at the path: %v", node)
			}
			for name := range object {
				names[name] = true
			}
			return
		}
		if path[0] == "[]" {
			array, ok := node.([]any)
			if !ok {
				t.Fatalf("the answer has no array at the path: %v", node)
			}
			for _, element := range array {
				walk(element, path[1:])
			}
			return
		}
		object, ok := node.(map[string]any)
		if !ok {
			t.Fatalf("the answer has no object at the path: %v", node)
		}
		if next, ok := object[path[0]]; ok && next != nil {
			walk(next, path[1:])
		}
	}
	for _, answer := range answers {
		var decoded any
		if err := json.Unmarshal([]byte(answer), &decoded); err != nil {
			t.Fatalf("the answer is not json: %v: %s", err, answer)
		}
		walk(decoded, path)
	}
	return slices.Sorted(maps.Keys(names))
}

// The json names of the server's struct types, by "package.Type", read from
// the go sources at the paths, each "package/file.go" under serverDir. A field
// without a json tag has its Go name, as encoding/json gives it; "-" is none.
func testServerJsonNames(t *testing.T, serverDir string, paths ...string) map[string][]string {
	t.Helper()
	typeNames := map[string][]string{}
	fileSet := token.NewFileSet()
	for _, path := range paths {
		packageName, _, _ := strings.Cut(path, "/")
		file, err := parser.ParseFile(fileSet, filepath.Join(serverDir, filepath.FromSlash(path)), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range file.Decls {
			genDecl, ok := declaration.(*ast.GenDecl)
			if !ok || genDecl.Tok != token.TYPE {
				continue
			}
			for _, spec := range genDecl.Specs {
				typeSpec := spec.(*ast.TypeSpec)
				structType, ok := typeSpec.Type.(*ast.StructType)
				if !ok {
					continue
				}
				names := []string{}
				for _, field := range structType.Fields.List {
					tag := ""
					if field.Tag != nil {
						unquoted, err := strconv.Unquote(field.Tag.Value)
						if err != nil {
							t.Fatal(err)
						}
						tag = reflect.StructTag(unquoted).Get("json")
					}
					name, _, _ := strings.Cut(tag, ",")
					if name == "-" {
						continue
					}
					for _, ident := range field.Names {
						if !ident.IsExported() {
							continue
						}
						if name != "" {
							names = append(names, name)
						} else {
							names = append(names, ident.Name)
						}
					}
				}
				slices.Sort(names)
				typeNames[packageName+"."+typeSpec.Name.Name] = names
			}
		}
	}
	return typeNames
}

// The sdk's types, the answers the tests above serve, the query a usage read
// sends and the routes the calls use are the server's (server
// model/agent_key_model.go, model/agent_usage_model.go,
// model/account_api_key_model.go, controller/account_api_key_controller.go,
// api/handlers/agent_handlers.go, api/api.go), compared as sets of names. The
// server's errors are a message, which the sdk's ApiError holds. Reads the
// sibling server checkout read-only; without one it skips with a note on
// stderr.
func TestAgentKeyWireMatchesTheServer(t *testing.T) {
	serverDir := filepath.Join("..", "server")
	if _, err := os.Stat(filepath.Join(serverDir, "model", "agent_key_model.go")); err != nil {
		message := fmt.Sprintf("the agent key wire check needs the server repo beside the sdk (%s): %s", serverDir, err)
		fmt.Fprintf(os.Stderr, "NOTE: %s; skipping (check out ../server to run it)\n", message)
		t.Skip(message)
	}
	serverNames := testServerJsonNames(
		t,
		serverDir,
		"model/agent_key_model.go",
		"model/agent_usage_model.go",
		"model/account_api_key_model.go",
		"controller/account_api_key_controller.go",
	)
	lookup := func(serverType string) []string {
		t.Helper()
		names, ok := serverNames[serverType]
		if !ok {
			t.Fatalf("the server has no type %s in the files read; it moved, or the sdk's needs it no more", serverType)
		}
		return names
	}

	for _, c := range []struct {
		serverType string
		sdkType    reflect.Type
		// the answers that hold the type, and the path to it in each
		answers []string
		path    []string
	}{
		{serverType: "model.AgentKeyPolicyArgs", sdkType: reflect.TypeFor[AgentKeyPolicyArgs]()},
		{serverType: "model.AgentKeyPolicy", sdkType: reflect.TypeFor[AgentKeyPolicy](), answers: []string{agentKeyTestPolicyJson}},
		{serverType: "model.CreateApiKeyArgs", sdkType: reflect.TypeFor[CreateApiKeyArgs]()},
		{serverType: "model.CreateApiKeyResult", sdkType: reflect.TypeFor[CreateApiKeyResult](), answers: []string{agentKeyTestCreateJson, agentKeyTestCreateRefusalJson}},
		{serverType: "model.PublicAccountApiKey", sdkType: reflect.TypeFor[PublicAccountApiKey](), answers: []string{agentKeyTestListJson}, path: []string{"api_keys", "[]"}},
		{serverType: "controller.GetApiKeysResult", sdkType: reflect.TypeFor[ListApiKeysResult](), answers: []string{agentKeyTestListJson, agentKeyTestListRefusalJson}},
		{serverType: "model.RevokeApiKeyArgs", sdkType: reflect.TypeFor[RevokeApiKeyArgs]()},
		{serverType: "model.RevokeApiKeyResult", sdkType: reflect.TypeFor[RevokeApiKeyResult](), answers: []string{agentKeyTestRevokeJson, agentKeyTestRevokeRefusalJson}},
		{serverType: "model.SetApiKeyPolicyArgs", sdkType: reflect.TypeFor[SetApiKeyPolicyArgs]()},
		{serverType: "model.SetApiKeyPolicyResult", sdkType: reflect.TypeFor[SetApiKeyPolicyResult](), answers: []string{agentKeyTestPolicyResultJson, agentKeyTestPolicyRefusalJson}},
		{serverType: "model.GetApiKeyUsageArgs", sdkType: reflect.TypeFor[GetApiKeyUsageArgs]()},
		{serverType: "model.GetApiKeyUsageResult", sdkType: reflect.TypeFor[GetApiKeyUsageResult](), answers: []string{agentKeyTestUsageJson, agentKeyTestUsageRefusalJson}},
		{serverType: "model.ApiKeyUsageDay", sdkType: reflect.TypeFor[ApiKeyUsageDay](), answers: []string{agentKeyTestUsageJson}, path: []string{"days", "[]"}},
		{serverType: "model.ApiKeyUsagePurchase", sdkType: reflect.TypeFor[ApiKeyUsagePurchase](), answers: []string{agentKeyTestUsageJson}, path: []string{"days", "[]", "purchases", "[]"}},
	} {
		want := lookup(c.serverType)
		if names := testJsonTagNames(c.sdkType); !slices.Equal(names, want) {
			t.Errorf("the sdk's %s has %v, the server's %s %v", c.sdkType.Name(), names, c.serverType, want)
		}
		if 0 < len(c.answers) {
			if names := testAnswerJsonNames(t, c.path, c.answers...); !slices.Equal(names, want) {
				t.Errorf("the test answers' %s have %v, the server's %v", c.serverType, names, want)
			}
		}
	}
	// the full policy's args are what the tests expect to be sent
	if names := slices.Sorted(maps.Keys(agentKeyTestFullPolicyArgsBody)); !slices.Equal(names, lookup("model.AgentKeyPolicyArgs")) {
		t.Errorf("the full policy sends %v, the server reads %v", names, lookup("model.AgentKeyPolicyArgs"))
	}

	apiErrorNames := testJsonTagNames(reflect.TypeFor[ApiError]())
	for _, serverType := range []string{"model.AgentKeyPolicyError", "model.GetApiKeyUsageError", "model.CreateApiKeyError", "controller.GetApiKeysError"} {
		for _, name := range lookup(serverType) {
			if !slices.Contains(apiErrorNames, name) {
				t.Errorf("the server's %s has %s, which the sdk's ApiError does not", serverType, name)
			}
		}
	}
	for _, answer := range []string{agentKeyTestRevokeRefusalJson, agentKeyTestPolicyRefusalJson, agentKeyTestUsageRefusalJson, agentKeyTestCreateRefusalJson, agentKeyTestListRefusalJson} {
		if names := testAnswerJsonNames(t, []string{"error"}, answer); !slices.Equal(names, lookup("model.AgentKeyPolicyError")) {
			t.Errorf("a test refusal's error has %v, the server's %v", names, lookup("model.AgentKeyPolicyError"))
		}
	}

	// the query the usage handler reads
	handlerSource, err := os.ReadFile(filepath.Join(serverDir, "api", "handlers", "agent_handlers.go"))
	if err != nil {
		t.Fatal(err)
	}
	_, usageHandler, found := strings.Cut(string(handlerSource), "func GetApiKeyUsage(")
	if !found {
		t.Fatal("the server has no GetApiKeyUsage handler")
	}
	queryKeys := map[string]bool{}
	for _, match := range regexp.MustCompile(`query\.Get\("([^"]+)"\)`).FindAllStringSubmatch(usageHandler, -1) {
		queryKeys[match[1]] = true
	}
	if keys := slices.Sorted(maps.Keys(queryKeys)); !slices.Equal(keys, agentKeyTestUsageQueryKeys) {
		t.Errorf("the server's usage handler reads %v, the sdk sends %v", keys, agentKeyTestUsageQueryKeys)
	}

	// the routes
	routesSource, err := os.ReadFile(filepath.Join(serverDir, "api", "api.go"))
	if err != nil {
		t.Fatal(err)
	}
	for path, method := range agentKeyTestRoutes {
		route := regexp.MustCompile(`NewRoute\("([A-Z]+)",\s*"` + regexp.QuoteMeta(path) + `"`)
		methods := []string{}
		for _, match := range route.FindAllStringSubmatch(string(routesSource), -1) {
			methods = append(methods, match[1])
		}
		if !slices.Equal(methods, []string{method}) {
			t.Errorf("the server routes %s for %v, the sdk sends %s", path, methods, method)
		}
	}
}
