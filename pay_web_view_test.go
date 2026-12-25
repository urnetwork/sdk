package sdk

// The pay web views' rules (pay_web_view.go): a ur-pay message and an app
// link count only from the pay pages' own origin, and the web view loads the
// pay flow's pages, sends a link off them to the system browser, and loads no
// other scheme. Before these rules each app took a message from any frame and
// a hand-back from any document, and loaded wherever a link led.

import (
	"net/url"
	"testing"
)

func TestPayWebViewOriginIsThePayPagesOrigin(t *testing.T) {
	for _, page := range []string{PaySheetUrl, CheckoutBridgeUrl} {
		u, err := url.Parse(page)
		if err != nil {
			t.Fatal(err)
		}
		if origin := u.Scheme + "://" + u.Host; origin != PayWebViewOrigin {
			t.Errorf("%s is on %s, not on PayWebViewOrigin %s", page, origin, PayWebViewOrigin)
		}
		if !IsPayWebViewMessageSource(page) {
			t.Errorf("a message from the page the apps open (%s) does not count", page)
		}
		if got := PayWebViewNavigationFor(page, "", false); got != PayWebViewNavigationLoad {
			t.Errorf("the first load of %s: %q, expected load", page, got)
		}
	}
}

func TestPayWebViewMessageCountsOnlyFromThePayOrigin(t *testing.T) {
	counts := []string{
		"https://ur.io",
		"https://ur.io/app/pay-sheet?cs=seti_test_fixture&return=urnetwork%3A%2F%2Fpay%2Fdone",
		"https://UR.IO/checkout",
		"https://ur.io:443/app/pay-sheet",
	}
	for _, documentUri := range counts {
		if !IsPayWebViewMessageSource(documentUri) {
			t.Errorf("a message from %q does not count", documentUri)
		}
	}
	refused := []string{
		"",
		"null",
		"about:blank",
		"https://js.stripe.com/v3/elements-inner-payment.html",
		"https://hooks.stripe.com/3d_secure_2/challenge",
		"https://acs.bank.example/challenge",
		"https://ur.io.attacker.example/app/pay-sheet",
		"https://attacker.example/?u=https://ur.io",
		"https://user@ur.io/app/pay-sheet",
		"https://ur.io:8443/app/pay-sheet",
		"http://ur.io/app/pay-sheet",
		"file:///tmp/pay-sheet.html",
		"urnetwork://pay/done",
		"https://ur.io\\@attacker.example/",
	}
	for _, documentUri := range refused {
		if IsPayWebViewMessageSource(documentUri) {
			t.Errorf("a message from %q counts", documentUri)
		}
	}
}

func TestPayWebViewHandsBackOnlyFromThePayOrigin(t *testing.T) {
	links := []string{
		PaySheetReturnLink + "?status=succeeded",
		CheckoutRedirectLink + "?status=complete&session_id=cs_test_fixture",
		"URNETWORK://pay/done",
	}
	for _, link := range links {
		for _, userLink := range []bool{false, true} {
			if got := PayWebViewNavigationFor(link, PaySheetUrl+"?cs=seti_test_fixture", userLink); got != PayWebViewNavigationHandBack {
				t.Errorf("%s from the pay page: %q, expected hand_back", link, got)
			}
			for _, documentUri := range []string{
				"",
				"about:blank",
				"https://js.stripe.com/v3/elements-inner-payment.html",
				"https://acs.bank.example/challenge",
				"https://attacker.example/pay",
				"http://ur.io/app/pay-sheet",
			} {
				if got := PayWebViewNavigationFor(link, documentUri, userLink); got != PayWebViewNavigationRefuse {
					t.Errorf("%s from %q: %q, expected refuse", link, documentUri, got)
				}
			}
		}
	}
}

func TestPayWebViewLoadsThePayPagesAndStripe(t *testing.T) {
	for _, uri := range []string{
		"https://ur.io/app/pay-sheet?cs=seti_test_fixture&complete=1",
		"https://ur.io/checkout?client_secret=cs_test_fixture",
		"https://hooks.stripe.com/redirect/authenticate/src_test_fixture",
		"https://pm-redirects.stripe.com/authorize/acct_test_fixture/pa_nonce_test_fixture",
		"https://checkout.stripe.com/c/pay/cs_test_fixture",
		"https://js.stripe.com/v3/three-ds-2-challenge.html",
		"about:blank",
		"about:srcdoc",
	} {
		for _, userLink := range []bool{false, true} {
			if got := PayWebViewNavigationFor(uri, PaySheetUrl, userLink); got != PayWebViewNavigationLoad {
				t.Errorf("%s from the pay page (user link %t): %q, expected load", uri, userLink, got)
			}
		}
	}
}

