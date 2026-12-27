//go:build !ios_extension && !sidecar_page

package sdk

// team_login_view_controller.go -- signing in through a Team's own identity
// provider, as every app's sign-in screen has it (oauth_team.go,
// api_team_sign_in.go). It stands beside the person's own ways to sign in and
// never in their place: an address whose domain has no Team's provider leaves the
// screen as it was.
//
//	app := api.OpenTeamLoginViewController(OAuthPlatformAndroid)
//	app.Look(email)          the address was entered: offered, where its Team has a provider
//	app.Open()               the person pressed "Continue with your Team's sign-in"
//	                         -> browser: open Url in the system browser, once for each OpenId
//	app.Return(url)          the app was opened with the return
//	                         -> done: sign in with TakeByJwt() as after any other sign-in
//	                         -> pending: an admin of the Team lets them in first
//	                         -> link: the provider's account belongs to no URnetwork account yet
//	app.Link(byJwt)          the person signed in to their own account, or made one
//	                         -> done or pending
//
// The browser can take an app's process with it. An app that can lose it keeps
// Encode() in its private storage while StateId is browser or link, and gives it
// to Restore before the return. It holds what redeems the sign-in, so it goes
// nowhere else, and is deleted once the state is another.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/urnetwork/connect"
)

// Where the sign-in through the Team is (TeamLoginSnapshot.StateId).
const (
	// the address has no Team's sign-in, or none was entered: show nothing of it
	TeamLoginNone    = "none"
	TeamLoginLooking = "looking"
	// show the button
	TeamLoginOffered = "offered"
	TeamLoginOpening = "opening"
	// open Url, and wait for the return
	TeamLoginBrowser   = "browser"
	TeamLoginFinishing = "finishing"
	// the person signs in to their own account, or makes one, once
	TeamLoginLink    = "link"
	TeamLoginLinking = "linking"
	// an admin of NetworkName has to let the person in
	TeamLoginPending = "pending"
	TeamLoginDone    = "done"
	// ErrorId says why; Open tries again
	TeamLoginFailed = "failed"
)

// Why it did not work (TeamLoginSnapshot.ErrorId), beside
// SessionErrorCodeLimitReached.
const (
	// the person backed out on the provider's page
	TeamLoginErrorCancelled = "cancelled"
	// the Team's provider doesn't answer, or refused the Team itself: the person's
	// own ways stay
	TeamLoginErrorProviderUnavailable = "provider_unavailable"
	// what the provider said could not be checked
	TeamLoginErrorNotVerified = "not_verified"
	// the Team removed the provider meanwhile
	TeamLoginErrorProviderGone = "provider_gone"
	// it took longer than it may, or the return was used already
	TeamLoginErrorExpired = "expired"
	// the person's own sign-in ended meanwhile: they sign in to their account again
	TeamLoginErrorOwnSignIn = "own_sign_in"
	// the provider's account is linked to another URnetwork account
	TeamLoginErrorOtherAccount = "other_account"
	// the provider signed in another address than one of the Team's domains
	TeamLoginErrorOtherAddress = "other_address"
	// the person is in the Team no longer
	TeamLoginErrorNoAccess = "no_access"
	// URnetwork can't be reached
	TeamLoginErrorUnreachable = "unreachable"
	// too many tries from here: wait a few minutes
	TeamLoginErrorBusy   = "busy"
	TeamLoginErrorFailed = "failed"
)

type teamLoginSettings struct {
	Attempt *browserSignInSettings
	// How long the page that was looked up is still opened as it is. Past it the
	// person gets a new one, with time left to sign in: the server's flow lives
	// 10 min.
	FreshTimeout time.Duration
	// One call.
	CallTimeout time.Duration
}

