//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_team_access_answers.go -- the core's answers about roles and access rules
// in the pages' own values, and a page's edits in the core's. Nothing here asks
// anybody, so a page that holds the policy itself reads through it as well as the
// source of a device does (sidecar_team_access_source.go).

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The page's question as the core takes it.
func sidecarTeamAccessQuestionOf(question *sidecarTeamAccessQuestion) (*sidecar.TeamAccessQuestion, error) {
	hostId, err := connect.ParseId(question.hostId)
	if err != nil {
		return nil, err
	}
	asked := &sidecar.TeamAccessQuestion{Role: sidecarTeamCoreRoleKey(question.role), Host: sidecar.Id(hostId), Protocol: question.protocol, Port: int(question.port)}
	if question.deviceId != "" {
		deviceId, err := connect.ParseId(question.deviceId)
		if err != nil {
			return nil, err
		}
		sidecarId := sidecar.Id(deviceId)
		asked.SidecarId = &sidecarId
	}
	return asked, nil
}

// The core's answer to a question.
func sidecarTeamAccessAnswerOf(read *sidecar.TeamAccessAnswer) *sidecarTeamAccessAnswer {
	answer := &sidecarTeamAccessAnswer{answer: read.Answer, reason: read.Reason, host: read.Host, granted: read.GrantId != "", timeMillis: read.TimeMs}
	if read.Rule != nil {
		answer.ruleId = sidecarTeamAccessIdOf(&read.Rule.RuleId)
	}
	switch answer.answer {
	case SidecarTeamAccessAllowed, SidecarTeamAccessDenied:
	default:
		// a word of a newer daemon's is no answer
		answer.answer = SidecarTeamAccessUnknown
	}
	return answer
}

func sidecarTeamLeftOutOf(records []*sidecar.ConfigLeftOutRecord) []sidecarTeamLeftOut {
	leftOut := []sidecarTeamLeftOut{}
	for _, record := range records {
		if record != nil {
			leftOut = append(leftOut, sidecarTeamLeftOut{
				record: record.Record, memberId: sidecarTeamAccessIdOf(record.MemberId), deviceId: sidecarTeamAccessIdOf(&record.SignerId),
			})
		}
	}
	return leftOut
}

func sidecarTeamRuleProblemOf(refusal *sidecar.AclPolicyEditRefusal) *SidecarTeamRuleProblem {
	if refusal == nil {
		return nil
	}
	return &SidecarTeamRuleProblem{FieldId: refusal.Field, ReasonId: refusal.Reason, Value: sidecarViewLine(refusal.Value)}
}

func sidecarTeamRuleFieldsTo(fields *sidecarTeamRuleFields) *sidecar.AclPolicyRuleFields {
	return &sidecar.AclPolicyRuleFields{
		Id: fields.name, Note: fields.note, Src: fields.from, Dst: fields.to, Allow: fields.allow, Ports: fields.ports, Via: fields.via,
		ExpiresMs: fields.expiresMillis, Approver: fields.approvers, Approvers: int(fields.approverCount), MaxExpiryMs: fields.maxMillis,
	}
}

