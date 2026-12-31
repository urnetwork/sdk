package sdk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// a provider's token of synthetic claims and no signature
func testingSignInToken(t testing.TB, claims map[string]any) string {
	t.Helper()
	claimsJson, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return "e30." + base64.RawURLEncoding.EncodeToString(claimsJson) + ".c2lnbmF0dXJl"
}

// The server makes the same nonce (server session/sign_in_token_test.go has the
// pair).
func TestSignInNonceIsTheServers(t *testing.T) {
	if got, want := signInNonceForSecret("synthetic-sign-in-secret"), "ur1-MqZ0ZgUDplE3rK33iRrJyysd7BpbZptJKOb2E6h1kuE"; got != want {
		t.Fatalf("nonce %q, want %q", got, want)
	}
}

// One secret for one token, however its signature is written, another for each
// other token, and the one the nonce was made from where the token has the nonce.
func TestSignInSecretsBelongToOneSignIn(t *testing.T) {
	secrets := newSignInSecrets()
	first := testingSignInToken(t, map[string]any{"jti": "first"})
	secret := secrets.secretFor(first)
	if decoded, err := base64.RawURLEncoding.DecodeString(secret); err != nil || len(decoded) != 32 {
		t.Fatalf("a secret of %d bytes, %v", len(decoded), err)
	}
	if secrets.secretFor(first) != secret || secrets.secretFor(first+"x") != secret {
		t.Fatal("one token has two secrets")
	}
	if secrets.secretFor(testingSignInToken(t, map[string]any{"jti": "second"})) == secret {
		t.Fatal("two tokens have one secret")
	}
	if got := secrets.secretFor(""); got != "" {
		t.Fatal("no token has a secret")
	}

	nonce := secrets.newNonce()
	withNonce := testingSignInToken(t, map[string]any{"nonce": nonce})
	if secret := secrets.secretFor(withNonce); signInNonceForSecret(secret) != nonce || secrets.secretFor(withNonce) != secret {
		t.Fatal("the token's secret isn't the one its nonce was made from")
	}
	if secret := secrets.secretFor(testingSignInToken(t, map[string]any{"nonce": "another app's"})); secret == "" || signInNonceForSecret(secret) == nonce {
		t.Fatal("a token with another nonce has no secret of its own")
	}
	if secrets.newNonce() == nonce {
		t.Fatal("two sign-ins have one nonce")
	}
}

// The oldest secrets go first, and the store never grows past its limit.
func TestSignInSecretsAreBounded(t *testing.T) {
	secrets := newSignInSecrets()
	token := func(i int) string {
		return testingSignInToken(t, map[string]any{"jti": fmt.Sprint(i)})
	}
	first := secrets.secretFor(token(0))
	var last string
	for i := 1; i <= signInSecretCountLimit; i += 1 {
		last = secrets.secretFor(token(i))
	}
	if len(secrets.secrets) != signInSecretCountLimit || len(secrets.keys) != signInSecretCountLimit {
		t.Fatalf("%d secrets by %d keys, want %d", len(secrets.secrets), len(secrets.keys), signInSecretCountLimit)
	}
	if secrets.secretFor(token(signInSecretCountLimit)) != last {
		t.Fatal("the newest secret is gone")
	}
	if secrets.secretFor(token(0)) == first {
		t.Fatal("the oldest secret is still there")
	}
}