func defaultTeamLoginSettings() *teamLoginSettings {
	return &teamLoginSettings{
		Attempt:      defaultTeamSignInAttemptSettings(),
		FreshTimeout: 3 * time.Minute,
		CallTimeout:  30 * time.Second,
	}
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type TeamLoginViewListener interface {
	TeamLoginChanged()
}

// The sign-in as it is now. It has no credential (TakeByJwt).
type TeamLoginSnapshot struct {
	Version int64 `json:"version"`
	// a TeamLogin* value
	StateId string `json:"state_id"`
	// the address it was looked up for
	Email string `json:"email"`
	// browser: the page, opened once for each OpenId
	Url    string `json:"url"`
	OpenId int64  `json:"open_id"`
	// the Team, once the provider signed the person in
	NetworkName string `json:"network_name"`
	// a TeamLoginError* value, "" for none
	ErrorId string `json:"error_id"`
}

// Immutable.
type teamLoginState struct {
	stateId     string
	email       string
	attempt     *teamSignInAttempt
	url         string
	openId      int64
	networkName string
	errorId     string
	// what is redeemed, "" for none: a return's code, or one that waits for the
	// person's own account
	code     string
	linkCode bool
	byJwt    *sidecarTeamSecret
}

// The calls behind the controller, so that a test needs no server.
type teamLoginSource interface {
	discover(ctx context.Context, email string, attempt *teamSignInAttempt) (authorizationUrl string, err error)
	// ownByJwt is the person's own sign-in that the identity is linked to, "" for
	// none
	redeem(ctx context.Context, code string, verifier string, ownByJwt string) (*teamLoginAnswer, error)
}

// What came of a redeemed code.
type teamLoginAnswer struct {
	byJwt       string
	networkName string
	pending     bool
	linkCode    string
}

// A refusal, as a TeamLoginError* value.
type teamLoginError struct {
	id string
	// the server took the code, so that sending it again is no use
	answered bool
}

func (self *teamLoginError) Error() string {
	return self.id
}

func teamLoginErrorOf(err error) *teamLoginError {
	var refusal *teamLoginError
	if errors.As(err, &refusal) {
		return refusal
	}
	return &teamLoginError{id: TeamLoginErrorUnreachable}
}

// Safe for concurrent use.
type TeamLoginViewController struct {
	*sidecarView[teamLoginState]
	source   teamLoginSource
	platform string
	settings *teamLoginSettings
	now      func() time.Time

	// the goroutine's own
	looks sidecarViewAsks
	sends sidecarViewSends
	// another for each act, so that the answer of one that was left counts for
	// nothing
	turn int64
	// the person's own sign-in, once they gave it (Link). It belongs to the
	// address it was given for: set lets go of it with another address and once
	// the sign-in is done, and Cancel does. It is there for the same address
	// alone, tried again
	own *sidecarTeamSecret
}

// The Team's part of the sign-in screen, on platform, an OAuthPlatform* value.
// Close it once the person is signed in.
func (self *Api) OpenTeamLoginViewController(platform string) *TeamLoginViewController {
	return newTeamLoginViewController(self.ctx, &teamLoginApiSource{api: self}, platform, defaultTeamLoginSettings(), time.Now)
}

func newTeamLoginViewController(ctx context.Context, source teamLoginSource, platform string, settings *teamLoginSettings, now func() time.Time) *TeamLoginViewController {
	self := &TeamLoginViewController{source: source, platform: platform, settings: settings, now: now}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), teamLoginState{stateId: TeamLoginNone}, sidecarViewHooks[teamLoginState]{
		// a lookup ends with the screen, and nothing else does
		start: func() {
			if state := self.current(); state.stateId == TeamLoginLooking {
				self.look(state.email)
			}
		},
	})
	context.AfterFunc(self.ctx, func() {
		self.current().byJwt.clear()
	})
	return self
}

func (self *TeamLoginViewController) AddListener(listener TeamLoginViewListener) Sub {
	return self.listen(listener.TeamLoginChanged)
}

func (self *TeamLoginViewController) GetSnapshot() *TeamLoginSnapshot {
	return self.GetSnapshotSince(0)
}

