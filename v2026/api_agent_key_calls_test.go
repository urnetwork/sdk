//go:build !ios_extension

package sdk

// The agent key calls (api_agent_key_calls.go), which the iOS network
// extension's binding leaves out, against a local server that answers in the
// server's shapes: what each call sends (its method, path, credential, body
// or query, and no idempotency key) and what each decodes, and a usage
// answer over the response cap. TestAgentKeyCallWireMatchesTheServer holds
// the calls' types, the answers below and the requests the tests expect to
// the server's, as TestAgentKeyWireMatchesTheServer (api_agent_key_test.go)
// does the policy's. apiAgentKeyCredentialCases are the calls' cases of
// apiCredentialCases.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The route of each call, as the server registers it (server api/api.go).
var agentKeyCallTestRoutes = []string{
	"POST /account/api-key/revoke",
	"POST /account/api-key/policy",
	"GET /account/usage",
}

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
)

// The query a usage read with every argument sends, as the server's handler
// reads it (server api/handlers/agent_handlers.go GetApiKeyUsage).
var agentKeyTestUsageQueryKeys = []string{"from", "key", "to"}

// The query of a usage read with every argument set.
var agentKeyTestFullUsageQuery = url.Values{"key": {agentKeyTestKeyId}, "from": {"2026-11-21"}, "to": {"2026-12-21"}}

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
		request := requireAgentKeyTestRequest(t, c.name, requests, "POST /account/api-key/revoke", c.credential, map[string]any{"id": agentKeyTestKeyId}, false)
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
		requireAgentKeyTestRequest(t, c.name, requests, "POST /account/api-key/policy", c.credential, map[string]any{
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
		request := requireAgentKeyTestRequest(t, c.name, requests, "GET /account/usage", c.credential, nil, false)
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

// The agent key calls' types, the answers the tests above serve, the query a
// usage read sends and the calls' routes are the server's (server
// model/agent_key_model.go, model/agent_usage_model.go,
// api/handlers/agent_handlers.go, api/api.go), compared as sets of names.
// Reads them at the server route pin's commit, as
// TestAgentKeyWireMatchesTheServer does; it fails when the server repository
// beside the sdk is missing or does not hold the commit.
func TestAgentKeyCallWireMatchesTheServer(t *testing.T) {
	serverSources := readServerRoutePin(t).serverSources(t)
	testAgentKeyWireMatchesTheServer(t, serverSources, agentKeyTestWire{
		types: []agentKeyTestWireType{
			{serverType: "model.RevokeApiKeyArgs", sdkType: reflect.TypeFor[RevokeApiKeyArgs]()},
			{serverType: "model.RevokeApiKeyResult", sdkType: reflect.TypeFor[RevokeApiKeyResult](), answers: []string{agentKeyTestRevokeJson, agentKeyTestRevokeRefusalJson}},
			{serverType: "model.SetApiKeyPolicyArgs", sdkType: reflect.TypeFor[SetApiKeyPolicyArgs]()},
			{serverType: "model.SetApiKeyPolicyResult", sdkType: reflect.TypeFor[SetApiKeyPolicyResult](), answers: []string{agentKeyTestPolicyResultJson, agentKeyTestPolicyRefusalJson}},
			{serverType: "model.GetApiKeyUsageArgs", sdkType: reflect.TypeFor[GetApiKeyUsageArgs]()},
			{serverType: "model.GetApiKeyUsageResult", sdkType: reflect.TypeFor[GetApiKeyUsageResult](), answers: []string{agentKeyTestUsageJson, agentKeyTestUsageRefusalJson}},
			{serverType: "model.ApiKeyUsageDay", sdkType: reflect.TypeFor[ApiKeyUsageDay](), answers: []string{agentKeyTestUsageJson}, path: []string{"days", "[]"}},
			{serverType: "model.ApiKeyUsagePurchase", sdkType: reflect.TypeFor[ApiKeyUsagePurchase](), answers: []string{agentKeyTestUsageJson}, path: []string{"days", "[]", "purchases", "[]"}},
		},
		refusals: []agentKeyTestWireRefusal{
			{serverErrorType: "model.AgentKeyPolicyError", answer: agentKeyTestRevokeRefusalJson},
			{serverErrorType: "model.AgentKeyPolicyError", answer: agentKeyTestPolicyRefusalJson},
			{serverErrorType: "model.GetApiKeyUsageError", answer: agentKeyTestUsageRefusalJson},
		},
		routes: agentKeyCallTestRoutes,
	})

	// the query the usage handler reads
	handlerSource := serverSources("api/handlers/agent_handlers.go")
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
}

// The agent key calls' cases of apiCredentialCases
// (api_network_credential_no_extension_test.go): the network credential
// alone.
func apiAgentKeyCredentialCases() []apiCredentialCase {
	return []apiCredentialCase{
		{"RevokeApiKey", "POST /account/api-key/revoke", "/account/api-key/revoke", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*RevokeApiKeyResult]) { api.RevokeApiKey(&RevokeApiKeyArgs{}, cb) })
		}},
		{"SetApiKeyPolicy", "POST /account/api-key/policy", "/account/api-key/policy", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SetApiKeyPolicyResult]) {
				api.SetApiKeyPolicy(&SetApiKeyPolicyArgs{}, cb)
			})
		}},
		{"GetApiKeyUsage", "GET /account/usage", "/account/usage", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*GetApiKeyUsageResult]) { api.GetApiKeyUsage(nil, cb) })
		}},
	}
}
