//go:build !sidecar_page

package sdk

// The ur.io pay page (mmm/ur.io /app/pay-sheet, react PaySheet.jsx): the
// inline Stripe Payment Element that the apps without a native Stripe SDK
// open in a web view (windows, linux, the github and F-Droid android flavors,
// and the direct-download macOS build) for the intent the server prepared
// (Api.StripePaymentSheet). The page mounts Stripe's form, confirms the intent
// and hands control back by navigating to the return link.
//
// Above the form the page says what the card is for, and the pay button names
// the amount, but only from what the url carries:
//
//   - the yearly plan's trial (a SetupIntent): "Your card is saved today and
//     charged {amount} on {trial_end}. Cancel anytime before then.", the same
//     facts the web's hosted Checkout shows before the buyer confirms;
//   - a plan charged now (a PaymentIntent): "{amount} today, then monthly.
//     Cancel anytime." and "Pay {amount}" on the button.
//
// Each app used to build the url itself with only cs, pk, plan and return, so
// the form showed no price and no first charge date, nothing said the trial
// needs a card, and the monthly button read "Pay " with no amount (the
// onboarding review of 2026-11-30, P1). The url is built here now, from the
// payment sheet result itself, so no app can leave the disclosure out. A
// native sheet that has no room for the page's line (the android dapp
// flavors' Stripe PaymentSheet) reads the same facts from
// PaySheetDisclosureFor and says them before it opens the sheet.

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// the pay page the apps' web views load
	PaySheetUrl = "https://ur.io/app/pay-sheet"
	// where the page hands control back when the intent is confirmed: it
	// navigates to this link with ?status=succeeded appended, which the app's
	// web view intercepts
	PaySheetReturnLink = "urnetwork://pay/done"
)

// What a card form says before the buyer confirms (PaySheetDisclosure.Kind).
const (
	// nothing to say: the result names no amount (an older server), or a
	// trial without a first charge date
	PaySheetDisclosureNone = ""
	// the card is saved today and first charged AmountUsd at
	// FirstChargeTimeUnixMillis, the end of the yearly plan's trial
	PaySheetDisclosureTrial = "trial"
	// AmountUsd is charged now (a plan without a trial)
	PaySheetDisclosureCharge = "charge"
)

// The facts a card form shows above the form, from a payment sheet result.
type PaySheetDisclosure struct {
	// one of the PaySheetDisclosure* kinds
	Kind string `json:"kind"`
	// the first charge in USD, with the welcome offer when the server applied
	// it (StripePaymentSheetResult.AmountFirstPeriodUsd); 0 with
	// PaySheetDisclosureNone
	AmountUsd float64 `json:"amount_usd"`
	// the regular price of a period in USD, what each renewal after the
	// first charge costs; 0 when the result does not name it
	RegularUsd float64 `json:"regular_usd"`
	// when the card is first charged, the trial's end, in unix epoch
	// milliseconds; 0 unless Kind is PaySheetDisclosureTrial
	FirstChargeTimeUnixMillis int64 `json:"first_charge_time_unix_millis"`
}

// The client secret the page confirms and whether it is a SetupIntent's. The
// result's IntentType says which secret is set; a result without one (an
// older server) is read as the apps always read it, the SetupIntent first.
func paySheetIntent(result *StripePaymentSheetResult) (clientSecret string, setup bool) {
	switch result.IntentType {
	case StripeIntentTypeSetup:
		return result.SetupIntentClientSecret, true
	case StripeIntentTypePayment:
		return result.PaymentIntentClientSecret, false
	}
	if result.SetupIntentClientSecret != "" {
		return result.SetupIntentClientSecret, true
	}
	return result.PaymentIntentClientSecret, false
}

