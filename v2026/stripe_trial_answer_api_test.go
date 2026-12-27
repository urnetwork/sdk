package sdk

import (
	"encoding/json"
	"testing"
)

// The line for a screen that can't ask the question. Without a reason it knows the
// screen has the server's message.
func TestStripeTrialRefusalKey(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
		want string
	}{
		{"the card", `{"status":"invalid","error":{"code":"trial_used"},"trial_question":{"reason":"card"}}`, "checkout_error_trial_used_card"},
		{"the account", `{"status":"invalid","error":{"code":"trial_used"},"trial_question":{"reason":"account"}}`, "checkout_error_trial_used_account"},
		{"no card", `{"status":"invalid","error":{"code":"trial_needs_card"},"trial_question":{"reason":"no_card"}}`, ""},
		{"the question is over", `{"status":"invalid","error":{"code":"trial_used"}}`, ""},
		{"another refusal", `{"status":"invalid","error":{"code":"card_declined"}}`, ""},
		{"credited", `{"status":"credited"}`, ""},
	} {
		report := &VerifyStorePurchaseResult{}
		if err := json.Unmarshal([]byte(c.body), report); err != nil {
			t.Fatal(err)
		}
		if got := StripeTrialRefusalKey(report); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if got := StripeTrialRefusalKey(nil); got != "" {
		t.Errorf("no report: %q", got)
	}
}

// The plan screen's line about the trial: the rule beside a trial, that it was used,
// or nothing.
func TestStripeTrialNoteKey(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
		want string
	}{
		{"a trial", `{"yearly_trial_days":14}`, "trial_rule_note"},
		{"the account had its trial", `{"yearly_trial_days":0,"yearly_trial_used":true}`, "trial_used_account_note"},
		{"no trial", `{"yearly_trial_days":0}`, ""},
		{"refused", `{"yearly_trial_used":true,"error":{"message":"Prices are not configured."}}`, ""},
	} {
		prices := &StripePricesResult{}
		if err := json.Unmarshal([]byte(c.body), prices); err != nil {
			t.Fatal(err)
		}
		if got := StripeTrialNoteKey(prices); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if got := StripeTrialNoteKey(nil); got != "" {
		t.Errorf("prices not read yet: %q", got)
	}
}