func TestPayWebViewUserLinkOffThePayFlowOpensInTheSystemBrowser(t *testing.T) {
	for _, documentUri := range []string{
		"",
		"about:blank",
		PaySheetUrl + "?cs=seti_test_fixture",
		CheckoutBridgeUrl + "?client_secret=cs_test_fixture",
		"https://checkout.stripe.com/c/pay/cs_test_fixture",
	} {
		for _, uri := range []string{
			"https://attacker.example/pay-sheet",
			"https://stripe.com/legal/consumer",
			"https://ur.io.attacker.example/",
			"https://user@ur.io/app/pay-sheet",
			"https://ur.io:8443/app/pay-sheet",
			"http://attacker.example/",
			"mailto:support@attacker.example",
		} {
			got := PayWebViewNavigationFor(uri, documentUri, true)
			if got != PayWebViewNavigationSystemBrowser {
				t.Errorf("a link to %s from %q: %q, expected system_browser", uri, documentUri, got)
			}
			if !IsPayWebViewSystemBrowserUri(uri) {
				t.Errorf("a link sent to the system browser (%s) is not one it takes", uri)
			}
		}
	}
}

func TestPayWebViewPaymentStepKeepsLoading(t *testing.T) {
	// Stripe's redirect to the bank (a server redirect, never a link), and
	// the bank's own pages after it
	steps := []struct {
		uri         string
		documentUri string
		userLink    bool
	}{
		{uri: "https://bank.example/authorize?ref=test", documentUri: PaySheetUrl, userLink: false},
		{uri: "https://bank.example/authorize?ref=test", documentUri: "https://pm-redirects.stripe.com/authorize/acct_test_fixture", userLink: false},
		{uri: "https://bank.example/approve", documentUri: "https://bank.example/authorize?ref=test", userLink: true},
		{uri: "https://wallet.bank.example/sign-in", documentUri: "https://bank.example/authorize?ref=test", userLink: true},
		{uri: "https://ur.io/app/pay-sheet?cs=seti_test_fixture&complete=1", documentUri: "https://bank.example/approve", userLink: false},
	}
	for _, step := range steps {
		if got := PayWebViewNavigationFor(step.uri, step.documentUri, step.userLink); got != PayWebViewNavigationLoad {
			t.Errorf("%s from %s (user link %t): %q, expected load", step.uri, step.documentUri, step.userLink, got)
		}
	}
}

func TestPayWebViewRefusesEveryOtherScheme(t *testing.T) {
	for _, uri := range []string{
		"",
		"file:///etc/passwd",
		"content://com.example.provider/secret",
		"javascript:alert(1)",
		"intent://pay#Intent;scheme=bank;package=com.bank.example;end",
		"bankapp://approve?ref=test",
		"ur://pay/done",
		"ms-settings:network",
		"smb://192.0.2.1/share",
		"about:config",
		"http://attacker.example/",
		"mailto:support@attacker.example",
		"https://ur.io\\@attacker.example/",
		"https://user@attacker.example/",
		"https://attacker.example:8443/",
	} {
		for _, documentUri := range []string{PaySheetUrl, "https://bank.example/approve"} {
			if got := PayWebViewNavigationFor(uri, documentUri, false); got != PayWebViewNavigationRefuse {
				t.Errorf("%q from %s: %q, expected refuse", uri, documentUri, got)
			}
		}
	}
}

func TestPayWebViewSystemBrowserTakesOnlyWebAndMailLinks(t *testing.T) {
	for _, uri := range []string{
		"https://stripe.com/legal/consumer",
		"http://attacker.example/",
		"mailto:support@attacker.example",
	} {
		if !IsPayWebViewSystemBrowserUri(uri) {
			t.Errorf("the system browser does not take %s", uri)
		}
	}
	for _, uri := range []string{
		"",
		"file:///etc/passwd",
		"smb://192.0.2.1/share",
		"ms-settings:network",
		"bankapp://approve?ref=test",
		"urnetwork://pay/done",
		"javascript:alert(1)",
		"https:attacker.example",
		"https://",
		"https://attacker.example/a b",
	} {
		if IsPayWebViewSystemBrowserUri(uri) {
			t.Errorf("the system browser takes %q", uri)
		}
	}
}

func TestPayWebViewFramesOwnContentLoadsButNeverSpeaks(t *testing.T) {
	for _, uri := range []string{
		"data:text/html;base64,PHA+Y2hhbGxlbmdlPC9wPg==",
		"blob:https://acs.bank.example/0f0e0d0c-0b0a-4908-8706-050403020100",
	} {
		if got := PayWebViewNavigationFor(uri, PaySheetUrl, false); got != PayWebViewNavigationLoad {
			t.Errorf("a frame's own %s: %q, expected load", uri, got)
		}
		if got := PayWebViewNavigationFor(uri, PaySheetUrl, true); got != PayWebViewNavigationRefuse {
			t.Errorf("a link to %s: %q, expected refuse", uri, got)
		}
		// a document with no origin of its own never hands back or speaks
		if IsPayWebViewMessageSource(uri) {
			t.Errorf("a message from %s counts", uri)
		}
		if got := PayWebViewNavigationFor(PaySheetReturnLink, uri, false); got != PayWebViewNavigationRefuse {
			t.Errorf("a return from %s: %q, expected refuse", uri, got)
		}
	}
	if IsPayWebViewMessageSource("blob:https://ur.io/0f0e0d0c-0b0a-4908-8706-050403020100") {
		t.Error("a message from a blob document on the pay origin counts")
	}
}