func (self *TeamLoginViewController) GetSnapshotSince(version int64) *TeamLoginSnapshot {
	state, nowVersion, _ := self.since(version)
	snapshot := &TeamLoginSnapshot{
		Version: nowVersion, StateId: state.stateId, Email: state.email, OpenId: state.openId, NetworkName: state.networkName, ErrorId: state.errorId,
	}
	if state.stateId == TeamLoginBrowser {
		snapshot.Url = state.url
	}
	return snapshot
}

// The Team's credential of a done sign-in, once: "" after that, and in every
// other state.
func (self *TeamLoginViewController) TakeByJwt() string {
	state := self.current()
	if state.stateId != TeamLoginDone {
		return ""
	}
	return state.byJwt.take()
}

// Whether the state waits for something under way, or for the person elsewhere,
// so that a new address leaves it.
func (self *teamLoginState) busy() bool {
	switch self.stateId {
	case TeamLoginBrowser, TeamLoginFinishing, TeamLoginLink, TeamLoginLinking, TeamLoginDone:
		return true
	}
	return false
}

// The person entered the address they sign in with. Another address starts
// anew; the same one again does nothing. While the sign-in is under way it is
// left alone until Cancel.
func (self *TeamLoginViewController) Look(email string) {
	self.do(func() {
		email := strings.TrimSpace(email)
		state := self.current()
		if state.busy() || state.email == email && state.stateId != TeamLoginNone && state.stateId != TeamLoginFailed {
			return
		}
		if at := strings.LastIndex(email, "@"); at <= 0 || !strings.Contains(email[at:], ".") {
			self.set(teamLoginState{stateId: TeamLoginNone})
			return
		}
		self.look(email)
	})
}

// Puts state in place, of a turn of its own.
func (self *TeamLoginViewController) set(next teamLoginState) int64 {
	self.turn += 1
	next.openId = self.current().openId
	if next.email != self.current().email || next.stateId == TeamLoginDone {
		self.dropOwn()
	}
	self.change(func(state *teamLoginState) {
		if state.byJwt != next.byJwt {
			state.byJwt.clear()
		}
		*state = next
	})
	return self.turn
}

func (self *TeamLoginViewController) dropOwn() {
	self.own.clear()
	self.own = nil
}

func (self *TeamLoginViewController) look(email string) {
	turn := self.set(teamLoginState{stateId: TeamLoginLooking, email: email})
	sidecarViewAsk(self.sidecarView, &self.looks, func(ctx context.Context) (teamLoginState, error) {
		return self.discover(ctx, email)
	}, func(found teamLoginState, err error) {
		if turn != self.turn {
			return
		}
		switch {
		case err != nil && teamLoginErrorOf(err).id == TeamLoginErrorProviderUnavailable:
			// there is one, and it doesn't answer
			self.set(teamLoginState{stateId: TeamLoginFailed, email: email, errorId: TeamLoginErrorProviderUnavailable})
		case err != nil:
			// the person's own ways say so themselves where they fail as well
			self.set(teamLoginState{stateId: TeamLoginNone, email: email, errorId: teamLoginErrorOf(err).id})
		case found.url == "":
			self.set(teamLoginState{stateId: TeamLoginNone, email: email})
		default:
			found.stateId = TeamLoginOffered
			self.set(found)
		}
	})
}

// A new attempt, with the page of the address's provider, "" where it has none.
func (self *TeamLoginViewController) discover(ctx context.Context, email string) (teamLoginState, error) {
	attempt, err := newTeamSignInAttempt(self.platform, self.settings.Attempt, self.now)
	if err != nil {
		return teamLoginState{}, &teamLoginError{id: TeamLoginErrorFailed}
	}
	ctx, cancel := context.WithTimeout(ctx, self.settings.CallTimeout)
	defer cancel()
	authorizationUrl, err := self.source.discover(ctx, email, attempt)
	return teamLoginState{email: email, attempt: attempt, url: authorizationUrl}, err
}

