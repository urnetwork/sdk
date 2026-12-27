//go:build !sidecar_page

package sdk

// The Api's calls of the team routes the server serves (DESIGN.md §7.5-§7.11, §7.17's Network, role-gated list;
// §12.8's GET /network/dns; §20.14's usage and §20.5's team checkout), which the Account and Team screens reach through
// SidecarTeam (sidecar_team.go). One unexported method a route, so the gomobile and C surfaces bind the view
// controller alone:
//
//	POST /network/team-create            teamCreate
//	POST /network/team-checkout          teamCheckout
//	GET  /network/team-billing           teamBilling
//	POST /network/team-seats-quote       teamSeatsQuote
//	POST /network/team-seats             teamSeats
//	POST /auth/network-switch            teamNetworkSwitch
//	GET  /account/networks               teamNetworksFor
//	GET  /network/team-settings          teamSettingsFor
//	GET, POST /network/team-charges      teamCharges
//	GET  /network/members                teamMembers(after)
//	POST /network/member-invite          teamInvite
//	POST /network/member-invite-accept   teamInviteAccept
//	GET  /network/member-invites         teamOpenInvites(after, session)
//	POST /network/member-invite-revoke   teamInviteRevoke(body, session)
//	GET  /network/member-invite-joins    teamInviteJoins(after, session)
//	POST /network/member-remove          teamMemberRemove
//	POST /network/member-suspend         teamMemberSuspend
//	POST /network/member-restore         teamMemberRestore
//	GET  /network/auth-keys              teamAuthKeys
//	POST /network/auth-keys              teamAuthKeyCreate
//	POST /network/auth-key-revoke        teamAuthKeyRevoke
//	GET  /network/oauth-clients          teamOauthClients
//	POST /network/oauth-clients          teamOauthClientCreate
//	POST /network/oauth-client-revoke    teamOauthClientRevoke
//	POST /network/idp                    teamIdpCreate
//	POST /network/idp-secret             teamIdpSecret
//	POST /network/idp-key                teamIdpKey
//	POST /network/idp-key-use            teamIdpKeyUse
//	POST /network/idp-remove             teamIdpRemove
//	POST /network/sso-required           teamSsoRequired
//	POST /network/member-readmit         teamMemberReadmit
//	POST /network/scim-token             teamScimToken
//	GET  /network/scim-changes           teamScimChanges(after)
//	GET  /network/domains                teamDomains
//	POST /network/domain-add             teamDomainAdd
//	POST /network/domain-verify          teamDomainVerify
//	POST /network/domain-remove          teamDomainRemove
//	GET  /network/dns                    teamDns
//	GET  /network/admin-events           teamAdminEvents(after, limit)
//	POST /network/audit-webhook          teamAuditWebhook
//	GET  /network/usage                  teamUsage(count)
//	GET  /network/clients                teamClients, teamConnectedClients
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

// POST /network/team-checkout {term, seats, ui_mode, redirect_on_completion}: the Stripe Checkout that buys the team tier.
func (self *Api) teamCheckout(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/team-checkout", self.apiUrl), requestBody)
}

// GET /network/team-billing: what is for sale, what bills the Team and its seats, for a network that is no team yet, the
// Owner and a Billing admin.
func (self *Api) teamBilling(ctx context.Context) ([]byte, error) {
	return self.teamGet(ctx, self.apiUrl+"/network/team-billing")
}

// POST /network/team-seats-quote {seats}: what the Team having seats in all would cost.
func (self *Api) teamSeatsQuote(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, self.apiUrl+"/network/team-seats-quote", requestBody)
}

// POST /network/team-seats: makes the change a quote described, which charges at once for seats added.
func (self *Api) teamSeats(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, self.apiUrl+"/network/team-seats", requestBody)
}

// POST /auth/network-switch {network_id}: the person's sign-in token for another network it signs in to.
func (self *Api) teamNetworkSwitch(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/auth/network-switch", self.apiUrl), requestBody)
}

// The same route with {network_id, repair}, for the captured person alone: the repair of that network's sign-in.
func (self *Api) teamNetworkSwitchFor(ctx context.Context, session *apiTeamMemberSession, requestBody []byte) ([]byte, error) {
	return session.send(ctx, fmt.Sprintf("%s/auth/network-switch", self.apiUrl), requestBody)
}

