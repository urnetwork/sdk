//go:build !sidecar_page

package sdk

// A sign-in through the browser with the api's own client, shared by every
// app and by the providers that have no SDK every platform shares (Microsoft,
// oauth_microsoft.go, and X, oauth_x.go). No app carries the provider's client
// id: the app opens the api's start url in the system browser (a Custom Tab on
// Android, an authentication session on iOS and macOS, the default browser on
// Windows and Linux), the server sends the browser on to the provider with its
// own client, finishes the provider's code exchange with its secret, and hands
// an identity token back to the app's own scheme:
//
//	<scheme>://oauth/<provider>?state=<state>&id_token=<identity token>
//	<scheme>://oauth/<provider>?state=<state>&error=<message>
//
// The server picks the scheme from the `platform` claim inside the state
// (base64url JSON {"platform":<platform>,"token":<random>}, server
// oauthSchemes): `ur` on Android, `urnetwork` on iOS, macOS, Windows and
// Linux. Two checks make a return usable: the echoed state must be this
// attempt's (a stray or replayed return never starts a sign-in), and the
// identity token's `nonce` claim must be the attempt's (the token was issued
// for this attempt, not lifted from another sign-in). The token's signature,
// audience and identity are verified by the server when the app signs in with
// it (POST /auth/login) or adds it (POST /auth/add-auth).
//
// An attempt is safe for concurrent use; its values never change after it is
// made.

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// The platform claims of an attempt's state (server oauthSchemes).
const (
	OAuthPlatformAndroid = "android"
	OAuthPlatformIos     = "ios"
	OAuthPlatformMacos   = "macos"
	OAuthPlatformWindows = "windows"
	OAuthPlatformLinux   = "linux"
)

// The return url's host: <scheme>://oauth/<provider>
const browserSignInReturnHost = "oauth"

// The codes of a browser sign-in return that cannot be used, the start of the
// error's message ("<code>: <message>"), for every provider. An app words each
// itself. The MicrosoftSignInErrorCode* values are the same codes.
const (
	// the person backed out on the provider's page (access_denied)
	BrowserSignInErrorCodeCancelled = "cancelled"
	// the server has no sign-in configured for the provider yet
	BrowserSignInErrorCodeNotConfigured = "not_configured"
	// the provider or the server refused the sign-in; the message says why
	BrowserSignInErrorCodeFailed = "failed"
	// the return carries no identity token
	BrowserSignInErrorCodeNoToken = "no_token"
	// the identity token was not issued for this attempt
	BrowserSignInErrorCodeNonceMismatch = "nonce_mismatch"
	// the attempt waited longer than its timeout
	BrowserSignInErrorCodeExpired = "expired"
	// the url is not this attempt's return (a stray or replayed return): the
	// app ignores it and keeps waiting
	BrowserSignInErrorCodeNotThisAttempt = "not_this_attempt"
)

// One provider's browser sign-in: its return path and the api's start url.
type browserSignInProvider struct {
	// <scheme>://oauth/<returnName>
	returnName string
	// in the messages the app may show
	displayName string
	// the api's start url with the attempt's query; a literal per provider,
	// so the sdk's api urls stay checkable against the server's routes
	startUrl func(apiUrl string, query string) string
}

// Kept off the bound api: no app sets it, and gobind skips a time.Duration
// field, which the Android build's mobileexports check rejects.
type browserSignInSettings struct {
	// how long an attempt waits for its return before it is stale. The
	// server's authorization code and the provider's page outlive it; five
	// minutes is the Apple and Google browser flows' timeout.
	AttemptTimeout time.Duration
}

func defaultBrowserSignInSettings() *browserSignInSettings {
	return &browserSignInSettings{
		AttemptTimeout: 5 * time.Minute,
	}
}

// One attempt: its state and nonce, and where it returns.
type browserSignInAttempt struct {
	provider   *browserSignInProvider
	platform   string
	state      string
	nonce      string
	createTime time.Time
	settings   *browserSignInSettings
	now        func() time.Time
}

