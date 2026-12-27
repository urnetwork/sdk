//go:build !ios_extension && !js

// The team view controller's roles (DESIGN-UI.md's TM6 and TM7; §7.5's roles, §7.9): giving a member another role, and
// the other admins' yes to a change of the team's people. Each is a signature on this Sidecar's member device, in the
// core or in ur daemon, and nothing at the server, which mirrors a role from the verified log and signs none:
//
//	PlanChangeRole(json)      {"member_id", "role"}, role one of owner, admin, network_admin, it_admin, billing_admin,
//	                          auditor and member: what the change does, from the verified log, for the app to show before
//	                          the person confirms: the role as it is and as it will be, whether it changes the admin set,
//	                          how many admins sign, how many Owners and Admins it leaves, and in plan.inboxes the admin
//	                          inbox and the Team's record where their keys may go with the role, with a notice for the
//	                          person. Refused in words for the person where no signature here could make it: their own
//	                          role, the last Owner's, a change to the admin set by no Owner, or another such change still
//	                          waiting. Refused as upgrade, with limit_key team_seats and the plan, where the role takes a
//	                          paid seat, the member's took none and the Team has none free, which api is asked for
//	ChangeRole(json)          the same request, the person having confirmed the plan: signs the AdminSet or MemberAdmit
//	                          under the app's presence check where the log covers it. change.proposal_id says it waits
//	                          for the other admins, and change.waits for whom and until when, in words. Refused as
//	                          inbox_keys, with the plan, while the admin inbox or the Team's record would lose its keys
//	                          with the role, unless lose_inboxes says the person read that and goes on, and as upgrade as
//	                          PlanChangeRole is, whatever lose_inboxes says
//	MemberProposals()         the open changes to the team's people, a role's or a removal's, for each admin's app: whose
//	                          role goes from what to what (no new_role for a removal), who signed, how many it takes, when
//	                          it expires, may_sign, whether this device's person may sign it, and inboxes, the shared
//	                          inboxes and the Team's record whose keys it may take along as this device sees them, each
//	                          with a notice, and seats, with a notice, where it needs a paid seat and none is free
//	ApproveMemberProposal(json)
//	                          {"proposal_id", "effect"}, both as MemberProposals answered them, the person having
//	                          confirmed it: this device's signature of exactly that. Refused where the change would do
//	                          something else by now, which the app reads again, and while it needs a paid seat and none is
//	                          free. completes says it was the last one needed
//
// The local core answers what ur daemon's admin.members methods answer (sidecar/cli/cmd_admin_member_role.go), so the
// two backends read alike.

package sdk

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The daemon's methods. TestSidecarTeamRemoteRoleMethodsMatchUr holds them and their bodies to ur's.
const (
	sidecarControlMethodAdminMemberRolePlan  = "admin.members.role_plan"
	sidecarControlMethodAdminMemberRole      = "admin.members.role"
	sidecarControlMethodAdminMemberProposals = "admin.members.proposals"
	sidecarControlMethodAdminMemberCosign    = "admin.members.cosign"
)

// The member device's side of the roles.
type sidecarTeamRoleCore interface {
	planMemberRole(ctx context.Context, memberId sidecar.Id, role bridge.MemberRole) (*sidecarTeamRolePlan, error)
	// Signs the change, or proposes it, the person having confirmed it in the app's UI, with loseInboxes knowing that the
	// admin inbox may lose its keys.
	changeMemberRole(ctx context.Context, memberId sidecar.Id, role bridge.MemberRole, loseInboxes bool) (*sidecarTeamRevocation, error)
	memberProposals(ctx context.Context) ([]*sidecarTeamProposal, error)
	// Cosigns a proposal that still does effect, the person having confirmed it in the app's UI.
	cosignMemberProposal(ctx context.Context, proposalId string, effect string) (*sidecarTeamCosign, error)
}

// ChangeRole's request, PlanChangeRole's, and the daemon's params for both.
type sidecarTeamRoleRequest struct {
	MemberId *Id    `json:"member_id"`
	Role     string `json:"role"`
	// ChangeRole's: the person read that the admin inbox may lose its keys.
	LoseInboxes bool `json:"lose_inboxes,omitempty"`
	// The daemon's params' alone: followedNetwork's, whatever the app's own JSON said.
	Network string `json:"network,omitempty"`
}

