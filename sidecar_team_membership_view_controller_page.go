//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_membership_view_controller_page.go -- what ur.io's page may know of what a person decides about the Team's
// people in the key origin's own sheet (DESIGN-UI.md's TM2; sidecar_team_sheet_view_controller_page.go). It starts nothing
// and holds no link: it says how the last one went, that an invite's link waits in the sheet, and which invite stopped
// before its link was there, which nobody can use.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamMembershipViewListener interface {
	TeamMembershipChanged()
}

// The last act, and the invites that wait, as they are now.
type SidecarTeamMembershipSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarTeamSheet* value, never SidecarTeamSheetLink; "" for none
	KindId string `json:"kind_id"`
	// SidecarTeamStepSending while the key or the server is asked, SidecarTeamStepDone or SidecarTeamStepFailed
	StateId string `json:"state_id"`
	// whom it is about; no MemberId for an invite
	MemberId string `json:"member_id"`
	Email    string `json:"email"`

	// of a removal, as SidecarTeamRemoval has them
	SignatureId      string `json:"signature_id"`
	EndedDeviceCount int64  `json:"ended_device_count"`
	EndedKeyCount    int64  `json:"ended_key_count"`
	KeyStillAdmits   bool   `json:"key_still_admits"`

	// a SidecarTeamError* value
	ErrorId string `json:"error_id"`
	// for the log, never for the page
	ErrorMessage string `json:"error_message"`
	// of SidecarTeamErrorPresence: a SidecarPresenceKey* value
	PresenceId string `json:"presence_id"`
	// of a removal that did nothing: the person's access can be ended now (SidecarTeamSheetSuspend), and whose removals
	// have to be signed first
	CanSuspend        bool        `json:"can_suspend"`
	UnsignedMemberIds *StringList `json:"unsigned_member_ids"`

	// an invite's link waits in the sheet, for LinkEmail
	LinkReady bool   `json:"link_ready"`
	LinkEmail string `json:"link_email"`
	// an invite that nobody can use, "" for none
	UnfinishedEmail      string `json:"unfinished_email"`
	UnfinishedRoleId     string `json:"unfinished_role_id"`
	UnfinishedExpireDays int64  `json:"unfinished_expire_days"`

	// what an invite can be for, as SidecarTeamAddForm has it: the roles, the days it stands at first and at most, and those
	// to choose from. Whether the Team has a free seat is the Team page's to say (SidecarTeamViewSnapshot.SeatsFull)
	Roles             *StringList `json:"roles"`
	ExpireDays        int64       `json:"expire_days"`
	MaxExpireDays     int64       `json:"max_expire_days"`
	ExpireDaysChoices *Int64List  `json:"expire_days_choices"`
}

type sidecarTeamMembershipState struct {
	last       *sidecarTeamPageAct
	linkAsk    *sidecar.MemberInviteAsk
	unfinished *sidecar.MemberInviteAsk
}

// The controller. Safe for concurrent use.
type SidecarTeamMembershipViewController struct {
	*sidecarView[sidecarTeamMembershipState]
	source *sidecarTeamAccessPageSource

	// the goroutine's own
	sends sidecarViewSends
	reads sidecarViewAsks
}

// Close it with the screen.
func (self *Sidecar) OpenTeamMembershipViewController(api *Api) *SidecarTeamMembershipViewController {
	view := &SidecarTeamMembershipViewController{source: newSidecarTeamViewSource(self, api)}
	view.sidecarView = newSidecarView(self.ctx, defaultSidecarViewSettings(), sidecarTeamMembershipState{}, sidecarViewHooks[sidecarTeamMembershipState]{
		member: newSidecarViewPersonMember(self, api),
		left:   func(state *sidecarTeamMembershipState) { *state = sidecarTeamMembershipState{} },
		start: func() {
			view.keep(sidecarTeamActsOfPage.listen(func() { view.do(view.look) }))
			view.look()
		},
	})
	return view
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamMembershipViewController) AddListener(listener SidecarTeamMembershipViewListener) Sub {
	return self.listen(listener.TeamMembershipChanged)
}

