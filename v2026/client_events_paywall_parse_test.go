package sdk

import (
	"strings"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The web sends its events as json through ParseClientEventsJson (the wasm
// account host's clientEventsSend), which refuses the whole batch on an unknown
// name or prop key. The paywall impression and the purchase attempt's id and
// store reference must pass it, or every batch that carries one is lost with
// the events beside it.
func TestParseClientEventsJsonAcceptsThePaywallAndPurchaseAttemptProps(t *testing.T) {
	eventsJson := `[
		{"name": "paywall.shown", "props": {"entry_point": "feature_gate", "feature": "client_limit", "offer": false}},
		{"name": "paywall.shown", "props": {"entry_point": "onboarding_plan", "offer": true}},
		{"name": "purchase.started", "props": {"store": "stripe", "plan": "yearly", "purchase_id": "p_0123456789abcdef"}},
		{"name": "purchase.completed", "props": {"store": "stripe", "plan": "yearly", "purchase_id": "p_0123456789abcdef", "store_ref": "cs_test_a1B2c3D4"}},
		{"name": "purchase.cancelled", "props": {"store": "stripe", "plan": "monthly", "purchase_id": "p_fedcba9876543210"}},
		{"name": "purchase.failed", "props": {"store": "stripe", "purchase_id": "p_00000000000000ff", "store_ref": "sub_1A2b3C4d", "error_class": "incorrect_cvc"}}
	]`
	events, err := ParseClientEventsJson(eventsJson)
	if err != nil {
		t.Fatalf("the batch was refused: %v", err)
	}
	connect.AssertEqual(t, 6, events.Len())
	connect.AssertEqual(t, "paywall.shown", events.Get(0).Name)
	connect.AssertEqual(t, `{"entry_point":"feature_gate","feature":"client_limit","offer":false}`, events.Get(0).PropsJson())

	names := ClientEventNames()
	found := false
	for i := 0; i < names.Len(); i += 1 {
		if names.Get(i) == "paywall.shown" {
			found = true
		}
	}
	connect.AssertEqual(t, true, found)

	// the keys stay closed: a store reference belongs to a terminal event only
	_, err = ParseClientEventsJson(`[{"name": "purchase.started", "props": {"store": "stripe", "store_ref": "sub_1A2b3C4d"}}]`)
	if err == nil || !strings.Contains(err.Error(), "unknown prop") {
		t.Errorf("a store reference on purchase.started was not refused: %v", err)
	}
	_, err = ParseClientEventsJson(`[{"name": "paywall.shown", "props": {"entry_point": "get_pro", "surface": "account"}}]`)
	if err == nil || !strings.Contains(err.Error(), "unknown prop") {
		t.Errorf("an unknown paywall prop was not refused: %v", err)
	}
}
