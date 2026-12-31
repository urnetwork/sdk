package sdk

// The pay page url and the card form's disclosure (pay_sheet.go): the page
// shows the first charge and its date only from what the url carries, so the
// url must carry exactly what the payment sheet result says, and nothing it
// does not.

import (
	"net/url"
	"testing"
	"time"
)

const (
	paySheetTestSetupSecret   = "seti_test_fixture_secret_a1b2"
	paySheetTestPaymentSecret = "pi_test_fixture_secret_c3d4"
	paySheetTestKey           = "pk_test_fixture"
)

// The yearly plan's trial, as the server answers it: a SetupIntent, the first
// charge and the trial's end.
func paySheetTestTrialResult() *StripePaymentSheetResult {
	return &StripePaymentSheetResult{
		SetupIntentClientSecret: paySheetTestSetupSecret,
		IntentType:              StripeIntentTypeSetup,
		SubscriptionId:          "sub_test_fixture",
		PublishableKey:          paySheetTestKey,
		Currency:                "usd",
		Plan:                    PlanYearly,
		AmountFirstPeriodUsd:    40,
		RegularPeriodUsd:        40,
		TrialDays:               14,
		TrialEndAt:              "2026-12-14T03:12:45Z",
	}
}

func TestBuildPaySheetUrlCarriesTheTrialsFirstChargeAndDate(t *testing.T) {
	got := BuildPaySheetUrl(paySheetTestTrialResult(), PlanYearly, "de-DE")
	want := "https://ur.io/app/pay-sheet?cs=seti_test_fixture_secret_a1b2&pk=pk_test_fixture&plan=yearly" +
		"&amount=40&regular=40&trial_end=2026-12-14T03%3A12%3A45Z&return=urnetwork%3A%2F%2Fpay%2Fdone&lang=de"
	if got != want {
		t.Fatalf("url = %q\nwant  %q", got, want)
	}

	// what the page reads back (URLSearchParams in PaySheet.jsx readArgs)
	parsed, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	for key, value := range map[string]string{
		"cs":        paySheetTestSetupSecret,
		"pk":        paySheetTestKey,
		"plan":      PlanYearly,
		"amount":    "40",
		"regular":   "40",
		"trial_end": "2026-12-14T03:12:45Z",
		"return":    PaySheetReturnLink,
		"lang":      "de",
	} {
		if query.Get(key) != value {
			t.Errorf("%s = %q, want %q", key, query.Get(key), value)
		}
	}
}

func TestBuildPaySheetUrlCarriesTheWelcomeOffersFirstYear(t *testing.T) {
	result := paySheetTestTrialResult()
	// the offer applied: the first charge is the first year's, the renewals the regular price
	result.AmountFirstPeriodUsd = 29.99
	result.RegularPeriodUsd = 39.99
	result.OfferApplied = true
	query := paySheetTestQuery(t, BuildPaySheetUrl(result, PlanYearly, "en"))
	if query.Get("amount") != "29.99" || query.Get("regular") != "39.99" {
		t.Fatalf("amount = %q, regular = %q, want 29.99 and 39.99", query.Get("amount"), query.Get("regular"))
	}
}

func TestBuildPaySheetUrlCarriesTheChargeOfAPlanWithoutATrial(t *testing.T) {
	result := &StripePaymentSheetResult{
		PaymentIntentClientSecret: paySheetTestPaymentSecret,
		IntentType:                StripeIntentTypePayment,
		PublishableKey:            paySheetTestKey,
		Plan:                      PlanMonthly,
		AmountFirstPeriodUsd:      5,
		RegularPeriodUsd:          5,
		// a trial end the server never sends with a PaymentIntent is not a first charge date
		TrialEndAt: "2026-12-14T03:12:45Z",
	}
	got := BuildPaySheetUrl(result, PlanMonthly, "pt_BR.UTF-8")
	want := "https://ur.io/app/pay-sheet?cs=pi_test_fixture_secret_c3d4&pk=pk_test_fixture&plan=monthly" +
		"&amount=5&regular=5&return=urnetwork%3A%2F%2Fpay%2Fdone&lang=pt"
	if got != want {
		t.Fatalf("url = %q\nwant  %q", got, want)
	}
}

func TestBuildPaySheetUrlFromAnOlderServerSaysNothingItWasNotGiven(t *testing.T) {
	// no intent type, no amount, no trial end: the url the apps always built,
	// so the page shows no line rather than a wrong one
	result := &StripePaymentSheetResult{
		SetupIntentClientSecret: paySheetTestSetupSecret,
		PublishableKey:          paySheetTestKey,
	}
	got := BuildPaySheetUrl(result, PlanYearly, "")
	want := "https://ur.io/app/pay-sheet?cs=seti_test_fixture_secret_a1b2&pk=pk_test_fixture&plan=yearly" +
		"&return=urnetwork%3A%2F%2Fpay%2Fdone"
	if got != want {
		t.Fatalf("url = %q\nwant  %q", got, want)
	}

	// an amount without a trial end: no date to state, so no amount either
	result.AmountFirstPeriodUsd = 40
	result.TrialEndAt = "in two weeks"
	if got := BuildPaySheetUrl(result, PlanYearly, ""); got != want {
		t.Fatalf("url = %q\nwant  %q", got, want)
	}
}

