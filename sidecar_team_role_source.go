//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_role_source.go -- where a person's role is changed and another admin's
// change is signed (sidecar_team_role_change.go, sidecar_team_sign.go): the core of
// this device under the app's presence key, in place or by the daemon's two calls
// (sidecar's identity_role_change.go and daemon_team_roles.go).

import (
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// How long one signature may take, with the person's unlock in it.
const sidecarTeamSignTimeout = 2 * time.Minute

// The member device's side, apart from sidecarTeamCore as sidecarTeamAccessCore is.
type sidecarTeamRoleCore interface {
	sidecarTeamAccessCore
	planRole(ctx context.Context, memberId sidecar.Id, role string, address string) (*sidecar.SidecarRolePlan, error)
	// signs the plan that digest names, as the person confirmed it
	signRole(ctx context.Context, memberId sidecar.Id, role string, address string, digest string) (*sidecarControlTeamRoleReply, error)
	// signs a waiting change by the digest it was read with. change is what it does,
	// for the person's unlock
	signTeamChange(ctx context.Context, proposalId string, change string, addresses map[sidecar.Id]string, digest string) (*sidecarControlTeamRoleReply, error)
	// the rights and holders of an own role, each whole
	planRoleRights(ctx context.Context, asked *sidecarTeamCoreRights) (*sidecar.SidecarRightsPlan, error)
	signRoleRights(ctx context.Context, asked *sidecarTeamCoreRights, digest string) (*sidecarControlTeamRoleReply, error)
}

// A sidecarTeamRightsAsked as the core takes it, with the address that was shown for
// each person it is about, empty for one who has none.
type sidecarTeamCoreRights struct {
	roleId    sidecar.Id
	rights    []string
	memberIds []sidecar.Id
	addresses map[sidecar.Id]string
}

func newSidecarTeamCoreRights(asked *sidecarTeamRightsAsked) (*sidecarTeamCoreRights, error) {
	roleId, err := connect.ParseId(asked.roleId)
	if err != nil {
		return nil, err
	}
	made := &sidecarTeamCoreRights{roleId: sidecar.Id(roleId), rights: asked.rights, memberIds: []sidecar.Id{}, addresses: map[sidecar.Id]string{}}
	for _, memberId := range asked.memberIds {
		id, err := connect.ParseId(memberId)
		if err != nil {
			return nil, err
		}
		made.memberIds = append(made.memberIds, sidecar.Id(id))
	}
	for memberId, address := range asked.addresses {
		id, err := connect.ParseId(memberId)
		if err != nil {
			return nil, err
		}
		made.addresses[sidecar.Id(id)] = address
	}
	return made, nil
}

func (self *sidecarTeamCoreRights) memberRights() (sidecar.MemberRights, error) {
	rights := sidecar.MemberRights(0)
	for _, name := range self.rights {
		right, err := sidecar.ParseMemberRight(name)
		if err != nil {
			return 0, err
		}
		rights |= right
	}
	return rights, nil
}

func (self *sidecarTeamLocalCore) planRole(ctx context.Context, memberId sidecar.Id, role string, address string) (*sidecar.SidecarRolePlan, error) {
	return self.local.PlanRoleChange(memberId, sidecar.TeamAccessRoleOf(role), address)
}

func (self *sidecarTeamLocalCore) signRole(ctx context.Context, memberId sidecar.Id, role string, address string, digest string) (*sidecarControlTeamRoleReply, error) {
	return sidecarTeamRoleReplyOf(self.local.SignRoleChange(ctx, memberId, sidecar.TeamAccessRoleOf(role), address, digest, sidecar.SidecarActConfirmed,
		sidecarActCheckOf(self.presenceSigner, SidecarPresenceActChangeRole, role)))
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
}

// Of all methods of a role's rights; the change's have a digest.
type sidecarControlTeamRightsParams struct {
	Network   string                `json:"network,omitempty"`
	RoleId    sidecar.Id            `json:"role_id"`
	Rights    []string              `json:"rights"`
	MemberIds []sidecar.Id          `json:"member_ids"`
	Addresses map[sidecar.Id]string `json:"addresses,omitempty"`
	Digest    string                `json:"digest,omitempty"`
}

type sidecarControlTeamChangeSignParams struct {
	Network    string                `json:"network,omitempty"`
	ProposalId string                `json:"proposal_id"`
	Addresses  map[sidecar.Id]string `json:"addresses,omitempty"`
	Digest     string                `json:"digest"`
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

func (self *sidecarTeamRemoteCore) signRole(ctx context.Context, memberId sidecar.Id, role string, address string, digest string) (*sidecarControlTeamRoleReply, error) {
	params := &sidecarControlTeamRoleParams{Network: self.network(), MemberId: memberId, Role: role, Address: address, Digest: digest}
	return self.presenceAct(ctx, params.Network, sidecarControlMethodTeamRolesChangeBegin, params, sidecarControlMethodTeamRolesChangeFinish)
}

func (self *sidecarTeamRemoteCore) signTeamChange(ctx context.Context, proposalId string, change string, addresses map[sidecar.Id]string, digest string) (*sidecarControlTeamRoleReply, error) {
	params := &sidecarControlTeamChangeSignParams{Network: self.network(), ProposalId: proposalId, Addresses: addresses, Digest: digest}
	return self.presenceAct(ctx, params.Network, sidecarControlMethodTeamChangesSignBegin, params, sidecarControlMethodTeamChangesSignFinish)
}

func (self *sidecarTeamRemoteCore) rightsParams(asked *sidecarTeamCoreRights, digest string) *sidecarControlTeamRightsParams {
	return &sidecarControlTeamRightsParams{
		Network: self.network(), RoleId: asked.roleId, Rights: asked.rights, MemberIds: asked.memberIds, Addresses: asked.addresses, Digest: digest,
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
	if len(read.Roles) != 1 || read.Roles[0] == nil || read.Roles[0].MemberId != memberId || read.Roles[0].After != asked.role {
		// the page has no words for it, and nobody signs what they could not read
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	plan := &sidecarTeamRolePlan{
		digest: read.Digest, from: read.Roles[0].Before, signaturesNeeded: int64(read.Needed), needsOwner: read.NeedsOwner,
		neededBefore: int64(read.NeededBefore), neededAfter: int64(read.NeededAfter), replaces: read.Replaces != "",
	}
	policy, err := core.teamAccess(ctx)
	if err != nil {
		return nil, sidecarTeamRoleError(err)
	}
	for _, device := range policy.Devices {
		if device != nil && device.MemberId != nil && *device.MemberId == memberId {
			plan.devices = append(plan.devices, sidecarTeamRoleDevice{id: sidecarTeamAccessIdOf(&device.SidecarId), name: device.Name})
		}
	}
	return plan, nil
}

// See sidecarTeamRoleSource.
func (self *sidecarTeamCoreSource) changeRole(ctx context.Context, asked sidecarTeamRoleAsked, digest string) (*sidecarTeamSigned, error) {
	core, err := self.roleCore()
	if err != nil {
		return nil, err
	}
	memberId, err := connect.ParseId(asked.memberId)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamSignTimeout)
	defer cancel()
	reply, err := core.signRole(ctx, sidecar.Id(memberId), asked.role, asked.address, digest)
	if err != nil {
		return nil, sidecarTeamSignError(err)
	}
	return reply.signed(), nil
}

// What the first signature on a change did.
func (self *sidecarControlTeamRoleReply) signed() *sidecarTeamSigned {
	switch {
	case self.Pending:
		return &sidecarTeamSigned{signature: SidecarTeamSignaturePending}
	case self.ProposalId != "":
		return &sidecarTeamSigned{signature: SidecarTeamSignatureProposed, endsMillis: time.Now().UnixMilli() + sidecarTeamRoleChangeLifetimeMillis}
	}
	return &sidecarTeamSigned{signature: SidecarTeamSignatureDone}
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
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamSignTimeout)
	defer cancel()
	reply, err := core.signRoleRights(ctx, rights, digest)
	if err != nil {
		return nil, sidecarTeamSignError(err)
	}
	return reply.signed(), nil
}

// See sidecarTeamSigner.
func (self *sidecarTeamCoreSource) signChange(ctx context.Context, proposal *sidecarTeamAccessProposal, addresses map[string]string) (*sidecarTeamSigned, error) {
	core, err := self.roleCore()
	if err != nil {
		return nil, err
	}
	named := map[sidecar.Id]string{}
	for _, memberId := range proposal.memberIds() {
		id, err := connect.ParseId(memberId)
		if err != nil {
			return nil, err
		}
		named[sidecar.Id(id)] = addresses[memberId]
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamSignTimeout)
	defer cancel()
	reply, err := core.signTeamChange(ctx, proposal.id, proposal.change, named, proposal.digest)
	if err != nil {
		return nil, sidecarTeamSignError(err)
	}
	switch {
	case reply.Pending:
		return &sidecarTeamSigned{signature: SidecarTeamSignaturePending}, nil
	case proposal.completes:
		return &sidecarTeamSigned{signature: SidecarTeamSignatureDone}, nil
	}
	return &sidecarTeamSigned{signature: SidecarTeamSignatureProposed, endsMillis: proposal.notAfterMillis}, nil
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
	count := int64(0)
	for _, proposal := range sidecarTeamAccessOf(read).proposals {
		if proposal.notSignable(true) == "" {
			count += 1
		}
	}
	return count, nil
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

// What a refused signature says. One that a daemon or a time limit left without an
// answer may have been made.
func sidecarTeamSignError(err error) error {
	for _, unanswered := range []error{context.Canceled, context.DeadlineExceeded, errSidecarRemoteOffline, errSidecarRemoteClosed} {
		if errors.Is(err, unanswered) {
			return &sidecarTeamError{code: SidecarTeamErrorUnknown}
		}
	}
	return sidecarTeamRoleError(err)
}

// What the core says of a change that it does not plan or sign, by the page's own ids.
var sidecarTeamRoleErrors = []struct {
	err  error
	code string
}{
	{err: sidecar.ErrSidecarAddressDiffers, code: SidecarTeamErrorAddressUnconfirmed},
	{err: sidecar.ErrSidecarAddressUnsaid, code: SidecarTeamErrorAddressUnconfirmed},
	// in a Team where nothing waits for an Owner's signature, an Owner makes the change
	{err: sidecar.ErrSidecarRoleOwner, code: SidecarTeamErrorRole},
	{err: sidecar.ErrSidecarRightsOff, code: SidecarTeamErrorChanged},
	{err: sidecar.ErrSidecarRightsNotHeld, code: SidecarTeamErrorTooFewAdmins},
	{err: sidecar.ErrSidecarRightsNoDevice, code: SidecarTeamErrorNoDevice},
	{err: sidecar.ErrSidecarRoleLastOwner, code: SidecarTeamErrorLastOwner},
	{err: sidecar.ErrSidecarRoleStep, code: SidecarTeamErrorMemberFirst},
	{err: sidecar.ErrSidecarRoleNoDevice, code: SidecarTeamErrorNoDevice},
	{err: sidecar.ErrSidecarRoleSigners, code: SidecarTeamErrorTooFewAdmins},
	{err: sidecar.ErrSidecarRoleMember, code: SidecarTeamRoleNotAdmitted},
	{err: sidecar.ErrSidecarRoleSuperseded, code: SidecarTeamChangeSuperseded},
	{err: sidecar.ErrSidecarRoleThreshold, code: SidecarTeamChangeAllAdmins},
	{err: sidecar.ErrSidecarApprovalAuthority, code: SidecarTeamErrorRole},
	// it does something else now, somebody did it already, or it ended
	{err: sidecar.ErrSidecarApprovalChanged, code: SidecarTeamErrorChanged},
	{err: sidecar.ErrSidecarRoleSame, code: SidecarTeamErrorChanged},
	{err: sidecar.ErrSidecarTeamProposalUnknown, code: SidecarTeamErrorChanged},
}

// What a refused change of a role, or signature on one, says.
func sidecarTeamRoleError(err error) error {
	if err == nil {
		return nil
	}
	presenceId := sidecarPresenceIdOf(err)
	if presenceId != "" || sidecarApprovalsCodeOf(err) == SidecarCodeRevokeCancelled {
		return &sidecarTeamError{code: SidecarTeamErrorPresence, presenceId: presenceId}
	}
	for _, each := range sidecarTeamRoleErrors {
		if sidecarTeamAccessIs(err, each.err) {
			return &sidecarTeamError{code: each.code}
		}
	}
	return sidecarTeamAccessError(err)
}
