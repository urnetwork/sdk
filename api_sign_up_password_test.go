package sdk

// The password of a sign-up goes with its code (api_sign_up_password.go), so a
// person who signs up on Wi-Fi and enters the code on mobile data keeps it. No
// app sent it, and the server retired it without the app saying so.

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

const (
	testingSignUpPasswordUserAuth = "person@example.com"
	testingSignUpPassword         = "synthetic-sign-up-password"
)

// An Api over a stand-in for the server. answers has the answer of each route,
// and the password each request to /auth/verify carried is kept, nil for a
// request without the field.
type testingSignUpPasswordApi struct {
	*Api
	t *testing.T

	stateLock       sync.Mutex
	answers         map[string]string
	verifyPasswords []*string
}

func newTestingSignUpPasswordApi(t *testing.T) *testingSignUpPasswordApi {
	t.Helper()
	const apiUrl = "https://sign-up-password.example"
	self := &testingSignUpPasswordApi{
		Api: newApi(t.Context(), nil, apiUrl),
		t:   t,
		answers: map[string]string{
			"/auth/network-create":      `{"network":{"network_name":"synthetic"},"verification_required":{"user_auth":"person@example.com"}}`,
			"/auth/login-with-password": `{"network":{"name":"synthetic"},"verification_required":{"user_auth":"person@example.com"}}`,
			"/auth/verify":              `{"error":{"message":"Invalid code."}}`,
		},
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testingScaled(5*time.Second))
		defer cancel()
		if err := self.CloseAndWait(ctx); err != nil {
			t.Errorf("close the api: %v", err)
		}
	})
	self.setHttpPostRaw(func(_ context.Context, requestUrl string, body []byte, _ string) ([]byte, error) {
		route := strings.TrimPrefix(requestUrl, apiUrl)
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if route == "/auth/verify" {
			var args struct {
				Password *string `json:"password"`
			}
			if err := json.Unmarshal(body, &args); err != nil {
				t.Errorf("verify body: %v", err)
			}
			self.verifyPasswords = append(self.verifyPasswords, args.Password)
		}
		return []byte(self.answers[route]), nil
	})
	return self
}

func (self *testingSignUpPasswordApi) answer(route string, answer string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answers[route] = answer
}

func (self *testingSignUpPasswordApi) signUp() {
	self.t.Helper()
	awaitResult(self.t, func(callback connect.ApiCallback[*NetworkCreateResult]) {
		self.NetworkCreate(&NetworkCreateArgs{UserAuth: testingSignUpPasswordUserAuth, Password: testingSignUpPassword, Terms: true}, callback)
	})
}

