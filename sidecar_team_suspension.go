//go:build !ios_extension

package sdk

// sidecar_team_suspension.go -- ending a person's access to the Team at once
// while they stay a member, and giving it back (owner decision 1446; DESIGN.md
// §7.10). A removal of an Owner or Admin waits where too few would be left to
// sign a change of the Team's admins. Nobody keeps access by that: the outcome
// of such a removal (SidecarTeamRemoval.CanSuspend) offers to end the access
// now. The person's page offers it at any time (SidecarTeamPerson.CanSuspend),
// and gives it back (SidecarTeamPerson.CanRestore).

import "context"

// How the Team's admins stand (AdminsStandingId of the Team page's and the
// People page's snapshot), "" where the Team can lose one of them.
const (
	// an Owner or Admin is gone whose removal is not signed, and if one more goes
	// before it is, the Team can't change its admins any more: sign it now
	SidecarTeamAdminsOneLeft = "one_left"
	// too few are left to sign. The Team, its data and its members go on; its
	// admins, their number of signatures and the removals that wait can't be
	// changed any more. The way out is a new Team
	SidecarTeamAdminsShort = "short"
)

// The end of a person's access, or its return, while it is sent and after.
type SidecarTeamSuspension struct {
	MemberId string `json:"member_id"`
	// the access ends, else it comes back
	Suspends bool `json:"suspends"`
	// sending, done or failed of the SidecarTeamStep* values
	StateId      string `json:"state_id"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

// The People controller's source of it.
type sidecarTeamSuspensionSource interface {
	setSuspended(ctx context.Context, memberId string, suspended bool) error
}

// In the state. Immutable.
type sidecarTeamSuspension struct {
	memberId string
	suspends bool
	step     string
	err      *sidecarTeamError
}

func (self *sidecarTeamSuspension) snapshot() *SidecarTeamSuspension {
	snapshot := &SidecarTeamSuspension{MemberId: self.memberId, Suspends: self.suspends, StateId: self.step}
	snapshot.ErrorId, snapshot.ErrorMessage = self.err.snapshot()
	return snapshot
}

// Whether the open removal offers the end of the access: the server says that it
// waits, or this device could not make its plan, so nothing was asked of the
// server yet.
func (self *sidecarTeamPeopleState) suspendable(memberId string) bool {
	removal := self.removal
	return removal != nil && removal.memberId == memberId && removal.step == SidecarTeamStepFailed && removal.err != nil &&
		(removal.err.canSuspend || removal.plan == nil && removal.err.code == SidecarTeamErrorFailed) &&
		self.notRemovable(memberId) == ""
}

// Whether the person's page offers the end of their access: they have some, and
// it can be ended. Somebody who waits to be let in has none.
func (self *sidecarTeamPeopleState) endable(row *SidecarTeamPersonRow) bool {
	return !row.Suspended && !row.Pending && !row.WaitingForSeat && self.notRemovable(row.Key) == ""
}

func (self *sidecarTeamPeopleState) restorable(row *SidecarTeamPersonRow) bool {
	return row.Suspended && self.notRemovable(row.Key) == ""
}

// Ends the access of the person whose page is open, or whose removal waits, as
// either offers and the person confirmed. A removal that is open closes.
func (self *SidecarTeamPeopleViewController) SuspendPerson(memberId string) {
	memberId = idTextOf(memberId)
	self.do(func() {
		state := self.current()
		if state.suspendable(memberId) || state.person != nil && state.person.Key == memberId && state.endable(state.personRow()) {
			self.sendSuspension(memberId, true)
		}
	})
}

// Gives the person whose page is open their access back.
func (self *SidecarTeamPeopleViewController) RestorePerson(memberId string) {
	memberId = idTextOf(memberId)
	self.do(func() {
		state := self.current()
		if state.person != nil && state.person.Key == memberId && state.restorable(state.personRow()) {
			self.sendSuspension(memberId, false)
		}
	})
}

// Closes the outcome.
func (self *SidecarTeamPeopleViewController) CloseSuspension() {
	self.do(self.dropSuspension)
}

func (self *SidecarTeamPeopleViewController) dropSuspension() {
	if suspension := self.current().suspension; suspension != nil && suspension.step != SidecarTeamStepSending {
		self.setSuspension(nil)
	}
}

func (self *SidecarTeamPeopleViewController) setSuspension(suspension *sidecarTeamSuspension) {
	self.change(func(state *sidecarTeamPeopleState) {
		state.suspension = suspension
	})
}

func (self *SidecarTeamPeopleViewController) sendSuspension(memberId string, suspends bool) {
	sending := sidecarTeamSuspension{memberId: memberId, suspends: suspends, step: SidecarTeamStepSending}
	self.dropRemoval()
	self.setSuspension(&sending)
	sidecarViewSend(self.sidecarView, &self.removals, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, self.source.setSuspended(ctx, memberId, suspends)
	}, func(_ struct{}, err error) {
		ended := sending
		ended.step = SidecarTeamStepDone
		if err != nil {
			ended.step, ended.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
		}
		self.setSuspension(&ended)
		// the person's row says it now, or what is so where the answer was lost
		self.list.refresh(false)
		self.source.refresh()
	})
}
