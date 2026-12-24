//go:build !ios_extension && !js

// What the team view controller (sidecar_team.go) reads and signs on the member device rather than at the server: the
// network this Sidecar is a member device of, the roles the network's newest verified config signs (§7.5's roles,
// AdminSet and MemberAdmit; I-4), and a removal's MemberRevoke (§7.10), which is the removal, the server's denial only
// proposing it.
//
//	local   the core: its identity's network; the member replica's ConfigClient's newest verified state, its members'
//	        rows and the removals the server's list lacks (ConfigState.UnsignedMemberRemovals); PlanMemberRevoke, and
//	        SignMemberRevoke as the person confirmed it in the app's UI, with the app's presence signer for an act the
//	        log covers (D-TEAM-32)
//	remote  ur daemon: the paired network; no verified config, so a member's role is the server's mirror there; the
//	        plan by admin.members.plan, unconfirmed, and the MemberRevoke by the Confirm method admin.members.act sent
//	        confirmed, as ur admin members remove calls them (sidecar/cli/cmd_admin.go). Those methods name no network:
//	        the daemon resolves its own, and a member id is one join's, so another network's plan finds no member
//
// Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The member device's side of the team: the local core, the daemon, or a test's.
type sidecarTeamCore interface {
	// The network this Sidecar is a member device of, false while it knows none.
	networkId() (connect.Id, bool)
	// The newest verified config's members, false where this backend reads none.
	signedMembers() (sidecarTeamSignedMembers, bool)
	// The MemberRevoke's plan at the newest verified state.
	planMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevokePlan, error)
	// Signs and posts the MemberRevoke of memberId, the person having confirmed it in the app's UI.
	signMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevocation, error)
	// Invites and an invited person's first device (sidecar_team_core_invites.go).
	sidecarTeamInviteCore
}

// The members of one verified config state.
type sidecarTeamSignedMembers interface {
	// The role the state signs for memberId, as GET /network/members names roles; false for a member it does not hold.
	role(memberId sidecar.Id) (string, bool)
	// The members the state holds that serverMemberIds, the server's whole member list, lacks, in id order.
	unsignedRemovals(serverMemberIds []sidecar.Id) []sidecar.Id
}

// A MemberRevoke's plan as the app shows it before the person confirms: ids and counts, never a secret.
type sidecarTeamRevokePlan struct {
	MemberId *Id    `json:"member_id"`
	Role     string `json:"role"`
	// The member is in the AdminSet: the MemberRevoke is an authority statement, k of n.
	AdminSet bool `json:"admin_set,omitempty"`
	// The admins' signatures it needs, this device's the first; more than one goes as a proposal others cosign.
	Signatures int `json:"signatures"`
	// The member's untagged devices it revokes.
	DeviceIds []*Id `json:"device_ids"`
	// The tagged agents the member sponsors, which stay with their tags' grants.
	AgentIds []*Id `json:"agent_ids"`
	// The repos that need a new generation before their next write.
	ReposRotating []*Id `json:"repos_rotating"`
}

// What signing a MemberRevoke did.
type sidecarTeamRevocation struct {
	// The authorization log position the MemberRevoke landed at, 0 while it pends.
	EntryVersion uint64 `json:"entry_version,omitempty"`
	// §7.9's proposal id, lowercase hex, while other admins' cosigns are owed.
	ProposalId string `json:"proposal_id,omitempty"`
	// Signed and kept, its post going again.
	Pending bool `json:"pending,omitempty"`
}

// What a team core answers once its Sidecar is gone.
var errSidecarTeamNoCore = errors.New("team: this Sidecar has no core, local or remote")

// The bound ids of ids.
func sidecarTeamIdsOf(ids []sidecar.Id) []*Id {
	bound := make([]*Id, 0, len(ids))
	for _, id := range ids {
		bound = append(bound, newId([16]byte(id)))
	}
	return bound
}

// The plan's bound form.
func sidecarTeamRevokePlanOf(plan *sidecar.MemberRevokePlan) *sidecarTeamRevokePlan {
	return &sidecarTeamRevokePlan{
		MemberId:      newId([16]byte(plan.MemberId)),
		Role:          sidecarMailRoleWord(plan.Role),
		AdminSet:      plan.AdminSet,
		Signatures:    plan.Signatures,
		DeviceIds:     sidecarTeamIdsOf(plan.DeviceIds),
		AgentIds:      sidecarTeamIdsOf(plan.AgentIds),
		ReposRotating: sidecarTeamIdsOf(plan.ReposRotating),
	}
}

