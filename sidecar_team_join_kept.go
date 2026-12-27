//go:build !ios_extension && !js

package sdk

// sidecar_team_join_kept.go -- joining a Team in an app that hosts its Sidecar
// (DESIGN-UI.md's TM2): the invitation that the person joined with is kept in the
// app's secret store until the Team's own Sidecar here asks to be let in by it
// (sidecar_team_join.go), which it does by itself, the app stopped in between or
// not. The part of an invitation that proves who asks is in no server's hands, so
// without this the person gives the same invitation again.

import (
	"context"

	"github.com/urnetwork/connect"
)

// Joining a Team as the person signed in to api, with what they joined by kept for
// this device. It works before any Sidecar runs here and while none does. Close it
// with the page.
func (self *SidecarAppHost) OpenTeamJoinViewController(api *Api) *SidecarTeamJoinViewController {
	source := &sidecarTeamJoinKeptSource{sidecarTeamJoinApiSource: sidecarTeamJoinApiSource{api: api}, joins: self.platform.teamJoins()}
	return newSidecarTeamJoinViewController(api.ctx, source, newSidecarAccountRowsMember(api))
}

// The Api's calls, and this app's store. Safe for concurrent use.
type sidecarTeamJoinKeptSource struct {
	sidecarTeamJoinApiSource
	joins *sidecarTeamJoins
}

// See sidecarTeamJoinKeeper.
func (self *sidecarTeamJoinKeptSource) keep(ctx context.Context, networkId string, invite string) bool {
	id, err := connect.ParseId(networkId)
	if err != nil || self.joins == nil {
		return false
	}
	_, userId, _ := networkCredentialIdentity(self.api.GetByJwt())
	return self.joins.keep(id, userId, invite) == nil
}
