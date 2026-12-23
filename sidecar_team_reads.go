//go:build !ios_extension && !js && !sidecar_http

// Native Team reads (AN-12). The configured API supplies the person's network sign-in.
// The selected local core or same-user daemon must independently confirm the enrolled
// member. Only the server decides which memberships or settings the person may read.
// A server or transport failure never contributes its body or text to an answer.

package sdk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The switcher displays only this person's own memberships. Roles here are server labels.
type sidecarTeamNetwork struct {
	NetworkId   *Id     `json:"network_id"`
	NetworkName *string `json:"network_name"`
	Role        string  `json:"role"`
	Tier        string  `json:"tier"`
}

// A successful empty list differs from a refusal.
type sidecarTeamNetworksAnswer struct {
	Version int32 `json:"v"`
	sidecarTeamRefusal
	Networks *[]*sidecarTeamNetwork `json:"networks,omitempty"`
	More     bool                   `json:"more,omitempty"`
}

// Networks lists the signed-in person's own networks as JSON, or a coded refusal.
// It reads no administrative directory, switches no network and schedules no refresh.
func (self *SidecarTeam) Networks() (string, error) {
	return traceWithReturnError(func() (string, error) {
		refuse := func(refusal *sidecarTeamRefusal) (string, error) {
			return sidecarTeamJson(&sidecarTeamNetworksAnswer{Version: 1, sidecarTeamRefusal: *refusal})
		}
		ctx, cancel := self.callCtx()
		defer cancel()
		read, refusal := self.openTeamRead(self.currentApi(), "")
		if refusal != nil {
			return refuse(refusal)
		}
		var result struct {
			Networks []*sidecarTeamNetwork `json:"networks"`
			More     bool                  `json:"more"`
		}
		if refusal := read.get(ctx, false, &result); refusal != nil {
			return refuse(refusal)
		}
		if result.Networks == nil {
			return refuse(teamReadMalformed())
		}
		seen := map[[16]byte]bool{}
		for _, network := range result.Networks {
			if network == nil || network.NetworkName == nil || !teamReadId(network.NetworkId) || seen[network.NetworkId.id] ||
				!sidecarTeamRoleValid(network.Role) || (network.Tier != "free" && network.Tier != "pro" && network.Tier != "team") {
				return refuse(teamReadMalformed())
			}
			seen[network.NetworkId.id] = true
		}
		encoded, err := sidecarTeamJson(&sidecarTeamNetworksAnswer{Version: 1, sidecarTeamRefusal: sidecarTeamRefusal{Ok: true},
			Networks: &result.Networks, More: result.More})
		if refusal := read.refusal(ctx, nil); refusal != nil {
			return refuse(refusal)
		}
		return encoded, err
	})
}

// The configured API and expected enrolled member for one account or team GET.
type sidecarTeamRead struct {
	*sidecarTeamMemberRead
	expected *Id
	// State can cache a settings answer only with a nonblocking signed-head check.
	forState bool
}

// Only nonzero identities can bind this read.
func teamReadId(id *Id) bool {
	return id != nil && id.id != ([16]byte{})
}

// The server verifies the sign-in. Reject obvious non-person credentials before dispatch,
// using the same exclusions as requirePersonNetworkSignIn. An absent member claim selects
// the implicit member for the account read (identity_recover.go), never administrative access.
func teamReadPerson(byJwt string) (*sidecarTeamCredential, *Id) {
	claims, ok := unverifiedCredentialClaims(byJwt)
	if !ok || claims["client_id"] != nil || claims["device_id"] != nil || claims["api_key_id"] != nil {
		return nil, nil
	}
	for _, name := range []string{"strict_exp", "guest_mode", "lag_guest"} {
		if flag, set := claims[name]; set && flag != false {
			return nil, nil
		}
	}
	credential := sidecarTeamCredentialOf(byJwt)
	if !teamReadId(credential.networkId) || !teamReadId(credential.userId) {
		return nil, nil
	}
	if _, explicit := claims["member_id"]; explicit {
		if !teamReadId(credential.memberId) {
			return nil, nil
		}
		return credential, credential.memberId
	}
	return credential, credential.userId
}

