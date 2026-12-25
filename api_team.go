package sdk

// The Api's calls of the team routes the server serves (DESIGN.md §7.5-§7.11, §7.17's Network, role-gated list;
// §12.8's GET /network/dns; §20.14's usage and §20.5's team checkout), which the Account and Team screens reach through
// SidecarTeam (sidecar_team.go). One unexported method a route, so the gomobile and C surfaces bind the view
// controller alone:
//
//	POST /network/team-create            teamCreate
//	POST /network/team-checkout          teamCheckout
//	GET  /network/team-seats             teamSeats
//	POST /network/team-seat-quote        teamSeatQuote
//	POST /network/team-seat-approve      teamSeatApprove
//	POST /network/team-seat-remove       teamSeatRemove
//	POST /auth/network-switch            teamNetworkSwitch
//	GET  /account/networks               teamNetworksFor
//	GET  /network/team-settings          teamSettingsFor
//	GET  /network/members                teamMembers(after)
//	POST /network/member-invite          teamInvite
//	POST /network/member-invite-accept   teamInviteAccept
//	POST /network/member-remove          teamMemberRemove
//	GET  /network/auth-keys              teamAuthKeys
//	POST /network/auth-keys              teamAuthKeyCreate
//	POST /network/auth-key-revoke        teamAuthKeyRevoke
//	GET  /network/oauth-clients          teamOauthClients
//	POST /network/oauth-clients          teamOauthClientCreate
//	POST /network/oauth-client-revoke    teamOauthClientRevoke
//	POST /network/idp                    teamIdpCreate
//	POST /network/idp-remove             teamIdpRemove
//	POST /network/scim-token             teamScimToken
//	POST /network/sso-required           teamSsoRequired
//	GET  /network/scim-changes           teamScimChanges(after)
//	POST /network/domain-add             teamDomainAdd
//	POST /network/domain-verify          teamDomainVerify
//	POST /network/domain-remove          teamDomainRemove
//	GET  /network/dns                    teamDns
//	GET  /network/admin-events           teamAdminEvents(after, limit)
//	POST /network/audit-webhook          teamAuditWebhook
//	GET  /network/usage                  teamUsage(count)
//	GET  /network/clients                teamClients
//
// Each sends its route's JSON body as the caller built it and answers the route's body as it came, so the formats stay
// the server's own (its handlers' Args and Result types). Every one of these routes is an admin route of
// api_network_credential.go's table, so requestByJwt sends the network credential, the person's own sign-in, never a
// device's client token, and refuses with ErrNetworkCredentialRequired before sending where the Api holds none. A
// refusal is connect's *HttpStatusError as it came: a 403 RolePermissionRefused leaves the person signed in, a 402
// names the QuotaRefusal of a network outside the team tier, and a confirmed 401 rejects the network credential as any
// admin call's does. The member-bound variants send a captured network credential through the same transport, and
// refuse the same way before sending where the capture holds none.
// The answers of create routes hold credentials shown once (an invite's bearer, an auth key, an
// OAuth client's secret, a SCIM bearer, a webhook's signing key, a switched network's sign-in token): nothing here
// logs a body.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/urnetwork/connect"
)

// The network credential and installed transports of one member-bound call.
type apiTeamMemberSession struct {
	api         *Api
	target      networkRenewalTarget
	httpGetRaw  connect.HttpGetRawFunction
	httpPostRaw connect.HttpPostRawFunction
}

// Reads the credential and transport bindings together. An installed device
// can replace them together as part of its auth publication.
func (self *Api) captureTeamMemberSession() *apiTeamMemberSession {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return &apiTeamMemberSession{
		api: self,
		target: networkRenewalTarget{
			byJwt:      self.networkByJwt,
			generation: self.networkByJwtGeneration,
			store:      self.networkByJwtStore,
		},
		httpGetRaw:  self.httpGetRaw,
		httpPostRaw: self.httpPostRaw,
	}
}

