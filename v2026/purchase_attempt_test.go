package sdk

// The paywall impression (client_events_paywall.go) and the purchase attempt
// (purchase_attempt.go). Both replay js/test/paywall_purchase_vectors.json,
// which js/test/paywall_purchase.test.ts replays against the web's twin.

import (
	"encoding/json"
	"os"
	"strconv"
	"sync"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

type paywallShownVector struct {
	Name       string         `json:"name"`
	EntryPoint string         `json:"entry_point"`
	Feature    string         `json:"feature"`
	Offer      bool           `json:"offer"`
	Props      map[string]any `json:"props"`
}

type purchaseIdVector struct {
	RandomHex  string `json:"random_hex"`
	PurchaseId string `json:"purchase_id"`
}

type purchaseStoreRefVector struct {
	Name     string `json:"name"`
	Store    string `json:"store"`
	StoreId  string `json:"store_id"`
	StoreRef string `json:"store_ref"`
}

type purchaseAttemptStepVector struct {
	Op         string         `json:"op"`
	StoreId    string         `json:"store_id"`
	ErrorClass string         `json:"error_class"`
	Trial      bool           `json:"trial"`
	Price      float64        `json:"price"`
	Currency   string         `json:"currency"`
	Event      string         `json:"event"`
	Props      map[string]any `json:"props"`
}

type purchaseAttemptVector struct {
	Name       string                       `json:"name"`
	PurchaseId string                       `json:"purchase_id"`
	Store      string                       `json:"store"`
	Product    string                       `json:"product"`
	Plan       string                       `json:"plan"`
	Trial      bool                         `json:"trial"`
	Price      float64                      `json:"price"`
	Currency   string                       `json:"currency"`
	Steps      []*purchaseAttemptStepVector `json:"steps"`
}

// A card purchase report's answer, as the server sends it (null for none),
// and the store id its purchase attempt ends with.
type purchaseReportStoreIdVector struct {
	Name       string          `json:"name"`
	Answer     json.RawMessage `json:"answer"`
	ReportedId string          `json:"reported_id"`
	StoreId    string          `json:"store_id"`
}

type paywallPurchaseVectors struct {
	EntryPoints    []string                       `json:"entry_points"`
	Features       []string                       `json:"features"`
	PaywallShown   []*paywallShownVector          `json:"paywall_shown"`
	PurchaseIds    []*purchaseIdVector            `json:"purchase_ids"`
	StoreRefs      []*purchaseStoreRefVector      `json:"store_refs"`
	Attempts       []*purchaseAttemptVector       `json:"attempts"`
	ReportStoreIds []*purchaseReportStoreIdVector `json:"report_store_ids"`
}

func loadPaywallPurchaseVectors(t *testing.T) *paywallPurchaseVectors {
	t.Helper()
	data, err := os.ReadFile("js/test/paywall_purchase_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	vectors := &paywallPurchaseVectors{}
	if err := json.Unmarshal(data, vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.PaywallShown) == 0 || len(vectors.StoreRefs) == 0 || len(vectors.Attempts) == 0 {
		t.Fatal("the vectors are empty")
	}
	return vectors
}

// The props of an event as json values, for comparing with a vector.
func clientEventPropsAny(t *testing.T, event *ClientEvent) map[string]any {
	t.Helper()
	props := map[string]any{}
	if err := json.Unmarshal([]byte(event.PropsJson()), &props); err != nil {
		t.Fatal(err)
	}
	return props
}

// The closed sets are the vectors' (and so the web's and the server's).
func TestPaywallSetsMatchTheVectors(t *testing.T) {
	vectors := loadPaywallPurchaseVectors(t)
	connect.AssertEqual(t, vectors.EntryPoints, paywallEntryPoints)
	connect.AssertEqual(t, vectors.Features, paywallFeatures)
	connect.AssertEqual(t, []string{
		PaywallEntryPointOnboardingPlan,
		PaywallEntryPointOnboardingOffer,
		PaywallEntryPointGetPro,
		PaywallEntryPointOutOfData,
		PaywallEntryPointFeatureGate,
		PaywallEntryPointPaymentFailed,
		PaywallEntryPointEmailLink,
		PaywallEntryPointOther,
	}, vectors.EntryPoints)
	connect.AssertEqual(t, []string{
		PaywallFeatureClientLimit,
		PaywallFeatureProxyProtocol,
		PaywallFeatureUniqueExit,
	}, vectors.Features)
}

// One event per presentation names the entry point; a feature goes with a
// feature gate only, and a value outside the sets never reaches the server,
// which would refuse the whole event for it.
func TestNewPaywallShownEventReplaysTheVectors(t *testing.T) {
	vectors := loadPaywallPurchaseVectors(t)
	for _, vector := range vectors.PaywallShown {
		event := NewPaywallShownEvent(vector.EntryPoint, vector.Feature, vector.Offer)
		connect.AssertEqual(t, EventPaywallShown, event.Name)
		if event.At == "" {
			t.Errorf("%s: no event time", vector.Name)
		}
		props := clientEventPropsAny(t, event)
		if !jsonValuesEqual(t, vector.Props, props) {
			t.Errorf("%s: props %v, want %v", vector.Name, props, vector.Props)
		}
		// what the constructor builds, the json path takes
		if err := checkClientEvent(event); err != nil {
			t.Errorf("%s: %v", vector.Name, err)
		}
	}
}

func TestNewPurchaseIdReplaysTheVectors(t *testing.T) {
	vectors := loadPaywallPurchaseVectors(t)
	for _, vector := range vectors.PurchaseIds {
		random, err := strconv.ParseUint(vector.RandomHex, 16, 64)
		if err != nil {
			t.Fatal(err)
		}
		connect.AssertEqual(t, vector.PurchaseId, newPurchaseId(random))
	}
	purchaseId := NewPurchaseAttempt(EventStoreStripe, "", PlanYearly, true, -1, "").GetPurchaseId()
	connect.AssertEqual(t, 18, len(purchaseId))
	connect.AssertEqual(t, "p_", purchaseId[:2])
}

// What store_ref says for the id an app holds: the ledger's id, a Play token's
// hash, a Stripe id never with its secret, and nothing for a coin.
func TestPurchaseStoreRefReplaysTheVectors(t *testing.T) {
	vectors := loadPaywallPurchaseVectors(t)
	for _, vector := range vectors.StoreRefs {
		storeRef := purchaseStoreRef(vector.Store, vector.StoreId)
		if storeRef != vector.StoreRef {
			t.Errorf("%s: store_ref %q, want %q", vector.Name, storeRef, vector.StoreRef)
		}
	}
}

// A card purchase's attempt ends with the invoice its report's answer names
// (invoice_id), which the server's invoice ledger and renewals key the credit
// on, else with the id it was reported by. The answer's invoice_id was not
// read: every card purchase ended with its checkout session or subscription,
// which no ledger stores.
func TestPurchaseReportStoreIdReplaysTheVectors(t *testing.T) {
	vectors := loadPaywallPurchaseVectors(t)
	if len(vectors.ReportStoreIds) == 0 {
		t.Fatal("no report store id vectors")
	}
	for _, vector := range vectors.ReportStoreIds {
		// the answer as the api decodes it
		var result *VerifyStorePurchaseResult
		if err := json.Unmarshal(vector.Answer, &result); err != nil {
			t.Fatalf("%s: %v", vector.Name, err)
		}
		storeId := PurchaseReportStoreId(result, vector.ReportedId)
		if storeId != vector.StoreId {
			t.Errorf("%s: store id %q, want %q", vector.Name, storeId, vector.StoreId)
		}
	}
}

// An attempt sends its start once and exactly one end, after the start.
func TestPurchaseAttemptReplaysTheVectors(t *testing.T) {
	vectors := loadPaywallPurchaseVectors(t)
	for _, vector := range vectors.Attempts {
		attempt := newPurchaseAttempt(
			vector.PurchaseId,
			vector.Store,
			vector.Product,
			vector.Plan,
			vector.Trial,
			vector.Price,
			vector.Currency,
		)
		connect.AssertEqual(t, vector.PurchaseId, attempt.GetPurchaseId())
		for i, step := range vector.Steps {
			var event *ClientEvent
			switch step.Op {
			case "start":
				event = attempt.Start()
			case "complete":
				event = attempt.Complete(step.StoreId)
			case "cancel":
				event = attempt.Cancel()
			case "fail":
				event = attempt.Fail(step.ErrorClass, step.StoreId)
			case "abandon":
				event = attempt.Abandon()
			case "set_terms":
				attempt.SetTerms(step.Trial, step.Price, step.Currency)
			default:
				t.Fatalf("%s step %d: unknown op %q", vector.Name, i, step.Op)
			}
			if step.Event == "" {
				if event != nil {
					t.Errorf("%s step %d (%s): built %s, want none", vector.Name, i, step.Op, event.Name)
				}
				continue
			}
			if event == nil {
				t.Errorf("%s step %d (%s): built none, want %s", vector.Name, i, step.Op, step.Event)
				continue
			}
			connect.AssertEqual(t, step.Event, event.Name)
			props := clientEventPropsAny(t, event)
			if !jsonValuesEqual(t, step.Props, props) {
				t.Errorf("%s step %d (%s): props %v, want %v", vector.Name, i, step.Op, props, step.Props)
			}
			if err := checkClientEvent(event); err != nil {
				t.Errorf("%s step %d: %v", vector.Name, i, err)
			}
		}
	}
}

// Ends raced from several threads (a store callback, a view going away)
// still build exactly one terminal event.
func TestPurchaseAttemptBuildsOneEndUnderConcurrentEnds(t *testing.T) {
	attempt := newPurchaseAttempt("p_5555555555555555", EventStorePlay, "supporter", PlanYearly, true, 39.99, "USD")
	connect.AssertEqual(t, false, attempt.IsOpen())
	if attempt.Start() == nil {
		t.Fatal("no start")
	}
	connect.AssertEqual(t, true, attempt.IsOpen())
	ends := make(chan *ClientEvent, 4*16)
	var wait sync.WaitGroup
	for i := 0; i < 16; i += 1 {
		wait.Add(4)
		go func() { defer wait.Done(); ends <- attempt.Complete("synthetic.play.token-AO-J1Ozexample0001") }()
		go func() { defer wait.Done(); ends <- attempt.Cancel() }()
		go func() { defer wait.Done(); ends <- attempt.Fail("play_6", "") }()
		go func() { defer wait.Done(); ends <- attempt.Abandon() }()
	}
	wait.Wait()
	close(ends)
	built := 0
	for event := range ends {
		if event != nil {
			built += 1
			connect.AssertEqual(t, "p_5555555555555555", clientEventPropsAny(t, event)["purchase_id"])
		}
	}
	connect.AssertEqual(t, 1, built)
	connect.AssertEqual(t, false, attempt.IsOpen())
}

// Compares json values (numbers as float64) without caring for key order.
func jsonValuesEqual(t *testing.T, a map[string]any, b map[string]any) bool {
	t.Helper()
	aJson, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	bJson, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(aJson) == string(bJson)
}