// A role change's plan.
type sidecarTeamRolePlan struct {
	MemberId *Id    `json:"member_id"`
	Role     string `json:"role"`
	NewRole  string `json:"new_role"`
	// It changes the admin set, which signatures of the admins sign.
	AdminSet   bool `json:"admin_set,omitempty"`
	Signatures int  `json:"signatures"`
	// The Owners and Admins it leaves, and how many of them sign a change to them from then on.
	AdminCount     int `json:"admin_count"`
	AdminThreshold int `json:"admin_threshold"`
	// The admin inbox where its keys may go with the role, and the repos that may lose what was moved into them (inbox
	// moved), none in most changes: the app shows each one's notice.
	Inboxes []*sidecarTeamRevokeInbox `json:"inboxes,omitempty"`
	// What refuses a role that takes a paid seat where the Team has none free, left out of every other plan.
	Seats *sidecarTeamRoleSeats `json:"seats,omitempty"`
}

// The Team's paid seats where a change of roles needs more of them than are free (§20.9).
type sidecarTeamRoleSeats struct {
	LimitKey string `json:"limit_key"`
	Limit    int64  `json:"limit"`
	Used     int64  `json:"used"`
	// The limit's sentence, for the person.
	Notice string `json:"notice"`
}

func sidecarTeamRoleSeatsOf(refusal *sidecar.QuotaRefusal) *sidecarTeamRoleSeats {
	if refusal == nil {
		return nil
	}
	return &sidecarTeamRoleSeats{LimitKey: refusal.LimitKey, Limit: refusal.Limit, Used: refusal.Used, Notice: sidecar.LimitSentence(refusal)}
}

// The refusal of a change that needs a seat: a purchase lifts it, as it does a join's.
func (self *SidecarTeam) seatsRefusal(seats *sidecarTeamRoleSeats) *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: sidecarTeamCodeUpgrade, Message: self.boundedMessage(seats.Notice), LimitKey: seats.LimitKey, Limit: seats.Limit}
}

// One member's role as a proposal changes it.
type sidecarTeamRoleMove struct {
	MemberId *Id    `json:"member_id"`
	Role     string `json:"role"`
	NewRole  string `json:"new_role,omitempty"`
}

// An open change to the team's people.
type sidecarTeamProposal struct {
	ProposalId     string                 `json:"proposal_id"`
	Moves          []*sidecarTeamRoleMove `json:"moves"`
	AdminCount     int                    `json:"admin_count"`
	AdminThreshold int                    `json:"admin_threshold"`
	SignedBy       []*Id                  `json:"signed_by"`
	Signatures     int                    `json:"signatures"`
	// A recovery key signed it: it lands no sooner than 72 hours after.
	Windowed   bool   `json:"windowed,omitempty"`
	ProposedAt uint64 `json:"proposed_at"`
	NotAfterMs int64  `json:"not_after_ms"`
	MaySign    bool   `json:"may_sign,omitempty"`
	Presence   bool   `json:"presence,omitempty"`
	// The shared inboxes whose keys the removal or role change may take along, and the repos that may lose what was moved
	// into them (inbox moved), as this device sees them now: the app shows each one's notice before the person signs.
	// Shown alone, never held.
	Inboxes []*sidecarTeamRevokeInbox `json:"inboxes,omitempty"`
	// What refuses a change that needs a paid seat where the Team has none free: the app shows its notice, and an approval
	// is refused until a seat is bought or freed.
	Seats  *sidecarTeamRoleSeats `json:"seats,omitempty"`
	Effect string                `json:"effect"`
}

type sidecarTeamProposals struct {
	Proposals []*sidecarTeamProposal `json:"proposals"`
}

// ApproveMemberProposal's request and the daemon's params.
type sidecarTeamCosignRequest struct {
	ProposalId string `json:"proposal_id"`
	Effect     string `json:"effect"`
	// The daemon's params' alone, as sidecarTeamRoleRequest's.
	Network string `json:"network,omitempty"`
}

// What a cosign did.
type sidecarTeamCosign struct {
	EntryVersion uint64 `json:"entry_version,omitempty"`
	// Signed and kept, its post going again.
	Pending bool `json:"pending,omitempty"`
	// It was the last signature the change needed.
	Completes bool `json:"completes,omitempty"`
}

// A role's word, "" for none.
func sidecarTeamRoleWord(role bridge.MemberRole) string {
	if role == bridge.MemberRole_MEMBER_ROLE_UNSPECIFIED {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(role.String(), "MEMBER_ROLE_"))
}

