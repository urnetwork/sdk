package sdk

// The agent policy (api_agent_key.go), which every build has, in the api key
// calls that carry it, against a local server that answers in the server's
// shapes: what each call sends (its method, path, credential, body, and the
// create's idempotency key) and what each decodes, and the policy's json.
// TestAgentKeyWireMatchesTheServer reads the server's types and routes at the
// server route pin's commit (api_server_route_pin_test.go), and holds the sdk's
// types, the answers below and the requests the tests expect to them, so a
// field or route the server gains, drops or renames fails there once the pin
// moves to it. The helpers here serve the agent key calls' tests too
// (api_agent_key_calls_test.go), which the iOS network extension's build
// leaves out with the calls.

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
	agentKeyTestCreatorId  = "0193d6c2-0000-7000-8000-000000000004"
	// a synthetic agent key, which the api sends as the network credential
	agentKeyTestApiKey = "urn_synthetic-agent-key"
)

// The route of each call, as the server registers it (server api/api.go).
var agentKeyTestRoutes = []string{
	"POST /account/api-key",
	"GET /account/api-keys",
}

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
	agentKeyTestCreateJson = `{
		"id": "` + agentKeyTestKeyId + `",
		"api_key": "urn_synthetic-new-key",
		"name": "synthetic agent",
		"scopes": ["all"],
		"expire_time": "2027-12-20T08:00:00Z",
		"agent": ` + agentKeyTestPolicyJson + `
	}`
	agentKeyTestCreateRefusalJson = `{"error": {"message": "payment_cap_usd must be more than $0 and at most $100, x402's largest payment."}}`
	agentKeyTestListJson          = `{
		"api_keys": [
			{"id": "` + agentKeyTestKeyId + `", "name": "synthetic agent", "create_time": "2026-12-20T08:00:00Z", "scopes": ["all"], "expire_time": "2027-12-20T08:00:00Z", "creator": "` + agentKeyTestCreatorId + `", "agent": ` + agentKeyTestPolicyJson + `},
			{"id": "` + agentKeyTestOtherKeyId + `", "name": "synthetic key", "create_time": "2026-12-19T08:00:00Z"}
		]
	}`
	agentKeyTestListRefusalJson = `{"api_keys": null, "error": {"message": "Error getting account api keys"}}`
)

// 2027-12-20T08:00:00Z, when the answers' keys expire
var agentKeyTestExpireUnixMilli = time.Date(2027, 12, 20, 8, 0, 0, 0, time.UTC).UnixMilli()

func agentKeyTestScopes(scopes ...string) *StringList {
	list := NewStringList()
	list.addAll(scopes...)
	return list
}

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

