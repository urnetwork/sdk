//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_group_roles_page.go -- the provider's groups and the roles that follow
// them in ur.io's page Worker, by its own core, which is a device of the Team
// (sidecar_team_group_roles_answers.go). The browser's own key confirms each step, as for
// every other change there (sidecar_team_access_write_page.go).

import (
	"context"

	"github.com/urnetwork/sidecar"
)

func (self *sidecarTeamAccessPageSource) directoryActor(ctx context.Context) (sidecar.DirectoryRolesActor, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	return core.DirectoryRolesActorOf(func() sidecar.SidecarPresenceCheck { return self.presence(ctx) }), nil
}

// See sidecarTeamGroupsSource.
func (self *sidecarTeamAccessPageSource) directoryGroups(ctx context.Context) (*sidecarTeamGroupsRead, error) {
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPagePlanTimeout)
	defer cancel()
	actor, err := self.directoryActor(ctx)
	if err != nil {
		return nil, err
	}
	read, err := actor.DirectoryRoles(ctx)
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	return sidecarTeamGroupsReadOf(read), nil
}

// See sidecarTeamGroupsSource.
func (self *sidecarTeamAccessPageSource) planGroups(ctx context.Context, asked *sidecarTeamGroupsAsked) (*sidecarTeamGroupsPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPagePlanTimeout)
	defer cancel()
	actor, err := self.directoryActor(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarTeamPlanGroups(ctx, actor, asked, self.access)
}

// See sidecarTeamGroupsSource.
func (self *sidecarTeamAccessPageSource) signGroups(ctx context.Context, plan *sidecarTeamGroupsPlan, losesKeys bool) (*sidecarTeamGroupsSigned, error) {
	actor, err := self.directoryActor(ctx)
	if err != nil {
		return nil, err
	}
	signed, err := sidecarTeamSignGroups(ctx, &sidecarTeamTimedActor{DirectoryRolesActor: actor, timeout: sidecarTeamPageSignTimeout}, plan, losesKeys)
	return signed, sidecarTeamPageError(err, sidecarTeamGroupsSignError)
}
