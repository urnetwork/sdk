//go:build !sidecar_page

package sdk

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/urnetwork/connect"
)

// The onboarding program's api surface (mmm/onboarding/PLAN.md; the server
// contract is connect/api/bringyour.yml): the regional price tier and the
// welcome offer on the plan response, the offer issue call, the experiment
// assignments, the closed client event endpoint (see client_events.go), the
// inline Stripe payment sheet, and the campaign token endpoints.
//
// Every type here is gomobile-safe: times are RFC 3339 strings, maps are
// exposed as lists with lookup helpers, and the only free-form value (event
// props) never crosses the binding.

// Price tier names (pro.yml pro.price_tiers).
const (
	PriceTierStandard = "standard"
	PriceTierRegional = "regional"
)

// How the plan response resolved the price tier's country. Only storefront and
// billing are what will be charged; ip and default are display estimates.
const (
	PriceTierSourceStorefront = "storefront"
	PriceTierSourceBilling    = "billing"
	PriceTierSourceIp         = "ip"
	PriceTierSourceDefault    = "default"
)

// Plan names shared by every purchase path.
const (
	PlanYearly  = "yearly"
	PlanMonthly = "monthly"
	// the Solana welcome-offer plan: a year at the tier's yearly price less the
	// offer discount, plus the 14-day trial; refused unless the offer is redeemable
	PlanYearlyOnboarding = "yearly_onboarding"
)

// Offer states (OnboardingOffer.State).
const (
	OnboardingOfferStateActive   = "active"
	OnboardingOfferStateRedeemed = "redeemed"
	OnboardingOfferStateExpired  = "expired"
)

// Offer surfaces (OnboardingOfferIssueArgs.Surface and the offer.screen.shown
// event's surface prop).
const (
	OfferSurfaceIntroStep   = "intro_step"
	OfferSurfaceFinalScreen = "final_screen"
	OfferSurfaceEmailLink   = "email_link"
	OfferSurfaceAccount     = "account"
	// a free account ran out of today's free data (the out-of-data upsell,
	// client_events_out_of_data.go). An older server answers "Unknown
	// surface."; the app then shows the regular trial.
	OfferSurfaceOutOfData = "out_of_data"
)

// Experiment surfaces the plan response keys its assignments by, and the
// variant that means "show nothing".
const (
	ExperimentSurfaceOfferInApp       = "offer.in_app"
	ExperimentSurfaceOfferIntroStep   = "offer.intro_step"
	ExperimentSurfaceOfferFinalScreen = "offer.final_screen"
	ExperimentSurfaceOfferEmail       = "offer.email"
	ExperimentSurfaceOfferAccount     = "offer.account"
	ExperimentSurfaceEmailSequence    = "email.sequence"
	ExperimentVariantHoldout          = "holdout"
)

// PriceTier is the caller's regional Pro price tier. Prices are USD; the store
// or Stripe shows the local-currency figure. The trial and the welcome offer
// apply on every tier.
type PriceTier struct {
	Name       string  `json:"name"`
	YearlyUsd  float64 `json:"yearly_usd"`
	MonthlyUsd float64 `json:"monthly_usd"`
	Currency   string  `json:"currency"`
	// Source is one of the PriceTierSource* values
	Source string `json:"source"`
	// Estimate is true when the tier is a display estimate (ip or default):
	// the store's storefront or the card's billing country decides what is
	// charged
	Estimate bool `json:"estimate"`
}

// IsRegional reports whether this is the regional tier (no per-month line in
// the picker; see PriceEquivalent).
func (self *PriceTier) IsRegional() bool {
	return self.Name == PriceTierRegional
}

