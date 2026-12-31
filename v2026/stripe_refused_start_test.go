package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

type stripeRefusedStartVectors struct {
	Refused []struct {
		Name      string                            `json:"name"`
		Error     *StripeCreateCheckoutSessionError `json:"error"`
		WithTrial bool                              `json:"with_trial"`
		Want      *stripeRefusedStartVector         `json:"want"`
	} `json:"refused"`
	Questions []struct {
		Name       string                    `json:"name"`
		Refused    *stripeRefusedStartVector `json:"refused"`
		PriceUsd   float64                   `json:"price_usd"`
		RenewalUsd float64                   `json:"renewal_usd"`
		Now        *Time                     `json:"now"`
		Want       *struct {
			PriceUsd   float64 `json:"price_usd"`
			RenewalUsd float64 `json:"renewal_usd"`
			FirstYear  bool    `json:"first_year"`
			RetryAt    *Time   `json:"retry_at"`
		} `json:"want"`
	} `json:"questions"`
}

type stripeRefusedStartVector struct {
	Line    string `json:"line"`
	RetryAt *Time  `json:"retry_at"`
	Trial   bool   `json:"trial"`
}

// 0 for no time
func stripeTestUnixMillis(vectorTime *Time) int64 {
	if vectorTime == nil {
		return 0
	}
	return vectorTime.UnixMilli()
}

