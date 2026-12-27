//go:build !ios_extension

package sdk

// sidecar_team_group_roles_view_controller_test.go -- the page of groups and roles over
// groups that a test sets: who sees and who changes it, that nothing is signed before the
// person confirmed what is shown, and that only those who were shown get a role.

import (
	"context"
	"slices"
	"strings"
	"testing"
)

const testTeamGroupKey = "group:sales-0123456789ab@directory"

type testTeamGroupsSource struct {
	*testTeamSource
	groups     *sidecarTeamGroupsRead
	groupsErr  error
	groupReads int
	planOf     func(asked *sidecarTeamGroupsAsked) (*sidecarTeamGroupsPlan, error)
	asked      []*sidecarTeamGroupsAsked
	signed     []*sidecarTeamGroupsPlan
	losesKeys  []bool
	did        sidecarTeamGroupsSigned
	signErr    error
}

func newTestTeamGroupsSource() *testTeamGroupsSource {
	own := sidecarTeamOwnRoleKey("sales")
	person := func(id string, reason string) *sidecarTeamGroupPerson {
		return &sidecarTeamGroupPerson{memberId: id, email: id + "@team-test.example", group: testTeamGroupKey, groupName: "Sales", roleKey: own, reason: reason}
	}
	return &testTeamGroupsSource{testTeamSource: newTestTeamSource(), groups: &sidecarTeamGroupsRead{
		connected: true, syncOn: true, mayChange: true,
		groups: []*sidecarTeamGroup{
			{key: testTeamGroupKey, name: "Sales", source: SidecarTeamGroupBySync, personCount: 3, roleKey: own},
			{key: "group:it-ba9876543210@directory", name: "IT", source: SidecarTeamGroupBySync, personCount: 1},
		},
		roles: []*sidecarTeamGroupRole{
			{key: own, kind: SidecarTeamAccessOwn, name: "Sales desk", signed: true},
			{key: SidecarTeamRoleItAdmin, kind: SidecarTeamAccessBuiltIn, name: SidecarTeamRoleItAdmin},
		},
		waiting: []*sidecarTeamGroupPerson{person("ana", ""), person("ben", ""), person("cem", SidecarTeamGroupNoDevice)},
		leaving: []*sidecarTeamGroupPerson{person("dee", SidecarTeamGroupSignatures), person("eli", SidecarTeamGroupWaits)},
	}}
}

func (self *testTeamGroupsSource) directoryGroups(ctx context.Context) (*sidecarTeamGroupsRead, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.groupReads += 1
	return self.groups, self.groupsErr
}

func (self *testTeamGroupsSource) planGroups(ctx context.Context, asked *sidecarTeamGroupsAsked) (*sidecarTeamGroupsPlan, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.asked = append(self.asked, asked)
	if self.planOf != nil {
		return self.planOf(asked)
	}
	return &sidecarTeamGroupsPlan{people: asked.people, neededCount: 1, planned: asked}, nil
}

func (self *testTeamGroupsSource) signGroups(ctx context.Context, plan *sidecarTeamGroupsPlan, losesKeys bool) (*sidecarTeamGroupsSigned, error) {
	if err := self.held(ctx); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.signed, self.losesKeys = append(self.signed, plan), append(self.losesKeys, losesKeys)
	return &self.did, self.signErr
}

type testTeamGroupRolesListener func()

func (self testTeamGroupRolesListener) TeamGroupRolesChanged() {
	self()
}

type testTeamGroupRolesView struct {
	*SidecarTeamGroupRolesViewController
	app *sidecarTestApp[SidecarTeamGroupRolesSnapshot]
}