// OnboardingOffer is the network's welcome offer: PercentOff (25) off the first
// year of Pro (MonthsFree = 3 in the copy), valid until ExpiresAt, redeemable
// once on any store. FirstYearUsd/RegularYearUsd are for the caller's current
// tier. Redemption handles per store: AppleOfferCode (App Store offer code
// redeem sheet), PlayOfferTag (the yearly base plan's discounted first-cycle
// offer), StripeCouponId (applied server-side); Solana uses PlanYearlyOnboarding.
type OnboardingOffer struct {
	// RFC 3339
	IssuedAt  string `json:"issued_at"`
	ExpiresAt string `json:"expires_at"`

	PercentOff     int     `json:"percent_off"`
	MonthsFree     int     `json:"months_free"`
	FirstYearUsd   float64 `json:"first_year_usd"`
	RegularYearUsd float64 `json:"regular_year_usd"`
	Tier           string  `json:"tier"`
	Currency       string  `json:"currency"`
	// State is one of the OnboardingOfferState* values
	State          string `json:"state"`
	AppleOfferCode string `json:"apple_offer_code,omitempty"`
	PlayOfferTag   string `json:"play_offer_tag,omitempty"`
	StripeCouponId string `json:"stripe_coupon_id,omitempty"`
	RedeemedAt     string `json:"redeemed_at,omitempty"`
	Store          string `json:"store,omitempty"`
}

// IsActive reports whether the offer could still be redeemed as of the server's
// answer. An app holds that answer for a while, so it decides with
// IsRedeemable, which also reads the expiry.
func (self *OnboardingOffer) IsActive() bool {
	return self.State == OnboardingOfferStateActive
}

// IsRedeemableAt reports whether the offer can be redeemed at nowUnixMillis
// on the device clock: the server answered active and not redeemed, and
// ExpiresAt, which must parse, is still ahead. The server's State is as of
// its answer, which an app keeps: an offer cached past its expiry still read
// active, so the App Store build opened Apple's offer-code sheet for it, and
// Apple charged a purchase the welcome offer's rules no longer covered
// (factury support/pro-uncredited-1208).
func (self *OnboardingOffer) IsRedeemableAt(nowUnixMillis int64) bool {
	if !self.IsActive() || strings.TrimSpace(self.RedeemedAt) != "" {
		return false
	}
	expiresAt := self.ExpiresAtUnixMillis()
	return 0 < expiresAt && nowUnixMillis < expiresAt
}

// IsRedeemable is IsRedeemableAt on the device clock now. An app shows the
// offer only while this holds, and stops showing it at ExpiresAt.
func (self *OnboardingOffer) IsRedeemable() bool {
	return self.IsRedeemableAt(time.Now().UnixMilli())
}

// AppleRedeemCodeAt is the code the App Store build redeems in Apple's
// offer-code sheet at nowUnixMillis, or "" when the offer is not redeemable
// then or carries no code (WelcomeOfferAppleRedeemCode).
func (self *OnboardingOffer) AppleRedeemCodeAt(nowUnixMillis int64) string {
	if !self.IsRedeemableAt(nowUnixMillis) {
		return ""
	}
	return WelcomeOfferAppleRedeemCode(self.AppleOfferCode, self.ExpiresAtUnixMillis(), nowUnixMillis)
}

// WelcomeOfferAppleRedeemCode decides the App Store build's welcome-offer
// purchase at the tap: the trimmed offer code to redeem in Apple's offer-code
// sheet while the offer expiring at expiresAtUnixMillis is still ahead of
// nowUnixMillis, or "" when there is no code, or the expiry is unknown (0 or
// less) or reached. On "" the app does not open the sheet: it buys the yearly
// plan with its own purchase call, which carries the network's account token,
// and Apple's sheet shows the price it charges. The app passes the code and
// expiry of the offer it shows (one IsRedeemable accepted when it was read)
// and the device clock, so an offer that expired while it was on screen never
// opens the sheet.
func WelcomeOfferAppleRedeemCode(appleOfferCode string, expiresAtUnixMillis int64, nowUnixMillis int64) string {
	code := strings.TrimSpace(appleOfferCode)
	if code == "" || expiresAtUnixMillis <= 0 || expiresAtUnixMillis <= nowUnixMillis {
		return ""
	}
	return code
}