// Pin the sign-in, installed GET, original SDK handle and its selected backend together.
func (self *SidecarTeam) openTeamRead(api *Api, expectedJwt string) (*sidecarTeamRead, *sidecarTeamRefusal) {
	if self.ctx.Err() != nil || (api != nil && (api.ctx == nil || api.ctx.Err() != nil)) {
		return nil, teamMemberReadClosed()
	}
	if api == nil {
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeCredential, Message: ErrNetworkCredentialRequired.Error()}
	}
	self.stateLock.Lock()
	epoch, matches := self.apiEpoch, self.api == api
	self.stateLock.Unlock()
	if !matches {
		return nil, teamMemberReadChanged()
	}
	owner := self.owner
	if owner == nil || !owner.stateLock.TryLock() {
		return nil, teamReadUnavailable()
	}
	local, remote, closed := owner.local, owner.remote, owner.closed
	owner.stateLock.Unlock()
	if closed {
		return nil, teamMemberReadClosed()
	}
	read := &sidecarTeamRead{sidecarTeamMemberRead: &sidecarTeamMemberRead{team: self, local: local}}
	if !read.captureApi(api) || (expectedJwt != "" && read.session.target.byJwt != expectedJwt) {
		return nil, teamMemberReadChanged()
	}
	read.credential, read.expected = teamReadPerson(read.session.target.byJwt)
	if read.expected == nil {
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeCredential, Message: "a person's network sign-in is required"}
	}
	if local == nil {
		read.remote, _ = remote.(*sidecarRemoteBackend)
		if read.remote == nil {
			return nil, teamReadUnavailable()
		}
	}
	// Called only with the SDK owner's lock held. Closing or replacing and
	// restoring the configured API retires an in-flight read.
	read.configured = func() bool {
		if owner.remote != remote || !self.stateLock.TryLock() {
			return false
		}
		defer self.stateLock.Unlock()
		return self.api == api && self.apiEpoch == epoch
	}
	return read, nil
}

// The selected enrollment lacks a current, verified member scope.
func teamReadUnavailable() *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: sidecarTeamCodeUnavailable, Message: "the enrolled member configuration is unavailable"}
}

// The daemon the Sidecar is attached to is too old for this read.
func teamReadUnsupported() *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: SidecarErrorUnsupported, Message: "the ur daemon this app uses does not serve this read yet: update it"}
}

// The API supplied an incomplete or inconsistent answer.
func teamReadMalformed() *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the team route returned an invalid answer"}
}

// Pins the local config or the signed head read from the selected desktop daemon.
func (self *sidecarTeamRead) capture(ctx context.Context) *sidecarTeamRefusal {
	network := sidecar.Id(self.credential.networkId.id)
	wrong := &sidecarTeamRefusal{Code: sidecarTeamCodeWrongNetwork, Message: "the sign-in names a different network"}
	if self.local != nil {
		if id := self.local.NetworkId(); id == nil || *id != network {
			return wrong
		}
		if state := self.local.Status().State; state != sidecar.SidecarStateOnline && state != sidecar.SidecarStateOffline {
			return teamReadUnavailable()
		}
		return self.captureConfig(ctx, self.expected)
	}
	if !self.sameNetwork(self.credential.networkId) {
		return wrong
	}
	return self.captureConfig(ctx, self.expected)
}

