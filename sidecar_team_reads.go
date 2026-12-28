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
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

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
	var result teamReadNetworks
	if refusal := self.get(ctx, false, &result); refusal != nil {
		return "", refusal, nil
	}
	if !result.whole() {
		return "", teamReadMalformed(), nil
	}
	encoded, err := sidecarTeamJson(&sidecarTeamNetworksAnswer{Version: 1, sidecarTeamRefusal: sidecarTeamRefusal{Ok: true},
		Networks: &result.Networks, More: result.More, Closed: result.Closed})
	return encoded, self.refusal(ctx, nil), err
}

// The configured API and expected enrolled member for one account or team GET.
type sidecarTeamRead struct {
	*sidecarTeamMemberRead
	expected *Id
	// State can cache a settings answer only with a nonblocking signed-head check.
	forState bool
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

// The daemon the Sidecar is attached to is too old for this read.
func teamReadUnsupported() *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: SidecarErrorUnsupported, Message: "the ur daemon this app uses does not serve this read yet: update it"}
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

// The settings are read for this device's own member alone, so by the Team of a Sidecar.
func (self *SidecarTeam) readsSettings() bool {
	return self.owner != nil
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
