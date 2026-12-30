//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_team_join_view_controller_test.go -- joining a Team over calls a test
// answers: what is taken for an invitation, who can join, that one press is one
// call, and what is left of the invitation and of the Team's sign-in.

import (
	"context"
	"encoding/base32"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// An invitation as the server writes it, whose bytes are all value.
func testTeamInvite(value byte) string {
	encoding := base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)
	return "ur-invite-" + encoding.EncodeToString(slices.Repeat([]byte{value}, 16)) + "-" + encoding.EncodeToString(slices.Repeat([]byte{value}, 32))
}

// Safe for concurrent use.
type testTeamJoinSource struct {
	stateLock sync.Mutex
	reads     int
	person    *sidecarTeamJoinSignIn
	readErr   error
	// the invitations that were read, and what the reads answer
	invitations   []string
	invitationErr error
	joined        []string
	joinErr       error
	waits         bool
	// the network this device is signed in to, and the Team that a refusal names
	here    string
	refuses *sidecarTeamJoined
	opened  []string
	openErr error
	secret  *sidecarTeamSecret
	delay   time.Duration
}

func newTestTeamJoinSource() *testTeamJoinSource {
	return &testTeamJoinSource{person: &sidecarTeamJoinSignIn{addresses: []string{"me@team-test.example"}, networkName: "mine"}}
}

func (self *testTeamJoinSource) signIn(ctx context.Context) (*sidecarTeamJoinSignIn, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.reads += 1
	return self.person, self.readErr
}

func (self *testTeamJoinSource) invitation(ctx context.Context, inviteBearer string) (*sidecarTeamInvitation, error) {
	self.stateLock.Lock()
	self.invitations = append(self.invitations, inviteBearer)
	err, delay := self.invitationErr, self.delay
	self.stateLock.Unlock()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	return &sidecarTeamInvitation{
		stateId: SidecarTeamInvitationReady, teamName: "acme", role: SidecarTeamRoleAuditor, inviterEmail: "ada@example.com", expiresMillis: 1000,
	}, nil
}

func (self *testTeamJoinSource) join(ctx context.Context, inviteBearer string) (*sidecarTeamJoined, error) {
	self.stateLock.Lock()
	self.joined = append(self.joined, inviteBearer)
	joinErr, waits, delay := self.joinErr, self.waits, self.delay
	self.stateLock.Unlock()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return nil, err
	}
	if joinErr != nil {
		return self.refuses, joinErr
	}
	return &sidecarTeamJoined{networkId: testTeamNetworkId, role: SidecarTeamRoleAuditor, waitingForSeat: waits}, nil
}

func (self *testTeamJoinSource) networkId() string {
	return self.here
}

func (self *testTeamJoinSource) open(ctx context.Context, networkId string) (*sidecarTeamSecret, error) {
	self.stateLock.Lock()
	self.opened = append(self.opened, networkId)
	openErr, delay := self.openErr, self.delay
	self.secret = newSidecarTeamSecret([]byte("the Team's sign-in"))
	secret := self.secret
	self.stateLock.Unlock()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return nil, err
	}
	if openErr != nil {
		return nil, openErr
	}
	return secret, nil
}

type testTeamJoinListener func()

func (self testTeamJoinListener) TeamJoinChanged() {
	self()
}

type testTeamJoinView struct {
	*SidecarTeamJoinViewController
	member *testTeamMember
	app    *sidecarTestApp[SidecarTeamJoinSnapshot]
}

