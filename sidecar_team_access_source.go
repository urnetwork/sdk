//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_access_source.go -- where the pages about roles and access rules
// read (sidecar_team_access.go): the core of this device, which answers from the
// config it verified, in place or through `ur daemon` (sidecar's team_access.go,
// team_access_check.go and daemon_team_access.go). No server is asked.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The member device's side. Apart from sidecarTeamCore, since a build for a page
// holds no policy to read.
type sidecarTeamAccessCore interface {
	teamAccess(ctx context.Context) (*sidecar.TeamAccess, error)
	checkTeamAccess(ctx context.Context, question *sidecar.TeamAccessQuestion) (*sidecar.TeamAccessAnswer, error)
	// the switch for people's own Bot sessions: its change, and the save of the plan
	// that digest names, as the person confirmed it
	planOwnSessions(ctx context.Context, on bool) (*sidecarControlTeamSessionsPlanReply, error)
	saveOwnSessions(ctx context.Context, on bool, digest string) error
	// the same of the switch for approving with a computer's own unlock
	planComputerUnlock(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error)
	saveComputerUnlock(ctx context.Context, on bool, digest string) error
	// the person looked at the rules taken as they were found, up to version
	seeRulesTaken(ctx context.Context, version uint64) error
	// a person's edits of the policy: what they change, and the save of the plan that
	// digest names
	planRules(ctx context.Context, editing *sidecar.AclPolicyEditing) (*sidecar.AclPolicyEditPlan, error)
	saveRules(ctx context.Context, editing *sidecar.AclPolicyEditing, digest string) error
	// turning the Team's own roles on: what it does, and doing it as the plan of digest
	// said
	planRolesOn(ctx context.Context) (*sidecar.SidecarRolesOnPlan, error)
	turnRolesOn(ctx context.Context, digest string) error
}

func (self *sidecarTeamLocalCore) teamAccess(ctx context.Context) (*sidecar.TeamAccess, error) {
	return self.local.TeamAccess()
}

func (self *sidecarTeamLocalCore) checkTeamAccess(ctx context.Context, question *sidecar.TeamAccessQuestion) (*sidecar.TeamAccessAnswer, error) {
	return self.local.CheckTeamAccess(question)
}

func (self *sidecarTeamLocalCore) planOwnSessions(ctx context.Context, on bool) (*sidecarControlTeamSessionsPlanReply, error) {
	change, err := self.local.PlanAclAttach(ctx, on)
	if err != nil {
		return nil, err
	}
	plan := &sidecarControlTeamSessionsPlanReply{Added: change.Added, Removed: change.Removed}
	if change.Save != nil {
		plan.Digest, plan.PreviewOnly = hex.EncodeToString(change.Save.Digest[:]), change.Save.PreviewOnly
		plan.LeftOut, plan.Pending = change.Save.LeftOut, change.Save.Pending
	}
	return plan, nil
}

func (self *sidecarTeamLocalCore) saveOwnSessions(ctx context.Context, on bool, digest string) error {
	planned, err := hex.DecodeString(digest)
	if err != nil || len(planned) != sha256.Size {
		return sidecar.ErrAclSaveUnconfirmed
	}
	_, err = self.local.SaveAclAttach(ctx, on, [sha256.Size]byte(planned), sidecar.SidecarActConfirmed)
	return err
}

func (self *sidecarTeamLocalCore) planComputerUnlock(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	return sidecarTeamUnlockPlanOf(self.local.PlanApprovalUnlockSwitch(ctx, on))
}

func (self *sidecarTeamLocalCore) saveComputerUnlock(ctx context.Context, on bool, digest string) error {
	planned, err := hex.DecodeString(digest)
	if err != nil || len(planned) != sha256.Size {
		return sidecar.ErrAclSaveUnconfirmed
	}
	_, err = self.local.SaveApprovalUnlockSwitch(ctx, on, [sha256.Size]byte(planned), sidecar.SidecarActConfirmed)
	return err
}

func (self *sidecarTeamLocalCore) seeRulesTaken(ctx context.Context, version uint64) error {
	return self.local.SeeRulesTaken(ctx, version, sidecar.SidecarActConfirmed)
}

