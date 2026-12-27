//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_group_roles_source.go -- where a device reads the provider's groups and
// changes the roles that follow them: its own core under the app's presence key, or
// `ur daemon` by its methods (sidecar's daemon_team_directory.go, and those of the
// policy, a role's rights and a person's role that sidecar_team_access_source.go and
// sidecar_team_role_source.go call).

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The member device's side, apart from sidecarTeamCore as sidecarTeamAccessCore is.
type sidecarTeamDirectoryCore interface {
	directoryActor() sidecar.DirectoryRolesActor
}

func (self *sidecarTeamLocalCore) directoryActor() sidecar.DirectoryRolesActor {
	return self.local.DirectoryRolesActorOf(func() sidecar.SidecarPresenceCheck {
		return sidecarActCheckOf(self.presenceSigner, SidecarPresenceActSignChange, SidecarTeamChangeRoleFollow)
	})
}

// The daemon's methods; TestSidecarTeamRemoteDirectoryMethodsMatchUr holds them and
// their params to its source.
const (
	sidecarControlMethodTeamDirectory             = "team.directory"
	sidecarControlMethodTeamDirectoryFollowPlan   = "team.directory.follow.plan"
	sidecarControlMethodTeamDirectoryFollowBegin  = "team.directory.follow.begin"
	sidecarControlMethodTeamDirectoryFollowFinish = "team.directory.follow.finish"
)

// The params of a role's following a group; the change's have a digest.
type sidecarControlTeamFollowParams struct {
	Network string `json:"network,omitempty"`
	RoleKey string `json:"role_key"`
	Group   string `json:"group"`
	Digest  string `json:"digest,omitempty"`
}

// A daemon as the maker of a change's steps.
type sidecarTeamRemoteDirectoryActor struct {
	core *sidecarTeamRemoteCore
}

func (self *sidecarTeamRemoteCore) directoryActor() sidecar.DirectoryRolesActor {
	return &sidecarTeamRemoteDirectoryActor{core: self}
}

func (self *sidecarTeamRemoteDirectoryActor) DirectoryRoles(ctx context.Context) (*sidecar.DirectoryRoles, error) {
	read := &sidecar.DirectoryRoles{}
	if err := self.core.remote.call(ctx, sidecarControlMethodTeamDirectory, &sidecarControlMembersParams{Network: self.core.network()}, false, read); err != nil {
		return nil, err
	}
	return read, nil
}

func (self *sidecarTeamRemoteDirectoryActor) PlanDirectoryPolicy(ctx context.Context, editing *sidecar.AclPolicyEditing) (*sidecar.AclPolicyEditPlan, error) {
	return self.core.planRules(ctx, editing)
}

func (self *sidecarTeamRemoteDirectoryActor) SaveDirectoryPolicy(ctx context.Context, editing *sidecar.AclPolicyEditing, digest string) error {
	return self.core.saveRules(ctx, editing, digest)
}

func (self *sidecarTeamRemoteDirectoryActor) params(step *sidecar.DirectoryRolesStep, digest string) *sidecarControlTeamFollowParams {
	return &sidecarControlTeamFollowParams{Network: self.core.network(), RoleKey: step.RoleKey, Group: step.Group, Digest: digest}
}