// ExpiresAtUnixMillis is ExpiresAt as unix milliseconds, 0 when unparseable.
func (self *OnboardingOffer) ExpiresAtUnixMillis() int64 {
	t, err := time.Parse(time.RFC3339Nano, self.ExpiresAt)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// SecondsUntilExpiry is the remaining validity from the device clock, clamped
// at 0 -- the `expires_in_s` prop of offer.screen.shown.
func (self *OnboardingOffer) SecondsUntilExpiry() int64 {
	expiresAt := self.ExpiresAtUnixMillis()
	if expiresAt == 0 {
		return 0
	}
	remaining := (expiresAt - time.Now().UnixMilli()) / 1000
	if remaining < 0 {
		return 0
	}
	return remaining
}

// Win-back offer stores (WinbackOffer.Store): where the network redeems it.
const (
	// Google Play: the monthly base plan's developer-determined offer that
	// carries WinbackOffer.PlayOfferTag. Play enforces nothing on such an
	// offer, so an app buys it only while the plan response carries it.
	WinbackOfferStorePlay = "play"
	// Stripe: the server applies the discount at checkout; an app only shows it.
	WinbackOfferStoreStripe = "stripe"
	// App Store: Apple's own win-back offer WinbackOffer.AppleOfferId, which
	// the App Store presents itself (Manage Subscriptions, and StoreKit's
	// messages in the app).
	WinbackOfferStoreApple = "apple"
)

// WinbackOffer is the network's win-back offer (mmm/reengagement/PLAN.md "THE
// STORES"): PercentOff off the first month of Plan (PlanMonthly; there is none
// on the yearly plan) for a network that paid before and lapsed, redeemable on
// Store until ExpiresAt. The plan response carries it only while the network
// may redeem it, so the deadline is the only state an app checks.
type WinbackOffer struct {
	// RFC 3339
	ExpiresAt  string `json:"expires_at"`
	PercentOff int    `json:"percent_off"`
	Plan       string `json:"plan"`
	// one of the WinbackOfferStore* values
	Store string `json:"store"`
	// the Play offer tag (WinbackOfferStorePlay only)
	PlayOfferTag string `json:"play_offer_tag,omitempty"`
	// the App Store win-back offer id (WinbackOfferStoreApple only)
	AppleOfferId string `json:"apple_offer_id,omitempty"`
}

// ExpiresAtUnixMillis is ExpiresAt as unix milliseconds, 0 when unparseable.
func (self *WinbackOffer) ExpiresAtUnixMillis() int64 {
	t, err := time.Parse(time.RFC3339Nano, self.ExpiresAt)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// IsActiveAt reports whether the offer can be redeemed at nowUnixMillis (the
// device clock): it takes something off and its deadline is readable and
// later. An unreadable deadline is no offer.
func (self *WinbackOffer) IsActiveAt(nowUnixMillis int64) bool {
	expiresAt := self.ExpiresAtUnixMillis()
	return 0 < self.PercentOff && 0 < expiresAt && nowUnixMillis < expiresAt
}

// IsActive is IsActiveAt the device's current time.
func (self *WinbackOffer) IsActive() bool {
	return self.IsActiveAt(time.Now().UnixMilli())
}

// ExperimentAssignment is the caller's variant for one experiment surface.
type ExperimentAssignment struct {
	Surface      string `json:"surface"`
	ExperimentId string `json:"experiment_id"`
	Variant      string `json:"variant"`
}

// IsHoldout reports whether the surface shows nothing for this caller.
func (self *ExperimentAssignment) IsHoldout() bool {
	return self.Variant == ExperimentVariantHoldout
}

// ExperimentAssignmentList is the plan response's `experiments` object as a
// list (gomobile binds no maps), keyed on the wire by surface.
type ExperimentAssignmentList struct {
	exportedList[*ExperimentAssignment]
}

func NewExperimentAssignmentList() *ExperimentAssignmentList {
	return &ExperimentAssignmentList{
		exportedList: *newExportedList[*ExperimentAssignment](),
	}
}

// ForSurface is the assignment for a surface, or nil when no experiment runs
// on it.
func (self *ExperimentAssignmentList) ForSurface(surface string) *ExperimentAssignment {
	for _, a := range self.values {
		if a != nil && a.Surface == surface {
			return a
		}
	}
	return nil
}

// VariantForSurface is the variant for a surface, "" when none.
func (self *ExperimentAssignmentList) VariantForSurface(surface string) string {
	if a := self.ForSurface(surface); a != nil {
		return a.Variant
	}
	return ""
}

// IsHoldout reports whether the caller is held out on a surface. The in-app
// offer (ExperimentSurfaceOfferInApp) governs the intro step's welcome price
// and the final offer screen together, so those surfaces consult it.
func (self *ExperimentAssignmentList) IsHoldout(surface string) bool {
	if a := self.ForSurface(surface); a != nil {
		return a.IsHoldout()
	}
	switch surface {
	case ExperimentSurfaceOfferIntroStep, ExperimentSurfaceOfferFinalScreen:
		if a := self.ForSurface(ExperimentSurfaceOfferInApp); a != nil {
			return a.IsHoldout()
		}
	}
	return false
}

func (self *ExperimentAssignmentList) UnmarshalJSON(b []byte) error {
	var bySurface map[string]*ExperimentAssignment
	if err := json.Unmarshal(b, &bySurface); err != nil {
		return err
	}
	self.values = nil
	// deterministic order
	surfaces := make([]string, 0, len(bySurface))
	for surface := range bySurface {
		surfaces = append(surfaces, surface)
	}
	sortStrings(surfaces)
	for _, surface := range surfaces {
		a := bySurface[surface]
		if a == nil {
			continue
		}
		a.Surface = surface
		self.values = append(self.values, a)
	}
	return nil
}

// MarshalJSON keeps the wire shape (an object keyed by surface), which is what
// the web reads.
func (self *ExperimentAssignmentList) MarshalJSON() ([]byte, error) {
	bySurface := map[string]*ExperimentAssignment{}
	for _, a := range self.values {
		if a != nil {
			bySurface[a.Surface] = a
		}
	}
	return json.Marshal(bySurface)
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; 0 < j && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

// ----- the plan response with a storefront -----

// SubscriptionBalanceForStorefront is SubscriptionBalance with the store's
// storefront country (StoreKit Storefront.countryCode, Play billing region), so
// the plan response's price_tier is the store's rather than an ip estimate.
// Pass "" where the app has no store.
func (self *Api) SubscriptionBalanceForStorefront(storefrontCountry string, callback SubscriptionBalanceCallback) {
	go connect.HandleError(func() {
		requestUrl := fmt.Sprintf("%s/subscription/balance", self.apiUrl)
		if storefrontCountry = strings.TrimSpace(storefrontCountry); storefrontCountry != "" {
			requestUrl += "?storefront_country=" + url.QueryEscape(storefrontCountry)
		}
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			requestUrl,
			self.GetByJwt(),
			&SubscriptionBalanceResult{},
			callback,
		)
	})
}

// ----- the welcome offer -----

type OnboardingOfferIssueArgs struct {
	// where the offer is shown: OfferSurfaceIntroStep (default),
	// OfferSurfaceFinalScreen, OfferSurfaceAccount or OfferSurfaceOutOfData
	Surface string `json:"surface,omitempty"`
	// the store's storefront country, when the app knows it
	StorefrontCountry string `json:"storefront_country,omitempty"`
}

type OnboardingOfferIssueResult struct {
	Offer *OnboardingOffer `json:"offer,omitempty"`
	// Created is true for the call that issued the offer; false when it
	// already existed (in whatever state)
	Created bool             `json:"created"`
	Error   *OnboardingError `json:"error,omitempty"`
}

type OnboardingError struct {
	// one of the `PurchaseErrorCode*` values, when a refused payment sheet or
	// card payment report (VerifyStorePurchaseResult.Error) has one; empty for
	// the other onboarding errors and from an older server
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
	// a refused payment sheet's: which limit refused (StripeStartLimit*), and when to
	// try again; read through StripePaymentSheetRefusedStart
	Limit   string `json:"limit,omitempty"`
	RetryAt *Time  `json:"retry_at,omitempty"`
}

type OnboardingOfferIssueCallback connect.ApiCallback[*OnboardingOfferIssueResult]

// OnboardingOfferIssue issues the caller's welcome offer once (idempotent; an
// expired offer is never re-issued). Call it the moment the offer surface
// renders. Refused with Error for the in-app holdout.
func (self *Api) OnboardingOfferIssue(args *OnboardingOfferIssueArgs, callback OnboardingOfferIssueCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/onboarding/offer/issue", self.apiUrl),
			args,
			self.GetByJwt(),
			&OnboardingOfferIssueResult{},
			callback,
		)
	})
}