// Reads only one of the two fixed paths. The request and its response share
// the original API installation, sign-in generation, owner and config pin.
func (self *sidecarTeamRead) get(parent context.Context, settings bool, result any) *sidecarTeamRefusal {
	api := self.session.api
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(api.ctx, cancel)
	defer stop()
	if stopStore := self.cancelOnStoreClose(cancel); stopStore != nil {
		defer stopStore()
	}
	if refusal := self.capture(ctx); refusal != nil {
		return refusal
	}
	role, known := self.signedRole(sidecar.Id(self.expected.id))
	if !known {
		return teamReadUnavailable()
	}
	if settings && (self.credential.memberId == nil || (role != "owner" && role != "admin")) {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeRole, Message: RolePermissionRefusedMessage}
	}
	if refusal := self.refusal(ctx, nil); refusal != nil {
		return refusal
	}
	if remote, ok := self.config.(*teamDaemonReadScope); ok && settings && self.forState {
		// State answers from memory, so a daemon must be able to say when the head moves (teamDaemonHeadWatch).
		// One that cannot leaves the settings unavailable, without fetching a body that would be discarded.
		if refusal := remote.watchable(ctx); refusal != nil {
			return refusal
		}
	}
	session := self.guardedSession()
	route := api.teamNetworksFor
	if settings {
		route = api.teamSettingsFor
	}
	body, err := route(ctx, session)
	var denied *teamMemberDispatchRefusal
	if errors.As(err, &denied) {
		return denied.refusal
	}
	if !self.standing(ctx) {
		return teamMemberReadChanged()
	}
	if refusal := self.refusal(ctx, nil); refusal != nil {
		return refusal
	}
	if ConfirmedClientRefreshRejection(err) {
		end, ok := self.endRejectedCredential(ctx, confirmedRejectionCause(err))
		if !ok || self.refusal(ctx, &end) != nil {
			return teamMemberReadChanged()
		}
		return &sidecarTeamRefusal{Code: sidecarTeamCodeSignedOut, Message: "the server rejected the team's sign-in"}
	}
	if err != nil {
		return sidecarTeamMemberRouteRefusal(err)
	}
	if json.Unmarshal(body, result) != nil {
		return teamReadMalformed()
	}
	projected, err := json.Marshal(result)
	if err != nil || bytes.Contains(projected, []byte(self.session.target.byJwt)) {
		return teamReadMalformed()
	}
	return self.refusal(ctx, nil)
}

// ur daemon's reads of the enrolled member's signed role and config pin, of a page's signed roles at that pin, and of
// the next head past it (sidecar/daemon_team_read.go, registered by sidecar/cli/cmd_team_read.go);
// TestSidecarTeamReadMethodsMatchUr holds them to that source.
const (
	sidecarControlMethodTeamReadScope = "team.read.scope"
	sidecarControlMethodTeamReadRoles = "team.read.roles"
	sidecarControlMethodTeamReadWait  = "team.read.wait"
)

// Desktop Team authorization uses an unconfirmed read on the same-user control socket.
// Exact selection and identity checks are available locally even while State is nonblocking.
type teamDaemonReadScope struct {
	*sidecarDaemonEnrollment
	pin teamDaemonReadPin
	// the signed roles of the page last read (readRoles), all at pin
	roles map[sidecar.Id]bridge.MemberRole
}

// The wire contains no credential and no directory data.
type teamDaemonReadPin struct {
	Role  bridge.MemberRole `json:"role"`
	Chain string            `json:"chain"`
}

// The selected network.
func (self *teamDaemonReadScope) NetworkId() sidecar.Id { return self.network }

// The enrolled member's own role, and those of the page last read.
func (self *teamDaemonReadScope) MemberRole(id sidecar.Id) (bridge.MemberRole, bool) {
	if id == self.member {
		return self.pin.Role, true
	}
	role, known := self.roles[id]
	return role, known
}

// A pin with a whole chain and a known role. Any other reply attests nothing.
func (self *teamDaemonReadPin) valid() bool {
	hash, err := hex.DecodeString(self.Chain)
	return err == nil && len(hash) == sha256.Size && sidecarTeamRoleValid(sidecarMailRoleWord(self.Role))
}

// Re-read the selected head outside any SDK lock, rejecting partial or unknown replies.
func (self *teamDaemonReadScope) read(ctx context.Context) (teamDaemonReadPin, error) {
	params := self.scope()
	var reply teamDaemonReadPin
	if err := self.call(ctx, sidecarControlMethodTeamReadScope, &params, &reply); err != nil {
		return teamDaemonReadPin{}, err
	}
	if !reply.valid() {
		return teamDaemonReadPin{}, sidecar.ErrMemberTeamScopeRefused
	}
	return reply, nil
}

// One unconfirmed read, refused where the enrollment is not the captured one before or after it.
func (self *teamDaemonReadScope) call(ctx context.Context, method string, params any, reply any) error {
	if !self.Current() {
		return sidecar.ErrMemberTeamScopeRefused
	}
	if err := sidecarRemoteCall(ctx, self.backend, method, params, false, reply); err != nil {
		return err
	}
	if !self.Current() {
		return sidecar.ErrMemberTeamScopeRefused
	}
	return nil
}

// A moved signed head retires the whole HTTP answer even if the role stayed the same.
func (self *teamDaemonReadScope) stillStanding(ctx context.Context) bool {
	now, err := self.read(ctx)
	return err == nil && now == self.pin
}

