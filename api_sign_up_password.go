//go:build !sidecar_page

package sdk

// The password of a sign-up that waits for its code, sent again with the code
// (owner 1650).
//
// The server lets a sign-up keep its password where the code is entered on the
// network the sign-up came from. On another one, Wi-Fi first and then mobile
// data, it can't tell the person from somebody who used their address, and the
// password they had just chosen was retired. The password sent with the code
// proves that it is the same person (server model/auth_verify_password.go).
//
// The api does this for every app, since each of them signs up, signs in and
// verifies through it. An answer that asks for the code (NetworkCreate, or a
// password sign-in to a sign-up that was never verified) keeps the password
// with its email or phone, and AuthVerify sends it with a code for the same
// one. An app sets nothing, and only tells when the person leaves the code
// step (DropSignUpPassword).
//
// It is in memory alone, in one place, and never in a LocalState or a log. It
// goes with the answer that signs the person in, when they leave the step, at a
// new sign-up or sign-in, with the api, and after
// apiSignUpPasswordSettings.KeepTimeout. A wrong code leaves the person on
// the step, so it stays for the next one. An app that restarted has none: the
// server retires the password then, and says so in
// AuthVerifyResult.PasswordRetired, which the app words once it is signed in.
//
// A sign-in added to an account that exists is no sign-up: nothing keeps its
// password, and nothing is sent.

import (
	"strings"
	"sync"
	"time"
)

// apiSignUpPasswordSettings bound how long the password waits.
type apiSignUpPasswordSettings struct {
	// How long the password waits for its code. Four hours, as long as a code
	// lives on the server (model UserAuthCodeSettings): past it the step's code
	// no longer works. Non-positive keeps none.
	KeepTimeout time.Duration
}

// A new instance on every call.
func defaultApiSignUpPasswordSettings() *apiSignUpPasswordSettings {
	return &apiSignUpPasswordSettings{
		KeepTimeout: 4 * time.Hour,
	}
}

// The one password that waits. Safe for concurrent use.
type apiSignUpPassword struct {
	settings *apiSignUpPasswordSettings
	// the clock of the wait; the real one outside tests
	now func() time.Time

	stateLock sync.Mutex
	// counts the asks and the drops, so an answer that comes after the person
	// left keeps nothing
	generation uint64
	// the email or phone as it was typed and as the server answered it; none
	// for no password
	userAuths []string
	password  string
	keepTime  time.Time
}

func newApiSignUpPassword(settings *apiSignUpPasswordSettings) *apiSignUpPassword {
	return &apiSignUpPassword{
		settings: settings,
		now:      time.Now,
	}
}

// Forgets the password.
func (self *apiSignUpPassword) drop() {
	self.begin()
}

// Starts a sign-up or a password sign-in, which takes the place of the one that
// waited. The answer hands the generation back to keep.
func (self *apiSignUpPassword) begin() (generation uint64) {
	if self == nil {
		return 0
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.clearWithLock()
	self.generation += 1
	return self.generation
}

func (self *apiSignUpPassword) clearWithLock() {
	self.userAuths = nil
	self.password = ""
	self.keepTime = time.Time{}
}

// Keeps the password of the sign-up that began as generation and that now waits
// for a code sent to one of userAuths, the same address as the app and the
// server write it. Nothing once the person left, or began another.
func (self *apiSignUpPassword) keep(generation uint64, password string, userAuths ...string) {
	if self == nil || password == "" || self.settings.KeepTimeout <= 0 {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.generation != generation {
		return
	}
	self.userAuths = nil
	for _, userAuth := range userAuths {
		if userAuth := signUpPasswordUserAuth(userAuth); userAuth != "" {
			self.userAuths = append(self.userAuths, userAuth)
		}
	}
	self.password = password
	self.keepTime = self.now()
}

// The password to send with a code for userAuth, "" for none.
func (self *apiSignUpPassword) passwordFor(userAuth string) string {
	if self == nil {
		return ""
	}
	userAuth = signUpPasswordUserAuth(userAuth)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.password == "" {
		return ""
	}
	waited := self.now().Sub(self.keepTime)
	if waited < 0 || self.settings.KeepTimeout <= waited {
		self.clearWithLock()
		return ""
	}
	for _, kept := range self.userAuths {
		if kept == userAuth {
			return self.password
		}
	}
	return ""
}

// An email or phone as two spellings of it are compared. The server alone says
// whose it is.
func signUpPasswordUserAuth(userAuth string) string {
	return strings.ToLower(strings.TrimSpace(userAuth))
}

// DropSignUpPassword forgets the password of a sign-up that waits for its code.
// The app calls it when the person leaves the code step, by going back or by
// closing it: an answer that signs them in has dropped it already.
// Exported to gomobile and the c abi.
func (self *Api) DropSignUpPassword() {
	self.signUpPassword.drop()
}

// The verify's args with the password that waits for it, in a copy so the
// caller's args are not changed. A password the caller set wins.
func (self *Api) authVerifyArgsWithSignUpPassword(args *AuthVerifyArgs) *AuthVerifyArgs {
	if args == nil || args.Password != "" {
		return args
	}
	password := self.signUpPassword.passwordFor(args.UserAuth)
	if password == "" {
		return args
	}
	filled := *args
	filled.Password = password
	return &filled
}

// The answer of a sign-up that began as generation.
func (self *Api) noteNetworkCreateAnswer(generation uint64, args *NetworkCreateArgs, result *NetworkCreateResult, err error) {
	if err != nil || args == nil || result == nil || result.Error != nil || result.VerificationRequired == nil {
		return
	}
	self.signUpPassword.keep(generation, args.Password, args.UserAuth, result.VerificationRequired.UserAuth)
}

// The answer of a password sign-in that began as generation.
func (self *Api) notePasswordSignInAnswer(generation uint64, args *AuthLoginWithPasswordArgs, result *AuthLoginWithPasswordResult, err error) {
	if err != nil || args == nil || result == nil || result.Error != nil || result.VerificationRequired == nil {
		return
	}
	self.signUpPassword.keep(generation, args.Password, args.UserAuth, result.VerificationRequired.UserAuth)
}

// The answer of a verify: the one that signs the person in ends the wait.
func (self *Api) noteVerifyAnswer(result *AuthVerifyResult, err error) {
	if err == nil && result != nil && result.Error == nil && result.Network != nil {
		self.signUpPassword.drop()
	}
}
