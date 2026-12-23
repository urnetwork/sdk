package sdk

// Tests of the subscription state (subscription_state.go): the vectors the
// TypeScript twin replays too (js/test/subscription_state_vectors.json), the
// Pro-ending notice (subscription_state_pro_ending.go) and the other-plan
// notice (subscription_state_other_plan.go) among them, the details' wire
// shape, and the trial reminder's plan.

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

type subscriptionStateVector struct {
	Name               string          `json:"name"`
	Now                string          `json:"now"`
	CryptoPaySupported bool            `json:"crypto_pay_supported"`
	Balance            json.RawMessage `json:"balance"`
	Details            json.RawMessage `json:"details"`
	// the crypto term's own notice is on the screen (ProEndingBannerShows)
	CryptoTermNoticeOnScreen bool `json:"crypto_term_notice_on_screen"`
	// the Id of the other-plan notice closed last (OtherPlanNoticeShows)
	ClosedOtherPlanId string `json:"closed_other_plan_id"`
	Want              struct {
		PaymentFailed *struct {
			Store            string `json:"store"`
			FailTimeMillis   int64  `json:"fail_time_millis"`
			FirstCharge      bool   `json:"first_charge"`
			MessageKey       string `json:"message_key"`
			RetryUrl         string `json:"retry_url"`
			UpdatePaymentUrl string `json:"update_payment_url"`
			CryptoOffered    bool   `json:"crypto_offered"`
		} `json:"payment_failed"`
		Trial *struct {
			Store             string `json:"store"`
			Cadence           string `json:"cadence"`
			EndTimeMillis     int64  `json:"end_time_millis"`
			Renews            bool   `json:"renews"`
			HasPrice          bool   `json:"has_price"`
			PriceAmountMicros int64  `json:"price_amount_micros"`
			PriceCurrency     string `json:"price_currency"`
			MessageKey        string `json:"message_key"`
		} `json:"trial"`
		TrialKnown bool `json:"trial_known"`
		ProEnding  *struct {
			Store               string `json:"store"`
			EndTimeMillis       int64  `json:"end_time_millis"`
			NoticeTimeMillis    int64  `json:"notice_time_millis"`
			Crypto              bool   `json:"crypto"`
			NotificationAllowed bool   `json:"notification_allowed"`
		} `json:"pro_ending"`
		// at now: ProEndingBannerShows and ProEndingNotificationDue
		ProEndingBannerShows     bool `json:"pro_ending_banner_shows"`
		ProEndingNotificationDue bool `json:"pro_ending_notification_due"`
		OtherPlan                *struct {
			Id           string `json:"id"`
			Store        string `json:"store"`
			RenewalOff   bool   `json:"renewal_off"`
			MessageKey   string `json:"message_key"`
			CancelUrl    string `json:"cancel_url"`
			CancelOnUrIo bool   `json:"cancel_on_ur_io"`
		} `json:"other_plan"`
		// OtherPlanNoticeShows
		OtherPlanShows bool `json:"other_plan_shows"`
		// GuestSignIn*, left out for ""
		GuestSignIn string `json:"guest_sign_in"`
	} `json:"want"`
}

func readSubscriptionStateVectors(t *testing.T) []*subscriptionStateVector {
	t.Helper()
	data, err := os.ReadFile("js/test/subscription_state_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []*subscriptionStateVector
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) < 10 {
		t.Fatalf("%d vectors", len(vectors))
	}
	return vectors
}