func (self *SidecarTeamMembershipViewController) look() {
	sidecarViewAsk(self.sidecarView, &self.reads, func(ctx context.Context) (*sidecarTeamMembershipState, error) {
		core, err := self.source.core()
		if err != nil {
			return nil, err
		}
		now := &sidecarTeamMembershipState{last: sidecarTeamActsOfPage.said(core)}
		if now.unfinished, err = core.MemberInviteUnfinished(); err != nil {
			return nil, err
		}
		link, ask := sidecarTeamActsOfPage.heldLink(core)
		switch {
		case link != "" && ask != nil && now.unfinished != nil && *now.unfinished == *ask:
			// made here by this person, whose record the core still has
			now.linkAsk, now.unfinished = ask, nil
		case now.last != nil && now.last.kind == SidecarTeamSheetInvite && now.last.step == SidecarTeamStepSending:
			// it is being made
			now.unfinished = nil
		}
		return now, nil
	}, func(now *sidecarTeamMembershipState, err error) {
		// what could not be read changes nothing that was said
		if err == nil {
			self.change(func(state *sidecarTeamMembershipState) { *state = *now })
		}
	})
}

// The person has seen how the last act went. One under way stays.
func (self *SidecarTeamMembershipViewController) Dismiss() {
	self.do(func() {
		if core, err := self.source.core(); err == nil {
			if last := sidecarTeamActsOfPage.said(core); last != nil && last.step != SidecarTeamStepSending {
				sidecarTeamActsOfPage.say(core, nil)
			}
		}
	})
}

// Lets an invite be whose link the person never got.
func (self *SidecarTeamMembershipViewController) EndUnfinished() {
	self.do(func() {
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
			core, err := self.source.core()
			if err == nil {
				err = core.EndMemberInviteUnfinished()
			}
			return struct{}{}, err
		}, func(_ struct{}, err error) { self.look() })
	})
}

// The snapshot now.
func (self *SidecarTeamMembershipViewController) GetSnapshot() *SidecarTeamMembershipSnapshot {
	state, version, _ := self.since(0)
	settings := defaultSidecarTeamAddSettings()
	snapshot := &SidecarTeamMembershipSnapshot{
		Version: version, SignatureId: SidecarTeamSignatureNone, UnsignedMemberIds: NewStringList(),
		Roles: NewStringList(), ExpireDays: settings.InviteDayCount, MaxExpireDays: settings.InviteMaxDayCount, ExpireDaysChoices: NewInt64List(),
	}
	snapshot.Roles.addAll(sidecarTeamInviteRoles...)
	snapshot.ExpireDaysChoices.addAll(sidecarTeamInviteDayChoices(settings.InviteDayCount, settings.InviteMaxDayCount)...)
	if last := state.last; last != nil {
		snapshot.KindId, snapshot.StateId, snapshot.MemberId, snapshot.Email = last.kind, last.step, last.memberId, last.email
		if outcome := last.outcome; outcome != nil {
			snapshot.SignatureId, snapshot.KeyStillAdmits = outcome.signature, outcome.keyStillAdmits
			snapshot.EndedDeviceCount, snapshot.EndedKeyCount = outcome.endedDeviceCount, outcome.endedKeyCount
		}
		snapshot.ErrorId, snapshot.ErrorMessage = last.err.snapshot()
		snapshot.PresenceId = last.err.presence()
		snapshot.CanSuspend = last.offersSuspension()
		if last.err != nil {
			snapshot.UnsignedMemberIds.addAll(last.err.unsignedMemberIds...)
		}
	}
	if ask := state.linkAsk; ask != nil {
		snapshot.LinkReady, snapshot.LinkEmail = true, ask.Email
	}
	if ask := state.unfinished; ask != nil {
		snapshot.UnfinishedEmail, snapshot.UnfinishedRoleId, snapshot.UnfinishedExpireDays = ask.Email, sidecarMailRoleWord(ask.Role), int64(ask.ExpireDays)
	}
	return snapshot
}