// The person pressed the button, or tries again.
func (self *TeamLoginViewController) Open() {
	self.do(func() {
		state := self.current()
		switch state.stateId {
		case TeamLoginOffered, TeamLoginBrowser, TeamLoginFailed, TeamLoginPending:
		default:
			return
		}
		if state.stateId == TeamLoginFailed && state.code != "" {
			// it never reached the server
			self.redeem(*state)
			return
		}
		if state.stateId != TeamLoginPending && state.url != "" && self.now().Sub(state.attempt.createTime) < self.settings.FreshTimeout {
			self.browse(*state)
			return
		}
		email := state.email
		turn := self.set(teamLoginState{stateId: TeamLoginOpening, email: email})
		// the page is on its way whether or not the screen is shown
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (teamLoginState, error) {
			return self.discover(ctx, email)
		}, func(found teamLoginState, err error) {
			switch {
			case turn != self.turn:
			case err != nil:
				self.set(teamLoginState{stateId: TeamLoginFailed, email: email, errorId: teamLoginErrorOf(err).id})
			case found.url == "":
				// the Team removed it since it was offered
				self.set(teamLoginState{stateId: TeamLoginFailed, email: email, errorId: TeamLoginErrorProviderGone})
			default:
				self.browse(found)
			}
		})
	})
}

func (self *TeamLoginViewController) browse(state teamLoginState) {
	state.stateId, state.errorId = TeamLoginBrowser, ""
	self.set(state)
	self.change(func(state *teamLoginState) {
		state.openId += 1
	})
}

// The person left the browser, or the sign-in. The button is there again, and a
// return that still comes counts for nothing. Their own sign-in goes with it.
func (self *TeamLoginViewController) Cancel() {
	self.do(func() {
		self.dropOwn()
		state := self.current()
		if state.email == "" || state.stateId == TeamLoginNone || state.stateId == TeamLoginLooking || state.stateId == TeamLoginDone {
			return
		}
		self.set(teamLoginState{stateId: TeamLoginOffered, email: state.email})
	})
}

// The app was opened with returnUrl. What is not this attempt's return changes
// nothing (IsTeamSignInReturnUrl says whether it is one of any attempt).
func (self *TeamLoginViewController) Return(returnUrl string) {
	self.do(func() {
		state := self.current()
		if state.stateId != TeamLoginBrowser || state.attempt == nil {
			return
		}
		code, serverError, err := state.attempt.finish(returnUrl)
		switch {
		case err != nil && strings.HasPrefix(err.Error(), BrowserSignInErrorCodeNotThisAttempt):
		case err != nil && strings.HasPrefix(err.Error(), BrowserSignInErrorCodeExpired):
			self.fail(state.email, TeamLoginErrorExpired)
		case err != nil:
			self.fail(state.email, TeamLoginErrorFailed)
		case serverError != "":
			self.fail(state.email, teamLoginErrorId(serverError))
		default:
			next := *state
			next.code, next.linkCode = code, false
			self.redeem(next)
		}
	})
}

func (self *TeamLoginViewController) fail(email string, errorId string) {
	self.set(teamLoginState{stateId: TeamLoginFailed, email: email, errorId: errorId})
}