// Enters a code for userAuth, and returns the password that went with it, ""
// for a request without the field.
func (self *testingSignUpPasswordApi) verify(userAuth string) string {
	self.t.Helper()
	args := &AuthVerifyArgs{UserAuth: userAuth, VerifyCode: "123456"}
	awaitResult(self.t, func(callback connect.ApiCallback[*AuthVerifyResult]) {
		self.AuthVerify(args, callback)
	})
	if args.Password != "" {
		self.t.Errorf("the app's own args carry the password")
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	password := self.verifyPasswords[len(self.verifyPasswords)-1]
	if password == nil {
		return ""
	}
	return *password
}

func (self *testingSignUpPasswordApi) requireVerify(step string, userAuth string, want string) {
	self.t.Helper()
	if password := self.verify(userAuth); password != want {
		self.t.Fatalf("%s: the password with the code is %q, want %q", step, password, want)
	}
}

// Sent with the code of its sign-up, again after a mistyped code, and gone with
// the answer that signs the person in.
func TestSignUpPasswordGoesWithItsCodeAndThenIsGone(t *testing.T) {
	api := newTestingSignUpPasswordApi(t)
	api.requireVerify("before a sign-up", testingSignUpPasswordUserAuth, "")
	api.signUp()
	api.requireVerify("a mistyped code", testingSignUpPasswordUserAuth, testingSignUpPassword)
	api.answer("/auth/verify", `{"network":{"by_jwt":"synthetic-jwt"}}`)
	api.requireVerify("the right code", " Person@Example.com ", testingSignUpPassword)
	api.requireVerify("after the sign-in", testingSignUpPasswordUserAuth, "")
}

// A password sign-in to a sign-up that was never verified asks for the same
// code, and its password goes with it.
func TestPasswordSignInToAnUnverifiedSignUpSendsItsPassword(t *testing.T) {
	api := newTestingSignUpPasswordApi(t)
	awaitResult(t, func(callback connect.ApiCallback[*AuthLoginWithPasswordResult]) {
		api.AuthLoginWithPassword(&AuthLoginWithPasswordArgs{UserAuth: testingSignUpPasswordUserAuth, Password: testingSignUpPassword}, callback)
	})
	api.requireVerify("the sign-in's code", testingSignUpPasswordUserAuth, testingSignUpPassword)
}

// Nothing goes with a code for another address, after the person left the step,
// once somebody is signed in, or once the code has died.
func TestSignUpPasswordIsSentToNothingElse(t *testing.T) {
	for _, c := range []struct {
		name     string
		userAuth string
		after    func(api *testingSignUpPasswordApi)
	}{
		{"another address", "added@example.com", func(api *testingSignUpPasswordApi) {}},
		{"the person left the step", testingSignUpPasswordUserAuth, func(api *testingSignUpPasswordApi) {
			api.DropSignUpPassword()
		}},
		{"signed in another way", testingSignUpPasswordUserAuth, func(api *testingSignUpPasswordApi) {
			api.SetByJwt("synthetic-jwt")
		}},
		{"the code has died", testingSignUpPasswordUserAuth, func(api *testingSignUpPasswordApi) {
			timeout := defaultApiSignUpPasswordSettings().KeepTimeout
			api.signUpPassword.now = func() time.Time {
				return time.Now().Add(timeout)
			}
		}},
		{"a sign-up that asks for no code", testingSignUpPasswordUserAuth, func(api *testingSignUpPasswordApi) {
			api.answer("/auth/network-create", `{"error":{"message":"Network name not available."}}`)
			api.signUp()
		}},
	} {
		api := newTestingSignUpPasswordApi(t)
		api.signUp()
		c.after(api)
		api.requireVerify(c.name, c.userAuth, "")
	}
}

// The answer of a sign-up the person already left keeps nothing.
func TestSignUpPasswordOfASignUpThatWasLeftIsNotKept(t *testing.T) {
	password := newApiSignUpPassword(defaultApiSignUpPasswordSettings())
	generation := password.begin()
	password.drop()
	password.keep(generation, testingSignUpPassword, testingSignUpPasswordUserAuth)
	if kept := password.passwordFor(testingSignUpPasswordUserAuth); kept != "" {
		t.Fatalf("a password was kept for a sign-up that was left")
	}
}

// What the server says of a retired password reaches the app.
func TestVerifyResultSaysThePasswordWasRetired(t *testing.T) {
	api := newTestingSignUpPasswordApi(t)
	for answer, want := range map[string]bool{
		`{"network":{"by_jwt":"synthetic-jwt"},"password_retired":true}`: true,
		`{"network":{"by_jwt":"synthetic-jwt"}}`:                         false,
	} {
		api.answer("/auth/verify", answer)
		done := make(chan *AuthVerifyResult, 1)
		api.AuthVerify(&AuthVerifyArgs{UserAuth: testingSignUpPasswordUserAuth, VerifyCode: "123456"}, connect.NewApiCallback(func(result *AuthVerifyResult, _ error) {
			done <- result
		}))
		select {
		case result := <-done:
			if result == nil || result.PasswordRetired != want {
				t.Errorf("%s: %+v, want retired %t", answer, result, want)
			}
		case <-time.After(testingScaled(10 * time.Second)):
			t.Fatal("no callback")
		}
	}
}