func (self *sidecarTeamRemoteDirectoryActor) PlanDirectoryFollow(ctx context.Context, step *sidecar.DirectoryRolesStep) (*sidecar.SidecarFollowPlan, error) {
	plan := &sidecar.SidecarFollowPlan{}
	if err := self.core.remote.call(ctx, sidecarControlMethodTeamDirectoryFollowPlan, self.params(step, ""), false, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

func (self *sidecarTeamRemoteDirectoryActor) SignDirectoryFollow(ctx context.Context, step *sidecar.DirectoryRolesStep, digest string) (*sidecar.DirectoryRolesStepSigned, error) {
	params := self.params(step, digest)
	return sidecarTeamReplySigned(self.core.presenceAct(ctx, params.Network, sidecarControlMethodTeamDirectoryFollowBegin, params, sidecarControlMethodTeamDirectoryFollowFinish))
}

func sidecarTeamStepRights(step *sidecar.DirectoryRolesStep) *sidecarTeamCoreRights {
	return &sidecarTeamCoreRights{roleId: *step.RoleId, rights: step.Rights, memberIds: step.MemberIds, addresses: step.Addresses}
}

func (self *sidecarTeamRemoteDirectoryActor) PlanDirectoryRights(ctx context.Context, step *sidecar.DirectoryRolesStep) (*sidecar.SidecarRightsPlan, error) {
	return self.core.planRoleRights(ctx, sidecarTeamStepRights(step))
}

func (self *sidecarTeamRemoteDirectoryActor) SignDirectoryRights(ctx context.Context, step *sidecar.DirectoryRolesStep, digest string) (*sidecar.DirectoryRolesStepSigned, error) {
	return sidecarTeamReplySigned(self.core.signRoleRights(ctx, sidecarTeamStepRights(step), digest))
}

func (self *sidecarTeamRemoteDirectoryActor) PlanDirectoryRole(ctx context.Context, step *sidecar.DirectoryRolesStep) (*sidecar.SidecarRolePlan, error) {
	return self.core.planRole(ctx, step.MemberIds[0], step.Role, step.Addresses[step.MemberIds[0]])
}

func (self *sidecarTeamRemoteDirectoryActor) SignDirectoryRole(ctx context.Context, step *sidecar.DirectoryRolesStep, digest string, losesKeys bool) (*sidecar.DirectoryRolesStepSigned, error) {
	return sidecarTeamReplySigned(self.core.signRole(ctx, step.MemberIds[0], step.Role, step.Addresses[step.MemberIds[0]], digest, losesKeys))
}

// What the signature did. A refusal is presenceAct's error.
func sidecarTeamReplySigned(reply *sidecarControlTeamRoleReply, err error) (*sidecar.DirectoryRolesStepSigned, error) {
	if err != nil {
		return nil, err
	}
	return &sidecar.DirectoryRolesStepSigned{Waits: reply.ProposalId != "", Pending: reply.Pending}, nil
}

// The maker of the steps, for the sign-in that this view is of.
func (self *sidecarTeamCoreSource) directoryActor() (sidecar.DirectoryRolesActor, error) {
	access, err := self.accessCore()
	if err != nil {
		return nil, err
	}
	core, ok := access.(sidecarTeamDirectoryCore)
	if !ok {
		return nil, &sidecarTeamError{code: SidecarViewNotBuilt}
	}
	return core.directoryActor(), nil
}

// See sidecarTeamGroupsSource.
func (self *sidecarTeamCoreSource) directoryGroups(ctx context.Context) (*sidecarTeamGroupsRead, error) {
	actor, err := self.directoryActor()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	read, err := actor.DirectoryRoles(ctx)
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	return sidecarTeamGroupsReadOf(read), nil
}

// See sidecarTeamGroupsSource.
func (self *sidecarTeamCoreSource) planGroups(ctx context.Context, asked *sidecarTeamGroupsAsked) (*sidecarTeamGroupsPlan, error) {
	actor, err := self.directoryActor()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	return sidecarTeamPlanGroups(ctx, actor, asked, self.access)
}

// See sidecarTeamGroupsSource. Each step may ask for the person's unlock, so the time is
// each step's.
func (self *sidecarTeamCoreSource) signGroups(ctx context.Context, plan *sidecarTeamGroupsPlan, losesKeys bool) (*sidecarTeamGroupsSigned, error) {
	actor, err := self.directoryActor()
	if err != nil {
		return nil, err
	}
	signed, err := sidecarTeamSignGroups(ctx, &sidecarTeamTimedActor{DirectoryRolesActor: actor, timeout: sidecarTeamSignTimeout}, plan, losesKeys)
	return signed, sidecarTeamGroupsSignError(err)
}
