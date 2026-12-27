//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_team_join_invitation.go -- what an invitation is for, before the person joins with it (DESIGN-UI.md's TM2; server
// POST /network/member-invite-read): the Team's name, the role, who invites and until when. The invitation alone opens that, with no
// sign-in, so nothing of the person's is used before they press Join. SetInvite reads it, Join waits for it, and nothing here keeps the
// invitation: Retry is SetInvite with the same text.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"
)

// How the reading of an invitation stands (SidecarTeamInvitation.StateId).
const (
	SidecarTeamInvitationReading = "reading"
	// the Team is shown, and Join is offered
	SidecarTeamInvitationReady = "ready"
	// it is no invitation that anybody can join with, as ErrorId says
	SidecarTeamInvitationRefused = "refused"
	// it was not read: SetInvite with the same text tries again
	SidecarTeamInvitationFailed = "failed"
)

// Why an invitation is refused, also by a join (SidecarTeamInvitation.ErrorId, SidecarTeamJoinSnapshot.ErrorId). Each app says it in its
// own words.
const (
	// it was taken back, was used, or never was one
	SidecarTeamErrorInviteInvalid = "invite_invalid"
	SidecarTeamErrorInviteExpired = "invite_expired"
	// it was made for another address than those the person signs in with
	SidecarTeamErrorInviteOtherEmail = "invite_other_email"
	// whoever made it has to sign in to the Team again first
	SidecarTeamErrorInviteInviterSignIn = "invite_inviter_sign_in"
	// the person is in the Team
	SidecarTeamErrorInviteAlreadyMember = "invite_already_member"
	// it let in as many devices as it may
	SidecarTeamErrorInviteKeysUsed = "invite_keys_used"
)

// What an invitation is for. Immutable. The names are other people's words.
type SidecarTeamInvitation struct {
	// a SidecarTeamInvitation* value
	StateId string `json:"state_id"`
	// from here on with ready alone
	TeamName string `json:"team_name"`
	// a SidecarTeamRole* value, "" for one this app does not know
	RoleId string `json:"role_id"`
	// the address of whoever made it, "" for none known
	InviterEmail  string `json:"inviter_email"`
	ExpiresMillis int64  `json:"expires_millis"`
	// when TeamName went to this network from another, 0 where it did not lately: whoever knows the name may expect the other
	NameChangedMillis int64 `json:"name_changed_millis"`
	// its person joined with it before. The same person may press Join again
	Accepted bool `json:"accepted"`

	// a SidecarTeamErrorInvite* value with refused, any SidecarTeamError* value with failed
	ErrorId string `json:"error_id"`
	// how long to wait, for SidecarTeamErrorLimited
	RetryAfterSeconds int64 `json:"retry_after_seconds"`
}

// The invitation in the state. Immutable.
type sidecarTeamInvitation struct {
	stateId       string
	teamName      string
	role          string
	inviterEmail  string
	expiresMillis int64
	// 0 for not lately
	nameChangedMillis int64
	accepted          bool
	err               *sidecarTeamError
}

func (self *sidecarTeamInvitation) snapshot() *SidecarTeamInvitation {
	if self == nil {
		return nil
	}
	snapshot := &SidecarTeamInvitation{
		StateId: self.stateId, TeamName: self.teamName, RoleId: self.role, InviterEmail: self.inviterEmail,
		ExpiresMillis: self.expiresMillis, NameChangedMillis: self.nameChangedMillis, Accepted: self.accepted,
	}
	if self.err != nil {
		snapshot.ErrorId = self.err.code
		snapshot.RetryAfterSeconds = (self.err.retryAfterMillis + 999) / 1000
	}
	return snapshot
}

// Whether Join is offered with it.
func (self *sidecarTeamInvitation) ready() bool {
	return self != nil && self.stateId == SidecarTeamInvitationReady
}

