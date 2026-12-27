//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_role_source.go -- where a person's role is changed and another admin's
// change is signed (sidecar_team_role_change.go, sidecar_team_sign.go): the core of
// this device under the app's presence key, in place or by the daemon's two calls
// (sidecar's identity_role_change.go and daemon_team_roles.go).

import (
	"context"
	"encoding/binary"
	"slices"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// How long one signature may take, with the person's unlock in it, apart from what the
// daemon says it waits for.
const sidecarTeamSignTimeout = 2 * time.Minute

// The member device's side, apart from sidecarTeamCore as sidecarTeamAccessCore is.
type sidecarTeamRoleCore interface {
	sidecarTeamAccessCore
	planRole(ctx context.Context, memberId sidecar.Id, role string, address string) (*sidecar.SidecarRolePlan, error)
	// signs the plan that digest names, as the person confirmed it, with losesKeys though
	// it loses what the plan's inboxes name
	signRole(ctx context.Context, memberId sidecar.Id, role string, address string, digest string, losesKeys bool) (*sidecarControlTeamRoleReply, error)
	// signs a waiting change by the digest it was read with. change is what it does,
	// for the person's unlock
	signTeamChange(ctx context.Context, proposalId string, change string, addresses map[sidecar.Id]string, digest string) (*sidecarControlTeamRoleReply, error)
	// the rights and holders of an own role, each whole
	planRoleRights(ctx context.Context, asked *sidecarTeamCoreRights) (*sidecar.SidecarRightsPlan, error)
	signRoleRights(ctx context.Context, asked *sidecarTeamCoreRights, digest string) (*sidecarControlTeamRoleReply, error)
}

func (self *sidecarTeamLocalCore) planRole(ctx context.Context, memberId sidecar.Id, role string, address string) (*sidecar.SidecarRolePlan, error) {
	return self.local.PlanRoleChangeWithKeys(ctx, memberId, sidecar.TeamAccessRoleOf(role), address)
}

func (self *sidecarTeamLocalCore) signRole(ctx context.Context, memberId sidecar.Id, role string, address string, digest string, losesKeys bool) (*sidecarControlTeamRoleReply, error) {
	return sidecarTeamRoleReplyOf(self.local.SignRoleChangeWith(ctx, &sidecar.SidecarRoleChangeArgs{
		MemberId: memberId, Role: sidecar.TeamAccessRoleOf(role), Address: address, Digest: digest, Origin: sidecar.SidecarActConfirmed,
		Check: sidecarActCheckOf(self.presenceSigner, SidecarPresenceActChangeRole, role), LoseInboxes: losesKeys,
	}))
}

func (self *sidecarTeamLocalCore) signTeamChange(ctx context.Context, proposalId string, change string, addresses map[sidecar.Id]string, digest string) (*sidecarControlTeamRoleReply, error) {
	return sidecarTeamRoleReplyOf(self.local.CosignTeamProposal(ctx, proposalId, addresses, digest, sidecar.SidecarActConfirmed,
		sidecarActCheckOf(self.presenceSigner, SidecarPresenceActSignChange, change)))
}

func (self *sidecarTeamLocalCore) planRoleRights(ctx context.Context, asked *sidecarTeamCoreRights) (*sidecar.SidecarRightsPlan, error) {
	rights, err := asked.memberRights()
	if err != nil {
		return nil, err
	}
	return self.local.PlanRoleRights(asked.roleId, rights, asked.memberIds, asked.addresses)
}

func (self *sidecarTeamLocalCore) signRoleRights(ctx context.Context, asked *sidecarTeamCoreRights, digest string) (*sidecarControlTeamRoleReply, error) {
	rights, err := asked.memberRights()
	if err != nil {
		return nil, err
	}
	return sidecarTeamRoleReplyOf(self.local.SignRoleRights(ctx, asked.roleId, rights, asked.memberIds, asked.addresses, digest, sidecar.SidecarActConfirmed,
		sidecarActCheckOf(self.presenceSigner, SidecarPresenceActSignChange, SidecarTeamChangeRoleRights)))
}

func sidecarTeamRoleReplyOf(result *sidecar.SidecarRoleResult, err error) (*sidecarControlTeamRoleReply, error) {
	if err != nil {
		return nil, err
	}
	return &sidecarControlTeamRoleReply{ProposalId: result.ProposalId, Position: result.Entry.GetVersion(), Pending: result.Pending}, nil
}

// The daemon's methods; TestSidecarTeamRemoteRoleMethodsMatchUr holds them and their
// params to its source. Its calls without a second one are ur's, under the daemon's own
// prompt.
const (
	sidecarControlMethodTeamRolesPlan         = "team.roles.plan"
	sidecarControlMethodTeamRolesChangeBegin  = "team.roles.change.begin"
	sidecarControlMethodTeamRolesChangeFinish = "team.roles.change.finish"
	sidecarControlMethodTeamChangesSignBegin  = "team.changes.sign.begin"
	sidecarControlMethodTeamChangesSignFinish = "team.changes.sign.finish"

	sidecarControlMethodTeamRightsPlan         = "team.rights.plan"
	sidecarControlMethodTeamRightsChangeBegin  = "team.rights.change.begin"
	sidecarControlMethodTeamRightsChangeFinish = "team.rights.change.finish"
)

type sidecarControlTeamRoleParams struct {
	Network  string     `json:"network,omitempty"`
	MemberId sidecar.Id `json:"member_id"`
	Role     string     `json:"role"`
	// always said: the daemon refuses a change that doesn't say whom it showed
	Address string `json:"address"`
	Digest  string `json:"digest,omitempty"`
	// the change's alone
	LoseInboxes bool `json:"lose_inboxes,omitempty"`
}

// Of all methods of a role's rights; the change's have a digest.
type sidecarControlTeamRightsParams struct {
	Network   string            `json:"network,omitempty"`
	RoleId    sidecar.Id        `json:"role_id"`
	Rights    []string          `json:"rights"`
	MemberIds []sidecar.Id      `json:"member_ids"`
	Addresses map[string]string `json:"addresses,omitempty"`
	Digest    string            `json:"digest,omitempty"`
}

type sidecarControlTeamChangeSignParams struct {
	Network    string            `json:"network,omitempty"`
	ProposalId string            `json:"proposal_id"`
	Addresses  map[string]string `json:"addresses,omitempty"`
	Digest     string            `json:"digest"`
}

// Addresses by member id as JSON names them (sidecar.DaemonTeamAddresses): an Id by itself is no name there.
func sidecarControlTeamAddressesOf(addresses map[sidecar.Id]string) map[string]string {
	texts := make(map[string]string, len(addresses))
	for memberId, address := range addresses {
		texts[memberId.String()] = address
	}
	return texts
}

// What a signature did (sidecar.DaemonTeamRoleReply, which a phone's core has not).
type sidecarControlTeamRoleReply struct {
	ProposalId string                       `json:"proposal_id,omitempty"`
	Position   uint64                       `json:"position,omitempty"`
	Pending    bool                         `json:"pending,omitempty"`
	Refusal    *sidecarControlDeviceRefusal `json:"refusal,omitempty"`
}

func (self *sidecarTeamRemoteCore) planRole(ctx context.Context, memberId sidecar.Id, role string, address string) (*sidecar.SidecarRolePlan, error) {
	plan := &sidecar.SidecarRolePlan{}
	params := &sidecarControlTeamRoleParams{Network: self.network(), MemberId: memberId, Role: role, Address: address}
	if err := self.remote.call(ctx, sidecarControlMethodTeamRolesPlan, params, false, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

func (self *sidecarTeamRemoteCore) signRole(ctx context.Context, memberId sidecar.Id, role string, address string, digest string, losesKeys bool) (*sidecarControlTeamRoleReply, error) {
	params := &sidecarControlTeamRoleParams{Network: self.network(), MemberId: memberId, Role: role, Address: address, Digest: digest, LoseInboxes: losesKeys}
	return self.presenceAct(ctx, params.Network, sidecarControlMethodTeamRolesChangeBegin, params, sidecarControlMethodTeamRolesChangeFinish)
}

func (self *sidecarTeamRemoteCore) signTeamChange(ctx context.Context, proposalId string, change string, addresses map[sidecar.Id]string, digest string) (*sidecarControlTeamRoleReply, error) {
	params := &sidecarControlTeamChangeSignParams{Network: self.network(), ProposalId: proposalId, Addresses: sidecarControlTeamAddressesOf(addresses), Digest: digest}
	return self.presenceAct(ctx, params.Network, sidecarControlMethodTeamChangesSignBegin, params, sidecarControlMethodTeamChangesSignFinish)
}

func (self *sidecarTeamRemoteCore) rightsParams(asked *sidecarTeamCoreRights, digest string) *sidecarControlTeamRightsParams {
	return &sidecarControlTeamRightsParams{
		Network: self.network(), RoleId: asked.roleId, Rights: asked.rights, MemberIds: asked.memberIds,
		Addresses: sidecarControlTeamAddressesOf(asked.addresses), Digest: digest,
	}
}

func (self *sidecarTeamRemoteCore) planRoleRights(ctx context.Context, asked *sidecarTeamCoreRights) (*sidecar.SidecarRightsPlan, error) {
	plan := &sidecar.SidecarRightsPlan{}
	if err := self.remote.call(ctx, sidecarControlMethodTeamRightsPlan, self.rightsParams(asked, ""), false, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

func (self *sidecarTeamRemoteCore) signRoleRights(ctx context.Context, asked *sidecarTeamCoreRights, digest string) (*sidecarControlTeamRoleReply, error) {
	params := self.rightsParams(asked, digest)
	return self.presenceAct(ctx, params.Network, sidecarControlMethodTeamRightsChangeBegin, params, sidecarControlMethodTeamRightsChangeFinish)
}

// The two calls of an act, with the app's presence key between them.
func (self *sidecarTeamRemoteCore) presenceAct(ctx context.Context, network string, beginMethod string, beginParams any, finishMethod string) (*sidecarControlTeamRoleReply, error) {
	reply := &sidecarControlTeamRoleReply{}
	refusal, err := sidecarRemotePresenceAct(ctx, self.remote, network, beginMethod, beginParams, finishMethod, self.presenceSigner, reply)
	if err != nil {
		return nil, err
	}
	if refusal == nil {
		refusal = reply.Refusal
	}
	if err := sidecarDeviceRefusalErrOf(refusal); err != nil {
		return nil, err
	}
	return reply, nil
}

// The core that signs, for the sign-in that this view is of.
func (self *sidecarTeamCoreSource) roleCore() (sidecarTeamRoleCore, error) {
	access, err := self.accessCore()
	if err != nil {
		return nil, err
	}
	core, ok := access.(sidecarTeamRoleCore)
	if !ok {
		return nil, &sidecarTeamError{code: SidecarViewNotBuilt}
	}
	return core, nil
}

// See sidecarTeamRoleSource.
func (self *sidecarTeamCoreSource) planRole(ctx context.Context, asked sidecarTeamRoleAsked) (*sidecarTeamRolePlan, error) {
	core, err := self.roleCore()
	if err != nil {
		return nil, err
	}
	id, err := connect.ParseId(asked.memberId)
	if err != nil {
		return nil, err
	}
	memberId := sidecar.Id(id)
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	read, err := core.planRole(ctx, memberId, asked.role, asked.address)
	if err != nil {
		return nil, sidecarTeamRoleError(err)
	}
	policy, err := core.teamAccess(ctx)
	if err != nil {
		return nil, sidecarTeamRoleError(err)
	}
	return sidecarTeamRolePlanOf(read, memberId, asked.role, policy)
}

// See sidecarTeamRoleSource.
func (self *sidecarTeamCoreSource) changeRole(ctx context.Context, asked sidecarTeamRoleAsked, digest string, losesKeys bool) (*sidecarTeamSigned, error) {
	core, err := self.roleCore()
	if err != nil {
		return nil, err
	}
	memberId, err := connect.ParseId(asked.memberId)
	if err != nil {
		return nil, err
	}
	ctx, cancel := sidecarTeamTimeoutCtx(ctx, sidecarTeamSignTimeout)
	defer cancel()
	reply, err := core.signRole(ctx, sidecar.Id(memberId), asked.role, asked.address, digest, losesKeys)
	if err != nil {
		return nil, sidecarTeamSignError(err)
	}
	return sidecarTeamRoleSignedOf(reply.Pending, reply.ProposalId), nil
}

// See sidecarTeamRightsWriter.
func (self *sidecarTeamCoreSource) planRights(ctx context.Context, asked *sidecarTeamRightsAsked) (*sidecarTeamRightsPlan, error) {
	core, err := self.roleCore()
	if err != nil {
		return nil, err
	}
	rights, err := newSidecarTeamCoreRights(asked)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	read, err := core.planRoleRights(ctx, rights)
	if err != nil {
		return nil, sidecarTeamRoleError(err)
	}
	return sidecarTeamRightsPlanOf(read, asked)
}

// See sidecarTeamRightsWriter.
func (self *sidecarTeamCoreSource) signRights(ctx context.Context, asked *sidecarTeamRightsAsked, digest string) (*sidecarTeamSigned, error) {
	core, err := self.roleCore()
	if err != nil {
		return nil, err
	}
	rights, err := newSidecarTeamCoreRights(asked)
	if err != nil {
		return nil, err
	}
	ctx, cancel := sidecarTeamTimeoutCtx(ctx, sidecarTeamSignTimeout)
	defer cancel()
	reply, err := core.signRoleRights(ctx, rights, digest)
	if err != nil {
		return nil, sidecarTeamSignError(err)
	}
	return sidecarTeamRoleSignedOf(reply.Pending, reply.ProposalId), nil
}

// See sidecarTeamSigner.
func (self *sidecarTeamCoreSource) signChange(ctx context.Context, proposal *sidecarTeamAccessProposal, addresses map[string]string) (*sidecarTeamSigned, error) {
	core, err := self.roleCore()
	if err != nil {
		return nil, err
	}
	named, err := sidecarTeamAddressesOf(proposal, addresses)
	if err != nil {
		return nil, err
	}
	ctx, cancel := sidecarTeamTimeoutCtx(ctx, sidecarTeamSignTimeout)
	defer cancel()
	reply, err := core.signTeamChange(ctx, proposal.id, proposal.change, named, proposal.digest)
	if err != nil {
		return nil, sidecarTeamSignError(err)
	}
	return sidecarTeamChangeSignedOf(reply.Pending, proposal), nil
}

// See sidecarTeamOverviewSource.
func (self *sidecarTeamCoreSource) projectCount(ctx context.Context) (int64, error) {
	projects := &sidecarTeamProjectsCoreSource{owner: self.owner, settings: defaultSidecarTeamProjectsSourceSettings()}
	reading, err := projects.read(ctx, "")
	if err != nil {
		return 0, err
	}
	return int64(len(reading.projects)), nil
}

// See sidecarTeamOverviewSource.
func (self *sidecarTeamCoreSource) agentCount(ctx context.Context) (int64, error) {
	agents := &sidecarTeamAgentsCoreSource{owner: self.owner, settings: defaultSidecarTeamAgentsSourceSettings()}
	reading, err := agents.read(ctx, "")
	if err != nil {
		return 0, err
	}
	return int64(len(reading.agents)), nil
}

// See sidecarTeamOverviewSource.
func (self *sidecarTeamCoreSource) waitingChanges(ctx context.Context) (int64, error) {
	core, err := self.accessCore()
	if err != nil {
		return 0, err
	}
	read, err := core.teamAccess(ctx)
	if err != nil {
		return 0, sidecarTeamAccessError(err)
	}
	return sidecarTeamWaitingChangesOf(read), nil
}

// See sidecarTeamRoleSource.
func (self *sidecarTeamCoreSource) oneOwner(ctx context.Context) (bool, error) {
	core, err := self.accessCore()
	if err != nil {
		return false, err
	}
	read, err := core.teamAccess(ctx)
	if err != nil {
		return false, sidecarTeamAccessError(err)
	}
	return read.OneOwner, nil
}

// Reads the addresses of the people whose change this device may sign and whom the
// Team's read did not list, which holds the server's first page alone.
func (self *sidecarTeamCoreSource) nameSigned(ctx context.Context, access *sidecarTeamAccess) {
	for _, proposal := range access.proposals {
		if !proposal.maySign {
			continue
		}
		for _, memberId := range proposal.memberIds() {
			if access.emails[memberId] == "" {
				access.emails[memberId] = self.addressOf(ctx, memberId)
			}
		}
	}
}

// The server's address of one person, "" for none: the first of the page after the id
// before theirs.
func (self *sidecarTeamCoreSource) addressOf(ctx context.Context, memberId string) string {
	id, err := connect.ParseId(memberId)
	if err != nil {
		return ""
	}
	high, low := binary.BigEndian.Uint64(id[:8]), binary.BigEndian.Uint64(id[8:])
	if low == 0 {
		high -= 1
	}
	binary.BigEndian.PutUint64(id[:8], high)
	binary.BigEndian.PutUint64(id[8:], low-1)
	page, err := self.people(ctx, id.String())
	if err != nil {
		return ""
	}
	i := slices.IndexFunc(page.people, func(person sidecarTeamPerson) bool { return person.memberId == memberId })
	if i < 0 {
		return ""
	}
	return page.people[i].email
}