func openTestTeamGroupRolesView(t *testing.T, ownerCtx context.Context, source *testTeamGroupsSource) *testTeamGroupRolesView {
	t.Helper()
	self := &testTeamGroupRolesView{SidecarTeamGroupRolesViewController: newSidecarTeamGroupRolesViewController(ownerCtx, source, &testTeamMember{})}
	self.app = &sidecarTestApp[SidecarTeamGroupRolesSnapshot]{
		t: t, since: self.GetSnapshotSince, versionOf: func(snapshot *SidecarTeamGroupRolesSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(testTeamGroupRolesListener(self.app.changed))
	self.Start()
	sidecarViewSettle()
	return self
}

func (self *testTeamGroupRolesView) settled() *SidecarTeamGroupRolesSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

func testTeamGroupPersonNames(people *SidecarTeamGroupPersonList) string {
	shown := []string{}
	for i := range people.Len() {
		name, _, _ := strings.Cut(people.Get(i).Email, "@")
		shown = append(shown, name)
	}
	return strings.Join(shown, " ")
}

// An Owner and an Admin see and change it, and nobody else reads anything of it.
func TestSidecarTeamGroupRolesForEachRole(t *testing.T) {
	for _, role := range []string{
		SidecarTeamRoleOwner, SidecarTeamRoleAdmin, SidecarTeamRoleNetworkAdmin, SidecarTeamRoleItAdmin, SidecarTeamRoleBillingAdmin, SidecarTeamRoleAuditor,
		SidecarTeamRoleMember,
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamGroupsSource()
			source.now.standing.role = role
			view := openTestTeamGroupRolesView(t, ownerCtx, source)
			view.ChooseAll(true)
			view.OpenGive()
			snapshot := view.settled()
			if role == SidecarTeamRoleOwner || role == SidecarTeamRoleAdmin {
				if snapshot.Read.State != SidecarReadContent || snapshot.ChangeReasonId != "" || snapshot.Groups.Len() != 2 || snapshot.Change == nil {
					t.Fatalf("%s: %+v, %q, %+v", role, snapshot.Read, snapshot.ChangeReasonId, snapshot.Change)
				}
				return
			}
			if snapshot.Read.State != SidecarReadNotAllowed || snapshot.ChangeReasonId != SidecarTeamNotRole || snapshot.Groups.Len() != 0 || snapshot.Waiting.Len() != 0 ||
				snapshot.Change != nil || source.groupReads != 0 || len(source.asked) != 0 {
				t.Fatalf("%s sees %+v, %d reads", role, snapshot, source.groupReads)
			}
		})
	}
}

// Whoever loses the role while the page is open loses what it shows, and signs nothing more.
func TestSidecarTeamGroupRolesGoWithTheRole(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamGroupsSource()
		view := openTestTeamGroupRolesView(t, ownerCtx, source)
		view.ChooseAll(true)
		view.OpenGive()
		change := view.settled().Change
		source.read(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleMember })
		view.ConfirmChange(change.Id)
		snapshot := view.settled()
		if snapshot.Read.State != SidecarReadNotAllowed || snapshot.Groups.Len() != 0 || snapshot.Waiting.Len() != 0 || snapshot.Change != nil || len(source.signed) != 0 {
			t.Fatalf("still shows %+v, signed %d", snapshot, len(source.signed))
		}
	})
}