// Whether code says that the invitation itself is at fault, so that trying again changes nothing.
func sidecarTeamInviteRefused(code string) bool {
	switch code {
	case SidecarTeamErrorInviteInvalid, SidecarTeamErrorInviteExpired, SidecarTeamErrorInviteOtherEmail,
		SidecarTeamErrorInviteInviterSignIn, SidecarTeamErrorInviteAlreadyMember, SidecarTeamErrorInviteKeysUsed:
		return true
	}
	return false
}

// Reads the invitation that SetInvite was given, "" for none. The same one is not read twice while it is being read or once it was. What
// is kept of it is a digest, to tell it from another.
func (self *SidecarTeamJoinViewController) readInvitation(bearer string) {
	if bearer == "" {
		self.invitations.drop()
		self.invitationSha256 = [sha256.Size]byte{}
		self.setInvitation(nil)
		return
	}
	digest := sha256.Sum256([]byte(bearer))
	if invitation := self.current().invitation; digest == self.invitationSha256 && invitation != nil && invitation.stateId != SidecarTeamInvitationFailed {
		return
	}
	self.invitationSha256 = digest
	secret := newSidecarTeamSecret([]byte(bearer))
	self.setInvitation(&sidecarTeamInvitation{stateId: SidecarTeamInvitationReading})
	sidecarViewAsk(self.sidecarView, &self.invitations, func(ctx context.Context) (*sidecarTeamInvitation, error) {
		defer secret.clear()
		return self.source.invitation(ctx, secret.text())
	}, func(invitation *sidecarTeamInvitation, err error) {
		if err != nil || invitation == nil {
			failure := sidecarTeamErrorOf(err)
			if failure == nil {
				failure = &sidecarTeamError{code: SidecarTeamErrorFailed}
			}
			invitation = &sidecarTeamInvitation{stateId: SidecarTeamInvitationFailed, err: failure}
			if sidecarTeamInviteRefused(failure.code) {
				invitation.stateId = SidecarTeamInvitationRefused
			}
		}
		self.setInvitation(invitation)
	})
}

func (self *SidecarTeamJoinViewController) setInvitation(invitation *sidecarTeamInvitation) {
	self.change(func(state *sidecarTeamJoinState) { state.invitation = invitation })
}

// See sidecarTeamJoinSource. No sign-in goes with it, neither the person's nor their device's.
func (self *sidecarTeamJoinApiSource) invitation(ctx context.Context, inviteBearer string) (*sidecarTeamInvitation, error) {
	result := &struct {
		NetworkName  string     `json:"network_name"`
		InvitedRole  string     `json:"invited_role"`
		InviterEmail string     `json:"inviter_email"`
		ExpireTime   *time.Time `json:"expire_time"`
		// absent for not lately
		NameChangedMs int64                   `json:"name_changed_ms"`
		Accepted      bool                    `json:"accepted"`
		Error         *sidecarTeamJoinRefusal `json:"error"`
	}{}
	body, err := json.Marshal(&struct {
		InviteBearer string `json:"invite_bearer"`
	}{InviteBearer: inviteBearer})
	if err != nil {
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	answer, err := self.api.teamInviteRead(ctx, body)
	if err != nil {
		return nil, sidecarTeamJoinError(err, SidecarTeamErrorFailed)
	}
	switch {
	case json.Unmarshal(answer, result) != nil:
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	case result.Error != nil:
		return nil, result.Error.err()
	case result.NetworkName == "" || result.ExpireTime == nil:
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	invitation := &sidecarTeamInvitation{
		stateId: SidecarTeamInvitationReady, teamName: sidecarViewLine(result.NetworkName), inviterEmail: sidecarViewLine(result.InviterEmail),
		expiresMillis: result.ExpireTime.UnixMilli(), nameChangedMillis: max(result.NameChangedMs, 0), accepted: result.Accepted,
	}
	if sidecarTeamRoleKnown(result.InvitedRole) {
		invitation.role = result.InvitedRole
	}
	return invitation, nil
}

// POST /network/member-invite-read {invite_bearer}: which team an invite is for. The bearer is the whole credential, so the call carries
// no sign-in at all.
func (self *Api) teamInviteRead(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.transportHttpPostRaw()(ctx, self.apiUrl+"/network/member-invite-read", requestBody, "")
}