// The edits as the core takes them. It names a rule that they add by its place among
// those they add to its list.
func sidecarTeamRulesEditingOf(edits []*sidecarTeamRulesEdit, members map[string]string) (*sidecar.AclPolicyEditing, error) {
	editing := &sidecar.AclPolicyEditing{Members: map[string]sidecar.Id{}}
	for email, memberId := range members {
		id, err := connect.ParseId(memberId)
		if err != nil {
			return nil, err
		}
		editing.Members[email] = sidecar.Id(id)
	}
	added, addedCounts := map[int64]int{}, map[string]int{}
	at := func(at *sidecarTeamRuleAt) *sidecar.AclPolicyEditAt {
		if at.addedId != 0 {
			return &sidecar.AclPolicyEditAt{Added: added[at.addedId]}
		}
		return &sidecar.AclPolicyEditAt{Index: at.index, Text: at.text}
	}
	for _, edit := range edits {
		made := &sidecar.AclPolicyEdit{Act: edit.act, Kind: edit.kind, Group: edit.group, Email: edit.email, List: edit.list, Check: edit.check}
		if own := edit.own; own != nil {
			id, err := connect.ParseId(own.id)
			if err != nil {
				return nil, err
			}
			roleId := sidecar.Id(id)
			made.RoleId = &roleId
			if edit.act != sidecarTeamRulesEditRoleRemove {
				made.Role = &sidecar.AclOwnRole{Id: roleId, Name: own.name, Group: own.group, Tag: own.tag, Range: own.addressRange, Directory: own.directory}
			}
		}
		switch edit.act {
		case sidecarTeamRulesEditAdd, sidecarTeamRulesEditSet:
			made.Rule = sidecarTeamRuleFieldsTo(edit.fields)
		}
		switch edit.act {
		case sidecarTeamRulesEditSet, sidecarTeamRulesEditRemove, sidecarTeamRulesEditMove, sidecarTeamRulesEditCheckRemove:
			made.At = at(&edit.at)
		}
		switch edit.act {
		case sidecarTeamRulesEditAdd, sidecarTeamRulesEditMove:
			switch {
			case edit.after != nil:
				made.After = at(edit.after)
			case !edit.atEnd:
				// the list's first place
				made.After = &sidecar.AclPolicyEditAt{Index: -1}
			}
		}
		if edit.act == sidecarTeamRulesEditAdd {
			addedCounts[edit.kind] += 1
			added[edit.id] = addedCounts[edit.kind]
		}
		editing.Edits = append(editing.Edits, made)
	}
	return editing, nil
}

// The core's plan in the page's own values.
func sidecarTeamRulesPlanOf(read *sidecar.AclPolicyEditPlan, edits []*sidecarTeamRulesEdit) *sidecarTeamRulesPlan {
	plan := &sidecarTeamRulesPlan{
		texts:  map[int64]string{},
		digest: read.Digest, previewOnly: read.PreviewOnly, leftOut: sidecarTeamLeftOutOf(read.LeftOut), pending: sidecarTeamLeftOutOf(read.Pending),
		unchanged: read.Unchanged,
		conflict:  len(read.Conflicts) != 0, departed: read.Departed, effectCount: read.EffectCount, repoCount: int64(read.RepoCount),
		addresses: sidecarTeamAddressMovesOf(read.AddressMoves),
	}
	for _, repo := range read.Repos {
		if repo != nil {
			plan.repos = append(plan.repos, &SidecarTeamRulesRepo{
				RepoId: repo.RepoId.String(), AddedCount: int64(repo.AddedCount), RemovedCount: int64(repo.RemovedCount),
			})
		}
	}
	for _, check := range read.EnclaveChecks {
		if check == nil {
			continue
		}
		for _, name := range check.Dst {
			if !slices.Contains(plan.closedEnclaves, name) {
				plan.closedEnclaves = append(plan.closedEnclaves, name)
			}
		}
	}
	for _, change := range read.Changes {
		if change == nil {
			continue
		}
		if 0 <= change.Edit && change.Edit < len(edits) {
			if text := sidecarTeamRuleWrittenBy(edits[change.Edit], change); text != "" {
				plan.texts[edits[change.Edit].serial] = text
			}
		}
		item := &SidecarTeamRulesChangeItem{
			MarkId: SidecarTeamRulesMarkChanged, KindId: change.Kind, Before: sidecarShownText(change.Before), After: sidecarShownText(change.After),
			Group: sidecarViewLine(change.Group), Email: sidecarViewLine(change.Email),
		}
		if change.Role != "" {
			item.KindId, item.Group, item.FollowsGroup = SidecarTeamAccessOwn, sidecarViewLine(change.Role), sidecarViewLine(change.FollowsGroup)
		}
		switch change.Act {
		case sidecar.AclPolicyEditRuleAdd, sidecar.AclPolicyEditGroupAdd, sidecar.AclPolicyEditPersonAdd, sidecar.AclPolicyEditStart, sidecar.AclPolicyEditRoleAdd:
			item.MarkId = SidecarTeamRulesMarkAdded
		case sidecar.AclPolicyEditRuleRemove, sidecar.AclPolicyEditGroupRemove, sidecar.AclPolicyEditPersonRemove, sidecar.AclPolicyEditCheckRemove, sidecar.AclPolicyEditRoleRemove:
			item.MarkId = SidecarTeamRulesMarkRemoved
		case sidecar.AclPolicyEditRuleMove:
			item.MarkId = SidecarTeamRulesMarkMoved
		}
		plan.items = append(plan.items, item)
	}
	for _, refusal := range read.Refusals {
		if refusal != nil {
			plan.problems = append(plan.problems, &sidecarTeamRulesPlanProblem{edit: refusal.Edit, fieldId: refusal.Field, reasonId: refusal.Reason, value: refusal.Value})
		}
	}
	for _, failed := range read.Failed {
		if failed != nil {
			plan.failed = append(plan.failed, &sidecarTeamRulesPlanFailed{
				at: sidecarTeamRuleAt{index: failed.At.Index, text: failed.At.Text}, list: failed.List, asker: failed.Src, check: failed.Check, unknown: failed.Unjudged,
			})
		}
	}
	for _, person := range read.People {
		if person != nil {
			plan.people = append(plan.people, &SidecarTeamRulesPerson{
				Email: sidecarViewLine(person.Email), MemberId: sidecarTeamAccessIdOf(&person.MemberId), RoleId: person.Role, DeviceCount: int64(len(person.DeviceIds)),
			})
		}
	}
	plan.effects = sidecarTeamRulesEffectsOf(read.Effects)
	for _, warning := range read.Warnings {
		if warning != nil {
			plan.warnings = append(plan.warnings, &sidecarTeamRulesPlanWarning{
				id: warning.Id, hard: warning.Hard, memberIds: sidecarTeamAccessIdsOf(warning.Members), deviceIds: sidecarTeamAccessIdsOf(warning.Devices), texts: warning.Texts,
			})
		}
	}
	return plan
}

