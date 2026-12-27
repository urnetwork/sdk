//go:build !ios_extension

package sdk

// sidecar_team_leave_view_controller_test.go -- "Leave the Team" over a source
// the test moves: what each role is told, what stops a confirmation, that it is
// sent once and never offline, and what becomes of a lost answer.

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func (self *testTeamSource) oneOwner(ctx context.Context) (bool, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.one, nil
}

func (self *testTeamSource) leaveTeam(ctx context.Context, target sidecarTeamTarget) error {
	if err := self.held(ctx); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.left = append(self.left, target)
	return self.leaveErr
}

func (self *testTeamSource) stillIn(ctx context.Context, target sidecarTeamTarget) (bool, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.looks += 1
	return self.stillInTeam, self.stillInErr
}

func (self *testTeamSource) teamLeft(target sidecarTeamTarget) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.leftTargets = append(self.leftTargets, target)
}

func (self *testTeamSource) holdSignIn() (release func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.signInHolds += 1
	return func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.signInHolds -= 1
	}
}

type testTeamLeave struct {
	*SidecarTeamLeaveViewController
	source *testTeamSource
	gone   []string
	// how many were told while a sign-out was held back
	goneFirst int
}

func (self *testTeamLeave) TeamLeft(networkId string) {
	self.gone = append(self.gone, networkId)
	self.source.set(func(source *testTeamSource) { self.goneFirst += source.signInHolds })
}

type testTeamLeaveListener func()

func (self testTeamLeaveListener) TeamLeaveChanged() {
	self()
}

func openTestTeamLeave(t *testing.T, ownerCtx context.Context, source *testTeamSource) *testTeamLeave {
	t.Helper()
	self := &testTeamLeave{source: source}
	self.SidecarTeamLeaveViewController = newSidecarTeamLeaveViewController(ownerCtx, source, &testTeamMember{})
	self.AddListener(testTeamLeaveListener(func() {}))
	self.Start()
	sidecarViewSettle()
	return self
}

// Every role is asked, with what it is told: the number of changes that wait for
// a signature only for a person who signs. It is sent once, for the Team that was
// shown, and the app hears it once.
func TestSidecarTeamLeaveOfEachRole(t *testing.T) {
	for _, role := range []string{
		SidecarTeamRoleOwner, SidecarTeamRoleAdmin, SidecarTeamRoleNetworkAdmin, SidecarTeamRoleItAdmin, SidecarTeamRoleBillingAdmin,
		SidecarTeamRoleAuditor, SidecarTeamRoleMember,
	} {
		t.Run(role, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamSource()
				source.now.standing.role = role
				source.changesNow = 2
				view := openTestTeamLeave(t, ownerCtx, source)
				snapshot := view.GetSnapshot()
				signs := role == SidecarTeamRoleOwner || role == SidecarTeamRoleAdmin
				waiting := int64(0)
				if signs {
					waiting = 2
				}
				if snapshot.StateId != SidecarTeamStepConfirm || !snapshot.CanConfirm || snapshot.ErrorId != "" || snapshot.NetworkName != testTeamName ||
					snapshot.RoleId != role || snapshot.SignsForAdmins != signs || snapshot.WaitingCount != waiting {
					t.Fatalf("shows %s", sidecarTestJson(t, snapshot))
				}
				hold := make(chan struct{})
				source.set(func(source *testTeamSource) { source.hold = hold })
				view.Confirm(snapshot.Id+1, view)
				view.Confirm(snapshot.Id, view)
				view.Confirm(snapshot.Id, view)
				view.Retry()
				sidecarViewSettle()
				if state := view.GetSnapshot(); state.StateId != SidecarTeamStepSending || state.CanConfirm || len(view.gone) != 0 {
					t.Fatalf("while it is sent: %s", sidecarTestJson(t, state))
				}
				close(hold)
				sidecarViewSettle()
				view.Confirm(snapshot.Id, view)
				sidecarViewSettle()
				target := sidecarTeamTarget{networkId: testTeamNetworkId, networkName: testTeamName, memberId: testTeamMemberId}
				if state := view.GetSnapshot(); state.StateId != SidecarTeamStepDone || !slices.Equal(source.left, []sidecarTeamTarget{target}) ||
					!slices.Equal(view.gone, []string{testTeamNetworkId}) || source.looks != 0 {
					t.Fatalf("sent %v, told %v: %s", source.left, view.gone, sidecarTestJson(t, state))
				}
			})
		})
	}
}