func (self *sidecarTeamLocalCore) planRules(ctx context.Context, editing *sidecar.AclPolicyEditing) (*sidecar.AclPolicyEditPlan, error) {
	return self.local.PlanAclPolicyEdits(ctx, editing)
}

func (self *sidecarTeamLocalCore) saveRules(ctx context.Context, editing *sidecar.AclPolicyEditing, digest string) error {
	_, err := self.local.SaveAclPolicyEdits(ctx, editing, digest, sidecar.SidecarActConfirmed)
	return err
}

func (self *sidecarTeamLocalCore) planRolesOn(ctx context.Context) (*sidecar.SidecarRolesOnPlan, error) {
	return self.local.PlanTeamRolesOn(ctx)
}

func (self *sidecarTeamLocalCore) turnRolesOn(ctx context.Context, digest string) error {
	return self.local.TurnTeamRolesOn(ctx, digest, sidecar.SidecarActConfirmed)
}

// The daemon's methods; TestSidecarTeamRemoteAccessMethods holds them and
// their params to its source.
const (
	sidecarControlMethodTeamAccess        = "team.access"
	sidecarControlMethodTeamAccessCheck   = "team.access.check"
	sidecarControlMethodTeamSessionsPlan  = "team.access.sessions.plan"
	sidecarControlMethodTeamSessionsSave  = "team.access.sessions.save"
	sidecarControlMethodTeamUnlockPlan    = "approvals.unlock.policy"
	sidecarControlMethodTeamUnlockSave    = "approvals.unlock.set"
	sidecarControlMethodTeamRulesPlan     = "team.access.edit.plan"
	sidecarControlMethodTeamRulesSave     = "team.access.edit.save"
	sidecarControlMethodTeamRolesOnPlan   = "team.roles.on.plan"
	sidecarControlMethodTeamRolesOn       = "team.roles.on"
	sidecarControlMethodTeamRulesTakenSee = "team.access.taken.see"
)

// Of both methods of turning own roles on; the second's has a digest.
type sidecarControlTeamRolesOnParams struct {
	Network string `json:"network,omitempty"`
	Digest  string `json:"digest,omitempty"`
}

type sidecarControlTeamRulesTakenSeeParams struct {
	Network string `json:"network,omitempty"`
	Version uint64 `json:"version"`
}

// Of both methods of the rules' edits; the save's has a digest.
type sidecarControlTeamRulesParams struct {
	Network string                    `json:"network,omitempty"`
	Editing *sidecar.AclPolicyEditing `json:"editing"`
	Digest  string                    `json:"digest,omitempty"`
}

type sidecarControlTeamSessionsPlanParams struct {
	Network string `json:"network,omitempty"`
	On      bool   `json:"on"`
}

// The daemon's reply (sidecar.DaemonTeamSessionsPlanReply, which a phone's core has not), and what the local core plans.
type sidecarControlTeamSessionsPlanReply struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	// What the save names, hex; empty where the switch already stands so.
	Digest      string                         `json:"digest,omitempty"`
	PreviewOnly bool                           `json:"preview_only,omitempty"`
	LeftOut     []*sidecar.ConfigLeftOutRecord `json:"left_out,omitempty"`
	Pending     []*sidecar.ConfigLeftOutRecord `json:"pending,omitempty"`
}

type sidecarControlTeamSessionsSaveParams struct {
	Network string `json:"network,omitempty"`
	On      bool   `json:"on"`
	Digest  string `json:"digest"`
}

// Of both methods of the switch for a computer's own unlock; the save's has a digest.
type sidecarControlTeamUnlockParams struct {
	Network string `json:"network,omitempty"`
	On      *bool  `json:"on,omitempty"`
	Digest  string `json:"digest,omitempty"`
}

// The daemon's reply (sidecar.DaemonApprovalsUnlockPolicyReply, which a phone's core has not), as far as a change needs it.
type sidecarControlTeamUnlockReply struct {
	Change *struct {
		On          bool                           `json:"on"`
		Digest      string                         `json:"digest"`
		Unchanged   bool                           `json:"unchanged,omitempty"`
		PreviewOnly bool                           `json:"preview_only,omitempty"`
		FailedTests int                            `json:"failed_tests,omitempty"`
		LeftOut     []*sidecar.ConfigLeftOutRecord `json:"left_out,omitempty"`
		Pending     []*sidecar.ConfigLeftOutRecord `json:"pending,omitempty"`
	} `json:"change,omitempty"`
}

