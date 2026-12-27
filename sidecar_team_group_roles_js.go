//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_team_group_roles_js.go -- the provider's groups on ur.io beside the page's own
// sign-in, which holds no policy and signs nothing: the Worker's core reads and changes
// them (sidecar_team_group_roles_page.go), and the page opens the controller there.

import "context"

func (self *sidecarTeamCoreSource) directoryGroups(ctx context.Context) (*sidecarTeamGroupsRead, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) planGroups(ctx context.Context, asked *sidecarTeamGroupsAsked) (*sidecarTeamGroupsPlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) signGroups(ctx context.Context, plan *sidecarTeamGroupsPlan, losesKeys bool) (*sidecarTeamGroupsSigned, error) {
	return nil, errSidecarTeamNotBuilt()
}
