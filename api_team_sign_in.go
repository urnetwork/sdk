//go:build !sidecar_page

package sdk

// api_team_sign_in.go -- the calls of a sign-in through a Team's own identity
// provider (oauth_team.go, team_login_view_controller.go), and what an Owner
// gets whom that provider keeps out (team_repair_view_controller.go).
//
// A Team can take its provider's sign-ins alone. Every sign-in of the person's
// own is then refused with HTTP 403 and {"code":"team_sso_required"}. /auth/login,
// /auth/login-with-password and /auth/verify read that refusal as their result,
// with Error.Code TeamSsoRequiredErrorCode, as they read the session cap's
// (api_session_limit.go). A live Owner's refusal holds a repair beside it: a word
// that POST /auth/team-repair alone takes, to repair the provider with. The word
// stays in the Api: no result, error or log has it. An app that was refused asks
// GetTeamRepair, and opens the Team's sign-in page alone where there is one
// (OpenTeamRepairViewController).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/urnetwork/connect"
)

// The Error.Code of a sign-in that the person's Team refuses, since it takes its
// own provider's alone. Offer "Continue with your Team's sign-in".
const TeamSsoRequiredErrorCode = "team_sso_required"

// The Message of the refusal, for a caller that shows a result's message as it is.
const teamSsoRequiredMessage = "Your Team signs in through its own provider. Enter your work email, then choose Continue with your Team's sign-in."

// A repair the server gave with the last refused sign-in.
type TeamRepair struct {
	NetworkName  string
	ExpireMillis int64

	token string
	// who asked for it with a sign-in, "" for one that a refused sign-in gave
	userId string
}

func (self *TeamRepair) String() string {
	return "TeamRepair{}"
}

func (self *TeamRepair) GoString() string {
	return self.String()
}

// A repair as the server gives it, with a refusal or to who asked for one
// (POST /auth/network-switch).
type teamRepairGiven struct {
	Token       string    `json:"token"`
	NetworkId   *Id       `json:"network_id"`
	NetworkName string    `json:"network_name"`
	ExpireTime  time.Time `json:"expire_time"`
}

// Nil for none.
func (self *teamRepairGiven) repair() *TeamRepair {
	if self == nil || self.Token == "" {
		return nil
	}
	return &TeamRepair{NetworkName: self.NetworkName, ExpireMillis: self.ExpireTime.UnixMilli(), token: self.Token}
}

// The Team's refusal in err, and the repair in it, nil for none.
func teamSsoRefusalOf(err error) (repair *TeamRepair, refused bool) {
	if clientControlErrorIsNil(err) {
		return nil, false
	}
	var status *connect.HttpStatusError
	if !errors.As(err, &status) || status == nil || status.StatusCode != http.StatusForbidden {
		return nil, false
	}
	refusal := struct {
		Code   string           `json:"code"`
		Repair *teamRepairGiven `json:"repair"`
	}{}
	if json.Unmarshal(status.Body, &refusal) != nil || refusal.Code != TeamSsoRequiredErrorCode {
		return nil, false
	}
	return refusal.Repair.repair(), true
}

// Wraps the raw POST of a sign-in of the person's own: the session cap's refusal
// and the Team's answer with the route's result, and the repair of the latter is
// kept in place of the one before.
func (self *Api) ownSignInHttpPostRaw(httpPostRaw connect.HttpPostRawFunction) connect.HttpPostRawFunction {
	httpPostRaw = sessionLimitRefusalHttpPostRaw(httpPostRaw)
	return func(ctx context.Context, requestUrl string, requestBodyBytes []byte, byJwt string) ([]byte, error) {
		self.setTeamRepair(nil)
		bodyBytes, err := httpPostRaw(ctx, requestUrl, requestBodyBytes, byJwt)
		repair, refused := teamSsoRefusalOf(err)
		if !refused {
			return bodyBytes, err
		}
		self.setTeamRepair(repair)
		return json.Marshal(map[string]any{
			"error": map[string]string{
				"code":    TeamSsoRequiredErrorCode,
				"message": teamSsoRequiredMessage,
			},
		})
	}
}

func (self *Api) setTeamRepair(repair *TeamRepair) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.teamRepair = repair
}

// Keeps the repair that the person of the sign-in askedWith asked for, unless
// somebody else is signed in by now.
func (self *Api) setAskedTeamRepair(repair *TeamRepair, askedWith string) bool {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	repair.userId = credentialUserId(askedWith)
	if repair.userId == "" || repair.userId != credentialUserId(self.networkCredentialWithLock()) {
		return false
	}
	self.teamRepair = repair
	return true
}

// The repair as it is now: one that a person asked for ends with their sign-in.
func (self *Api) currentTeamRepairWithLock() *TeamRepair {
	if repair := self.teamRepair; repair != nil && repair.userId != "" && repair.userId != credentialUserId(self.networkCredentialWithLock()) {
		self.teamRepair = nil
	}
	return self.teamRepair
}

// The person a network credential signs in, "" where it names none.
func credentialUserId(byJwt string) string {
	claims, ok := unverifiedCredentialClaims(byJwt)
	if !ok {
		return ""
	}
	userId, _ := claims["user_id"].(string)
	return userId
}

// The repair that the last refused sign-in gave, or that the person asked for
// where they switch networks (SidecarTeamViewController.RepairSignIn), nil for
// none. It ends by itself at ExpireMillis, with the next sign-in, and once it is
// opened.
func (self *Api) GetTeamRepair() *TeamRepair {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return self.currentTeamRepairWithLock()
}

// Takes the repair, so that one page has it.
func (self *Api) takeTeamRepair() *TeamRepair {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	repair := self.currentTeamRepairWithLock()
	self.teamRepair = nil
	return repair
}

// One POST that no credential goes with.
func (self *Api) postWithoutCredential(ctx context.Context, requestUrl string, requestBody []byte) ([]byte, error) {
	return self.getHttpPostRaw()(ctx, requestUrl, requestBody, "")
}

// POST /auth/sso-discover {email, state, code_challenge}: the page of the
// provider of the Team that owns the address's domain, or none.
func (self *Api) teamSsoDiscover(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.postWithoutCredential(ctx, fmt.Sprintf("%s/auth/sso-discover", self.apiUrl), requestBody)
}

// POST /auth/sso-sign-in {code, code_verifier, link}: redeems the code of a
// return. With link it goes with ownByJwt, the network credential of the person's
// own account, which the provider's identity is linked to; else that is "".
func (self *Api) teamSsoSignIn(ctx context.Context, requestBody []byte, ownByJwt string) ([]byte, error) {
	return sessionLimitRefusalHttpPostRaw(self.getHttpPostRaw())(ctx, fmt.Sprintf("%s/auth/sso-sign-in", self.apiUrl), requestBody, ownByJwt)
}

// POST /auth/team-repair {token, action, idp_id, client_secret}. The word in the
// body is all it asks.
func (self *Api) teamRepairCall(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.postWithoutCredential(ctx, fmt.Sprintf("%s/auth/team-repair", self.apiUrl), requestBody)
}
