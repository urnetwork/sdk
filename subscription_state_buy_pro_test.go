//go:build !ios_extension

package sdk

// Tests of the button that sells Pro beside the plan
// (subscription_state_buy_pro.go): the vectors the TypeScript twin replays too
// (js/test/buy_pro_offer_vectors.json), the fields on the wire, and what the
// tracker hands out and when it notifies.

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
)

type buyProOfferVector struct {
	Name      string `json:"name"`
	Now       string `json:"now"`
	ShownPlan string `json:"shown_plan"`
	// "apple" and "google" for the builds of an app store, "" for any other
	AppStore           string                     `json:"app_store"`
	CryptoPaySupported bool                       `json:"crypto_pay_supported"`
	Balance            *SubscriptionBalanceResult `json:"balance"`
	Details            *SubscriptionDetailsResult `json:"details"`
	Want               *struct {
		Kind       string `json:"kind"`
		LabelKey   string `json:"label_key"`
		NoteKey    string `json:"note_key"`
		CryptoOnly bool   `json:"crypto_only"`
	} `json:"want"`
}

func TestBuyProOfferVectors(t *testing.T) {
	data, err := os.ReadFile("js/test/buy_pro_offer_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []*buyProOfferVector
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	stores := map[string]int{}
	for _, vector := range vectors {
		stores[vector.AppStore] += 1
		now, err := time.Parse(time.RFC3339, vector.Now)
		if err != nil {
			t.Fatalf("%s: now %v", vector.Name, err)
		}
		var want *BuyProOffer
		if vector.Want != nil {
			offer := BuyProOffer(*vector.Want)
			want = &offer
		}
		got := buyProOfferFor(vector.ShownPlan, vector.Balance, vector.Details, vector.CryptoPaySupported, vector.AppStore, now.UnixMilli())
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", vector.Name, got, want)
		}
		if vector.AppStore != "" && got != nil && (got.NoteKey != "" || got.CryptoOnly) {
			t.Errorf("%s: an app store's build says %q, crypto only %t", vector.Name, got.NoteKey, got.CryptoOnly)
		}
	}
	if stores[""] < 25 || stores["apple"] < 10 || stores["google"] < 10 {
		t.Fatalf("vectors per app store: %v", stores)
	}
}

// Without Pro, or while it isn't known, nothing hides the button: every balance
// and details of the vectors, in every build.
func TestBuyProOfferIsNeverHiddenWithoutPro(t *testing.T) {
	data, err := os.ReadFile("js/test/buy_pro_offer_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []*buyProOfferVector
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC).UnixMilli()
	for _, vector := range vectors {
		for _, shownPlan := range []string{ShownPlanFree, ShownPlanUnknown, ""} {
			for _, appStore := range []string{"", "apple", "google"} {
				offer := buyProOfferFor(shownPlan, vector.Balance, vector.Details, appStore == "", appStore, now)
				if offer == nil || offer.Kind != BuyProKindGetPro || offer.LabelKey != BuyProLabelGetPro {
					t.Errorf("%s, %q plan in the %q build: %+v", vector.Name, shownPlan, appStore, offer)
				}
			}
		}
	}
}

// The tracker's button follows the balance and the details, and it notifies
// when the button changes and nothing else does.
func TestTrackerBuyProOffer(t *testing.T) {
	tracker, fake, listener := otherPlanTestTracker(nil)
	defer tracker.Close()
	if offer := tracker.GetBuyProOffer(ShownPlanUnknown); offer == nil || offer.Kind != BuyProKindGetPro {
		t.Fatalf("before the first balance: %+v", offer)
	}

	end := time.Date(2027, 1, 5, 10, 0, 0, 0, time.UTC)
	paidUntil := func(paidTimeEnd string) *SubscriptionBalanceResult {
		balance := subscriptionStateTestBalance("stripe", false)
		balance.StoreOverlapAdded = true
		balance.PaidTimeEnd = paidTimeEnd
		return balance
	}
	tracker.UpdateBalance(paidUntil(""))
	monthly := subscriptionStateTestDetails("stripe", end, true)
	detail := monthly.Subscriptions.Get(0)
	detail.Trial = nil
	detail.Cadence = SubscriptionCadenceMonthly
	notified := listener.get()
	fake.answer(0, monthly, nil)
	if offer := tracker.GetBuyProOffer(ShownPlanPro); offer == nil || offer.Kind != BuyProKindChangeToYearly {
		t.Fatalf("a monthly card plan: %+v", offer)
	}
	if listener.get() != notified+1 {
		t.Fatalf("notified %d times by the details, want once", listener.get()-notified)
	}

	detail.CancelAtPeriodEnd = true
	tracker.UpdateBalance(paidUntil(""))
	if offer := tracker.GetBuyProOffer(ShownPlanPro); offer == nil || offer.LabelKey != BuyProLabelRenew || offer.NoteKey != "" {
		t.Fatalf("a plan the user turned off, nothing pushes a new year back: %+v", offer)
	}
	notified = listener.get()
	tracker.UpdateBalance(paidUntil("2027-01-05T10:00:00Z"))
	if offer := tracker.GetBuyProOffer(ShownPlanPro); offer == nil || offer.NoteKey != BuyProNoteNewYear {
		t.Fatalf("the paid time pushes a new year back: %+v", offer)
	}
	if listener.get() != notified+1 {
		t.Fatalf("notified %d times by the line, want once", listener.get()-notified)
	}
}