// ----- the inline Stripe payment sheet -----

// Intent types of a payment sheet.
const (
	StripeIntentTypeSetup   = "setup"
	StripeIntentTypePayment = "payment"
)

type StripePaymentSheetArgs struct {
	// PlanYearly or PlanMonthly
	Plan string `json:"plan"`
	// the store's storefront country, when the app knows it
	StorefrontCountry string `json:"storefront_country,omitempty"`
	// the Stripe API version the mobile SDK requires for its ephemeral key
	StripeVersion string `json:"stripe_version,omitempty"`
	// charges the yearly plan now, without its free trial (StripeSkipTrialButton)
	SkipTrial bool `json:"skip_trial,omitempty"`
}

type StripePaymentSheetResult struct {
	CustomerId         string `json:"customer_id,omitempty"`
	EphemeralKeySecret string `json:"ephemeral_key_secret,omitempty"`
	// a yearly plan with its trial confirms a SetupIntent; a plan without one (the
	// monthly plan, or SkipTrial) confirms the first invoice's PaymentIntent.
	// IntentType says which secret is set.
	SetupIntentClientSecret   string `json:"setup_intent_client_secret,omitempty"`
	PaymentIntentClientSecret string `json:"payment_intent_client_secret,omitempty"`
	IntentType                string `json:"intent_type,omitempty"`
	SubscriptionId            string `json:"subscription_id,omitempty"`
	PublishableKey            string `json:"publishable_key,omitempty"`
	Tier                      string `json:"tier,omitempty"`
	Currency                  string `json:"currency,omitempty"`
	Plan                      string `json:"plan,omitempty"`
	// the first period's price (the offer applied when eligible), and the
	// regular price of a period
	AmountFirstPeriodUsd float64 `json:"amount_first_period_usd"`
	RegularPeriodUsd     float64 `json:"regular_period_usd"`
	TrialDays            int     `json:"trial_days"`
	// RFC 3339; empty when the plan has no trial
	TrialEndAt   string           `json:"trial_end_at,omitempty"`
	OfferApplied bool             `json:"offer_applied"`
	Error        *OnboardingError `json:"error,omitempty"`
}