// The team core of a Sidecar's backends, read under its stateLock: the local core's, the daemon's, or none once it
// closed. Called with the Sidecar's stateLock held, so it reads the fields directly.
func sidecarTeamCoreOfWithLock(self *Sidecar) sidecarTeamCore {
	switch {
	case self.local != nil:
		return &sidecarTeamLocalCore{local: self.local, presenceSigner: self.presenceSigner}
	case self.remote != nil:
		return &sidecarTeamRemoteCore{remote: self.remote}
	}
	return &sidecarTeamNoCore{}
}

// The local core's side (the file's comment).
type sidecarTeamLocalCore struct {
	local          *sidecar.Sidecar
	presenceSigner SidecarPresenceSigner
}

// See sidecarTeamCore.
func (self *sidecarTeamLocalCore) networkId() (connect.Id, bool) {
	identity := self.local.Identity()
	if identity == nil || identity.NetworkId == (sidecar.Id{}) {
		return connect.Id{}, false
	}
	return connect.Id(identity.NetworkId), true
}

// See sidecarTeamCore: the member replica's newest verified state, none before the replica has verified its anchor.
func (self *sidecarTeamLocalCore) signedMembers() (sidecarTeamSignedMembers, bool) {
	replica := self.local.MemberReplica()
	if replica == nil {
		return nil, false
	}
	config := replica.Config()
	if config == nil {
		return nil, false
	}
	state := config.State()
	if state == nil {
		return nil, false
	}
	return &sidecarTeamConfigMembers{state: state}, true
}

// Calls changed as the member replica's config takes entries, so a role that moved is heard, until the answer is called;
// nil while there is no replica to follow yet.
func (self *sidecarTeamLocalCore) listenConfig(changed func()) func() {
	replica := self.local.MemberReplica()
	if replica == nil {
		return nil
	}
	config := replica.Config()
	if config == nil {
		return nil
	}
	return config.AddEntryCallback(func(entry *sidecar.SidecarAuthorityEntry) {
		changed()
	})
}

// See sidecarTeamCore.
func (self *sidecarTeamLocalCore) planMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevokePlan, error) {
	plan, err := self.local.PlanMemberRevoke(memberId)
	if err != nil {
		return nil, err
	}
	return sidecarTeamRevokePlanOf(plan), nil
}

// See sidecarTeamCore: confirmed, since the bound call is the person's act in the app's UI (D-CORE-13), with the app's
// presence signer where the log covers the act. Signed and kept with its post going again is no failure.
func (self *sidecarTeamLocalCore) signMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevocation, error) {
	revocation, err := self.local.SignMemberRevoke(ctx, memberId, sidecar.SidecarActConfirmed, sidecarPresenceCheckOf(self.presenceSigner))
	if revocation == nil || err != nil && !errors.Is(err, sidecar.ErrSidecarActPending) {
		if err == nil {
			err = sidecar.ErrSidecarActState
		}
		return nil, err
	}
	bound := &sidecarTeamRevocation{Pending: revocation.Pending || errors.Is(err, sidecar.ErrSidecarActPending)}
	if revocation.Entry != nil {
		bound.EntryVersion = revocation.Entry.GetVersion()
	}
	if revocation.ProposalId != nil {
		bound.ProposalId = hex.EncodeToString(revocation.ProposalId)
	}
	return bound, nil
}

// One verified config state's members.
type sidecarTeamConfigMembers struct {
	state *sidecar.ConfigState
}

// See sidecarTeamSignedMembers.
func (self *sidecarTeamConfigMembers) role(memberId sidecar.Id) (string, bool) {
	row := self.state.Member(memberId)
	if row == nil {
		return "", false
	}
	return sidecarMailRoleWord(row.GetRole()), true
}

// See sidecarTeamSignedMembers.
func (self *sidecarTeamConfigMembers) unsignedRemovals(serverMemberIds []sidecar.Id) []sidecar.Id {
	return self.state.UnsignedMemberRemovals(serverMemberIds)
}

// The daemon's side (the file's comment).
type sidecarTeamRemoteCore struct {
	remote sidecarBackend
}

// The daemon's member methods, as ur admin members remove names them (sidecar/cli/cmd_admin.go);
// TestSidecarTeamRemoteMemberMethodsMatchUr holds them to that source.
const (
	sidecarControlMethodAdminMemberPlan = "admin.members.plan"
	sidecarControlMethodAdminMemberAct  = "admin.members.act"
)