func sidecarTeamAddressMovesOf(read *sidecar.TeamAddressMovesAnswer) *sidecarTeamAddressMoves {
	if read == nil {
		return nil
	}
	addresses := &sidecarTeamAddressMoves{
		stateId: read.State, updateIds: sidecarTeamAccessIdsOf(read.Devices), moreUpdates: read.DevicesMore, moveCount: read.MovingCount,
	}
	for _, moving := range read.Moving {
		if moving == nil {
			continue
		}
		move := &sidecarTeamAddressMove{
			deviceId: sidecarTeamAccessIdOf(&moving.SidecarId), address: moving.Address, addressRange: moving.Range, waits: moving.Waits,
		}
		if kind, id, _ := strings.Cut(moving.Role, ":"); kind == sidecar.TeamAccessRoleBuiltIn {
			move.builtIn = id
		} else {
			move.roleId = id
		}
		addresses.moves = append(addresses.moves, move)
	}
	return addresses
}

// The exact text of the rule that edit adds or changes, once change is saved, "" for an edit that does neither. The
// core shows a rule with the comments around it, which a change leaves as they are.
func sidecarTeamRuleWrittenBy(edit *sidecarTeamRulesEdit, change *sidecar.AclPolicyEditChange) string {
	switch {
	case edit.act != change.Act:
	case edit.act == sidecarTeamRulesEditAdd:
		return change.After
	case edit.act == sidecarTeamRulesEditSet:
		if above, after, found := strings.Cut(change.Before, edit.at.text); found {
			return strings.TrimSuffix(strings.TrimPrefix(change.After, above), after)
		}
	}
	return ""
}

// Whether err is target, or a daemon's refusal that says so.
func sidecarTeamAccessIs(err error, target error) bool {
	var refusal *sidecarControlError
	return errors.Is(err, target) || errors.As(err, &refusal) && strings.Contains(refusal.Message, target.Error())
}

// What a refused change of the rules says.
func sidecarTeamRulesError(err error) error {
	is := func(target error) bool { return sidecarTeamAccessIs(err, target) }
	switch {
	case err == nil:
		return nil
	case is(sidecar.ErrAclPolicyRole):
		return &sidecarTeamError{code: SidecarTeamErrorRole}
	case is(sidecar.ErrConfigWriterNotWriter):
		return &sidecarTeamError{code: SidecarTeamRulesErrorDevice}
	case is(sidecar.ErrSidecarActPresence):
		return &sidecarTeamError{code: SidecarTeamErrorPresence}
	case is(sidecar.ErrAclSaveUnconfirmed), is(sidecar.ErrAclSaveStale), is(sidecar.ErrConfigHeadConflict), is(sidecar.ErrConfigHeadMismatch):
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	case is(sidecar.ErrAclAttachEnclavesOff):
		return &sidecarTeamError{code: SidecarTeamOwnSessionsEnclavesOff}
	case is(sidecar.ErrAclAttachNoDocument), is(sidecar.ErrAclPolicyEditNoDocument), is(sidecar.ErrAclUnlockNoPolicy):
		return &sidecarTeamError{code: SidecarTeamRulesNoPolicy}
	}
	return sidecarTeamAccessError(err)
}

