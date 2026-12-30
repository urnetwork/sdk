//go:build !ios_extension && !js

package sdk

// Compute() for the apps (sidecar_compute.go; BAL-M12-19; DESIGN-COMPUTE §15.3, §9.5): its JSON shapes, the local's
// and the daemon's alike, refusals included; a store purchase reported through the app's own Api with the network's
// credential, under purchase_report.go's contract; a tier sold only where the person may buy and sales are open;
// the remote backend calling ur daemon's compute methods, the person's acts confirmed; and every exported signature
// one gomobile binds. Synthetic values only.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// One call the daemon took.
type testComputeDaemonCall struct {
	method    string
	confirmed bool
	params    json.RawMessage
}

// A daemon answering ur's compute methods from replies, recording each call.
type testComputeDaemon struct {
	stateLock sync.Mutex
	calls     []testComputeDaemonCall
	replies   map[string]any
}

// Use only the supplied replies. Missing methods model an older peer.
func newTestComputeDaemon(replies map[string]any) *testComputeDaemon {
	return &testComputeDaemon{replies: replies}
}

// The synthetic peer has no local device identity.
func (self *testComputeDaemon) sidecarId() *Id {
	return nil
}

// Start online without a pending control error.
func (self *testComputeDaemon) state() (string, string) {
	return "online", ""
}

// Keep one generation across all calls.
func (self *testComputeDaemon) generation() int64 {
	return 1
}

// The fixture has no remote state to refresh.
func (self *testComputeDaemon) refresh(ctx context.Context) error {
	return nil
}

// A billing test cannot pair another client.
func (self *testComputeDaemon) pair(ctx context.Context, childJwt string) (*sidecarControlPairReply, error) {
	return nil, errors.New("this daemon pairs nothing")
}

// Return the same paired network for each request.
func (self *testComputeDaemon) network() string {
	return "the paired network"
}

// Record even unsupported methods and pass replies through the wire format.
func (self *testComputeDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	paramsJson, err := json.Marshal(params)
	if err != nil {
		return err
	}
	self.stateLock.Lock()
	self.calls = append(self.calls, testComputeDaemonCall{method: method, confirmed: confirmed, params: paramsJson})
	reply, ok := self.replies[method]
	self.stateLock.Unlock()
	if !ok {
		return &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}
	}
	replyJson, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(replyJson, result)
}

// There is no connection to tear down.
func (self *testComputeDaemon) close() {
}

// Snapshot every call without consuming the history.
func (self *testComputeDaemon) taken() []testComputeDaemonCall {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.calls)
}

// A balance as the daemon and the core answer it.
func testComputeBalance(mayBuy bool, salesOpen bool) *sidecar.ComputeBalance {
	return &sidecar.ComputeBalance{
		AvailableNanoUsd: 4_500_000_000, HeldNanoUsd: 500_000_000, BalanceNanoUsd: 5_000_000_000,
		State: sidecar.ComputeAccountStateActive, Version: 7, MayBuy: mayBuy, SalesOpen: salesOpen,
		AtRiskEnclaveIds: []sidecar.Id{}, UpdateTime: time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC),
	}
}