// The attempt's persisted form (Encode): what an app keeps when it may be
// stopped while the browser is open (Android), to finish the attempt when the
// return wakes it.
type browserSignInAttemptJson struct {
	Platform       string `json:"platform"`
	State          string `json:"state"`
	Nonce          string `json:"nonce"`
	CreateTimeUnix int64  `json:"create_time_unix"`
}

func newBrowserSignInAttempt(provider *browserSignInProvider, platform string, settings *browserSignInSettings, now func() time.Time) (*browserSignInAttempt, error) {
	platform = strings.ToLower(strings.TrimSpace(platform))
	if browserSignInReturnScheme(platform) == "" {
		return nil, fmt.Errorf("unknown sign-in platform %q", platform)
	}
	token, err := browserSignInRandomToken()
	if err != nil {
		return nil, err
	}
	nonce, err := browserSignInRandomToken()
	if err != nil {
		return nil, err
	}
	stateJson, err := json.Marshal(struct {
		// the key order is fixed: the server reads only the platform
		Platform string `json:"platform"`
		Token    string `json:"token"`
	}{
		Platform: platform,
		Token:    token,
	})
	if err != nil {
		return nil, err
	}
	return &browserSignInAttempt{
		provider:   provider,
		platform:   platform,
		state:      base64.RawURLEncoding.EncodeToString(stateJson),
		nonce:      nonce,
		createTime: now(),
		settings:   settings,
		now:        now,
	}, nil
}

// 32 random bytes, base64url without padding
func browserSignInRandomToken() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

// The scheme the server returns to for a platform claim, "" for an unknown
// platform.
func browserSignInReturnScheme(platform string) string {
	switch platform {
	case OAuthPlatformAndroid:
		return "ur"
	case OAuthPlatformIos, OAuthPlatformMacos, OAuthPlatformWindows, OAuthPlatformLinux:
		return "urnetwork"
	default:
		return ""
	}
}

func (self *browserSignInAttempt) encode() string {
	encoded, err := json.Marshal(&browserSignInAttemptJson{
		Platform:       self.platform,
		State:          self.state,
		Nonce:          self.nonce,
		CreateTimeUnix: self.createTime.Unix(),
	})
	if err != nil {
		return ""
	}
	return string(encoded)
}

func decodeBrowserSignInAttempt(provider *browserSignInProvider, encoded string, settings *browserSignInSettings, now func() time.Time) (*browserSignInAttempt, error) {
	var decoded browserSignInAttemptJson
	if err := json.Unmarshal([]byte(encoded), &decoded); err != nil {
		return nil, err
	}
	if browserSignInReturnScheme(decoded.Platform) == "" || decoded.State == "" || decoded.Nonce == "" {
		return nil, fmt.Errorf("not a %s sign-in attempt", provider.displayName)
	}
	return &browserSignInAttempt{
		provider:   provider,
		platform:   decoded.Platform,
		state:      decoded.State,
		nonce:      decoded.Nonce,
		createTime: time.Unix(decoded.CreateTimeUnix, 0),
		settings:   settings,
		now:        now,
	}, nil
}

func (self *browserSignInAttempt) returnScheme() string {
	return browserSignInReturnScheme(self.platform)
}

// "" without an api url
func (self *browserSignInAttempt) startUrl(apiUrl string) string {
	apiUrl = strings.TrimRight(strings.TrimSpace(apiUrl), "/")
	if !strings.HasPrefix(apiUrl, "https://") && !strings.HasPrefix(apiUrl, "http://") {
		return ""
	}
	query := url.Values{}
	query.Set("state", self.state)
	query.Set("nonce", self.nonce)
	return self.provider.startUrl(apiUrl, query.Encode())
}

// Whether a url is the provider's return, of any attempt.
func isBrowserSignInReturnUrl(provider *browserSignInProvider, returnUrl string) bool {
	parsed, err := url.Parse(strings.TrimSpace(returnUrl))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	return (scheme == "ur" || scheme == "urnetwork") &&
		strings.EqualFold(parsed.Host, browserSignInReturnHost) &&
		strings.EqualFold(strings.TrimRight(parsed.Path, "/"), "/"+provider.returnName)
}