type sidecarControlTeamAccessCheckParams struct {
	Network  string                      `json:"network,omitempty"`
	Question *sidecar.TeamAccessQuestion `json:"question"`
}

func (self *sidecarTeamRemoteCore) teamAccess(ctx context.Context) (*sidecar.TeamAccess, error) {
	access := &sidecar.TeamAccess{}
	if err := self.remote.call(ctx, sidecarControlMethodTeamAccess, &sidecarControlMembersParams{Network: self.network()}, false, access); err != nil {
		return nil, err
	}
	return access, nil
}

func (self *sidecarTeamRemoteCore) checkTeamAccess(ctx context.Context, question *sidecar.TeamAccessQuestion) (*sidecar.TeamAccessAnswer, error) {
	answer := &sidecar.TeamAccessAnswer{}
	params := &sidecarControlTeamAccessCheckParams{Network: self.network(), Question: question}
	if err := self.remote.call(ctx, sidecarControlMethodTeamAccessCheck, params, false, answer); err != nil {
		return nil, err
	}
	return answer, nil
}

func (self *sidecarTeamRemoteCore) planOwnSessions(ctx context.Context, on bool) (*sidecarControlTeamSessionsPlanReply, error) {
	plan := &sidecarControlTeamSessionsPlanReply{}
	params := &sidecarControlTeamSessionsPlanParams{Network: self.network(), On: on}
	if err := self.remote.call(ctx, sidecarControlMethodTeamSessionsPlan, params, false, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

// The Confirm method, sent confirmed.
func (self *sidecarTeamRemoteCore) saveOwnSessions(ctx context.Context, on bool, digest string) error {
	params := &sidecarControlTeamSessionsSaveParams{Network: self.network(), On: on, Digest: digest}
	return self.remote.call(ctx, sidecarControlMethodTeamSessionsSave, params, true, &struct{}{})
}

func (self *sidecarTeamRemoteCore) planComputerUnlock(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	reply := &sidecarControlTeamUnlockReply{}
	params := &sidecarControlTeamUnlockParams{Network: self.network(), On: &on}
	if err := self.remote.call(ctx, sidecarControlMethodTeamUnlockPlan, params, false, reply); err != nil {
		return nil, err
	}
	change := reply.Change
	if change == nil || change.On != on {
		// no plan of what was asked, so there is nothing to confirm
		return &sidecarTeamRulesPlan{}, nil
	}
	return &sidecarTeamRulesPlan{
		digest: change.Digest, unchanged: change.Unchanged, previewOnly: change.PreviewOnly, failedTests: change.FailedTests,
		leftOut: sidecarTeamLeftOutOf(change.LeftOut), pending: sidecarTeamLeftOutOf(change.Pending),
	}, nil
}

// The Confirm method, sent confirmed.
func (self *sidecarTeamRemoteCore) saveComputerUnlock(ctx context.Context, on bool, digest string) error {
	params := &sidecarControlTeamUnlockParams{Network: self.network(), On: &on, Digest: digest}
	return self.remote.call(ctx, sidecarControlMethodTeamUnlockSave, params, true, &struct{}{})
}

// The Confirm method, sent confirmed.
func (self *sidecarTeamRemoteCore) seeRulesTaken(ctx context.Context, version uint64) error {
	params := &sidecarControlTeamRulesTakenSeeParams{Network: self.network(), Version: version}
	return self.remote.call(ctx, sidecarControlMethodTeamRulesTakenSee, params, true, &struct{}{})
}

func (self *sidecarTeamRemoteCore) planRules(ctx context.Context, editing *sidecar.AclPolicyEditing) (*sidecar.AclPolicyEditPlan, error) {
	plan := &sidecar.AclPolicyEditPlan{}
	params := &sidecarControlTeamRulesParams{Network: self.network(), Editing: editing}
	if err := self.remote.call(ctx, sidecarControlMethodTeamRulesPlan, params, false, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

// The Confirm method, sent confirmed.
func (self *sidecarTeamRemoteCore) saveRules(ctx context.Context, editing *sidecar.AclPolicyEditing, digest string) error {
	params := &sidecarControlTeamRulesParams{Network: self.network(), Editing: editing, Digest: digest}
	return self.remote.call(ctx, sidecarControlMethodTeamRulesSave, params, true, &struct{}{})
}

func (self *sidecarTeamRemoteCore) planRolesOn(ctx context.Context) (*sidecar.SidecarRolesOnPlan, error) {
	plan := &sidecar.SidecarRolesOnPlan{}
	if err := self.remote.call(ctx, sidecarControlMethodTeamRolesOnPlan, &sidecarControlTeamRolesOnParams{Network: self.network()}, false, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

// The Confirm method, sent confirmed.
func (self *sidecarTeamRemoteCore) turnRolesOn(ctx context.Context, digest string) error {
	params := &sidecarControlTeamRolesOnParams{Network: self.network(), Digest: digest}
	return self.remote.call(ctx, sidecarControlMethodTeamRolesOn, params, true, &struct{}{})
}

// The core that reads the policy, for the sign-in that this view is of.
func (self *sidecarTeamCoreSource) accessCore() (sidecarTeamAccessCore, error) {
	if err := self.bound(); err != nil {
		return nil, err
	}
	core, ok := self.team.core.(sidecarTeamAccessCore)
	if !ok {
		return nil, &sidecarTeamError{code: SidecarViewNotBuilt}
	}
	return core, nil
}

// See sidecarTeamAccessSource.
func (self *sidecarTeamCoreSource) access(ctx context.Context) (*sidecarTeamAccess, error) {
	core, err := self.accessCore()
	if err != nil {
		return nil, err
	}
	read, err := core.teamAccess(ctx)
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	access := sidecarTeamAccessOf(read)
	names, _ := self.names()
	for id, email := range names {
		access.emails[connect.Id(id).String()] = email
	}
	self.nameRest(ctx, access)
	self.nameSigned(ctx, access)
	return access, nil
}

// Names the people after the Team's first page, which is all that its own read lists: an
// address that no list was seen to have counts as nobody's. A page that can't be read
// ends it, and those after it stay unnamed.
func (self *sidecarTeamCoreSource) nameRest(ctx context.Context, access *sidecarTeamAccess) {
	state := self.team.viewStateOf(self.api)
	if state == nil || !state.MembersMore || len(state.Members) == 0 {
		return
	}
	after := ""
	for _, member := range state.Members {
		after = max(after, member.MemberId.String())
	}
	for {
		page, err := self.people(ctx, after)
		if err != nil {
			return
		}
		for _, person := range page.people {
			if person.email != "" {
				access.emails[person.memberId] = person.email
			}
		}
		last := page.lastId()
		if !page.more || last <= after {
			return
		}
		after = last
	}
}

// See sidecarTeamAccessSource.
func (self *sidecarTeamCoreSource) check(ctx context.Context, question *sidecarTeamAccessQuestion) (*sidecarTeamAccessAnswer, error) {
	core, err := self.accessCore()
	if err != nil {
		return nil, err
	}
	asked, err := sidecarTeamAccessQuestionOf(question)
	if err != nil {
		return nil, err
	}
	read, err := core.checkTeamAccess(ctx, asked)
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	return sidecarTeamAccessAnswerOf(read), nil
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) planOwnSessions(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	core, err := self.accessCore()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	read, err := core.planOwnSessions(ctx, on)
	if err != nil {
		return nil, sidecarTeamRulesError(err)
	}
	return &sidecarTeamRulesPlan{
		added: read.Added, removed: read.Removed, digest: read.Digest, previewOnly: read.PreviewOnly,
		leftOut: sidecarTeamLeftOutOf(read.LeftOut), pending: sidecarTeamLeftOutOf(read.Pending),
	}, nil
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) saveOwnSessions(ctx context.Context, on bool, digest string) error {
	core, err := self.accessCore()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	return sidecarTeamRulesSaveError(core.saveOwnSessions(ctx, on, digest))
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) planComputerUnlock(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	core, err := self.accessCore()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	plan, err := core.planComputerUnlock(ctx, on)
	if err != nil {
		return nil, sidecarTeamRulesError(err)
	}
	return plan, nil
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) saveComputerUnlock(ctx context.Context, on bool, digest string) error {
	core, err := self.accessCore()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	return sidecarTeamRulesSaveError(core.saveComputerUnlock(ctx, on, digest))
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) seeRulesTaken(ctx context.Context, version uint64) error {
	core, err := self.accessCore()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	return sidecarTeamRulesSaveError(core.seeRulesTaken(ctx, version))
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) planRules(ctx context.Context, edits []*sidecarTeamRulesEdit, members map[string]string) (*sidecarTeamRulesPlan, error) {
	core, err := self.accessCore()
	if err != nil {
		return nil, err
	}
	editing, err := sidecarTeamRulesEditingOf(edits, members)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	read, err := core.planRules(ctx, editing)
	if err != nil {
		return nil, sidecarTeamRulesError(err)
	}
	return sidecarTeamRulesPlanOf(read, edits), nil
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) saveRules(ctx context.Context, edits []*sidecarTeamRulesEdit, members map[string]string, digest string) error {
	core, err := self.accessCore()
	if err != nil {
		return err
	}
	editing, err := sidecarTeamRulesEditingOf(edits, members)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	return sidecarTeamRulesSaveError(core.saveRules(ctx, editing, digest))
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) ruleWords(kind string, fieldId string) []string {
	return sidecar.AclPolicyRuleWords(kind, fieldId)
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) rulePart(kind string, fieldId string, text string) (string, *SidecarTeamRuleProblem) {
	written, refusal := sidecar.AclPolicyRulePart(kind, fieldId, text)
	return written, sidecarTeamRuleProblemOf(refusal)
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) checkRule(kind string, fields *sidecarTeamRuleFields) *SidecarTeamRuleProblem {
	return sidecarTeamRuleProblemOf(sidecar.CheckAclPolicyRule(kind, sidecarTeamRuleFieldsTo(fields)))
}

// See sidecarTeamAddSource.
func (self *sidecarTeamCoreSource) keyRoles(ctx context.Context) ([]*sidecarTeamKeyRole, error) {
	core, err := self.accessCore()
	if err != nil {
		return nil, err
	}
	read, err := core.teamAccess(ctx)
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	roles := []*sidecarTeamKeyRole{}
	for _, role := range read.Roles {
		if role != nil && role.Kind == sidecar.TeamAccessRoleTag && sidecarTeamTagIdValid(role.TagId) {
			roles = append(roles, &sidecarTeamKeyRole{key: role.Key, name: role.Name, tagId: idDigitsOf(role.TagId), owned: role.MayApply})
		}
	}
	return roles, nil
}

// The tag of a key as the server takes it, none for the person's own devices. The
// policy is read again as the key is made: the tag under the name that the person
// chose has to be the same one still.
func (self *sidecarTeamCoreSource) keyTagIds(ctx context.Context, chosen *sidecarTeamKeyRole) ([]string, error) {
	if chosen == nil {
		return nil, nil
	}
	roles, err := self.keyRoles(ctx)
	if err != nil {
		return nil, err
	}
	for _, role := range roles {
		if *role == *chosen {
			return []string{role.tagId}, nil
		}
	}
	return nil, &sidecarTeamError{code: SidecarTeamErrorChanged}
}

// See sidecarTeamRightsWriter.
func (self *sidecarTeamCoreSource) planRolesOn(ctx context.Context) (*sidecarTeamRolesOnPlan, error) {
	core, err := self.accessCore()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	read, err := core.planRolesOn(ctx)
	if err != nil {
		return nil, sidecarTeamRolesOnError(err)
	}
	return sidecarTeamRolesOnPlanOf(read)
}

// See sidecarTeamRightsWriter.
func (self *sidecarTeamCoreSource) turnRolesOn(ctx context.Context, digest string) error {
	core, err := self.accessCore()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	return sidecarTeamRolesOnError(core.turnRolesOn(ctx, digest))
}