// Every vector, decoded from the server's wire json as the sdk decodes it.
func TestSubscriptionStateVectors(t *testing.T) {
	for _, vector := range readSubscriptionStateVectors(t) {
		now, err := time.Parse(time.RFC3339, vector.Now)
		if err != nil {
			t.Fatalf("%s: now %v", vector.Name, err)
		}
		var balance *SubscriptionBalanceResult
		if string(vector.Balance) != "null" {
			balance = &SubscriptionBalanceResult{}
			if err := json.Unmarshal(vector.Balance, balance); err != nil {
				t.Fatalf("%s: balance %v", vector.Name, err)
			}
		}
		var details *SubscriptionDetailsResult
		if string(vector.Details) != "null" {
			details = &SubscriptionDetailsResult{}
			if err := json.Unmarshal(vector.Details, details); err != nil {
				t.Fatalf("%s: details %v", vector.Name, err)
			}
		}
		// as in a build sold in no app store, on any platform this test runs on
		// (TestOtherPlanNoticeInAppStoreBuilds has the others)
		state := subscriptionStateFor(balance, details, vector.CryptoPaySupported, "", vector.ClosedOtherPlanId, now.UnixMilli())

		want := vector.Want
		if state.TrialKnown != want.TrialKnown {
			t.Errorf("%s: trial known %t, want %t", vector.Name, state.TrialKnown, want.TrialKnown)
		}
		switch {
		case want.PaymentFailed == nil && state.PaymentFailed != nil:
			t.Errorf("%s: payment failed %+v, want none", vector.Name, state.PaymentFailed)
		case want.PaymentFailed != nil && state.PaymentFailed == nil:
			t.Errorf("%s: no payment failed notice, want %+v", vector.Name, want.PaymentFailed)
		case want.PaymentFailed != nil:
			got := state.PaymentFailed
			if got.Store != want.PaymentFailed.Store || got.FailTimeMillis != want.PaymentFailed.FailTimeMillis ||
				got.FirstCharge != want.PaymentFailed.FirstCharge || got.MessageKey != want.PaymentFailed.MessageKey ||
				got.RetryUrl != want.PaymentFailed.RetryUrl || got.UpdatePaymentUrl != want.PaymentFailed.UpdatePaymentUrl ||
				got.CryptoOffered != want.PaymentFailed.CryptoOffered {
				t.Errorf("%s: payment failed %+v, want %+v", vector.Name, got, want.PaymentFailed)
			}
		}
		switch {
		case want.Trial == nil && state.Trial != nil:
			t.Errorf("%s: trial %+v, want none", vector.Name, state.Trial)
		case want.Trial != nil && state.Trial == nil:
			t.Errorf("%s: no trial, want %+v", vector.Name, want.Trial)
		case want.Trial != nil:
			got := state.Trial
			if got.Store != want.Trial.Store || got.Cadence != want.Trial.Cadence || got.EndTimeMillis != want.Trial.EndTimeMillis ||
				got.Renews != want.Trial.Renews || got.HasPrice != want.Trial.HasPrice ||
				got.PriceAmountMicros != want.Trial.PriceAmountMicros || got.PriceCurrency != want.Trial.PriceCurrency ||
				got.MessageKey != want.Trial.MessageKey {
				t.Errorf("%s: trial %+v, want %+v", vector.Name, got, want.Trial)
			}
		}
		switch {
		case want.ProEnding == nil && state.ProEnding != nil:
			t.Errorf("%s: pro ending %+v, want none", vector.Name, state.ProEnding)
		case want.ProEnding != nil && state.ProEnding == nil:
			t.Errorf("%s: no pro ending, want %+v", vector.Name, want.ProEnding)
		case want.ProEnding != nil:
			got := state.ProEnding
			if got.Store != want.ProEnding.Store || got.EndTimeMillis != want.ProEnding.EndTimeMillis ||
				got.NoticeTimeMillis != want.ProEnding.NoticeTimeMillis || got.Crypto != want.ProEnding.Crypto ||
				got.NotificationAllowed != want.ProEnding.NotificationAllowed {
				t.Errorf("%s: pro ending %+v, want %+v", vector.Name, got, want.ProEnding)
			}
		}
		if got := ProEndingBannerShows(state.ProEnding, vector.CryptoTermNoticeOnScreen, now.UnixMilli()); got != want.ProEndingBannerShows {
			t.Errorf("%s: pro ending banner shows %t, want %t", vector.Name, got, want.ProEndingBannerShows)
		}
		if got := ProEndingNotificationDue(state.ProEnding, now.UnixMilli()); got != want.ProEndingNotificationDue {
			t.Errorf("%s: pro ending notification due %t, want %t", vector.Name, got, want.ProEndingNotificationDue)
		}
		switch {
		case want.OtherPlan == nil && state.OtherPlan != nil:
			t.Errorf("%s: other plan %+v, want none", vector.Name, state.OtherPlan)
		case want.OtherPlan != nil && state.OtherPlan == nil:
			t.Errorf("%s: no other plan, want %+v", vector.Name, want.OtherPlan)
		case want.OtherPlan != nil:
			if got := *state.OtherPlan; got != OtherPlanNotice(*want.OtherPlan) {
				t.Errorf("%s: other plan %+v, want %+v", vector.Name, got, *want.OtherPlan)
			}
		}
		if got := OtherPlanNoticeShows(state.OtherPlan, vector.ClosedOtherPlanId); got != want.OtherPlanShows {
			t.Errorf("%s: other plan shows %t, want %t", vector.Name, got, want.OtherPlanShows)
		}
		if state.GuestSignIn != want.GuestSignIn {
			t.Errorf("%s: guest sign-in %q, want %q", vector.Name, state.GuestSignIn, want.GuestSignIn)
		}
	}
}