// Sends the code, with the person's own sign-in where they gave one.
func (self *TeamLoginViewController) redeem(state teamLoginState) {
	state.stateId, state.errorId = TeamLoginFinishing, ""
	if state.linkCode {
		state.stateId = TeamLoginLinking
	}
	turn := self.set(state)
	// as it is now: what is let go of meanwhile was given for this one
	ownByJwt := self.own.text()
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*teamLoginAnswer, error) {
		ctx, cancel := context.WithTimeout(ctx, self.settings.CallTimeout)
		defer cancel()
		return self.source.redeem(ctx, state.code, state.attempt.verifier(), ownByJwt)
	}, func(answer *teamLoginAnswer, err error) {
		if turn != self.turn {
			return
		}
		next := teamLoginState{email: state.email}
		switch {
		case err != nil:
			refusal := teamLoginErrorOf(err)
			next.stateId, next.errorId = TeamLoginFailed, refusal.id
			if refusal.id == TeamLoginErrorOwnSignIn {
				// it is no sign-in any more
				self.dropOwn()
			}
			if !refusal.answered {
				next.attempt, next.code, next.linkCode = state.attempt, state.code, state.linkCode
			}
		case answer.linkCode != "":
			next.stateId, next.networkName = TeamLoginLink, answer.networkName
			next.attempt, next.code, next.linkCode = state.attempt, answer.linkCode, true
		case answer.pending:
			next.stateId, next.networkName = TeamLoginPending, answer.networkName
		default:
			next.stateId, next.networkName, next.byJwt = TeamLoginDone, answer.networkName, newSidecarTeamSecret([]byte(answer.byJwt))
		}
		self.set(next)
	})
}

// The person signed in to their own account, or made one: byJwt is its network
// credential. The provider's account is linked to it, once. It is taken where the
// person was asked for it: in the state link, and after own_sign_in, where Open
// tries again with it.
func (self *TeamLoginViewController) Link(byJwt string) {
	self.do(func() {
		state := self.current()
		if state.stateId != TeamLoginLink && (state.stateId != TeamLoginFailed || state.errorId != TeamLoginErrorOwnSignIn) {
			return
		}
		self.dropOwn()
		self.own = newSidecarTeamSecret([]byte(byJwt))
		context.AfterFunc(self.ctx, self.own.clear)
		if state.stateId == TeamLoginLink && self.own != nil {
			self.redeem(*state)
		}
	})
}

// What a process that ends takes with it.
type teamLoginEncoded struct {
	Email       string `json:"email"`
	Attempt     string `json:"attempt"`
	LinkCode    string `json:"link_code,omitempty"`
	NetworkName string `json:"network_name,omitempty"`
}

// The sign-in for the app's private storage while StateId is browser or link, ""
// in another state (the file header).
func (self *TeamLoginViewController) Encode() string {
	state := self.current()
	if state.attempt == nil || state.stateId != TeamLoginBrowser && state.stateId != TeamLoginLink {
		return ""
	}
	encoded := &teamLoginEncoded{Email: state.email, Attempt: state.attempt.encode()}
	if state.stateId == TeamLoginLink {
		encoded.LinkCode, encoded.NetworkName = state.code, state.networkName
	}
	encodedJson, err := json.Marshal(encoded)
	if err != nil {
		return ""
	}
	return string(encodedJson)
}

// Goes on with what Encode gave, in a controller that did nothing yet. What can't
// be read is left out: the person starts again.
func (self *TeamLoginViewController) Restore(encodedJson string) {
	self.do(func() {
		if state := self.current(); state.busy() {
			return
		}
		encoded := &teamLoginEncoded{}
		if json.Unmarshal([]byte(encodedJson), encoded) != nil {
			return
		}
		attempt, err := decodeTeamSignInAttempt(encoded.Attempt, self.settings.Attempt, self.now)
		if err != nil {
			return
		}
		next := teamLoginState{stateId: TeamLoginBrowser, email: encoded.Email, attempt: attempt}
		if encoded.LinkCode != "" {
			next.stateId, next.networkName, next.code, next.linkCode = TeamLoginLink, encoded.NetworkName, encoded.LinkCode, true
		}
		// the browser is open already: OpenId stays
		self.set(next)
	})
}

// The id an app words, for a code of the server's.
func teamLoginErrorId(code string) string {
	switch code {
	case TeamLoginErrorCancelled, TeamLoginErrorProviderUnavailable, TeamLoginErrorNotVerified, TeamLoginErrorProviderGone,
		TeamLoginErrorExpired, TeamLoginErrorOwnSignIn, TeamLoginErrorOtherAccount, TeamLoginErrorOtherAddress, TeamLoginErrorNoAccess,
		SessionErrorCodeLimitReached:
		return code
	}
	return TeamLoginErrorFailed
}

