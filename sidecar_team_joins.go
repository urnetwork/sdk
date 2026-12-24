//go:build !ios_extension && !js

// The invited people's own requests to be let in, and the links they use (DESIGN §7.5; DESIGN-UI TM2, TM3). The server
// carries both and proves neither: a link's fragment is this device's and never reaches the server, and a join counts
// only once the device that made its invite checked it, which Approvals then shows.

package sdk

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// The refusals of an invite that this device could not honor.
const (
	// This device may let nobody in: it is not let in itself, or its member is no Owner or Admin.
	sidecarTeamCodeNotInviter = "not_inviter"
	// The invite was made, and this device could not keep what proves it, so it gives no link: the person is invited
	// again.
	sidecarTeamCodeInviteNotKept = "invite_not_kept"
)

// One page of GET /network/member-invite-joins. The server's word alone: no row is shown as it is.
type sidecarTeamJoinsPage struct {
	UnverifiedJoins []*sidecarTeamServerJoin `json:"unverified_joins"`
	More            bool                     `json:"more,omitempty"`
}

type sidecarTeamServerJoin struct {
	SidecarId *Id    `json:"sidecar_id"`
	MemberId  *Id    `json:"member_id"`
	InviteId  *Id    `json:"invite_id"`
	Mac       []byte `json:"mac"`
}

// Whether role may make an invite, and so read the joins, as the server's own rule has it.
func sidecarTeamRoleInvites(role string) bool {
	return role == "owner" || role == "admin"
}

// Reads every join the server lists and has this device check them. A read that fails leaves what waits as it was.
func (self *SidecarTeam) readJoins(ctx context.Context, api *Api) *sidecarTeamRefusal {
	joins := []*sidecar.SidecarMemberJoin{}
	after := ""
	for range self.settings.JoinPageCount {
		page := &sidecarTeamJoinsPage{}
		if refusal := self.get(ctx, func(ctx context.Context) ([]byte, error) {
			return api.teamInviteJoins(ctx, after)
		}, page); refusal != nil {
			return refusal
		}
		last := after
		for _, join := range page.UnverifiedJoins {
			if join == nil || join.SidecarId == nil {
				continue
			}
			last = join.SidecarId.String()
			if join.MemberId != nil && join.InviteId != nil {
				joins = append(joins, &sidecar.SidecarMemberJoin{
					SidecarId: sidecar.Id(join.SidecarId.id), MemberId: sidecar.Id(join.MemberId.id), InviteId: sidecar.Id(join.InviteId.id), Mac: join.Mac,
				})
			}
		}
		if !page.More || last == after {
			break
		}
		after = last
	}
	if err := self.core.takeJoins(ctx, joins); err != nil {
		return self.inviterRefusal(err)
	}
	return nil
}

// Why this device could make no invite, or check none.
func (self *SidecarTeam) inviterRefusal(err error) *sidecarTeamRefusal {
	switch {
	case errors.Is(err, errSidecarTeamNoInvites):
		return &sidecarTeamRefusal{Code: sidecarTeamCodeUnavailable, Message: errSidecarTeamNoInvites.Error()}
	case errors.Is(err, sidecar.ErrSidecarApprovalAuthority), errors.Is(err, sidecar.ErrSidecarActNoAuthority),
		errors.Is(err, sidecar.ErrSidecarNoIdentity), errors.Is(err, sidecar.ErrSidecarStoreAbsent):
		return &sidecarTeamRefusal{Code: sidecarTeamCodeNotInviter, Message: "this device can't let people into the team"}
	}
	var refusal *sidecarControlError
	if errors.As(err, &refusal) && (strings.Contains(refusal.Message, sidecar.ErrSidecarApprovalAuthority.Error()) ||
		strings.Contains(refusal.Message, sidecar.ErrSidecarActNoAuthority.Error())) {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeNotInviter, Message: "this device can't let people into the team"}
	}
	return self.coreRefusal(err)
}

// The link of an invite the server just made, which ends at expireAt: the bearer with the fragment only the invited person's device reads,
// answered once this device kept what proves the person's own request. No error holds any of it.
func (self *SidecarTeam) inviteLink(ctx context.Context, inviter *sidecar.SidecarInviter, bearer string, email string, role string, expireAt time.Time) (string, *sidecarTeamRefusal) {
	notKept := &sidecarTeamRefusal{Code: sidecarTeamCodeInviteNotKept, Message: "this device could not keep the invite: invite the person again"}
	link, err := inviter.Link(bearer)
	if err != nil {
		return "", notKept
	}
	if err := self.core.keepInvite(ctx, link, email, role, expireAt); err != nil {
		return "", notKept
	}
	return link, nil
}
