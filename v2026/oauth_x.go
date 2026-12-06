package sdk

// Sign in with X through the browser, shared by every app (server GET
// /auth/x/start and GET /auth/x/callback), on the browser sign-in every such
// provider shares (oauth_browser_sign_in.go). X's OAuth 2.0 issues no identity
// token, so the server finishes X's code exchange (with PKCE and its client
// secret), reads the X account (its id, handle and the email X confirmed, if
// any), and hands back an identity token of its own, signed by the server and
// carrying the attempt's nonce:
//
//	<scheme>://oauth/x?state=<state>&id_token=<the server's identity token>
//	<scheme>://oauth/x?state=<state>&error=<message>
//
// The app checks the state and the nonce as for Microsoft, then signs in with
// the token through POST /auth/login (auth_jwt_type AuthJwtTypeX) or adds it
// through POST /auth/add-auth. A new account's network name is the X handle:
// the login result's NetworkName, which the sign-up's network name field
// starts with. An api lists X in GET /auth/sign-in-methods only once its X
// client is configured (sso_sign_in_methods.go); the apps show the button only
// then.

import (
	"fmt"
	"time"
)

// The auth_jwt_type of the server's X identity token (AuthLoginArgs.AuthJwtType,
// AddAuthArgs.AuthJwtType, NetworkCreateArgs.AuthJwtType).
const AuthJwtTypeX = "x"

var xBrowserSignInProvider = &browserSignInProvider{
	returnName:  "x",
	displayName: "X",
	startUrl: func(apiUrl string, query string) string {
		return fmt.Sprintf("%s/auth/x/start?%s", apiUrl, query)
	},
}

// One X sign-in attempt: its state and nonce, and where it returns.
type XSignInAttempt struct {
	attempt *browserSignInAttempt
}

// The server's identity token of a usable return, for POST /auth/login or
// POST /auth/add-auth with AuthJwtTypeX.
type XSignInResult struct {
	IdToken string
}

// A new attempt for the platform, one of the OAuthPlatform* values.
func NewXSignInAttempt(platform string) (*XSignInAttempt, error) {
	return newXSignInAttempt(platform, defaultBrowserSignInSettings(), time.Now)
}

func newXSignInAttempt(platform string, settings *browserSignInSettings, now func() time.Time) (*XSignInAttempt, error) {
	attempt, err := newBrowserSignInAttempt(xBrowserSignInProvider, platform, settings, now)
	if err != nil {
		return nil, err
	}
	return &XSignInAttempt{attempt: attempt}, nil
}

// The attempt in its persisted form (DecodeXSignInAttempt).
func (self *XSignInAttempt) Encode() string {
	return self.attempt.encode()
}

// The attempt an app persisted with Encode.
func DecodeXSignInAttempt(encoded string) (*XSignInAttempt, error) {
	return decodeXSignInAttempt(encoded, defaultBrowserSignInSettings(), time.Now)
}

func decodeXSignInAttempt(encoded string, settings *browserSignInSettings, now func() time.Time) (*XSignInAttempt, error) {
	attempt, err := decodeBrowserSignInAttempt(xBrowserSignInProvider, encoded, settings, now)
	if err != nil {
		return nil, err
	}
	return &XSignInAttempt{attempt: attempt}, nil
}

func (self *XSignInAttempt) GetState() string {
	return self.attempt.state
}

func (self *XSignInAttempt) GetNonce() string {
	return self.attempt.nonce
}

// The scheme the attempt returns to ("ur" or "urnetwork"), for the apps that
// tell their browser session which scheme ends it.
func (self *XSignInAttempt) GetReturnScheme() string {
	return self.attempt.returnScheme()
}

// The url the app opens in the browser: the api's start endpoint with the
// attempt's state and nonce. "" without an api url.
func (self *XSignInAttempt) StartUrl(apiUrl string) string {
	return self.attempt.startUrl(apiUrl)
}

// Whether a url the app was opened with is an X sign-in return, of any
// attempt. An app routes such a url to its attempt (Finish), and ignores it
// when none is waiting.
func IsXSignInReturnUrl(returnUrl string) bool {
	return isBrowserSignInReturnUrl(xBrowserSignInProvider, returnUrl)
}

// Finishes the attempt with the url the browser returned. A usable return
// gives the server's identity token. Otherwise the error's message starts with
// one of the BrowserSignInErrorCode* codes (BrowserSignInErrorCodeOf); for
// BrowserSignInErrorCodeNotThisAttempt the app keeps waiting for its own
// return.
func (self *XSignInAttempt) Finish(returnUrl string) (*XSignInResult, error) {
	idToken, err := self.attempt.finish(returnUrl)
	if err != nil {
		return nil, err
	}
	return &XSignInResult{
		IdToken: idToken,
	}, nil
}