// The core's plan of turning the switch for a computer's own unlock, with the core's word that nothing would change.
func sidecarTeamUnlockPlanOf(plan *sidecar.AclSavePlan, unchanged bool, err error) (*sidecarTeamRulesPlan, error) {
	if err != nil {
		return nil, err
	}
	worked := &sidecarTeamRulesPlan{
		digest: hex.EncodeToString(plan.Digest[:]), unchanged: unchanged, previewOnly: plan.PreviewOnly,
		leftOut: sidecarTeamLeftOutOf(plan.LeftOut), pending: sidecarTeamLeftOutOf(plan.Pending),
	}
	if plan.Tests != nil {
		worked.failedTests = len(plan.Tests.Failures)
	}
	return worked, nil
}

// What a refused save of the rules says. One that a daemon or a time limit left without an answer may have been made; one
// that no daemon was there to take was not.
func sidecarTeamRulesSaveError(err error) error {
	said := sidecarTeamRulesError(err)
	var refusal *sidecarTeamError
	if said == nil || errors.As(said, &refusal) || errors.Is(err, errSidecarRemoteNotSent) {
		return said
	}
	for _, unanswered := range []error{context.Canceled, context.DeadlineExceeded, errSidecarRemoteOffline, errSidecarRemoteClosed} {
		if sidecarTeamAccessIs(err, unanswered) {
			return &sidecarTeamError{code: SidecarTeamErrorUnknown}
		}
	}
	return said
}

// What a failure of the core's says.
func sidecarTeamAccessError(err error) error {
	var refusal *sidecarControlError
	remote := errors.As(err, &refusal)
	is := func(target error) bool { return sidecarTeamAccessIs(err, target) }
	switch {
	case remote && refusal.Code == sidecarControlCodeMethodNotFound:
		// a daemon from before these pages
		return &sidecarTeamError{code: SidecarViewUpdateRequired}
	case is(sidecar.ErrTeamAccessNotHeld), is(sidecar.ErrSidecarNoIdentity), is(sidecar.ErrSidecarStoreAbsent):
		return &sidecarTeamError{code: SidecarTeamAccessNotHeld}
	case is(sidecar.ErrTeamAccessUpgrade):
		return &sidecarTeamError{code: SidecarTeamAccessUpgrade}
	case is(sidecar.ErrTeamAccessForked):
		return &sidecarTeamError{code: SidecarTeamAccessForked}
	}
	return err
}

// "" for none.
func sidecarTeamAccessIdOf(id *sidecar.Id) string {
	if id == nil {
		return ""
	}
	return connect.Id(*id).String()
}

func sidecarTeamAccessIdsOf(ids []sidecar.Id) []string {
	texts := make([]string, len(ids))
	for i := range ids {
		texts[i] = sidecarTeamAccessIdOf(&ids[i])
	}
	return texts
}