// The server's calls.
type teamLoginApiSource struct {
	api *Api
}

// result is the answer of a call that send makes with request.
func (self *teamLoginApiSource) post(ctx context.Context, send func(ctx context.Context, body []byte) ([]byte, error), request any, result any) error {
	body, err := json.Marshal(request)
	if err != nil {
		return &teamLoginError{id: TeamLoginErrorFailed}
	}
	defer clear(body)
	answer, err := send(ctx, body)
	var status *connect.HttpStatusError
	switch {
	case errors.As(err, &status) && status != nil:
		id := TeamLoginErrorFailed
		if status.StatusCode == http.StatusTooManyRequests {
			id = TeamLoginErrorBusy
		}
		// a refusal took nothing; what a failing server took is not known
		return &teamLoginError{id: id, answered: http.StatusInternalServerError <= status.StatusCode}
	case err != nil:
		return &teamLoginError{id: TeamLoginErrorUnreachable}
	case json.Unmarshal(answer, result) != nil:
		return &teamLoginError{id: TeamLoginErrorFailed, answered: true}
	}
	return nil
}

func (self *teamLoginApiSource) discover(ctx context.Context, email string, attempt *teamSignInAttempt) (string, error) {
	result := &struct {
		AuthorizationUrl string    `json:"authorization_url"`
		Error            *ApiError `json:"error"`
	}{}
	if err := self.post(ctx, self.api.teamSsoDiscover, map[string]string{
		"email": email, "state": attempt.state, "code_challenge": attempt.challenge(),
	}, result); err != nil {
		return "", err
	}
	if result.Error != nil {
		// one code is given, so an error is the provider's
		return "", &teamLoginError{id: TeamLoginErrorProviderUnavailable, answered: true}
	}
	if result.AuthorizationUrl != "" && !strings.HasPrefix(result.AuthorizationUrl, "https://") {
		// never handed to a browser
		return "", &teamLoginError{id: TeamLoginErrorFailed, answered: true}
	}
	return result.AuthorizationUrl, nil
}

func (self *teamLoginApiSource) redeem(ctx context.Context, code string, verifier string, ownByJwt string) (*teamLoginAnswer, error) {
	result := &struct {
		ByJwt        string `json:"by_jwt"`
		NetworkName  string `json:"network_name"`
		Pending      bool   `json:"pending"`
		LinkRequired bool   `json:"link_required"`
		LinkCode     string `json:"link_code"`
		Error        *struct {
			Code string `json:"code"`
		} `json:"error"`
	}{}
	if err := self.post(ctx, func(ctx context.Context, body []byte) ([]byte, error) {
		return self.api.teamSsoSignIn(ctx, body, ownByJwt)
	}, &struct {
		Code         string `json:"code"`
		CodeVerifier string `json:"code_verifier"`
		Link         bool   `json:"link,omitempty"`
	}{Code: code, CodeVerifier: verifier, Link: ownByJwt != ""}, result); err != nil {
		return nil, err
	}
	switch {
	case result.Error != nil:
		return nil, &teamLoginError{id: teamLoginErrorId(result.Error.Code), answered: true}
	case result.LinkRequired && result.LinkCode != "":
		return &teamLoginAnswer{networkName: result.NetworkName, linkCode: result.LinkCode}, nil
	case result.Pending:
		return &teamLoginAnswer{networkName: result.NetworkName, pending: true}, nil
	case isNetworkCredential(result.ByJwt):
		return &teamLoginAnswer{networkName: result.NetworkName, byJwt: result.ByJwt}, nil
	}
	return nil, &teamLoginError{id: TeamLoginErrorFailed, answered: true}
}