// The sign-in, the sign-up, the look after it and an added sign-in send the
// token's one secret, the args the app holds don't get it, and a request without a
// token sends none.
func TestApiSendsTheSignInSecretWithTheToken(t *testing.T) {
	api, body := newMailLocaleApi(t)
	token := testingSignInToken(t, map[string]any{"nonce": NewGoogleSignInNonce(), "jti": t.Name()})
	nonce := signInTokenNonce(strings.Split(token, ".")[1])

	loginArgs := &AuthLoginArgs{AuthJwt: token, AuthJwtType: "google"}
	createArgs := &NetworkCreateArgs{AuthJwt: token, AuthJwtType: "google", NetworkName: "synthetic", Terms: true}
	addArgs := &AddAuthArgs{AuthJwt: token, AuthJwtType: "google"}
	login := func(args *AuthLoginArgs) {
		awaitResult(t, func(callback connect.ApiCallback[*AuthLoginResult]) { api.AuthLogin(args, callback) })
	}
	create := func(args *NetworkCreateArgs) {
		awaitResult(t, func(callback connect.ApiCallback[*NetworkCreateResult]) { api.NetworkCreate(args, callback) })
	}
	add := func(args *AddAuthArgs) {
		awaitResult(t, func(callback connect.ApiCallback[*AddAuthResult]) { api.AddAuth(args, callback) })
	}
	requireSecret := func(route string) {
		t.Helper()
		sent := body(route)
		secret, _ := sent[signInSecretField].(string)
		if signInNonceForSecret(secret) != nonce || sent["auth_jwt"] != token || sent["auth_jwt_type"] != "google" {
			t.Fatalf("%s sent the fields %v without the token's secret", route, len(sent))
		}
	}

	login(loginArgs)
	requireSecret("/auth/login")
	create(createArgs)
	requireSecret("/auth/network-create")
	if sent := body("/auth/network-create"); sent["network_name"] != "synthetic" || sent["terms"] != true || sent["product_updates"] != true {
		t.Fatalf("the sign-up lost fields: %v", len(sent))
	}
	login(loginArgs)
	requireSecret("/auth/login")
	// a sign-in is added to an account, so only with its network's credential
	api.SetByJwt(credentialTestNetworkJwt(t, connect.NewId().String()))
	add(addArgs)
	requireSecret("/auth/add-auth")
	for _, args := range []any{loginArgs, createArgs, addArgs} {
		argsJson, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(argsJson), signInSecretField) {
			t.Fatalf("%T got the secret", args)
		}
	}

	login(&AuthLoginArgs{UserAuth: "person@example.com"})
	create(&NetworkCreateArgs{UserAuth: "person@example.com", Password: "synthetic-password", NetworkName: "synthetic", Terms: true})
	add(&AddAuthArgs{UserAuth: "person@example.com", Password: "synthetic-password"})
	for _, route := range []string{"/auth/login", "/auth/network-create", "/auth/add-auth"} {
		if _, sent := body(route)[signInSecretField]; sent {
			t.Fatalf("%s sent a secret without a token", route)
		}
	}
}

// A sign-up sent again after a lost answer is the same request to the byte: the
// server holds its key to that.
func TestSignInSecretKeepsARequestTheSame(t *testing.T) {
	var stateLock sync.Mutex
	var bodies []string
	api := newApi(t.Context(), nil, "https://secret.example")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), testingScaled(5*time.Second))
		defer cancel()
		if err := api.CloseAndWait(ctx); err != nil {
			t.Error(err)
		}
	}()
	api.setHttpPostRaw(func(_ context.Context, _ string, body []byte, _ string) ([]byte, error) {
		stateLock.Lock()
		defer stateLock.Unlock()
		bodies = append(bodies, string(body))
		return []byte("{}"), nil
	})
	args := func() *NetworkCreateArgs {
		return &NetworkCreateArgs{AuthJwt: testingSignInToken(t, map[string]any{"jti": t.Name()}), AuthJwtType: "apple", NetworkName: "synthetic", Terms: true}
	}
	for range 2 {
		awaitResult(t, func(callback connect.ApiCallback[*NetworkCreateResult]) { api.NetworkCreate(args(), callback) })
	}
	stateLock.Lock()
	defer stateLock.Unlock()
	if len(bodies) != 2 || bodies[0] != bodies[1] || !strings.Contains(bodies[0], signInSecretField) {
		t.Fatalf("%d requests, not one body", len(bodies))
	}
}

// A formatted request says nothing of its token or secret.
func TestSignInSecretIsNotFormatted(t *testing.T) {
	token := testingSignInToken(t, map[string]any{"jti": t.Name()})
	args := withSignInSecret(&AuthLoginArgs{AuthJwt: token, AuthJwtType: "x"}, token)
	secret := appSignInSecrets.secretFor(token)
	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
		if line := fmt.Sprintf(format, args); strings.Contains(line, secret) || strings.Contains(line, token) {
			t.Errorf("%s shows the request", format)
		}
	}
}
