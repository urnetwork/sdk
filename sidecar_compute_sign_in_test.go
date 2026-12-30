//go:build !ios_extension && !js && !ios && !android

package sdk

// Compute() with the app's own Api on a network whose log is on its own devices, over a paired daemon
// (sidecar_compute_sign_in.go). A phone's own core is the end-to-end tests' (TestE2eUserPay2App).

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A daemon whose device api refuses, and which names an answer the person hands it.
type testComputeRefusedDaemon struct {
	*testComputeDaemon
}

func (self *testComputeRefusedDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	paramsJson, err := json.Marshal(params)
	if err != nil {
		return err
	}
	handed := struct {
		Answer json.RawMessage `json:"answer"`
	}{}
	if err := json.Unmarshal(paramsJson, &handed); err != nil {
		return err
	}
	if err := self.testComputeDaemon.call(ctx, method, params, confirmed, result); err != nil || handed.Answer == nil {
		return err
	}
	named, err := json.Marshal(map[string]json.RawMessage{"named": handed.Answer})
	if err != nil {
		return err
	}
	return json.Unmarshal(named, result)
}

// Pages that are opened with the app's Api give it to the compute calls, and one that has none takes nothing away.
func TestSidecarComputePagesGiveTheAppsApi(t *testing.T) {
	owner := newTestEnrolledSidecar(t)
	_, api := newTestApi(t, &computeApiTestServer{})
	newSidecarComputePlansCoreSource(owner, api)
	if owner.Compute().currentApi() != api {
		t.Fatal("the compute calls have no Api")
	}
	newSidecarComputePlansCoreSource(owner, nil)
	if owner.Compute().currentApi() != api {
		t.Fatal("a page without an Api took it away")
	}
}

