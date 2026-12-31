//go:build !ios_extension

package sdk

// Tests of the question after a free trial that didn't start
// (trial_question_view_controller.go) on a fake api and a fake clock: nothing is
// charged without a yes, a double tap pays once, and what the screen says about
// the money after every kind of failure.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Every call waits until the test answers it. The clock moves when the test
// lets a wait pass.
type trialQuestionFake struct {
	now      time.Time
	sent     []*StripeTrialAnswerArgs
	answers  []StripeTrialAnswerCallback
	balances []SubscriptionBalanceCallback
	reported []*VerifyStripeCheckoutArgs
	reports  []VerifyStripeCheckoutCallback
	waits    []func()
	changed  int
}

func (self *trialQuestionFake) TrialQuestionChanged() {
	self.changed += 1
}

func newTrialQuestionFake(t *testing.T) (*TrialQuestionViewController, *trialQuestionFake) {
	fake := &trialQuestionFake{now: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)}
	vc := newTrialQuestionViewController(context.Background(), nil)
	vc.nowFunc = func() time.Time { return fake.now }
	vc.afterFunc = func(d time.Duration, do func()) {
		fake.waits = append(fake.waits, func() {
			fake.now = fake.now.Add(d)
			do()
		})
	}
	vc.answerFunc = func(args *StripeTrialAnswerArgs, callback StripeTrialAnswerCallback) {
		fake.sent = append(fake.sent, args)
		fake.answers = append(fake.answers, callback)
	}
	vc.balanceFunc = func(callback SubscriptionBalanceCallback) {
		fake.balances = append(fake.balances, callback)
	}
	vc.reportFunc = func(args *VerifyStripeCheckoutArgs, callback VerifyStripeCheckoutCallback) {
		fake.reported = append(fake.reported, args)
		fake.reports = append(fake.reports, callback)
	}
	vc.AddTrialQuestionListener(fake)
	t.Cleanup(vc.Close)
	return vc, fake
}

// The server's report of a trial that didn't start, from its wire json.
func trialQuestionTestReport(t *testing.T, reason string, amountMicros int64) *VerifyStorePurchaseResult {
	t.Helper()
	report := &VerifyStorePurchaseResult{}
	if err := json.Unmarshal([]byte(`{
		"status": "invalid",
		"error": {"code": "trial_used", "message": "for an app without the question"},
		"trial_question": {
			"subscription_id": "sub_synthetic",
			"reason": "card",
			"plan": "yearly",
			"amount_due": {"amount_micros": 40000000, "currency": "USD"},
			"renew_price": {"amount_micros": 40000000, "currency": "USD"},
			"answer_before": "2026-12-24T00:00:00Z"
		}
	}`), report); err != nil {
		t.Fatal(err)
	}
	report.TrialQuestion.Reason = reason
	report.TrialQuestion.AmountDue.AmountMicros = amountMicros
	return report
}

// A controller that asks.
func askingTrialQuestion(t *testing.T) (*TrialQuestionViewController, *trialQuestionFake) {
	t.Helper()
	vc, fake := newTrialQuestionFake(t)
	if !vc.Open(trialQuestionTestReport(t, StripeTrialQuestionReasonCard, 40_000_000)) {
		t.Fatal("the question is not asked")
	}
	return vc, fake
}

func trialQuestionTestError(code string) *StripeTrialAnswerResult {
	return &StripeTrialAnswerResult{Error: &OnboardingError{Code: code, Message: "for a log"}}
}

func trialQuestionTestBalance(store string) *SubscriptionBalanceResult {
	balance := &SubscriptionBalanceResult{}
	if store != "" {
		balance.CurrentSubscription = &Subscription{Store: store}
	}
	return balance
}

// The balance never shows the plan, until the controller reports the purchase
// again.
func (self *trialQuestionFake) runOutBalances(t *testing.T) {
	t.Helper()
	for i := 0; len(self.reports) == 0; i += 1 {
		if 1000 < i {
			t.Fatal("it never stops looking")
		}
		self.balances[i].Result(trialQuestionTestBalance(""), nil)
		if i < len(self.waits) {
			self.waits[i]()
		}
	}
}