// The answers' shapes: the daemon's JSON reaches the app as the core's types write it, a refusal api answered with a
// code reads {"refusal": {...}} with no error on both backends, any other failure is the app's error, and a Sidecar
// with no core answers an error from every call.
func TestSidecarComputeJsonShapes(t *testing.T) {
	balance := testComputeBalance(true, true)
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeBalance: balance})
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	balanceJson, err := compute.Balance()
	if err != nil {
		t.Fatal(err)
	}
	read := &sidecar.ComputeBalance{}
	if err := json.Unmarshal([]byte(balanceJson), read); err != nil {
		t.Fatal(err)
	}
	if read.AvailableNanoUsd != balance.AvailableNanoUsd || read.State != balance.State || !read.MayBuy || !read.UpdateTime.Equal(balance.UpdateTime) {
		t.Errorf("the balance reads %+v", read)
	}
	// the core's answer is the same JSON the daemon writes
	localJson, err := sidecarComputeJson(balance, nil)
	if err != nil {
		t.Fatal(err)
	}
	if localJson != balanceJson {
		t.Errorf("the core's JSON %s differs from the daemon's %s", localJson, balanceJson)
	}
	// a refusal with a code is an answer, with no error; another failure is an error
	refusalJson, err := sidecarComputeJson(nil, &sidecar.SidecarApiError{Route: "GET /compute/balance", Status: http.StatusForbidden, Code: "may_not_buy", RetryAfterMs: 1500})
	if err != nil || refusalJson != `{"refusal":{"code":"may_not_buy","retry_after_ms":1500}}` {
		t.Errorf("a refusal answers %s, %v", refusalJson, err)
	}
	failure := errors.New("the api did not answer")
	if _, err := sidecarComputeJson(nil, failure); !errors.Is(err, failure) {
		t.Errorf("a failure answers %v", err)
	}
	if _, err := sidecarComputeJson(nil, &sidecar.SidecarApiError{Route: "GET /compute/balance", Status: http.StatusBadGateway}); err == nil {
		t.Error("a refusal with no code answered no error")
	}

	// no core
	nothing := newSidecarCompute(&sidecarComputeArgs{})
	if _, err := nothing.Balance(); !errors.Is(err, errSidecarComputeNoCore) {
		t.Errorf("Balance on no core: %v", err)
	}
	if _, err := nothing.Spend(""); !errors.Is(err, errSidecarComputeNoCore) {
		t.Errorf("Spend on no core: %v", err)
	}
	if err := nothing.Request("model"); !errors.Is(err, errSidecarComputeNoCore) {
		t.Errorf("Request on no core: %v", err)
	}
	if _, err := nothing.Terms(); !errors.Is(err, errSidecarComputeNoCore) {
		t.Errorf("Terms on no core: %v", err)
	}
	if err := nothing.AcceptTerms("1"); !errors.Is(err, errSidecarComputeNoCore) {
		t.Errorf("AcceptTerms on no core: %v", err)
	}
	// a malformed request is refused before any backend
	if _, err := compute.Charges(`{"cursor":"a","card":"4242"}`); !errors.Is(err, errSidecarComputeRequest) {
		t.Errorf("a request with an unknown field: %v", err)
	}
	if _, err := compute.Spend(`{"by":"device"}`); !errors.Is(err, errSidecarComputeRequest) {
		t.Errorf("a spend view by no dimension: %v", err)
	}
	if err := compute.Request("unrecognized"); !errors.Is(err, errSidecarComputeRequest) {
		t.Errorf("an unknown action: %v", err)
	}
	if len(daemon.taken()) != 1 {
		t.Errorf("a refused request reached the daemon: %d calls", len(daemon.taken()))
	}
}

