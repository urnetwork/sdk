//go:build !sidecar_page

package sdk

// What a store-billed app shows where its paywall would be: the onboarding
// plan step and offer page, and the Get Pro screen every upgrade entry point
// opens. The Google Play build sells Pro only through Google Play, so where
// Play cannot take the payment the paywall is skipped (owner decision
// 2026-11-30).
//
// The decision reads only the store's own signals: whether its billing setup
// answered that billing is unavailable, whether it answered the product query
// without listing the Pro subscription for this account, and the account's
// billing country as the store reports it (Google Play's BillingConfig
// country). Never the device's IP address or locale: a user keeps the store
// country their account bills in, wherever they connect from.
//
// Russia: Google waived the Google Play billing requirement for payments from
// users in Russia from 2022-08-02
// (https://support.google.com/googleplay/android-developer/answer/11950272),
// so an account Play bills in Russia may be offered another way to pay. It
// gets two actions: pay with crypto on ur.io (CryptoCheckoutUrl, coins only:
// Russian cards do not work), and redeem a gift code.
//
// Anywhere else the store cannot sell (Belarus, Iran, Cuba, North Korea,
// Syria, or wherever the store answers that billing is unavailable or lists no
// subscription): an info line only. Play's payments policy forbids steering
// to another way to pay outside Russia (the US and EEA alternative billing
// programs need enrollment), so there is no payment link and no download link.
// Without the store's billing country (a billing setup that failed outright)
// the Russia actions are never shown; the info line is.

import (
	"fmt"
	"net/url"
	"strings"
)

// The paywall modes (StorePaywallFor).
const (
	// the store can sell Pro to this account: the plans, as always
	StorePaywallSell = "sell"
	// the account bills in Russia: the info line, pay with crypto on ur.io,
	// and redeem a gift code, in place of the plans
	StorePaywallRussia = "russia"
	// the store cannot sell Pro to this account: the info line only, in place
	// of the plans
	StorePaywallUnavailable = "unavailable"
)

// The coins-only Get Pro page on ur.io: the web app's Get Pro sheet with no
// card method and no Stripe path, which `pay=crypto` opens (mmm ur.io). An
// `auth_code` in the url signs the page in first.
const (
	CryptoCheckoutDefaultHostName = "ur.io"
	cryptoCheckoutPath            = "/app"
)

// StorePaywallFor returns the paywall mode (StorePaywall*) for a store-billed
// app. `billingUnavailable`: the store's billing setup answered that billing
// is unavailable for this device or account (Google Play's
// BILLING_UNAVAILABLE). `productUnavailable`: the store answered the product
// query and listed no Pro subscription for this account. `billingCountry`: the
// account's billing country as the store reports it (ISO 3166-1 alpha-2), ""
// when the store has not said.
func StorePaywallFor(billingUnavailable bool, productUnavailable bool, billingCountry string) string {
	countryCode := strings.ToUpper(strings.TrimSpace(billingCountry))
	switch countryCode {
	case "RU":
		return StorePaywallRussia
	case "BY", "CU", "IR", "KP", "SY":
		// Google Play cannot take payments from accounts billed here, and the
		// Russia waiver does not apply
		return StorePaywallUnavailable
	}
	if billingUnavailable || productUnavailable {
		return StorePaywallUnavailable
	}
	return StorePaywallSell
}

// CryptoCheckoutUrl is the https url of the coins-only Get Pro page on ur.io,
// which the Russia paywall's "Pay with crypto on ur.io" opens.
// `linkHostName` is the network space's link host; "" is ur.io.
// `authCode` is a one-time sign-in code (Api.AuthCodeCreate) that opens the
// page signed in. It is a bearer secret, so only a one-time code ever goes in
// the url; "" opens the page for a normal sign-in.
// `language` is the app's language: the page opens in it when the site has
// it (its /<language>/ paths: de, es, ru, zh, ar), else in the default.
func CryptoCheckoutUrl(linkHostName string, authCode string, language string) string {
	hostName := strings.TrimSpace(linkHostName)
	if hostName == "" {
		hostName = CryptoCheckoutDefaultHostName
	}
	path := cryptoCheckoutPath
	switch languageSubtag := paySheetLanguage(language); languageSubtag {
	case "de", "es", "ru", "zh", "ar":
		path = "/" + languageSubtag + path
	}
	query := url.Values{}
	query.Set("pay", "crypto")
	if code := strings.TrimSpace(authCode); code != "" {
		query.Set("auth_code", code)
	}
	return fmt.Sprintf("https://%s%s?%s", hostName, path, query.Encode())
}