// Only who can be given the role is chosen, the sheet names exactly those, and one press signs it once.
func TestSidecarTeamGroupRolesGivesWhomItShows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamGroupsSource()
		view := openTestTeamGroupRolesView(t, ownerCtx, source)
		view.OpenGive()
		if snapshot := view.settled(); snapshot.Change != nil || snapshot.ChosenCount != 0 {
			t.Fatalf("somebody is chosen from the start: %+v", snapshot.Change)
		}
		view.ChooseAll(true)
		if snapshot := view.settled(); snapshot.ChosenCount != 2 || snapshot.Waiting.Get(2).Chosen {
			t.Fatalf("chose %d, with one who has no device: %t", snapshot.ChosenCount, snapshot.Waiting.Get(2).Chosen)
		}
		// the core does one of them first
		source.set(func(*testTeamSource) {
			source.planOf = func(asked *sidecarTeamGroupsAsked) (*sidecarTeamGroupsPlan, error) {
				return &sidecarTeamGroupsPlan{people: asked.people[:1], neededCount: 2, planned: asked}, nil
			}
			source.did.waits = true
		})
		view.OpenGive()
		change := view.settled().Change
		if change == nil || change.StateId != SidecarTeamStepConfirm || !change.CanSend || change.NeededCount != 2 || testTeamGroupPersonNames(change.People) != "ana" ||
			change.People.Get(0).Role.Name != "Sales desk" || len(source.signed) != 0 {
			t.Fatalf("the sheet is %+v, signed %d", change, len(source.signed))
		}
		view.ConfirmChange(change.Id + 1)
		if view.settled(); len(source.signed) != 0 {
			t.Fatal("signed another change than the one shown")
		}
		reads := source.groupReads
		view.ConfirmChange(change.Id)
		view.ConfirmChange(change.Id)
		if change = view.settled().Change; len(source.signed) != 1 || change.StateId != SidecarTeamStepDone || !change.Waits || source.groupReads == reads {
			t.Fatalf("signed %d, then %+v, %d reads", len(source.signed), change, source.groupReads-reads)
		}
	})
}

// A warning that asks for a yes keeps the change from being signed until the person gave it, and it names whom it is about.
func TestSidecarTeamGroupRolesAsksForAYes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamGroupsSource()
		source.did.pending = true
		source.planOf = func(asked *sidecarTeamGroupsAsked) (*sidecarTeamGroupsPlan, error) {
			return &sidecarTeamGroupsPlan{people: asked.people, neededCount: 1, planned: asked, access: &sidecarTeamAccess{}, warnings: []*sidecarTeamRulesPlanWarning{
				{id: SidecarTeamRulesWarnOutside, texts: []string{"group:sales"}}, {id: SidecarTeamRulesWarnAdmins, hard: true, memberIds: []string{"dee"}},
			}}, nil
		}
		view := openTestTeamGroupRolesView(t, ownerCtx, source)
		view.OpenTake(view.settled().Leaving.Get(0).Key)
		change := view.settled().Change
		if change == nil || change.CanSend || !change.NeedsUnderstood || change.Warnings.Len() != 2 || change.Warnings.Get(1).SubjectCount != 1 {
			t.Fatalf("the sheet is %+v", change)
		}
		view.ConfirmChange(change.Id)
		if view.settled(); len(source.signed) != 0 {
			t.Fatal("signed without the yes")
		}
		view.SetChangeUnderstood(change.Id, true)
		if change = view.settled().Change; !change.Understood || !change.CanSend {
			t.Fatalf("after the yes: %+v", change)
		}
		view.ConfirmChange(change.Id)
		if change = view.settled().Change; len(source.signed) != 1 || change.StateId != SidecarTeamStepDone || !change.Pending || change.Waits {
			t.Fatalf("signed %d, then %+v", len(source.signed), change)
		}
	})
}

// A choice of somebody who can't be given the role any more ends with the read that says so.
func TestSidecarTeamGroupRolesDropsAChoice(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamGroupsSource()
		view := openTestTeamGroupRolesView(t, ownerCtx, source)
		view.ChooseAll(true)
		view.settled()
		source.set(func(*testTeamSource) {
			next := *source.groups
			next.waiting = next.waiting[1:]
			source.groups = &next
		})
		view.Refresh()
		view.OpenGive()
		if snapshot := view.settled(); snapshot.ChosenCount != 1 || testTeamGroupPersonNames(snapshot.Waiting) != "ben cem" {
			t.Fatalf("%d chosen of %s", snapshot.ChosenCount, testTeamGroupPersonNames(snapshot.Waiting))
		}
	})
}

