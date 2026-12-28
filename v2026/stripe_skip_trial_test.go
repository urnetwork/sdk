package sdk

import (
	"encoding/json"
	"os"
	"testing"
)

type stripeSkipTrialVector struct {
	Name string `json:"name"`
	// GET /subscription/stripe/prices, null while it is on its way
	Prices    *StripePricesResult `json:"prices"`
	Plan      string              `json:"plan"`
	PayByCard bool                `json:"pay_by_card"`
	Want      string              `json:"want"`
}

// Replays js/test/skip_trial_vectors.json, the vectors the TypeScript twin
// (js/src/utils/skip_trial.ts) replays, so the apps and ur.io offer the year without
// its trial in the same cases.
func TestStripeSkipTrialButtonVectors(t *testing.T) {
	data, err := os.ReadFile("js/test/skip_trial_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	vectors := []*stripeSkipTrialVector{}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	wants := map[string]int{}
	for _, vector := range vectors {
		wants[vector.Want] += 1
		if got := StripeSkipTrialButton(vector.Prices, vector.Plan, vector.PayByCard); got != vector.Want {
			t.Errorf("%s: %q, want %q", vector.Name, got, vector.Want)
		}
	}
	for _, want := range []string{StripeSkipTrialButtonNone, StripeSkipTrialButtonRoom, StripeSkipTrialButtonShown} {
		if wants[want] == 0 {
			t.Errorf("no vector for %q", want)
		}
	}
}

// The purchase says that it skips the trial only when it does: the request of every
// other purchase is what it was before the field, for a server that doesn't know it.
func TestStripeSkipTrialIsSentOnlyWhenAsked(t *testing.T) {
	for _, c := range []struct {
		args any
		want string
	}{
		{&StripePaymentSheetArgs{Plan: PlanYearly}, `{"plan":"yearly"}`},
		{&StripePaymentSheetArgs{Plan: PlanYearly, SkipTrial: true}, `{"plan":"yearly","skip_trial":true}`},
		{&StripeCreateCheckoutSessionArgs{ItemId: "pro_yearly"}, `{"item_id":"pro_yearly"}`},
		{&StripeCreateCheckoutSessionArgs{ItemId: "pro_yearly", SkipTrial: true}, `{"item_id":"pro_yearly","skip_trial":true}`},
	} {
		body, err := json.Marshal(c.args)
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != c.want {
			t.Errorf("sent %s, want %s", body, c.want)
		}
	}
}
