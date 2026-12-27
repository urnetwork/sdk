//go:build !sidecar_page

package sdk

// The compute calls of a network whose log is on its own devices, sent by an Api that holds its owner's sign-in beside
// a started device's client token (api_compute_sign_in.go).

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// An api that takes signIn alone on the compute routes that need the owner, refusing any other credential with
// refusal, and says of the network whether it takes the owner's sign-in.
func newTestComputeSignInApi(t *testing.T, signIn string, ownerSignIn bool, refusal string) (*computeApiTestServer, *Api) {
	server := &computeApiTestServer{answer: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		signedIn := r.Header.Get("Authorization") == "Bearer "+signIn
		switch {
		case r.URL.Path == "/compute/tiers":
			_ = json.NewEncoder(w).Encode(map[string]any{"may_buy": signedIn, "owner_sign_in": ownerSignIn && !signedIn})
		case !signedIn:
			w.WriteHeader(http.StatusForbidden)
			answer := map[string]any{"code": refusal, "retry_after_ms": 0}
			if ownerSignIn && refusal == "credential_refused" {
				// the app's own client, whose refusal says it
				answer["owner_sign_in"] = true
			}
			_ = json.NewEncoder(w).Encode(answer)
		default:
			_ = json.NewEncoder(w).Encode(map[string]string{"route": r.Method + " " + r.URL.Path})
		}
	}}
	_, api := newTestApi(t, server)
	return server, api
}

// Each call goes out with the client token first, and once more with the owner's sign-in, its query and body the same,
// where api refuses the device and says it takes that sign-in.
func TestComputeApiSendsTheOwnersSignInWhereApiTakesIt(t *testing.T) {
	networkId := NewId().String()
	signIn, device := credentialTestNetworkJwt(t, networkId), credentialTestClientJwt(t, networkId, "device")
	server, api := newTestComputeSignInApi(t, signIn, true, "may_not_see")
	api.SetByJwt(signIn)
	installTestDeviceByJwt(t, api, nil, device, nil)
	for _, c := range []struct {
		route    string
		rawQuery string
		body     string
		run      func() (*ComputeApiResult, error)
	}{
		{route: "GET /compute/charges", rawQuery: "cursor=2", run: func() (*ComputeApiResult, error) { return api.ComputeChargesSync("2") }},
		{route: "GET /compute/statement", rawQuery: "month=2026-11", run: func() (*ComputeApiResult, error) { return api.ComputeStatementSync("2026-11") }},
		{route: "GET /compute/spend", rawQuery: "by=model", run: func() (*ComputeApiResult, error) { return api.ComputeSpendSync("model") }},
		{route: "GET /compute/terms", run: func() (*ComputeApiResult, error) { return api.ComputeTermsSync() }},
		{route: "POST /compute/terms", body: `{"version":3}`, run: func() (*ComputeApiResult, error) {
			return api.ComputeAcceptTermsSync(&ComputeApiArgs{Json: `{"version":3}`})
		}},
		{route: "POST /compute/checkout", body: `{"credits":10}`, run: func() (*ComputeApiResult, error) {
			return api.ComputeCheckoutSync(&ComputeApiArgs{Json: `{"credits":10}`})
		}},
		{route: "POST /compute/promo/redeem", body: `{"code":"TESTCODE0001"}`, run: func() (*ComputeApiResult, error) {
			return api.ComputePromoRedeemSync(&ComputeApiArgs{Json: `{"code":"TESTCODE0001"}`})
		}},
		{route: "POST /compute/refund", body: `{}`, run: func() (*ComputeApiResult, error) { return api.ComputeRefundSync(nil) }},
	} {
		before := len(server.seen())
		if result, err := c.run(); err != nil || result.Json != `{"route":"`+c.route+"\"}\n" {
			t.Errorf("%s: %+v, %v", c.route, result, err)
		}
		sent := []string{}
		for _, request := range server.seen()[before:] {
			route := request.method + " " + request.path
			sent = append(sent, route+" "+request.authorization)
			if route == c.route && (request.rawQuery != c.rawQuery || request.body != c.body) {
				t.Errorf("%s went as ?%s %s", c.route, request.rawQuery, request.body)
			}
		}
		if want := []string{c.route + " Bearer " + device, "GET /compute/tiers Bearer " + device, c.route + " Bearer " + signIn}; !slices.Equal(sent, want) {
			t.Errorf("%s sent %q, want %q", c.route, sent, want)
		}
	}
}

// The app's own client is no Sidecar's, so api refuses it the plan sheet too and says in the refusal itself whose
// sign-in it takes: the call then goes once more with that, with no read between.
func TestComputeApiSendsTheSignInTheRefusalAsksFor(t *testing.T) {
	networkId := NewId().String()
	signIn, device := credentialTestNetworkJwt(t, networkId), credentialTestClientJwt(t, networkId, "device")
	server, api := newTestComputeSignInApi(t, signIn, true, "credential_refused")
	api.SetByJwt(signIn)
	installTestDeviceByJwt(t, api, nil, device, nil)
	if result, err := api.ComputeChargesSync(""); err != nil || result.Json != `{"route":"GET /compute/charges"}`+"\n" {
		t.Fatalf("%+v, %v", result, err)
	}
	seen := server.seen()
	if len(seen) != 2 || seen[0].authorization != "Bearer "+device || seen[1].path != "/compute/charges" || seen[1].authorization != "Bearer "+signIn {
		t.Fatalf("sent %+v", seen)
	}
}

