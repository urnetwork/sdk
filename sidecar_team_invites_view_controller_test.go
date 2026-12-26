//go:build !ios_extension && !sidecar_http && (!js || !sidecar_page)

package sdk

// sidecar_team_invites_view_controller_test.go -- the open invites over a source
// the test moves: who reads them, that one is taken back once, after a question,
// and what the page says where its person joined first.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// A Team with open invites.
type testTeamInvitesSource struct {
	*testTeamSource
	open     sidecarTeamOpenInvites
	openErr  error
	reads    int
	takeErr  error
	takeBack []string
}

func (self *testTeamInvitesSource) openInvites(ctx context.Context) (*sidecarTeamOpenInvites, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.reads += 1
	if self.openErr != nil {
		return nil, self.openErr
	}
	open := self.open
	open.invites = slices.Clone(open.invites)
	return &open, nil
}

func (self *testTeamInvitesSource) takeInviteBack(ctx context.Context, inviteId string) error {
	if err := self.held(ctx); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.takeBack = append(self.takeBack, inviteId)
	if self.takeErr == nil {
		self.open.invites = slices.DeleteFunc(slices.Clone(self.open.invites), func(invite sidecarTeamOpenInvite) bool { return invite.inviteId == inviteId })
	}
	return self.takeErr
}

func (self *testTeamInvitesSource) inviterEmail(memberId string) string {
	return map[string]string{"colleague": "ana@team.example"}[memberId]
}

func newTestTeamInvitesSource() *testTeamInvitesSource {
	return &testTeamInvitesSource{testTeamSource: newTestTeamSource(), open: sidecarTeamOpenInvites{invites: []sidecarTeamOpenInvite{
		{inviteId: "1", email: "kim@team.example", role: SidecarTeamRoleMember, inviterMemberId: testTeamMemberId, expireMillis: 1000},
		{inviteId: "2", email: "lee@team.example", role: SidecarTeamRoleItAdmin, inviterMemberId: "colleague", expireMillis: 2000},
		{inviteId: "3", email: "gone@team.example", inviterMemberId: "nobody", expireMillis: 3000},
	}}}
}

type testTeamInvitesListener func()

func (self testTeamInvitesListener) TeamInvitesChanged() {
	self()
}

type testTeamInvitesView struct {
	*SidecarTeamInvitesViewController
}

func openTestTeamInvites(ownerCtx context.Context, source *testTeamInvitesSource) *testTeamInvitesView {
	self := &testTeamInvitesView{newSidecarTeamInvitesViewController(ownerCtx, source, &testTeamMember{})}
	self.AddListener(testTeamInvitesListener(func() {}))
	self.Start()
	sidecarViewSettle()
	return self
}

// The keys of the rows shown.
func (self *testTeamInvitesView) shown() string {
	keys := []string{}
	for _, row := range self.GetSnapshot().Rows.getAll() {
		keys = append(keys, row.Key)
	}
	return strings.Join(keys, " ")
}

// The newest stands first, each with who made it, and none is taken back but the
// one that was asked for, once.
func TestSidecarTeamInvitesTakenBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamInvitesSource()
		source.open.more = true
		view := openTestTeamInvites(ownerCtx, source)
		snapshot := view.GetSnapshot()
		rows := snapshot.Rows.getAll()
		if view.shown() != "3 2 1" || snapshot.ChangeReasonId != "" || !snapshot.HasMore || snapshot.TakeBack != nil || snapshot.Read.State != SidecarReadContent ||
			rows[2].Email != "kim@team.example" || rows[2].RoleId != SidecarTeamRoleMember || !rows[2].Mine || rows[2].InviterEmail != "" || rows[2].ExpireMillis != 1000 ||
			rows[1].Mine || rows[1].InviterEmail != "ana@team.example" || rows[0].Mine || rows[0].InviterEmail != "" || rows[0].RoleId != "" {
			t.Fatalf("shows %s", sidecarTestJson(t, snapshot))
		}
		view.OpenTakeBack("4")
		view.ConfirmTakeBack(1)
		view.OpenTakeBack("2")
		sidecarViewSettle()
		asked := view.GetSnapshot().TakeBack
		if asked == nil || asked.StateId != SidecarTeamStepConfirm || asked.Key != "2" || asked.Email != "lee@team.example" || len(source.takeBack) != 0 {
			t.Fatalf("asks %s, sent %v", sidecarTestJson(t, asked), source.takeBack)
		}
		hold := make(chan struct{})
		source.set(func(*testTeamSource) { source.hold = hold })
		view.ConfirmTakeBack(asked.Id + 1)
		view.ConfirmTakeBack(asked.Id)
		view.ConfirmTakeBack(asked.Id)
		view.CancelTakeBack(asked.Id)
		view.OpenTakeBack("1")
		sidecarViewSettle()
		if sending := view.GetSnapshot().TakeBack; sending == nil || sending.StateId != SidecarTeamStepSending || sending.Key != "2" {
			t.Fatalf("while it is sent: %s", sidecarTestJson(t, sending))
		}
		close(hold)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.TakeBack.StateId != SidecarTeamStepDone || !slices.Equal(source.takeBack, []string{"2"}) || view.shown() != "3 1" {
			t.Fatalf("sent %v: %s", source.takeBack, sidecarTestJson(t, snapshot))
		}
		view.CancelTakeBack(asked.Id)
		sidecarViewSettle()
		if view.GetSnapshot().TakeBack != nil {
			t.Error("what came of it stays")
		}
	})
}

