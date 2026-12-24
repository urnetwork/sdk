//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_team_joins_js.go -- invites on a page that is no device of the network (sidecar_team_joins.go). A person's
// first device is let in only by the device that made their invite and keeps its secret (DESIGN §7.5), so an invite
// made here would let nobody in: none is made, and the requests the server lists are checked by no one here.

import (
	"context"
	"time"
)

// The member device's side of invites, part of sidecarTeamCore: a browser's has nothing but its refusal.
type sidecarTeamInviteCore interface {
	inviter(ctx context.Context) (*sidecarTeamInviter, error)
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamNoCore) inviter(ctx context.Context) (*sidecarTeamInviter, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecar_team_joins.go: nothing is read that nothing here could check.
func (self *SidecarTeam) readJoins(ctx context.Context, api *Api) *sidecarTeamRefusal {
	return nil
}

// Why no invite is made here.
func (self *SidecarTeam) inviterRefusal(err error) *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: sidecarTeamCodeNotInviter, Message: "a browser can't let people into the team"}
}

// No invite was made, so none has a link.
func (self *SidecarTeam) inviteLink(ctx context.Context, inviter *sidecarTeamInviter, bearer string, email string, role string, expireAt time.Time) (string, *sidecarTeamRefusal) {
	return "", self.inviterRefusal(errSidecarTeamNoCore)
}
