//go:build !sidecar_page

package sdk

// Sign in through a Team's own identity provider, shared by every app (server
// POST /auth/sso-discover, GET /auth/sso/callback and POST /auth/sso-sign-in),
// on the browser sign-in that the other providers share
// (oauth_browser_sign_in.go). There is no start url to build: the server names
// the provider's page once it knows the domain of the person's address, and
// keeps the provider's own flow to itself. The browser comes back to the app's
// scheme with a code in place of an identity token:
//
//	<scheme>://oauth/sso?state=<state>&code=<code>
//	<scheme>://oauth/sso?state=<state>&error=<a TeamLoginError* value>
//
// The code is good once and with this attempt's verifier alone (PKCE S256),
// which never leaves the app before the code is redeemed, so a return that
// another app catches signs nobody in. team_login_view_controller.go does the
// whole of it; an app opens the page and hands over the return.

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"time"
)

var teamBrowserSignInProvider = &browserSignInProvider{
	returnName:  "sso",
	displayName: "your Team",
}

// Of the server's flow: 10 min from the discovery to the return.
func defaultTeamSignInAttemptSettings() *browserSignInSettings {
	return &browserSignInSettings{
		AttemptTimeout: 10 * time.Minute,
	}
}

// One attempt. Its nonce is the PKCE verifier: 43 characters of base64url.
type teamSignInAttempt struct {
	*browserSignInAttempt
}

func newTeamSignInAttempt(platform string, settings *browserSignInSettings, now func() time.Time) (*teamSignInAttempt, error) {
	attempt, err := newBrowserSignInAttempt(teamBrowserSignInProvider, platform, settings, now)
	if err != nil {
		return nil, err
	}
	return &teamSignInAttempt{browserSignInAttempt: attempt}, nil
}

func decodeTeamSignInAttempt(encoded string, settings *browserSignInSettings, now func() time.Time) (*teamSignInAttempt, error) {
	attempt, err := decodeBrowserSignInAttempt(teamBrowserSignInProvider, encoded, settings, now)
	if err != nil {
		return nil, err
	}
	return &teamSignInAttempt{browserSignInAttempt: attempt}, nil
}

func (self *teamSignInAttempt) verifier() string {
	return self.nonce
}

func (self *teamSignInAttempt) challenge() string {
	digest := sha256.Sum256([]byte(self.nonce))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

// The code of this attempt's return, or the error the server returned in its
// place. err is a BrowserSignInErrorCode* one, not_this_attempt for a return
// that the app ignores.
func (self *teamSignInAttempt) finish(returnUrl string) (code string, serverError string, err error) {
	params, err := self.returned(returnUrl)
	if err != nil {
		return "", "", err
	}
	if serverError := strings.TrimSpace(params.Get("error")); serverError != "" {
		return "", serverError, nil
	}
	code = strings.TrimSpace(params.Get("code"))
	if code == "" {
		return "", "", browserSignInError(BrowserSignInErrorCodeNoToken, "the return has no code")
	}
	return code, "", nil
}

// Whether a url the app was opened with is the return of a sign-in through a
// Team's provider, of any attempt.
func IsTeamSignInReturnUrl(returnUrl string) bool {
	return isBrowserSignInReturnUrl(teamBrowserSignInProvider, returnUrl)
}