// An invite whose person joined, or that ended, leaves the list, and one whose
// answer was lost stays until the server says otherwise.
func TestSidecarTeamInvitesNotTakenBack(t *testing.T) {
	for _, test := range []struct {
		code  string
		shown string
	}{
		{code: SidecarTeamErrorInviteAccepted, shown: "3 2"},
		{code: SidecarTeamErrorInviteNotOpen, shown: "3 2"},
		{code: SidecarTeamErrorUnknown, shown: "3 2 1"},
		{code: SidecarTeamErrorRole, shown: "3 2 1"},
	} {
		t.Run(test.code, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamInvitesSource()
				view := openTestTeamInvites(ownerCtx, source)
				view.OpenTakeBack("1")
				sidecarViewSettle()
				source.set(func(*testTeamSource) {
					source.takeErr = &sidecarTeamError{code: test.code, message: "the server's words"}
					source.openErr = errors.New("nothing reads now")
				})
				view.ConfirmTakeBack(view.GetSnapshot().TakeBack.Id)
				sidecarViewSettle()
				if snapshot := view.GetSnapshot(); snapshot.TakeBack.StateId != SidecarTeamStepFailed || snapshot.TakeBack.ErrorId != test.code ||
					snapshot.TakeBack.ErrorMessage != "the server's words" || view.shown() != test.shown {
					t.Fatalf("shows %s", sidecarTestJson(t, snapshot))
				}
			})
		})
	}
}

// Who may invite nobody reads no invite, and one who may no longer keeps none on
// the page nor takes one back. A person in a browser may, who has no device of the
// network. Offline the list stays, and nothing is sent.
func TestSidecarTeamInvitesOfWhoMayInvite(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamInvitesSource()
		source.now.standing.role = SidecarTeamRoleMember
		view := openTestTeamInvites(ownerCtx, source)
		// an IT admin lets devices in and invites nobody (DESIGN.md §7.5)
		for _, role := range []string{SidecarTeamRoleMember, SidecarTeamRoleItAdmin} {
			source.read(func(facts *sidecarTeamFacts) { facts.standing.role = role })
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); source.reads != 0 || snapshot.ChangeReasonId != SidecarTeamNotRole || view.shown() != "" {
				t.Fatalf("%s, read %d times: %s", role, source.reads, sidecarTestJson(t, snapshot))
			}
		}
		source.read(func(facts *sidecarTeamFacts) {
			facts.standing.role, facts.standing.signsNothing = SidecarTeamRoleAdmin, true
		})
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.ChangeReasonId != "" || view.shown() != "3 2 1" {
			t.Fatalf("a browser's: %s", sidecarTestJson(t, snapshot))
		}
		view.OpenTakeBack("1")
		sidecarViewSettle()
		asked := view.GetSnapshot().TakeBack.Id
		source.read(func(facts *sidecarTeamFacts) { facts.standing.offline = true })
		sidecarViewSettle()
		view.ConfirmTakeBack(asked)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.ChangeReasonId != SidecarTeamNotOffline || view.shown() != "3 2 1" || snapshot.TakeBack != nil || len(source.takeBack) != 0 {
			t.Fatalf("offline, sent %v: %s", source.takeBack, sidecarTestJson(t, snapshot))
		}
		source.read(func(facts *sidecarTeamFacts) {
			facts.standing.offline, facts.standing.role = false, SidecarTeamRoleAuditor
		})
		sidecarViewSettle()
		view.OpenTakeBack("1")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.ChangeReasonId != SidecarTeamNotRole || view.shown() != "" || snapshot.TakeBack != nil {
			t.Fatalf("an auditor's: %s", sidecarTestJson(t, snapshot))
		}
	})
}
