//go:build !ios_extension && (!js || !sidecar_page)

// The team view controller's actions (sidecar_team.go's comment for the answers' shape), each the person's act in the
// app's UI, one route each with the network credential, a removal the route and then the MemberRevoke:
//
//	CreateTeam(json)          {} or {"network_name"}: POST /network/team-create, which upgrades the person's own network,
//	                          this Sidecar's, into a team in place (A4; Q-UI-45, owner decision 854): its devices,
//	                          addresses, mail and storage stay, and the person is its first Owner and first seat, its
//	                          member_id the person's user id. The network keeps its name, which network_name never
//	                          changes. The server answers the person's sign-in re-minted as the Owner's membership,
//	                          which the Api keeps in place of the one it sent, as a renewal of that sign-in, so the
//	                          state reads the team at once and no switch is needed (credential_renewed); the token is
//	                          never in the answer. Checkout then buys the tier, a Pro subscription's unused time
//	                          credited. The App Store and Google Play Team product is the apps'
//	Checkout(json)            {"ui_mode", "redirect_on_completion"}, both optional: POST /network/team-checkout, the
//	                          Stripe Checkout that buys the team tier for this team network, hosted (checkout_url) or
//	                          embedded (client_secret, publishable_key, session_id); the Owner's or a Billing admin's
//	SwitchNetwork(json)       {"network_id"}: POST /auth/network-switch, the person's sign-in token for another network
//	                          it signs in to (A3's switcher), answered once as by_jwt, which the app keeps as a sign-in's
//	                          token and starts that network's device and Sidecar with; an SSO-required team refuses
//	Members(json)             {"after"}: a page of the team's people after that member_id, the first for none (TM1)
//	Invite(json)              {"email", "role", "expire_days"}: POST /network/member-invite (TM2, B17), role one of the
//	                          seven and member for none, expire_days InviteDefaultExpireDays for none. The answer's invite
//	                          is the whole invite, for the invitee: the server's bearer with the client-only fragment
//	                          this device adds, whose join secret it keeps until the person's first device is let in
//	                          (TM3), which only this device can do (D-UI-83). A device that could let nobody in answers
//	                          not_inviter and sends nothing; one that could not keep the invite, invite_not_kept
//	MembersForMember(expectedMemberId, json), InviteForMember(expectedMemberId, json)
//	                          the corresponding actions bound to the configured sign-in for that member and this
//	                          Sidecar's network, for work queued by the app
//	AcceptInvite(json)        {"invite"}: the invitee's side, POST /network/member-invite-accept with the bearer alone,
//	                          the client-only fragment split off before anything is sent (§7.5); the answer names the
//	                          team and the role the invite names, which an admitting device signs. The link waits in
//	                          the app's secret store for the person's first device in the Team, which asks by it to be
//	                          let in, the app stopped in between or not; invite_kept false says it does not wait there,
//	                          and the person opens it again (sidecar_team_join.go)
//	PlanRemoveMember(json)    {"member_id"}: the MemberRevoke's plan from the verified log, for the app to show before the
//	                          person confirms: the role, whether k of n sign, the devices it revokes, the agents that stay,
//	                          the repos that rotate, the shared inboxes and the Team's record whose keys may go with
//	                          the devices, each with what to do first, and that the member's devices keep what they had
//	                          downloaded
//	RemoveMember(json)        {"member_id", "plan_id", "lose_inboxes"}, the person having confirmed that plan: refused as
//	                          inbox_keys, with nothing done and the plan beside it, while a shared inbox or the Team's
//	                          record would lose its keys with the member's devices, or a repo what they moved into it,
//	                          unless lose_inboxes says the person read that and removes the member all the same. A plan
//	                          that can't be read, as with ur daemon down, refuses it the same way with no plan, the
//	                          message saying why, and lose_inboxes then goes without a plan_id. Then this device signs,
//	                          for the server and for the log, by one presence check; one that fails did nothing. Then POST
//	                          /network/member-remove with the server's statement, since it denies nobody by a sign-in
//	                          alone: the denial at once, with what it ended. Then the log's, the MemberRevoke, which is the
//	                          removal, or its proposal for the other admins' cosigns, and never one that does something
//	                          else than the plan. A member the server denied already goes straight to it, and one the
//	                          verified log does not hold, as an invited one no admin device admitted yet, is owed none; one
//	                          that can't be filed answers signature_owed, since members still encrypt to the member's
//	                          devices until one lands
//	                          Of an Owner or Admin whose signature the team still needs it answers admins_unsigned,
//	                          with unsigned_member_ids, too_few_admins or log_unread, and can_suspend
//	SuspendMember(json)       {"member_id"}: POST /network/member-suspend, the member's access ended at once while they
//	                          stay a member, with this device's statement for the server and nothing in the log
//	RestoreMember(json)       {"member_id"}: POST /network/member-restore, the access back, with one too
//	CreateAuthKey(json)       {"name", "duration_seconds", "max_uses", "tags", "ephemeral", "pre_approved"}: POST
//	                          /network/auth-keys (TM2, TM4); the answer's auth_key is shown once, and is what a QR code
//	                          or an MDM profile carries. pre_approved admits devices with nobody to approve them: this
//	                          device signs a Delegation of exactly the key's tags, uses and expiry, and auth_key carries
//	                          its seeds after the #, which no server is sent (D-TEAM-22). It takes a tag, and an Owner,
//	                          Admin or Network admin who owns each; one that cannot sign makes no key, and a key whose
//	                          Delegation then fails is revoked. Over ur daemon it answers not_built. name, optional, never leaves the
//	                          team's devices: it is filed under the new key's id in the network's encrypted config
//	                          (QD-1763), from which the state names the key on every device that reads the config; the
//	                          key stands where filing it failed, name_unsaved saying so. Over a ur daemon from before
//	                          the names a name answers not_built and makes no key
//	RevokeAuthKey(json)       {"auth_key_id", "delegation_id"}, one at least: POST /network/auth-key-revoke, with whether a
//	                          copy of a pre-approved key's bundle still admits until its Delegation ends; the key's name
//	                          goes from the config too. delegation_id, which the state names beside the key, ends that
//	                          Delegation as well, a DelegationRevoke this device signs (D-TEAM-31), so no copy admits
//	CreateOauthClient(json)   {"scopes"}: POST /network/oauth-clients (TM2), its client_secret shown once
//	RevokeOauthClient(json)   {"oauth_client_id"}: POST /network/oauth-client-revoke
//	AddIdp(json)              {"issuer", "client_id", "client_auth", "client_secret"}: POST /network/idp (TM8), the
//	                          Owner's; the state names the IdP from here on in this session, never its secret
//	SetIdpSecret(json), PlanRemoveIdp(json), RemoveIdp(json), SetSsoRequired(json), ReadmitMembers(json)
//	                          the changes of a connected IdP (sidecar_team_idp_changes.go)
//	SetScimToken(json)        {"remove"}: POST /network/scim-token (TM8), a new SCIM bearer shown once with the URL the
//	                          IdP calls, or SCIM turned off; the Owner's
//	SetSsoRequired(json)      {"required"}: POST /network/sso-required (TM8), whether the team refuses every sign-in but
//	                          its IdP's, refused until the Owner has signed in through the IdP once; the Owner's
//	ScimChanges(json)         {"after"}: a page of the team's queued SCIM changes after that change_id
//	AddDomain(json)           {"domain"}: POST /network/domain-add (TM9), with the TXT record to publish
//	VerifyDomain(json)        {"domain"}: POST /network/domain-verify, which looks the TXT record up
//	RemoveDomain(json)        {"domain"}: POST /network/domain-remove
//	AdminEvents(json)         {"after", "limit"}: a page of the team's admin events after that seq, oldest first (TM1's
//	                          audit log), each with its chain values as the server answers them
//	AuditWebhooks()           the team's SIEM webhooks (POST /network/audit-webhook {}); the Owner's
//	AddAuditWebhook(json)     {"url"}: a webhook, its signing_key shown once
//	RemoveAuditWebhook(json)  {"webhook_id"}
//
// An action that changed something reads the state again, and the listeners hear it.

package sdk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/urnetwork/connect"
)

// What RemoveMember answers when the server's denial stands and the MemberRevoke could not be signed.
const sidecarTeamCodeSignatureOwed = "signature_owed"

// What RemoveMember answers, nothing done, while a shared inbox or the Team's record would lose its keys with the member's
// devices, or a repo what they moved into it.
const sidecarTeamCodeInboxKeys = "inbox_keys"

// What a removal answers where this device can't tell whether a shared inbox or the Team's record would lose its keys, or
// a repo what the member's devices moved into it, the cause after it.
const sidecarTeamInboxesUnreadMessage = "nothing was removed: this device can't tell now whether a shared inbox or the Team's record would lose its keys for good with the member's devices, or a repo what they moved into it. Try again later, or remove the member all the same. The cause: "

// What every answer gives the action runner.
type sidecarTeamAnswer interface {
	result() *sidecarTeamRefusal
}

func (self *sidecarTeamRefusal) result() *sidecarTeamRefusal {
	return self
}