// The server's nullable auto_renew reads as AutoRenewKnown, and a detail this
// sdk encodes (the c abi's json) reads back the same.
func TestSubscriptionDetailAutoRenewWire(t *testing.T) {
	cases := []struct {
		wire      string
		wantRenew bool
		wantKnown bool
	}{
		{`{"store":"stripe","auto_renew":true}`, true, true},
		{`{"store":"stripe","auto_renew":false}`, false, true},
		{`{"store":"stripe","auto_renew":null}`, false, false},
		{`{"store":"stripe"}`, false, false},
	}
	for _, c := range cases {
		var detail SubscriptionDetail
		if err := json.Unmarshal([]byte(c.wire), &detail); err != nil {
			t.Fatal(err)
		}
		if detail.AutoRenew != c.wantRenew || detail.AutoRenewKnown != c.wantKnown {
			t.Errorf("%s: renew %t known %t", c.wire, detail.AutoRenew, detail.AutoRenewKnown)
		}
		encoded, err := json.Marshal(&detail)
		if err != nil {
			t.Fatal(err)
		}
		var back SubscriptionDetail
		if err := json.Unmarshal(encoded, &back); err != nil {
			t.Fatal(err)
		}
		if back.AutoRenew != c.wantRenew || back.AutoRenewKnown != c.wantKnown {
			t.Errorf("%s round trip %s: renew %t known %t", c.wire, encoded, back.AutoRenew, back.AutoRenewKnown)
		}
	}
}

// A month bought beside other paid time says so (paid_ahead), also after this
// sdk encodes the detail for the c abi. An older server sends no field.
func TestSubscriptionDetailPaidAheadWire(t *testing.T) {
	for wire, want := range map[string]bool{
		`{"store":"stripe","cadence":"monthly","paid_ahead":true}`: true,
		`{"store":"stripe","cadence":"monthly"}`:                   false,
	} {
		var detail SubscriptionDetail
		if err := json.Unmarshal([]byte(wire), &detail); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(&detail)
		if err != nil {
			t.Fatal(err)
		}
		var back SubscriptionDetail
		if err := json.Unmarshal(encoded, &back); err != nil {
			t.Fatal(err)
		}
		if detail.PaidAhead != want || back.PaidAhead != want {
			t.Errorf("%s: paid ahead %t, after a round trip %t, want %t", wire, detail.PaidAhead, back.PaidAhead, want)
		}
	}
}

// A trial that renews, ending at end, with or without a known price.
func subscriptionStateTestTrial(end time.Time, renews bool, cadence string, amountMicros int64) *SubscriptionState {
	trial := &TrialStatus{Store: "stripe", Cadence: cadence, EndTimeMillis: end.UnixMilli(), Renews: renews}
	if 0 < amountMicros {
		trial.HasPrice = true
		trial.PriceAmountMicros = amountMicros
		trial.PriceCurrency = "USD"
	}
	return &SubscriptionState{Trial: trial, TrialKnown: true}
}