// The enrollment, as the reads that hold a pin take it.
type teamDaemonReadRolesParams struct {
	sidecar.MemberReviewScope
	Chain     string       `json:"chain"`
	MemberIds []sidecar.Id `json:"member_ids"`
}

type teamDaemonReadRoles struct {
	Chain string                `json:"chain"`
	Roles []*teamDaemonReadRole `json:"roles"`
}

type teamDaemonReadRole struct {
	MemberId sidecar.Id        `json:"member_id"`
	Role     bridge.MemberRole `json:"role"`
}

// The most members one call asks for, sidecar.DaemonTeamReadRoleCount.
const sidecarTeamReadRoleCount = 1000

// Reads the signed roles of a page's people at the pin. A daemon whose head left the pin refuses, and the page with it.
func (self *teamDaemonReadScope) readRoles(ctx context.Context, members []*sidecarTeamServerMember) *sidecarTeamRefusal {
	memberIds := []sidecar.Id{}
	for _, member := range members {
		if member != nil && teamReadId(member.MemberId) {
			memberIds = append(memberIds, sidecar.Id(member.MemberId.id))
		}
	}
	roles := map[sidecar.Id]bridge.MemberRole{}
	for asked := range slices.Chunk(memberIds, sidecarTeamReadRoleCount) {
		params := &teamDaemonReadRolesParams{MemberReviewScope: self.scope(), Chain: self.pin.Chain, MemberIds: asked}
		reply := &teamDaemonReadRoles{}
		err := self.call(ctx, sidecarControlMethodTeamReadRoles, params, reply)
		switch {
		case errors.Is(err, errSidecarRemoteNoMethod):
			return teamReadUnsupported()
		case err != nil && !sidecarRemoteRefused(err) && !errors.Is(err, sidecar.ErrMemberTeamScopeRefused):
			return teamReadUnavailable()
		case err != nil || reply.Chain != self.pin.Chain:
			return teamMemberReadChanged()
		}
		for _, answered := range reply.Roles {
			if answered == nil || !slices.Contains(asked, answered.MemberId) {
				return teamReadMalformed()
			}
			roles[answered.MemberId] = answered.Role
		}
	}
	self.roles = roles
	return nil
}

// A nonblocking validity check for a published settings view. Keep neither a
// bearer nor a transport in this copy. A later State never performs a GET.
// Over a daemon the check stands only while follow runs, which State's holder
// starts with the view it publishes and ends with it.
func (self *sidecarTeamRead) cachedCheck() (current func() bool, follow func(ctx context.Context)) {
	check := self.detachedScope()
	if remote, ok := self.config.(*teamDaemonReadScope); ok {
		// a remote identity revision alone does not attest the signed head
		watch := newTeamDaemonHeadWatch(remote)
		check.config = watch
		follow = func(ctx context.Context) { watch.follow(ctx, self.team.Refresh) }
	}
	return func() bool { return check.refusal(check.team.ctx, nil) == nil }, follow
}

// Retain only the credential digest, signed scope and publication generations.
// A daemon-backed caller must also re-read its signed pin outside SDK locks.
func (self *sidecarTeamRead) detachedScope() *sidecarTeamMemberRead {
	check := *self.sidecarTeamMemberRead
	target := check.session.target
	digest := sha256.Sum256([]byte(target.byJwt))
	target.byJwt = ""
	check.cachedDigest = &digest
	check.session = &apiTeamMemberSession{api: check.session.api, target: target}
	check.credential, check.clientStrategy = nil, nil
	return &check
}

// Only fields named by the server's GetNetworkTeamSettingsResult. Required
// pointers distinguish a missing answer from a disabled feature or zero seats.
type teamReadSettings struct {
	Idp *struct {
		Connected   *bool                  `json:"connected"`
		SsoRequired *bool                  `json:"sso_required"`
		Providers   []*sidecarTeamProvider `json:"providers"`
		More        bool                   `json:"more"`
	} `json:"idp"`
	Scim *struct {
		Enabled *bool `json:"enabled"`
	} `json:"scim"`
	Domains []*struct {
		Domain     string     `json:"domain"`
		Verified   *bool      `json:"verified"`
		TxtName    *string    `json:"txt_name"`
		TxtValue   *string    `json:"txt_value"`
		VerifyTime *time.Time `json:"verify_time,omitempty"`
		CheckTime  *time.Time `json:"check_time,omitempty"`
		FailTime   *time.Time `json:"fail_time,omitempty"`
	} `json:"domains"`
	MoreDomains bool `json:"more_domains"`
	Seats       *struct {
		Paid *int64 `json:"paid"`
		Used *int64 `json:"used"`
	} `json:"seats"`
}

