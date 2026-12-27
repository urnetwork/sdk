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
	// Every paid seat is taken: the person has access once one is free, or a person of these roles added one.
	WaitingForSeat bool     `json:"waiting_for_seat,omitempty"`
	ApproverRoles  []string `json:"approver_roles,omitempty"`
	// The invite waits in the app's secret store for the person's device in the team, which asks by it; beside a refusal
	// that names the team, a member's next device's. False where this Sidecar is the team's own, or where the store did
	// not take it or the app gave none: the person then opens the link in this app again.
	InviteKept bool `json:"invite_kept"`
}

// Joins the team an invite names, with the person's own sign-in (sidecar_team_actions.go's comment). The invite's
// client-only fragment goes to the app's secret store alone (sidecar_team_join.go).
func (self *SidecarTeam) AcceptInvite(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			Invite string `json:"invite"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamAcceptAnswer{}
		link := strings.TrimSpace(request.Invite)
		invite, err := sidecar.ParseMemberInvite(link, nil)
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
			ApproverRoles  []string               `json:"approver_roles,omitempty"`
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
			// one who is in the team already has their next device ask by the invite shown last, whose team api names
			answer.NetworkId, answer.InviteKept = result.NetworkId, self.keepJoin(result.NetworkId, link)
			return self.answer(answer, self.routeRefusal(result.Error))
		}
		answer.NetworkId, answer.MemberId = result.NetworkId, result.MemberId
		answer.InvitedRole, answer.WaitingForSeat, answer.ApproverRoles = result.InvitedRole, result.WaitingForSeat, result.ApproverRoles
		answer.InviteKept = self.keepJoin(result.NetworkId, link)
		return self.answer(answer, nil)
	})
}
