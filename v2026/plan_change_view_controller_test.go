//go:build !ios_extension

package sdk

// Tests of the change of a monthly card plan to yearly
// (plan_change_view_controller.go) on a fake api and a fake clock: what is paid
// is what was shown, a double tap pays once, and what the screen says about the
// money after every kind of failure.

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
type planChangeFake struct {
	now      time.Time
	previews []SubscriptionPlanChangePreviewCallback
	changes  []SubscriptionPlanChangeCallback
	paid     []*SubscriptionPlanChangeArgs
	details  []SubscriptionDetailsCallback
	waits    []func()
	changed  int
}

func (self *planChangeFake) PlanChangeChanged() {
	self.changed += 1
}

func newPlanChangeFake(t *testing.T) (*PlanChangeViewController, *planChangeFake) {
	fake := &planChangeFake{now: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)}
	vc := newPlanChangeViewController(context.Background(), nil)
	vc.nowFunc = func() time.Time { return fake.now }
	vc.afterFunc = func(d time.Duration, do func()) {
		fake.waits = append(fake.waits, func() {
			fake.now = fake.now.Add(d)
			do()
		})
	}
	vc.previewFunc = func(args *SubscriptionPlanChangePreviewArgs, callback SubscriptionPlanChangePreviewCallback) {
		if args.Plan != PlanChangePlanYearly {
			t.Errorf("preview of %q", args.Plan)
		}
		fake.previews = append(fake.previews, callback)
	}
	vc.changeFunc = func(args *SubscriptionPlanChangeArgs, callback SubscriptionPlanChangeCallback) {
		fake.paid = append(fake.paid, args)
		fake.changes = append(fake.changes, callback)
	}
	vc.detailsFunc = func(callback SubscriptionDetailsCallback) {
		fake.details = append(fake.details, callback)
	}
	vc.AddPlanChangeListener(fake)
	t.Cleanup(vc.Close)
	return vc, fake
}

// The server's preview, from its wire json.
func planChangeTestPreview(t *testing.T, amountMicros int64, prorationTime string) *SubscriptionPlanChangePreviewResult {
	t.Helper()
	result := &SubscriptionPlanChangePreviewResult{}
	if err := json.Unmarshal([]byte(`{
		"amount_due": {"amount_micros": 36670000, "currency": "USD"},
		"price": {"amount_micros": 40000000, "currency": "USD"},
		"credit": {"amount_micros": 3330000, "currency": "USD"},
		"credit_end_time": "2027-01-05T10:00:00Z",
		"end_time": "2027-12-23T00:00:00Z",
		"renew_price": {"amount_micros": 40000000, "currency": "USD"},
		"proration_time": "2026-12-23T00:00:00Z"
	}`), result); err != nil {
		t.Fatal(err)
	}
	result.AmountDue.AmountMicros = amountMicros
	result.ProrationTime = prorationTime
	return result
}

func (self *planChangeFake) preview(t *testing.T, index int, result *SubscriptionPlanChangePreviewResult, err error) {
	t.Helper()
	if len(self.previews) != index+1 {
		t.Fatalf("%d previews, want %d", len(self.previews), index+1)
	}
	self.previews[index].Result(result, err)
}

// A controller whose amounts are shown.
func readyPlanChange(t *testing.T) (*PlanChangeViewController, *planChangeFake) {
	t.Helper()
	vc, fake := newPlanChangeFake(t)
	vc.Open()
	if state := vc.GetState(); state.Phase != PlanChangePhaseLoading {
		t.Fatalf("%+v", state)
	}
	fake.preview(t, 0, planChangeTestPreview(t, 36_670_000, "2026-12-23T00:00:00Z"), nil)
	state := vc.GetState()
	if state.Phase != PlanChangePhaseReady || state.AmountDue.AmountMicros != 36_670_000 || state.Credit.AmountMicros != 3_330_000 ||
		state.RenewPrice.AmountMicros != 40_000_000 || state.EndTimeMillis != time.Date(2027, 12, 23, 0, 0, 0, 0, time.UTC).UnixMilli() ||
		state.MessageKey != "" {
		t.Fatalf("%+v", state)
	}
	return vc, fake
}

func planChangeTestDetails(cadence string) *SubscriptionDetailsResult {
	details := subscriptionStateTestDetails("stripe", time.Date(2027, 12, 23, 0, 0, 0, 0, time.UTC), true)
	details.Subscriptions.Get(0).Cadence = cadence
	return details
}