// A role is taken by hand only where no other change of the admins waits.
func TestSidecarTeamGroupRolesTakes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamGroupsSource()
		view := openTestTeamGroupRolesView(t, ownerCtx, source)
		leaving := view.settled().Leaving
		if !leaving.Get(0).CanTake || leaving.Get(1).CanTake {
			t.Fatalf("may take %t and %t", leaving.Get(0).CanTake, leaving.Get(1).CanTake)
		}
		view.OpenTake(leaving.Get(1).Key)
		if snapshot := view.settled(); snapshot.Change != nil {
			t.Fatalf("opened %+v over a change that waits", snapshot.Change)
		}
		view.OpenTake(leaving.Get(0).Key)
		if change := view.settled().Change; change == nil || change.ActId != SidecarTeamGroupTake || testTeamGroupPersonNames(change.People) != "dee" {
			t.Fatalf("opened %+v", change)
		}
	})
}

// The open group's choice follows, moves to another role and unfollows; the one it has asks nothing, unless its follow was never signed.
func TestSidecarTeamGroupRolesFollows(t *testing.T) {
	own := sidecarTeamOwnRoleKey("sales")
	for name, test := range map[string]struct {
		group  string
		choose string
		signed bool
		want   []string
	}{
		"another":         {testTeamGroupKey, SidecarTeamRoleItAdmin, true, []string{SidecarTeamGroupFollow, SidecarTeamRoleItAdmin}},
		"none":            {testTeamGroupKey, "", true, []string{SidecarTeamGroupUnfollow, own}},
		"the same":        {testTeamGroupKey, own, true, nil},
		"the same, again": {testTeamGroupKey, own, false, []string{SidecarTeamGroupFollow, own}},
		"none of none":    {"group:it-ba9876543210@directory", "", true, nil},
		"unknown role":    {testTeamGroupKey, SidecarTeamRoleOwner, true, nil},
		"no group open":   {"", SidecarTeamRoleItAdmin, true, nil},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamGroupsSource()
			source.groups.roles[0].signed = test.signed
			view := openTestTeamGroupRolesView(t, ownerCtx, source)
			view.OpenGroup(test.group)
			view.ChooseRole(test.choose)
			view.settled()
			got := []string(nil)
			for _, asked := range source.asked {
				if got = append(got, asked.act, asked.roleKey); asked.group != test.group {
					t.Errorf("%s: asked of %q", name, asked.group)
				}
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("%s: asked %q, want %q", name, got, test.want)
			}
		})
	}
}

// A refusal says why on the sheet, can't be sent, and the lists are read again. Without a connection nothing is offered.
func TestSidecarTeamGroupRolesRefused(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamGroupsSource()
		source.planOf = func(*sidecarTeamGroupsAsked) (*sidecarTeamGroupsPlan, error) {
			return nil, &sidecarTeamError{code: SidecarTeamErrorChanged}
		}
		view := openTestTeamGroupRolesView(t, ownerCtx, source)
		reads := source.groupReads
		view.ChooseAll(true)
		view.OpenGive()
		change := view.settled().Change
		if change == nil || change.StateId != SidecarTeamStepFailed || change.CanSend || change.ErrorId != SidecarTeamErrorChanged || source.groupReads == reads {
			t.Fatalf("the sheet is %+v, %d reads", change, source.groupReads-reads)
		}
		view.ConfirmChange(change.Id)
		view.CloseChange(change.Id)
		if snapshot := view.settled(); snapshot.Change != nil || len(source.signed) != 0 {
			t.Fatalf("still %+v, signed %d", snapshot.Change, len(source.signed))
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.offline = true }, false)
		view.OpenGive()
		if snapshot := view.settled(); snapshot.ChangeReasonId != SidecarTeamNotOffline || snapshot.Change != nil || snapshot.Leaving.Get(0).CanTake {
			t.Fatalf("offline it offers %q, %+v", snapshot.ChangeReasonId, snapshot.Change)
		}
	})
}

