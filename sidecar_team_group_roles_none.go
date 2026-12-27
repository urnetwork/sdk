//go:build !ios_extension && (sidecar_http || (js && sidecar_page))

package sdk

// sidecar_team_group_roles_none.go -- see sidecar_team_view_none.go.

import "context"

func (self *sidecarTeamNoSource) directoryGroups(ctx context.Context) (*sidecarTeamGroupsRead, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) planGroups(ctx context.Context, asked *sidecarTeamGroupsAsked) (*sidecarTeamGroupsPlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) signGroups(ctx context.Context, plan *sidecarTeamGroupsPlan, losesKeys bool) (*sidecarTeamGroupsSigned, error) {
	return nil, errSidecarTeamNotBuilt()
}