// What a card form discloses for the payment sheet result before the buyer
// confirms: the trial's first charge and its date for a SetupIntent, the
// charge now for a PaymentIntent. Never nil; PaySheetDisclosureNone when the
// result has no intent, names no amount, or (a trial) has no valid RFC 3339
// trial end, so a form never states a date or an amount it was not given.
func PaySheetDisclosureFor(result *StripePaymentSheetResult) *PaySheetDisclosure {
	none := &PaySheetDisclosure{Kind: PaySheetDisclosureNone}
	if result == nil {
		return none
	}
	clientSecret, setup := paySheetIntent(result)
	if clientSecret == "" || !(0 < result.AmountFirstPeriodUsd) {
		return none
	}
	regularUsd := 0.0
	if 0 < result.RegularPeriodUsd {
		regularUsd = result.RegularPeriodUsd
	}
	if !setup {
		return &PaySheetDisclosure{
			Kind:       PaySheetDisclosureCharge,
			AmountUsd:  result.AmountFirstPeriodUsd,
			RegularUsd: regularUsd,
		}
	}
	trialEnd, err := time.Parse(time.RFC3339, strings.TrimSpace(result.TrialEndAt))
	if err != nil {
		return none
	}
	return &PaySheetDisclosure{
		Kind:                      PaySheetDisclosureTrial,
		AmountUsd:                 result.AmountFirstPeriodUsd,
		RegularUsd:                regularUsd,
		FirstChargeTimeUnixMillis: trialEnd.UnixMilli(),
	}
}

// The pay page url for a payment sheet result, or "" when the result has no
// client secret or no publishable key (the apps then open the embedded
// checkout instead, as they do for a failed payment sheet). The query is the
// page's contract (PaySheet.jsx), in this order:
//
//	cs         the client secret (paySheetIntent)
//	pk         the publishable key the result carried
//	plan       the result's plan, else `plan` (the plan the app asked for)
//	amount     the first charge in USD, when the result names one
//	regular    the regular price of a period in USD, when named
//	trial_end  the first charge date (RFC 3339, UTC), a trial's only
//	return     PaySheetReturnLink
//	lang       the language subtag of `language` ("pt" of "pt-BR"), when it is one
//
// The amount and the date are exactly what PaySheetDisclosureFor discloses, so
// the page and a native sheet say the same thing. Values are percent-encoded
// (spaces as "+", which the page's URLSearchParams decodes back to spaces).
func BuildPaySheetUrl(result *StripePaymentSheetResult, plan string, language string) string {
	if result == nil {
		return ""
	}
	clientSecret, _ := paySheetIntent(result)
	if clientSecret == "" || result.PublishableKey == "" {
		return ""
	}
	if result.Plan != "" {
		plan = result.Plan
	}
	disclosure := PaySheetDisclosureFor(result)

	queryParts := []string{
		"cs=" + url.QueryEscape(clientSecret),
		"pk=" + url.QueryEscape(result.PublishableKey),
		"plan=" + url.QueryEscape(plan),
	}
	if disclosure.Kind != PaySheetDisclosureNone {
		queryParts = append(queryParts, "amount="+paySheetUsd(disclosure.AmountUsd))
		if 0 < disclosure.RegularUsd {
			queryParts = append(queryParts, "regular="+paySheetUsd(disclosure.RegularUsd))
		}
	}
	if disclosure.Kind == PaySheetDisclosureTrial {
		trialEnd := time.UnixMilli(disclosure.FirstChargeTimeUnixMillis).UTC()
		queryParts = append(queryParts, "trial_end="+url.QueryEscape(trialEnd.Format(time.RFC3339)))
	}
	queryParts = append(queryParts, "return="+url.QueryEscape(PaySheetReturnLink))
	if languageSubtag := paySheetLanguage(language); languageSubtag != "" {
		queryParts = append(queryParts, "lang="+url.QueryEscape(languageSubtag))
	}
	return fmt.Sprintf("%s?%s", PaySheetUrl, strings.Join(queryParts, "&"))
}

// A USD amount as the page reads it (Number): plain decimal, no exponent,
// no trailing zeros ("39.99", "4", "0.5").
func paySheetUsd(amountUsd float64) string {
	return strconv.FormatFloat(amountUsd, 'f', -1, 64)
}

// The language subtag of a BCP 47 tag or a POSIX locale name, lowercased:
// "pt" of "pt-BR" or "pt_BR.UTF-8", "zh" of "zh-Hans-CN". "" for anything
// that is not two or three letters (an empty tag, "C", "POSIX"), so the page
// picks from the browser's languages instead. The page reads the languages it
// has words for and falls back for the others.
func paySheetLanguage(language string) string {
	subtag := strings.TrimSpace(language)
	if i := strings.IndexAny(subtag, "-_.@"); 0 <= i {
		subtag = subtag[:i]
	}
	subtag = strings.ToLower(subtag)
	if len(subtag) < 2 || 3 < len(subtag) {
		return ""
	}
	for _, r := range subtag {
		if r < 'a' || 'z' < r {
			return ""
		}
	}
	return subtag
}