// The one request a call sent: to route ("METHOD /path") with credential,
// with exactly wantBody (nil for none), and a key only when wantKey.
func requireAgentKeyTestRequest(t *testing.T, name string, requests chan *agentKeyTestRequest, route string, credential string, wantBody map[string]any, wantKey bool) *agentKeyTestRequest {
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
	if sent := request.method + " " + request.path; sent != route {
		t.Errorf("%s: %s, want %s", name, sent, route)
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
				if result.Scopes == nil || result.Scopes.Len() != 1 || result.Scopes.Get(0) != "all" ||
					result.ExpireTime == nil || result.ExpireTime.UnixMilli() != agentKeyTestExpireUnixMilli {
					t.Errorf("%s: scopes %+v, expiry %+v", name, result.Scopes, result.ExpireTime)
				}
				testAssertFullAgentKeyPolicy(t, name, result.Agent)
			},
		},
		{
			name:     "an api key with scopes and a lifetime",
			args:     &CreateApiKeyArgs{Name: "synthetic key", Scopes: agentKeyTestScopes("all"), DurationSeconds: 3600},
			wantBody: map[string]any{"name": "synthetic key", "scopes": []any{"all"}, "duration_seconds": float64(3600)},
			answer:   `{"id": "` + agentKeyTestOtherKeyId + `", "api_key": "urn_synthetic-plain-key", "name": "synthetic key", "scopes": ["all"], "expire_time": "2027-12-20T08:00:00Z"}`,
			check: func(t *testing.T, name string, result *CreateApiKeyResult) {
				if result.Error != nil || result.ApiKey != "urn_synthetic-plain-key" || result.Agent != nil ||
					result.Scopes == nil || result.Scopes.Len() != 1 || result.ExpireTime == nil {
					t.Errorf("%s: %+v", name, result)
				}
			},
		},
		{
			name:     "an api key without a policy",
			args:     &CreateApiKeyArgs{Name: "synthetic key"},
			wantBody: map[string]any{"name": "synthetic key"},
			answer:   `{"id": "` + agentKeyTestOtherKeyId + `", "api_key": "urn_synthetic-plain-key", "name": "synthetic key"}`,
			check: func(t *testing.T, name string, result *CreateApiKeyResult) {
				if result.Error != nil || result.ApiKey != "urn_synthetic-plain-key" || result.Agent != nil ||
					result.Scopes != nil || result.ExpireTime != nil {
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
		requireAgentKeyTestRequest(t, c.name, requests, "POST /account/api-key", networkJwt, c.wantBody, true)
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
	requireAgentKeyTestRequest(t, "ListApiKeys", requests, "GET /account/api-keys", networkJwt, nil, false)
	agentKey := result.ApiKeys.Get(0)
	if agentKey.Name != "synthetic agent" || agentKey.CreateTime == nil {
		t.Errorf("agent key %+v", agentKey)
	}
	if agentKey.Scopes == nil || agentKey.Scopes.Len() != 1 || agentKey.Scopes.Get(0) != "all" ||
		agentKey.ExpireTime == nil || agentKey.ExpireTime.UnixMilli() != agentKeyTestExpireUnixMilli ||
		agentKey.Creator == nil || agentKey.Creator.String() != agentKeyTestCreatorId {
		t.Errorf("agent key's scopes %+v, expiry %+v, creator %+v", agentKey.Scopes, agentKey.ExpireTime, agentKey.Creator)
	}
	testAssertFullAgentKeyPolicy(t, "ListApiKeys", agentKey.Agent)
	if plainKey := result.ApiKeys.Get(1); plainKey.Name != "synthetic key" || plainKey.Agent != nil ||
		plainKey.Scopes != nil || plainKey.ExpireTime != nil || plainKey.Creator != nil {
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
// the go sources at the paths, each "package/file.go" from the server
// repository's root, as serverSources reads them. A field without a json tag
// has its Go name, as encoding/json gives it; "-" is none.
func testServerJsonNames(t *testing.T, serverSources func(path string) []byte, paths ...string) map[string][]string {
	t.Helper()
	typeNames := map[string][]string{}
	fileSet := token.NewFileSet()
	for _, path := range paths {
		packageName, _, _ := strings.Cut(path, "/")
		file, err := parser.ParseFile(fileSet, path, serverSources(path), parser.SkipObjectResolution)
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

// A part of the agent key wire that testAgentKeyWireMatchesTheServer holds
// to the server's.
type agentKeyTestWire struct {
	types []agentKeyTestWireType
	// each test refusal, with the server's error type in it
	refusals []agentKeyTestWireRefusal
	// as "METHOD /path"
	routes []string
}

type agentKeyTestWireType struct {
	serverType string
	sdkType    reflect.Type
	// the answers that hold the type, and the path to it in each
	answers []string
	path    []string
}

type agentKeyTestWireRefusal struct {
	serverErrorType string
	answer          string
}

// The json names of a server type of the agent keys, "package.Type" (server
// model/agent_key_model.go, model/agent_usage_model.go,
// model/account_api_key_model.go, controller/account_api_key_controller.go).
func agentKeyTestServerNames(t *testing.T, serverSources func(path string) []byte) func(serverType string) []string {
	t.Helper()
	serverNames := testServerJsonNames(
		t,
		serverSources,
		"model/agent_key_model.go",
		"model/agent_usage_model.go",
		"model/account_api_key_model.go",
		"controller/account_api_key_controller.go",
	)
	return func(serverType string) []string {
		t.Helper()
		names, ok := serverNames[serverType]
		if !ok {
			t.Fatalf("the pinned server has no type %s in the files read; it moved, or the sdk needs it no more", serverType)
		}
		return names
	}
}

// Fails unless wire is the server's, in the server's sources serverSources
// reads: each sdk type, and each answer that holds it, has the json names of
// its server type; each refusal's error has its server error type's, a message
// the sdk's ApiError holds; and the server routes each path for its method
// alone (server api/api.go). Returns the json names of the server's types, as
// agentKeyTestServerNames.
func testAgentKeyWireMatchesTheServer(t *testing.T, serverSources func(path string) []byte, wire agentKeyTestWire) func(serverType string) []string {
	t.Helper()
	lookup := agentKeyTestServerNames(t, serverSources)
	for _, c := range wire.types {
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

	apiErrorNames := testJsonTagNames(reflect.TypeFor[ApiError]())
	for _, c := range wire.refusals {
		want := lookup(c.serverErrorType)
		for _, name := range want {
			if !slices.Contains(apiErrorNames, name) {
				t.Errorf("the server's %s has %s, which the sdk's ApiError does not", c.serverErrorType, name)
			}
		}
		if names := testAnswerJsonNames(t, []string{"error"}, c.answer); !slices.Equal(names, want) {
			t.Errorf("a test refusal's error has %v, the server's %s %v", names, c.serverErrorType, want)
		}
	}

	routesSource := serverSources("api/api.go")
	for _, route := range wire.routes {
		method, path, _ := strings.Cut(route, " ")
		pattern := regexp.MustCompile(`NewRoute\("([A-Z]+)",\s*"` + regexp.QuoteMeta(path) + `"`)
		methods := []string{}
		for _, match := range pattern.FindAllStringSubmatch(string(routesSource), -1) {
			methods = append(methods, match[1])
		}
		if !slices.Equal(methods, []string{method}) {
			t.Errorf("the server routes %s for %v, the sdk sends %s", path, methods, method)
		}
	}
	return lookup
}

// The policy's types, the api key creation's and listing's that carry it, the
// answers the tests above serve and the requests they expect, and the routes,
// are the server's (server model/agent_key_model.go,
// model/account_api_key_model.go, controller/account_api_key_controller.go,
// api/api.go), compared as sets of names. Reads them at the server route pin's
// commit from the server repository beside the sdk, with git; it fails when
// that repository is missing or does not hold the commit.
func TestAgentKeyWireMatchesTheServer(t *testing.T) {
	serverSources := readServerRoutePin(t).serverSources(t)
	lookup := testAgentKeyWireMatchesTheServer(t, serverSources, agentKeyTestWire{
		types: []agentKeyTestWireType{
			{serverType: "model.AgentKeyPolicyArgs", sdkType: reflect.TypeFor[AgentKeyPolicyArgs]()},
			{serverType: "model.AgentKeyPolicy", sdkType: reflect.TypeFor[AgentKeyPolicy](), answers: []string{agentKeyTestPolicyJson}},
			{serverType: "model.CreateApiKeyArgs", sdkType: reflect.TypeFor[CreateApiKeyArgs]()},
			{serverType: "model.CreateApiKeyResult", sdkType: reflect.TypeFor[CreateApiKeyResult](), answers: []string{agentKeyTestCreateJson, agentKeyTestCreateRefusalJson}},
			{serverType: "model.PublicAccountApiKey", sdkType: reflect.TypeFor[PublicAccountApiKey](), answers: []string{agentKeyTestListJson}, path: []string{"api_keys", "[]"}},
			{serverType: "controller.GetApiKeysResult", sdkType: reflect.TypeFor[ListApiKeysResult](), answers: []string{agentKeyTestListJson, agentKeyTestListRefusalJson}},
		},
		refusals: []agentKeyTestWireRefusal{
			{serverErrorType: "model.CreateApiKeyError", answer: agentKeyTestCreateRefusalJson},
			{serverErrorType: "controller.GetApiKeysError", answer: agentKeyTestListRefusalJson},
		},
		routes: agentKeyTestRoutes,
	})

	// the full policy's args are what the tests expect to be sent
	want := lookup("model.AgentKeyPolicyArgs")
	if names := slices.Sorted(maps.Keys(agentKeyTestFullPolicyArgsBody)); !slices.Equal(names, want) {
		t.Errorf("the full policy sends %v, the server reads %v", names, want)
	}
}
