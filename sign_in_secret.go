//go:build !sidecar_page

package sdk

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
)

// The secret of a sign-in with a provider. The api takes a provider's identity
// token (Google, Apple, Microsoft, X) once, and holds what it was first shown
// for to a random secret that comes with it (server model/sign_in_token_use.go):
// whoever reads the token on the way to the app can't go on with it. The app's
// requests with one token send one secret: the sign-in, the sign-up after it, the
// look whether a sign-up that lost its answer made the account, and the adding of
// the sign-in to an account.
//
// The secrets are in the memory of the process alone. None is ever written to a
// file, a log line or an error, or handed to the app. After a restart a token has
// a new one, which the server refuses if it saw the token before, and the person
// signs in again.

// The wire field of the secret.
const signInSecretField = "sign_in_secret"

// How many sign-ins keep their secret: far more than a person has open, each with
// up to an hour. The oldest goes first.
const signInSecretCountLimit = 64

// The nonce a sign-in makes from its secret, for a provider that signs the app's
// nonce into its token. The server computes the same (server
// session.SignInNonce): the token then needs its secret from the first request on.
const signInNoncePrefix = "ur1-"

func signInNonceForSecret(secret string) string {
	sum := sha256.Sum256([]byte("urnetwork sign-in nonce v1\x00" + secret))
	return signInNoncePrefix + base64.RawURLEncoding.EncodeToString(sum[:])
}

// The process's sign-ins with a provider. Safe for concurrent use.
var appSignInSecrets = newSignInSecrets()

// NewGoogleSignInNonce begins a sign-in with Google and returns the nonce to ask
// Google's own sign-in for (Android's Credential Manager, GoogleSignIn on iOS and
// macOS). The Api finds the sign-in's secret by the nonce in the token that comes
// back.
func NewGoogleSignInNonce() string {
	return appSignInSecrets.newNonce()
}

type signInSecrets struct {
	stateLock sync.Mutex
	// by "token " and the token's hash, or "nonce " and a nonce of ours
	secrets map[string]string
	// the keys of secrets, oldest first
	keys []string
	// a random secret; the real one outside tests
	newSecret func() (string, error)
}

func newSignInSecrets() *signInSecrets {
	return &signInSecrets{
		secrets:   map[string]string{},
		newSecret: browserSignInRandomToken,
	}
}

func (self *signInSecrets) newNonce() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	secret, err := self.newSecret()
	if err != nil {
		// a sign-in as from an app that sends no nonce
		return ""
	}
	nonce := signInNonceForSecret(secret)
	self.putWithLock("nonce "+nonce, secret)
	return nonce
}

// The secret of the token's sign-in, the same on every call. "" without a token.
func (self *signInSecrets) secretFor(authJwt string) string {
	if authJwt == "" {
		return ""
	}
	// as the server knows a token: by its signed part
	signedPart, nonce := authJwt, ""
	if parts := strings.Split(authJwt, "."); len(parts) == 3 {
		signedPart = parts[0] + "." + parts[1]
		nonce = signInTokenNonce(parts[1])
	}
	hash := sha256.Sum256([]byte(signedPart))
	key := "token " + string(hash[:])

	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if secret, ok := self.secrets[key]; ok {
		return secret
	}
	secret, ok := "", false
	if nonce != "" {
		secret, ok = self.secrets["nonce "+nonce]
	}
	if !ok {
		var err error
		if secret, err = self.newSecret(); err != nil {
			return ""
		}
	}
	self.putWithLock(key, secret)
	return secret
}

// Caller holds stateLock.
func (self *signInSecrets) putWithLock(key string, secret string) {
	self.secrets[key] = secret
	self.keys = append(self.keys, key)
	for signInSecretCountLimit < len(self.keys) {
		delete(self.secrets, self.keys[0])
		self.keys = self.keys[1:]
	}
}

// The `nonce` claim of a token's payload, "" for none. It is only looked up among
// the nonces of this process, so nothing here verifies the token.
func signInTokenNonce(payload string) string {
	claimsJson, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return ""
	}
	claims := map[string]any{}
	if err := json.Unmarshal(claimsJson, &claims); err != nil {
		return ""
	}
	nonce, _ := claims["nonce"].(string)
	return nonce
}

// A request's args with the secret of the token they carry. The args the app
// holds never get it.
type signInSecretArgs struct {
	args   any
	secret string
}

// The args to send for a request that carries authJwt: args themselves without a
// token.
func withSignInSecret(args any, authJwt string) any {
	secret := appSignInSecrets.secretFor(authJwt)
	if secret == "" {
		return args
	}
	return &signInSecretArgs{args: args, secret: secret}
}

func (self *signInSecretArgs) MarshalJSON() ([]byte, error) {
	argsJson, err := json.Marshal(self.args)
	if err != nil {
		return nil, err
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(argsJson, &fields); err != nil {
		return nil, err
	}
	if fields[signInSecretField], err = json.Marshal(self.secret); err != nil {
		return nil, err
	}
	// a map's keys are sorted, so the same request has the same body each time,
	// which its idempotency key is held to
	return json.Marshal(fields)
}

// Neither the args nor the secret in a formatted value.
func (self *signInSecretArgs) String() string {
	return "sign-in request"
}

func (self *signInSecretArgs) GoString() string {
	return self.String()
}