// admin.members.plan's and admin.members.act's params, as urMemberRevokeParams names them; the daemon reads params
// strictly.
type sidecarControlMemberRevokeParams struct {
	MemberId *Id `json:"member_id"`
}

// admin.members.plan's reply, as urMemberRevokePlanReply names it.
type sidecarControlMemberRevokePlanReply struct {
	MemberId      *Id    `json:"member_id"`
	Role          string `json:"role"`
	AdminSet      bool   `json:"admin_set,omitempty"`
	Signatures    int    `json:"signatures"`
	DeviceIds     []*Id  `json:"device_ids"`
	AgentIds      []*Id  `json:"agent_ids"`
	ReposRotating []*Id  `json:"repos_rotating"`
}

// admin.members.act's reply, as urMemberRevokeActReply names it.
type sidecarControlMemberRevokeActReply struct {
	EntryVersion uint64 `json:"entry_version,omitempty"`
	ProposalId   string `json:"proposal_id,omitempty"`
	Pending      bool   `json:"pending,omitempty"`
}

// See sidecarTeamCore: the paired network, none before a pairing.
func (self *sidecarTeamRemoteCore) networkId() (connect.Id, bool) {
	named, ok := self.remote.(interface{ network() string })
	if !ok {
		return connect.Id{}, false
	}
	networkId, err := connect.ParseId(strings.TrimSpace(named.network()))
	if err != nil || networkId == (connect.Id{}) {
		return connect.Id{}, false
	}
	return networkId, true
}

// Reads the network selected by the authenticated daemon connection after
// reopening, even when this SDK handle did not perform the original pairing.
func (self *sidecarTeamRemoteCore) followedNetworkId() (connect.Id, bool) {
	backend, ok := self.remote.(*sidecarRemoteBackend)
	if !ok {
		return self.networkId()
	}
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	networkId := backend.followedWithLock()
	if backend.closed || networkId == nil || networkId.id == [16]byte{} {
		return connect.Id{}, false
	}
	return connect.Id(networkId.id), true
}

// See sidecarTeamCore: the daemon answers no verified config's members here.
func (self *sidecarTeamRemoteCore) signedMembers() (sidecarTeamSignedMembers, bool) {
	return nil, false
}

// See sidecarTeamCore.
func (self *sidecarTeamRemoteCore) planMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevokePlan, error) {
	reply := &sidecarControlMemberRevokePlanReply{}
	params := &sidecarControlMemberRevokeParams{MemberId: newId([16]byte(memberId))}
	if err := self.remote.call(ctx, sidecarControlMethodAdminMemberPlan, params, false, reply); err != nil {
		return nil, err
	}
	plan := &sidecarTeamRevokePlan{
		MemberId:      reply.MemberId,
		Role:          reply.Role,
		AdminSet:      reply.AdminSet,
		Signatures:    reply.Signatures,
		DeviceIds:     slices.DeleteFunc(slices.Clone(reply.DeviceIds), func(id *Id) bool { return id == nil }),
		AgentIds:      slices.DeleteFunc(slices.Clone(reply.AgentIds), func(id *Id) bool { return id == nil }),
		ReposRotating: slices.DeleteFunc(slices.Clone(reply.ReposRotating), func(id *Id) bool { return id == nil }),
	}
	if plan.MemberId == nil {
		plan.MemberId = newId([16]byte(memberId))
	}
	for _, ids := range []*[]*Id{&plan.DeviceIds, &plan.AgentIds, &plan.ReposRotating} {
		if *ids == nil {
			*ids = []*Id{}
		}
	}
	return plan, nil
}

// See sidecarTeamCore: the Confirm method, sent confirmed, the person having confirmed it in the app's UI.
func (self *sidecarTeamRemoteCore) signMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevocation, error) {
	reply := &sidecarControlMemberRevokeActReply{}
	params := &sidecarControlMemberRevokeParams{MemberId: newId([16]byte(memberId))}
	if err := self.remote.call(ctx, sidecarControlMethodAdminMemberAct, params, true, reply); err != nil {
		return nil, err
	}
	return &sidecarTeamRevocation{EntryVersion: reply.EntryVersion, ProposalId: reply.ProposalId, Pending: reply.Pending}, nil
}

// A closed Sidecar's side: it knows no network and signs nothing.
type sidecarTeamNoCore struct{}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) networkId() (connect.Id, bool) {
	return connect.Id{}, false
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) signedMembers() (sidecarTeamSignedMembers, bool) {
	return nil, false
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) planMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevokePlan, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) signMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevocation, error) {
	return nil, errSidecarTeamNoCore
}
