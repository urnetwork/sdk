package sdk

// Sign in with Microsoft through the browser, shared by every app (server GET
// /auth/microsoft/start and GET /auth/microsoft/callback), on the browser
// sign-in every such provider shares (oauth_browser_sign_in.go): the app opens
// the start url, and the server's callback hands Microsoft's identity token
// back to
//
//	<scheme>://oauth/microsoft?state=<state>&id_token=<identity token>
//	<scheme>://oauth/microsoft?state=<state>&error=<message>
//
// The app signs in with the token through POST /auth/login (auth_jwt_type
// AuthJwtTypeMicrosoft) or adds it through POST /auth/add-auth. An api lists
// Microsoft in GET /auth/sign-in-methods only once its Microsoft client is
// configured (sso_sign_in_methods.go); the apps show the button only then.

import (
	"fmt"
	"time"
)

// The auth_jwt_type of a Microsoft identity token (AuthLoginArgs.AuthJwtType,
// AddAuthArgs.AuthJwtType, NetworkCreateArgs.AuthJwtType).
const AuthJwtTypeMicrosoft = "microsoft"

// The codes of a Microsoft sign-in return that cannot be used: the
// BrowserSignInErrorCode* codes, kept under these names for the apps that
// read them.
const (
	MicrosoftSignInErrorCodeCancelled      = BrowserSignInErrorCodeCancelled
	MicrosoftSignInErrorCodeNotConfigured  = BrowserSignInErrorCodeNotConfigured
	MicrosoftSignInErrorCodeFailed         = BrowserSignInErrorCodeFailed
	MicrosoftSignInErrorCodeNoToken        = BrowserSignInErrorCodeNoToken
	MicrosoftSignInErrorCodeNonceMismatch  = BrowserSignInErrorCodeNonceMismatch
	MicrosoftSignInErrorCodeExpired        = BrowserSignInErrorCodeExpired
	MicrosoftSignInErrorCodeNotThisAttempt = BrowserSignInErrorCodeNotThisAttempt
)

var microsoftBrowserSignInProvider = &browserSignInProvider{
	returnName:  "microsoft",
	displayName: "Microsoft",
	startUrl: func(apiUrl string, query string) string {
		return fmt.Sprintf("%s/auth/microsoft/start?%s", apiUrl, query)
	},
}

type microsoftSignInSettings = browserSignInSettings

func defaultMicrosoftSignInSettings() *microsoftSignInSettings {
	return defaultBrowserSignInSettings()
}

// One Microsoft sign-in attempt: its state and nonce, and where it returns.
type MicrosoftSignInAttempt struct {
	attempt *browserSignInAttempt
}

// The identity token of a usable return, for POST /auth/login or POST
// /auth/add-auth with AuthJwtTypeMicrosoft.
type MicrosoftSignInResult struct {
	IdToken string
}

// A new attempt for the platform, one of the OAuthPlatform* values.
func NewMicrosoftSignInAttempt(platform string) (*MicrosoftSignInAttempt, error) {
	return newMicrosoftSignInAttempt(platform, defaultMicrosoftSignInSettings(), time.Now)
}

func newMicrosoftSignInAttempt(platform string, settings *microsoftSignInSettings, now func() time.Time) (*MicrosoftSignInAttempt, error) {
	attempt, err := newBrowserSignInAttempt(microsoftBrowserSignInProvider, platform, settings, now)
	if err != nil {
		return nil, err
	}
	return &MicrosoftSignInAttempt{attempt: attempt}, nil
}

// The attempt in its persisted form (DecodeMicrosoftSignInAttempt).
func (self *MicrosoftSignInAttempt) Encode() string {
	return self.attempt.encode()
}

// The attempt an app persisted with Encode.
func DecodeMicrosoftSignInAttempt(encoded string) (*MicrosoftSignInAttempt, error) {
	return decodeMicrosoftSignInAttempt(encoded, defaultMicrosoftSignInSettings(), time.Now)
}

func decodeMicrosoftSignInAttempt(encoded string, settings *microsoftSignInSettings, now func() time.Time) (*MicrosoftSignInAttempt, error) {
	attempt, err := decodeBrowserSignInAttempt(microsoftBrowserSignInProvider, encoded, settings, now)
	if err != nil {
		return nil, err
	}
	return &MicrosoftSignInAttempt{attempt: attempt}, nil
}

func (self *MicrosoftSignInAttempt) GetState() string {
	return self.attempt.state
}

func (self *MicrosoftSignInAttempt) GetNonce() string {
	return self.attempt.nonce
}

// The scheme the attempt returns to ("ur" or "urnetwork"), for the apps that
// tell their browser session which scheme ends it.
func (self *MicrosoftSignInAttempt) GetReturnScheme() string {
	return self.attempt.returnScheme()
}

// The url the app opens in the browser: the api's start endpoint with the
// attempt's state and nonce. "" without an api url.
func (self *MicrosoftSignInAttempt) StartUrl(apiUrl string) string {
	return self.attempt.startUrl(apiUrl)
}

// Whether a url the app was opened with is a Microsoft sign-in return, of any
// attempt. An app routes such a url to its attempt (Finish), and ignores it
// when none is waiting.
func IsMicrosoftSignInReturnUrl(returnUrl string) bool {
	return isBrowserSignInReturnUrl(microsoftBrowserSignInProvider, returnUrl)
}

// Finishes the attempt with the url the browser returned. A usable return
// gives the identity token. Otherwise the error's message starts with one of
// the MicrosoftSignInErrorCode* codes; for MicrosoftSignInErrorCodeNotThisAttempt
// the app keeps waiting for its own return.
func (self *MicrosoftSignInAttempt) Finish(returnUrl string) (*MicrosoftSignInResult, error) {
	idToken, err := self.attempt.finish(returnUrl)
	if err != nil {
		return nil, err
	}
	return &MicrosoftSignInResult{
		IdToken: idToken,
	}, nil
}

// The MicrosoftSignInErrorCode* code the message of an error of Finish starts
// with, else "". The apps get the message from the bound error.
func MicrosoftSignInErrorCodeOf(errorMessage string) string {
	return BrowserSignInErrorCodeOf(errorMessage)
}