func TestBuildPaySheetUrlReadsTheIntentTheResultNames(t *testing.T) {
	// both secrets set: the intent type decides, not the order
	result := &StripePaymentSheetResult{
		SetupIntentClientSecret:   paySheetTestSetupSecret,
		PaymentIntentClientSecret: paySheetTestPaymentSecret,
		IntentType:                StripeIntentTypePayment,
		PublishableKey:            paySheetTestKey,
		Plan:                      PlanMonthly,
		AmountFirstPeriodUsd:      5,
	}
	query := paySheetTestQuery(t, BuildPaySheetUrl(result, PlanMonthly, "en"))
	if query.Get("cs") != paySheetTestPaymentSecret {
		t.Fatalf("cs = %q, want the PaymentIntent's", query.Get("cs"))
	}
	if query.Has("trial_end") {
		t.Fatalf("trial_end = %q on a PaymentIntent", query.Get("trial_end"))
	}
}

func TestBuildPaySheetUrlWithNothingToConfirmIsEmpty(t *testing.T) {
	cases := []*StripePaymentSheetResult{
		nil,
		{PublishableKey: paySheetTestKey, AmountFirstPeriodUsd: 40},
		{SetupIntentClientSecret: paySheetTestSetupSecret, AmountFirstPeriodUsd: 40},
		// the type names a secret that is not there
		{SetupIntentClientSecret: paySheetTestSetupSecret, IntentType: StripeIntentTypePayment, PublishableKey: paySheetTestKey},
	}
	for i, result := range cases {
		if got := BuildPaySheetUrl(result, PlanYearly, "en"); got != "" {
			t.Errorf("case %d: url = %q, want empty", i, got)
		}
	}
}

func TestBuildPaySheetUrlPrefersTheResultsPlan(t *testing.T) {
	result := paySheetTestTrialResult()
	query := paySheetTestQuery(t, BuildPaySheetUrl(result, PlanMonthly, "en"))
	if query.Get("plan") != PlanYearly {
		t.Fatalf("plan = %q, want the result's %q", query.Get("plan"), PlanYearly)
	}
	result.Plan = ""
	query = paySheetTestQuery(t, BuildPaySheetUrl(result, PlanMonthly, "en"))
	if query.Get("plan") != PlanMonthly {
		t.Fatalf("plan = %q, want the asked %q", query.Get("plan"), PlanMonthly)
	}
}

func TestPaySheetDisclosureFor(t *testing.T) {
	trialEnd := time.Date(2026, 12, 14, 3, 12, 45, 0, time.UTC)
	withTrialEnd := func(trialEndAt string) *StripePaymentSheetResult {
		result := paySheetTestTrialResult()
		result.TrialEndAt = trialEndAt
		return result
	}
	charge := &StripePaymentSheetResult{
		PaymentIntentClientSecret: paySheetTestPaymentSecret,
		IntentType:                StripeIntentTypePayment,
		PublishableKey:            paySheetTestKey,
		AmountFirstPeriodUsd:      3.75,
		RegularPeriodUsd:          5,
	}
	noAmount := paySheetTestTrialResult()
	noAmount.AmountFirstPeriodUsd = 0
	noIntent := paySheetTestTrialResult()
	noIntent.SetupIntentClientSecret = ""

	cases := []struct {
		result *StripePaymentSheetResult
		want   PaySheetDisclosure
	}{
		{
			result: paySheetTestTrialResult(),
			want: PaySheetDisclosure{
				Kind:                      PaySheetDisclosureTrial,
				AmountUsd:                 40,
				RegularUsd:                40,
				FirstChargeTimeUnixMillis: trialEnd.UnixMilli(),
			},
		},
		{
			// another zone and fractional seconds name the same moment
			result: withTrialEnd("2026-12-13T21:12:45.250-06:00"),
			want: PaySheetDisclosure{
				Kind:                      PaySheetDisclosureTrial,
				AmountUsd:                 40,
				RegularUsd:                40,
				FirstChargeTimeUnixMillis: trialEnd.UnixMilli() + 250,
			},
		},
		{
			result: charge,
			want: PaySheetDisclosure{
				Kind:       PaySheetDisclosureCharge,
				AmountUsd:  3.75,
				RegularUsd: 5,
			},
		},
		{result: withTrialEnd(""), want: PaySheetDisclosure{Kind: PaySheetDisclosureNone}},
		{result: withTrialEnd("2026-12-14"), want: PaySheetDisclosure{Kind: PaySheetDisclosureNone}},
		{result: noAmount, want: PaySheetDisclosure{Kind: PaySheetDisclosureNone}},
		{result: noIntent, want: PaySheetDisclosure{Kind: PaySheetDisclosureNone}},
		{result: nil, want: PaySheetDisclosure{Kind: PaySheetDisclosureNone}},
	}
	for i, c := range cases {
		got := PaySheetDisclosureFor(c.result)
		if got == nil {
			t.Fatalf("case %d: nil disclosure", i)
		}
		if *got != c.want {
			t.Errorf("case %d: disclosure = %+v, want %+v", i, *got, c.want)
		}
	}
}

func TestPaySheetLanguage(t *testing.T) {
	cases := []struct {
		language string
		want     string
	}{
		{language: "en", want: "en"},
		{language: "de-DE", want: "de"},
		{language: "pt_BR.UTF-8", want: "pt"},
		{language: "zh-Hans-CN", want: "zh"},
		{language: "AR", want: "ar"},
		{language: " fil-PH ", want: "fil"},
		{language: "sr@latin", want: "sr"},
		{language: "", want: ""},
		{language: "C", want: ""},
		{language: "POSIX", want: ""},
		{language: "e1", want: ""},
		{language: "en/../x", want: ""},
	}
	for _, c := range cases {
		if got := paySheetLanguage(c.language); got != c.want {
			t.Errorf("language %q = %q, want %q", c.language, got, c.want)
		}
	}
}

func paySheetTestQuery(t *testing.T, rawUrl string) url.Values {
	t.Helper()
	if rawUrl == "" {
		t.Fatal("empty url")
	}
	parsed, err := url.Parse(rawUrl)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Query()
}