func planChangeTestRefusal(code string, reason string) *SubscriptionPlanChangeError {
	return &SubscriptionPlanChangeError{Code: code, Reason: reason, Message: "for a log"}
}

// The amount shown is the amount sent, once, however often Pay is tapped.
func TestPlanChangePaysWhatItShowedOnce(t *testing.T) {
	vc, fake := readyPlanChange(t)
	vc.Pay()
	vc.Pay()
	vc.Open()
	if len(fake.paid) != 1 || len(fake.previews) != 1 {
		t.Fatalf("%d payments and %d previews, want one of each", len(fake.paid), len(fake.previews))
	}
	body, err := json.Marshal(fake.paid[0])
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"plan":"yearly","proration_time":"2026-12-23T00:00:00Z","amount_due":{"amount_micros":36670000,"currency":"USD"}}`; string(body) != want {
		t.Fatalf("sent %s, want %s", body, want)
	}
	if state := vc.GetState(); state.Phase != PlanChangePhasePaying {
		t.Fatalf("%+v", state)
	}
	fake.changes[0].Result(&SubscriptionPlanChangeResult{Status: SubscriptionPlanChangeStatusChanged}, nil)
	if state := vc.GetState(); state.Phase != PlanChangePhaseChanged || state.MessageKey != "" {
		t.Fatalf("%+v", state)
	}
	// loading, ready, paying, changed
	if fake.changed != 4 {
		t.Fatalf("notified %d times, want 4", fake.changed)
	}
}

// An amount that no longer holds is replaced on the screen, and is not paid
// until the user pays again.
func TestPlanChangeQuoteExpiredShowsTheNewAmount(t *testing.T) {
	vc, fake := readyPlanChange(t)
	vc.Pay()
	fake.changes[0].Result(&SubscriptionPlanChangeResult{Error: planChangeTestRefusal(PurchaseErrorCodeQuoteExpired, "")}, nil)
	fake.preview(t, 1, planChangeTestPreview(t, 36_800_000, "2026-12-23T01:00:00Z"), nil)
	state := vc.GetState()
	if state.Phase != PlanChangePhaseReady || state.AmountDue.AmountMicros != 36_800_000 || state.MessageKey != "" || len(fake.paid) != 1 {
		t.Fatalf("%+v, %d payments", state, len(fake.paid))
	}
	vc.Pay()
	if len(fake.paid) != 2 || fake.paid[1].AmountDue.AmountMicros != 36_800_000 || fake.paid[1].ProrationTime != "2026-12-23T01:00:00Z" {
		t.Fatalf("%d payments, the last %+v", len(fake.paid), fake.paid[len(fake.paid)-1])
	}
}

// Nothing was charged: the screen says so, and Pay is there again.
func TestPlanChangeNothingCharged(t *testing.T) {
	for name, answer := range map[string]func(callback SubscriptionPlanChangeCallback){
		"declined": func(callback SubscriptionPlanChangeCallback) {
			callback.Result(&SubscriptionPlanChangeResult{Error: planChangeTestRefusal(PurchaseErrorCodeCardDeclined, "")}, nil)
		},
		"the server took no call": func(callback SubscriptionPlanChangeCallback) {
			callback.Result(nil, &connect.HttpStatusError{StatusCode: http.StatusServiceUnavailable})
		},
	} {
		vc, fake := readyPlanChange(t)
		vc.Pay()
		answer(fake.changes[0])
		if state := vc.GetState(); state.MessageKey != PaymentFailedMessageNotCharged {
			t.Fatalf("%s: %+v while the amounts are read", name, state)
		}
		fake.preview(t, 1, planChangeTestPreview(t, 36_670_000, "2026-12-23T00:01:00Z"), nil)
		if state := vc.GetState(); state.Phase != PlanChangePhaseReady || state.MessageKey != PaymentFailedMessageNotCharged || len(fake.details) != 0 {
			t.Fatalf("%s: %+v, %d reads of the details", name, state, len(fake.details))
		}
		vc.Pay()
		if len(fake.paid) != 2 || vc.GetState().MessageKey != "" {
			t.Fatalf("%s: %d payments, %+v", name, len(fake.paid), vc.GetState())
		}
	}
}

// No answer, or one this version doesn't know: the plan is looked up. Once it is
// yearly the screen is done.
func TestPlanChangeUnknownOutcomeThatWentThrough(t *testing.T) {
	for name, answer := range map[string]func(callback SubscriptionPlanChangeCallback){
		"no answer": func(callback SubscriptionPlanChangeCallback) { callback.Result(nil, errors.New("timeout")) },
		"unreadable": func(callback SubscriptionPlanChangeCallback) {
			callback.Result(nil, testingApiAnswerError(`{"count":"synthetic"}`))
		},
		"nothing in it": func(callback SubscriptionPlanChangeCallback) { callback.Result(&SubscriptionPlanChangeResult{}, nil) },
		"another refusal": func(callback SubscriptionPlanChangeCallback) {
			callback.Result(&SubscriptionPlanChangeResult{Error: planChangeTestRefusal("a_new_code", "")}, nil)
		},
		"a page not https": func(callback SubscriptionPlanChangeCallback) {
			callback.Result(&SubscriptionPlanChangeResult{Status: SubscriptionPlanChangeStatusConfirm, ConfirmUrl: "http://bank.example"}, nil)
		},
	} {
		vc, fake := readyPlanChange(t)
		vc.Pay()
		answer(fake.changes[0])
		fake.details[0].Result(planChangeTestDetails(SubscriptionCadenceMonthly), nil)
		if state := vc.GetState(); state.Phase != PlanChangePhasePaying || state.MessageKey != "" {
			t.Fatalf("%s: %+v while it is looked up", name, state)
		}
		fake.waits[0]()
		fake.details[1].Result(planChangeTestDetails(SubscriptionCadenceYearly), nil)
		if state := vc.GetState(); state.Phase != PlanChangePhaseChanged {
			t.Fatalf("%s: %+v", name, state)
		}
		if len(fake.changes) != 1 {
			t.Fatalf("%s: the payment was sent %d times", name, len(fake.changes))
		}
	}
}

// The plan doesn't become yearly in time: the screen says that it couldn't tell,
// and goes on saying so, never that nothing was charged, until the user pays
// again.
func TestPlanChangeUnknownOutcomeStaysUnknown(t *testing.T) {
	vc, fake := readyPlanChange(t)
	vc.Pay()
	fake.changes[0].Result(nil, errors.New("timeout"))
	for i := 0; len(fake.previews) == 1; i += 1 {
		if 20 < i {
			t.Fatal("it never stops looking")
		}
		fake.details[i].Result(nil, errors.New("offline"))
		if i < len(fake.waits) {
			fake.waits[i]()
		}
	}
	if waited := fake.now.Sub(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)); waited != planChangeUnknownPollDuration {
		t.Fatalf("looked for %s", waited)
	}
	fake.preview(t, 1, nil, errors.New("offline"))
	if state := vc.GetState(); state.Phase != PlanChangePhaseLoadFailed || state.MessageKey != PaymentFailedMessageOutcomeUnknown {
		t.Fatalf("%+v", state)
	}
	vc.Open()
	fake.preview(t, 2, nil, errors.New("offline"))
	if state := vc.GetState(); state.MessageKey != PaymentFailedMessageOutcomeUnknown {
		t.Fatalf("after another try: %+v", state)
	}
	vc.Open()
	// it went through after all
	fake.preview(t, 3, &SubscriptionPlanChangePreviewResult{
		Error: planChangeTestRefusal(SubscriptionPlanChangeErrorAlreadySubscribed, SubscriptionPlanChangeReasonAlreadyYearly),
	}, nil)
	if state := vc.GetState(); state.Phase != PlanChangePhaseChanged {
		t.Fatalf("%+v", state)
	}
}

// The server started the payment and doesn't know how it ended: the plan is
// looked at, and never "nothing was charged".
func TestPlanChangePaymentUnknownToTheServer(t *testing.T) {
	vc, fake := readyPlanChange(t)
	vc.Pay()
	fake.changes[0].Result(&SubscriptionPlanChangeResult{
		Error: planChangeTestRefusal(SubscriptionPlanChangeErrorPaymentUnknown, ""),
	}, nil)
	if state := vc.GetState(); state.Phase != PlanChangePhasePaying || state.MessageKey != "" || len(fake.details) != 1 {
		t.Fatalf("%+v, %d looks at the plan", state, len(fake.details))
	}
	fake.now = fake.now.Add(planChangeUnknownPollDuration)
	fake.details[0].Result(planChangeTestDetails(SubscriptionCadenceMonthly), nil)
	fake.preview(t, 1, planChangeTestPreview(t, 36_670_000, "2026-12-23T00:00:30Z"), nil)
	if state := vc.GetState(); state.Phase != PlanChangePhaseReady || state.MessageKey != PaymentFailedMessageOutcomeUnknown {
		t.Fatalf("%+v", state)
	}
}

// The bank's confirmation in the browser: the plan is followed until it is
// yearly.
func TestPlanChangeConfirmInTheBrowser(t *testing.T) {
	vc, fake := readyPlanChange(t)
	vc.Pay()
	fake.changes[0].Result(&SubscriptionPlanChangeResult{Status: SubscriptionPlanChangeStatusConfirm, ConfirmUrl: "https://bank.example/confirm"}, nil)
	if state := vc.GetState(); state.Phase != PlanChangePhaseConfirm || state.ConfirmUrl != "https://bank.example/confirm" ||
		state.AmountDue == nil || state.AmountDue.AmountMicros != 36_670_000 {
		t.Fatalf("%+v", state)
	}
	for i := range 20 {
		fake.details[i].Result(planChangeTestDetails(SubscriptionCadenceMonthly), nil)
		fake.waits[i]()
	}
	if state := vc.GetState(); state.Phase != PlanChangePhaseConfirm || state.ConfirmUrl == "" {
		t.Fatalf("after a minute: %+v", state)
	}
	fake.details[20].Result(planChangeTestDetails(SubscriptionCadenceYearly), nil)
	if state := vc.GetState(); state.Phase != PlanChangePhaseChanged || len(fake.paid) != 1 {
		t.Fatalf("%+v, %d payments", state, len(fake.paid))
	}
}

// The refusals that end the screen, in the preview and in the payment.
func TestPlanChangeRefusals(t *testing.T) {
	for _, c := range []struct {
		code   string
		reason string
		want   string
	}{
		{SubscriptionPlanChangeErrorUnavailable, "no_card_plan", PlanChangePhaseUnavailable},
		{SubscriptionPlanChangeErrorAlreadySubscribed, SubscriptionPlanChangeReasonAlreadyYearly, PlanChangePhaseChanged},
		{SubscriptionPlanChangeErrorAlreadySubscribed, SubscriptionPlanChangeReasonPastDue, PlanChangePhasePastDue},
	} {
		vc, fake := newPlanChangeFake(t)
		vc.Open()
		fake.preview(t, 0, &SubscriptionPlanChangePreviewResult{Error: planChangeTestRefusal(c.code, c.reason)}, nil)
		if state := vc.GetState(); state.Phase != c.want || state.MessageKey != "" {
			t.Errorf("%s %s in the preview: %+v, want %s", c.code, c.reason, state, c.want)
		}
		vc, fake = readyPlanChange(t)
		vc.Pay()
		fake.changes[0].Result(&SubscriptionPlanChangeResult{Error: planChangeTestRefusal(c.code, c.reason)}, nil)
		if state := vc.GetState(); state.Phase != c.want || state.MessageKey != "" {
			t.Errorf("%s %s in the payment: %+v, want %s", c.code, c.reason, state, c.want)
		}
	}
}

// The amounts can't be read: nothing was charged, and Open tries again. An
// answer that comes after Close changes nothing.
func TestPlanChangePreviewFails(t *testing.T) {
	vc, fake := newPlanChangeFake(t)
	vc.Open()
	fake.preview(t, 0, nil, errors.New("offline"))
	if state := vc.GetState(); state.Phase != PlanChangePhaseLoadFailed || state.MessageKey != PaymentFailedMessageNotStarted {
		t.Fatalf("%+v", state)
	}
	vc.Pay()
	if len(fake.paid) != 0 {
		t.Fatal("paid an amount that was never shown")
	}
	vc.Open()
	if state := vc.GetState(); state.Phase != PlanChangePhaseLoading || state.MessageKey != "" {
		t.Fatalf("%+v", state)
	}
	notified := fake.changed
	vc.Close()
	fake.preview(t, 1, planChangeTestPreview(t, 36_670_000, "2026-12-23T00:00:00Z"), nil)
	if state := vc.GetState(); state.Phase != PlanChangePhaseLoading || fake.changed != notified {
		t.Fatalf("after Close: %+v, notified %d", state, fake.changed-notified)
	}
}