type StripePaymentSheetCallback connect.ApiCallback[*StripePaymentSheetResult]

// StripePaymentSheet prepares an inline Stripe PaymentSheet purchase of Pro
// (the Stripe-billed apps only: the non-Play Android flavors, Windows, Linux
// and the direct-download macOS build). It answers an ephemeral key of the
// network's Stripe customer, which uses its saved payment methods, so it is
// sent with the network credential (apiAdminRouteAccess). A free trial that a limit
// refused is kept for StripePayNowQuestion.
func (self *Api) StripePaymentSheet(args *StripePaymentSheetArgs, callback StripePaymentSheetCallback) {
	go connect.HandleError(func() {
		byJwt := self.GetByJwt()
		if args.Plan == PlanYearly && !args.SkipTrial {
			answer := callback
			callback = connect.NewApiCallback[*StripePaymentSheetResult](func(result *StripePaymentSheetResult, err error) {
				var refusal *OnboardingError
				if err == nil && result != nil {
					refusal = result.Error
				}
				self.noteStripeTrialStart(byJwt, StripePaymentSheetRefusedStart(refusal, true), err == nil && result != nil && refusal == nil, err)
				answer.Result(result, err)
			})
		}
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/subscription/stripe/payment-sheet", self.apiUrl),
			args,
			byJwt,
			&StripePaymentSheetResult{},
			callback,
		)
	})
}