// Nothing is sent offline, and nothing later for it; the last Owner is told before
// they press.
func TestSidecarTeamLeaveSendsNothingWhereItCannot(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		source.now.standing.offline = true
		view := openTestTeamLeave(t, ownerCtx, source)
		snapshot := view.GetSnapshot()
		if snapshot.StateId != SidecarTeamStepConfirm || snapshot.CanConfirm || snapshot.ErrorId != SidecarTeamErrorOffline {
			t.Fatalf("offline: %s", sidecarTestJson(t, snapshot))
		}
		view.Confirm(snapshot.Id, view)
		sidecarViewSettle()
		source.read(func(facts *sidecarTeamFacts) { facts.standing.offline = false })
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); !snapshot.CanConfirm || len(source.left) != 0 {
			t.Fatalf("back online, %d sent: %s", len(source.left), sidecarTestJson(t, snapshot))
		}
		source.set(func(source *testTeamSource) { source.one = true })
		source.read(nil)
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		view.Confirm(snapshot.Id, view)
		sidecarViewSettle()
		if snapshot.CanConfirm || snapshot.ErrorId != SidecarTeamErrorLastOwner || len(source.left) != 0 {
			t.Fatalf("the last Owner, %d sent: %s", len(source.left), sidecarTestJson(t, snapshot))
		}
	})
}

// Whatever moves of what was shown makes another confirmation of it.
func TestSidecarTeamLeaveEndsWithWhatItShowed(t *testing.T) {
	for name, change := range map[string]func(facts *sidecarTeamFacts){
		"another member":  func(facts *sidecarTeamFacts) { facts.memberId = testTeamOtherId },
		"another name":    func(facts *sidecarTeamFacts) { facts.networkName = "Renamed" },
		"another network": func(facts *sidecarTeamFacts) { facts.networkId = testTeamOtherId },
		"another role":    func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleMember },
		"no membership":   func(facts *sidecarTeamFacts) { facts.standing.member = false },
		"no sign-in":      func(facts *sidecarTeamFacts) { facts.refused = &sidecarTeamError{code: SidecarTeamErrorSignedOut} },
		// a change that waits for the person since
		"one more change": nil,
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamSource()
				view := openTestTeamLeave(t, ownerCtx, source)
				id := view.GetSnapshot().Id
				if change == nil {
					source.set(func(source *testTeamSource) { source.changesNow = 1 })
				}
				source.read(change)
				sidecarViewSettle()
				view.Confirm(id, view)
				sidecarViewSettle()
				if len(source.left) != 0 {
					t.Fatalf("sent for %s", sidecarTestJson(t, view.GetSnapshot()))
				}
			})
		})
	}
}

// A refusal says that nothing was done, and the next confirmation is another one,
// after the Team was read again.
func TestSidecarTeamLeaveThatIsRefused(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		source.leaveErr = &sidecarTeamError{code: SidecarTeamErrorAdminsUnsigned, message: "Ask the other admins."}
		view := openTestTeamLeave(t, ownerCtx, source)
		id := view.GetSnapshot().Id
		view.Confirm(id, view)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.StateId != SidecarTeamStepFailed || snapshot.ErrorId != SidecarTeamErrorAdminsUnsigned || snapshot.ErrorMessage != "Ask the other admins." ||
			snapshot.CanConfirm || len(view.gone) != 0 || source.looks != 0 {
			t.Fatalf("refused: %s", sidecarTestJson(t, snapshot))
		}
		view.Retry()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.StateId != SidecarTeamStepChecking || source.refreshCount != 1 {
			t.Fatalf("reads again: %s", sidecarTestJson(t, snapshot))
		}
		source.set(func(source *testTeamSource) { source.leaveErr = nil })
		source.read(nil)
		sidecarViewSettle()
		view.Confirm(id, view)
		sidecarViewSettle()
		if len(source.left) != 1 {
			t.Fatal("the refused confirmation was sent again")
		}
		snapshot = view.GetSnapshot()
		view.Confirm(snapshot.Id, view)
		sidecarViewSettle()
		if len(source.left) != 2 || len(view.gone) != 1 {
			t.Fatalf("the next one: %s", sidecarTestJson(t, view.GetSnapshot()))
		}
	})
}

