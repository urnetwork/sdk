//go:build !ios_extension && !js

package sdk

// sidecar_team_accept.go -- AcceptInvite, with the core's own reading of an invitation. In a browser the page of joining
// a Team reads it (sidecar_team_join_view_controller.go).

import (
	"context"
	"strings"

	"github.com/urnetwork/sidecar"
)

// AcceptInvite's answer.
type sidecarTeamAcceptAnswer struct {
	sidecarTeamRefusal
	NetworkId *Id `json:"network_id,omitempty"`
	MemberId  *Id `json:"member_id,omitempty"`
	// The role the invite names, which the device that admits the person's first device signs; the membership holds
	// member until the config gives it.
	InvitedRole string `json:"invited_role,omitempty"`
	// Every paid seat is taken: the person has access once one is free or added.
	WaitingForSeat bool `json:"waiting_for_seat,omitempty"`
}

// Joins the team an invite names, with the person's own sign-in (sidecar_team_actions.go's comment). The invite's
// client-only fragment never leaves this call.
func (self *SidecarTeam) AcceptInvite(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			Invite string `json:"invite"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamAcceptAnswer{}
		invite, err := sidecar.ParseMemberInvite(strings.TrimSpace(request.Invite), nil)
		request.Invite = ""
		if err != nil {
			return self.answer(answer, sidecarTeamRequestRefusal("the invite is malformed"))
		}
		defer invite.Erase()
		body, err := sidecarTeamBody(&struct {
			InviteBearer string `json:"invite_bearer"`
		}{InviteBearer: invite.Bearer()})
		if err != nil {
			return "", err
		}
		// the fragment's prefix never rides in a request (§7.5)
		if err := sidecar.CheckMemberInviteBody(body); err != nil {
			return self.answer(answer, sidecarTeamRequestRefusal("the invite is malformed"))
		}
		result := &struct {
			NetworkId      *Id                    `json:"network_id,omitempty"`
			MemberId       *Id                    `json:"member_id,omitempty"`
			InvitedRole    string                 `json:"invited_role,omitempty"`
			WaitingForSeat bool                   `json:"waiting_for_seat,omitempty"`
			Error          *sidecarTeamRouteError `json:"error,omitempty"`
		}{}
		ctx, cancel := self.callCtx()
		defer cancel()
		if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return api.teamInviteAccept(ctx, body)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		if result.Error != nil {
			return self.answer(answer, self.routeRefusal(result.Error))
		}
		answer.NetworkId, answer.MemberId = result.NetworkId, result.MemberId
		answer.InvitedRole, answer.WaitingForSeat = result.InvitedRole, result.WaitingForSeat
		return self.answer(answer, nil)
	})
}