type StripePricesResult struct {
	Tier           string  `json:"tier"`
	Currency       string  `json:"currency"`
	YearlyPriceId  string  `json:"yearly_price_id"`
	MonthlyPriceId string  `json:"monthly_price_id"`
	YearlyUsd      float64 `json:"yearly_usd"`
	MonthlyUsd     float64 `json:"monthly_usd"`
	PublishableKey string  `json:"publishable_key"`
	// the free trial the yearly plan's subscription starts with, in days, the
	// number the payment sheet and Checkout start it with; 0 is no trial, and
	// a server before 2026-12-08 does not send it. The monthly plan has none.
	// Plan surfaces read it through StripeYearlyTrialDays.
	YearlyTrialDays int `json:"yearly_trial_days"`
	// the account had its one free trial, at any store; YearlyTrialDays is then
	// 0. Plan surfaces read it through StripeTrialNoteKey.
	YearlyTrialUsed bool `json:"yearly_trial_used"`
	// the server takes SkipTrial; a server from before it starts the trial whatever
	// is asked. Plan surfaces read it through StripeSkipTrialButton.
	YearlySkipTrial bool `json:"yearly_skip_trial"`
	// the welcome-offer coupon, when the caller's offer is redeemable (yearly only)
	OnboardingCouponId string           `json:"onboarding_coupon_id,omitempty"`
	OfferEligible      bool             `json:"offer_eligible"`
	Error              *OnboardingError `json:"error,omitempty"`
}

// The free trial a Stripe-billed plan surface promises with the yearly plan,
// in days: the server's YearlyTrialDays. 0 means no trial and no trial words
// (no trial line, a plain Subscribe button, no trial timeline): while the
// prices are unknown (nil: not asked yet, or the call failed), when the
// server refused them, and from an older server that does not send the
// trial. So a surface never promises a trial the purchase does not give
// (owner 2026-12-08: "Fix now, through the SDK"). Play and the App Store
// promise their stores' own offers instead.
func StripeYearlyTrialDays(prices *StripePricesResult) int {
	if prices == nil || prices.Error != nil || prices.YearlyTrialDays <= 0 {
		return 0
	}
	return prices.YearlyTrialDays
}

type StripePricesCallback connect.ApiCallback[*StripePricesResult]

// StripePrices returns the caller's tier's Stripe price ids and the yearly
// plan's free trial (for clients that build their own Stripe flow, e.g. the
// Payment Element in a web view, and for the plan cards of every
// Stripe-billed app, which print the trial through StripeYearlyTrialDays).
func (self *Api) StripePrices(storefrontCountry string, callback StripePricesCallback) {
	go connect.HandleError(func() {
		requestUrl := fmt.Sprintf("%s/subscription/stripe/prices", self.apiUrl)
		if storefrontCountry = strings.TrimSpace(storefrontCountry); storefrontCountry != "" {
			requestUrl += "?storefront_country=" + url.QueryEscape(storefrontCountry)
		}
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			requestUrl,
			self.GetByJwt(),
			&StripePricesResult{},
			callback,
		)
	})
}

// ----- campaign tokens -----

// In-app destinations a landing click routes to (OnboardingClickResult.Destination).
const (
	OnboardingDestinationConnect  = "onboarding/connect"
	OnboardingDestinationWidgets  = "onboarding/widgets"
	OnboardingDestinationOffer    = "onboarding/offer"
	OnboardingDestinationFeedback = "onboarding/feedback"
)