// Finish after the ordinary reads. A failed settings read leaves those parts usable.
func (self *SidecarTeam) prepareSettings(ctx context.Context, api *Api, expectedJwt string, state *sidecarTeamState) func() *sidecarTeamRefusal {
	read, refusal := self.openTeamRead(api, expectedJwt)
	return func() *sidecarTeamRefusal {
		if refusal != nil {
			return refusal
		}
		read.forState = true
		var result teamReadSettings
		if refusal := read.get(ctx, true, &result); refusal != nil {
			return refusal
		}
		if !result.project(state) {
			return teamReadMalformed()
		}
		state.current, state.follow = read.cachedCheck()
		return nil
	}
}

// Replace the previous inventory atomically. Keep the last added provider's
// original fields if still present. The session's SCIM URL has no enrollment
// or API stamp. Only project the enabled flag the scoped GET supplies.
// DNS contributes ACME and DKIM routing data. Settings decide verification.
func (self *teamReadSettings) project(state *sidecarTeamState) bool {
	source := self.Idp
	if source == nil || source.Connected == nil || source.SsoRequired == nil || source.Providers == nil ||
		*source.Connected != (len(source.Providers) > 0) || self.Scim == nil || self.Scim.Enabled == nil ||
		self.Domains == nil || self.Seats == nil || self.Seats.Paid == nil || *self.Seats.Paid < 0 ||
		self.Seats.Used == nil || *self.Seats.Used < 0 {
		return false
	}
	idp := &sidecarTeamIdp{Connected: source.Connected, SsoRequired: source.SsoRequired, Providers: &source.Providers, More: source.More}
	seen := map[[16]byte]bool{}
	for _, provider := range source.Providers {
		if provider == nil || !teamReadId(provider.IdpId) || seen[provider.IdpId.id] ||
			strings.TrimSpace(provider.Issuer) == "" || provider.ClientId == "" ||
			(provider.ClientAuth != "private_key_jwt" && provider.ClientAuth != "client_secret") {
			return false
		}
		seen[provider.IdpId.id] = true
		if idp.IdpId == nil || state.Idp != nil && state.Idp.IdpId != nil && state.Idp.IdpId.Cmp(provider.IdpId) == 0 {
			idp.IdpId, idp.Issuer, idp.ClientId, idp.ClientAuth = provider.IdpId, provider.Issuer, provider.ClientId, provider.ClientAuth
		}
	}
	scim := &sidecarTeamScim{On: *self.Scim.Enabled, Enabled: self.Scim.Enabled}
	byName := map[string]*sidecarTeamDomain{}
	for _, row := range self.Domains {
		if row == nil || strings.TrimSpace(row.Domain) == "" || row.Verified == nil ||
			row.TxtName == nil || row.TxtValue == nil || byName[row.Domain] != nil {
			return false
		}
		byName[row.Domain] = &sidecarTeamDomain{Domain: row.Domain, Verified: *row.Verified,
			TxtName: *row.TxtName, TxtValue: *row.TxtValue, VerifyMillis: sidecarTeamMillis(row.VerifyTime),
			CheckMillis: sidecarTeamMillis(row.CheckTime), FailMillis: sidecarTeamMillis(row.FailTime)}
	}
	if state.Dns != nil {
		for _, dns := range sidecarTeamDomainsOf(state.Dns.CustomDomains, nil) {
			domain := byName[dns.Domain]
			if domain == nil {
				byName[dns.Domain] = dns
			} else if domain.Verified {
				domain.AcmeChallengeTarget, domain.DkimCnames = dns.AcmeChallengeTarget, dns.DkimCnames
			}
		}
	}
	state.Idp, state.Scim = idp, scim
	state.MoreDomains, state.Domains = self.MoreDomains, sidecarTeamDomainsOf(nil, byName)
	state.Seats = &sidecarTeamSeats{Paid: *self.Seats.Paid, Used: *self.Seats.Used}
	return true
}
