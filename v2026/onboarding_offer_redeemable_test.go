package sdk

// The welcome offer an app holds stops being redeemable at its expiry
// (factury support/pro-uncredited-1208). The server answers an offer's State
// when the app reads the plan, and the app keeps that answer: an offer read
// active stayed active past ExpiresAt, the App Store build opened Apple's
// offer-code sheet for it, and Apple charged a purchase the welcome offer's
// rules no longer covered, which the server then refused.

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// An offer the server answered active, expiring at expiresAt.
func redeemableTestOffer(expiresAt time.Time, appleOfferCode string) *OnboardingOffer {
	return &OnboardingOffer{
		IssuedAt:       expiresAt.Add(-5 * 24 * time.Hour).UTC().Format(time.RFC3339),
		ExpiresAt:      expiresAt.UTC().Format(time.RFC3339),
		PercentOff:     25,
		MonthsFree:     3,
		State:          OnboardingOfferStateActive,
		AppleOfferCode: appleOfferCode,
	}
}

// The defect: a plan answer read while the offer was active says active
// forever. OfferActive, which the apps read to show the offer, now ends at the
// expiry on the device clock.
func TestSubscriptionBalanceResultOfferActiveEndsAtExpiry(t *testing.T) {
	body := `{"balance_byte_count": 1, "onboarding_offer": {
		"issued_at": "2026-12-01T12:00:00Z", "expires_at": "2026-12-06T12:00:00Z",
		"percent_off": 25, "months_free": 3, "state": "active", "apple_offer_code": "ABCD1234"
	}}`
	var result SubscriptionBalanceResult
	connect.AssertEqual(t, nil, json.Unmarshal([]byte(body), &result))
	// the server's answer as it was read
	connect.AssertEqual(t, true, result.OnboardingOffer.IsActive())
	// held past its expiry
	connect.AssertEqual(t, false, result.OfferActive())
	connect.AssertEqual(t, false, result.OnboardingOffer.IsRedeemable())
}

// The deadline decides on the device clock: redeemable until ExpiresAt, not
// at it or after it.
func TestOnboardingOfferIsRedeemableUntilItsExpiry(t *testing.T) {
	expiresAt := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	offer := redeemableTestOffer(expiresAt, "ABCD1234")
	deadline := expiresAt.UnixMilli()
	connect.AssertEqual(t, deadline, offer.ExpiresAtUnixMillis())
	connect.AssertEqual(t, true, offer.IsRedeemableAt(deadline-1))
	connect.AssertEqual(t, false, offer.IsRedeemableAt(deadline))
	connect.AssertEqual(t, false, offer.IsRedeemableAt(deadline+1))

	future := redeemableTestOffer(time.Now().Add(time.Hour), "ABCD1234")
	connect.AssertEqual(t, true, future.IsRedeemable())
	result := &SubscriptionBalanceResult{OnboardingOffer: future}
	connect.AssertEqual(t, true, result.OfferActive())
}

// Whatever the clock, an offer the server says is not active, one redeemed,
// and one whose expiry does not parse are never redeemable.
func TestOnboardingOfferIsNotRedeemableWhenIneligible(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	expiresAt := now.Add(24 * time.Hour)

	for _, state := range []string{OnboardingOfferStateRedeemed, OnboardingOfferStateExpired, "", "a state from a newer server"} {
		offer := redeemableTestOffer(expiresAt, "ABCD1234")
		offer.State = state
		connect.AssertEqual(t, false, offer.IsRedeemableAt(now.UnixMilli()))
		connect.AssertEqual(t, "", offer.AppleRedeemCodeAt(now.UnixMilli()))
	}

	redeemed := redeemableTestOffer(expiresAt, "ABCD1234")
	redeemed.RedeemedAt = now.Add(-time.Hour).Format(time.RFC3339)
	connect.AssertEqual(t, true, redeemed.IsActive())
	connect.AssertEqual(t, false, redeemed.IsRedeemableAt(now.UnixMilli()))

	for _, expiry := range []string{"", "garbage", "2026-12-09"} {
		unknown := redeemableTestOffer(expiresAt, "ABCD1234")
		unknown.ExpiresAt = expiry
		connect.AssertEqual(t, false, unknown.IsRedeemableAt(now.UnixMilli()))
	}

	none := &SubscriptionBalanceResult{}
	connect.AssertEqual(t, false, none.OfferActive())
}

// The App Store build opens Apple's offer-code sheet only with the code of an
// offer still ahead of its expiry at the tap; on "" it buys the yearly plan
// with the network's account token instead.
func TestWelcomeOfferAppleRedeemCodeOnlyBeforeTheExpiry(t *testing.T) {
	expiresAt := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC).UnixMilli()

	connect.AssertEqual(t, "ABCD1234", WelcomeOfferAppleRedeemCode(" ABCD1234\n", expiresAt, expiresAt-1))
	connect.AssertEqual(t, "", WelcomeOfferAppleRedeemCode("ABCD1234", expiresAt, expiresAt))
	connect.AssertEqual(t, "", WelcomeOfferAppleRedeemCode("ABCD1234", expiresAt, expiresAt+1))
	// no code: the plain purchase
	connect.AssertEqual(t, "", WelcomeOfferAppleRedeemCode("", expiresAt, expiresAt-1))
	connect.AssertEqual(t, "", WelcomeOfferAppleRedeemCode("  \n", expiresAt, expiresAt-1))
	// an unknown expiry never opens the sheet
	connect.AssertEqual(t, "", WelcomeOfferAppleRedeemCode("ABCD1234", 0, 1))
	connect.AssertEqual(t, "", WelcomeOfferAppleRedeemCode("ABCD1234", -1, -2))

	offer := redeemableTestOffer(time.UnixMilli(expiresAt), " ABCD1234 ")
	connect.AssertEqual(t, "ABCD1234", offer.AppleRedeemCodeAt(expiresAt-1))
	connect.AssertEqual(t, "", offer.AppleRedeemCodeAt(expiresAt))
	connect.AssertEqual(t, "", redeemableTestOffer(time.UnixMilli(expiresAt), "").AppleRedeemCodeAt(expiresAt-1))
}
