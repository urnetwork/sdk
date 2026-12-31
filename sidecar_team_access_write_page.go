//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_access_write_page.go -- what an admin changes on ur.io about who may do what in a Team: a person's role,
// another admin's change that waits for a signature, the access rules, and the Team's own roles (owner decision 1316).
//
//   - Every change is planned by the core at the state that it verified, shown, and signed by that plan's digest: one
//     that does something else by then signs nothing.
//   - The browser's own key confirms each one, over the plan or the statements themselves, and no answer counts for a
//     second change. Where the network's log asks no countersignature the core asks the key all the same, and a browser
//     without one changes nothing (sidecar's runRoleAct and aclSaveAsked). The page is told which kind of change waits
//     for the key (sidecar.HarnessSaveTeamChange, HarnessSaveAccessRules), not what it says.
//   - A role is given, and a change of people signed, only by the address that the page said of the person, which the
//     core holds to the config's. Nobody signs for a person of whom the page said none.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const (
	// How long a plan may take.
	sidecarTeamPagePlanTimeout = time.Minute
	// How long a change may take, with the 2 minutes that the browser's key may take in it.
	sidecarTeamPageSignTimeout = 3 * time.Minute
)

// What a refusal of the browser's key says, and rest for every other error.
func sidecarTeamPageError(err error, rest func(err error) error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errSidecarPresenceNoSigner):
		return &sidecarTeamError{code: SidecarTeamErrorPresence, presenceId: SidecarPresenceKeyNone}
	case errors.Is(err, sidecar.ErrSidecarActPresence):
		return &sidecarTeamError{code: SidecarTeamErrorPresence, presenceId: SidecarPresenceKeyRefused}
	}
	return rest(err)
}

// The browser's key, asked for a statement that the network's log takes a countersignature for.
func (self *sidecarTeamAccessPageSource) presence(ctx context.Context) sidecar.SidecarPresenceCheck {
	return self.owner.pageSavePresence(ctx, &sidecar.HarnessSaveStep{Save: sidecar.HarnessSaveTeamChange})
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamAccessPageSource) planOwnSessions(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPagePlanTimeout)
	defer cancel()
	change, err := core.PlanAclAttach(ctx, on)
	if err != nil {
		return nil, sidecarTeamRulesError(err)
	}
	plan := &sidecarTeamRulesPlan{added: change.Added, removed: change.Removed}
	if change.Save != nil {
		plan.digest, plan.previewOnly = hex.EncodeToString(change.Save.Digest[:]), change.Save.PreviewOnly
		plan.leftOut, plan.pending = sidecarTeamLeftOutOf(change.Save.LeftOut), sidecarTeamLeftOutOf(change.Save.Pending)
	}
	return plan, nil
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamAccessPageSource) saveOwnSessions(ctx context.Context, on bool, digest string) error {
	core, err := self.core()
	if err != nil {
		return err
	}
	planned, err := hex.DecodeString(digest)
	if err != nil || len(planned) != sha256.Size {
		return sidecarTeamRulesError(sidecar.ErrAclSaveUnconfirmed)
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	_, err = core.SaveAclAttach(ctx, on, [sha256.Size]byte(planned), sidecar.SidecarActConfirmed)
	return sidecarTeamPageError(err, sidecarTeamRulesSaveError)
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamAccessPageSource) planComputerUnlock(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPagePlanTimeout)
	defer cancel()
	plan, err := sidecarTeamUnlockPlanOf(core.PlanApprovalUnlockSwitch(ctx, on))
	if err != nil {
		return nil, sidecarTeamRulesError(err)
	}
	return plan, nil
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamAccessPageSource) saveComputerUnlock(ctx context.Context, on bool, digest string) error {
	core, err := self.core()
	if err != nil {
		return err
	}
	planned, err := hex.DecodeString(digest)
	if err != nil || len(planned) != sha256.Size {
		return sidecarTeamRulesError(sidecar.ErrAclSaveUnconfirmed)
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	_, err = core.SaveApprovalUnlockSwitch(ctx, on, [sha256.Size]byte(planned), sidecar.SidecarActConfirmed)
	return sidecarTeamPageError(err, sidecarTeamRulesSaveError)
}

// See sidecarTeamRulesWriter. It changes nothing of the Team, so no key is asked.
func (self *sidecarTeamAccessPageSource) seeRulesTaken(ctx context.Context, version uint64) error {
	core, err := self.core()
	if err != nil {
		return err
	}
	return sidecarTeamRulesSaveError(core.SeeRulesTaken(ctx, version, sidecar.SidecarActConfirmed))
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamAccessPageSource) planRules(ctx context.Context, edits []*sidecarTeamRulesEdit, members map[string]string) (*sidecarTeamRulesPlan, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	editing, err := sidecarTeamRulesEditingOf(edits, members)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPagePlanTimeout)
	defer cancel()
	read, err := core.PlanAclPolicyEdits(ctx, editing)
	if err != nil {
		return nil, sidecarTeamRulesError(err)
	}
	return sidecarTeamRulesPlanOf(read, edits), nil
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamAccessPageSource) saveRules(ctx context.Context, edits []*sidecarTeamRulesEdit, members map[string]string, digest string) error {
	core, err := self.core()
	if err != nil {
		return err
	}
	editing, err := sidecarTeamRulesEditingOf(edits, members)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	_, err = core.SaveAclPolicyEdits(ctx, editing, digest, sidecar.SidecarActConfirmed)
	return sidecarTeamPageError(err, sidecarTeamRulesSaveError)
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamAccessPageSource) ruleWords(kind string, fieldId string) []string {
	return sidecar.AclPolicyRuleWords(kind, fieldId)
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamAccessPageSource) rulePart(kind string, fieldId string, text string) (string, *SidecarTeamRuleProblem) {
	written, refusal := sidecar.AclPolicyRulePart(kind, fieldId, text)
	return written, sidecarTeamRuleProblemOf(refusal)
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamAccessPageSource) checkRule(kind string, fields *sidecarTeamRuleFields) *SidecarTeamRuleProblem {
	return sidecarTeamRuleProblemOf(sidecar.CheckAclPolicyRule(kind, sidecarTeamRuleFieldsTo(fields)))
}