func TestTrialQuestionTexts(t *testing.T) {
	for _, c := range []struct {
		reason       string
		amountMicros int64
		title        string
		text         string
		terms        string
	}{
		{StripeTrialQuestionReasonCard, 40_000_000, "trial_used_title", "trial_used_card_body", "plan_terms_yearly_billed_today"},
		{StripeTrialQuestionReasonAccount, 40_000_000, "trial_used_title", "trial_used_account_body", "plan_terms_yearly_billed_today"},
		{StripeTrialQuestionReasonNoCard, 40_000_000, "trial_needs_card_title", "trial_needs_card_body", "plan_terms_yearly_billed_today"},
		// with the welcome offer
		{StripeTrialQuestionReasonCard, 30_000_000, "trial_used_title", "trial_used_card_body", "plan_terms_first_year_billed_today"},
	} {
		vc, fake := newTrialQuestionFake(t)
		if !vc.Open(trialQuestionTestReport(t, c.reason, c.amountMicros)) {
			t.Fatalf("%s: not asked", c.reason)
		}
		state := vc.GetState()
		if state.Phase != TrialQuestionPhaseAsking || state.TitleKey != c.title || state.TextKey != c.text || state.TermsKey != c.terms ||
			state.AmountDue.AmountMicros != c.amountMicros || state.RenewPrice.AmountMicros != 40_000_000 {
			t.Errorf("%s of %d: %+v", c.reason, c.amountMicros, state)
		}
		if len(fake.sent) != 0 || fake.changed != 1 {
			t.Errorf("%s: %d answers sent, notified %d times", c.reason, len(fake.sent), fake.changed)
		}
	}
}

// A report without a question this version can ask is left to the app's refusal
// line, and nothing can be paid.
func TestTrialQuestionNotAsked(t *testing.T) {
	without := trialQuestionTestReport(t, StripeTrialQuestionReasonCard, 40_000_000)
	without.TrialQuestion = nil
	for name, report := range map[string]*VerifyStorePurchaseResult{
		"no report":    nil,
		"no question":  without,
		"a new reason": trialQuestionTestReport(t, "a_new_reason", 40_000_000),
		"no amount":    trialQuestionTestReport(t, StripeTrialQuestionReasonCard, 0),
	} {
		vc, fake := newTrialQuestionFake(t)
		if vc.Open(report) {
			t.Errorf("%s: asked", name)
		}
		vc.Subscribe()
		vc.NotNow()
		if state := vc.GetState(); state.Phase != TrialQuestionPhaseNone || len(fake.sent) != 0 {
			t.Errorf("%s: %+v, %d answers sent", name, state, len(fake.sent))
		}
	}
}