// When the reminder shows, with which words, and that it is scheduled once,
// moved when the trial changes, and canceled when the trial ends without a
// charge or the switch is off.
func TestTrialReminderPlan(t *testing.T) {
	settings := defaultTrialReminderSettings()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	end := now.Add(14 * 24 * time.Hour)
	state := subscriptionStateTestTrial(end, true, "yearly", 39_990_000)

	// learned at trial start: two days before the end
	plan := trialReminderPlanFor(state, true, "", now, settings)
	if plan.Action != TrialReminderActionSchedule || plan.CancelId != "" || plan.Reminder == nil {
		t.Fatalf("first plan: %+v", plan)
	}
	reminder := plan.Reminder
	if reminder.FireTimeMillis != end.Add(-48*time.Hour).UnixMilli() || reminder.TitleKey != TrialReminderTitle || reminder.BodyKey != TrialReminderBodyYearly {
		t.Fatalf("reminder: %+v", reminder)
	}
	if len(reminder.Id) == 0 || 64 < len(reminder.Id) {
		t.Fatalf("id %q", reminder.Id)
	}
	// scheduled: nothing more, even after it showed
	if plan := trialReminderPlanFor(state, true, reminder.Id, now, settings); plan.Action != TrialReminderActionNone {
		t.Fatalf("scheduled again: %+v", plan)
	}
	if plan := trialReminderPlanFor(state, true, reminder.Id, end.Add(-time.Hour), settings); plan.Action != TrialReminderActionNone {
		t.Fatalf("a reminder that showed is shown again: %+v", plan)
	}

	// the price moves (a tier change): the old one goes, the new one names the
	// new price
	moved := subscriptionStateTestTrial(end, true, "yearly", 4_000_000)
	plan = trialReminderPlanFor(moved, true, reminder.Id, now, settings)
	if plan.Action != TrialReminderActionSchedule || plan.CancelId != reminder.Id || plan.Reminder.Id == reminder.Id || plan.Reminder.Trial.PriceAmountMicros != 4_000_000 {
		t.Fatalf("a moved price: %+v", plan)
	}

	// converted, cancelled or refunded: no trial that renews, so it is canceled
	for name, ended := range map[string]*SubscriptionState{
		"no trial":       {TrialKnown: true},
		"won't renew":    subscriptionStateTestTrial(end, false, "yearly", 39_990_000),
		"payment failed": {PaymentFailed: &PaymentFailedNotice{Store: "stripe"}, TrialKnown: true},
	} {
		plan := trialReminderPlanFor(ended, true, reminder.Id, now, settings)
		if plan.Action != TrialReminderActionCancel || plan.CancelId != reminder.Id || plan.Reminder != nil {
			t.Errorf("%s: %+v, want the cancel", name, plan)
		}
		if plan := trialReminderPlanFor(ended, true, "", now, settings); plan.Action != TrialReminderActionNone {
			t.Errorf("%s with none scheduled: %+v", name, plan)
		}
	}

	// the root cause of a reminder shown twice: at launch the balance shows
	// the plan before the details are read, so no trial is known yet. That is
	// no reason to cancel: a reminder that showed, canceled and scheduled
	// again within the trial's last two days, would show again. Not known
	// leaves it as it is.
	for name, unknown := range map[string]*SubscriptionState{
		"details not read": {TrialKnown: false},
		"no state":         nil,
	} {
		if plan := trialReminderPlanFor(unknown, true, reminder.Id, end.Add(-24*time.Hour), settings); plan.Action != TrialReminderActionNone {
			t.Errorf("%s: %+v, want the reminder left as it is", name, plan)
		}
	}
	// read since: the same trial, the same id, nothing more
	if plan := trialReminderPlanFor(state, true, reminder.Id, end.Add(-24*time.Hour), settings); plan.Action != TrialReminderActionNone {
		t.Fatalf("after the read: %+v", plan)
	}

	// the switch off cancels, known or not; back on schedules again
	if plan := trialReminderPlanFor(&SubscriptionState{}, false, reminder.Id, now, settings); plan.Action != TrialReminderActionCancel {
		t.Fatalf("switch off, not known: %+v", plan)
	}
	if plan := trialReminderPlanFor(state, false, reminder.Id, now, settings); plan.Action != TrialReminderActionCancel {
		t.Fatalf("switch off: %+v", plan)
	}
	if plan := trialReminderPlanFor(state, false, "", now, settings); plan.Action != TrialReminderActionNone {
		t.Fatalf("switch off, none scheduled: %+v", plan)
	}

	// learned inside the two days, with a day left: soon; with an hour left:
	// none
	late := end.Add(-24 * time.Hour)
	plan = trialReminderPlanFor(state, true, "", late, settings)
	if plan.Action != TrialReminderActionSchedule || plan.Reminder.FireTimeMillis != late.Add(time.Minute).UnixMilli() {
		t.Fatalf("caught up: %+v", plan)
	}
	if plan := trialReminderPlanFor(state, true, "", end.Add(-time.Hour), settings); plan.Action != TrialReminderActionNone {
		t.Fatalf("too late: %+v", plan)
	}

	// the words without a price, and per month
	if plan := trialReminderPlanFor(subscriptionStateTestTrial(end, true, "yearly", 0), true, "", now, settings); plan.Reminder.BodyKey != TrialReminderBody {
		t.Fatalf("no price: %+v", plan.Reminder)
	}
	if plan := trialReminderPlanFor(subscriptionStateTestTrial(end, true, "monthly", 4_990_000), true, "", now, settings); plan.Reminder.BodyKey != TrialReminderBodyMonthly {
		t.Fatalf("monthly: %+v", plan.Reminder)
	}

	// the exported form uses the defaults
	if plan := TrialReminderPlanFor(state, true, "", now.UnixMilli()); plan.Action != TrialReminderActionSchedule || plan.Reminder.Id != reminder.Id {
		t.Fatalf("exported: %+v", plan)
	}
}