// The refusal of a request missing what it needs.
func sidecarTeamRequestRefusal(message string) *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: sidecarTeamCodeRequest, Message: message}
}

// The refusal a route's error object is, its code where it names one, else refused.
func (self *SidecarTeam) routeRefusal(routeError *sidecarTeamRouteError) *sidecarTeamRefusal {
	code := routeError.Code
	if code == "" {
		code = sidecarTeamCodeRefused
	}
	if said := sidecarTeamStatementCodes[code]; said != "" {
		code = said
	}
	return &sidecarTeamRefusal{Code: code, Message: self.boundedMessage(routeError.Message)}
}

// A context within CallTimeout of the team's: of the action's own work, not of its save's wait for a base another device
// is to sign first (sidecar_config_save.go).
func (self *SidecarTeam) callCtx() (context.Context, context.CancelFunc) {
	return sidecarTeamTimeoutCtx(self.ctx, self.settings.CallTimeout)
}

// callCtx for a signature that may stop for the person's presence check, whose time is beside the call's.
func (self *SidecarTeam) signCtx() (context.Context, context.CancelFunc) {
	return sidecarTeamTimeoutCtx(self.ctx, self.settings.CallTimeout+self.settings.PresenceTimeout)
}

// One route call with the Api the app set, its answer decoded into result: the refusal, nil once the route answered.
func (self *SidecarTeam) call(ctx context.Context, send func(ctx context.Context, api *Api) ([]byte, error), result any) *sidecarTeamRefusal {
	api := self.currentApi()
	if _, refusal := self.credentialOf(api); refusal != nil {
		return refusal
	}
	return self.get(ctx, func(ctx context.Context) ([]byte, error) {
		return send(ctx, api)
	}, result)
}

// Runs a legacy call or validates and sends with a captured sign-in. Its
// rejection can end only that sign-in, even after a login with equal bytes.
func (self *SidecarTeam) callMemberRoute(
	ctx context.Context,
	expectedMemberId *string,
	send func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error),
	result any,
) (*sidecarTeamCredential, *sidecarTeamRefusal) {
	if expectedMemberId == nil {
		return nil, self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return send(ctx, api, nil)
		}, result)
	}
	session, credential, refusal := self.memberSession(*expectedMemberId)
	if refusal != nil {
		return nil, refusal
	}
	return self.callCapturedRoute(ctx, session, credential, send, result)
}

// Send with the already captured identity and attribute rejection only to that login.
func (self *SidecarTeam) callCapturedRoute(
	ctx context.Context,
	session *apiTeamMemberSession,
	credential *sidecarTeamCredential,
	send func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error),
	result any,
) (*sidecarTeamCredential, *sidecarTeamRefusal) {
	response, err := send(ctx, session.api, session)
	if self.ctx.Err() != nil {
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeClosed, Message: "the Sidecar closed"}
	}
	if ConfirmedClientRefreshRejection(err) {
		if self.currentApi() != session.api || !session.api.rejectNetworkCredential(session.target, confirmedRejectionCause(err)) {
			return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeSessionChanged, Message: "the team's sign-in changed during the request"}
		}
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeSignedOut, Message: "the server rejected the team's sign-in"}
	}
	if err != nil {
		return nil, sidecarTeamMemberRouteRefusal(err)
	}
	if json.Unmarshal(response, result) != nil {
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the answer did not parse"}
	}
	// Check the decoded fields so an escaped credential in the route's JSON
	// cannot be passed on as an invite, a member field, or a refusal.
	decoded, err := json.Marshal(result)
	if err != nil || bytes.Contains(decoded, []byte(session.target.byJwt)) {
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the team route returned an invalid answer"}
	}
	return credential, nil
}

// Uses known status and quota fields for mobile refusals. Transport and server
// text can contain the credential. An unconfirmed 401 is a request failure.
func sidecarTeamMemberRouteRefusal(err error) *sidecarTeamRefusal {
	refusal := &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the team request failed"}
	var status *connect.HttpStatusError
	if !errors.As(err, &status) || status == nil {
		return refusal
	}
	switch status.StatusCode {
	case http.StatusForbidden:
		refusal.Code, refusal.Message = sidecarTeamCodeRole, RolePermissionRefusedMessage
		if sidecarTeamAsksSignIn(status) {
			refusal.Code, refusal.Message = sidecarTeamCodeSignInAgain, "the team route takes a recent sign-in"
		}
	case http.StatusServiceUnavailable:
		refusal.Code, refusal.Message = sidecarTeamCodeUnavailable, "the team route is unavailable"
	case http.StatusBadRequest:
		refusal.Code, refusal.Message = sidecarTeamCodeRequest, "the team route refused the request"
	case http.StatusPaymentRequired, http.StatusTooManyRequests:
		refusal.Code, refusal.Message = sidecarTeamCodeRateLimited, "the team route asked to wait"
		limit, ok := sidecarTeamLimitOf(status.Body)
		if status.StatusCode == http.StatusPaymentRequired || ok && limit.upgrade {
			refusal.Code, refusal.Message = sidecarTeamCodeUpgrade, "the team route requires an upgrade"
		}
		if ok {
			refusal.RetryAfterMs = limit.retryAfterMs
			if limit.known {
				// a key of the table is no credential, and its sentence is this build's
				refusal.LimitKey, refusal.Limit = limit.key, limit.limit
				if limit.sentence != "" {
					refusal.Message = limit.sentence
				}
			}
		}
	}
	return refusal
}

// A request's JSON body.
func sidecarTeamBody(request any) ([]byte, error) {
	return json.Marshal(request)
}

// Answers answer as JSON once refusal or the action filled it, reading the state again when it is ok.
func (self *SidecarTeam) answer(answer sidecarTeamAnswer, refusal *sidecarTeamRefusal) (string, error) {
	if refusal != nil {
		*answer.result() = *refusal
		answer.result().Ok = false
	} else {
		answer.result().Ok = true
		self.Refresh()
	}
	return sidecarTeamJson(answer)
}

// A route's time as unix milliseconds, 0 for none.
func sidecarTeamMillis(value *time.Time) int64 {
	if value == nil || value.IsZero() {
		return 0
	}
	return value.UnixMilli()
}

// Whether role is one of §7.5's seven, as GET /network/members and an invite name them.
func sidecarTeamRoleValid(role string) bool {
	switch role {
	case "owner", "admin", "network_admin", "it_admin", "billing_admin", "auditor", "member":
		return true
	}
	return false
}

// CreateTeam's answer.
type sidecarTeamCreateAnswer struct {
	sidecarTeamRefusal
	// The team's network: this Sidecar's own, converted.
	NetworkId   *Id    `json:"network_id,omitempty"`
	NetworkName string `json:"network_name,omitempty"`
	MemberId    *Id    `json:"member_id,omitempty"`
	Role        string `json:"role,omitempty"`
	// The Api keeps the person's sign-in re-minted as the Owner's membership in place of the one it sent, so the team
	// reads at once; false where it keeps no sign-in it renews, or another than it sent, whose credential the server
	// still takes as the Owner's until it renews.
	CredentialRenewed bool `json:"credential_renewed"`
}

// The person's own network upgraded into a team in place (sidecar_team_actions.go's comment).
func (self *SidecarTeam) CreateTeam(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			NetworkName string `json:"network_name,omitempty"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamCreateAnswer{}
		body, err := sidecarTeamBody(request)
		if err != nil {
			return "", err
		}
		result := &struct {
			NetworkId   *Id                    `json:"network_id,omitempty"`
			NetworkName string                 `json:"network_name,omitempty"`
			MemberId    *Id                    `json:"member_id,omitempty"`
			Role        string                 `json:"role,omitempty"`
			ByJwt       string                 `json:"by_jwt,omitempty"`
			Error       *sidecarTeamRouteError `json:"error,omitempty"`
		}{}
		ctx, cancel := self.callCtx()
		defer cancel()
		var sentApi *Api
		sent := ""
		if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			sentApi, sent = api, api.networkCredential()
			return api.teamCreate(ctx, body)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		if result.Error != nil {
			return self.answer(answer, self.routeRefusal(result.Error))
		}
		answer.NetworkId, answer.NetworkName, answer.MemberId, answer.Role = result.NetworkId, result.NetworkName, result.MemberId, result.Role
		if result.ByJwt != "" && sentApi != nil {
			answer.CredentialRenewed = sentApi.keepRenewedNetworkCredential(sent, result.ByJwt)
		}
		return self.answer(answer, nil)
	})
}

// Checkout's answer: Stripe's hosted url, or what Stripe.js mounts embedded checkout with.
type sidecarTeamCheckoutAnswer struct {
	sidecarTeamRefusal
	UiMode         string `json:"ui_mode,omitempty"`
	CheckoutUrl    string `json:"checkout_url,omitempty"`
	ClientSecret   string `json:"client_secret,omitempty"`
	PublishableKey string `json:"publishable_key,omitempty"`
	SessionId      string `json:"session_id,omitempty"`
}

// The Stripe Checkout that buys this team network its tier (sidecar_team_actions.go's comment).
func (self *SidecarTeam) Checkout(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			UiMode               string `json:"ui_mode,omitempty"`
			RedirectOnCompletion string `json:"redirect_on_completion,omitempty"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		return self.openCheckout(request, (*Api).teamCheckout)
	})
}

