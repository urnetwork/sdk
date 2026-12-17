package sdk

import (
	"net/url"
	"testing"
)

// The Play build showed its paywall (the plan step, the offer page, Get Pro)
// to every account, also where Google Play cannot take the payment: Russia,
// Iran, Belarus. The mode decides what replaces it, from the store's signals
// only (StorePaywallFor).

func TestStorePaywallForAnAccountBilledInRussiaGetsTheRussiaActions(t *testing.T) {
	for _, c := range []struct {
		billingUnavailable bool
		productUnavailable bool
		country            string
	}{
		{billingUnavailable: false, productUnavailable: false, country: "RU"},
		// Play pauses billing there: the waiver still applies
		{billingUnavailable: true, productUnavailable: true, country: "RU"},
		{billingUnavailable: false, productUnavailable: true, country: " ru "},
	} {
		if mode := StorePaywallFor(c.billingUnavailable, c.productUnavailable, c.country); mode != StorePaywallRussia {
			t.Errorf("%+v: %q, expected %q", c, mode, StorePaywallRussia)
		}
	}
}

func TestStorePaywallForCountriesPlayCannotSellInGetTheInfoLineOnly(t *testing.T) {
	for _, country := range []string{"BY", "IR", "CU", "KP", "SY", "ir"} {
		// even when the store answers as if it could
		if mode := StorePaywallFor(false, false, country); mode != StorePaywallUnavailable {
			t.Errorf("%q: %q, expected %q", country, mode, StorePaywallUnavailable)
		}
	}
}

func TestStorePaywallForBillingUnavailableOrNoSubscriptionGetsTheInfoLineOnly(t *testing.T) {
	for _, c := range []struct {
		billingUnavailable bool
		productUnavailable bool
		country            string
	}{
		{billingUnavailable: true, productUnavailable: false, country: "DE"},
		{billingUnavailable: false, productUnavailable: true, country: "DE"},
		// billing setup failed outright, so the store named no country: never
		// the Russia actions, which need the store's own country
		{billingUnavailable: true, productUnavailable: false, country: ""},
	} {
		if mode := StorePaywallFor(c.billingUnavailable, c.productUnavailable, c.country); mode != StorePaywallUnavailable {
			t.Errorf("%+v: %q, expected %q", c, mode, StorePaywallUnavailable)
		}
	}
}

func TestStorePaywallForSellsWhereTheStoreCan(t *testing.T) {
	for _, country := range []string{"US", "DE", "JP", "UA", ""} {
		if mode := StorePaywallFor(false, false, country); mode != StorePaywallSell {
			t.Errorf("%q: %q, expected %q", country, mode, StorePaywallSell)
		}
	}
}

func TestCryptoCheckoutUrlOpensTheCoinsOnlyPageSignedIn(t *testing.T) {
	u, err := url.Parse(CryptoCheckoutUrl("", "code+/1", "ru-RU"))
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "https" || u.Host != CryptoCheckoutDefaultHostName || u.Path != "/ru/app" {
		t.Errorf("url %s, expected https://%s/ru/app", u, CryptoCheckoutDefaultHostName)
	}
	q := u.Query()
	if q.Get("pay") != "crypto" {
		t.Errorf("pay %q, expected crypto", q.Get("pay"))
	}
	if q.Get("auth_code") != "code+/1" {
		t.Errorf("auth_code %q, expected the code, escaped in the url", q.Get("auth_code"))
	}
	// nothing that would open a card checkout
	for key := range q {
		if key != "pay" && key != "auth_code" {
			t.Errorf("unexpected query key %q", key)
		}
	}
}

func TestCryptoCheckoutUrlFollowsTheLinkHostAndTheSiteLanguages(t *testing.T) {
	for _, c := range []struct {
		linkHostName string
		authCode     string
		language     string
		expected     string
	}{
		{linkHostName: "", authCode: "", language: "en-US", expected: "https://ur.io/app?pay=crypto"},
		{linkHostName: " links.example ", authCode: "", language: "", expected: "https://links.example/app?pay=crypto"},
		// the site has zh, de, es, ru and ar; others open in the default
		{linkHostName: "", authCode: "", language: "zh-Hans", expected: "https://ur.io/zh/app?pay=crypto"},
		{linkHostName: "", authCode: "", language: "pt-BR", expected: "https://ur.io/app?pay=crypto"},
		{linkHostName: "", authCode: " abc ", language: "de", expected: "https://ur.io/de/app?auth_code=abc&pay=crypto"},
	} {
		if got := CryptoCheckoutUrl(c.linkHostName, c.authCode, c.language); got != c.expected {
			t.Errorf("%+v: %s, expected %s", c, got, c.expected)
		}
	}
}