// An answer that was lost: whether the person is still in the Team decides, and
// while nobody can say, only a look is made, never another leaving.
func TestSidecarTeamLeaveWhoseAnswerWasLost(t *testing.T) {
	for _, test := range []struct {
		name    string
		in      bool
		err     error
		stateId string
		errorId string
		gone    int
	}{
		{"who left", false, nil, SidecarTeamStepDone, "", 1},
		{"who is still in", true, nil, SidecarTeamStepFailed, SidecarTeamErrorFailed, 0},
		{"who can't be asked", false, errors.New("synthetic"), SidecarTeamStepUnknown, SidecarTeamErrorUnknown, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamSource()
				source.leaveErr = &sidecarTeamError{code: SidecarTeamErrorUnknown}
				source.stillInTeam, source.stillInErr = test.in, test.err
				view := openTestTeamLeave(t, ownerCtx, source)
				view.Confirm(view.GetSnapshot().Id, view)
				sidecarViewSettle()
				snapshot := view.GetSnapshot()
				if snapshot.StateId != test.stateId || snapshot.ErrorId != test.errorId || len(view.gone) != test.gone || view.goneFirst != test.gone ||
					source.signInHolds != 0 || source.looks != 1 || len(source.left) != 1 {
					t.Fatalf("told %d after %d looks: %s", len(view.gone), source.looks, sidecarTestJson(t, snapshot))
				}
				if test.stateId != SidecarTeamStepUnknown {
					return
				}
				view.Confirm(snapshot.Id, view)
				source.set(func(source *testTeamSource) { source.stillInErr = nil })
				view.Retry()
				sidecarViewSettle()
				if stateId := view.GetSnapshot().StateId; stateId != SidecarTeamStepDone || len(view.gone) != 1 || source.looks != 2 || len(source.left) != 1 {
					t.Fatalf("after another look: %q, told %d, sent %d", stateId, len(view.gone), len(source.left))
				}
			})
		})
	}
}

// The sheet closed while the leaving was on its way: the app hears it all the same.
func TestSidecarTeamLeaveOutlivesItsSheet(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := openTestTeamLeave(t, ownerCtx, source)
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		view.Confirm(view.GetSnapshot().Id, view)
		sidecarViewSettle()
		view.Close()
		close(hold)
		sidecarViewSettle()
		if !slices.Equal(view.gone, []string{testTeamNetworkId}) {
			t.Fatalf("told %v", view.gone)
		}
	})
}

// The Team page has the row for every member and for nobody else.
func TestSidecarTeamViewShowsLeave(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		source.now.standing = sidecarTeamStanding{member: true, role: SidecarTeamRoleMember, readsConfig: true}
		view := openTestTeamView(t, ownerCtx, source)
		if snapshot := view.GetSnapshot(); !snapshot.ShowLeave || snapshot.LeaveReasonId != "" {
			t.Fatalf("a member whose role isn't verified yet: %t %q", snapshot.ShowLeave, snapshot.LeaveReasonId)
		}
		source.read(func(facts *sidecarTeamFacts) { facts.standing.offline = true })
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); !snapshot.ShowLeave || snapshot.LeaveReasonId != SidecarTeamNotOffline {
			t.Fatalf("offline: %t %q", snapshot.ShowLeave, snapshot.LeaveReasonId)
		}
		source.read(func(facts *sidecarTeamFacts) { facts.standing.member = false })
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.ShowLeave {
			t.Fatal("somebody who isn't in it can leave it")
		}
	})
}