// Asks route for a Stripe Checkout and answers it.
func (self *SidecarTeam) openCheckout(request any, route func(api *Api, ctx context.Context, requestBody []byte) ([]byte, error)) (string, error) {
	body, err := sidecarTeamBody(request)
	if err != nil {
		return "", err
	}
	result := &struct {
		UiMode         string                 `json:"ui_mode,omitempty"`
		CheckoutUrl    string                 `json:"checkout_url,omitempty"`
		ClientSecret   string                 `json:"client_secret,omitempty"`
		PublishableKey string                 `json:"publishable_key,omitempty"`
		SessionId      string                 `json:"session_id,omitempty"`
		Error          *sidecarTeamRouteError `json:"error,omitempty"`
	}{}
	answer := &sidecarTeamCheckoutAnswer{}
	ctx, cancel := self.callCtx()
	defer cancel()
	if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
		return route(api, ctx, body)
	}, result); refusal != nil {
		return self.answer(answer, refusal)
	}
	if result.Error != nil {
		return self.answer(answer, self.routeRefusal(result.Error))
	}
	answer.UiMode, answer.CheckoutUrl, answer.ClientSecret = result.UiMode, result.CheckoutUrl, result.ClientSecret
	answer.PublishableKey, answer.SessionId = result.PublishableKey, result.SessionId
	return self.answer(answer, nil)
}

// SwitchNetwork's answer: the sign-in token for the network switched to, once.
type sidecarTeamSwitchAnswer struct {
	sidecarTeamRefusal
	ByJwt       string `json:"by_jwt,omitempty"`
	NetworkId   *Id    `json:"network_id,omitempty"`
	NetworkName string `json:"network_name,omitempty"`
	MemberId    *Id    `json:"member_id,omitempty"`
	Role        string `json:"role,omitempty"`
	// refused, and the person is an Owner who may ask for RepairSignIn
	CanRepair bool `json:"can_repair,omitempty"`
}

// The person's sign-in token for another network (sidecar_team_actions.go's comment). A token the server answers that
// is no network's sign-in, or names another network than the one asked for, is refused rather than handed on.
func (self *SidecarTeam) SwitchNetwork(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			NetworkId *Id `json:"network_id"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamSwitchAnswer{}
		if request.NetworkId == nil {
			return self.answer(answer, sidecarTeamRequestRefusal("a switch names its network_id"))
		}
		body, err := sidecarTeamBody(request)
		if err != nil {
			return "", err
		}
		result := &struct {
			ByJwt       string `json:"by_jwt,omitempty"`
			NetworkId   *Id    `json:"network_id,omitempty"`
			NetworkName string `json:"network_name,omitempty"`
			MemberId    *Id    `json:"member_id,omitempty"`
			Role        string `json:"role,omitempty"`
			Error       *struct {
				sidecarTeamRouteError
				CanRepair bool `json:"can_repair,omitempty"`
			} `json:"error,omitempty"`
		}{}
		ctx, cancel := self.callCtx()
		defer cancel()
		if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return api.teamNetworkSwitch(ctx, body)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		if result.Error != nil {
			answer.CanRepair = result.Error.CanRepair
			return self.answer(answer, self.routeRefusal(&result.Error.sidecarTeamRouteError))
		}
		if !isNetworkCredential(result.ByJwt) {
			return self.answer(answer, &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the server answered no sign-in token"})
		}
		if networkId, ok := credentialNetworkId(result.ByJwt); ok && networkId != connect.Id(request.NetworkId.id) {
			return self.answer(answer, &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the server answered a sign-in token of another network"})
		}
		answer.ByJwt, answer.NetworkId, answer.NetworkName = result.ByJwt, result.NetworkId, result.NetworkName
		answer.MemberId, answer.Role = result.MemberId, result.Role
		return self.answer(answer, nil)
	})
}

// RepairSignIn's answer. The Api has the repair (GetTeamRepair).
type sidecarTeamRepairAnswer struct {
	sidecarTeamRefusal
	NetworkId *Id `json:"network_id,omitempty"`
}

// Asks for the repair of another network's sign-in, {"network_id"}: for its Owner, whom the Team's own provider keeps
// out, and who is signed in to a network of their own (POST /auth/network-switch with repair). No sign-in comes of it.
// It is sent with the sign-in that is captured here, and what the server gives for it stays in the Api, for as long as
// the same person is signed in there: no answer has its word.
func (self *SidecarTeam) RepairSignIn(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			NetworkId *Id  `json:"network_id"`
			Repair    bool `json:"repair"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		request.Repair = true
		answer := &sidecarTeamRepairAnswer{}
		if request.NetworkId == nil {
			return self.answer(answer, sidecarTeamRequestRefusal("a repair names its network_id"))
		}
		body, err := sidecarTeamBody(request)
		if err != nil {
			return "", err
		}
		session, _, refusal := self.boundNetworkSession()
		if refusal != nil {
			return self.answer(answer, refusal)
		}
		result := &struct {
			NetworkId *Id                    `json:"network_id,omitempty"`
			Repair    *teamRepairGiven       `json:"repair,omitempty"`
			Error     *sidecarTeamRouteError `json:"error,omitempty"`
		}{}
		ctx, cancel := self.callCtx()
		defer cancel()
		if refusal := self.get(ctx, func(ctx context.Context) ([]byte, error) {
			return session.api.teamNetworkSwitchFor(ctx, session, body)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		if result.Error != nil {
			return self.answer(answer, self.routeRefusal(result.Error))
		}
		asked := request.NetworkId.id
		repair := result.Repair.repair()
		if repair == nil || result.NetworkId == nil || result.NetworkId.id != asked || result.Repair.NetworkId == nil || result.Repair.NetworkId.id != asked {
			return self.answer(answer, &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the server answered no repair of this network"})
		}
		if !session.api.setAskedTeamRepair(repair, session.target.byJwt) {
			return self.answer(answer, &sidecarTeamRefusal{Code: SidecarTeamErrorSignedOut, Message: "another person is signed in by now"})
		}
		answer.NetworkId = result.NetworkId
		return self.answer(answer, nil)
	})
}

// Members' answer.
type sidecarTeamMembersAnswer struct {
	sidecarTeamRefusal
	Members []*sidecarTeamMember `json:"members,omitempty"`
	More    bool                 `json:"more,omitempty"`
}

// A page of the team's people (sidecar_team_actions.go's comment), each with the role the verified config signs where
// this device reads one.
func (self *SidecarTeam) Members(requestJson string) (string, error) {
	return self.members(context.Background(), requestJson, nil)
}

// A page of the team's people using the sign-in for the expected member.
func (self *SidecarTeam) MembersForMember(expectedMemberId string, requestJson string) (string, error) {
	return self.members(context.Background(), requestJson, &expectedMemberId)
}

// Reads and decorates one page, using the captured claims for a bound call. Ends with callerCtx.
func (self *SidecarTeam) members(callerCtx context.Context, requestJson string, expectedMemberId *string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			After *Id `json:"after,omitempty"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		after := ""
		if request.After != nil {
			after = request.After.String()
		}
		answer := &sidecarTeamMembersAnswer{}
		page := &sidecarTeamMembersPage{}
		ctx, cancel := self.callCtx()
		defer cancel()
		defer context.AfterFunc(callerCtx, cancel)()
		credential, refusal := self.callMemberRoute(ctx, expectedMemberId, func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error) {
			return api.teamMembersFor(ctx, after, session)
		}, page)
		if refusal != nil {
			return self.answer(answer, refusal)
		}
		state := self.emptyState()
		if credential == nil {
			credential = sidecarTeamCredentialOf(self.currentApiNetworkCredential())
		}
		state.Team = true
		self.readRoles(state, page, credential)
		answer.Members, answer.More = state.Members, page.More
		// a read changes nothing, so it tells no listener
		answer.Ok = true
		return sidecarTeamJson(answer)
	})
}

// The network credential of the Api set, "" for none.
func (self *SidecarTeam) currentApiNetworkCredential() string {
	api := self.currentApi()
	if api == nil {
		return ""
	}
	return api.networkCredential()
}

// Invite's answer.
type sidecarTeamInviteAnswer struct {
	sidecarTeamRefusal
	InviteId *Id `json:"invite_id,omitempty"`
	// ur-invite-<invite_id>-<secret>#<fragment>, for the invitee alone, shown once.
	Invite       string `json:"invite,omitempty"`
	ExpireMillis int64  `json:"expire_millis,omitempty"`
	// The invite carries the link's client-only fragment, as every one this device gives does.
	Fragment bool `json:"fragment"`
	// Every seat the team bought is taken, so the person will wait for one more, which these roles add (§20.9).
	SeatsFull     bool     `json:"seats_full,omitempty"`
	ApproverRoles []string `json:"approver_roles,omitempty"`
}

// An invitation to the team (sidecar_team_actions.go's comment).
func (self *SidecarTeam) Invite(requestJson string) (string, error) {
	return self.invite(requestJson, nil)
}

// Invites someone using the sign-in for the expected member.
func (self *SidecarTeam) InviteForMember(expectedMemberId string, requestJson string) (string, error) {
	return self.invite(requestJson, &expectedMemberId)
}

// Sends one invitation with the request's role and expiration defaults.
func (self *SidecarTeam) invite(requestJson string, expectedMemberId *string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			Email      string `json:"email"`
			Role       string `json:"role,omitempty"`
			ExpireDays int    `json:"expire_days,omitempty"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamInviteAnswer{}
		if !strings.Contains(request.Email, "@") {
			return self.answer(answer, sidecarTeamRequestRefusal("an invite names the invitee's email"))
		}
		if request.Role == "" {
			request.Role = "member"
		}
		if !sidecarTeamRoleValid(request.Role) {
			return self.answer(answer, sidecarTeamRequestRefusal("an invite's role is one of owner, admin, network_admin, it_admin, billing_admin, auditor and member"))
		}
		if request.ExpireDays == 0 {
			request.ExpireDays = self.settings.InviteDefaultExpireDays
		}
		body, err := sidecarTeamBody(&struct {
			Email      string `json:"email"`
			Role       string `json:"role"`
			ExpireDays int    `json:"expire_days"`
		}{Email: request.Email, Role: request.Role, ExpireDays: request.ExpireDays})
		if err != nil {
			return "", err
		}
		result := &struct {
			InviteId      *Id                    `json:"invite_id,omitempty"`
			InviteBearer  string                 `json:"invite_bearer,omitempty"`
			ExpireTime    *time.Time             `json:"expire_time,omitempty"`
			SeatsFull     bool                   `json:"seats_full,omitempty"`
			ApproverRoles []string               `json:"approver_roles,omitempty"`
			Error         *sidecarTeamRouteError `json:"error,omitempty"`
		}{}
		ctx, cancel := self.callCtx()
		defer cancel()
		var inviter *sidecarTeamInviter
		var inviterErr error
		_, refusal := self.callMemberRoute(ctx, expectedMemberId, func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error) {
			// a device that could let nobody in sends nothing
			if inviter, inviterErr = self.core.inviter(ctx); inviterErr != nil {
				return nil, inviterErr
			}
			return api.teamInviteFor(ctx, body, session)
		}, result)
		if inviterErr != nil {
			refusal = self.inviterRefusal(inviterErr)
		}
		if refusal != nil {
			return self.answer(answer, refusal)
		}
		if result.Error != nil {
			if expectedMemberId != nil {
				return self.answer(answer, &sidecarTeamRefusal{Code: sidecarTeamCodeRefused, Message: "the server refused the invitation"})
			}
			return self.answer(answer, self.routeRefusal(result.Error))
		}
		if result.InviteBearer == "" {
			// the server keeps no bearer to answer again with: this invite expires unspent
			return self.answer(answer, &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the answer carried no invite: invite the person again"})
		}
		expireAt := self.now().Add(time.Duration(request.ExpireDays) * 24 * time.Hour)
		if result.ExpireTime != nil {
			expireAt = *result.ExpireTime
		}
		link, refusal := self.inviteLink(ctx, inviter, result.InviteBearer, request.Email, request.Role, expireAt)
		if refusal != nil {
			return self.answer(answer, refusal)
		}
		answer.InviteId, answer.Invite, answer.ExpireMillis, answer.Fragment = result.InviteId, link, sidecarTeamMillis(result.ExpireTime), true
		answer.SeatsFull, answer.ApproverRoles = result.SeatsFull, result.ApproverRoles
		return self.answer(answer, nil)
	})
}