// The person of asked, once the page said the address that the change shows.
func (self *sidecarTeamAccessPageSource) named(memberId string, address string) (sidecar.Id, error) {
	id, err := connect.ParseId(memberId)
	if err != nil {
		return sidecar.Id{}, err
	}
	names, _ := self.owner.teamNames.all()
	if said, known := names[memberId]; !known || said != address {
		return sidecar.Id{}, &sidecarTeamError{code: SidecarTeamErrorAddressUnconfirmed}
	}
	return sidecar.Id(id), nil
}

// See sidecarTeamRoleSource.
func (self *sidecarTeamAccessPageSource) planRole(ctx context.Context, asked sidecarTeamRoleAsked) (*sidecarTeamRolePlan, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	memberId, err := self.named(asked.memberId, asked.address)
	if err != nil {
		return nil, err
	}
	read, err := core.PlanRoleChangeWithKeys(ctx, memberId, sidecar.TeamAccessRoleOf(asked.role), asked.address)
	if err != nil {
		return nil, sidecarTeamRoleError(err)
	}
	policy, err := core.TeamAccess()
	if err != nil {
		return nil, sidecarTeamRoleError(err)
	}
	return sidecarTeamRolePlanOf(read, memberId, asked.role, policy)
}

// See sidecarTeamRoleSource.
func (self *sidecarTeamAccessPageSource) changeRole(ctx context.Context, asked sidecarTeamRoleAsked, digest string, losesKeys bool) (*sidecarTeamSigned, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	memberId, err := self.named(asked.memberId, asked.address)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	result, err := core.SignRoleChangeWith(ctx, &sidecar.SidecarRoleChangeArgs{
		MemberId: memberId, Role: sidecar.TeamAccessRoleOf(asked.role), Address: asked.address, Digest: digest, Origin: sidecar.SidecarActConfirmed,
		Check: self.presence(ctx), LoseInboxes: losesKeys,
	})
	if err != nil {
		return nil, sidecarTeamPageError(err, sidecarTeamSignError)
	}
	return sidecarTeamRoleSignedOf(result.Pending, result.ProposalId), nil
}

// See sidecarTeamSigner.
func (self *sidecarTeamAccessPageSource) signChange(ctx context.Context, proposal *sidecarTeamAccessProposal, addresses map[string]string) (*sidecarTeamSigned, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	for _, memberId := range proposal.memberIds() {
		if _, err := self.named(memberId, addresses[memberId]); err != nil {
			return nil, err
		}
	}
	named, err := sidecarTeamAddressesOf(proposal, addresses)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	result, err := core.CosignTeamProposal(ctx, proposal.id, named, proposal.digest, sidecar.SidecarActConfirmed, self.presence(ctx))
	if err != nil {
		return nil, sidecarTeamPageError(err, sidecarTeamSignError)
	}
	return sidecarTeamChangeSignedOf(result.Pending, proposal), nil
}