// The core's answer in the pages' own values. A value that a daemon left out is
// skipped, never made up.
func sidecarTeamAccessOf(read *sidecar.TeamAccess) *sidecarTeamAccess {
	access := &sidecarTeamAccess{
		stateNumber: read.N, timeMillis: read.TimeMs, hasDocument: read.HasDocument, emails: map[string]string{},
		signaturesNeeded: int64(read.SignaturesNeeded), adminCount: int64(read.Admins), oneOwner: read.OneOwner, ownSessions: read.OwnSessions,
		computerUnlock: string(read.ComputerUnlock), unlockRuleCount: int64(read.ComputerUnlockRules),
		testCount: int64(len(read.Tests)), keptKeys: read.Kept, rulesTaken: sidecarTeamRulesTakenOf(read.RulesTaken),
		ownRolesOn: read.OwnRolesOn, mayGive: read.MayGiveRights, notSignable: read.RightsNotSignable,
	}
	for _, own := range read.OwnRoles {
		if own != nil {
			access.ownRoles = append(access.ownRoles, &sidecarTeamOwnRole{
				id: sidecarTeamAccessIdOf(&own.Id), name: own.Name, group: own.Group, tag: own.Tag, addressRange: own.Range, directory: own.Directory, follows: sidecar.DirectoryGroupShown(own.Directory), builtIn: own.BuiltIn,
			})
		}
	}
	for _, rights := range read.RoleRights {
		if rights != nil {
			access.rights = append(access.rights, &sidecarTeamRoleRights{
				roleId: sidecarTeamAccessIdOf(&rights.RoleId), rights: rights.Rights, memberIds: sidecarTeamAccessIdsOf(rights.MemberIds),
			})
		}
	}
	if saved := read.Saved; saved != nil {
		access.savedMemberId, access.savedDeviceId = sidecarTeamAccessIdOf(saved.MemberId), sidecarTeamAccessIdOf(&saved.SidecarId)
	}
	ruleIds := map[string]bool{}
	// a role's rules by their places in the answer
	places := make([]int, len(read.Rules))
	for i, rule := range read.Rules {
		places[i] = -1
		if rule == nil {
			continue
		}
		places[i] = len(access.rules)
		id := sidecarTeamAccessIdOf(&rule.RuleId)
		for ruleIds[id] {
			// one rule that is written twice is two rows
			id += "+"
		}
		ruleIds[id] = true
		access.rules = append(access.rules, &sidecarTeamAccessRule{
			id: id, kind: rule.Kind, number: int64(rule.Index) + 1, name: rule.DocumentId, note: rule.Note, from: rule.Src, to: rule.Dst,
			allow: rule.Allow, ports: rule.Ports, via: rule.Via, expiresMillis: rule.ExpiresMs, expired: rule.Expired,
			approvers: rule.Approver, approverCount: int64(rule.Approvers), maxMillis: rule.MaxExpiryMs,
			text: rule.Text, comment: rule.Comment, keptKeys: rule.Kept,
		})
	}
	for _, role := range read.Roles {
		if role != nil && role.Kind == SidecarTeamAccessOwn {
			// made from the policy's own block and the groups and tags here
			continue
		}
		if role == nil {
			continue
		}
		made := &sidecarTeamAccessRole{key: role.Key, kind: role.Kind, name: role.Name, directory: role.Directory, owners: role.Owners}
		for _, person := range role.People {
			if person != nil {
				made.people = append(made.people, &sidecarTeamAccessPerson{
					memberId: sidecarTeamAccessIdOf(person.MemberId), email: person.Email, inTeam: person.Member, inForce: person.InForce,
				})
			}
		}
		for _, id := range role.DeviceIds {
			made.deviceIds = append(made.deviceIds, sidecarTeamAccessIdOf(&id))
		}
		for _, i := range role.Reach {
			if 0 <= i && i < len(places) && 0 <= places[i] {
				made.reach = append(made.reach, places[i])
			}
		}
		access.roles = append(access.roles, made)
	}
	for _, device := range read.Devices {
		if device != nil {
			access.devices = append(access.devices, &sidecarTeamAccessDevice{
				id: sidecarTeamAccessIdOf(&device.SidecarId), memberId: sidecarTeamAccessIdOf(device.MemberId), sponsorId: sidecarTeamAccessIdOf(device.SponsorId),
				name: device.Name, tags: device.Tags, ephemeral: device.Ephemeral, address: device.Address, state: device.State,
				letIn: sidecarDeviceLetInOf(device.LetIn),
			})
		}
	}
	if addresses := read.Addresses; addresses != nil {
		access.addresses = &SidecarTeamAddresses{
			Block: addresses.Block, Services: addresses.Services, DeviceLimit: int64(addresses.HostCount), TakenCount: int64(addresses.Taken),
		}
	}
	for _, proposal := range read.Proposals {
		if proposal == nil {
			continue
		}
		made := &sidecarTeamAccessProposal{
			id: proposal.ProposalId, change: proposal.Change, shown: proposal.Shown && sidecarTeamChangeHasWords(proposal.Change), notAfterMillis: proposal.NotAfterMs, window: proposal.Window, stopBy: proposal.StopBy, alone: proposal.Alone,
			counted: int64(proposal.Counted), needed: int64(proposal.Needed), signed: proposal.Signed, maySign: proposal.MaySign,
			memberId: sidecarTeamAccessIdOf(proposal.MemberId), deviceId: sidecarTeamAccessIdOf(proposal.SidecarId), role: proposal.Role,
			tags: proposal.Tags, compromised: proposal.Compromised, replaces: proposal.Replaces, neededBefore: int64(proposal.NeededBefore), neededAfter: int64(proposal.NeededAfter),
			completes: proposal.Completes, needsOwner: proposal.NeedsOwner, superseded: proposal.Superseded, locking: proposal.Locking, digest: proposal.Digest,
			noDevice: proposal.NoDevice, ownerFirst: proposal.OwnerFirst, needsSeat: proposal.Seats != nil,
			ownRoleId: sidecarTeamAccessIdOf(proposal.RoleId), rightsBefore: proposal.RightsBefore, rightsAfter: proposal.RightsAfter,
			rightsMoved: sidecarTeamRightsMovedOf(proposal.People), losses: sidecarTeamInboxLossesOf(proposal.Inboxes), follows: proposal.Follows, followGroup: sidecar.DirectoryGroupShown(proposal.FollowGroup),
		}
		for i := range proposal.Gaining {
			made.gaining = append(made.gaining, sidecarTeamAccessIdOf(&proposal.Gaining[i]))
		}
		if enclave := proposal.Enclave; enclave != nil {
			made.enclaveEndsMillis, made.enclaveKeySha256 = enclave.NotAfterMs, enclave.IdentityKeySha256
		}
		if !made.saysWhom() {
			made.shown = false
		}
		for _, signer := range proposal.Signers {
			if signer != nil {
				made.signers = append(made.signers, &sidecarTeamAccessSigner{
					memberId: sidecarTeamAccessIdOf(signer.MemberId), deviceId: sidecarTeamAccessIdOf(signer.SidecarId), recovery: signer.Recovery,
				})
			}
		}
		for _, change := range proposal.Roles {
			if change != nil {
				made.roles = append(made.roles, &sidecarTeamAccessRoleChange{memberId: sidecarTeamAccessIdOf(&change.MemberId), before: change.Before, after: change.After})
			}
		}
		if made.change == SidecarTeamChangeMemberAdmit && proposal.RoleBefore != "" {
			// the admission of somebody who is a member already gives them another role, maybe a lesser one, and lets nobody in
			made.change, made.roles = SidecarTeamChangeRoles, []*sidecarTeamAccessRoleChange{{memberId: made.memberId, before: proposal.RoleBefore, after: made.role}}
			made.memberId, made.role = "", ""
		}
		access.proposals = append(access.proposals, made)
	}
	return access
}