// PlanRemoveMember's answer.
type sidecarTeamPlanAnswer struct {
	sidecarTeamRefusal
	Plan *sidecarTeamRevokePlan `json:"plan,omitempty"`
}

// What a removal names: the member, and in its confirmation the plan that was shown.
type sidecarTeamRemoveRequest struct {
	MemberId *Id    `json:"member_id"`
	PlanId   string `json:"plan_id,omitempty"`
	// RemoveMember's: the person read which shared inboxes lose their keys and removes the member all the same.
	LoseInboxes bool `json:"lose_inboxes,omitempty"`
}

// The request of a removal, or the refusal of one naming no member.
func sidecarTeamRemoveRequestOf(requestJson string) (*sidecarTeamRemoveRequest, *sidecarTeamRefusal, error) {
	request := &sidecarTeamRemoveRequest{}
	if err := sidecarTeamDecode(requestJson, request); err != nil {
		return nil, nil, err
	}
	if request.MemberId == nil {
		return nil, sidecarTeamRequestRefusal("a removal names its member_id"), nil
	}
	return request, nil, nil
}

// The refusal of a member-device call that failed: a want of a paid seat, this device's own or api's, as upgrade with the
// limit's sentence.
func (self *SidecarTeam) coreRefusal(err error) *sidecarTeamRefusal {
	if self.ctx.Err() != nil || errors.Is(err, errSidecarTeamNoCore) {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeClosed, Message: self.boundedMessage(err.Error())}
	}
	if seats := sidecarTeamSeatsLimitOf(err); seats != nil {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeUpgrade, Message: self.boundedMessage(seats.sentence), LimitKey: seats.key, Limit: seats.limit}
	}
	return &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: self.boundedMessage(err.Error())}
}

// The MemberRevoke's plan (sidecar_team_actions.go's comment). Reads only the verified log: nothing is sent.
func (self *SidecarTeam) PlanRemoveMember(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request, refusal, err := sidecarTeamRemoveRequestOf(requestJson)
		if err != nil {
			return "", err
		}
		answer := &sidecarTeamPlanAnswer{}
		if refusal != nil {
			return self.answer(answer, refusal)
		}
		ctx, cancel := self.callCtx()
		defer cancel()
		plan, err := self.core.planMemberRevoke(ctx, sidecarTeamId(request.MemberId.id))
		if err != nil {
			return self.answer(answer, self.coreRefusal(err))
		}
		if plan != nil {
			plan.KeepsNote = sidecarTeamRemovedKeepsNote
		}
		answer.Plan = plan
		// a plan changes nothing, so it tells no listener
		answer.Ok = true
		return sidecarTeamJson(answer)
	})
}

// RemoveMember's answer: the server's denial, then the MemberRevoke.
type sidecarTeamRemoveAnswer struct {
	sidecarTeamRefusal
	MemberId *Id `json:"member_id,omitempty"`
	// The server denied the member now, or had already.
	Denied        bool `json:"denied,omitempty"`
	DeniedAlready bool `json:"denied_already,omitempty"`
	// The member was in the AdminSet: its MemberRevoke is an authority statement, k of n.
	AdminSet               bool  `json:"admin_set,omitempty"`
	DeactivatedClientCount int64 `json:"deactivated_client_count,omitempty"`
	RevokedAuthKeyCount    int64 `json:"revoked_auth_key_count,omitempty"`
	DeletedApiKeyCount     int64 `json:"deleted_api_key_count,omitempty"`
	// A revoked key was pre-approved: a copy of its bundle admits devices until its Delegation ends.
	BundleStillAdmits bool   `json:"bundle_still_admits,omitempty"`
	Note              string `json:"note,omitempty"`
	// The plan that holds the removal, beside the code inbox_keys.
	Plan *sidecarTeamRevokePlan `json:"plan,omitempty"`
	// What signing the MemberRevoke did; nil while it is owed.
	Revocation *sidecarTeamRevocation `json:"revocation,omitempty"`
	// The removal waits, nothing was done, and SuspendMember ends the access now; and whose removals come first.
	CanSuspend        bool  `json:"can_suspend,omitempty"`
	UnsignedMemberIds []*Id `json:"unsigned_member_ids,omitempty"`
}