// Replays js/test/refused_start_vectors.json, the vectors the TypeScript twin
// (js/src/utils/refused_start.ts) replays, so the apps and ur.io say and ask the same
// after a refused trial.
func TestStripeRefusedStartVectors(t *testing.T) {
	data, err := os.ReadFile("js/test/refused_start_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	vectors := &stripeRefusedStartVectors{}
	if err := json.Unmarshal(data, vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Refused) == 0 || len(vectors.Questions) == 0 {
		t.Fatal("no vectors")
	}
	for _, vector := range vectors.Refused {
		got := StripeCheckoutRefusedStart(vector.Error, vector.WithTrial)
		if (got == nil) != (vector.Want == nil) {
			t.Errorf("%s: %+v, want %+v", vector.Name, got, vector.Want)
			continue
		}
		if got != nil && (got.Line != vector.Want.Line || got.Trial != vector.Want.Trial || got.RetryTimeUnixMillis != stripeTestUnixMillis(vector.Want.RetryAt)) {
			t.Errorf("%s: %+v, want %+v", vector.Name, got, vector.Want)
		}
		if vector.Error == nil {
			continue
		}
		// a payment sheet refuses in the same words
		sheet := StripePaymentSheetRefusedStart(&OnboardingError{
			Code:    vector.Error.Code,
			Message: vector.Error.Message,
			Limit:   vector.Error.Limit,
			RetryAt: vector.Error.RetryAt,
		}, vector.WithTrial)
		if (sheet == nil) != (got == nil) || sheet != nil && *sheet != *got {
			t.Errorf("%s: the payment sheet's %+v, Checkout's %+v", vector.Name, sheet, got)
		}
	}
	for _, vector := range vectors.Questions {
		var refused *StripeRefusedStart
		if vector.Refused != nil {
			refused = &StripeRefusedStart{Line: vector.Refused.Line, RetryTimeUnixMillis: stripeTestUnixMillis(vector.Refused.RetryAt), Trial: vector.Refused.Trial}
		}
		got := stripePayNowQuestion(refused, vector.PriceUsd, vector.RenewalUsd, vector.Now.toTime())
		if (got == nil) != (vector.Want == nil) {
			t.Errorf("%s: %+v, want %+v", vector.Name, got, vector.Want)
			continue
		}
		if got != nil && (got.PriceUsd != vector.Want.PriceUsd || got.RenewalUsd != vector.Want.RenewalUsd ||
			got.FirstYear != vector.Want.FirstYear || got.RetryTimeUnixMillis != stripeTestUnixMillis(vector.Want.RetryAt)) {
			t.Errorf("%s: %+v, want %+v", vector.Name, got, vector.Want)
		}
	}
}

// After a free trial that a limit refused, paying without the trial asks first,
// whichever of the two checkout calls refused it and whichever screen started it, until a
// trial start goes through. The question has the server's time.
func TestARefusedTrialIsAskedAboutBeforePayingWithoutIt(t *testing.T) {
	// far enough ahead of any clock that runs this
	const trialRetryAt, everythingRetryAt = "2126-12-30T14:11:00Z", "2126-12-29T18:00:00Z"
	const trialRefused = `{"error": {"code": "too_many_attempts", "message": "Please try again in 15 hours.", "limit": "trial", "retry_at": "` + trialRetryAt + `"}}`
	const trialRefusedLongAgo = `{"error": {"code": "too_many_attempts", "message": "Please try again in 15 hours.", "limit": "trial", "retry_at": "2025-12-30T14:11:00Z"}}`
	const everythingRefused = `{"error": {"code": "rate_limited", "message": "Please try again in 12 minutes.", "limit": "general", "retry_at": "` + everythingRetryAt + `"}}`
	const failed = `{"error": {"code": "start_failed", "message": "Could not start the payment. Please try again."}}`
	const started = `{"session_id": "cs_test", "checkout_url": "https://checkout.stripe.com/c/pay/cs_test"}`

	type testAnswer struct {
		status int
		body   string
	}
	answer := atomic.Value{}
	_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := answer.Load().(testAnswer)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(answer.status)
		fmt.Fprint(w, answer.body)
	}))
	first, second := testingNetworkAdminJwt(connect.NewId().String()), testingNetworkAdminJwt(connect.NewId().String())
	api.SetByJwt(first)

	checkout := func(itemId string, skipTrial bool, answerStatus int, answerBody string) {
		t.Helper()
		answer.Store(testAnswer{status: answerStatus, body: answerBody})
		callback, c := connect.NewBlockingApiCallback[*StripeCreateCheckoutSessionResult](context.Background())
		api.CreateStripeCheckoutSession(&StripeCreateCheckoutSessionArgs{ItemId: itemId, SkipTrial: skipTrial}, callback)
		r := awaitApiResult(t, c, "CreateStripeCheckoutSession never returned")
		if (r.Error == nil) != (answerStatus == http.StatusOK) {
			t.Fatalf("error %v for a %d", r.Error, answerStatus)
		}
	}
	paymentSheet := func(plan string, skipTrial bool, answerBody string) {
		t.Helper()
		answer.Store(testAnswer{status: http.StatusOK, body: answerBody})
		callback, c := connect.NewBlockingApiCallback[*StripePaymentSheetResult](context.Background())
		api.StripePaymentSheet(&StripePaymentSheetArgs{Plan: plan, SkipTrial: skipTrial}, callback)
		if r := awaitApiResult(t, c, "StripePaymentSheet never returned"); r.Error != nil {
			t.Fatal(r.Error)
		}
	}
	// retryAt is RFC 3339, "" for a question without a time
	requireAsks := func(name string, retryAt string) {
		t.Helper()
		question := api.StripePayNowQuestion(30, 40)
		if question == nil {
			t.Fatalf("%s: the year is paid without a question", name)
		}
		got := ""
		if question.RetryTimeUnixMillis != 0 {
			got = time.UnixMilli(question.RetryTimeUnixMillis).UTC().Format(time.RFC3339)
		}
		if question.PriceUsd != 30 || question.RenewalUsd != 40 || !question.FirstYear || got != retryAt {
			t.Fatalf("%s: %+v, want $30 of $40 and the time %q", name, question, retryAt)
		}
	}
	requirePaysAtOnce := func(name string) {
		t.Helper()
		if question := api.StripePayNowQuestion(30, 40); question != nil {
			t.Fatalf("%s: asks %+v", name, question)
		}
	}

	requirePaysAtOnce("nothing was refused")
	checkout(StripeItemProYearly, true, http.StatusOK, everythingRefused)
	checkout(StripeItemProMonthly, false, http.StatusOK, everythingRefused)
	paymentSheet(PlanMonthly, false, everythingRefused)
	requirePaysAtOnce("no trial was refused")
	checkout(StripeItemProYearly, false, http.StatusOK, failed)
	requirePaysAtOnce("a trial start that failed")

	checkout(StripeItemProYearly, false, http.StatusOK, trialRefused)
	requireAsks("a checkout's trial", trialRetryAt)
	// what isn't a trial start, or says nothing of it, changes nothing
	checkout(StripeItemProYearly, true, http.StatusOK, started)
	checkout(StripeItemProMonthly, false, http.StatusOK, started)
	checkout(StripeItemProYearly, false, http.StatusOK, failed)
	requireAsks("other purchases after it", trialRetryAt)

	// the question is this network's
	api.SetByJwt(second)
	requirePaysAtOnce("another network")
	api.SetByJwt(first)
	requireAsks("the first network again", trialRetryAt)

	checkout(StripeItemProYearly, false, http.StatusOK, started)
	requirePaysAtOnce("a trial that started")

	paymentSheet(PlanYearly, false, trialRefused)
	requireAsks("a payment sheet's trial", trialRetryAt)
	paymentSheet(PlanYearly, false, `{"customer_id": "cus_test"}`)
	requirePaysAtOnce("a payment sheet that opened")

	// refused by a limit on every purchase, or before the server looked at it
	paymentSheet(PlanYearly, false, everythingRefused)
	requireAsks("every purchase refused", everythingRetryAt)
	paymentSheet(PlanYearly, false, `{"customer_id": "cus_test"}`)
	checkout(StripeItemProYearly, false, http.StatusTooManyRequests, `{}`)
	requireAsks("too many requests", "")
	// a time that has passed isn't named, and the question stays
	paymentSheet(PlanYearly, false, trialRefusedLongAgo)
	requireAsks("the trial can start again by now", "")
}