// Whether the apps have words for what a waiting change does. One without is SidecarTeamChangeOther and signed on no
// page: what a newer daemon says.
func sidecarTeamChangeHasWords(change string) bool {
	switch change {
	case SidecarTeamChangeRoles, SidecarTeamChangeRoleRights, SidecarTeamChangeRoleFollow, SidecarTeamChangeMemberAdmit, SidecarTeamChangeMemberRemove,
		SidecarTeamChangeDeviceAdmit, SidecarTeamChangeEnclaveAdmit, SidecarTeamChangeDeviceRevoke, SidecarTeamChangeSuspend, SidecarTeamChangeUnsuspend, SidecarTeamChangeRecoveryCode:
		return true
	}
	return false
}

// The key by which the core's question names a role of the page's key.
func sidecarTeamCoreRoleKey(key string) string {
	if id, own := strings.CutPrefix(key, SidecarTeamAccessOwn+":"); own {
		return "role:" + id
	}
	return key
}

func sidecarTeamRightsMovedOf(people []*sidecar.TeamAccessRightsChange) []*sidecarTeamRightsMoved {
	moved := []*sidecarTeamRightsMoved{}
	for _, change := range people {
		if change != nil {
			moved = append(moved, &sidecarTeamRightsMoved{memberId: sidecarTeamAccessIdOf(&change.MemberId), gains: change.Gains, loses: change.Loses})
		}
	}
	return moved
}