// See sidecarTeamRoleCore.
func (self *sidecarTeamLocalCore) planMemberRole(ctx context.Context, memberId sidecar.Id, role bridge.MemberRole) (*sidecarTeamRolePlan, error) {
	plan, err := self.local.PlanMemberRole(ctx, memberId, role)
	if err != nil {
		return nil, err
	}
	inboxes := []*sidecarTeamRevokeInbox{}
	for _, inbox := range plan.Inboxes {
		inboxes = append(inboxes, sidecarTeamRevokeInboxOf(inbox))
	}
	return &sidecarTeamRolePlan{
		MemberId: newId([16]byte(plan.MemberId)), Role: sidecarTeamRoleWord(plan.Role), NewRole: sidecarTeamRoleWord(plan.NewRole),
		AdminSet: plan.AdminSet, Signatures: plan.Signatures, AdminCount: plan.AdminCount, AdminThreshold: plan.AdminThreshold,
		Inboxes: inboxes, Seats: sidecarTeamRoleSeatsOf(plan.Seats),
	}, nil
}

// See sidecarTeamRoleCore. Signed and kept with its post going again is no failure.
func (self *sidecarTeamLocalCore) changeMemberRole(ctx context.Context, memberId sidecar.Id, role bridge.MemberRole, loseInboxes bool) (*sidecarTeamRevocation, error) {
	change, err := self.local.ChangeMemberRole(ctx, &sidecar.MemberRoleArgs{
		MemberId: memberId, Role: role, Origin: sidecar.SidecarActConfirmed, Check: sidecarPresenceCheckOf(self.presenceSigner), LoseInboxes: loseInboxes,
	})
	if err != nil && !errors.Is(err, sidecar.ErrSidecarActPending) {
		return nil, err
	}
	if change == nil {
		return nil, sidecar.ErrSidecarActState
	}
	return self.waits(&sidecarTeamRevocation{
		EntryVersion: change.Entry.GetVersion(), ProposalId: hex.EncodeToString(change.ProposalId), Pending: change.Pending,
	}), nil
}

// See sidecarTeamRoleCore.
func (self *sidecarTeamLocalCore) memberProposals(ctx context.Context) ([]*sidecarTeamProposal, error) {
	open, err := self.local.ReadMemberProposals(ctx)
	if err != nil {
		return nil, err
	}
	proposals := []*sidecarTeamProposal{}
	for _, proposal := range open {
		proposals = append(proposals, sidecarTeamProposalOf(proposal))
	}
	return proposals, nil
}

// The bound form of proposal, as the daemon's reply has it.
func sidecarTeamProposalOf(proposal *sidecar.MemberProposal) *sidecarTeamProposal {
	bound := &sidecarTeamProposal{
		ProposalId: hex.EncodeToString(proposal.ProposalId), Moves: []*sidecarTeamRoleMove{},
		AdminCount: proposal.AdminCount, AdminThreshold: proposal.AdminThreshold,
		SignedBy: sidecarTeamIdsOf(proposal.SignedBy), Signatures: proposal.Signatures, Windowed: proposal.Windowed,
		ProposedAt: proposal.ProposedAt, NotAfterMs: proposal.NotAfter.UnixMilli(),
		MaySign: proposal.MaySign, Presence: proposal.Presence, Effect: proposal.Effect, Seats: sidecarTeamRoleSeatsOf(proposal.Seats),
	}
	for _, move := range proposal.Moves {
		bound.Moves = append(bound.Moves, &sidecarTeamRoleMove{
			MemberId: newId([16]byte(move.MemberId)), Role: sidecarTeamRoleWord(move.Role), NewRole: sidecarTeamRoleWord(move.NewRole),
		})
	}
	for _, inbox := range proposal.Inboxes {
		bound.Inboxes = append(bound.Inboxes, sidecarTeamRevokeInboxOf(inbox))
	}
	return bound
}

// See sidecarTeamRoleCore.
func (self *sidecarTeamLocalCore) cosignMemberProposal(ctx context.Context, proposalId string, effect string) (*sidecarTeamCosign, error) {
	id, err := hex.DecodeString(proposalId)
	if err != nil {
		return nil, sidecar.ErrMemberProposalUnknown
	}
	cosign, err := self.local.CosignMemberProposal(ctx, &sidecar.MemberCosignArgs{
		ProposalId: id, Effect: effect, Origin: sidecar.SidecarActConfirmed, Check: sidecarPresenceCheckOf(self.presenceSigner),
	})
	if err != nil && !errors.Is(err, sidecar.ErrSidecarActPending) {
		return nil, err
	}
	if cosign == nil {
		return nil, sidecar.ErrSidecarActState
	}
	return &sidecarTeamCosign{EntryVersion: cosign.Entry.GetVersion(), Pending: cosign.Pending, Completes: cosign.Proposal.Completes()}, nil
}