func openTestTeamJoinView(t *testing.T, ownerCtx context.Context, source *testTeamJoinSource) *testTeamJoinView {
	t.Helper()
	self := &testTeamJoinView{member: &testTeamMember{}}
	self.SidecarTeamJoinViewController = newSidecarTeamJoinViewController(ownerCtx, source, self.member)
	self.app = &sidecarTestApp[SidecarTeamJoinSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarTeamJoinSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarTeamJoinSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(testTeamJoinListener(self.app.changed))
	self.Start()
	sidecarViewSettle()
	return self
}

func (self *testTeamJoinView) shown() *SidecarTeamJoinSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

func TestSidecarTeamInviteIsFoundInWhatWasPasted(t *testing.T) {
	invite := testTeamInvite(7)
	for _, text := range []string{
		invite,
		"  " + invite + "\n",
		invite + "#the-device's-own-part",
		"https://ur.io/c#" + invite,
		"https://ur.io/c#" + invite + "#the-device's-own-part",
		"Join us: https://ur.io/c#" + invite + ". It lasts 7 days.",
	} {
		if bearer := sidecarTeamInviteOf(text); bearer != invite {
			t.Fatalf("%q is taken for %q", text, bearer)
		}
	}
	for _, text := range []string{
		"", "ur-invite-", "https://ur.io/c?bonus=AB12CD",
		// a part of one, one with more in it, and one in capitals
		invite[:len(invite)-1], invite + "a", invite + "-a", strings.ToUpper(invite),
		strings.Replace(invite, "ur-invite-", "ur-authkey-", 1),
		strings.Repeat(" ", sidecarTeamInviteTextByteCount) + invite,
	} {
		if bearer := sidecarTeamInviteOf(text); bearer != "" {
			t.Fatalf("%q is taken for %q", text, bearer)
		}
	}
}

// The page says who would join, and joins once. The invitation is in no snapshot,
// and the Team's sign-in is in one until the page closes.
func TestSidecarTeamJoinJoinsOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamJoinSource()
		view := openTestTeamJoinView(t, ownerCtx, source)
		invite := testTeamInvite(7)
		if snapshot := view.shown(); snapshot.Read.State != SidecarReadContent || snapshot.CanJoin || snapshot.InviteErrorId != "" || snapshot.StateId != SidecarTeamStepEdit ||
			snapshot.Addresses.Get(0) != "me@team-test.example" || snapshot.NetworkName != "mine" {
			t.Fatalf("opens as %s", sidecarTestJson(t, snapshot))
		}
		view.SetInvite("hello")
		view.Join("hello")
		if snapshot := view.shown(); snapshot.InviteErrorId != SidecarTeamFieldInvalid || snapshot.HasInvite || snapshot.CanJoin || len(source.joined) != 0 {
			t.Fatalf("words are %s", sidecarTestJson(t, snapshot))
		}
		view.SetInvite("")
		if snapshot := view.shown(); snapshot.InviteErrorId != "" || snapshot.CanJoin {
			t.Fatalf("nothing is %s", sidecarTestJson(t, snapshot))
		}
		view.OpenTeam()
		view.SetInvite("https://ur.io/c#" + invite)
		if snapshot := view.shown(); !snapshot.HasInvite || !snapshot.CanJoin || snapshot.Opening != nil || len(source.opened) != 0 {
			t.Fatalf("a link is %s", sidecarTestJson(t, snapshot))
		}
		view.Join("https://ur.io/c#" + invite)
		view.Join("https://ur.io/c#" + invite)
		snapshot := view.shown()
		if !slices.Equal(source.joined, []string{invite}) || snapshot.StateId != SidecarTeamStepDone || snapshot.RoleId != SidecarTeamRoleAuditor || snapshot.WaitingForSeat || snapshot.CanJoin {
			t.Fatalf("joined %d times: %s", len(source.joined), sidecarTestJson(t, snapshot))
		}
		// done is done: another invitation needs another page
		view.SetInvite(testTeamInvite(8))
		view.Join(testTeamInvite(8))
		if view.shown(); len(source.joined) != 1 {
			t.Fatal("joined again")
		}

		view.OpenTeam()
		view.OpenTeam()
		if snapshot := view.shown(); !slices.Equal(source.opened, []string{testTeamNetworkId}) || snapshot.Opening.StateId != SidecarTeamStepDone || snapshot.Opening.ByJwt != "the Team's sign-in" {
			t.Fatalf("opened %v: %s", source.opened, sidecarTestJson(t, snapshot))
		}
		for _, given := range view.app.given {
			if strings.Contains(given.content, "ur-invite-") {
				t.Fatal("a snapshot has the invitation")
			}
		}
		// whoever stays after all can open it again
		stayed := source.secret
		view.StayHere()
		if snapshot := view.shown(); stayed.text() != "" || snapshot.Opening != nil || snapshot.StateId != SidecarTeamStepDone {
			t.Fatalf("stayed: %s", sidecarTestJson(t, snapshot))
		}
		view.OpenTeam()
		if opening := view.shown().Opening; len(source.opened) != 2 || opening == nil || opening.ByJwt != "the Team's sign-in" {
			t.Fatalf("opened again: %d asked, %+v", len(source.opened), opening)
		}
		view.app.checkGiven()
		view.Stop()
		if source.secret.text() != "" || view.shown().Opening != nil {
			t.Fatal("the Team's sign-in outlives the page")
		}
		if snapshot := view.shown(); snapshot.StateId != SidecarTeamStepDone {
			t.Fatalf("the membership is forgotten: %s", sidecarTestJson(t, snapshot))
		}
	})
}