// A store purchase goes through the app's own Api, with the network's credential, to the verify route of its store,
// as Pro's do; the answer says whether the status is terminal and what to do with the store: keep the proof and report
// again after the contract's wait while pending, finish an App Store transaction once terminal, acknowledge a Play
// subscription, and nothing for a Play consumable, which the server consumes; a transport failure is an error, never
// terminal.
func TestStorePurchaseUsesTheNetworkCredentialAndTheContract(t *testing.T) {
	type seen struct {
		path          string
		authorization string
		body          map[string]any
	}
	var stateLock sync.Mutex
	requests := []*seen{}
	status, held := "", false
	setHeld := func(set bool) {
		stateLock.Lock()
		defer stateLock.Unlock()
		held = set
	}
	api := newTestPaymentApi(t, func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body := map[string]any{}
		json.Unmarshal(data, &body)
		stateLock.Lock()
		requests = append(requests, &seen{path: r.URL.Path, authorization: r.Header.Get("Authorization"), body: body})
		answer, answerHeld := status, held
		stateLock.Unlock()
		if answer == "" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"status": answer, "held": answerHeld})
	})
	compute := newSidecarCompute(&sidecarComputeArgs{})
	report := func(answer string, market string, purchaseJson string) *sidecarComputeStorePurchaseAnswer {
		t.Helper()
		stateLock.Lock()
		status = answer
		stateLock.Unlock()
		reply, err := compute.StorePurchase(api, market, purchaseJson)
		if err != nil {
			t.Fatalf("%s %s: %v", market, answer, err)
		}
		read := &sidecarComputeStorePurchaseAnswer{}
		if err := json.Unmarshal([]byte(reply), read); err != nil {
			t.Fatal(err)
		}
		return read
	}

	apple := `{"signed_transaction":"test.jws.transaction"}`
	if answer := report(PurchaseReportStatusPending, sidecarComputeMarketAppStore, apple); answer.Terminal || answer.Finalize != SidecarComputeFinalizeKeep || answer.RetryAfterMs != 1_000 {
		t.Errorf("a pending App Store report: %+v", answer)
	}
	if answer := report(PurchaseReportStatusPending, sidecarComputeMarketAppStore, `{"signed_transaction":"test.jws.transaction","attempt":2}`); answer.RetryAfterMs != 30_000 {
		t.Errorf("a third pending report waits %d ms", answer.RetryAfterMs)
	}
	subscription := `{"product_id":"compute.monthly.25","purchase_token":"test-play-token-2"}`
	// another network's: open in the store until the server holds it for that network
	if answer := report(PurchaseReportStatusWrongNetwork, sidecarComputeMarketAppStore, apple); answer.Terminal || answer.Finalize != SidecarComputeFinalizeKeep || answer.RetryAfterMs != 1_000 {
		t.Errorf("an App Store purchase of another network that nobody holds: %+v", answer)
	}
	if answer := report(PurchaseReportStatusWrongNetwork, sidecarComputeMarketGooglePlay, subscription); answer.Terminal || answer.Finalize != SidecarComputeFinalizeKeep {
		t.Errorf("a Play purchase of another network that nobody holds: %+v", answer)
	}
	setHeld(true)
	if answer := report(PurchaseReportStatusWrongNetwork, sidecarComputeMarketGooglePlay, subscription); !answer.Terminal || answer.Finalize != SidecarComputeFinalizeAcknowledge {
		t.Errorf("a Play purchase that another network was credited for: %+v", answer)
	}
	if answer := report(PurchaseReportStatusWrongNetwork, sidecarComputeMarketAppStore, apple); !answer.Terminal || answer.Finalize != SidecarComputeFinalizeFinish {
		t.Errorf("an App Store purchase that another network was credited for: %+v", answer)
	}
	setHeld(false)
	for _, terminal := range []string{PurchaseReportStatusCredited, PurchaseReportStatusAlreadyCredited, PurchaseReportStatusInvalid} {
		if answer := report(terminal, sidecarComputeMarketAppStore, apple); !answer.Terminal || answer.Finalize != SidecarComputeFinalizeFinish || answer.Status != terminal {
			t.Errorf("an App Store %s: %+v", terminal, answer)
		}
	}
	consumable := `{"product_id":"compute.credits.25","purchase_token":"test-play-token","consumable":true}`
	if answer := report(PurchaseReportStatusCredited, sidecarComputeMarketGooglePlay, consumable); !answer.Terminal || answer.Finalize != SidecarComputeFinalizeNone {
		t.Errorf("a Play consumable credited: %+v", answer)
	}
	if answer := report(PurchaseReportStatusCredited, sidecarComputeMarketGooglePlay, subscription); !answer.Terminal || answer.Finalize != SidecarComputeFinalizeAcknowledge {
		t.Errorf("a Play subscription credited: %+v", answer)
	}
	if answer := report(PurchaseReportStatusInvalid, sidecarComputeMarketGooglePlay, subscription); !answer.Terminal || answer.Finalize != SidecarComputeFinalizeNone {
		t.Errorf("a Play purchase that never verifies: %+v", answer)
	}
	if answer := report(PurchaseReportStatusPending, sidecarComputeMarketGooglePlay, subscription); answer.Terminal || answer.Finalize != SidecarComputeFinalizeKeep {
		t.Errorf("a pending Play purchase: %+v", answer)
	}
	// a transport failure is an error: keep the proof
	stateLock.Lock()
	status = ""
	stateLock.Unlock()
	if _, err := compute.StorePurchase(api, sidecarComputeMarketAppStore, apple); err == nil {
		t.Error("a failed report answered")
	}

	// every report went to its store's verify route with the network's credential, the proof in its body
	stateLock.Lock()
	defer stateLock.Unlock()
	if len(requests) != 14 {
		t.Fatalf("%d reports reached the api", len(requests))
	}
	for i, request := range requests {
		if request.authorization != "Bearer test-network-jwt" {
			t.Errorf("report %d carried %q", i, request.authorization)
		}
		switch {
		case request.path == "/subscription/verify-apple-transaction":
			if request.body["signed_transaction"] != "test.jws.transaction" {
				t.Errorf("report %d sent %v", i, request.body)
			}
		case request.path == "/subscription/verify-play-purchase":
			if request.body["purchase_token"] == "" || request.body["product_id"] == "" || request.body["consumable"] != nil {
				t.Errorf("report %d sent %v", i, request.body)
			}
		default:
			t.Errorf("report %d went to %s", i, request.path)
		}
	}

	// what is refused before anything is sent
	for label, refused := range map[string]func() error{
		"no Api": func() error {
			_, err := compute.StorePurchase(nil, sidecarComputeMarketAppStore, apple)
			return err
		},
		"Stripe": func() error {
			_, err := compute.StorePurchase(api, "stripe", apple)
			return err
		},
		"an App Store report with a Play token": func() error {
			_, err := compute.StorePurchase(api, sidecarComputeMarketAppStore, `{"signed_transaction":"x","purchase_token":"y"}`)
			return err
		},
		"a Play report with no product": func() error {
			_, err := compute.StorePurchase(api, sidecarComputeMarketGooglePlay, `{"purchase_token":"y"}`)
			return err
		},
		"an unknown field": func() error {
			_, err := compute.StorePurchase(api, sidecarComputeMarketAppStore, `{"signed_transaction":"x","receipt":"y"}`)
			return err
		},
	} {
		if err := refused(); !errors.Is(err, errSidecarComputeRequest) {
			t.Errorf("%s: %v", label, err)
		}
	}
	if len(requests) != 14 {
		t.Errorf("a refused report reached the api")
	}
}

