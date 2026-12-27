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
//
// The device's own work holds the locks a read checks for a moment, and the signed config moves on by itself, most of
// all on a device a team has just let in. Neither says anything of the person, and an app shows them a refusal as a list
// that failed, so the list is read again within the call's time. What the server answered under a config that moved on is
// dropped. The sign-in stays the one the call began with: a change of it refuses at once.
func (self *SidecarTeam) Networks() (string, error) {
	return traceWithReturnError(func() (string, error) {
		refuse := func(refusal *sidecarTeamRefusal) (string, error) {
			return sidecarTeamJson(&sidecarTeamNetworksAnswer{Version: 1, sidecarTeamRefusal: *refusal})
		}
		ctx, cancel := self.callCtx()
		defer cancel()
		api := self.currentApi()
		read, refusal := self.openTeamRead(api, "")
		for refusal != nil && refusal.unsettled && self.awaitNetworksRead(ctx) {
			read, refusal = self.openTeamRead(api, "")
		}
		if refusal != nil {
			return refuse(refusal)
		}
		encoded, refusal, err := read.networks(ctx)
		for refusal != nil && refusal.unsettled && self.awaitNetworksRead(ctx) {
			encoded, refusal, err = read.networks(ctx)
		}
		if refusal != nil {
			return refuse(refusal)
		}
		return encoded, err
	})
}

// The pause before the person's networks are read again. False where ctx ends first.
func (self *SidecarTeam) awaitNetworksRead(ctx context.Context) bool {
	if self.testingNetworksReadUnsettled != nil {
		self.testingNetworksReadUnsettled()
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(self.settings.NetworksReadPause):
		return true
	}
}

// One whole read of the person's networks under the config that stands now, encoded, or its refusal.
func (self *sidecarTeamRead) networks(ctx context.Context) (string, *sidecarTeamRefusal, error) {
	var result struct {
		Networks []*sidecarTeamNetwork `json:"networks"`
		More     bool                  `json:"more"`
	}
	if refusal := self.get(ctx, false, &result); refusal != nil {
		return "", refusal, nil
	}
	if result.Networks == nil {
		return "", teamReadMalformed(), nil
	}
	seen := map[[16]byte]bool{}
	for _, network := range result.Networks {
		if network == nil || network.NetworkName == nil || !teamReadId(network.NetworkId) || seen[network.NetworkId.id] ||
			!sidecarTeamRoleValid(network.Role) || (network.Tier != "free" && network.Tier != "pro" && network.Tier != "team") {
			return "", teamReadMalformed(), nil
		}
		seen[network.NetworkId.id] = true
	}
	encoded, err := sidecarTeamJson(&sidecarTeamNetworksAnswer{Version: 1, sidecarTeamRefusal: sidecarTeamRefusal{Ok: true},
		Networks: &result.Networks, More: result.More})
	return encoded, self.refusal(ctx, nil), err
}

