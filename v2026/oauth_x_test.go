// The X browser sign-in attempt (oauth_x.go), on the browser sign-in Microsoft
// shares: the start url the server reads, and the checks that make a return
// usable. Pure, with an injected clock.
package sdk

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func newXTestAttempt(t *testing.T, platform string) (*XSignInAttempt, *microsoftTestClock) {
	t.Helper()
	clock := &microsoftTestClock{now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
	attempt, err := newXSignInAttempt(platform, defaultBrowserSignInSettings(), clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	return attempt, clock
}

func xTestReturnUrl(scheme string, values url.Values) string {
	return scheme + "://oauth/x?" + values.Encode()
}

func TestXSignInAttemptStartUrl(t *testing.T) {
	attempt, _ := newXTestAttempt(t, "ios")
	startUrl := attempt.StartUrl("https://api.bringyour.com/")
	parsed, err := url.Parse(startUrl)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme+"://"+parsed.Host+parsed.Path != "https://api.bringyour.com/auth/x/start" {
		t.Fatalf("start url %q", startUrl)
	}
	if parsed.Query().Get("state") != attempt.GetState() || parsed.Query().Get("nonce") != attempt.GetNonce() {
		t.Fatalf("start url %q does not carry the attempt", startUrl)
	}
	if attempt.GetReturnScheme() != "urnetwork" {
		t.Fatalf("return scheme %q", attempt.GetReturnScheme())
	}
	android, _ := newXTestAttempt(t, "android")
	if android.GetReturnScheme() != "ur" {
		t.Fatalf("android return scheme %q", android.GetReturnScheme())
	}
	if attempt.StartUrl("not a url") != "" {
		t.Fatal("a start url without an api url")
	}
}

func TestXSignInAttemptFinishes(t *testing.T) {
	attempt, _ := newXTestAttempt(t, "windows")
	idToken := microsoftTestIdToken(t, map[string]any{"nonce": attempt.GetNonce(), "sub": "1234"})
	result, err := attempt.Finish(xTestReturnUrl("urnetwork", url.Values{"state": {attempt.GetState()}, "id_token": {idToken}}))
	if err != nil {
		t.Fatal(err)
	}
	if result.IdToken != idToken {
		t.Fatalf("id token %q", result.IdToken)
	}
}

// An X attempt never takes a Microsoft return, nor the other way around, and
// each provider's return url is its own.
func TestXAndMicrosoftReturnsAreSeparate(t *testing.T) {
	xAttempt, _ := newXTestAttempt(t, "linux")
	microsoftAttempt, _ := newMicrosoftTestAttempt(t, "linux")

	xReturn := xTestReturnUrl("urnetwork", url.Values{"state": {xAttempt.GetState()}, "id_token": {microsoftTestIdToken(t, map[string]any{"nonce": xAttempt.GetNonce()})}})
	microsoftReturn := microsoftTestReturnUrl("urnetwork", url.Values{"state": {microsoftAttempt.GetState()}, "id_token": {microsoftTestIdToken(t, map[string]any{"nonce": microsoftAttempt.GetNonce()})}})

	if !IsXSignInReturnUrl(xReturn) || IsXSignInReturnUrl(microsoftReturn) {
		t.Fatal("IsXSignInReturnUrl confuses the providers")
	}
	if !IsMicrosoftSignInReturnUrl(microsoftReturn) || IsMicrosoftSignInReturnUrl(xReturn) {
		t.Fatal("IsMicrosoftSignInReturnUrl confuses the providers")
	}
	if _, err := xAttempt.Finish(microsoftReturn); err == nil || BrowserSignInErrorCodeOf(err.Error()) != BrowserSignInErrorCodeNotThisAttempt {
		t.Fatalf("x attempt with a Microsoft return: %v", err)
	}
	if _, err := microsoftAttempt.Finish(xReturn); err == nil || MicrosoftSignInErrorCodeOf(err.Error()) != MicrosoftSignInErrorCodeNotThisAttempt {
		t.Fatalf("Microsoft attempt with an X return: %v", err)
	}
}

func TestXSignInAttemptRefusesUnusableReturns(t *testing.T) {
	attempt, clock := newXTestAttempt(t, "macos")
	state := attempt.GetState()
	for _, c := range []struct {
		name      string
		returnUrl string
		code      string
	}{
		{"another attempt", xTestReturnUrl("urnetwork", url.Values{"state": {"other"}, "id_token": {"a.b.c"}}), BrowserSignInErrorCodeNotThisAttempt},
		{"another app", xTestReturnUrl("ur", url.Values{"state": {state}, "id_token": {"a.b.c"}}), BrowserSignInErrorCodeNotThisAttempt},
		{"cancelled", xTestReturnUrl("urnetwork", url.Values{"state": {state}, "error": {"access_denied"}}), BrowserSignInErrorCodeCancelled},
		{"not configured", xTestReturnUrl("urnetwork", url.Values{"state": {state}, "error": {"not_configured"}}), BrowserSignInErrorCodeNotConfigured},
		{"refused", xTestReturnUrl("urnetwork", url.Values{"state": {state}, "error": {"X rejected the sign-in: invalid_request."}}), BrowserSignInErrorCodeFailed},
		{"no token", xTestReturnUrl("urnetwork", url.Values{"state": {state}}), BrowserSignInErrorCodeNoToken},
		{"another nonce", xTestReturnUrl("urnetwork", url.Values{"state": {state}, "id_token": {microsoftTestIdToken(t, map[string]any{"nonce": "other"})}}), BrowserSignInErrorCodeNonceMismatch},
	} {
		_, err := attempt.Finish(c.returnUrl)
		if err == nil || BrowserSignInErrorCodeOf(err.Error()) != c.code {
			t.Errorf("%s: %v, want %s", c.name, err, c.code)
		}
	}
	if _, err := attempt.Finish(xTestReturnUrl("urnetwork", url.Values{"state": {state}, "error": {"not_configured"}})); err == nil || !strings.Contains(err.Error(), "Sign in with X") {
		t.Errorf("not configured names the provider: %v", err)
	}
	clock.now = clock.now.Add(5*time.Minute + time.Second)
	if _, err := attempt.Finish(xTestReturnUrl("urnetwork", url.Values{"state": {state}, "id_token": {microsoftTestIdToken(t, map[string]any{"nonce": attempt.GetNonce()})}})); err == nil || BrowserSignInErrorCodeOf(err.Error()) != BrowserSignInErrorCodeExpired {
		t.Errorf("stale: %v", err)
	}
}

func TestXSignInAttemptEncodeDecode(t *testing.T) {
	attempt, clock := newXTestAttempt(t, "android")
	decoded, err := decodeXSignInAttempt(attempt.Encode(), defaultBrowserSignInSettings(), clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.GetState() != attempt.GetState() || decoded.GetNonce() != attempt.GetNonce() || decoded.GetReturnScheme() != "ur" {
		t.Fatal("the decoded attempt differs")
	}
	idToken := microsoftTestIdToken(t, map[string]any{"nonce": attempt.GetNonce()})
	if _, err := decoded.Finish(xTestReturnUrl("ur", url.Values{"state": {attempt.GetState()}, "id_token": {idToken}})); err != nil {
		t.Fatal(err)
	}
}