// See sidecarTeamRoleCore.
func (self *sidecarTeamRemoteCore) planMemberRole(ctx context.Context, memberId sidecar.Id, role bridge.MemberRole) (*sidecarTeamRolePlan, error) {
	plan := &sidecarTeamRolePlan{}
	params := &sidecarTeamRoleRequest{MemberId: newId([16]byte(memberId)), Role: sidecarTeamRoleWord(role), Network: self.followedNetwork()}
	if err := self.remote.call(ctx, sidecarControlMethodAdminMemberRolePlan, params, false, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

// See sidecarTeamRoleCore: a Confirm method, sent confirmed, on a session of its own, as signMemberRevoke's is.
func (self *sidecarTeamRemoteCore) changeMemberRole(ctx context.Context, memberId sidecar.Id, role bridge.MemberRole, loseInboxes bool) (*sidecarTeamRevocation, error) {
	reply := &sidecarTeamRevocation{}
	params := &sidecarTeamRoleRequest{MemberId: newId([16]byte(memberId)), Role: sidecarTeamRoleWord(role), LoseInboxes: loseInboxes, Network: self.followedNetwork()}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodAdminMemberRole, params, true, reply); err != nil {
		return nil, err
	}
	return self.waits(ctx, reply), nil
}

// See sidecarTeamRoleCore.
func (self *sidecarTeamRemoteCore) memberProposals(ctx context.Context) ([]*sidecarTeamProposal, error) {
	reply := &sidecarTeamProposals{}
	if err := self.remote.call(ctx, sidecarControlMethodAdminMemberProposals, self.networkParams(), false, reply); err != nil {
		return nil, err
	}
	return reply.Proposals, nil
}

// See sidecarTeamRoleCore: a Confirm method, sent confirmed, on a session of its own, as signMemberRevoke's is.
func (self *sidecarTeamRemoteCore) cosignMemberProposal(ctx context.Context, proposalId string, effect string) (*sidecarTeamCosign, error) {
	reply := &sidecarTeamCosign{}
	params := &sidecarTeamCosignRequest{ProposalId: proposalId, Effect: effect, Network: self.followedNetwork()}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodAdminMemberCosign, params, true, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// See sidecarTeamRoleCore.
func (self *sidecarTeamNoCore) planMemberRole(ctx context.Context, memberId sidecar.Id, role bridge.MemberRole) (*sidecarTeamRolePlan, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamRoleCore.
func (self *sidecarTeamNoCore) changeMemberRole(ctx context.Context, memberId sidecar.Id, role bridge.MemberRole, loseInboxes bool) (*sidecarTeamRevocation, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamRoleCore.
func (self *sidecarTeamNoCore) memberProposals(ctx context.Context) ([]*sidecarTeamProposal, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamRoleCore.
func (self *sidecarTeamNoCore) cosignMemberProposal(ctx context.Context, proposalId string, effect string) (*sidecarTeamCosign, error) {
	return nil, errSidecarTeamNoCore
}

// The role change a request asks for, or the refusal of one that names no member or no role.
func sidecarTeamRoleRequestOf(requestJson string) (request *sidecarTeamRoleRequest, role bridge.MemberRole, refusal *sidecarTeamRefusal, err error) {
	request = &sidecarTeamRoleRequest{}
	if err := sidecarTeamDecode(requestJson, request); err != nil {
		return nil, 0, nil, err
	}
	if request.MemberId == nil {
		return nil, 0, sidecarTeamRequestRefusal("a role change names its member_id"), nil
	}
	role, ok := sidecar.ParseMemberRole(request.Role)
	if !ok {
		return nil, 0, sidecarTeamRequestRefusal(sidecar.ErrMemberRoleUnknown.Error()), nil
	}
	return request, role, nil, nil
}

// PlanChangeRole's answer.
type sidecarTeamRolePlanAnswer struct {
	sidecarTeamRefusal
	Plan *sidecarTeamRolePlan `json:"plan,omitempty"`
}

// The role change's plan (the file's comment). Reads the verified log, and the Team's paid seats where the role takes one
// that the member's did not: nothing is changed.
func (self *SidecarTeam) PlanChangeRole(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request, role, refusal, err := sidecarTeamRoleRequestOf(requestJson)
		if err != nil {
			return "", err
		}
		answer := &sidecarTeamRolePlanAnswer{}
		if refusal != nil {
			return self.answer(answer, refusal)
		}
		ctx, cancel := self.callCtx()
		defer cancel()
		answer.Plan, err = self.core.planMemberRole(ctx, sidecar.Id(request.MemberId.id), role)
		if err != nil {
			return self.answer(answer, self.coreRefusal(err))
		}
		if answer.Plan.Seats != nil {
			return self.answer(answer, self.seatsRefusal(answer.Plan.Seats))
		}
		// a plan changes nothing, so it tells no listener
		answer.Ok = true
		return sidecarTeamJson(answer)
	})
}

// ChangeRole's answer.
type sidecarTeamRoleAnswer struct {
	sidecarTeamRefusal
	MemberId *Id                    `json:"member_id,omitempty"`
	Role     string                 `json:"role,omitempty"`
	Change   *sidecarTeamRevocation `json:"change,omitempty"`
	// What holds the change, beside the codes inbox_keys and upgrade.
	Plan *sidecarTeamRolePlan `json:"plan,omitempty"`
}

// The member's role change, the person having confirmed its plan (the file's comment).
func (self *SidecarTeam) ChangeRole(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request, role, refusal, err := sidecarTeamRoleRequestOf(requestJson)
		if err != nil {
			return "", err
		}
		answer := &sidecarTeamRoleAnswer{}
		if refusal != nil {
			return self.answer(answer, refusal)
		}
		memberId := sidecar.Id(request.MemberId.id)
		answer.MemberId, answer.Role = request.MemberId, sidecarTeamRoleWord(role)
		ctx, cancel := self.callCtx()
		defer cancel()
		if !request.LoseInboxes {
			// a plan that can't be read holds nothing here, since the signature looks again
			plan, err := self.core.planMemberRole(ctx, memberId, role)
			switch {
			case err != nil:
			case plan.Seats != nil:
				answer.Plan = plan
				return self.answer(answer, self.seatsRefusal(plan.Seats))
			case sidecarTeamInboxesHeldBy(plan.Inboxes) != "":
				answer.Plan = plan
				return self.answer(answer, &sidecarTeamRefusal{Code: sidecarTeamCodeInboxKeys, Message: self.boundedMessage(sidecarTeamInboxesHeldBy(plan.Inboxes))})
			}
		}
		signCtx, signCancel := self.signCtx()
		defer signCancel()
		answer.Change, err = self.core.changeMemberRole(signCtx, memberId, role, request.LoseInboxes)
		if err != nil {
			return self.answer(answer, self.coreRefusal(err))
		}
		return self.answer(answer, nil)
	})
}

// MemberProposals' answer.
type sidecarTeamProposalsAnswer struct {
	sidecarTeamRefusal
	Proposals []*sidecarTeamProposal `json:"proposals"`
}

// The open changes to the team's people (the file's comment). Reads the verified log, and the Team's paid seats where a
// change needs one.
func (self *SidecarTeam) MemberProposals() (string, error) {
	return traceWithReturnError(func() (string, error) {
		answer := &sidecarTeamProposalsAnswer{Proposals: []*sidecarTeamProposal{}}
		ctx, cancel := self.callCtx()
		defer cancel()
		proposals, err := self.core.memberProposals(ctx)
		if err != nil {
			return self.answer(answer, self.coreRefusal(err))
		}
		answer.Proposals = append(answer.Proposals, proposals...)
		// a read changes nothing, so it tells no listener
		answer.Ok = true
		return sidecarTeamJson(answer)
	})
}

// ApproveMemberProposal's answer.
type sidecarTeamCosignAnswer struct {
	sidecarTeamRefusal
	Cosign *sidecarTeamCosign `json:"cosign,omitempty"`
}

// This device's signature of an open change to the team's people, the person having confirmed it (the file's comment).
func (self *SidecarTeam) ApproveMemberProposal(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarTeamCosignRequest{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamCosignAnswer{}
		if request.ProposalId == "" || request.Effect == "" {
			return self.answer(answer, sidecarTeamRequestRefusal("an approval names the proposal_id and effect the person was shown"))
		}
		ctx, cancel := self.signCtx()
		defer cancel()
		cosign, err := self.core.cosignMemberProposal(ctx, request.ProposalId, request.Effect)
		if err != nil {
			return self.answer(answer, self.coreRefusal(err))
		}
		answer.Cosign = cosign
		return self.answer(answer, nil)
	})
}