// Sends the captured credential over the installed GET or POST transport (a
// nil body selects GET). The default is the same immutable client strategy
// the ordinary API transport uses. The caller attributes any rejection.
// Every route a member-bound call sends administers the network, so a capture
// without the network credential is refused with ErrNetworkCredentialRequired
// naming the route, before anything is sent, as requestByJwt refuses an admin
// route; the client token is never sent in its place (AUTHZ-CLIENT.md).
func (self *apiTeamMemberSession) send(ctx context.Context, requestUrl string, requestBody []byte) (result []byte, err error) {
	defer func() {
		if recover() != nil {
			// The transport's panic can contain request details.
			result, err = nil, errApiRequestFailed
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	byJwt := self.target.byJwt
	if !isNetworkCredential(byJwt) {
		method := http.MethodPost
		if requestBody == nil {
			method = http.MethodGet
		}
		path, _ := self.api.apiRequestPath(requestUrl)
		return nil, fmt.Errorf("%w: %s %s", ErrNetworkCredentialRequired, method, path)
	}
	ctx = self.api.clientInfoContext(ctx)
	switch {
	case requestBody == nil && self.httpGetRaw != nil:
		result, err = self.httpGetRaw(ctx, requestUrl, byJwt)
	case requestBody == nil:
		result, err = connect.HttpGetWithStrategyRaw(ctx, self.api.clientStrategy, requestUrl, byJwt)
	case self.httpPostRaw != nil:
		result, err = self.httpPostRaw(ctx, requestUrl, requestBody, byJwt)
	default:
		result, err = connect.HttpPostWithStrategyRaw(ctx, self.api.clientStrategy, requestUrl, requestBody, byJwt)
	}
	noteCantReachApiResult(err)
	return result, err
}

// One GET of a team route with the Api's current credential, which requestByJwt replaces by the network credential.
func (self *Api) teamGet(ctx context.Context, requestUrl string) ([]byte, error) {
	return self.getHttpGetRaw()(ctx, requestUrl, self.GetByJwt())
}

// One POST of a team route, requestBody its JSON, with the Api's current credential, which requestByJwt replaces by
// the network credential.
func (self *Api) teamPost(ctx context.Context, requestUrl string, requestBody []byte) ([]byte, error) {
	return self.getHttpPostRaw()(ctx, requestUrl, requestBody, self.GetByJwt())
}

// requestUrl with query's values, when it has any.
func teamRequestUrl(requestUrl string, query url.Values) string {
	if len(query) == 0 {
		return requestUrl
	}
	return requestUrl + "?" + query.Encode()
}

// POST /network/team-create {network_name?}: the caller's own network converted into a team in place, the caller its
// first Owner, answered with the caller's sign-in re-minted as that membership.
func (self *Api) teamCreate(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/team-create", self.apiUrl), requestBody)
}

// POST /network/team-checkout {ui_mode, redirect_on_completion}: the Stripe Checkout that buys the team tier.
func (self *Api) teamCheckout(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/team-checkout", self.apiUrl), requestBody)
}

// GET /network/team-seats: the team's bought seats and the joins that wait for one, an Owner's, an Admin's or a Billing
// admin's.
func (self *Api) teamSeats(ctx context.Context) ([]byte, error) {
	return self.teamGet(ctx, fmt.Sprintf("%s/network/team-seats", self.apiUrl))
}

// POST /network/team-seat-quote {seats}: what more seats cost, charging nothing; the Owner's or a Billing admin's, as
// the two below.
func (self *Api) teamSeatQuote(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/team-seat-quote", self.apiUrl), requestBody)
}

// POST /network/team-seat-approve {order_id}: buys a quote's seats, once.
func (self *Api) teamSeatApprove(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/team-seat-approve", self.apiUrl), requestBody)
}

// POST /network/team-seat-remove {seats, renews}: stops seats renewing at the period's end.
func (self *Api) teamSeatRemove(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/team-seat-remove", self.apiUrl), requestBody)
}

// POST /network/team-seat-checkout {seats, ui_mode, redirect_on_completion}: the Stripe Checkout of the first further
// seats of a team whose included ones a store bills.
func (self *Api) teamSeatCheckout(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/team-seat-checkout", self.apiUrl), requestBody)
}

// POST /auth/network-switch {network_id}: the person's sign-in token for another network it signs in to.
func (self *Api) teamNetworkSwitch(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/auth/network-switch", self.apiUrl), requestBody)
}

// GET /account/networks lists only the captured person's own sign-ins.
func (self *Api) teamNetworksFor(ctx context.Context, session *apiTeamMemberSession) ([]byte, error) {
	return session.send(ctx, self.apiUrl+"/account/networks", nil)
}

// GET /network/team-settings reads this team's nonsecret settings for the captured Owner or Admin.
func (self *Api) teamSettingsFor(ctx context.Context, session *apiTeamMemberSession) ([]byte, error) {
	return session.send(ctx, self.apiUrl+"/network/team-settings", nil)
}

// GET /network/members?after=<member_id>: a page of the team's members, the first for an empty after.
func (self *Api) teamMembers(ctx context.Context, after string) ([]byte, error) {
	return self.teamMembersFor(ctx, after, nil)
}

// Reads a members page with the captured session when one is supplied.
func (self *Api) teamMembersFor(ctx context.Context, after string, session *apiTeamMemberSession) ([]byte, error) {
	query := url.Values{}
	if after != "" {
		query.Set("after", after)
	}
	requestUrl := teamRequestUrl(fmt.Sprintf("%s/network/members", self.apiUrl), query)
	if session != nil {
		return session.send(ctx, requestUrl, nil)
	}
	return self.teamGet(ctx, requestUrl)
}

// POST /network/member-invite {email, role, expire_days}.
func (self *Api) teamInvite(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamInviteFor(ctx, requestBody, nil)
}

// Sends an invitation with the captured session when one is supplied.
func (self *Api) teamInviteFor(ctx context.Context, requestBody []byte, session *apiTeamMemberSession) ([]byte, error) {
	requestUrl := fmt.Sprintf("%s/network/member-invite", self.apiUrl)
	if session != nil {
		return session.send(ctx, requestUrl, requestBody)
	}
	return self.teamPost(ctx, requestUrl, requestBody)
}

// POST /network/member-invite-accept {invite_bearer}: the invitee's own sign-in joins the team. The body holds the
// bearer alone, never an invite's client-only fragment, which the caller checks before it builds the body.
func (self *Api) teamInviteAccept(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/member-invite-accept", self.apiUrl), requestBody)
}

// POST /network/member-remove {member_id}: the server's denial at once, the MemberRevoke owed to an admin device.
func (self *Api) teamMemberRemove(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/member-remove", self.apiUrl), requestBody)
}

// GET /network/auth-keys: the network's unexpired auth keys the caller may list, without their secrets.
func (self *Api) teamAuthKeys(ctx context.Context) ([]byte, error) {
	return self.teamGet(ctx, fmt.Sprintf("%s/network/auth-keys", self.apiUrl))
}

// POST /network/auth-keys {duration_seconds, max_uses, tags, ephemeral, pre_approved}.
func (self *Api) teamAuthKeyCreate(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamAuthKeyCreateFor(ctx, requestBody, nil)
}

// Makes a key with the captured session when one is supplied.
func (self *Api) teamAuthKeyCreateFor(ctx context.Context, requestBody []byte, session *apiTeamMemberSession) ([]byte, error) {
	requestUrl := fmt.Sprintf("%s/network/auth-keys", self.apiUrl)
	if session != nil {
		return session.send(ctx, requestUrl, requestBody)
	}
	return self.teamPost(ctx, requestUrl, requestBody)
}

// POST /network/auth-key-revoke {auth_key_id}.
func (self *Api) teamAuthKeyRevoke(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/auth-key-revoke", self.apiUrl), requestBody)
}

// GET /network/oauth-clients: the team's CI credentials, without their secrets.
func (self *Api) teamOauthClients(ctx context.Context) ([]byte, error) {
	return self.teamGet(ctx, fmt.Sprintf("%s/network/oauth-clients", self.apiUrl))
}

// POST /network/oauth-clients {scopes}.
func (self *Api) teamOauthClientCreate(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/oauth-clients", self.apiUrl), requestBody)
}

// POST /network/oauth-client-revoke {oauth_client_id}.
func (self *Api) teamOauthClientRevoke(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/oauth-client-revoke", self.apiUrl), requestBody)
}

// POST /network/idp {issuer, client_id, client_auth, client_secret}: the team's OIDC IdP, the Owner's.
func (self *Api) teamIdpCreate(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/idp", self.apiUrl), requestBody)
}

// POST /network/idp-remove {idp_id, plan}: one of the team's OIDC IdPs taken away, or what that would do; the Owner's.
func (self *Api) teamIdpRemove(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/idp-remove", self.apiUrl), requestBody)
}

// POST /network/scim-token {remove}: a new SCIM bearer, or SCIM turned off; the Owner's.
func (self *Api) teamScimToken(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/scim-token", self.apiUrl), requestBody)
}

// POST /network/sso-required {required}: whether the team refuses every sign-in but its IdP's; the Owner's.
func (self *Api) teamSsoRequired(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/sso-required", self.apiUrl), requestBody)
}

// GET /network/scim-changes?after=<change_id>: a page of the team's queued SCIM changes.
func (self *Api) teamScimChanges(ctx context.Context, after string) ([]byte, error) {
	query := url.Values{}
	if after != "" {
		query.Set("after", after)
	}
	return self.teamGet(ctx, teamRequestUrl(fmt.Sprintf("%s/network/scim-changes", self.apiUrl), query))
}

// POST /network/domain-add {domain}.
func (self *Api) teamDomainAdd(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/domain-add", self.apiUrl), requestBody)
}

// POST /network/domain-verify {domain}.
func (self *Api) teamDomainVerify(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/domain-verify", self.apiUrl), requestBody)
}

// POST /network/domain-remove {domain}.
func (self *Api) teamDomainRemove(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/domain-remove", self.apiUrl), requestBody)
}

// GET /network/dns: the network's zone, its quota, its custom hosts and its verified domains.
func (self *Api) teamDns(ctx context.Context) ([]byte, error) {
	return self.teamGet(ctx, fmt.Sprintf("%s/network/dns", self.apiUrl))
}

// GET /network/admin-events?after=<seq>&limit=<n>: the team's admin events after seq, oldest first; a non-positive
// limit asks for the log's own.
func (self *Api) teamAdminEvents(ctx context.Context, after int64, limit int) ([]byte, error) {
	query := url.Values{}
	if 0 < after {
		query.Set("after", strconv.FormatInt(after, 10))
	}
	if 0 < limit {
		query.Set("limit", strconv.Itoa(limit))
	}
	return self.teamGet(ctx, teamRequestUrl(fmt.Sprintf("%s/network/admin-events", self.apiUrl), query))
}

// POST /network/audit-webhook {url} adds, {remove_webhook_id} removes, {} lists the team's SIEM webhooks; the Owner's.
func (self *Api) teamAuditWebhook(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/audit-webhook", self.apiUrl), requestBody)
}

// GET /network/usage?count=<n>: the network's limits, its tier among them, and its newest count day rows.
func (self *Api) teamUsage(ctx context.Context, count int) ([]byte, error) {
	query := url.Values{}
	if 0 < count {
		query.Set("count", strconv.Itoa(count))
	}
	return self.teamGet(ctx, teamRequestUrl(fmt.Sprintf("%s/network/usage", self.apiUrl), query))
}

// GET /network/clients: the network's devices, as GetNetworkClients reads them, for the team's state.
func (self *Api) teamClients(ctx context.Context) ([]byte, error) {
	return self.teamGet(ctx, fmt.Sprintf("%s/network/clients", self.apiUrl))
}