// The rights of asked as the core takes them, once the page said the address of everybody who is to hold them.
func (self *sidecarTeamAccessPageSource) namedRights(asked *sidecarTeamRightsAsked) (*sidecarTeamCoreRights, sidecar.MemberRights, error) {
	for _, memberId := range asked.memberIds {
		if _, err := self.named(memberId, asked.addresses[memberId]); err != nil {
			return nil, 0, err
		}
	}
	read, err := newSidecarTeamCoreRights(asked)
	if err != nil {
		return nil, 0, err
	}
	rights, err := read.memberRights()
	return read, rights, err
}

// See sidecarTeamRightsWriter.
func (self *sidecarTeamAccessPageSource) planRights(ctx context.Context, asked *sidecarTeamRightsAsked) (*sidecarTeamRightsPlan, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	named, rights, err := self.namedRights(asked)
	if err != nil {
		return nil, err
	}
	read, err := core.PlanRoleRights(named.roleId, rights, named.memberIds, named.addresses)
	if err != nil {
		return nil, sidecarTeamRoleError(err)
	}
	return sidecarTeamRightsPlanOf(read, asked)
}

// See sidecarTeamRightsWriter.
func (self *sidecarTeamAccessPageSource) signRights(ctx context.Context, asked *sidecarTeamRightsAsked, digest string) (*sidecarTeamSigned, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	named, rights, err := self.namedRights(asked)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	result, err := core.SignRoleRights(ctx, named.roleId, rights, named.memberIds, named.addresses, digest, sidecar.SidecarActConfirmed, self.presence(ctx))
	if err != nil {
		return nil, sidecarTeamPageError(err, sidecarTeamSignError)
	}
	return sidecarTeamRoleSignedOf(result.Pending, result.ProposalId), nil
}

// See sidecarTeamRightsWriter.
func (self *sidecarTeamAccessPageSource) planRolesOn(ctx context.Context) (*sidecarTeamRolesOnPlan, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPagePlanTimeout)
	defer cancel()
	read, err := core.PlanTeamRolesOn(ctx)
	if err != nil {
		return nil, sidecarTeamRolesOnError(err)
	}
	return sidecarTeamRolesOnPlanOf(read)
}

// See sidecarTeamRightsWriter.
func (self *sidecarTeamAccessPageSource) turnRolesOn(ctx context.Context, digest string) error {
	core, err := self.core()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	return sidecarTeamPageError(core.TurnTeamRolesOn(ctx, digest, sidecar.SidecarActConfirmed), sidecarTeamRolesOnError)
}

// See sidecarTeamRoleSource.
func (self *sidecarTeamAccessPageSource) oneOwner(ctx context.Context) (bool, error) {
	core, err := self.core()
	if err != nil {
		return false, err
	}
	read, err := core.TeamAccess()
	if err != nil {
		return false, sidecarTeamAccessError(err)
	}
	return read.OneOwner, nil
}

// See sidecarTeamPeopleSource: the people whose addresses the page said, as the signed config has them now. The page
// lists everybody by its own sign-in, and opens here the one whose role it changes.
func (self *sidecarTeamAccessPageSource) people(ctx context.Context, after string) (*sidecarTeamPeoplePage, error) {
	names, _ := self.owner.teamNames.all()
	page := &sidecarTeamPeoplePage{}
	for memberId, email := range names {
		if person := self.person(memberId, email); person != nil && after < memberId {
			page.people = append(page.people, *person)
		}
	}
	slices.SortFunc(page.people, func(a sidecarTeamPerson, b sidecarTeamPerson) int { return cmp.Compare(a.memberId, b.memberId) })
	return page, nil
}

// One of the Team's people as the signed config has them, nil for nobody of its.
func (self *sidecarTeamAccessPageSource) person(memberId string, email string) *sidecarTeamPerson {
	config := self.config()
	id, err := connect.ParseId(memberId)
	if config == nil || err != nil || config.State() == nil {
		return nil
	}
	row := config.State().Member(sidecar.Id(id))
	if row == nil {
		return nil
	}
	core, err := self.core()
	if err != nil {
		return nil
	}
	own, held := core.OwnMemberId()
	return &sidecarTeamPerson{
		memberId: memberId, email: email, role: sidecarMailRoleWord(row.GetRole()), roleSigned: true, me: held && own == sidecar.Id(id),
	}
}

// Opens one of the Team's people by the address that the page's own sign-in reads of them, "" where it has none.
func (self *SidecarTeamPeopleViewController) OpenNamedPerson(memberId string, email string) {
	memberId = idTextOf(memberId)
	source := self.source.(*sidecarTeamAccessPageSource)
	source.owner.teamNames.say(memberId, email)
	self.do(func() {
		person := source.person(memberId, email)
		if person == nil || !self.sees() {
			return
		}
		self.change(func(state *sidecarTeamPeopleState) {
			state.person = sidecarTeamPersonRowOf(person)
		})
	})
}