// GET /account/networks lists only the captured person's own sign-ins.
func (self *Api) teamNetworksFor(ctx context.Context, session *apiTeamMemberSession) ([]byte, error) {
	return session.send(ctx, self.apiUrl+"/account/networks", nil)
}

// GET /network/team-settings reads this team's nonsecret settings for the captured Owner or Admin.
func (self *Api) teamSettingsFor(ctx context.Context, session *apiTeamMemberSession) ([]byte, error) {
	return session.send(ctx, self.apiUrl+"/network/team-settings", nil)
}

// GET /network/team-charges, or POST with a body {allowed}: whether the team pays for its members' data on other networks'
// sites (owner decision 1145), for the captured member.
func (self *Api) teamCharges(ctx context.Context, session *apiTeamMemberSession, requestBody []byte) ([]byte, error) {
	return session.send(ctx, self.apiUrl+"/network/team-charges", requestBody)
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

// GET /network/member-invite-joins?after=<sidecar_id>: a page of the invited devices that ask to be let in, unverified.
// A device's token reads the joins of its own member's invites alone, so the call sends the captured member's sign-in.
func (self *Api) teamInviteJoins(ctx context.Context, after string, session *apiTeamMemberSession) ([]byte, error) {
	query := url.Values{}
	if after != "" {
		query.Set("after", after)
	}
	return session.send(ctx, teamRequestUrl(fmt.Sprintf("%s/network/member-invite-joins", self.apiUrl), query), nil)
}

// POST /network/member-remove {member_id, statement}: the server's denial at once, the MemberRevoke owed to an admin
// device. statement is a device's of the caller for this act alone, as in the two below, since a sign-in alone does none of
// them.
func (self *Api) teamMemberRemove(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/member-remove", self.apiUrl), requestBody)
}

// POST /network/member-suspend {member_id, statement}: the member's access ends at once and the membership stays.
func (self *Api) teamMemberSuspend(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/member-suspend", self.apiUrl), requestBody)
}

// POST /network/member-restore {member_id, statement}: a suspended member's access back.
func (self *Api) teamMemberRestore(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/member-restore", self.apiUrl), requestBody)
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

// POST /network/idp-secret {idp_id, client_secret}: a new client secret for the team's IdP, the Owner's.
func (self *Api) teamIdpSecret(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/idp-secret", self.apiUrl), requestBody)
}

// POST /network/idp-remove {idp_id, plan}: one of the team's IdPs removed, or with plan what that would do. The Owner's.
func (self *Api) teamIdpRemove(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/idp-remove", self.apiUrl), requestBody)
}

// POST /network/sso-required {required}: whether the team takes its IdP's sign-ins alone, the Owner's.
func (self *Api) teamSsoRequired(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/sso-required", self.apiUrl), requestBody)
}

// POST /network/member-readmit {member_ids}: members let in again whose IdP the team removed.
func (self *Api) teamMemberReadmit(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/member-readmit", self.apiUrl), requestBody)
}

// POST /network/scim-token {remove}: a new SCIM bearer, or SCIM turned off; the Owner's.
func (self *Api) teamScimToken(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/scim-token", self.apiUrl), requestBody)
}

// GET /network/scim-changes?after=<change_id>: a page of the team's queued SCIM changes.
func (self *Api) teamScimChanges(ctx context.Context, after string) ([]byte, error) {
	query := url.Values{}
	if after != "" {
		query.Set("after", after)
	}
	return self.teamGet(ctx, teamRequestUrl(fmt.Sprintf("%s/network/scim-changes", self.apiUrl), query))
}

// GET /network/domains: the network's own domains, verified or waiting, each with its TXT record.
func (self *Api) teamDomains(ctx context.Context) ([]byte, error) {
	return self.teamGet(ctx, fmt.Sprintf("%s/network/domains", self.apiUrl))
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

// GET /network/clients: a page of the network's devices that are connected now, after cursor.
func (self *Api) teamConnectedClients(ctx context.Context, cursor string) ([]byte, error) {
	query := url.Values{"order": {"recent"}, "show": {"connected"}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	return self.teamGet(ctx, teamRequestUrl(fmt.Sprintf("%s/network/clients", self.apiUrl), query))
}