// The amount shown is the amount sent, once, however often the button is tapped.
func TestTrialQuestionPaysWhatItShowedOnce(t *testing.T) {
	vc, fake := askingTrialQuestion(t)
	vc.Subscribe()
	vc.Subscribe()
	vc.NotNow()
	if vc.Open(trialQuestionTestReport(t, StripeTrialQuestionReasonCard, 50_000_000)) {
		t.Fatal("another question while the payment is on its way")
	}
	if len(fake.sent) != 1 {
		t.Fatalf("%d answers sent, want 1", len(fake.sent))
	}
	body, err := json.Marshal(fake.sent[0])
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"subscription_id":"sub_synthetic","subscribe":true,"amount_due":{"amount_micros":40000000,"currency":"USD"}}`; string(body) != want {
		t.Fatalf("sent %s, want %s", body, want)
	}
	if state := vc.GetState(); state.Phase != TrialQuestionPhaseAnswering {
		t.Fatalf("%+v", state)
	}
	fake.answers[0].Result(&StripeTrialAnswerResult{Status: StripeTrialAnswerStatusSubscribed}, nil)
	if state := vc.GetState(); state.Phase != TrialQuestionPhaseSubscribed || state.TextKey != "" {
		t.Fatalf("%+v", state)
	}
	// asking, answering, subscribed
	if fake.changed != 3 {
		t.Fatalf("notified %d times, want 3", fake.changed)
	}
}

// "Not now" charges nothing and doesn't wait: a no that gets lost changes nothing
// on the screen.
func TestTrialQuestionNotNow(t *testing.T) {
	for name, answer := range map[string]func(callback StripeTrialAnswerCallback){
		"closed": func(callback StripeTrialAnswerCallback) {
			callback.Result(&StripeTrialAnswerResult{Status: StripeTrialAnswerStatusClosed}, nil)
		},
		"lost": func(callback StripeTrialAnswerCallback) { callback.Result(nil, errors.New("offline")) },
	} {
		vc, fake := askingTrialQuestion(t)
		vc.NotNow()
		vc.NotNow()
		vc.Subscribe()
		check := func() {
			t.Helper()
			if state := vc.GetState(); state.Phase != TrialQuestionPhaseClosed || state.TextKey != "trial_question_not_now_notice" {
				t.Fatalf("%s: %+v", name, state)
			}
		}
		check()
		if len(fake.sent) != 1 || fake.sent[0].Subscribe || fake.sent[0].AmountDue != nil || fake.sent[0].SubscriptionId != "sub_synthetic" {
			t.Fatalf("%s: %d answers sent, the first %+v", name, len(fake.sent), fake.sent[0])
		}
		answer(fake.answers[0])
		check()
		if fake.changed != 2 {
			t.Fatalf("%s: notified %d times, want 2", name, fake.changed)
		}
	}
}

// The account said yes on another device: the no finds the plan.
func TestTrialQuestionNotNowAfterAYesElsewhere(t *testing.T) {
	vc, fake := askingTrialQuestion(t)
	vc.NotNow()
	fake.answers[0].Result(&StripeTrialAnswerResult{Status: StripeTrialAnswerStatusSubscribed}, nil)
	if state := vc.GetState(); state.Phase != TrialQuestionPhaseSubscribed {
		t.Fatalf("%+v", state)
	}
}

// An amount that no longer holds is replaced on the screen, and is not paid until
// the user answers again.
func TestTrialQuestionQuoteExpiredShowsTheNewAmount(t *testing.T) {
	vc, fake := askingTrialQuestion(t)
	vc.Subscribe()
	fake.answers[0].Result(trialQuestionTestError(PurchaseErrorCodeQuoteExpired), nil)
	if len(fake.reported) != 1 || fake.reported[0].SubscriptionId != "sub_synthetic" || fake.reported[0].SessionId != "" {
		t.Fatalf("%d reports", len(fake.reported))
	}
	fake.reports[0].Result(trialQuestionTestReport(t, StripeTrialQuestionReasonCard, 45_000_000), nil)
	state := vc.GetState()
	if state.Phase != TrialQuestionPhaseAsking || state.AmountDue.AmountMicros != 45_000_000 || state.TextKey != "trial_used_card_body" || len(fake.sent) != 1 {
		t.Fatalf("%+v, %d answers sent", state, len(fake.sent))
	}
	vc.Subscribe()
	if len(fake.sent) != 2 || fake.sent[1].AmountDue.AmountMicros != 45_000_000 {
		t.Fatalf("%d answers sent, the last %+v", len(fake.sent), fake.sent[len(fake.sent)-1])
	}
}

// Nothing was charged: the screen says so, and both buttons are there again.
func TestTrialQuestionNothingCharged(t *testing.T) {
	for name, answer := range map[string]func(callback StripeTrialAnswerCallback){
		"declined": func(callback StripeTrialAnswerCallback) {
			callback.Result(trialQuestionTestError(PurchaseErrorCodeCardDeclined), nil)
		},
		"not started": func(callback StripeTrialAnswerCallback) {
			callback.Result(trialQuestionTestError("start_failed"), nil)
		},
		"the server took no call": func(callback StripeTrialAnswerCallback) {
			callback.Result(nil, &connect.HttpStatusError{StatusCode: http.StatusServiceUnavailable})
		},
	} {
		vc, fake := askingTrialQuestion(t)
		vc.Subscribe()
		answer(fake.answers[0])
		if state := vc.GetState(); state.Phase != TrialQuestionPhaseAsking || state.TextKey != PaymentFailedMessageNotCharged || len(fake.balances) != 0 {
			t.Fatalf("%s: %+v, %d reads of the balance", name, state, len(fake.balances))
		}
		vc.Subscribe()
		if len(fake.sent) != 2 {
			t.Fatalf("%s: %d answers sent", name, len(fake.sent))
		}
	}
}

// The other way to the plan is a new purchase by card, once. A person whose way to pay
// was no card can start the trial with one. After a payment that charged nothing,
// whatever the question was, the purchase is paid at once with something else, without
// the trial: nobody is left without a page to pay on. The server is told that the
// question is over, and nobody waits for it.
func TestTrialQuestionOtherWay(t *testing.T) {
	for _, c := range []struct {
		name string
		// what became of a yes before, nil for none
		answer    func(callback StripeTrialAnswerCallback)
		reasons   []string
		key       string
		skipTrial bool
	}{
		{"no answer yet, a card", nil, []string{StripeTrialQuestionReasonCard, StripeTrialQuestionReasonAccount}, "", false},
		{"no answer yet, no card", nil, []string{StripeTrialQuestionReasonNoCard}, "trial_start_with_card", false},
		{"declined", func(callback StripeTrialAnswerCallback) {
			callback.Result(trialQuestionTestError(PurchaseErrorCodeCardDeclined), nil)
		}, []string{StripeTrialQuestionReasonCard, StripeTrialQuestionReasonAccount, StripeTrialQuestionReasonNoCard}, "crypto_invoice_pay_another_way", true},
		{"not started", func(callback StripeTrialAnswerCallback) {
			callback.Result(trialQuestionTestError("start_failed"), nil)
		}, []string{StripeTrialQuestionReasonNoCard}, "crypto_invoice_pay_another_way", true},
		{"the server took no call", func(callback StripeTrialAnswerCallback) {
			callback.Result(nil, &connect.HttpStatusError{StatusCode: http.StatusServiceUnavailable})
		}, []string{StripeTrialQuestionReasonNoCard}, "crypto_invoice_pay_another_way", true},
	} {
		for _, reason := range c.reasons {
			vc, fake := newTrialQuestionFake(t)
			vc.Open(trialQuestionTestReport(t, reason, 40_000_000))
			if c.answer != nil {
				vc.Subscribe()
				if state := vc.GetState(); state.OtherWayKey != "" {
					t.Fatalf("%s: %+v while the payment is on its way", c.name, state)
				}
				vc.TakeOtherWay()
				c.answer(fake.answers[0])
			}
			sent := len(fake.sent)
			if state := vc.GetState(); state.Phase != TrialQuestionPhaseAsking || state.OtherWayKey != c.key || state.SkipTrial {
				t.Fatalf("%s, %s: %+v, want the button %q", c.name, reason, state, c.key)
			}
			vc.TakeOtherWay()
			if c.key == "" {
				if state := vc.GetState(); state.Phase != TrialQuestionPhaseAsking || len(fake.sent) != sent {
					t.Fatalf("%s, %s: %+v without a button", c.name, reason, state)
				}
				continue
			}
			vc.TakeOtherWay()
			vc.Subscribe()
			vc.NotNow()
			if len(fake.sent) != sent+1 || fake.sent[sent].Subscribe {
				t.Fatalf("%s, %s: %d answers sent, want one no", c.name, reason, len(fake.sent)-sent)
			}
			notified := fake.changed
			for _, answer := range []*StripeTrialAnswerResult{{Status: StripeTrialAnswerStatusClosed}, trialQuestionTestError("start_failed"), nil} {
				fake.answers[sent].Result(answer, nil)
			}
			if state := vc.GetState(); state.Phase != TrialQuestionPhaseCheckout || state.SkipTrial != c.skipTrial || state.TextKey != "" || fake.changed != notified {
				t.Fatalf("%s, %s: %+v, want a checkout that skips the trial: %t", c.name, reason, state, c.skipTrial)
			}
		}
	}
}

// While a yes may have been charged there is no other way to pay: that would pay
// twice. Once the server says that nothing was, there is.
func TestTrialQuestionNoOtherWayWhileAPaymentIsUnknown(t *testing.T) {
	vc, fake := newTrialQuestionFake(t)
	vc.Open(trialQuestionTestReport(t, StripeTrialQuestionReasonNoCard, 40_000_000))
	vc.Subscribe()
	fake.answers[0].Result(nil, errors.New("timeout"))
	fake.runOutBalances(t)
	fake.reports[0].Result(trialQuestionTestReport(t, StripeTrialQuestionReasonNoCard, 40_000_000), nil)
	vc.TakeOtherWay()
	if state := vc.GetState(); state.Phase != TrialQuestionPhaseAsking || state.OtherWayKey != "" || state.TextKey != PaymentFailedMessageOutcomeUnknown || len(fake.sent) != 1 {
		t.Fatalf("%+v, %d answers sent", state, len(fake.sent))
	}
	vc.Subscribe()
	fake.answers[1].Result(trialQuestionTestError(PurchaseErrorCodeCardDeclined), nil)
	if state := vc.GetState(); state.OtherWayKey != "crypto_invoice_pay_another_way" {
		t.Fatalf("declined: %+v", state)
	}
}

// Another plan already bills: nothing to pay here.
func TestTrialQuestionOtherPlan(t *testing.T) {
	vc, fake := askingTrialQuestion(t)
	vc.Subscribe()
	fake.answers[0].Result(trialQuestionTestError(PurchaseErrorCodeAlreadySubscribed), nil)
	if state := vc.GetState(); state.Phase != TrialQuestionPhaseOtherPlan || state.TextKey != "" {
		t.Fatalf("%+v", state)
	}
}

// No answer, or one this version doesn't know: the plan is looked for. Once the
// balance has it the screen is done.
func TestTrialQuestionUnknownOutcomeThatWentThrough(t *testing.T) {
	for name, answer := range map[string]func(callback StripeTrialAnswerCallback){
		"no answer":     func(callback StripeTrialAnswerCallback) { callback.Result(nil, errors.New("timeout")) },
		"nothing in it": func(callback StripeTrialAnswerCallback) { callback.Result(&StripeTrialAnswerResult{}, nil) },
		"unknown to the server": func(callback StripeTrialAnswerCallback) {
			callback.Result(trialQuestionTestError(PurchaseErrorCodePaymentUnknown), nil)
		},
		"a page not https": func(callback StripeTrialAnswerCallback) {
			callback.Result(&StripeTrialAnswerResult{Status: StripeTrialAnswerStatusConfirm, ConfirmUrl: "http://bank.example"}, nil)
		},
	} {
		vc, fake := askingTrialQuestion(t)
		vc.Subscribe()
		answer(fake.answers[0])
		// a paid-ahead plan of another store is not this one
		fake.balances[0].Result(trialQuestionTestBalance("solana"), nil)
		if state := vc.GetState(); state.Phase != TrialQuestionPhaseAnswering {
			t.Fatalf("%s: %+v while it is looked up", name, state)
		}
		fake.waits[0]()
		fake.balances[1].Result(trialQuestionTestBalance("stripe"), nil)
		if state := vc.GetState(); state.Phase != TrialQuestionPhaseSubscribed || len(fake.reported) != 0 {
			t.Fatalf("%s: %+v, %d reports", name, state, len(fake.reported))
		}
	}
}

// The balance doesn't get the plan in time: the purchase is reported once, and
// the server has the last word.
func TestTrialQuestionUnknownOutcomeReportedOnce(t *testing.T) {
	vc, fake := askingTrialQuestion(t)
	vc.Subscribe()
	fake.answers[0].Result(nil, errors.New("timeout"))
	fake.runOutBalances(t)
	if waited := fake.now.Sub(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)); waited != trialQuestionUnknownPollDuration {
		t.Fatalf("looked for %s", waited)
	}
	fake.reports[0].Result(&VerifyStorePurchaseResult{Status: PurchaseReportStatusCredited}, nil)
	if state := vc.GetState(); state.Phase != TrialQuestionPhaseSubscribed || len(fake.reported) != 1 {
		t.Fatalf("%+v, %d reports", state, len(fake.reported))
	}
}

// It stays unknown: the screen says so and never that nothing was charged, neither
// in the question's text nor after a later try that charged nothing, until the
// server knows.
func TestTrialQuestionUnknownOutcomeStaysUnknown(t *testing.T) {
	for name, report := range map[string]func(callback VerifyStripeCheckoutCallback){
		"offline": func(callback VerifyStripeCheckoutCallback) { callback.Result(nil, errors.New("offline")) },
		"pending": func(callback VerifyStripeCheckoutCallback) {
			callback.Result(&VerifyStorePurchaseResult{Status: PurchaseReportStatusPending}, nil)
		},
		"still a question": func(callback VerifyStripeCheckoutCallback) {
			callback.Result(trialQuestionTestReport(t, StripeTrialQuestionReasonCard, 40_000_000), nil)
		},
	} {
		vc, fake := askingTrialQuestion(t)
		check := func(phase string) {
			t.Helper()
			if state := vc.GetState(); state.Phase != phase || state.TextKey != PaymentFailedMessageOutcomeUnknown {
				t.Fatalf("%s: %+v, want %s", name, state, phase)
			}
		}
		vc.Subscribe()
		fake.answers[0].Result(nil, errors.New("timeout"))
		fake.runOutBalances(t)
		report(fake.reports[0])
		check(TrialQuestionPhaseAsking)

		// another yes that charged nothing says nothing about the first
		vc.Subscribe()
		fake.answers[1].Result(trialQuestionTestError("start_failed"), nil)
		check(TrialQuestionPhaseAsking)

		// neither does a no that gets lost
		vc.NotNow()
		if state := vc.GetState(); state.Phase != TrialQuestionPhaseAnswering {
			t.Fatalf("%s: %+v before the server answered the no", name, state)
		}
		fake.answers[2].Result(nil, errors.New("offline"))
		check(TrialQuestionPhaseClosed)
	}
}

// After an unknown outcome the server settles it: with the next yes, or with the
// no.
func TestTrialQuestionUnknownOutcomeSettled(t *testing.T) {
	unknown := func() (*TrialQuestionViewController, *trialQuestionFake) {
		vc, fake := askingTrialQuestion(t)
		vc.Subscribe()
		fake.answers[0].Result(nil, errors.New("timeout"))
		fake.runOutBalances(t)
		fake.reports[0].Result(nil, errors.New("offline"))
		return vc, fake
	}
	vc, fake := unknown()
	vc.Subscribe()
	fake.answers[1].Result(trialQuestionTestError(PurchaseErrorCodeCardDeclined), nil)
	if state := vc.GetState(); state.Phase != TrialQuestionPhaseAsking || state.TextKey != PaymentFailedMessageNotCharged {
		t.Fatalf("declined: %+v", state)
	}

	for name, answer := range map[string]*StripeTrialAnswerResult{
		"closed":   {Status: StripeTrialAnswerStatusClosed},
		"declined": trialQuestionTestError(PurchaseErrorCodeCardDeclined),
	} {
		vc, fake = unknown()
		vc.NotNow()
		fake.answers[1].Result(answer, nil)
		if state := vc.GetState(); state.Phase != TrialQuestionPhaseClosed || state.TextKey != "trial_question_not_now_notice" {
			t.Fatalf("%s: %+v", name, state)
		}
	}
}

// The question ran out while it was shown: the screen closes, and says that
// nothing was charged.
func TestTrialQuestionRunsOut(t *testing.T) {
	vc, fake := askingTrialQuestion(t)
	vc.Subscribe()
	fake.answers[0].Result(trialQuestionTestError(PurchaseErrorCodeQuoteExpired), nil)
	over := trialQuestionTestReport(t, StripeTrialQuestionReasonCard, 40_000_000)
	over.TrialQuestion = nil
	fake.reports[0].Result(over, nil)
	if state := vc.GetState(); state.Phase != TrialQuestionPhaseClosed || state.TextKey != PaymentFailedMessageNotCharged {
		t.Fatalf("%+v", state)
	}
}

// The bank's confirmation in the browser: the balance is followed until it has the
// plan.
func TestTrialQuestionConfirmInTheBrowser(t *testing.T) {
	vc, fake := askingTrialQuestion(t)
	vc.Subscribe()
	fake.answers[0].Result(&StripeTrialAnswerResult{Status: StripeTrialAnswerStatusConfirm, ConfirmUrl: "https://bank.example/confirm"}, nil)
	for i := range 20 {
		fake.balances[i].Result(trialQuestionTestBalance(""), nil)
		fake.waits[i]()
	}
	if state := vc.GetState(); state.Phase != TrialQuestionPhaseConfirm || state.ConfirmUrl != "https://bank.example/confirm" || state.AmountDue.AmountMicros != 40_000_000 {
		t.Fatalf("after a minute: %+v", state)
	}
	fake.balances[20].Result(trialQuestionTestBalance("stripe"), nil)
	if state := vc.GetState(); state.Phase != TrialQuestionPhaseSubscribed || len(fake.sent) != 1 || len(fake.reported) != 0 {
		t.Fatalf("%+v, %d answers sent, %d reports", state, len(fake.sent), len(fake.reported))
	}
}

// "Not now" at the bank's confirmation takes the yes back, and says that nothing
// was charged only once the server did.
func TestTrialQuestionNotNowAtTheConfirmation(t *testing.T) {
	vc, fake := askingTrialQuestion(t)
	vc.Subscribe()
	fake.answers[0].Result(&StripeTrialAnswerResult{Status: StripeTrialAnswerStatusConfirm, ConfirmUrl: "https://bank.example/confirm"}, nil)
	vc.NotNow()
	if state := vc.GetState(); state.Phase != TrialQuestionPhaseAnswering || state.ConfirmUrl != "" {
		t.Fatalf("%+v", state)
	}
	// the read of the balance that was on its way is dropped
	fake.balances[0].Result(trialQuestionTestBalance(""), nil)
	if len(fake.waits) != 0 {
		t.Fatal("still following the payment")
	}
	fake.answers[1].Result(&StripeTrialAnswerResult{Status: StripeTrialAnswerStatusClosed}, nil)
	if state := vc.GetState(); state.Phase != TrialQuestionPhaseClosed || state.TextKey != "trial_question_not_now_notice" {
		t.Fatalf("%+v", state)
	}
}

// An answer that comes after Close changes nothing.
func TestTrialQuestionClose(t *testing.T) {
	vc, fake := askingTrialQuestion(t)
	vc.Subscribe()
	notified := fake.changed
	vc.Close()
	fake.answers[0].Result(&StripeTrialAnswerResult{Status: StripeTrialAnswerStatusSubscribed}, nil)
	if state := vc.GetState(); state.Phase != TrialQuestionPhaseAnswering || fake.changed != notified {
		t.Fatalf("%+v, notified %d", state, fake.changed-notified)
	}
}