// Every call api refuses the daemon's device goes out once with the person's sign-in, a view's answer goes to the
// daemon to be named, and the plan sheet and the balance say that the person may buy. No call hands the daemon the
// sign-in. Without the app's Api, or with another network's sign-in, api's refusal reaches the app.
func TestSidecarComputeSendsTheOwnersSignIn(t *testing.T) {
	networkId := sidecar.NewId()
	refusal := &sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{Code: "may_not_buy"}}
	balance := testComputeBalance(false, true)
	balance.OwnerSignIn = true
	replies := map[string]any{
		sidecarControlMethodComputeTiers:   &sidecar.ComputeTiers{NetworkId: &networkId, NetworkPlan: "community", SalesOpen: true, OwnerSignIn: true},
		sidecarControlMethodComputeBalance: balance,
	}
	for _, method := range []string{
		sidecarControlMethodComputeTerms, sidecarControlMethodComputeTermsAccept, sidecarControlMethodComputeCharges,
		sidecarControlMethodComputeStatement, sidecarControlMethodComputeSpend, sidecarControlMethodComputeCheckout,
		sidecarControlMethodComputeRedeem, sidecarControlMethodComputeInvoice,
	} {
		replies[method] = refusal
	}
	expireTime := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	answers := map[string]string{
		"GET /compute/tiers":           `{"may_buy":true}`,
		"GET /compute/charges":         `{"charges":[]}`,
		"GET /compute/statement":       `{"days":[]}`,
		"GET /compute/spend":           `{"lines":[]}`,
		"POST /compute/checkout":       `{"url":"https://checkout.stripe.com/c/pay/test","expire_time_ms":1798113600000}`,
		"POST /compute/promo/redeem":   `{"lot_id":"` + sidecar.NewId().String() + `","credit_nano_usd":5000000000,"expire_time_ms":1798113600000}`,
		"POST /compute/credits/crypto": `{"intent_id":"synthetic","network":"Bitcoin","network_warning":"Bitcoin only","amount":"0.01","address":"example","expires_at":"2027-01-15T00:00:00Z","asset":"btc","quantity":2}`,
	}
	termsJson, err := json.Marshal(map[string]any{
		"terms_version": 1, "web_search_clause": map[string]any{"version": 3, "text": "A synthetic clause, test only."},
		"accepted":   []map[string]any{{"clause": sidecar.ComputeTermsClauseWebSearch, "version": 3, "member_id": sidecar.NewId(), "accept_time_ms": expireTime.UnixMilli()}},
		"may_accept": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	answers["GET /compute/terms"], answers["POST /compute/terms"] = string(termsJson), string(termsJson)

	signIn := credentialTestNetworkJwt(t, networkId.String())
	server := &computeApiTestServer{answer: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+signIn {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(answers[r.Method+" "+r.URL.Path]))
	}}
	_, api := newTestApi(t, server)
	api.SetByJwt(signIn)
	installTestDeviceByJwt(t, api, nil, credentialTestClientJwt(t, networkId.String(), "device"), nil)

	daemon := &testComputeRefusedDaemon{testComputeDaemon: newTestComputeDaemon(replies)}
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	calls := []struct {
		name   string
		sent   string
		answer string
		run    func() (string, error)
	}{
		{name: "Terms", sent: "GET /compute/terms? ", answer: "A synthetic clause", run: compute.Terms},
		{name: "AcceptTerms", sent: `POST /compute/terms? {"clause":"web_search","version":3}`, run: func() (string, error) { return "", compute.AcceptTerms("3") }},
		{name: "Charges", sent: "GET /compute/charges?limit=", answer: `{"named":{"charges":[]}}`, run: func() (string, error) { return compute.Charges("") }},
		{name: "Statement", sent: "GET /compute/statement?month=2026-11 ", answer: `{"named":{"days":[]}}`, run: func() (string, error) { return compute.Statement(`{"month":"2026-11"}`) }},
		{name: "Spend", sent: "GET /compute/spend?by=model&days=30 ", answer: `{"named":{"lines":[]}}`, run: func() (string, error) { return compute.Spend(`{"by":"model"}`) }},
		{name: "Checkout", sent: `POST /compute/checkout? {"credits":10}`, answer: "https://checkout.stripe.com/c/pay/test", run: func() (string, error) { return compute.Checkout(`{"credits":10}`) }},
		{name: "Redeem", sent: `POST /compute/promo/redeem? {"code":"TESTCODE0001"}`, answer: `"credit_nano_usd":5000000000`, run: func() (string, error) { return compute.Redeem("TESTCODE0001") }},
		{name: "BuyCredits", sent: `POST /compute/credits/crypto? {"asset":"btc","quantity":2}`, answer: `"intent_id":"synthetic"`, run: func() (string, error) { return compute.BuyCredits(10, "crypto:btc") }},
	}
	refused := func(label string) {
		t.Helper()
		for _, c := range calls {
			if answer, err := c.run(); err == nil && !strings.Contains(answer, `{"refusal":{"code":"may_not_buy"}}`) || err != nil && err.Error() != "compute refused: may_not_buy" {
				t.Errorf("%s with %s: %q, %v", c.name, label, answer, err)
			}
		}
		for name, read := range map[string]func() (string, error){"Tiers": compute.Tiers, "Balance": compute.Balance} {
			if answer, err := read(); err != nil || !strings.Contains(answer, `"may_buy":false`) {
				t.Errorf("%s with %s: %q, %v", name, label, answer, err)
			}
		}
		if seen := server.seen(); len(seen) != 0 {
			t.Fatalf("with %s the Api sent %+v", label, seen)
		}
	}
	refused("no Api")
	_, another := newTestApi(t, server)
	another.SetByJwt(credentialTestNetworkJwt(t, sidecar.NewId().String()))
	compute.SetApi(another)
	refused("another network's sign-in")

	compute.SetApi(api)
	for i, c := range calls {
		if answer, err := c.run(); err != nil || !strings.Contains(answer, c.answer) {
			t.Errorf("%s: %q, %v", c.name, answer, err)
		}
		seen := server.seen()
		if len(seen) != i+1 {
			t.Fatalf("%s: the Api sent %+v", c.name, seen)
		}
		if sent := seen[i].method + " " + seen[i].path + "?" + seen[i].rawQuery + " " + seen[i].body; !strings.HasPrefix(sent, c.sent) {
			t.Errorf("%s sent %q, want %q", c.name, sent, c.sent)
		}
	}
	// the balance is read twice and its right once
	for _, read := range []func() (string, error){compute.Tiers, compute.Balance, compute.Balance} {
		if answer, err := read(); err != nil || !strings.Contains(answer, `"may_buy":true`) {
			t.Errorf("the person's right to buy reads %q, %v", answer, err)
		}
	}
	if seen := server.seen(); len(seen) != len(calls)+1 {
		t.Errorf("the plan sheet and two balances asked %+v", seen[len(calls):])
	}
	// the plan sheets' own source buys with a coin the same way
	sheets := &sidecarComputePlansCoreSource{compute: compute, api: api}
	if _, invoice, err := sheets.buyCredits(t.Context(), &sidecarComputeCatalog{}, 10, "btc"); err != nil || invoice == nil || invoice.intentId != "synthetic" {
		t.Errorf("the plan sheets' invoice is %+v, %v", invoice, err)
	}
	if slices.ContainsFunc(daemon.taken(), func(call testComputeDaemonCall) bool { return strings.Contains(string(call.params), signIn) }) {
		t.Error("the daemon was given the sign-in")
	}
	compute.SetApi(nil)
	if answer, err := compute.Balance(); err != nil || !strings.Contains(answer, `"may_buy":false`) {
		t.Errorf("the balance without the Api: %q, %v", answer, err)
	}

	// api may read the device the terms itself, and takes the acceptance from the person's sign-in alone: whether they may
	// accept is that sign-in's to say
	own := testComputeTerms()
	own.MayAccept, own.OwnerSignIn = false, true
	replies[sidecarControlMethodComputeTerms] = own
	compute = newSidecarCompute(&sidecarComputeArgs{remote: newTestComputeDaemon(replies)})
	for _, signedIn := range []bool{false, true} {
		if signedIn {
			compute.SetApi(api)
		}
		if answer, err := compute.Terms(); err != nil || !strings.Contains(answer, "A synthetic clause") || strings.Contains(answer, `"may_accept":true`) != signedIn {
			t.Errorf("the terms a device reads, signed in %t: %q, %v", signedIn, answer, err)
		}
	}
}

