//go:build !sidecar_page

package sdk

// Paying for the year at once, without its free trial (owner, 2026-12-23): the
// second button "Skip the trial and pay now" of every plan screen that Stripe
// bills. The purchase it starts carries SkipTrial (StripePaymentSheetArgs,
// StripeCreateCheckoutSessionArgs): it is charged now, with any way to pay that
// Stripe offers, and the account keeps its trial. After a trial that the server refused to
// start, the button asks first (Api.StripePayNowQuestion, stripe_refused_start.go).

// What a plan screen shows of the button (StripeSkipTrialButton).
const (
	// no button, and no room for one
	StripeSkipTrialButtonNone = ""
	// no button, and its room stays empty, so that nothing on the screen moves when
	// it comes
	StripeSkipTrialButtonRoom = "room"
	// the button, with the line that names today's charge
	StripeSkipTrialButtonShown = "shown"
)

// StripeSkipTrialButton says whether a plan screen has the button: beside the free
// trial of the yearly plan, paid by card, on a server that can leave the trial out.
// With the monthly plan or with crypto nothing starts a trial, and while the prices
// are on their way (nil) it isn't known: its room is kept. An account that gets no
// trial pays at once with the main button.
//
// The Stripe-billed apps only: Google Play and the App Store sell their own offers.
func StripeSkipTrialButton(prices *StripePricesResult, plan string, payByCard bool) string {
	if prices == nil {
		return StripeSkipTrialButtonRoom
	}
	if StripeYearlyTrialDays(prices) == 0 || !prices.YearlySkipTrial {
		return StripeSkipTrialButtonNone
	}
	if plan == PlanYearly && payByCard {
		return StripeSkipTrialButtonShown
	}
	return StripeSkipTrialButtonRoom
}