// The sign-in stays where it is on a hosted network, for a refusal that isn't about who asks, on an Api that holds
// none, and on one that holds another network's: api's refusal is the answer.
func TestComputeApiKeepsTheSignInFromEveryOtherRefusal(t *testing.T) {
	networkId := NewId().String()
	device := credentialTestClientJwt(t, networkId, "device")
	own, other := credentialTestNetworkJwt(t, networkId), credentialTestNetworkJwt(t, NewId().String())
	for _, c := range []struct {
		label       string
		signIn      string
		ownerSignIn bool
		refusal     string
		requests    int
	}{
		{label: "a hosted network's member", signIn: own, refusal: "may_not_buy", requests: 2},
		{label: "closed sales", signIn: own, ownerSignIn: true, refusal: "sales_closed", requests: 1},
		{label: "no sign-in", ownerSignIn: true, refusal: "may_not_buy", requests: 1},
		{label: "another network's sign-in", signIn: other, ownerSignIn: true, refusal: "may_not_buy", requests: 1},
	} {
		server, api := newTestComputeSignInApi(t, "none", c.ownerSignIn, c.refusal)
		api.SetByJwt(c.signIn)
		installTestDeviceByJwt(t, api, nil, device, nil)
		result, err := api.ComputeCheckoutSync(&ComputeApiArgs{Json: `{"credits":10}`})
		var refusal *ComputeApiError
		if result != nil || !errors.As(err, &refusal) || refusal.Code != c.refusal {
			t.Errorf("%s: %+v, %v", c.label, result, err)
		}
		seen := server.seen()
		for _, request := range seen {
			if request.authorization != "Bearer "+device {
				t.Errorf("%s: %s %s carried another credential", c.label, request.method, request.path)
			}
		}
		if len(seen) != c.requests {
			t.Errorf("%s: %d requests, want %d", c.label, len(seen), c.requests)
		}
	}
}

// The owner's sign-in and a device's token reach api's own origin alone. An answer that points elsewhere, here at another
// port of api's host, which net/http hands the bearer and the body, ends the call: neither a compute call sent once more
// with the sign-in nor any other call that carries either is followed there.
func TestComputeApiSignInFollowsNoRedirect(t *testing.T) {
	elsewhere := &computeApiTestServer{answer: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) }}
	other := httptest.NewServer(elsewhere)
	defer other.Close()
	networkId := NewId().String()
	signIn, device := credentialTestNetworkJwt(t, networkId), credentialTestClientJwt(t, networkId, "device")
	server := &computeApiTestServer{answer: func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+signIn || !strings.HasPrefix(r.URL.Path, "/compute/") {
			http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "credential_refused", "retry_after_ms": 0, "owner_sign_in": true})
	}}
	_, api := newTestApi(t, server)
	api.SetByJwt(signIn)
	installTestDeviceByJwt(t, api, nil, device, nil)
	for name, run := range map[string]func() error{
		"a redemption": func() error {
			_, err := api.ComputePromoRedeemSync(&ComputeApiArgs{Json: `{"code":"TESTCODE0001"}`})
			return err
		},
		"the charges": func() error { _, err := api.ComputeChargesSync(""); return err },
		"an admin read": func() error {
			_, err := api.getHttpGetRaw()(t.Context(), api.apiUrl+"/network/clients", api.GetByJwt())
			return err
		},
		"an admin act": func() error {
			_, err := api.getHttpPostRaw()(t.Context(), api.apiUrl+"/network/emoji", []byte(`{}`), api.GetByJwt())
			return err
		},
	} {
		before := len(server.seen())
		if err := run(); err == nil {
			t.Errorf("%s was answered from elsewhere", name)
		}
		seen := server.seen()[before:]
		if len(seen) == 0 || seen[len(seen)-1].authorization != "Bearer "+signIn {
			t.Errorf("%s did not reach api with the sign-in: %+v", name, seen)
		}
	}
	for name, run := range map[string]func() error{
		"a device's read": func() error {
			_, err := api.getHttpGetRaw()(t.Context(), api.apiUrl+"/sidecar/limits", device)
			return err
		},
		"a device's post": func() error {
			_, err := api.getHttpPostRaw()(t.Context(), api.apiUrl+"/connect/control", []byte(`{}`), device)
			return err
		},
		"a device's stream": func() error {
			_, err := api.getHttpPostStreamRaw()(t.Context(), api.apiUrl+"/feedback/logs", strings.NewReader("synthetic"), device)
			return err
		},
	} {
		if err := run(); err == nil {
			t.Errorf("%s was answered from elsewhere", name)
		}
		if seen := server.seen(); seen[len(seen)-1].authorization != "Bearer "+device {
			t.Errorf("%s did not reach api with the device's token", name)
		}
	}
	if seen := elsewhere.seen(); len(seen) != 0 {
		t.Fatalf("the calls went on to %+v", seen)
	}
}