type OnboardingClickArgs struct {
	Token string `json:"token"`
	// The click's id: the server writes a click's events once by it, so the
	// transport's resend of a click whose answer was lost adds none. Empty,
	// OnboardingClick names the click, and a retry with the same args sends
	// the same id.
	ClickId string `json:"click_id,omitempty"`
}

type OnboardingClickResult struct {
	Ok          bool   `json:"ok"`
	Step        string `json:"step,omitempty"`
	Destination string `json:"destination,omitempty"`
	// invalid | expired
	Error string `json:"error,omitempty"`
}

type OnboardingClickCallback connect.ApiCallback[*OnboardingClickResult]

// OnboardingClick records a campaign landing click (the landing page calls
// this; no auth) and returns the in-app destination. args is the click's
// handle: the call names the click in args.ClickId when it is empty, so a call
// again with the same args is the same click, whose events the server writes
// once, and a new click takes new args, as the js host's onboardingClick
// builds them for each call (owner decision, 2026-12-11).
func (self *Api) OnboardingClick(args *OnboardingClickArgs, callback OnboardingClickCallback) {
	if args != nil && args.ClickId == "" {
		args.ClickId = NewId().String()
	}
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/onboarding/click", self.apiUrl),
			args,
			self.GetByJwt(),
			&OnboardingClickResult{},
			callback,
		)
	})
}

type OnboardingFeedbackTokenResult struct {
	Ok   bool   `json:"ok"`
	Step string `json:"step,omitempty"`
	// 1-5; 0 when the link carried no rating
	Rating int    `json:"rating,omitempty"`
	Reason string `json:"reason,omitempty"`
	// invalid | expired
	Error string `json:"error,omitempty"`
}

type OnboardingFeedbackTokenCallback connect.ApiCallback[*OnboardingFeedbackTokenResult]

// OnboardingFeedbackToken resolves a feedback link token (ur.io/f/<token>) to
// its pre-filled rating or reason for the in-app feedback screen. rating and
// reason are the link's query values (pass 0 / "" when absent).
func (self *Api) OnboardingFeedbackToken(token string, rating int, reason string, callback OnboardingFeedbackTokenCallback) {
	go connect.HandleError(func() {
		query := url.Values{}
		if 0 < rating {
			query.Set("r", fmt.Sprintf("%d", rating))
		}
		if reason = strings.TrimSpace(reason); reason != "" {
			query.Set("why", reason)
		}
		requestUrl := fmt.Sprintf("%s/onboarding/feedback/%s", self.apiUrl, url.PathEscape(strings.TrimSpace(token)))
		if encoded := query.Encode(); encoded != "" {
			requestUrl += "?" + encoded
		}
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			requestUrl,
			self.GetByJwt(),
			&OnboardingFeedbackTokenResult{},
			callback,
		)
	})
}

// ----- sign-up opt-out -----

// MarshalJSON sends the sign-up form's product-updates choice. The Go zero
// value of NetworkCreateArgs (ProductUpdatesOptOut false) keeps the preference
// ON, matching the form shipping with the line ticked, so no existing caller
// opts anyone out by omission.
func (self NetworkCreateArgs) MarshalJSON() ([]byte, error) {
	type plain NetworkCreateArgs
	return json.Marshal(&struct {
		plain
		ProductUpdates bool `json:"product_updates"`
	}{
		plain:          plain(self),
		ProductUpdates: !self.ProductUpdatesOptOut,
	})
}

// UnmarshalJSON is the inverse: the wire field product_updates sets
// ProductUpdatesOptOut, and an absent field keeps the preference on, so args
// that cross a json boundary (the C ABI marshals every args value) round trip
// exactly. The C wrapper's struct exposes the field as an optional bool.
func (self *NetworkCreateArgs) UnmarshalJSON(data []byte) error {
	type plain NetworkCreateArgs
	var wire struct {
		plain
		ProductUpdates *bool `json:"product_updates"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*self = NetworkCreateArgs(wire.plain)
	self.ProductUpdatesOptOut = wire.ProductUpdates != nil && !*wire.ProductUpdates
	return nil
}