// The member's removal, the person having confirmed its plan (sidecar_team_actions.go's comment).
func (self *SidecarTeam) RemoveMember(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request, refusal, err := sidecarTeamRemoveRequestOf(requestJson)
		if err != nil {
			return "", err
		}
		answer := &sidecarTeamRemoveAnswer{}
		if refusal != nil {
			return self.answer(answer, refusal)
		}
		memberId := request.MemberId
		if signed, ok := self.core.signedMembers(); ok && request.PlanId == "" && !request.LoseInboxes {
			if _, held := signed.role(sidecarTeamId(memberId.id)); held {
				// refused before the server denies anybody
				return self.answer(answer, sidecarTeamRequestRefusal("a removal names the plan_id that the person was shown"))
			}
		}
		result := &struct {
			MemberId               *Id                    `json:"member_id,omitempty"`
			AdminSet               bool                   `json:"admin_set,omitempty"`
			DeactivatedClientCount int64                  `json:"deactivated_client_count,omitempty"`
			RevokedAuthKeyCount    int64                  `json:"revoked_auth_key_count,omitempty"`
			DeletedApiKeyCount     int64                  `json:"deleted_api_key_count,omitempty"`
			BundleStillAdmits      bool                   `json:"bundle_still_admits,omitempty"`
			Note                   string                 `json:"note,omitempty"`
			Error                  *sidecarTeamRouteError `json:"error,omitempty"`
		}{}
		planCtx, cancel := self.callCtx()
		defer cancel()
		if _, refusal := self.credentialOf(self.currentApi()); refusal != nil {
			return self.answer(answer, refusal)
		}
		if !request.LoseInboxes {
			// before the server ends the member's credentials: their devices hand no key on after it, so a look that comes
			// later is too late, and a plan that can't be read holds the removal as a lost inbox does. A member the log does
			// not hold has no device in it, so no keys go with them
			plan, err := self.core.planMemberRevoke(planCtx, sidecarTeamId(memberId.id))
			switch {
			case errors.Is(err, errSidecarTeamPlanNoMember):
			case err != nil:
				refusal := self.coreRefusal(err)
				if refusal.Code != sidecarTeamCodeClosed {
					refusal = &sidecarTeamRefusal{Code: sidecarTeamCodeInboxKeys, Message: self.boundedMessage(sidecarTeamInboxesUnreadMessage + err.Error())}
				}
				answer.MemberId = memberId
				return self.answer(answer, refusal)
			case plan != nil && plan.heldBy() != "":
				plan.KeepsNote = sidecarTeamRemovedKeepsNote
				answer.MemberId, answer.Plan = memberId, plan
				return self.answer(answer, &sidecarTeamRefusal{Code: sidecarTeamCodeInboxKeys, Message: self.boundedMessage(plan.heldBy())})
			}
		}
		// signed before the server is asked, which denies nobody by a sign-in alone, in the person's own time
		signCtx, signCancel := self.signCtx()
		defer signCancel()
		held, err := self.core.holdMemberRemoval(signCtx, sidecarTeamId(memberId.id), request.PlanId, request.LoseInboxes)
		if errors.Is(err, errSidecarTeamPlanNoMember) && request.PlanId != "" {
			// gone from the log since the plan was shown, so only the server is left to deny them
			held, err = self.core.holdMemberRemoval(signCtx, sidecarTeamId(memberId.id), "", request.LoseInboxes)
		}
		if err != nil {
			answer.MemberId = memberId
			return self.answer(answer, self.coreRefusal(err))
		}
		body, err := sidecarTeamBody(&sidecarTeamMemberActBody{MemberId: memberId, Statement: held.statement})
		if err != nil {
			return "", err
		}
		ctx, cancel := self.callCtx()
		defer cancel()
		if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return api.teamMemberRemove(ctx, body)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		answer.MemberId = memberId
		switch {
		case result.Error != nil && strings.TrimSpace(result.Error.Message) == sidecarTeamNoSuchMemberMessage:
			answer.DeniedAlready = true
		case result.Error != nil:
			answer.CanSuspend, answer.UnsignedMemberIds = result.Error.CanSuspend, result.Error.UnsignedMemberIds
			return self.answer(answer, self.routeRefusal(result.Error))
		default:
			answer.Denied = true
			answer.AdminSet = result.AdminSet
			answer.DeactivatedClientCount, answer.RevokedAuthKeyCount = result.DeactivatedClientCount, result.RevokedAuthKeyCount
			answer.DeletedApiKeyCount = result.DeletedApiKeyCount
			answer.BundleStillAdmits, answer.Note = result.BundleStillAdmits, self.boundedMessage(result.Note)
		}
		if held.file == nil {
			// never admitted: the denial is all there is. Were the member added at a newer state than this device's, State
			// lists the removal as owed once it is read
			return self.answer(answer, nil)
		}
		// in its own time: the denial above has had the call's
		fileCtx, fileCancel := self.signCtx()
		defer fileCancel()
		revocation, err := held.file(fileCtx)
		if errors.Is(err, errSidecarTeamPlanNoMember) {
			// the log has no row and no device of the member, so the denial was the whole removal. Should the log be behind,
			// the state's owed removals name the member once it is not
			return self.answer(answer, nil)
		}
		if err != nil {
			// the denial stands; the removal is owed until a MemberRevoke lands
			refusal := self.coreRefusal(err)
			if refusal.Code != sidecarTeamCodeClosed {
				refusal.Code = sidecarTeamCodeSignatureOwed
			}
			self.Refresh()
			answer.sidecarTeamRefusal = *refusal
			return sidecarTeamJson(answer)
		}
		answer.Revocation = revocation
		return self.answer(answer, nil)
	})
}

// SuspendMember's and RestoreMember's answer.
type sidecarTeamSuspendAnswer struct {
	sidecarTeamRefusal
	MemberId *Id `json:"member_id,omitempty"`
	// The member's access is ended now.
	Suspended bool `json:"suspended"`
}

// The body of the routes that end a member's access or give it back.
type sidecarTeamMemberActBody struct {
	MemberId *Id `json:"member_id"`
	// this device's, for this act alone
	Statement []byte `json:"statement"`
}

// Ends the member's access at once, the person having confirmed it (sidecar_team_actions.go's comment). Asked again it
// answers the same.
func (self *SidecarTeam) SuspendMember(requestJson string) (string, error) {
	return self.setMemberSuspended(requestJson, sidecarTeamActSuspend, (*Api).teamMemberSuspend)
}

// Gives a suspended member their access back.
func (self *SidecarTeam) RestoreMember(requestJson string) (string, error) {
	return self.setMemberSuspended(requestJson, sidecarTeamActRestore, (*Api).teamMemberRestore)
}