// The Team, the role and who invites show before anything of the person's is used. Nothing joins before that, a refusal offers no Join,
// and what was not read is read again as the person gives it again.
func TestSidecarTeamJoinShowsWhatTheInvitationIsFor(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamJoinSource()
		view := openTestTeamJoinView(t, ownerCtx, source)
		invite := testTeamInvite(7)
		// longer than one look at the page
		source.delay = 90 * time.Second
		view.SetInvite(invite + "#the-device's-own-part")
		view.SetInvite(invite)
		view.Join(invite)
		if snapshot := view.shown(); snapshot.Invitation == nil || snapshot.Invitation.StateId != SidecarTeamInvitationReading || snapshot.CanJoin || len(source.joined) != 0 {
			t.Fatalf("while it is read: %s", sidecarTestJson(t, snapshot))
		}
		snapshot := view.shown()
		if !slices.Equal(source.invitations, []string{invite}) || !snapshot.CanJoin || *snapshot.Invitation != (SidecarTeamInvitation{
			StateId: SidecarTeamInvitationReady, TeamName: "acme", RoleId: SidecarTeamRoleAuditor, InviterEmail: "ada@example.com", ExpiresMillis: 1000,
		}) {
			t.Fatalf("read %d times: %s", len(source.invitations), sidecarTestJson(t, snapshot))
		}
		source.delay = 0

		source.invitationErr = &sidecarTeamError{code: SidecarTeamErrorInviteExpired, message: "The invite expired."}
		view.SetInvite(testTeamInvite(8))
		view.Join(testTeamInvite(8))
		if snapshot := view.shown(); snapshot.Invitation.StateId != SidecarTeamInvitationRefused || snapshot.Invitation.ErrorId != SidecarTeamErrorInviteExpired ||
			snapshot.Invitation.TeamName != "" || snapshot.CanJoin || len(source.joined) != 0 {
			t.Fatalf("an ended one: %s", sidecarTestJson(t, snapshot))
		}

		source.invitationErr = &sidecarTeamError{code: SidecarTeamErrorLimited, retryAfterMillis: 1500}
		view.SetInvite(testTeamInvite(9))
		if snapshot := view.shown(); snapshot.Invitation.StateId != SidecarTeamInvitationFailed || snapshot.Invitation.RetryAfterSeconds != 2 || snapshot.CanJoin {
			t.Fatalf("not read: %s", sidecarTestJson(t, snapshot))
		}
		source.invitationErr = nil
		view.SetInvite(testTeamInvite(9))
		if snapshot := view.shown(); !snapshot.CanJoin {
			t.Fatalf("read again: %s", sidecarTestJson(t, snapshot))
		}
		view.SetInvite("")
		if snapshot := view.shown(); snapshot.Invitation != nil || snapshot.CanJoin {
			t.Fatalf("taken away: %s", sidecarTestJson(t, snapshot))
		}
	})
}

// An invitation that the page does not show joins nothing, and the one it shows still can.
func TestSidecarTeamJoinJoinsTheTeamShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamJoinSource()
		view := openTestTeamJoinView(t, ownerCtx, source)
		shown, other := testTeamInvite(7), testTeamInvite(8)
		view.SetInvite(shown)
		view.Join(other)
		view.Join("https://ur.io/c#" + other)
		if snapshot := view.shown(); len(source.joined) != 0 || snapshot.StateId != SidecarTeamStepEdit || !snapshot.CanJoin {
			t.Fatalf("another one joined %v: %s", source.joined, sidecarTestJson(t, snapshot))
		}
		view.Join("https://ur.io/c#" + shown)
		if snapshot := view.shown(); !slices.Equal(source.joined, []string{shown}) || snapshot.StateId != SidecarTeamStepDone {
			t.Fatalf("the one shown joined %v: %s", source.joined, sidecarTestJson(t, snapshot))
		}
	})
}

// An invitation of the Team that the person is in already opens nothing: they would only be signed out and in again.
func TestSidecarTeamJoinOfThisTeam(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamJoinSource()
		source.here = testTeamNetworkId
		view := openTestTeamJoinView(t, ownerCtx, source)
		view.SetInvite(testTeamInvite(7))
		view.shown()
		view.Join(testTeamInvite(7))
		if snapshot := view.shown(); snapshot.StateId != SidecarTeamStepFailed || snapshot.ErrorId != SidecarTeamErrorInviteHere {
			t.Fatalf("joined this Team: %s", sidecarTestJson(t, snapshot))
		}
		view.OpenTeam()
		if snapshot := view.shown(); len(source.opened) != 0 || snapshot.Opening != nil {
			t.Fatalf("opened %v: %s", source.opened, sidecarTestJson(t, snapshot))
		}
	})
}

