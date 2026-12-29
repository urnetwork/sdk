//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_team_role_answers.go -- the core's answers about a change of a person's role,
// and a signature on another admin's change, in the pages' own values. Nothing here asks
// anybody, so a page that signs by its own core reads through it as well as the source of
// a device does (sidecar_team_role_source.go).

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// What giving the person role does, with their devices as policy has them.
func sidecarTeamRolePlanOf(read *sidecar.SidecarRolePlan, memberId sidecar.Id, role string, policy *sidecar.TeamAccess) (*sidecarTeamRolePlan, error) {
	if len(read.Roles) != 1 || read.Roles[0] == nil || read.Roles[0].MemberId != memberId || read.Roles[0].After != role {
		// the page has no words for it, and nobody signs what they could not read
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	if read.Seats != nil {
		// no signature is asked for a change that nobody can make before a seat is bought or freed
		return nil, &sidecarTeamError{code: SidecarTeamErrorUpgrade, message: read.Seats.Notice}
	}
	plan := &sidecarTeamRolePlan{
		digest: read.Digest, from: read.Roles[0].Before, signaturesNeeded: int64(read.Needed), needsOwner: read.NeedsOwner,
		neededBefore: int64(read.NeededBefore), neededAfter: int64(read.NeededAfter), replaces: read.Replaces != "", followsGroup: read.FollowsGroup,
	}
	for _, device := range policy.Devices {
		if device != nil && device.MemberId != nil && *device.MemberId == memberId {
			plan.devices = append(plan.devices, sidecarTeamRoleDevice{id: sidecarTeamAccessIdOf(&device.SidecarId), name: device.Name})
		}
	}
	plan.losses = sidecarTeamInboxLossesOf(read.Inboxes)
	return plan, nil
}

// The shared inboxes and the like whose keys a change of a role or a removal may take along.
func sidecarTeamInboxLossesOf(inboxes []*sidecar.InboxKeysAnswer) sidecarInboxKeysLosses {
	var losses sidecarInboxKeysLosses
	for _, inbox := range inboxes {
		if inbox != nil {
			losses = append(losses, SidecarInboxKeysLoss{
				KindId: inbox.Inbox, RepoId: sidecarTeamAccessIdOf(&inbox.RepoId), Name: sidecarViewLine(inbox.Name), KeysId: inbox.Keys, Holds: inbox.Holds,
				Notice: sidecarViewLine(inbox.Notice),
			})
		}
	}
	return losses
}

// What the signature on a change of a role did.
func sidecarTeamRoleSignedOf(pending bool, proposalId string) *sidecarTeamSigned {
	switch {
	case pending:
		return &sidecarTeamSigned{signature: SidecarTeamSignaturePending}
	case proposalId != "":
		return &sidecarTeamSigned{signature: SidecarTeamSignatureProposed, endsMillis: time.Now().UnixMilli() + sidecarTeamRoleChangeLifetimeMillis}
	}
	return &sidecarTeamSigned{signature: SidecarTeamSignatureDone}
}

// What the signature on proposal did.
func sidecarTeamChangeSignedOf(pending bool, proposal *sidecarTeamAccessProposal) *sidecarTeamSigned {
	switch {
	case pending:
		return &sidecarTeamSigned{signature: SidecarTeamSignaturePending}
	case proposal.completes:
		return &sidecarTeamSigned{signature: SidecarTeamSignatureDone}
	}
	return &sidecarTeamSigned{signature: SidecarTeamSignatureProposed, endsMillis: proposal.notAfterMillis}
}

// The addresses that the people of proposal were shown by, as the core takes them.
func sidecarTeamAddressesOf(proposal *sidecarTeamAccessProposal, addresses map[string]string) (map[sidecar.Id]string, error) {
	named := map[sidecar.Id]string{}
	for _, memberId := range proposal.memberIds() {
		id, err := connect.ParseId(memberId)
		if err != nil {
			return nil, err
		}
		named[sidecar.Id(id)] = addresses[memberId]
	}
	return named, nil
}

// How many of the changes that wait this device's person can sign.
func sidecarTeamWaitingChangesOf(read *sidecar.TeamAccess) int64 {
	count := int64(0)
	for _, proposal := range sidecarTeamAccessOf(read).proposals {
		if proposal.notSignable(true) == "" {
			count += 1
		}
	}
	return count
}

// A sidecarTeamRightsAsked as the core takes it, with the address that was shown for
// each person it is about, empty for one who has none.
// The rights that a role is to have, and who holds them, as the core takes them.
type sidecarTeamCoreRights struct {
	roleId    sidecar.Id
	rights    []string
	memberIds []sidecar.Id
	addresses map[sidecar.Id]string
}

// What the person asks, with its ids read.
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

// The rights by the core's own type.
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
	// keys would be lost that the person has not said to lose
	{err: sidecar.ErrInboxKeysLost, code: SidecarTeamErrorInboxKeys},
	// it does something else now, somebody did it already, or it ended
	{err: sidecar.ErrSidecarApprovalChanged, code: SidecarTeamErrorChanged},
	{err: sidecar.ErrSidecarRoleSame, code: SidecarTeamErrorChanged},
	{err: sidecar.ErrSidecarTeamProposalUnknown, code: SidecarTeamErrorChanged},
}

// The refusal of a change that takes a paid seat while the Team has none free (§20.9): this device's own or api's, or a
// daemon's, whose reason is the limit's key. A purchase lifts it, as it does a join's. Nil for any other error.
func sidecarTeamSeatsError(err error) error {
	if refusal := sidecar.TeamSeatsRefusalOf(err); refusal != nil {
		return &sidecarTeamError{code: SidecarTeamErrorUpgrade, message: sidecar.LimitSentence(refusal)}
	}
	var remote *sidecarControlError
	if errors.As(err, &remote) && remote.Reason == sidecar.QuotaLimitKeyTeamSeats {
		return &sidecarTeamError{code: SidecarTeamErrorUpgrade, message: remote.Message}
	}
	return nil
}

// What a refused change of a role, or signature on one, says.
func sidecarTeamRoleError(err error) error {
	if err == nil {
		return nil
	}
	if seats := sidecarTeamSeatsError(err); seats != nil {
		return seats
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