// The core's plan of a role's rights in the page's own values. One that isn't about what
// was asked is no plan: nobody signs what they could not read.
func sidecarTeamRightsPlanOf(read *sidecar.SidecarRightsPlan, asked *sidecarTeamRightsAsked) (*sidecarTeamRightsPlan, error) {
	if read.Digest == "" || sidecarTeamAccessIdOf(&read.RoleId) != asked.roleId || !slices.Equal(read.After, asked.rights) || len(read.People) == 0 {
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	return &sidecarTeamRightsPlan{
		digest: read.Digest, before: read.Before, after: read.After, people: sidecarTeamRightsMovedOf(read.People),
		signaturesNeeded: int64(read.Needed), needsOwner: read.NeedsOwner, replaces: len(read.Waiting) != 0,
		followsGroup: read.FollowsGroup,
	}, nil
}

// What the core says of turning own roles on. Roles that are on already are another
// Team than the one that was shown.
func sidecarTeamRolesOnPlanOf(read *sidecar.SidecarRolesOnPlan) (*sidecarTeamRolesOnPlan, error) {
	if read.On || read.Digest == "" {
		return nil, &sidecarTeamError{code: SidecarTeamErrorChanged}
	}
	plan := &sidecarTeamRolesOnPlan{digest: read.Digest, deviceCount: int64(len(read.DeviceIds)), more: read.More}
	for _, deviceId := range read.DeviceIds {
		plan.deviceIds = append(plan.deviceIds, sidecarTeamAccessIdOf(&deviceId))
	}
	return plan, nil
}

// What a refused turning-on says.
func sidecarTeamRolesOnError(err error) error {
	is := func(target error) bool { return sidecarTeamAccessIs(err, target) }
	switch {
	case err == nil:
		return nil
	case is(sidecar.ErrSidecarApprovalChanged):
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	case is(sidecar.ErrSidecarActPresence):
		return &sidecarTeamError{code: SidecarTeamErrorPresence}
	case is(sidecar.ErrAuthFeatureUnsupported):
		return &sidecarTeamError{code: SidecarTeamAccessUpgrade}
	case is(sidecar.ErrAuthFeatureServicesLack), is(sidecar.ErrTeamRolesOnUnknown):
		return &sidecarTeamError{code: SidecarTeamRolesOnNotYet}
	case is(sidecar.ErrServiceSettingsSigner):
		return &sidecarTeamError{code: SidecarTeamErrorRole}
	}
	return sidecarTeamRulesError(err)
}

// Whether everything that its signature stands for can be said of the change. A recovery
// code without its owner, and a cloud computer without its owner, its end or its key, are
// signed by nobody.
func (self *sidecarTeamAccessProposal) saysWhom() bool {
	switch self.change {
	case SidecarTeamChangeRecoveryCode:
		return self.memberId != ""
	case SidecarTeamChangeEnclaveAdmit:
		return self.memberId != "" && self.enclaveEndsMillis != 0 && self.enclaveKeySha256 != ""
	}
	return true
}

func sidecarTeamRulesEffectsOf(read []*sidecar.AclPolicyEffect) []*sidecarTeamRulesPlanEffect {
	effects := []*sidecarTeamRulesPlanEffect{}
	for _, effect := range read {
		if effect != nil {
			effects = append(effects, &sidecarTeamRulesPlanEffect{
				gains: effect.Gains, kind: effect.Kind, memberIds: sidecarTeamAccessIdsOf(effect.Members), deviceIds: sidecarTeamAccessIdsOf(effect.Devices),
				toMemberIds: sidecarTeamAccessIdsOf(effect.ToMembers), toDeviceIds: sidecarTeamAccessIdsOf(effect.ToDevices), what: effect.To,
				ways: effect.Actions, ports: effect.Ports,
			})
		}
	}
	return effects
}

func sidecarTeamRulesTakenOf(read []*sidecar.ConfigRulesTaken) []*sidecarTeamRulesTaken {
	rulesTaken := []*sidecarTeamRulesTaken{}
	for _, taken := range read {
		if taken != nil {
			rulesTaken = append(rulesTaken, &sidecarTeamRulesTaken{
				version: taken.Version, beforeMillis: taken.BeforeMs, timeMillis: taken.TimeMs,
				signerDeviceId: sidecarTeamAccessIdOf(taken.SignerId), signerMemberId: sidecarTeamAccessIdOf(taken.SignerMemberId),
				compared: taken.Compared, gainCount: taken.GainCount, gains: sidecarTeamRulesEffectsOf(taken.Gains),
			})
		}
	}
	return rulesTaken
}
