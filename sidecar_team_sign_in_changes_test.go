//go:build !ios_extension

package sdk

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func newTestTeamSignInChangesSource() *testTeamSignInSource {
	source := newTestTeamSignInSource()
	facts := &source.now.signInFacts
	facts.providers = []SidecarTeamProviderRow{
		{Id: "one", Issuer: "https://login.example", ClientId: "client", AuthId: SidecarTeamAuthClientSecret, Used: true, CanRenew: true},
		{Id: "two", Issuer: "https://other.example", ClientId: "client", AuthId: SidecarTeamAuthPrivateKeyJwt},
	}
	facts.accessDays = 7
	facts.late = []SidecarTeamLatePerson{
		{MemberId: "a", Email: "kim@team.example", RoleId: SidecarTeamRoleMember, EndMillis: 1000},
		{MemberId: "b", Email: "sam@team.example", RoleId: SidecarTeamRoleOwner, EndMillis: 2000},
		{MemberId: "c", Email: "ana@team.example", RoleId: SidecarTeamRoleItAdmin, EndMillis: 3000},
	}
	facts.moreLate = true
	return source
}

// An Owner gives a provider a new secret, removes one and says whether everyone
// must sign in through it, each asked first and sent once.
func TestSidecarTeamSignInChanges(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSignInChangesSource()
		view := openTestTeamSignInView(t, ownerCtx, source)
		view.OpenRenew("two")
		view.OpenRenew("three")
		if snapshot := view.settled(); snapshot.Change != nil || !snapshot.Providers.Get(0).Used || snapshot.Providers.Get(1).Used {
			t.Fatalf("a provider with a key, or none: %+v", snapshot.Change)
		}
		view.OpenRenew("one")
		change := view.settled().Change
		if change.ActId != SidecarTeamSignInRenew || change.Issuer != "https://login.example" || !change.NeedsSecret || change.CanSend {
			t.Fatalf("asked: %+v", change)
		}
		view.ConfirmChange(change.Id)
		view.SetNewSecret(change.Id, "typed")
		if snapshot := view.settled(); !snapshot.Change.CanSend || !snapshot.Change.HasSecret || strings.Contains(sidecarTestJson(t, snapshot), "typed") || len(source.changes) != 0 {
			t.Fatalf("typed: %+v after %v", snapshot.Change, source.changes)
		}
		secret := view.current().change.secret
		view.Stop()
		if secret.text() != "" {
			t.Fatal("the secret outlived its screen")
		}
		view.Start()
		source.set(func(*testTeamSource) { source.changeErr = &sidecarTeamError{code: SidecarTeamErrorProviderGone} })
		view.SetNewSecret(change.Id, "again")
		view.ConfirmChange(change.Id)
		view.ConfirmChange(change.Id)
		if change = view.settled().Change; change.StateId != SidecarTeamStepFailed || change.ErrorId != SidecarTeamErrorProviderGone || change.HasSecret || change.CanSend {
			t.Fatalf("refused: %+v", change)
		}
		source.set(func(*testTeamSource) { source.changeErr = nil })
		view.SetNewSecret(change.Id, "third")
		view.ConfirmChange(change.Id)
		if change = view.settled().Change; change.StateId != SidecarTeamStepDone || !reflect.DeepEqual(source.changes, []string{"renew one again", "renew one third"}) {
			t.Fatalf("renewed: %+v after %v", change, source.changes)
		}

		view.OpenRemove("one")
		change = view.settled().Change
		if change.EndsRequired || !change.CanSend || change.NeedsSecret {
			t.Fatalf("one of two: %+v", change)
		}
		view.ConfirmChange(change.Id)
		sidecarViewSettle()
		source.read(func(facts *sidecarTeamFacts) {
			facts.signInFacts.providers = facts.signInFacts.providers[1:]
		})
		view.OpenRemove("two")
		if change = view.settled().Change; !change.EndsRequired {
			t.Fatalf("the last one, which everyone must use: %+v", change)
		}
		view.CloseChange(change.Id)
		view.OpenRequire(true)
		if change = view.settled().Change; change != nil {
			t.Fatalf("what is required already was asked for: %+v", change)
		}
		view.OpenRequire(false)
		view.ConfirmChange(view.settled().Change.Id)
		sidecarViewSettle()
		if want := []string{"renew one again", "renew one third", "remove one", "required false"}; !reflect.DeepEqual(source.changes, want) {
			t.Fatalf("sent %v", source.changes)
		}

		// a change that may have been made is not sent again, and none outlives the role
		source.set(func(*testTeamSource) { source.changeErr = &sidecarTeamError{code: SidecarTeamErrorUnknown} })
		view.OpenRemove("two")
		change = view.settled().Change
		view.ConfirmChange(change.Id)
		sidecarViewSettle()
		view.ConfirmChange(change.Id)
		if change = view.settled().Change; change.ErrorId != SidecarTeamErrorUnknown || change.CanSend || len(source.changes) != 5 {
			t.Fatalf("not known: %+v after %v", change, source.changes)
		}
		view.OpenRemove("two")
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleAdmin }, false)
		if change = view.settled().Change; change != nil {
			t.Fatalf("the change outlived the role: %+v", change)
		}
	})
}