// The line under the button that buys a plan, by the vectors the TypeScript
// twin replays too (js/test/buy_pro_plan_note_vectors.json).
func TestBuyProPlanNoteVectors(t *testing.T) {
	data, err := os.ReadFile("js/test/buy_pro_plan_note_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []*struct {
		Name     string                     `json:"name"`
		Now      string                     `json:"now"`
		AppStore string                     `json:"app_store"`
		Balance  *SubscriptionBalanceResult `json:"balance"`
		Yearly   bool                       `json:"yearly"`
		Card     bool                       `json:"card"`
		Want     string                     `json:"want"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) < 9 {
		t.Fatalf("%d vectors", len(vectors))
	}
	for _, vector := range vectors {
		now, err := time.Parse(time.RFC3339, vector.Now)
		if err != nil {
			t.Fatalf("%s: now %v", vector.Name, err)
		}
		if got := buyProPlanNoteFor(vector.Balance, vector.Yearly, vector.Card, vector.AppStore, now.UnixMilli()); got != vector.Want {
			t.Errorf("%s: %q, want %q", vector.Name, got, vector.Want)
		}
	}
}

// A Team is offered no Pro in any build, whatever plan is shown, and the app is
// told when the balance says so: a store's sheet takes the money before the
// server hears of it. A personal network is offered what it was.
func TestNoProForATeam(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	var balance *SubscriptionBalanceResult
	if err := json.Unmarshal([]byte(`{"team":true,"store_overlap_added":true}`), &balance); err != nil {
		t.Fatal(err)
	}
	personal := &SubscriptionBalanceResult{StoreOverlapAdded: true}
	for _, shownPlan := range []string{ShownPlanFree, ShownPlanUnknown, ShownPlanPro} {
		for _, appStore := range []string{"", "apple", "google"} {
			if offer := buyProOfferFor(shownPlan, balance, nil, appStore == "", appStore, now.UnixMilli()); offer != nil {
				t.Errorf("%q plan in the %q build offers a Team %+v", shownPlan, appStore, offer)
			}
			if offer := buyProOfferFor(shownPlan, personal, nil, appStore == "", appStore, now.UnixMilli()); offer == nil {
				t.Errorf("%q plan in the %q build offers a personal network nothing", shownPlan, appStore)
			}
		}
	}

	tracker, _, listener := otherPlanTestTracker(nil)
	defer tracker.Close()
	says := func(name string, want bool) {
		t.Helper()
		if got := tracker.CanBuyPro(); got != want {
			t.Fatalf("%s: Pro can be bought %t, want %t", name, got, want)
		}
		if offer := tracker.GetBuyProOffer(ShownPlanFree); (offer != nil) != want {
			t.Fatalf("%s: the button is %+v", name, offer)
		}
	}
	says("before the first balance", true)
	tracker.signedInToTeam = func() bool { return true }
	says("before the first balance, a Team's credential", false)
	tracker.UpdateBalance(personal)
	says("a balance that names no Team", true)
	notified := listener.get()
	tracker.UpdateBalance(balance)
	says("a Team's balance", false)
	if listener.get() != notified+1 {
		t.Fatalf("notified %d times by the Team, want once", listener.get()-notified)
	}
}

func TestCredentialNamesTeam(t *testing.T) {
	sign := func(claims gojwt.MapClaims) string {
		token, err := gojwt.NewWithClaims(gojwt.SigningMethodHS256, claims).SignedString([]byte("synthetic"))
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	networkId := "0191e0b0-0000-7000-8000-000000000001"
	for _, entry := range []struct {
		name  string
		byJwt string
		want  bool
	}{
		{"none", "", false},
		{"an API key", apiKeyPrefix + "synthetic", false},
		{"a personal network's", sign(gojwt.MapClaims{"network_id": networkId}), false},
		{"a Team member's", sign(gojwt.MapClaims{"network_id": networkId, "member_id": networkId}), true},
	} {
		if got := credentialNamesTeam(entry.byJwt); got != entry.want {
			t.Errorf("%s credential names a Team: %t, want %t", entry.name, got, entry.want)
		}
	}
}