// A refusal has its words and a lost answer its own, and the person can press Join
// again after either.
func TestSidecarTeamJoinRefusals(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamJoinSource()
		view := openTestTeamJoinView(t, ownerCtx, source)
		invite := testTeamInvite(7)
		view.SetInvite(invite)
		view.shown()
		for i, err := range []error{
			&sidecarTeamError{code: "refused", message: "The invite expired."},
			&sidecarTeamError{code: SidecarTeamErrorUnknown},
			&sidecarTeamError{code: SidecarTeamErrorLimited, retryAfterMillis: 1500},
			errors.New("no answer"),
		} {
			source.joinErr = err
			view.Join(invite)
			snapshot := view.shown()
			refusal := sidecarTeamErrorOf(err)
			if len(source.joined) != i+1 || snapshot.StateId != SidecarTeamStepFailed || snapshot.ErrorId != refusal.code || snapshot.ErrorMessage != refusal.message || !snapshot.CanJoin {
				t.Fatalf("%v is %s", err, sidecarTestJson(t, snapshot))
			}
			if i == 2 && snapshot.RetryAfterSeconds != 2 {
				t.Fatalf("waits %d s", snapshot.RetryAfterSeconds)
			}
		}
		// another invitation takes the refusal away
		view.SetInvite(testTeamInvite(8))
		if snapshot := view.shown(); snapshot.StateId != SidecarTeamStepEdit || snapshot.ErrorId != "" {
			t.Fatalf("after another invitation: %s", sidecarTestJson(t, snapshot))
		}
		source.joinErr, source.waits = nil, true
		view.Join(testTeamInvite(8))
		if snapshot := view.shown(); snapshot.StateId != SidecarTeamStepDone || !snapshot.WaitingForSeat {
			t.Fatalf("with every seat taken: %s", sidecarTestJson(t, snapshot))
		}
		source.openErr = &sidecarTeamError{code: "refused", message: "This team signs in only through its identity provider."}
		view.OpenTeam()
		if opening := view.shown().Opening; opening.StateId != SidecarTeamStepFailed || opening.ErrorId != "refused" || opening.ByJwt != "" {
			t.Fatalf("a refused sign-in is %+v", opening)
		}
		source.openErr = nil
		view.OpenTeam()
		if opening := view.shown().Opening; opening.StateId != SidecarTeamStepDone || len(source.opened) != 2 {
			t.Fatalf("asked again it is %+v", opening)
		}
	})
}

// A sign-in with no address can take no invitation, one that is not read yet none
// either, and the read can be made again.
func TestSidecarTeamJoinNeedsAnAddress(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamJoinSource()
		source.readErr = &sidecarTeamError{code: SidecarTeamErrorFailed}
		view := openTestTeamJoinView(t, ownerCtx, source)
		invite := testTeamInvite(7)
		view.SetInvite(invite)
		view.Join(invite)
		if snapshot := view.shown(); snapshot.Read.State != SidecarReadFailed || !snapshot.Read.CanRetry || snapshot.CanJoin || snapshot.SignInReasonId != "" {
			t.Fatalf("not read: %s", sidecarTestJson(t, snapshot))
		}
		source.readErr, source.person = nil, &sidecarTeamJoinSignIn{networkName: "mine"}
		view.Refresh()
		view.Join(invite)
		if snapshot := view.shown(); snapshot.Read.State != SidecarReadContent || snapshot.SignInReasonId != SidecarTeamJoinNoAddress || snapshot.CanJoin {
			t.Fatalf("with no address: %s", sidecarTestJson(t, snapshot))
		}
		// the person adds one, and comes back to the page
		view.Stop()
		source.person = newTestTeamJoinSource().person
		view.Start()
		if snapshot := view.shown(); !snapshot.CanJoin || len(source.joined) != 0 {
			t.Fatalf("with an address: %s", sidecarTestJson(t, snapshot))
		}
	})
}

// Whoever signs in next sees nothing of the one before, and a call that is out
// leaves nothing behind.
func TestSidecarTeamJoinEndsWithThePerson(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamJoinSource()
		view := openTestTeamJoinView(t, ownerCtx, source)
		invite := testTeamInvite(7)
		view.SetInvite(invite)
		view.shown()
		view.Join(invite)
		view.shown()
		source.delay = 10 * time.Second
		view.OpenTeam()
		time.Sleep(time.Second)
		view.member.leave()
		time.Sleep(20 * time.Second)
		snapshot := view.shown()
		if snapshot.Read.State != SidecarReadUnavailable || snapshot.Opening != nil || snapshot.Addresses.Len() != 0 || snapshot.RoleId != "" || source.secret.text() != "" {
			t.Fatalf("after the sign-out: %s", sidecarTestJson(t, snapshot))
		}
		view.Close()
		view.app.checkGiven()
	})
}

// The page is one read, and typing in it reads nothing and tells a few changes.
func TestSidecarTeamJoinCost(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamJoinSource()
		view := openTestTeamJoinView(t, ownerCtx, source)
		calls := view.app.calls()
		invite := testTeamInvite(7)
		for i := range invite {
			view.SetInvite(invite[:i+1])
		}
		view.shown()
		if told := view.app.calls() - calls; source.reads != 1 || len(source.invitations) != 1 || 4 < told || !view.GetSnapshot().CanJoin {
			t.Fatalf("%d reads and %d calls", source.reads, told)
		}
	})
}