// An Owner reads whose access stays open before a provider goes, and after it.
func TestSidecarTeamSignInPlansAProvidersRemoval(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSignInChangesSource()
		removal := func(openCount int64) *SidecarTeamProviderRemoval {
			people := &SidecarTeamProviderPersonList{}
			people.Add(&SidecarTeamProviderPerson{MemberId: "a", Email: "kim@team.example", RoleId: SidecarTeamRoleMember, AccessId: SidecarTeamProviderAccessOpen})
			return &SidecarTeamProviderRemoval{OpenCount: openCount, OverCount: 1, People: people, HasMore: true, EndsSync: true}
		}
		// what it does can't be worked out: nothing is asked, and the reason is shown
		source.set(func(*testTeamSource) {
			source.removal = removal(2)
			source.planErr = &sidecarTeamError{code: SidecarTeamErrorProviderGone}
		})
		view := openTestTeamSignInView(t, ownerCtx, source)
		view.OpenRemove("one")
		change := view.settled().Change
		view.ConfirmChange(change.Id)
		if change = view.settled().Change; change.StateId != SidecarTeamStepFailed || change.ErrorId != SidecarTeamErrorProviderGone || change.CanSend || change.Removal != nil || len(source.changes) != 0 {
			t.Fatalf("refused: %+v after %v", change, source.changes)
		}

		source.set(func(*testTeamSource) { source.planErr = nil })
		view.OpenRemove("one")
		change = view.settled().Change
		if change.StateId != SidecarTeamStepConfirm || !change.CanSend || change.Removal == nil || change.Removal.OpenCount != 2 || change.Removal.OverCount != 1 ||
			change.Removal.People.Get(0).Email != "kim@team.example" || !change.Removal.HasMore || !change.Removal.EndsSync {
			t.Fatalf("planned: %+v", change)
		}
		// somebody came to it since
		source.set(func(*testTeamSource) { source.removal = removal(3) })
		view.ConfirmChange(change.Id)
		if change = view.settled().Change; change.StateId != SidecarTeamStepDone || change.Removal.OpenCount != 3 {
			t.Fatalf("removed: %+v", change)
		}
		if !reflect.DeepEqual(source.planned, []string{"one", "one"}) || !reflect.DeepEqual(source.changes, []string{"remove one"}) {
			t.Fatalf("planned %v, sent %v", source.planned, source.changes)
		}
	})
}

// The people a removed provider left outside are let in by name, by an Owner or
// an Admin, who lets in no Owner. Nobody is told that all are back while some are
// not listed.
func TestSidecarTeamLetsPeopleBackIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSignInChangesSource()
		view := openTestTeamSignInView(t, ownerCtx, source)
		view.OpenReadmitChosen()
		if snapshot := view.settled(); snapshot.Change != nil || snapshot.Late.Len() != 3 || !snapshot.HasMoreLate || snapshot.LateReasonId != "" {
			t.Fatalf("nobody was chosen: %+v", snapshot)
		}
		view.ChooseLate("a", true)
		view.ChooseLate("c", true)
		view.ChooseLate("c", false)
		view.OpenReadmitChosen()
		change := view.settled().Change
		if change.ActId != SidecarTeamSignInReadmit || change.People.Len() != 1 || change.People.Get(0).Email != "kim@team.example" || change.People.Get(0).EndMillis != 1000 || !change.CanSend {
			t.Fatalf("asked: %+v", change)
		}
		view.ConfirmChange(change.Id)
		snapshot := view.settled()
		if snapshot.Change.StateId != SidecarTeamStepDone || snapshot.Change.LetInCount != 1 || snapshot.Late.Get(0).Chosen || !snapshot.HasMoreLate {
			t.Fatalf("let in: %+v", snapshot.Change)
		}

		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleAdmin }, false)
		view.ChooseLate("b", true)
		view.OpenReadmitAll()
		snapshot = view.settled()
		if snapshot.ChangeReasonId != SidecarTeamNotRole || snapshot.LateReasonId != "" || snapshot.Late.Get(1).ReasonId != SidecarTeamNotRole || snapshot.Late.Get(1).Chosen || snapshot.Change.People.Len() != 2 {
			t.Fatalf("an Admin: %+v", snapshot)
		}
		view.ConfirmChange(snapshot.Change.Id)
		if sidecarViewSettle(); !reflect.DeepEqual(source.changes, []string{"readmit a", "readmit a c"}) {
			t.Fatalf("sent %v", source.changes)
		}

		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleItAdmin }, false)
		if snapshot = view.settled(); snapshot.Late.Len() != 0 || snapshot.HasMoreLate {
			t.Fatalf("another role sees who is outside: %+v", snapshot)
		}
	})
}

// The page says how long somebody turned off at the provider can keep access,
// with the server's number, and not where the directory sync ends it at once.
func TestSidecarTeamSignInTellsTheDays(t *testing.T) {
	for name, test := range map[string]struct {
		change func(facts *sidecarTeamSignInFacts)
		want   bool
	}{
		"a provider alone":             {func(facts *sidecarTeamSignInFacts) { facts.syncOn = false }, true},
		"with the sync":                {func(facts *sidecarTeamSignInFacts) {}, false},
		"no provider":                  {func(facts *sidecarTeamSignInFacts) { facts.syncOn, facts.providers = false, nil }, false},
		"the sync is not known":        {func(facts *sidecarTeamSignInFacts) { facts.syncOn, facts.syncKnown = false, false }, false},
		"a server that says no number": {func(facts *sidecarTeamSignInFacts) { facts.syncOn, facts.accessDays = false, 0 }, false},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamSignInChangesSource()
			test.change(&source.now.signInFacts)
			snapshot := openTestTeamSignInView(t, ownerCtx, source).settled()
			if snapshot.TellsDays != test.want || snapshot.TellsDays && snapshot.AccessDays != 7 {
				t.Fatalf("%s: %t for %d days", name, snapshot.TellsDays, snapshot.AccessDays)
			}
		})
	}
}