// A network whose log is on its own devices lets each of them read the clause, and takes the owner's sign-in alone for
// its acceptance (DESIGN-COMPUTE 14.3). So where the device reads that it may not accept the clause, the app that has the
// owner's sign-in shows what api answers that one, and without it what the device read. A network whose devices api
// knows by member is not asked twice.
func TestSidecarComputeTermsAreTheOwnersWhereTheDeviceMayNotAccept(t *testing.T) {
	networkId := sidecar.NewId()
	clause := &sidecar.ComputeTermsClause{Version: 3, Text: "A synthetic clause, test only."}
	ownDevices := func(owner bool) map[string]any {
		return map[string]any{
			sidecarControlMethodComputeTiers: &sidecar.ComputeTiers{NetworkId: &networkId, NetworkPlan: "community", SalesOpen: true, OwnerSignIn: owner},
			sidecarControlMethodComputeTerms: &sidecar.ComputeTerms{TermsVersion: 1, WebSearchClause: clause, Accepted: []*sidecar.ComputeTermsAcceptance{}, OwnerSignIn: owner},
		}
	}
	signIn := credentialTestNetworkJwt(t, networkId.String())
	server := &computeApiTestServer{answer: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+signIn || r.Method+" "+r.URL.Path != "GET /compute/terms" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"terms_version":1,"web_search_clause":{"version":3,"text":"A synthetic clause, test only."},"accepted":[],"may_accept":true}`))
	}}
	_, api := newTestApi(t, server)
	api.SetByJwt(signIn)
	installTestDeviceByJwt(t, api, nil, credentialTestClientJwt(t, networkId.String(), "device"), nil)
	mayAccept := func(compute *SidecarCompute) bool {
		t.Helper()
		word, err := compute.Terms()
		terms := &sidecar.ComputeTerms{}
		if err != nil || json.Unmarshal([]byte(word), terms) != nil || terms.WebSearchClause == nil || terms.WebSearchClause.Text != clause.Text {
			t.Fatalf("the terms read %q, %v", word, err)
		}
		return terms.MayAccept
	}

	compute := newSidecarCompute(&sidecarComputeArgs{remote: newTestComputeDaemon(ownDevices(true))})
	if mayAccept(compute) {
		t.Error("an app without the owner's sign-in may accept the clause")
	}
	compute.SetApi(api)
	if !mayAccept(compute) {
		t.Error("the owner may not accept the clause in their own app")
	}
	if seen := server.seen(); len(seen) != 1 {
		t.Errorf("one read of the terms sent %+v", seen)
	}

	daemon := newTestComputeDaemon(ownDevices(false))
	compute = newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	compute.SetApi(api)
	if mayAccept(compute) {
		t.Error("a member who is no Owner or Admin may accept the clause")
	}
	if seen := server.seen(); len(seen) != 1 {
		t.Errorf("a network whose devices api knows by member sent %+v", seen)
	}
	if calls := daemon.taken(); len(calls) != 1 || calls[0].method != sidecarControlMethodComputeTerms {
		t.Errorf("the device of such a network was asked %d times for its terms and its plan", len(calls))
	}
}