func (self *SidecarTeam) setMemberSuspended(requestJson string, act string, route func(api *Api, ctx context.Context, body []byte) ([]byte, error)) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			MemberId *Id `json:"member_id"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamSuspendAnswer{}
		if request.MemberId == nil {
			return self.answer(answer, sidecarTeamRequestRefusal("the request names a member_id"))
		}
		if _, refusal := self.credentialOf(self.currentApi()); refusal != nil {
			return self.answer(answer, refusal)
		}
		signCtx, signCancel := self.signCtx()
		defer signCancel()
		statement, err := self.core.signMemberAct(signCtx, act, sidecarTeamId(request.MemberId.id), nil)
		if err != nil {
			return self.answer(answer, self.coreRefusal(err))
		}
		body, err := sidecarTeamBody(&sidecarTeamMemberActBody{MemberId: request.MemberId, Statement: statement})
		if err != nil {
			return "", err
		}
		result := &struct {
			MemberId  *Id                    `json:"member_id,omitempty"`
			Suspended bool                   `json:"suspended"`
			Error     *sidecarTeamRouteError `json:"error,omitempty"`
		}{}
		ctx, cancel := self.callCtx()
		defer cancel()
		if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return route(api, ctx, body)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		if result.Error != nil {
			return self.answer(answer, self.routeRefusal(result.Error))
		}
		answer.MemberId, answer.Suspended = result.MemberId, result.Suspended
		return self.answer(answer, nil)
	})
}

// See apiClientRemovalSigner: for the member that this Sidecar's device is of.
func (self *SidecarTeam) signClientRemoval(ctx context.Context, clientIds []*Id) ([]byte, error) {
	ctx, cancel := sidecarTeamTimeoutCtx(ctx, self.settings.CallTimeout+self.settings.PresenceTimeout)
	defer cancel()
	ids := []sidecarTeamId{}
	for _, clientId := range clientIds {
		ids = append(ids, sidecarTeamId(clientId.id))
	}
	return self.core.signMemberAct(ctx, sidecarTeamActRemoveClients, sidecarTeamId{}, ids)
}

// CreateAuthKey's answer.
type sidecarTeamAuthKeyAnswer struct {
	sidecarTeamRefusal
	AuthKeyId *Id `json:"auth_key_id,omitempty"`
	// ur-authkey-<id>-<secret>, with a pre-approved key's #<bundle>, shown once.
	AuthKey      string `json:"auth_key,omitempty"`
	ExpireMillis int64  `json:"expire_millis,omitempty"`
	// A pre-approved key's Delegation, 64 lowercase hex characters, which RevokeAuthKey ends.
	DelegationId string `json:"delegation_id,omitempty"`
	// Why the key has no name although the request gave one: the key was made and stands.
	NameUnsaved string `json:"name_unsaved,omitempty"`
}

// POST /network/auth-keys' body, which has no name for the key (§7.5).
type sidecarTeamAuthKeyRequest struct {
	DurationSeconds int64    `json:"duration_seconds"`
	MaxUses         int      `json:"max_uses"`
	Tags            []string `json:"tags,omitempty"`
	Ephemeral       bool     `json:"ephemeral,omitempty"`
	PreApproved     bool     `json:"pre_approved,omitempty"`
}

// A new auth key (sidecar_team_actions.go's comment).
func (self *SidecarTeam) CreateAuthKey(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		named := &struct {
			Name string `json:"name,omitempty"`
			sidecarTeamAuthKeyRequest
		}{}
		if err := sidecarTeamDecode(requestJson, named); err != nil {
			return "", err
		}
		// the route's body is the request without the name, which no server is sent
		request := &named.sidecarTeamAuthKeyRequest
		answer := &sidecarTeamAuthKeyAnswer{}
		tagIds := []sidecarTeamId{}
		for i, tag := range request.Tags {
			tagId, err := connect.ParseId(tag)
			if err != nil {
				return self.answer(answer, sidecarTeamRequestRefusal("a key's tags are tag ids, 32 hex digits each, with dashes or without"))
			}
			request.Tags[i] = idDigitsOf(tag)
			tagIds = append(tagIds, sidecarTeamId(tagId))
		}
		if request.PreApproved {
			if len(tagIds) == 0 {
				return self.answer(answer, sidecarTeamRequestRefusal("a pre-approved key names a tag, which its devices carry"))
			}
			// a Delegation this device could not sign is refused before the key exists
			checkCtx, checkCancel := self.callCtx()
			defer checkCancel()
			if err := self.core.preApprovalRefusal(checkCtx, tagIds); err != nil {
				return self.answer(answer, self.preApprovalRefusal(err))
			}
		}
		// a name that could never be filed is refused before the key exists, whose secret is shown once
		name, err := sidecarTeamAuthKeyNameOf(named.Name)
		if err != nil {
			return self.answer(answer, sidecarTeamRequestRefusal(err.Error()))
		}
		if name != "" {
			if refusal := self.authKeyNameRefusal(); refusal != nil {
				return self.answer(answer, refusal)
			}
		}
		body, err := sidecarTeamBody(request)
		if err != nil {
			return "", err
		}
		result := &struct {
			AuthKeyId  *Id                    `json:"auth_key_id,omitempty"`
			AuthKey    string                 `json:"auth_key,omitempty"`
			ExpireTime *time.Time             `json:"expire_time,omitempty"`
			Error      *sidecarTeamRouteError `json:"error,omitempty"`
		}{}
		ctx, cancel := self.callCtx()
		defer cancel()
		if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return api.teamAuthKeyCreate(ctx, body)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		if result.Error != nil {
			return self.answer(answer, self.routeRefusal(result.Error))
		}
		answer.AuthKeyId, answer.AuthKey, answer.ExpireMillis = result.AuthKeyId, result.AuthKey, sidecarTeamMillis(result.ExpireTime)
		if request.PreApproved {
			authKey, delegationId, refusal := self.preApproveAuthKey(tagIds, request.MaxUses, result.AuthKeyId, result.AuthKey, result.ExpireTime)
			if refusal != nil {
				return self.answer(&sidecarTeamAuthKeyAnswer{}, refusal)
			}
			answer.AuthKey, answer.DelegationId = authKey, hex.EncodeToString(delegationId)
		}
		if name != "" && result.AuthKeyId != nil {
			delegationId, _ := hex.DecodeString(answer.DelegationId)
			if err := self.nameAuthKey(result.AuthKeyId, delegationId, name); err != nil {
				answer.NameUnsaved = self.boundedMessage(err.Error())
			}
		}
		return self.answer(answer, nil)
	})
}

// The key the server made with the bundle this device's Delegation gives it, and the Delegation's id. One whose Delegation
// failed is revoked, since nobody is given it, and so nothing usable is left.
func (self *SidecarTeam) preApproveAuthKey(tagIds []sidecarTeamId, maxUses int, authKeyId *Id, bearer string, expireTime *time.Time) (string, []byte, *sidecarTeamRefusal) {
	if authKeyId == nil || expireTime == nil {
		return "", nil, &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the server's answer names no key to pre-approve"}
	}
	settings := self.settings.PreApproval
	ctx, cancel := sidecarTeamTimeoutCtx(self.ctx, self.settings.CallTimeout+self.settings.PresenceTimeout+settings.LandTimeout+settings.DeliverTimeout)
	defer cancel()
	authKey, delegationId, err := self.core.preApproveAuthKey(ctx, &sidecarTeamPreApprovalArgs{
		AuthKey:  bearer,
		TagIds:   tagIds,
		MaxUses:  maxUses,
		NotAfter: *expireTime,
		Settings: settings,
	})
	if err == nil {
		return authKey, delegationId, nil
	}
	refusal := self.preApprovalRefusal(err)
	if body, err := sidecarTeamBody(&struct {
		AuthKeyId *Id `json:"auth_key_id"`
	}{AuthKeyId: authKeyId}); err == nil {
		revokeCtx, revokeCancel := self.callCtx()
		defer revokeCancel()
		// left standing it enrolls devices that wait for a person's approval, and nobody holds it
		_ = self.call(revokeCtx, func(ctx context.Context, api *Api) ([]byte, error) {
			return api.teamAuthKeyRevoke(ctx, body)
		}, &struct{}{})
	}
	return "", nil, refusal
}

// The refusal of a pre-approved key this device did not sign.
func (self *SidecarTeam) preApprovalRefusal(err error) *sidecarTeamRefusal {
	refusal := self.coreRefusal(err)
	var unlock *sidecarTeamError
	switch {
	case errors.As(err, &unlock):
		// the person knows, or the id says it all
		return &sidecarTeamRefusal{Code: unlock.code, PresenceId: unlock.presenceId}
	case errors.Is(err, errSidecarTeamPreApproval):
		refusal.Code = sidecarTeamCodeNotBuilt
	case errors.Is(err, errSidecarTeamPreApprovalRefused):
		refusal.Code = sidecarTeamCodeRefused
	}
	return refusal
}

// Why a new key's name could not be filed, nil where it could: the key is then not made, since its secret is shown once.
func (self *SidecarTeam) authKeyNameRefusal() *sidecarTeamRefusal {
	ctx, cancel := self.callCtx()
	defer cancel()
	err := self.core.authKeyNameRefusal(ctx)
	if err == nil {
		return nil
	}
	refusal := self.coreRefusal(fmt.Errorf("%w: nothing was made", err))
	if errors.Is(err, errSidecarTeamAuthKeyNames) {
		refusal.Code = sidecarTeamCodeNotBuilt
	}
	return refusal
}

// Files authKeyId's name in the network's encrypted config, or removes it for an empty one, in a call's own time.
func (self *SidecarTeam) nameAuthKey(authKeyId *Id, delegationId []byte, name string) error {
	ctx, cancel := self.callCtx()
	defer cancel()
	return self.core.nameAuthKey(ctx, sidecarTeamId(authKeyId.id), delegationId, name)
}

// RevokeAuthKey's answer.
type sidecarTeamAuthKeyRevokeAnswer struct {
	sidecarTeamRefusal
	BundleStillAdmits bool   `json:"bundle_still_admits,omitempty"`
	Note              string `json:"note,omitempty"`
	// The Delegation's end is signed and kept, and goes to the log again.
	Pending bool `json:"pending,omitempty"`
}

// Revokes an auth key's bearer, and a pre-approved one's Delegation (sidecar_team_actions.go's comment).
func (self *SidecarTeam) RevokeAuthKey(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		named := &struct {
			AuthKeyId    *Id    `json:"auth_key_id"`
			DelegationId string `json:"delegation_id"`
		}{}
		if err := sidecarTeamDecode(requestJson, named); err != nil {
			return "", err
		}
		answer := &sidecarTeamAuthKeyRevokeAnswer{}
		delegationId, err := hex.DecodeString(named.DelegationId)
		if err != nil || (len(delegationId) != 0 && len(delegationId) != sha256.Size) {
			return self.answer(answer, sidecarTeamRequestRefusal("a delegation_id is 64 hex characters"))
		}
		if named.AuthKeyId == nil && len(delegationId) == 0 {
			return self.answer(answer, sidecarTeamRequestRefusal("a revoke names its auth_key_id"))
		}
		if len(delegationId) != 0 {
			// the authority every copy of the key carries ends first: the key's bearer alone admits nobody
			ctx, cancel := self.signCtx()
			defer cancel()
			pending, err := self.core.endPreApproval(ctx, delegationId)
			if err != nil {
				return self.answer(answer, self.preApprovalRefusal(err))
			}
			if answer.Pending = pending; named.AuthKeyId == nil {
				answer.BundleStillAdmits = pending
				return self.answer(answer, nil)
			}
		}
		// the route's body is the key's id alone
		request := &struct {
			AuthKeyId *Id `json:"auth_key_id"`
		}{AuthKeyId: named.AuthKeyId}
		body, err := sidecarTeamBody(request)
		if err != nil {
			return "", err
		}
		result := &struct {
			BundleStillAdmits bool                   `json:"bundle_still_admits"`
			Note              string                 `json:"note,omitempty"`
			Error             *sidecarTeamRouteError `json:"error,omitempty"`
		}{}
		ctx, cancel := self.callCtx()
		defer cancel()
		if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return api.teamAuthKeyRevoke(ctx, body)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		if result.Error != nil {
			return self.answer(answer, self.routeRefusal(result.Error))
		}
		if len(delegationId) == 0 {
			answer.BundleStillAdmits, answer.Note = result.BundleStillAdmits, self.boundedMessage(result.Note)
		} else {
			answer.BundleStillAdmits = answer.Pending
		}
		if named, ok := self.core.authKeyNames(ctx)[sidecarTeamId(request.AuthKeyId.id)]; ok && len(named.delegationId) == 0 {
			// the key is ended either way; a name left behind labels nothing, and the config's bound drops it in time. The
			// devices that a pre-approved key let in go on showing its name
			_ = self.nameAuthKey(request.AuthKeyId, nil, "")
		}
		return self.answer(answer, nil)
	})
}

// The OAuth client actions' answer.
type sidecarTeamOauthClientAnswer struct {
	sidecarTeamRefusal
	OauthClientId *Id    `json:"oauth_client_id,omitempty"`
	ClientId      string `json:"client_id,omitempty"`
	// ur_sk_<secret>, shown once.
	ClientSecret string   `json:"client_secret,omitempty"`
	Scopes       []string `json:"scopes,omitempty"`
}

// A new OAuth client for CI (sidecar_team_actions.go's comment).
func (self *SidecarTeam) CreateOauthClient(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			Scopes []string `json:"scopes"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamOauthClientAnswer{}
		if len(request.Scopes) == 0 {
			return self.answer(answer, sidecarTeamRequestRefusal("an OAuth client names its scopes"))
		}
		body, err := sidecarTeamBody(request)
		if err != nil {
			return "", err
		}
		result := &struct {
			OauthClientId *Id                    `json:"oauth_client_id,omitempty"`
			ClientId      string                 `json:"client_id,omitempty"`
			ClientSecret  string                 `json:"client_secret,omitempty"`
			Scopes        []string               `json:"scopes,omitempty"`
			Error         *sidecarTeamRouteError `json:"error,omitempty"`
		}{}
		ctx, cancel := self.callCtx()
		defer cancel()
		if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return api.teamOauthClientCreate(ctx, body)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		if result.Error != nil {
			return self.answer(answer, self.routeRefusal(result.Error))
		}
		answer.OauthClientId, answer.ClientId, answer.ClientSecret = result.OauthClientId, result.ClientId, result.ClientSecret
		answer.Scopes = result.Scopes
		return self.answer(answer, nil)
	})
}