// The values of this attempt's own return, in time. Otherwise the error's
// message starts with one of the BrowserSignInErrorCode* codes.
func (self *browserSignInAttempt) returned(returnUrl string) (url.Values, error) {
	if !isBrowserSignInReturnUrl(self.provider, returnUrl) {
		return nil, browserSignInError(BrowserSignInErrorCodeNotThisAttempt, fmt.Sprintf("not a %s sign-in return", self.provider.displayName))
	}
	parsed, err := url.Parse(strings.TrimSpace(returnUrl))
	if err != nil {
		return nil, browserSignInError(BrowserSignInErrorCodeNotThisAttempt, fmt.Sprintf("not a %s sign-in return", self.provider.displayName))
	}
	if !strings.EqualFold(parsed.Scheme, self.returnScheme()) {
		return nil, browserSignInError(BrowserSignInErrorCodeNotThisAttempt, "the return is for another app")
	}
	// the server builds the query with Go's url.Values.Encode, which writes a
	// space as "+"; ParseQuery reads it back
	params, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return nil, browserSignInError(BrowserSignInErrorCodeNotThisAttempt, "the return query is malformed")
	}
	if subtle.ConstantTimeCompare([]byte(params.Get("state")), []byte(self.state)) != 1 {
		return nil, browserSignInError(BrowserSignInErrorCodeNotThisAttempt, "the return is for another attempt")
	}
	if self.settings != nil && 0 < self.settings.AttemptTimeout && self.settings.AttemptTimeout < self.now().Sub(self.createTime) {
		return nil, browserSignInError(BrowserSignInErrorCodeExpired, "the sign-in took too long; try again")
	}
	return params, nil
}

// The identity token of a usable return. Otherwise the error's message starts
// with one of the BrowserSignInErrorCode* codes.
func (self *browserSignInAttempt) finish(returnUrl string) (string, error) {
	params, err := self.returned(returnUrl)
	if err != nil {
		return "", err
	}
	if providerError := strings.TrimSpace(params.Get("error")); providerError != "" {
		switch providerError {
		case "access_denied", "user_cancelled", "cancelled":
			return "", browserSignInError(BrowserSignInErrorCodeCancelled, "the sign-in was cancelled")
		case "not_configured":
			return "", browserSignInError(BrowserSignInErrorCodeNotConfigured, fmt.Sprintf("Sign in with %s is not available yet", self.provider.displayName))
		default:
			return "", browserSignInError(BrowserSignInErrorCodeFailed, providerError)
		}
	}
	idToken := strings.TrimSpace(params.Get("id_token"))
	if idToken == "" {
		return "", browserSignInError(BrowserSignInErrorCodeNoToken, fmt.Sprintf("%s did not return an identity token", self.provider.displayName))
	}
	nonce, ok := browserSignInTokenNonce(idToken)
	if !ok || subtle.ConstantTimeCompare([]byte(nonce), []byte(self.nonce)) != 1 {
		return "", browserSignInError(BrowserSignInErrorCodeNonceMismatch, "the identity token was not issued for this sign-in")
	}
	return idToken, nil
}

// The `nonce` claim of an identity token, read without verifying it (the
// server verifies the token).
func browserSignInTokenNonce(idToken string) (string, bool) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return "", false
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", false
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	var claims map[string]any
	if err := decoder.Decode(&claims); err != nil {
		return "", false
	}
	nonce, ok := claims["nonce"].(string)
	return nonce, ok && nonce != ""
}

func browserSignInError(code string, message string) error {
	return errors.New(code + ": " + message)
}

// The BrowserSignInErrorCode* code the message of a Finish error starts with,
// else "". The apps get the message from the bound error.
func BrowserSignInErrorCodeOf(errorMessage string) string {
	code, _, found := strings.Cut(errorMessage, ": ")
	if !found {
		return ""
	}
	switch code {
	case BrowserSignInErrorCodeCancelled,
		BrowserSignInErrorCodeNotConfigured,
		BrowserSignInErrorCodeFailed,
		BrowserSignInErrorCodeNoToken,
		BrowserSignInErrorCodeNonceMismatch,
		BrowserSignInErrorCodeExpired,
		BrowserSignInErrorCodeNotThisAttempt:
		return code
	default:
		return ""
	}
}