// The sign-in page's row counts who can be given a role now, for who may open the page behind it.
func TestSidecarTeamSignInCountsWhoWaits(t *testing.T) {
	for role, want := range map[string]struct {
		reason string
		count  int64
	}{
		SidecarTeamRoleOwner: {"", 2}, SidecarTeamRoleAdmin: {"", 2}, SidecarTeamRoleItAdmin: {SidecarTeamNotRole, 0},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			groups, signIn := newTestTeamGroupsSource(), newTestTeamSignInSource()
			signIn.now.standing.role = role
			groups.testTeamSource = signIn.testTeamSource
			view := newSidecarTeamSignInViewController(ownerCtx, &struct {
				*testTeamGroupsSource
				sidecarTeamSignInSource
			}{groups, signIn}, &testTeamMember{}, defaultSidecarTeamSignInSettings())
			view.Start()
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.GroupsReasonId != want.reason || snapshot.GroupsWaitingCount != want.count {
				t.Errorf("%s: %q, %d wait", role, snapshot.GroupsReasonId, snapshot.GroupsWaitingCount)
			}
		})
	}
}

// Following a group names who left it earlier and loses the role at once, apart from those who keep it, and says where only sign-ins tell the group.
func TestSidecarTeamGroupRolesFollowNamesWhoLoses(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamGroupsSource()
		source.planOf = func(asked *sidecarTeamGroupsAsked) (*sidecarTeamGroupsPlan, error) {
			return &sidecarTeamGroupsPlan{neededCount: 2, besideCount: 1, bySignIn: true, losing: source.groups.leaving, planned: asked}, nil
		}
		view := openTestTeamGroupRolesView(t, ownerCtx, source)
		view.OpenGroup(testTeamGroupKey)
		view.ChooseRole(SidecarTeamRoleItAdmin)
		change := view.settled().Change
		if change == nil || testTeamGroupPersonNames(change.Losing) != "dee eli" || change.BesideCount != 1 || !change.BySignIn || !change.CanSend || change.AsksLoseKeys {
			t.Fatalf("the sheet is %+v", change)
		}
	})
}

// What would be lost for good with a role needs a yes of its own, which the signature carries, and what is lost without one is only said.
func TestSidecarTeamGroupRolesAsksForLostKeys(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamGroupsSource()
		holds := true
		source.planOf = func(asked *sidecarTeamGroupsAsked) (*sidecarTeamGroupsPlan, error) {
			return &sidecarTeamGroupsPlan{people: asked.people, neededCount: 1, planned: asked, losses: sidecarInboxKeysLosses{{Holds: holds}}}, nil
		}
		view := openTestTeamGroupRolesView(t, ownerCtx, source)
		view.OpenTake(view.settled().Leaving.Get(0).Key)
		change := view.settled().Change
		if change == nil || change.CanSend || !change.AsksLoseKeys || change.LosesKeys || change.InboxKeys.Len() != 1 {
			t.Fatalf("the sheet is %+v", change)
		}
		view.ConfirmChange(change.Id)
		if view.settled(); len(source.signed) != 0 {
			t.Fatal("signed without the yes")
		}
		view.SetChangeLosesKeys(change.Id+1, true)
		if view.settled().Change.LosesKeys {
			t.Fatal("a yes to another question counted")
		}
		view.SetChangeLosesKeys(change.Id, true)
		view.settled()
		view.ConfirmChange(change.Id)
		if change = view.settled().Change; change.StateId != SidecarTeamStepDone || !slices.Equal(source.losesKeys, []bool{true}) {
			t.Fatalf("signed %v, then %+v", source.losesKeys, change)
		}
		view.CloseChange(change.Id)
		source.set(func(*testTeamSource) { holds = false })
		view.settled()
		view.OpenTake(view.settled().Leaving.Get(0).Key)
		if change = view.settled().Change; change == nil || !change.CanSend || change.AsksLoseKeys || change.InboxKeys.Len() != 1 {
			t.Fatalf("a loss that waits for nothing: %+v", change)
		}
	})
}