// Ends an OAuth client (sidecar_team_actions.go's comment).
func (self *SidecarTeam) RevokeOauthClient(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			OauthClientId *Id `json:"oauth_client_id"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamOauthClientAnswer{}
		if request.OauthClientId == nil {
			return self.answer(answer, sidecarTeamRequestRefusal("a revoke names its oauth_client_id"))
		}
		body, err := sidecarTeamBody(request)
		if err != nil {
			return "", err
		}
		result := &struct {
			OauthClientId *Id                    `json:"oauth_client_id,omitempty"`
			Error         *sidecarTeamRouteError `json:"error,omitempty"`
		}{}
		ctx, cancel := self.callCtx()
		defer cancel()
		if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return api.teamOauthClientRevoke(ctx, body)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		if result.Error != nil {
			return self.answer(answer, self.routeRefusal(result.Error))
		}
		answer.OauthClientId = result.OauthClientId
		return self.answer(answer, nil)
	})
}

// AddIdp's answer.
type sidecarTeamIdpAnswer struct {
	sidecarTeamRefusal
	IdpId *Id `json:"idp_id,omitempty"`
}

// The team's OIDC IdP (sidecar_team_actions.go's comment). The secret goes to the server in the body alone and is never
// kept here.
func (self *SidecarTeam) AddIdp(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			Issuer       string `json:"issuer"`
			ClientId     string `json:"client_id"`
			ClientAuth   string `json:"client_auth"`
			ClientSecret string `json:"client_secret,omitempty"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamIdpAnswer{}
		if request.Issuer == "" || request.ClientId == "" || request.ClientAuth == "" {
			return self.answer(answer, sidecarTeamRequestRefusal("an IdP names its issuer, client_id and client_auth"))
		}
		body, err := sidecarTeamBody(request)
		request.ClientSecret = ""
		if err != nil {
			return "", err
		}
		result := &struct {
			IdpId *Id                    `json:"idp_id,omitempty"`
			Error *sidecarTeamRouteError `json:"error,omitempty"`
		}{}
		ctx, cancel := self.callCtx()
		defer cancel()
		refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return api.teamIdpCreate(ctx, body)
		}, result)
		clear(body)
		if refusal != nil {
			return self.answer(answer, refusal)
		}
		if result.Error != nil {
			return self.answer(answer, self.routeRefusal(result.Error))
		}
		answer.IdpId = result.IdpId
		self.learn(func(session *sidecarTeamSession) {
			session.idp = &sidecarTeamIdp{IdpId: result.IdpId, Issuer: request.Issuer, ClientId: request.ClientId, ClientAuth: request.ClientAuth}
		})
		return self.answer(answer, nil)
	})
}

// SetScimToken's answer.
type sidecarTeamScimAnswer struct {
	sidecarTeamRefusal
	// ur-scim-<secret>, the team's new SCIM bearer, shown once.
	ScimBearer string `json:"scim_bearer,omitempty"`
	ScimUrl    string `json:"scim_url,omitempty"`
	ScimOn     bool   `json:"scim_on"`
	Removed    bool   `json:"removed,omitempty"`
}

// The team's SCIM bearer, or SCIM off (sidecar_team_actions.go's comment).
func (self *SidecarTeam) SetScimToken(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			Remove bool `json:"remove,omitempty"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		body, err := sidecarTeamBody(request)
		if err != nil {
			return "", err
		}
		result := &struct {
			ScimBearer string                 `json:"scim_bearer,omitempty"`
			ScimUrl    string                 `json:"scim_url,omitempty"`
			ScimOn     bool                   `json:"scim_on"`
			Removed    bool                   `json:"removed,omitempty"`
			Error      *sidecarTeamRouteError `json:"error,omitempty"`
		}{}
		answer := &sidecarTeamScimAnswer{}
		ctx, cancel := self.callCtx()
		defer cancel()
		if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return api.teamScimToken(ctx, body)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		if result.Error != nil {
			return self.answer(answer, self.routeRefusal(result.Error))
		}
		answer.ScimBearer, answer.ScimUrl, answer.ScimOn, answer.Removed = result.ScimBearer, result.ScimUrl, result.ScimOn, result.Removed
		self.learn(func(session *sidecarTeamSession) {
			session.scim = &sidecarTeamScim{On: result.ScimOn, Url: result.ScimUrl}
		})
		return self.answer(answer, nil)
	})
}

// One queued SCIM change.
type sidecarTeamScimChange struct {
	ChangeId *Id    `json:"change_id"`
	MemberId *Id    `json:"member_id,omitempty"`
	Kind     string `json:"kind"`
	// The change's detail as the server answers it, by kind.
	Detail       json.RawMessage `json:"detail,omitempty"`
	CreateMillis int64           `json:"create_millis,omitempty"`
}

// ScimChanges' answer.
type sidecarTeamScimChangesAnswer struct {
	sidecarTeamRefusal
	Changes []*sidecarTeamScimChange `json:"changes,omitempty"`
	More    bool                     `json:"more,omitempty"`
}

// A page of the team's queued SCIM changes (sidecar_team_actions.go's comment).
func (self *SidecarTeam) ScimChanges(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			After *Id `json:"after,omitempty"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		after := ""
		if request.After != nil {
			after = request.After.String()
		}
		result := &struct {
			Changes []*struct {
				ChangeId   *Id             `json:"change_id"`
				MemberId   *Id             `json:"member_id,omitempty"`
				Kind       string          `json:"kind"`
				Detail     json.RawMessage `json:"detail,omitempty"`
				CreateTime *time.Time      `json:"create_time"`
			} `json:"changes"`
			More bool `json:"more,omitempty"`
		}{}
		answer := &sidecarTeamScimChangesAnswer{Changes: []*sidecarTeamScimChange{}}
		ctx, cancel := self.callCtx()
		defer cancel()
		if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return api.teamScimChanges(ctx, after)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		for _, change := range result.Changes {
			if change == nil || change.ChangeId == nil {
				continue
			}
			answer.Changes = append(answer.Changes, &sidecarTeamScimChange{
				ChangeId: change.ChangeId, MemberId: change.MemberId, Kind: change.Kind, Detail: change.Detail,
				CreateMillis: sidecarTeamMillis(change.CreateTime),
			})
		}
		answer.More = result.More
		answer.Ok = true
		return sidecarTeamJson(answer)
	})
}

// The domain actions' answer.
type sidecarTeamDomainAnswer struct {
	sidecarTeamRefusal
	Domain  *sidecarTeamDomain `json:"domain,omitempty"`
	Removed bool               `json:"removed,omitempty"`
}

