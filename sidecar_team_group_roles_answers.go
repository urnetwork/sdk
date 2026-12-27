//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_team_group_roles_answers.go -- the core's answers about the groups at the
// sign-in provider and the roles that follow them, in the page's own values, and its
// changes through whoever makes the steps: this device's core, a daemon by its methods,
// or the core of ur.io's page Worker (sidecar's directory_roles_run.go).

import (
	"context"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The page's key of a role that the core names by key.
func sidecarTeamGroupRoleKey(role *sidecar.DirectoryRole) string {
	if role.RoleId != nil {
		return sidecarTeamOwnRoleKey(sidecarTeamAccessIdOf(role.RoleId))
	}
	return role.Key
}

func sidecarTeamGroupsReadOf(read *sidecar.DirectoryRoles) *sidecarTeamGroupsRead {
	made := &sidecarTeamGroupsRead{connected: read.Connected, syncOn: read.SyncOn, more: read.More, mayChange: read.MayChange}
	keys := map[string]string{}
	for _, role := range read.Roles {
		if role == nil {
			continue
		}
		shown := &sidecarTeamGroupRole{key: sidecarTeamGroupRoleKey(role), kind: SidecarTeamAccessBuiltIn, name: role.Name, signed: role.Signed}
		if role.RoleId != nil {
			shown.kind = SidecarTeamAccessOwn
		}
		keys[role.Key] = shown.key
		made.roles = append(made.roles, shown)
	}
	for _, group := range read.Groups {
		if group != nil {
			made.groups = append(made.groups, &sidecarTeamGroup{
				key: group.Group, name: group.Name, source: group.Source, gone: group.Gone, personCount: int64(group.PersonCount), outsideCount: group.OutsideCount,
				roleKey: keys[group.RoleKey],
			})
		}
	}
	made.losing = map[string][]*sidecarTeamGroupPerson{}
	for _, role := range read.Roles {
		if role != nil && role.Group != "" {
			made.losing[keys[role.Key]] = sidecarTeamGroupPeopleOf(read.Losing(role, role.Group), keys)
		}
	}
	made.waiting, made.leaving = sidecarTeamGroupPeopleOf(read.Waiting, keys), sidecarTeamGroupPeopleOf(read.Leaving, keys)
	return made
}

func sidecarTeamGroupPeopleOf(people []*sidecar.DirectoryRolePerson, keys map[string]string) []*sidecarTeamGroupPerson {
	made := []*sidecarTeamGroupPerson{}
	for _, person := range people {
		if person != nil {
			made = append(made, &sidecarTeamGroupPerson{
				memberId: sidecarTeamAccessIdOf(&person.MemberId), email: person.Email, group: person.Group, groupName: person.GroupName, roleKey: keys[person.RoleKey],
				since: person.SinceMillis, reason: person.Reason, keysUntil: person.KeysUntilMillis,
			})
		}
	}
	return made
}

// What the person asks, as the core takes it.
func sidecarTeamGroupsChangeOf(asked *sidecarTeamGroupsAsked) (*sidecar.DirectoryRolesChange, error) {
	change := &sidecar.DirectoryRolesChange{Act: asked.act, Group: asked.group}
	if asked.roleKey != "" {
		change.RoleKey = sidecarTeamCoreRoleKey(asked.roleKey)
	}
	for _, person := range asked.people {
		memberId, err := connect.ParseId(person.memberId)
		if err != nil {
			return nil, err
		}
		change.People = append(change.People, &sidecar.DirectoryRolePerson{
			MemberId: sidecar.Id(memberId), Email: person.email, Group: person.group, GroupName: person.groupName, RoleKey: sidecarTeamCoreRoleKey(person.roleKey),
			SinceMillis: person.since, Reason: person.reason,
		})
	}
	return change, nil
}

// See sidecarTeamGroupsSource.
// access reads the policy, whose people a warning names.
func sidecarTeamPlanGroups(ctx context.Context, actor sidecar.DirectoryRolesActor, asked *sidecarTeamGroupsAsked,
	access func(ctx context.Context) (*sidecarTeamAccess, error)) (*sidecarTeamGroupsPlan, error) {
	change, err := sidecarTeamGroupsChangeOf(asked)
	if err != nil {
		return nil, err
	}
	planned, err := sidecar.PlanDirectoryRoles(ctx, actor, change)
	if err != nil {
		return nil, sidecarTeamGroupsError(err)
	}
	plan := &sidecarTeamGroupsPlan{
		group: planned.GroupName, lackCount: int64(planned.LackCount), besideCount: int64(planned.BesideCount), neededCount: int64(planned.Needed), planned: planned,
	}
	if planned.Role != nil {
		plan.manages = planned.Role.Manages
	}
	keys := map[string]string{}
	for _, person := range asked.people {
		keys[sidecarTeamCoreRoleKey(person.roleKey)] = person.roleKey
	}
	plan.people = sidecarTeamGroupPeopleOf(planned.People, keys)
	plan.losses = sidecarTeamInboxLossesOf(planned.Inboxes)
	plan.losing, plan.bySignIn = sidecarTeamGroupPeopleOf(planned.Losing, map[string]string{change.RoleKey: asked.roleKey}), planned.BySignIn
	if planned.Policy != nil && (len(planned.Policy.Warnings) != 0 || planned.Policy.AddressMoves != nil) {
		policy := sidecarTeamRulesPlanOf(planned.Policy, nil)
		plan.warnings, plan.addresses = policy.warnings, policy.addresses
		if plan.access, err = access(ctx); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

// See sidecarTeamGroupsSource.
func sidecarTeamSignGroups(ctx context.Context, actor sidecar.DirectoryRolesActor, plan *sidecarTeamGroupsPlan, losesKeys bool) (*sidecarTeamGroupsSigned, error) {
	planned, ok := plan.planned.(*sidecar.DirectoryRolesPlan)
	if !ok {
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	signed, err := sidecar.SignDirectoryRoles(ctx, actor, planned, losesKeys)
	return &sidecarTeamGroupsSigned{waits: signed.Waits, pending: signed.Pending}, err
}

// What a change that the core doesn't plan or make says.
func sidecarTeamGroupsError(err error) error {
	is := func(target error) bool { return sidecarTeamAccessIs(err, target) }
	switch {
	case err == nil:
		return nil
	case is(sidecar.ErrDirectoryRolesMoved), is(sidecar.ErrSidecarRoleSame), is(sidecar.ErrSidecarApprovalChanged):
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	case is(sidecar.ErrDirectoryRolesDevice):
		return &sidecarTeamError{code: SidecarTeamRulesErrorDevice}
	case is(sidecar.ErrDirectoryRolesTests):
		return &sidecarTeamError{code: SidecarTeamRulesErrorTests}
	case is(sidecar.ErrDirectoryRolesPolicy):
		return &sidecarTeamError{code: SidecarTeamGroupErrorPolicy}
	}
	// an unlock that was not given says why by a signature's words, and the policy's half by the rules'
	signing := sidecarTeamRoleError(err)
	if _, said := signing.(*sidecarTeamError); said {
		return signing
	}
	return sidecarTeamRulesError(err)
}

// The same of what was sent: one that ended without an answer may have been made.
func sidecarTeamGroupsSignError(err error) error {
	if err == nil {
		return nil
	}
	if said, known := sidecarTeamGroupsError(err).(*sidecarTeamError); known {
		return said
	}
	return sidecarTeamSignError(err)
}