// Reject old renewal fields and duplicate keys before contacting the peer.
func testComputeLegacyCheckoutRefused(t *testing.T, compute *SidecarCompute) {
	t.Helper()
	for _, request := range []string{
		`{"credits":25,"auto_renew":"threshold"}`, `{"credits":25,"below_nano_usd":1}`,
		`{"tier":1,"AUTO_RENEW":"monthly"}`, `{"credits":25,"credits":50}`, `{"tier":1,"tier":2}`,
	} {
		if url, err := compute.Checkout(request); url != "" || !errors.Is(err, errSidecarComputeRequest) {
			t.Fatal("legacy checkout reached an older peer")
		}
	}
}

// An attached Sidecar refuses them itself as well: its daemon is asked nothing.
func TestSidecarComputeOldRenewalFieldsNeverReachTheDaemon(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeCheckout: &sidecar.ComputeCheckout{Url: "https://checkout.example/test"},
	})
	testComputeLegacyCheckoutRefused(t, newSidecarCompute(&sidecarComputeArgs{remote: daemon}))
	if calls := daemon.taken(); len(calls) != 0 {
		t.Fatalf("the daemon was asked %d times", len(calls))
	}
}

// Read thirty days of itemized spending without invoking legacy billing.
func TestSidecarComputeNativeSpendRequestsThirtyDays(t *testing.T) {
	role := newTestT4Role(t, SidecarHostClassIos)
	first := time.Date(2026, time.October, 26, 0, 0, 0, 0, time.UTC)
	days := make([]string, 30)
	figures := make([]*sidecar.ComputeSpendFigures, len(days))
	for i := range days {
		days[i] = first.AddDate(0, 0, i).Format(time.DateOnly)
		figures[i] = &sidecar.ComputeSpendFigures{}
	}
	figures[0] = &sidecar.ComputeSpendFigures{AmountNanoUsd: 15, Count: 1}
	answer, err := json.Marshal(map[string]any{
		"by": "member", "days": days, "first_charge_day": "2025-12-10", "held_nano_usd": 11, "update_time_ms": 1,
		"lines": []sidecar.ComputeSpendLine{{
			Kind:  sidecar.ComputeChargeKindWebSearch,
			Total: &sidecar.ComputeSpendFigures{AmountNanoUsd: 90, Count: 5},
			Days:  figures,
			Rows:  []*sidecar.ComputeSpendRow{},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	received := make(chan bool, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/compute/auto-renew" || r.URL.Path == "/compute/checkout" || r.URL.Path == "/compute/balance" {
			t.Errorf("legacy billing request reached the server: %s", r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"checkout_url":"https://checkout.example/test"}`)
			return
		}
		if r.URL.Path != "/compute/spend" {
			role.coreServer.ServeHTTP(w, r)
			return
		}
		token, hasBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		child, parseErr := parseByJwtClientId(token)
		memberSpend := r.URL.RawQuery == "by=member&days=30"
		agentSpend := r.URL.RawQuery == "by=agent&days=30"
		exact := hasBearer && parseErr == nil && child.String() == role.childClientId.String() &&
			r.Method == http.MethodGet && (memberSpend || agentSpend)
		select {
		case received <- exact:
		default:
			t.Error("spend sent more than two requests")
		}
		if !exact {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if agentSpend {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"code":"consent_required","retry_after_ms":0}`)
			return
		}
		_, _ = w.Write(answer)
	}))
	t.Cleanup(server.Close)
	role.coreUrl = server.URL
	local, err := role.boot()
	if err != nil {
		t.Fatal(err)
	}
	role.awaitUnenrolled()
	if err := role.enroll(); err != nil {
		t.Fatal(err)
	}
	// Offline status can be published before the run loop installs its generation.
	ready, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	changes := time.NewTicker(time.Millisecond)
	defer changes.Stop()
	for local.Core().Stats().GenerationCount == 0 {
		select {
		case <-changes.C:
		case <-ready.Done():
			t.Fatal("the enrolled Sidecar did not start")
		}
	}
	testComputeLegacyCheckoutRefused(t, local.Compute())
	encoded, err := local.Compute().Spend(`{"by":"member"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(received) != 1 || !<-received {
		t.Fatal("the native call did not send exactly one scoped 30-day request")
	}
	var view sidecar.ComputeSpendView
	if err := json.Unmarshal([]byte(encoded), &view); err != nil {
		t.Fatal(err)
	}
	if view.By != sidecar.ComputeSpendByMember || !slices.Equal(view.Days, days) || !view.WindowStart.Equal(first) ||
		!view.WindowEnd.Equal(first.AddDate(0, 0, 30)) || view.FirstChargeDay != "2025-12-10" || view.HeldNanoUsd != 11 ||
		view.AllTotal == nil || view.AllTotal.AmountNanoUsd != 90 || len(view.AllDays) != 30 || view.AllDays[0].AmountNanoUsd != 15 {
		t.Fatal("the native view lost its UTC bounds, lifetime total, holds, or first day's spend")
	}
	refusal, err := local.Compute().Spend(`{"by":"agent"}`)
	if err != nil || refusal != `{"refusal":{"code":"consent_required"}}` || len(received) != 1 || !<-received {
		t.Fatalf("the native call did not keep its scoped refusal: %v", err)
	}
}

// On the remote backend each call is ur daemon's compute method, naming the paired network: the reads and the budget
// raise unconfirmed, a redemption and an auto-renew change, the person's own acts in the app's UI, its Confirm methods
// sent confirmed; a refusal reaches the app as the daemon's answer, or for Checkout and Request as an error naming
// its code alone.
func TestRemoteModeCallsTheDaemonMethods(t *testing.T) {
	legacySpend := &sidecar.ComputeSpendView{
		By:          sidecar.ComputeSpendByModel,
		Days:        []string{"2026-11-18", "2026-11-19", "2026-11-20", "2026-11-21", "2026-11-22", "2026-11-23", "2026-11-24"},
		WindowStart: time.Date(2026, time.November, 18, 0, 0, 0, 0, time.UTC),
		WindowEnd:   time.Date(2026, time.November, 25, 0, 0, 0, 0, time.UTC),
	}
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeBalance: testComputeBalance(true, true),
		sidecarControlMethodComputeCharges: &sidecar.ComputeChargesView{Charges: []*sidecar.ComputeChargeViewRow{}, NextCursor: "next"},
		sidecarControlMethodComputeStatement: &sidecar.ComputeStatementView{Month: "2026-11", Lots: []*sidecar.ComputeLotRow{},
			Rows: []*sidecar.ComputeStatementViewRow{{Row: &sidecar.ComputeStatementRow{Day: "2026-11-24", Kind: sidecar.ComputeChargeKindInference,
				AmountNanoUsd: 90, Count: 2, Units: sidecar.ComputeUnits{InputTokens: 400, CacheWriteTokens: 300}}}}},
		sidecarControlMethodComputeSpend:       legacySpend,
		sidecarControlMethodComputeCheckout:    &sidecar.ComputeCheckout{Url: "https://checkout.example/c/test"},
		sidecarControlMethodComputeRedeem:      &sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{Code: "code_unknown"}},
		sidecarControlMethodComputeRequest:     &sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{Code: "role_required"}},
		sidecarControlMethodComputeBudgetRaise: &sidecar.ComputeBudgetRaiseResult{Outcome: sidecar.ComputeBudgetRaisePending},
	})
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	if _, err := compute.Balance(); err != nil {
		t.Fatal(err)
	}
	if answer, err := compute.Charges(`{"cursor":"page-2"}`); err != nil || !json.Valid([]byte(answer)) {
		t.Fatalf("Charges: %s, %v", answer, err)
	}
	statementJson, err := compute.Statement(`{"month":"2026-11"}`)
	var statement sidecar.ComputeStatementView
	if err != nil || json.Unmarshal([]byte(statementJson), &statement) != nil || statement.Month != "2026-11" || len(statement.Rows) != 1 ||
		statement.Rows[0].Row.AmountNanoUsd != 90 || statement.Rows[0].Row.Units.CacheWriteTokens != 300 {
		t.Fatalf("Statement: %s, %v", statementJson, err)
	}
	for _, request := range []string{"", `{"month":"2026-13"}`, `{"month":"November"}`, `{"month":"2026-11","day":"2"}`} {
		if answer, err := compute.Statement(request); err == nil || answer != "" {
			t.Errorf("a statement of %q was asked for: %s", request, answer)
		}
	}
	spendJson, err := compute.Spend(`{"by":"model"}`)
	var spend sidecar.ComputeSpendView
	if err != nil || json.Unmarshal([]byte(spendJson), &spend) != nil || spend.By != legacySpend.By ||
		!slices.Equal(spend.Days, legacySpend.Days) || !spend.WindowStart.Equal(legacySpend.WindowStart) || !spend.WindowEnd.Equal(legacySpend.WindowEnd) {
		t.Fatalf("Spend changed the old daemon's window: %s, %v", spendJson, err)
	}
	if url, err := compute.Checkout(`{"credits":25}`); err != nil || url != "https://checkout.example/c/test" {
		t.Fatalf("Checkout: %s, %v", url, err)
	}
	if answer, err := compute.Redeem("TESTCODE0001"); err != nil || answer != `{"refusal":{"code":"code_unknown"}}` {
		t.Fatalf("Redeem: %s, %v", answer, err)
	}
	err = compute.Request("model")
	if err == nil || err.Error() != "compute refused: role_required" {
		t.Fatalf("Request: %v", err)
	}
	if answer, err := compute.RaiseBudget(`{"agent_id":"` + sidecar.NewId().String() + `","period":"day","amount_nano_usd":10000000000,"current_nano_usd":5000000000}`); err != nil || !json.Valid([]byte(answer)) {
		t.Fatalf("RaiseBudget: %s, %v", answer, err)
	}

	calls := daemon.taken()
	want := []struct {
		method    string
		confirmed bool
		field     string
		value     any
	}{
		{method: sidecarControlMethodComputeBalance},
		{method: sidecarControlMethodComputeCharges, field: "cursor", value: "page-2"},
		{method: sidecarControlMethodComputeStatement, field: "month", value: "2026-11"},
		{method: sidecarControlMethodComputeSpend, field: "by", value: "model"},
		{method: sidecarControlMethodComputeCheckout, field: "credits", value: float64(25)},
		{method: sidecarControlMethodComputeRedeem, confirmed: true, field: "code", value: "TESTCODE0001"},
		{method: sidecarControlMethodComputeRequest, confirmed: true, field: "action", value: "model"},
		{method: sidecarControlMethodComputeBudgetRaise, field: "period", value: "day"},
	}
	if len(calls) != len(want) {
		t.Fatalf("%d calls, want %d", len(calls), len(want))
	}
	for i, w := range want {
		params := map[string]any{}
		if err := json.Unmarshal(calls[i].params, &params); err != nil {
			t.Fatal(err)
		}
		if calls[i].method != w.method || calls[i].confirmed != w.confirmed || params["network"] != "the paired network" {
			t.Errorf("call %d: %s confirmed %v, params %v", i, calls[i].method, calls[i].confirmed, params)
		}
		if w.field != "" && params[w.field] != w.value {
			t.Errorf("call %d's %s is %v", i, w.field, params[w.field])
		}
		if w.method == sidecarControlMethodComputeSpend && len(params) != 2 {
			t.Errorf("the spend command added fields to the old daemon's network and by parameters: %v", params)
		}
	}
}

// A read returns the full text. The explicit human action sends exactly the shown int64 version, with confirmation,
// to the same network. Choose a version that cannot round-trip through a float64.
func TestSidecarComputeTermsKeepTheShownVersion(t *testing.T) {
	const version = 9_007_199_254_740_993
	clause := &sidecar.ComputeTermsClause{Version: version, Text: "A synthetic clause.\nIts whole second line.\n"}
	memberId := sidecar.Id{1}
	at := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeTerms: &sidecar.ComputeTerms{
			TermsVersion: 1, WebSearchClause: clause, Accepted: []*sidecar.ComputeTermsAcceptance{}, MayAccept: true,
		},
		sidecarControlMethodComputeTermsAccept: &sidecar.ComputeTerms{
			TermsVersion: 1, WebSearchClause: clause, MayAccept: true, SearchAccepted: true, SearchCurrent: true,
			Accepted: []*sidecar.ComputeTermsAcceptance{{
				Clause: sidecar.ComputeTermsClauseWebSearch, Version: version, MemberId: memberId, AcceptTime: at,
			}},
		},
	})
	app := &Sidecar{remote: daemon}
	compute := app.Compute()
	raw, err := compute.Terms()
	view := &sidecar.ComputeTerms{}
	if err != nil || json.Unmarshal([]byte(raw), view) != nil || view.WebSearchClause == nil || *view.WebSearchClause != *clause ||
		!view.MayAccept || view.SearchAccepted || view.SearchCurrent || len(view.Accepted) != 0 {
		t.Fatalf("read the complete unaccepted clause: %s, %v", raw, err)
	}
	if err := compute.AcceptTerms("9007199254740993"); err != nil {
		t.Fatalf("accept the shown version: %v", err)
	}
	calls := daemon.taken()
	if len(calls) != 2 || calls[0].method != sidecarControlMethodComputeTerms || calls[0].confirmed ||
		calls[1].method != sidecarControlMethodComputeTermsAccept || !calls[1].confirmed {
		t.Fatalf("expected exactly an unconfirmed read then a confirmed write: %+v", calls)
	}
	var readParams sidecarControlComputeParams
	var acceptParams sidecarControlComputeTermsAcceptParams
	if json.Unmarshal(calls[0].params, &readParams) != nil || json.Unmarshal(calls[1].params, &acceptParams) != nil ||
		readParams.Network != "the paired network" || acceptParams.Network != readParams.Network || acceptParams.Version != version {
		t.Fatalf("the read and write did not name the same network and exact shown version: %+v, %+v", readParams, acceptParams)
	}
}

// Invalid input never reaches the control session, and the SDK keeps declines or missing receipts distinct from success.
func TestSidecarComputeTermsRejectRefusalsAndMissingReceipts(t *testing.T) {
	daemon := newTestComputeDaemon(nil)
	compute := (&Sidecar{remote: daemon}).Compute()
	for _, invalid := range []string{"", "0", "-1", "+1", "01", "2.5", "1e2", "9223372036854775808"} {
		if err := compute.AcceptTerms(invalid); !errors.Is(err, errSidecarComputeRequest) {
			t.Errorf("malformed version %q returned %v", invalid, err)
		}
	}
	if len(daemon.taken()) != 0 {
		t.Fatal("an invalid version reached the daemon")
	}
	for _, code := range []string{sidecar.ComputeRefusalTermsChanged, sidecar.ComputeRefusalTermsUnpublished, sidecar.ComputeRefusalRoleRequired} {
		reply := &sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{Code: code}}
		daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeTermsAccept: reply})
		compute := (&Sidecar{remote: daemon}).Compute()
		var refusal *sidecarComputeRefusalError
		if err := compute.AcceptTerms("2"); !errors.As(err, &refusal) || refusal.code != code {
			t.Errorf("refusal %q returned %v", code, err)
		}
	}
	oldReceipt := &sidecar.ComputeTermsAcceptance{
		Clause: sidecar.ComputeTermsClauseWebSearch, Version: 1, MemberId: sidecar.Id{1},
		AcceptTime: time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC),
	}
	for _, terms := range []*sidecar.ComputeTerms{nil, {Accepted: []*sidecar.ComputeTermsAcceptance{nil, oldReceipt}}} {
		daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeTermsAccept: terms})
		compute := (&Sidecar{remote: daemon}).Compute()
		if err := compute.AcceptTerms("2"); !errors.Is(err, sidecar.ErrSidecarApiReply) {
			t.Errorf("a missing new receipt returned %v", err)
		}
	}
}

// Every exported signature the file adds is one gomobile binds (sidecar_accessors_compute_test.go's check), the app's
// Api among them.
func TestSidecarComputeSignaturesAreGomobileSafe(t *testing.T) {
	findings := testComputeSignatureFindings(t, []string{"sidecar_compute.go", "sidecar_compute_tiers.go"}, map[string]string{"Sidecar": "struct", "Api": "struct", "Sub": "interface"})
	for _, finding := range findings {
		t.Error(finding)
	}
}

// The paired desktop's personal counts reach the app outside monetary lines.
func TestSidecarComputeSpendPersonalPlanRows(t *testing.T) {
	view := &sidecar.ComputeSpendView{By: sidecar.ComputeSpendByModel, AllTotal: &sidecar.ComputeSpendFigures{AmountNanoUsd: 9},
		Plans: []*sidecar.PlanUsage{{Plan: "chatgpt", Model: "chatgpt-x", AllTime: sidecar.PlanUsageCount{Calls: 3, Tokens: 72}}}}
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeSpend: view})
	raw, err := newSidecarCompute(&sidecarComputeArgs{remote: daemon}).Spend(`{"by":"model"}`)
	var got sidecar.ComputeSpendView
	if err != nil || json.Unmarshal([]byte(raw), &got) != nil || len(got.Plans) != 1 || got.Plans[0].AllTime.Tokens != 72 || got.AllTotal.AmountNanoUsd != 9 || len(got.Lines) != 0 {
		t.Fatalf("spend %s, %v", raw, err)
	}
}

// Answers refer to exactly the revision the app saw and cannot be submitted
// again after success without refreshing the provider page.
func TestComputeProviderAnswerUsesDisplayedRevision(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeOverruns:      &sidecar.ComputeOverrunsView{CanAnswer: true, Providers: []*sidecar.ComputeProviderStatus{{Provider: "engy", State: "paused", Open: true, Revision: 12}}},
		sidecarControlMethodComputeAnswerOverrun: struct{}{},
	})
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	if err := compute.AnswerOverrun("engy", "keep"); err == nil {
		t.Fatal("answered before display")
	}
	if _, err := compute.Providers(); err != nil {
		t.Fatal(err)
	}
	if err := compute.AnswerOverrun("engy", "keep"); err != nil {
		t.Fatal(err)
	}
	if err := compute.AnswerOverrun("engy", "keep"); err == nil {
		t.Fatal("submitted an old choice")
	}
	calls := daemon.taken()
	if len(calls) != 2 || calls[0].confirmed || !calls[1].confirmed || calls[1].method != sidecarControlMethodComputeAnswerOverrun {
		t.Fatalf("calls %+v", calls)
	}
	var decision sidecar.ComputeProviderDecision
	if err := json.Unmarshal(calls[1].params, &decision); err != nil || decision.Provider != "engy" || decision.Revision != 12 || decision.Answer != "keep" {
		t.Fatalf("decision %+v %v", decision, err)
	}
}

// An app cannot submit a stop on an incomplete preview. The daemon receives
// the displayed routing revision alongside the broker's provider revision.
func TestComputeProviderStopUsesDisplayedPreview(t *testing.T) {
	revision := strings.Repeat("c", 64)
	target := "engy"
	status := &sidecar.ComputeProviderStatus{Provider: "saygm", State: "paused", Open: true, Revision: 3}
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeOverruns:      &sidecar.ComputeOverrunsView{CanAnswer: true, Providers: []*sidecar.ComputeProviderStatus{status}, VerifiedHardware: []string{"chutes"}},
		sidecarControlMethodComputeAnswerOverrun: struct{}{},
	})
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	if _, err := compute.Providers(); err != nil {
		t.Fatal(err)
	}
	if err := compute.AnswerOverrun("saygm", "stop"); err == nil {
		t.Fatal("answered on a missing preview")
	}
	status.StopPreview = &sidecar.ComputeProviderStopPreview{PolicyRevision: revision, Models: []string{"saygm-glm-5.2-high"}, Moves: []sidecar.ComputeProviderMove{{Model: "saygm-glm-5.2-high", Destination: &target}}}
	if _, err := compute.Providers(); err != nil {
		t.Fatal(err)
	}
	if err := compute.AnswerOverrun("saygm", "stop"); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	if len(calls) != 3 || !calls[2].confirmed || calls[2].method != sidecarControlMethodComputeAnswerOverrun {
		t.Fatalf("calls %v", calls)
	}
	var decision sidecar.ComputeProviderDecision
	if err := json.Unmarshal(calls[2].params, &decision); err != nil || decision.PolicyRevision != revision || decision.Revision != 3 || decision.Answer != "stop" {
		t.Fatalf("decision %+v, %v", decision, err)
	}
}