// One domain action: route with {domain}, its answer kept as what this session learned of the domain, or a removal
// taking it out.
func (self *SidecarTeam) domainAct(requestJson string, remove bool, route func(api *Api) func(ctx context.Context, body []byte) ([]byte, error)) (string, error) {
	request := &struct {
		Domain string `json:"domain"`
	}{}
	if err := sidecarTeamDecode(requestJson, request); err != nil {
		return "", err
	}
	answer := &sidecarTeamDomainAnswer{}
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(request.Domain)), ".")
	if name == "" {
		return self.answer(answer, sidecarTeamRequestRefusal("a domain action names its domain"))
	}
	body, err := sidecarTeamBody(&struct {
		Domain string `json:"domain"`
	}{Domain: name})
	if err != nil {
		return "", err
	}
	result := &struct {
		Domain *struct {
			Domain     string     `json:"domain"`
			TxtName    string     `json:"txt_name"`
			TxtValue   string     `json:"txt_value"`
			Verified   bool       `json:"verified"`
			VerifyTime *time.Time `json:"verify_time,omitempty"`
			CheckTime  *time.Time `json:"check_time,omitempty"`
			FailTime   *time.Time `json:"fail_time,omitempty"`
		} `json:"domain,omitempty"`
		Removed bool                   `json:"removed,omitempty"`
		Error   *sidecarTeamRouteError `json:"error,omitempty"`
	}{}
	ctx, cancel := self.callCtx()
	defer cancel()
	if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
		return route(api)(ctx, body)
	}, result); refusal != nil {
		return self.answer(answer, refusal)
	}
	if result.Error != nil {
		return self.answer(answer, self.routeRefusal(result.Error))
	}
	answer.Removed = result.Removed
	if result.Domain != nil {
		answer.Domain = &sidecarTeamDomain{
			Domain: result.Domain.Domain, Verified: result.Domain.Verified, TxtName: result.Domain.TxtName,
			TxtValue: result.Domain.TxtValue, VerifyMillis: sidecarTeamMillis(result.Domain.VerifyTime),
			CheckMillis: sidecarTeamMillis(result.Domain.CheckTime), FailMillis: sidecarTeamMillis(result.Domain.FailTime),
		}
	}
	self.learn(func(session *sidecarTeamSession) {
		switch {
		case remove:
			delete(session.domains, name)
		case answer.Domain != nil && answer.Domain.Domain != "":
			learned := *answer.Domain
			session.domains[answer.Domain.Domain] = &learned
		}
	})
	return self.answer(answer, nil)
}

// A domain to verify (sidecar_team_actions.go's comment).
func (self *SidecarTeam) AddDomain(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.domainAct(requestJson, false, func(api *Api) func(ctx context.Context, body []byte) ([]byte, error) {
			return api.teamDomainAdd
		})
	})
}

// A domain's TXT record looked up (sidecar_team_actions.go's comment).
func (self *SidecarTeam) VerifyDomain(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.domainAct(requestJson, false, func(api *Api) func(ctx context.Context, body []byte) ([]byte, error) {
			return api.teamDomainVerify
		})
	})
}

// A domain removed (sidecar_team_actions.go's comment).
func (self *SidecarTeam) RemoveDomain(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.domainAct(requestJson, true, func(api *Api) func(ctx context.Context, body []byte) ([]byte, error) {
			return api.teamDomainRemove
		})
	})
}

// One admin event as the log's readers see it.
type sidecarTeamAdminEvent struct {
	Seq         int64  `json:"seq"`
	EventMillis int64  `json:"event_millis"`
	ActorKind   string `json:"actor_kind"`
	ActorId     *Id    `json:"actor_id,omitempty"`
	Action      string `json:"action"`
	TargetKind  string `json:"target_kind"`
	TargetId    *Id    `json:"target_id,omitempty"`
	Result      string `json:"result"`
	RequestId   *Id    `json:"request_id,omitempty"`
	// The chain values as the server answers them, lowercase hex.
	PrevSha256  string `json:"prev_sha256"`
	ChainSha256 string `json:"chain_sha256"`
}

// AdminEvents' answer.
type sidecarTeamAdminEventsAnswer struct {
	sidecarTeamRefusal
	Events []*sidecarTeamAdminEvent `json:"events,omitempty"`
	More   bool                     `json:"more,omitempty"`
}

// A page of the team's admin events (sidecar_team_actions.go's comment).
func (self *SidecarTeam) AdminEvents(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			After int64 `json:"after,omitempty"`
			Limit int   `json:"limit,omitempty"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		limit := request.Limit
		if limit <= 0 {
			limit = self.settings.AdminEventPageCount
		}
		result := &struct {
			Events []*struct {
				Seq         int64      `json:"seq"`
				EventTime   *time.Time `json:"event_time"`
				ActorKind   string     `json:"actor_kind"`
				ActorId     *Id        `json:"actor_id,omitempty"`
				Action      string     `json:"action"`
				TargetKind  string     `json:"target_kind"`
				TargetId    *Id        `json:"target_id,omitempty"`
				Result      string     `json:"result"`
				RequestId   *Id        `json:"request_id,omitempty"`
				PrevSha256  string     `json:"prev_sha256"`
				ChainSha256 string     `json:"chain_sha256"`
			} `json:"events"`
			More bool `json:"more"`
		}{}
		answer := &sidecarTeamAdminEventsAnswer{Events: []*sidecarTeamAdminEvent{}}
		ctx, cancel := self.callCtx()
		defer cancel()
		if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return api.teamAdminEvents(ctx, max(request.After, 0), limit)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		for _, event := range result.Events {
			if event == nil {
				continue
			}
			answer.Events = append(answer.Events, &sidecarTeamAdminEvent{
				Seq: event.Seq, EventMillis: sidecarTeamMillis(event.EventTime), ActorKind: event.ActorKind,
				ActorId: event.ActorId, Action: event.Action, TargetKind: event.TargetKind, TargetId: event.TargetId,
				Result: event.Result, RequestId: event.RequestId, PrevSha256: event.PrevSha256, ChainSha256: event.ChainSha256,
			})
		}
		answer.More = result.More
		answer.Ok = true
		return sidecarTeamJson(answer)
	})
}

// One SIEM webhook.
type sidecarTeamWebhook struct {
	WebhookId *Id    `json:"webhook_id"`
	Url       string `json:"url"`
	// The newest admin event's seq it has received.
	DeliveredSeq int64 `json:"delivered_seq"`
	FailMillis   int64 `json:"fail_millis,omitempty"`
	NextMillis   int64 `json:"next_millis,omitempty"`
}

// The webhook actions' answer.
type sidecarTeamWebhookAnswer struct {
	sidecarTeamRefusal
	WebhookId *Id `json:"webhook_id,omitempty"`
	// The added webhook's HMAC-SHA256 key, shown once.
	SigningKey string                `json:"signing_key,omitempty"`
	Removed    bool                  `json:"removed,omitempty"`
	Webhooks   []*sidecarTeamWebhook `json:"webhooks,omitempty"`
}

// One POST /network/audit-webhook with request, answered with the team's webhooks after it.
func (self *SidecarTeam) webhookAct(request any, changes bool) (string, error) {
	body, err := sidecarTeamBody(request)
	if err != nil {
		return "", err
	}
	result := &struct {
		WebhookId  *Id    `json:"webhook_id,omitempty"`
		SigningKey string `json:"signing_key,omitempty"`
		Removed    bool   `json:"removed,omitempty"`
		Webhooks   []*struct {
			WebhookId    *Id        `json:"webhook_id"`
			Url          string     `json:"url"`
			DeliveredSeq int64      `json:"delivered_seq"`
			FailTime     *time.Time `json:"fail_time,omitempty"`
			NextTime     *time.Time `json:"next_time,omitempty"`
		} `json:"webhooks"`
		Error *sidecarTeamRouteError `json:"error,omitempty"`
	}{}
	answer := &sidecarTeamWebhookAnswer{Webhooks: []*sidecarTeamWebhook{}}
	ctx, cancel := self.callCtx()
	defer cancel()
	if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
		return api.teamAuditWebhook(ctx, body)
	}, result); refusal != nil {
		return self.answer(answer, refusal)
	}
	if result.Error != nil {
		return self.answer(answer, self.routeRefusal(result.Error))
	}
	answer.WebhookId, answer.SigningKey, answer.Removed = result.WebhookId, result.SigningKey, result.Removed
	for _, webhook := range result.Webhooks {
		if webhook == nil || webhook.WebhookId == nil {
			continue
		}
		answer.Webhooks = append(answer.Webhooks, &sidecarTeamWebhook{
			WebhookId: webhook.WebhookId, Url: webhook.Url, DeliveredSeq: webhook.DeliveredSeq,
			FailMillis: sidecarTeamMillis(webhook.FailTime), NextMillis: sidecarTeamMillis(webhook.NextTime),
		})
	}
	if !changes {
		answer.Ok = true
		return sidecarTeamJson(answer)
	}
	return self.answer(answer, nil)
}

// The team's SIEM webhooks (sidecar_team_actions.go's comment).
func (self *SidecarTeam) AuditWebhooks() (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.webhookAct(&struct{}{}, false)
	})
}

// A SIEM webhook added (sidecar_team_actions.go's comment).
func (self *SidecarTeam) AddAuditWebhook(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			Url string `json:"url"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		if strings.TrimSpace(request.Url) == "" {
			return self.answer(&sidecarTeamWebhookAnswer{}, sidecarTeamRequestRefusal("a webhook names its url"))
		}
		return self.webhookAct(request, true)
	})
}

// A SIEM webhook removed (sidecar_team_actions.go's comment).
func (self *SidecarTeam) RemoveAuditWebhook(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			WebhookId *Id `json:"webhook_id"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		if request.WebhookId == nil {
			return self.answer(&sidecarTeamWebhookAnswer{}, sidecarTeamRequestRefusal("a removal names its webhook_id"))
		}
		return self.webhookAct(&struct {
			RemoveWebhookId *Id `json:"remove_webhook_id"`
		}{RemoveWebhookId: request.WebhookId}, true)
	})
}
