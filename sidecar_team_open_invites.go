//go:build !ios_extension && !sidecar_http && (!js || !sidecar_page)

package sdk

// sidecar_team_open_invites.go -- the invites of a Team that nobody accepted yet
// (DESIGN.md §7.5; owner decision 1452), as the server lists them to whoever may
// invite somebody as their role, and taking one back. Both go with the person's
// own sign-in. An invite's link is never read again.

import (
	"context"
	"encoding/json"
	"net/url"
	"time"
)

// The most pages of open invites that are read, each of up to 100.
const sidecarTeamOpenInvitePageCount = 10

// Why an invite could not be taken back, beside the refusals every Team call has
// (SidecarTeamInviteTakeBack.ErrorId).
const (
	// its person joined first: they are removed as any member is
	SidecarTeamErrorInviteAccepted = "accepted"
	// it ended, or somebody took it back
	SidecarTeamErrorInviteNotOpen = "not_open"
)

// Why a waiting device was not refused, beside the refusals every Team call has.
const (
	// it was let in, or taken out, already
	SidecarTeamErrorWaitingSettled = "settled"
	// it waits no longer
	SidecarTeamErrorWaitingGone = "gone"
	// an Owner, Admin or IT admin refuses it
	SidecarTeamErrorWaitingForbidden = "forbidden"
)

// An invite that nobody accepted yet. Comparable.
type sidecarTeamOpenInvite struct {
	inviteId string
	email    string
	// a SidecarTeamRole* value, "" for one this build does not know
	role            string
	inviterMemberId string
	expireMillis    int64
}

// Every open invite the person may take back, and whether there are more than are
// read.
type sidecarTeamOpenInvites struct {
	invites []sidecarTeamOpenInvite
	more    bool
}

// GET /network/member-invites?after=<invite_id>: a page of the team's open invites.
func (self *Api) teamOpenInvites(ctx context.Context, after string, session *apiTeamMemberSession) ([]byte, error) {
	query := url.Values{}
	if after != "" {
		query.Set("after", after)
	}
	return session.send(ctx, teamRequestUrl(self.apiUrl+"/network/member-invites", query), nil)
}

// POST /network/member-invite-revoke {invite_id}.
func (self *Api) teamInviteRevoke(ctx context.Context, requestBody []byte, session *apiTeamMemberSession) ([]byte, error) {
	return session.send(ctx, self.apiUrl+"/network/member-invite-revoke", requestBody)
}

// See sidecarTeamInvitesSource.
func (self *sidecarTeamCoreSource) openInvites(ctx context.Context) (*sidecarTeamOpenInvites, error) {
	if err := self.bound(); err != nil {
		return nil, err
	}
	session := self.api.captureTeamMemberSession()
	open := &sidecarTeamOpenInvites{}
	after := ""
	for range sidecarTeamOpenInvitePageCount {
		page := &struct {
			Invites []*struct {
				InviteId        *Id       `json:"invite_id"`
				Email           string    `json:"email"`
				Role            string    `json:"role"`
				InviterMemberId *Id       `json:"inviter_member_id"`
				ExpireTime      time.Time `json:"expire_time"`
			} `json:"invites"`
			More bool `json:"more"`
		}{}
		if refusal := self.team.get(ctx, func(ctx context.Context) ([]byte, error) {
			return self.api.teamOpenInvites(ctx, after, session)
		}, page); refusal != nil {
			return nil, sidecarTeamAnswerError(refusal)
		}
		for _, invite := range page.Invites {
			// each page starts after the last id, so one that does not rise is not the next
			if invite == nil || invite.InviteId == nil || invite.InviteId.String() <= after {
				return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
			}
			after = invite.InviteId.String()
			row := sidecarTeamOpenInvite{inviteId: after, email: invite.Email, expireMillis: sidecarTeamMillis(&invite.ExpireTime)}
			if sidecarTeamRoleKnown(invite.Role) {
				row.role = invite.Role
			}
			if invite.InviterMemberId != nil {
				row.inviterMemberId = invite.InviterMemberId.String()
			}
			open.invites = append(open.invites, row)
		}
		if open.more = page.More; !page.More || len(page.Invites) == 0 {
			break
		}
	}
	return open, nil
}

// See sidecarTeamInvitesSource.
func (self *sidecarTeamCoreSource) takeInviteBack(ctx context.Context, inviteId string) error {
	if err := self.bound(); err != nil {
		return err
	}
	id, err := ParseId(inviteId)
	if err != nil {
		return &sidecarTeamError{code: SidecarTeamErrorInviteNotOpen}
	}
	body, err := json.Marshal(&struct {
		InviteId *Id `json:"invite_id"`
	}{InviteId: id})
	if err != nil {
		return err
	}
	result := &struct {
		Error *sidecarTeamRouteError `json:"error"`
	}{}
	if refusal := self.team.get(ctx, func(ctx context.Context) ([]byte, error) {
		return self.api.teamInviteRevoke(ctx, body, self.api.captureTeamMemberSession())
	}, result); refusal != nil {
		return sidecarTeamWriteError(sidecarTeamAnswerError(refusal))
	}
	if result.Error != nil {
		return sidecarTeamAnswerError(self.team.routeRefusal(result.Error))
	}
	// what this device kept to check the link opens nothing without the server's word, so one that isn't erased now goes
	// with the invite's end
	self.forgetInvite(ctx, id)
	return nil
}

// The address of the member who made an invite, "" where the Team's list, as it was read, does not name them.
func (self *sidecarTeamCoreSource) inviterEmail(memberId string) string {
	id, err := ParseId(memberId)
	if err != nil {
		return ""
	}
	names, _ := self.names()
	return names[id.id]
}