// The configured API and expected enrolled member for one account or team GET.
type sidecarTeamRead struct {
	*sidecarTeamMemberRead
	expected *Id
	remote   *sidecarRemoteBackend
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
	if owner == nil {
		return nil, teamReadUnavailable()
	}
	if !owner.stateLock.TryLock() {
		refusal := teamReadUnavailable()
		refusal.unsettled = true
		return nil, refusal
	}
	local, remote, closed := owner.local, owner.remote, owner.closed
	owner.stateLock.Unlock()
	if closed {
		return nil, teamMemberReadClosed()
	}
	read := &sidecarTeamRead{sidecarTeamMemberRead: &sidecarTeamMemberRead{team: self, local: local}}
	if !read.captureApi(api) {
		if read.busy {
			return nil, teamMemberReadUnsettled()
		}
		return nil, teamMemberReadChanged()
	}
	if expectedJwt != "" && read.session.target.byJwt != expectedJwt {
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
	read.configured = func() *sidecarTeamRefusal {
		if owner.remote != remote {
			return teamMemberReadChanged()
		}
		if !self.stateLock.TryLock() {
			return teamMemberReadUnsettled()
		}
		defer self.stateLock.Unlock()
		if self.api != api || self.apiEpoch != epoch {
			return teamMemberReadChanged()
		}
		return nil
	}
	return read, nil
}

// The selected enrollment lacks a current, verified member scope.
func teamReadUnavailable() *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: sidecarTeamCodeUnavailable, Message: "the enrolled member configuration is unavailable"}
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
	scope := &teamDaemonReadScope{backend: self.remote, network: network, member: sidecar.Id(self.expected.id)}
	self.remote.stateLock.Lock()
	selected := self.remote.followedWithLock()
	scope.revision = self.remote.identityRevision
	scope.generation = self.remote.status.generation
	if id := self.remote.status.sidecarId; id != nil {
		scope.sidecar = sidecar.Id(id.id)
	}
	self.remote.stateLock.Unlock()
	if selected == nil || selected.id != self.credential.networkId.id {
		return wrong
	}
	reply, ok := scope.read(ctx)
	if !ok {
		return teamReadUnavailable()
	}
	scope.pin = reply
	self.config = scope
	return nil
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
	if settings && self.forState && self.local == nil {
		// The daemon checks a signed pin for a single request. Its event
		// stream cannot fence a later State against a role-only change.
		// Leave settings unavailable without fetching a discarded body.
		return teamReadUnavailable()
	}
	session := self.guardedSession()
	remote, _ := self.config.(*teamDaemonReadScope)
	if remote != nil {
		get := session.httpGetRaw
		session.httpGetRaw = func(ctx context.Context, url, credential string) ([]byte, error) {
			if !remote.stillStanding(ctx) {
				return nil, &teamMemberDispatchRefusal{refusal: teamMemberReadChanged()}
			}
			return get(ctx, url, credential)
		}
	}
	route := api.teamNetworksFor
	if settings {
		route = api.teamSettingsFor
	}
	body, err := route(ctx, session)
	var denied *teamMemberDispatchRefusal
	if errors.As(err, &denied) {
		return denied.refusal
	}
	if remote != nil && !remote.stillStanding(ctx) {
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

// ur daemon's read of the enrolled member's signed role and config pin, as sidecar.DaemonMethodTeamReadScope names it
// (sidecar/daemon_team_read.go, registered by sidecar/cli/cmd_team_read.go); TestSidecarTeamReadScopeMethodMatchesUr
// holds it to that source.
const sidecarControlMethodTeamReadScope = "team.read.scope"

// Desktop Team authorization uses an unconfirmed read on the same-user control socket.
// Exact selection and identity checks are available locally even while State is nonblocking.
type teamDaemonReadScope struct {
	backend                  *sidecarRemoteBackend
	network, member, sidecar sidecar.Id
	revision                 uint64
	generation               int64
	pin                      teamDaemonReadPin
}

// The wire contains no credential and no directory data.
type teamDaemonReadPin struct {
	Role  bridge.MemberRole `json:"role"`
	Chain string            `json:"chain"`
}

// The selected network.
func (self *teamDaemonReadScope) NetworkId() sidecar.Id { return self.network }

// Only the enrolled member's own role is known.
func (self *teamDaemonReadScope) MemberRole(id sidecar.Id) (bridge.MemberRole, bool) {
	return self.pin.Role, id == self.member
}

// The daemon's observed enrollment must still match without waiting on any SDK lock.
func (self *teamDaemonReadScope) Current() bool {
	backend := self.backend
	if !backend.stateLock.TryLock() {
		return false
	}
	defer backend.stateLock.Unlock()
	selected, status := backend.followedWithLock(), backend.status
	return !backend.closed && backend.identityRevision == self.revision && selected != nil &&
		sidecar.Id(selected.id) == self.network && self.sidecar != (sidecar.Id{}) && status.sidecarId != nil &&
		sidecar.Id(status.sidecarId.id) == self.sidecar && self.generation > 0 && self.generation == status.generation &&
		(status.state == sidecarRemoteStateOnline || status.state == sidecarRemoteStateOffline)
}

// Re-read the selected head outside any SDK lock, rejecting partial or unknown replies.
func (self *teamDaemonReadScope) read(ctx context.Context) (teamDaemonReadPin, bool) {
	params := struct {
		Network    string     `json:"network"`
		SidecarId  sidecar.Id `json:"sidecar_id"`
		Generation int64      `json:"generation"`
		MemberId   sidecar.Id `json:"member_id"`
	}{self.network.String(), self.sidecar, self.generation, self.member}
	var reply teamDaemonReadPin
	if !self.Current() || self.backend.call(ctx, sidecarControlMethodTeamReadScope, &params, false, &reply) != nil || !self.Current() {
		return teamDaemonReadPin{}, false
	}
	hash, err := hex.DecodeString(reply.Chain)
	return reply, err == nil && len(hash) == sha256.Size && sidecarTeamRoleValid(sidecarMailRoleWord(reply.Role))
}

// A moved signed head retires the whole HTTP answer even if the role stayed the same.
func (self *teamDaemonReadScope) stillStanding(ctx context.Context) bool {
	now, ok := self.read(ctx)
	return ok && now == self.pin
}

// A local-only validity check for a published settings view. Keep neither a
// bearer nor a transport in this copy. A later State never performs a GET.
func (self *sidecarTeamRead) cachedCheck() func() bool {
	if self.local == nil {
		// A remote identity revision alone does not attest the signed head.
		return func() bool { return false }
	}
	check := self.detachedScope()
	return func() bool { return check.refusal(check.team.ctx, nil) == nil }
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
		state.current = read.cachedCheck()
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
