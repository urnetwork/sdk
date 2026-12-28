//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_own_roles_test.go -- a Team's own roles through their page, their list
// and their group's page: what the draft holds and sends, what is signed apart from it,
// what nobody can give, and what a large role costs.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

const testTeamOwnRoleId = "0191a0b0-0000-7000-8000-000000000001"

// What the rights' half of a fake Team was asked.
type testTeamRightsWriter struct {
	planned  []*sidecarTeamRightsAsked
	signed   []string
	turnedOn []string
	planOf   func(asked *sidecarTeamRightsAsked) (*sidecarTeamRightsPlan, error)
	signErr  error
}

func (self *testTeamRightsWriter) planRights(ctx context.Context, asked *sidecarTeamRightsAsked) (*sidecarTeamRightsPlan, error) {
	self.planned = append(self.planned, asked)
	if self.planOf != nil {
		return self.planOf(asked)
	}
	return &sidecarTeamRightsPlan{
		digest: "rights", after: asked.rights, signaturesNeeded: 2, needsOwner: slices.Contains(asked.rights, SidecarTeamRightBilling),
		people: []*sidecarTeamRightsMoved{{memberId: "member-ben", gains: asked.rights}},
	}, nil
}

func (self *testTeamRightsWriter) signRights(ctx context.Context, asked *sidecarTeamRightsAsked, digest string) (*sidecarTeamSigned, error) {
	if self.signErr != nil {
		return nil, self.signErr
	}
	self.signed = append(self.signed, digest)
	return &sidecarTeamSigned{signature: SidecarTeamSignatureProposed, endsMillis: 1_700_000_500_000}, nil
}

func (self *testTeamRightsWriter) planRolesOn(ctx context.Context) (*sidecarTeamRolesOnPlan, error) {
	return &sidecarTeamRolesOnPlan{digest: "on", deviceIds: []string{"device-ben"}, deviceCount: 1}, nil
}

func (self *testTeamRightsWriter) turnRolesOn(ctx context.Context, digest string) error {
	self.turnedOn = append(self.turnedOn, digest)
	return nil
}

// The Team of newTestTeamRulesSource with own roles on, and one of them: Night shift,
// for people and devices, made of group:ops and a tag without devices.
func newTestTeamOwnRolesSource() *testTeamAccessSource {
	source := newTestTeamRulesSource()
	policy := source.policy
	policy.roles = append(policy.roles, &sidecarTeamAccessRole{key: "tag:night", kind: SidecarTeamAccessTag, name: "night", owners: []string{"autogroup:admin"}})
	policy.ownRoles = []*sidecarTeamOwnRole{
		{id: testTeamOwnRoleId, name: "Night shift", group: "group:ops", tag: "tag:night", addressRange: "16.0/24"},
		{builtIn: SidecarTeamRoleOwner, addressRange: "1.0/24"},
	}
	policy.ownRolesOn = true
	policy.mayGive = []string{SidecarTeamRightRead, SidecarTeamRightPolicy, SidecarTeamRightDevices, SidecarTeamRightPeople, SidecarTeamRightBilling}
	policy.notSignable = []string{SidecarTeamRightBilling}
	return source
}

type testTeamRoleEditListener func()

func (self testTeamRoleEditListener) TeamRoleEditChanged() {
	self()
}

func openTestTeamRoleEditView(t *testing.T, ownerCtx context.Context, source *testTeamAccessSource, rights *testTeamRightsWriter) *SidecarTeamRoleEditViewController {
	t.Helper()
	view := newSidecarTeamRoleEditViewController(ownerCtx, source, source, rights, &testTeamMember{}, &source.drafts)
	view.AddListener(testTeamRoleEditListener(func() {}))
	view.Start()
	sidecarViewSettle()
	return view
}

func testTeamRights(snapshot *SidecarTeamRoleEditSnapshot) []string {
	rights := []string{}
	for _, right := range snapshot.Rights.getAll() {
		rights = append(rights, fmt.Sprintf("%s %t %t %s", right.RightId, right.On, right.Chosen, right.ReasonId))
	}
	return rights
}

// The list has the Team's own roles first, then the built-in ones, then what no role is
// made of, each with its range.
func TestSidecarTeamOwnRolesAreListedFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamOwnRolesSource()
		source.policy.rights = []*sidecarTeamRoleRights{{roleId: testTeamOwnRoleId, rights: []string{SidecarTeamRightRead}}}
		view := openTestTeamRolesView(t, ownerCtx, source)
		view.OpenRole(sidecarTeamOwnRoleKey(testTeamOwnRoleId))
		sidecarViewSettle()
		rows := []string{}
		for _, row := range view.roles.rows {
			rows = append(rows, row.Key+" "+row.RangeId)
		}
		want := []string{"own:" + testTeamOwnRoleId + " range", "built_in:owner range", "built_in:auditor not_set_up", "group:design not_set_up", "tag:db not_set_up"}
		if !slices.Equal(rows, want) {
			t.Errorf("the roles are %q, want %q", rows, want)
		}
		if own := view.roles.rows[0]; own.Name != "Night shift" || own.Range != "100.80.16.0/24" || own.RangeSize != 256 || own.RangeTaken != 0 {
			t.Errorf("the own role is %+v", own)
		}
		if owner := view.roles.rows[1]; owner.RangeTaken != 3 {
			t.Errorf("%d addresses of 100.80.1.0/24 are taken", owner.RangeTaken)
		}
		if role := view.GetSnapshot().Role; role.Row == nil || !slices.Equal(role.Manages.getAll(), []string{SidecarTeamRightRead}) {
			t.Errorf("the role's page is %+v", role)
		}
		if len(view.holders.rows) != 1 || view.holders.rows[0].MemberId != "member-ben" {
			t.Errorf("the holders are %+v", view.holders.rows)
		}
	})
}

// A new role that was asked for before the policy was read, on a page that the person
// left again, begins nowhere.
func TestSidecarTeamNewRoleIsDroppedWithItsPage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamOwnRolesSource()
		view := newSidecarTeamRoleEditViewController(ownerCtx, source, source, &testTeamRightsWriter{}, &testTeamMember{}, &source.drafts)
		view.NewRole()
		view.LeaveRole()
		sidecarViewSettle()
		view.Start()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadContent || snapshot.Role != nil || snapshot.Draft.EditCount != 0 {
			t.Errorf("after the page was left: %+v, the draft %+v", snapshot.Role, snapshot.Draft)
		}
	})
}

// A new role with its people is one change with the rules': it is sent with the id that
// was drawn for it, a group and a tag of its own, and its people in that group.
func TestSidecarTeamNewRoleIsPartOfTheDraft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamOwnRolesSource()
		view := openTestTeamRoleEditView(t, ownerCtx, source, &testTeamRightsWriter{})
		list := openTestTeamRolesView(t, ownerCtx, source)
		view.NewRole()
		sidecarViewSettle()
		role := view.GetSnapshot().Role
		if role == nil || !role.NewMark || !role.ForPeople || role.ForDevices || role.NameErrorId != SidecarTeamRoleNameEmpty || view.GetSnapshot().Draft.ReviewReasonId != SidecarTeamRulesRoleName {
			t.Fatalf("a new role is %+v, the draft %+v", role, view.GetSnapshot().Draft)
		}
		view.Review()
		view.SetName("Ops")
		view.SetForDevices(true)
		view.SetRangeSize(1024)
		view.SetRangeSize(1000)
		people := openTestTeamGroupView(t, ownerCtx, source, role.Key)
		people.AddPerson("ivy@fleet.example")
		sidecarViewSettle()
		if snapshot := people.GetSnapshot(); !slices.Equal(testTeamGroupPeople(snapshot), []string{"ivy@fleet.example added"}) || snapshot.Role.Name != "Ops" || snapshot.Rows.Get(0).AddressId != "" {
			t.Errorf("its people are %q of %+v", testTeamGroupPeople(snapshot), snapshot.Role)
		}
		if row := list.roles.rows[1]; row.Key != role.Key || row.MarkId != SidecarTeamRulesMarkAdded || row.Name != "Ops" {
			t.Errorf("the list has %+v", row)
		}
		if len(source.planned) != 0 {
			t.Fatal("a role without a name was reviewed")
		}
		view.Review()
		sidecarViewSettle()
		if len(source.planned) != 1 || len(source.planned[0].edits) != 2 {
			t.Fatalf("planned %+v", source.planned)
		}
		add, person := source.planned[0].edits[0], source.planned[0].edits[1]
		// the group that the Team has under that name isn't taken for it
		if want := (sidecarTeamOwnRole{id: strings.TrimPrefix(role.Key, "own:"), name: "Ops", group: "group:ops-2", tag: "tag:ops-2", addressRange: "/22"}); add.act != sidecarTeamRulesEditRoleAdd || *add.own != want {
			t.Errorf("sent %q of %+v, want %+v", add.act, add.own, want)
		}
		if person.act != sidecarTeamRulesEditPersonAdd || person.group != "group:ops-2" || person.email != "ivy@fleet.example" {
			t.Errorf("sent %+v", person)
		}
	})
}

// A role keeps its group, tag and range under a new name; a name that is taken, too long
// or has a sign that turns text around isn't sent; the last of people and devices stays;
// and what takes itself back leaves no draft.
func TestSidecarTeamRoleChanges(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamOwnRolesSource()
		view := openTestTeamRoleEditView(t, ownerCtx, source, &testTeamRightsWriter{})
		view.OpenRole(sidecarTeamOwnRoleKey(testTeamOwnRoleId))
		for name, want := range map[string]string{
			"owner": SidecarTeamRoleNameTaken, "Network Admin": SidecarTeamRoleNameTaken, "  ": SidecarTeamRoleNameEmpty,
			strings.Repeat("a", 257): SidecarTeamRoleNameTooLong, "ops\u202egnp": SidecarTeamRoleNameNotAllowed, "Nachtschicht \u00e4": "",
		} {
			view.SetName(name)
			sidecarViewSettle()
			if role := view.GetSnapshot().Role; role.NameErrorId != want {
				t.Errorf("the name %q is %q, want %q", name, role.NameErrorId, want)
			}
		}
		view.SetName("Late shift")
		view.SetForDevices(false)
		view.SetForPeople(false)
		view.Review()
		sidecarViewSettle()
		if role := view.GetSnapshot().Role; !role.ForPeople || role.ForDevices || role.NewMark || role.MarkId != SidecarTeamRulesMarkChanged {
			t.Errorf("the role is %+v", role)
		}
		if want := (sidecarTeamOwnRole{id: testTeamOwnRoleId, name: "Late shift", group: "group:ops", addressRange: "16.0/24"}); len(source.planned) != 1 || *source.planned[0].edits[0].own != want {
			t.Errorf("sent %+v, want %+v", source.planned, want)
		}
		if follows := view.GetSnapshot().Role.FollowsGroup; follows != "" {
			t.Errorf("it follows no group, and shows %q", follows)
		}
		view.CloseChange(view.GetSnapshot().Change.Id)
		view.SetForDevices(true)
		view.SetName("Night shift")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Draft.EditCount != 0 || snapshot.Role.MarkId != "" {
			t.Errorf("there and back the draft is %+v", snapshot.Draft)
		}
		view.RemoveRole()
		sidecarViewSettle()
		if role := view.GetSnapshot().Role; role == nil || role.MarkId != SidecarTeamRulesMarkRemoved {
			t.Errorf("a removed role is %+v", role)
		}
		view.RestoreRole()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Draft.EditCount != 0 {
			t.Errorf("restored: %+v", snapshot.Draft)
		}
	})
}

// A role that follows a group at the sign-in provider shows it by the provider's name, and keeps following it as its name
// changes.
func TestSidecarTeamRoleShowsTheGroupItFollows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamOwnRolesSource()
		source.policy.ownRoles[0].directory, source.policy.ownRoles[0].follows = "group:night-crew@team-test.example", "night-crew"
		view := openTestTeamRoleEditView(t, ownerCtx, source, &testTeamRightsWriter{})
		view.OpenRole(sidecarTeamOwnRoleKey(testTeamOwnRoleId))
		view.SetName("Late shift")
		view.Review()
		sidecarViewSettle()
		if role := view.GetSnapshot().Role; role.FollowsGroup != "night-crew" {
			t.Errorf("the role is %+v", role)
		}
		if len(source.planned) != 1 || source.planned[0].edits[0].own.directory != "group:night-crew@team-test.example" {
			t.Errorf("sent %+v", source.planned)
		}
	})
}

// Somebody else takes a role out that the draft changes: that is a conflict, which stands
// until the person takes their change back. A role with rights isn't removed, and leaving
// a new role without a name drops it.
func TestSidecarTeamRoleConflictsAndLeaving(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamOwnRolesSource()
		source.policy.rights = []*sidecarTeamRoleRights{{roleId: testTeamOwnRoleId, rights: []string{SidecarTeamRightRead}, memberIds: []string{"member-ben"}}}
		view := openTestTeamRoleEditView(t, ownerCtx, source, &testTeamRightsWriter{})
		view.OpenRole(sidecarTeamOwnRoleKey(testTeamOwnRoleId))
		view.RemoveRole()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.ErrorId != SidecarTeamRoleHasRights || snapshot.Draft.EditCount != 0 {
			t.Errorf("a role with rights: %q, %+v", snapshot.ErrorId, snapshot.Draft)
		}
		view.SetName("Late shift")
		source.save(func(policy *sidecarTeamAccess) { policy.ownRoles = policy.ownRoles[1:] })
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Role == nil || snapshot.Role.MarkId != SidecarTeamRulesMarkConflict || snapshot.Draft.ConflictCount != 1 || snapshot.Draft.ReviewReasonId != SidecarTeamRulesMarkConflict {
			t.Errorf("a role that is gone: %+v, %+v", snapshot.Role, snapshot.Draft)
		}
		view.RestoreRole()
		view.NewRole()
		view.LeaveRole()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Role != nil || snapshot.Draft.EditCount != 0 {
			t.Errorf("after leaving: %+v, %+v", snapshot.Role, snapshot.Draft)
		}
		view.NewRole()
		view.Close()
		sidecarViewSettle()
		if count := openTestTeamRoleEditView(t, ownerCtx, source, &testTeamRightsWriter{}).GetSnapshot().Draft.EditCount; count != 0 {
			t.Errorf("a closed page left %d edits", count)
		}
	})
}

// Every right is shown, and one that can't be given says why. A right brings read with
// it. The change names the people by the server's addresses, says who still has to sign,
// and is signed once by its plan.
func TestSidecarTeamRightsAreSignedApart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source, rights := newTestTeamOwnRolesSource(), &testTeamRightsWriter{}
		view := openTestTeamRoleEditView(t, ownerCtx, source, rights)
		view.OpenRole(sidecarTeamOwnRoleKey(testTeamOwnRoleId))
		view.OpenRightsChange()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.RightsMoved || snapshot.RightsChange != nil {
			t.Error("nothing was set, and there is a change")
		}
		view.SetRight(SidecarTeamRightDevices, true)
		view.SetRight(SidecarTeamRightKeys, true)
		view.SetRight(SidecarTeamRightBilling, true)
		view.SetRight(SidecarTeamRightRead, false)
		sidecarViewSettle()
		if view.GetSnapshot().RightsMoved {
			t.Error("rights for nobody are a change")
		}
		view.SetRightHolder("member-ben", true)
		view.SetRightHolder("member-ivy", true)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		want := []string{"read false true needs_read", "policy false false ", "devices false true ", "people false false ", "keys false false not_yours", "billing false false too_few"}
		if got := testTeamRights(snapshot); !slices.Equal(got, want) {
			t.Fatalf("the rights are %q, want %q", got, want)
		}
		if snapshot.RightHolders.Len() != 1 || !snapshot.RightHolders.Get(0).Chosen || !snapshot.RightsMoved || snapshot.Draft.EditCount != 0 {
			t.Fatalf("the people are %+v, the draft %+v", snapshot.RightHolders.getAll(), snapshot.Draft)
		}
		view.OpenRightsChange()
		sidecarViewSettle()
		change := view.GetSnapshot().RightsChange
		if change == nil || change.StateId != SidecarTeamStepConfirm || change.SignaturesNeeded != 2 || change.NeedsOwner || change.People.Len() != 1 {
			t.Fatalf("the change is %+v", change)
		}
		if person := change.People.Get(0); person.Email != "ben@fleet.example" || person.AddressId != "" || person.Devices.Len() != 1 || !slices.Equal(person.Gains.getAll(), []string{"read", "devices"}) {
			t.Errorf("the person is %+v", person)
		}
		if asked := rights.planned[0]; asked.roleId != testTeamOwnRoleId || asked.addresses["member-ben"] != "ben@fleet.example" || !slices.Equal(asked.memberIds, []string{"member-ben"}) {
			t.Errorf("asked %+v", asked)
		}
		view.ConfirmRightsChange(change.Id)
		view.ConfirmRightsChange(change.Id)
		sidecarViewSettle()
		if change = view.GetSnapshot().RightsChange; !slices.Equal(rights.signed, []string{"rights"}) || change.StateId != SidecarTeamStepDone || change.SignatureId != SidecarTeamSignatureProposed || change.EndsMillis == 0 {
			t.Errorf("signed %q: %+v", rights.signed, change)
		}
	})
}

// A colleague's address on another membership gets no right. Somebody who left the role
// is shown with the rights that they still have, and can lose them. Without an Owner's or
// Admin's role, and for a role in the draft alone, nothing can be set.
func TestSidecarTeamRightsNobodyGets(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source, rights := newTestTeamOwnRolesSource(), &testTeamRightsWriter{}
		source.policy.emails["member-ben"] = "someone.else@fleet.example"
		source.policy.rights = []*sidecarTeamRoleRights{{roleId: testTeamOwnRoleId, rights: []string{SidecarTeamRightRead}, memberIds: []string{testTeamMemberId}}}
		view := openTestTeamRoleEditView(t, ownerCtx, source, rights)
		view.OpenRole(sidecarTeamOwnRoleKey(testTeamOwnRoleId))
		view.SetRightHolder("member-ben", true)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.ErrorId != SidecarTeamErrorAddressUnconfirmed || snapshot.RightsMoved || snapshot.RightHolders.Len() != 2 {
			t.Fatalf("a borrowed address: %q, %+v", snapshot.ErrorId, snapshot.RightHolders.getAll())
		}
		if left := snapshot.RightHolders.Get(0); left.MemberId != testTeamMemberId || left.InRole || !left.On || left.HasAccessOnly {
			t.Errorf("who left the role is %+v", left)
		}
		if borrowed := snapshot.RightHolders.Get(1); borrowed.AddressId != SidecarTeamAddressUnconfirmed || !borrowed.HasAccessOnly {
			t.Errorf("the borrowed address is %+v", borrowed)
		}
		view.SetRightHolder(testTeamMemberId, false)
		sidecarViewSettle()
		view.OpenRightsChange()
		sidecarViewSettle()
		if !view.GetSnapshot().RightsMoved || len(rights.planned) != 1 || len(rights.planned[0].rights) != 0 || len(rights.planned[0].memberIds) != 0 {
			t.Errorf("who left the role loses its rights by %+v", rights.planned)
		}
		view.NewRole()
		sidecarViewSettle()
		if right := view.GetSnapshot().Rights.Get(0); right.ReasonId != SidecarTeamRightNotSaved {
			t.Errorf("a right of a role in the draft: %+v", right)
		}
		view.OpenRole(sidecarTeamOwnRoleKey(testTeamOwnRoleId))
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleNetworkAdmin }, false)
		view.SetRight(SidecarTeamRightPolicy, true)
		sidecarViewSettle()
		if right := view.GetSnapshot().Rights.Get(1); right.ReasonId != SidecarTeamRightNoAdmin || right.Chosen {
			t.Errorf("a right for a Network admin: %+v", right)
		}
	})
}

// The first own role asks for the feature first, and begins once it is on. A refused
// unlock says so.
func TestSidecarTeamFirstRoleTurnsThemOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source, rights := newTestTeamOwnRolesSource(), &testTeamRightsWriter{}
		source.policy.ownRolesOn = false
		view := openTestTeamRoleEditView(t, ownerCtx, source, rights)
		view.NewRole()
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Role != nil || snapshot.TurnOn == nil || snapshot.TurnOn.StateId != SidecarTeamStepConfirm || snapshot.TurnOn.DeviceCount != 1 || snapshot.TurnOn.Devices.Get(0).DeviceName != "Ben's phone" {
			t.Fatalf("the first role: %+v, %+v", snapshot.Role, snapshot.TurnOn)
		}
		view.CancelTurnOn(snapshot.TurnOn.Id)
		view.ConfirmTurnOn(snapshot.TurnOn.Id)
		sidecarViewSettle()
		if snapshot = view.GetSnapshot(); snapshot.TurnOn != nil || snapshot.Draft.EditCount != 0 || len(rights.turnedOn) != 0 {
			t.Fatalf("canceled: %+v, turned on %q", snapshot.TurnOn, rights.turnedOn)
		}
		view.NewRole()
		sidecarViewSettle()
		view.ConfirmTurnOn(view.GetSnapshot().TurnOn.Id)
		sidecarViewSettle()
		if snapshot = view.GetSnapshot(); !slices.Equal(rights.turnedOn, []string{"on"}) || snapshot.TurnOn.StateId != SidecarTeamStepDone || snapshot.Role == nil || !snapshot.Role.NewMark {
			t.Errorf("turned on %q: %+v, %+v", rights.turnedOn, snapshot.TurnOn, snapshot.Role)
		}

		source.save(func(policy *sidecarTeamAccess) { policy.ownRolesOn = true })
		sidecarViewSettle()
		rights.signErr = &sidecarTeamError{code: SidecarTeamErrorPresence, presenceId: "canceled"}
		view.OpenRole(sidecarTeamOwnRoleKey(testTeamOwnRoleId))
		view.SetRight(SidecarTeamRightPolicy, true)
		view.SetRightHolder("member-ben", true)
		view.OpenRightsChange()
		sidecarViewSettle()
		view.ConfirmRightsChange(view.GetSnapshot().RightsChange.Id)
		sidecarViewSettle()
		if change := view.GetSnapshot().RightsChange; change.StateId != SidecarTeamStepFailed || change.ErrorId != SidecarTeamErrorPresence || change.PresenceId != "canceled" || !view.GetSnapshot().RightsMoved {
			t.Errorf("a refused unlock: %+v", change)
		}
	})
}

// A role of a thousand people shows as many as the log takes, those with the rights
// first, and a right that is set reads nothing again.
func TestSidecarTeamRoleOfAThousandPeople(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source, rights := newTestTeamOwnRolesSource(), &testTeamRightsWriter{}
		group := source.policy.roles[slices.IndexFunc(source.policy.roles, func(role *sidecarTeamAccessRole) bool { return role.key == "group:ops" })]
		for i := range 1200 {
			memberId, email := fmt.Sprintf("member-%04d", i), fmt.Sprintf("person-%04d@fleet.example", i)
			source.policy.emails[memberId] = email
			group.people = append(group.people, &sidecarTeamAccessPerson{memberId: memberId, email: email, inTeam: true, inForce: true})
		}
		source.policy.rights = []*sidecarTeamRoleRights{{roleId: testTeamOwnRoleId, rights: []string{SidecarTeamRightRead}, memberIds: []string{"member-1199"}}}
		view := openTestTeamRoleEditView(t, ownerCtx, source, rights)
		view.OpenRole(sidecarTeamOwnRoleKey(testTeamOwnRoleId))
		sidecarViewSettle()
		reads, version := source.readCount, view.GetSnapshot().Version
		view.SetRight(SidecarTeamRightPolicy, true)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.RightHolders.Len() != sidecarTeamRightHolderCount || snapshot.RightHolders.Get(0).MemberId != "member-1199" {
			t.Errorf("%d people are shown", snapshot.RightHolders.Len())
		}
		if source.readCount != reads || snapshot.Version != version+1 || len(rights.planned) != 0 {
			t.Errorf("a right that was set cost %d reads, %d versions and %d plans", source.readCount-reads, snapshot.Version-version, len(rights.planned))
		}
	})
}

// The core's roles, rights and waiting changes in the pages' own values, and a draft's
// edits as the core takes them: a role goes whole and by its id, one that is taken out by
// its id alone, and a question names it by the core's key.
func TestSidecarTeamOwnRolesOfTheCore(t *testing.T) {
	roleId, memberId := teamTestSidecarId(t, testTeamOwnRoleId), teamTestSidecarId(t, teamTestOtherMemberId)
	access := sidecarTeamAccessOf(&sidecar.TeamAccess{
		OwnRolesOn: true, MayGiveRights: []string{"read", "policy"}, RightsNotSignable: []string{"billing"},
		OwnRoles: []*sidecar.AclOwnRole{
			{Id: roleId, Name: "Night shift", Group: "group:ops", Tag: "tag:night", Range: "16.0/24", Directory: "group:ops@team-test.example"},
			nil, {BuiltIn: "admin", Range: "24.0/24"},
		},
		RoleRights: []*sidecar.TeamAccessRoleRights{nil, {RoleId: roleId, Rights: []string{"read"}, MemberIds: []sidecar.Id{memberId}}},
		// the core's own row of the role, which the page makes from its group and tag
		Roles: []*sidecar.TeamAccessRole{{Key: "role:" + testTeamOwnRoleId, Kind: "own", Name: "Night shift"}},
		Proposals: []*sidecar.TeamAccessProposal{{
			ProposalId: "ab", Change: SidecarTeamChangeRoleRights, Shown: true, MaySign: true, Digest: "cd", RoleId: &roleId, RightsBefore: []string{"read"},
			RightsAfter: []string{"read", "policy"}, People: []*sidecar.TeamAccessRightsChange{{MemberId: memberId, Gains: []string{"policy"}}, nil},
		}, {ProposalId: "ef", Change: SidecarTeamChangeRoleRights, Shown: true, NoDevice: true}, {ProposalId: "gh", Change: SidecarTeamChangeRoles, Shown: true, OwnerFirst: true}},
	})
	want := sidecarTeamOwnRole{id: testTeamOwnRoleId, name: "Night shift", group: "group:ops", tag: "tag:night", addressRange: "16.0/24", directory: "group:ops@team-test.example", follows: "ops"}
	if len(access.ownRoles) != 2 || *access.ownRoles[0] != want || access.ownRoles[1].builtIn != SidecarTeamRoleAdmin || access.ownRoles[1].addressRange != "24.0/24" || len(access.roles) != 0 {
		t.Errorf("the roles are %+v and %+v", access.ownRoles, access.roles)
	}
	if !access.ownRolesOn || len(access.rights) != 1 || access.rights[0].roleId != testTeamOwnRoleId || !slices.Equal(access.rights[0].memberIds, []string{teamTestOtherMemberId}) ||
		!slices.Equal(access.mayGive, []string{"read", "policy"}) || !slices.Equal(access.notSignable, []string{"billing"}) {
		t.Errorf("the rights are %+v, may give %q, not signable %q", access.rights, access.mayGive, access.notSignable)
	}
	waiting := access.proposals[0]
	if waiting.ownRoleId != testTeamOwnRoleId || len(waiting.rightsMoved) != 1 || !slices.Equal(waiting.memberIds(), []string{teamTestOtherMemberId}) || waiting.notSignable(true) != "" {
		t.Errorf("the waiting change is %+v, %q", waiting, waiting.notSignable(true))
	}
	if reason := access.proposals[2].notSignable(true); reason != SidecarTeamChangeOwnerFirst {
		t.Errorf("a change that an Owner signs first: %q", reason)
	}

	own := want
	editing, err := sidecarTeamRulesEditingOf([]*sidecarTeamRulesEdit{
		{act: sidecarTeamRulesEditRoleAdd, own: &own}, {act: sidecarTeamRulesEditRoleSet, own: &own}, {act: sidecarTeamRulesEditRoleRemove, own: &own},
		{act: sidecarTeamRulesEditPersonAdd, group: "group:ops", email: "priya@team-test.example"},
	}, map[string]string{"priya@team-test.example": teamTestOtherMemberId})
	if err != nil || len(editing.Edits) != 4 {
		t.Fatalf("the edits are %+v, %v", editing, err)
	}
	for i, act := range []string{sidecar.AclPolicyEditRoleAdd, sidecar.AclPolicyEditRoleSet, sidecar.AclPolicyEditRoleRemove} {
		edit := editing.Edits[i]
		if edit.Act != act || edit.RoleId == nil || *edit.RoleId != roleId || (edit.Role == nil) != (act == sidecar.AclPolicyEditRoleRemove) {
			t.Errorf("the edit %d is %+v", i, edit)
		}
		if edit.Role != nil && *edit.Role != (sidecar.AclOwnRole{Id: roleId, Name: "Night shift", Group: "group:ops", Tag: "tag:night", Range: "16.0/24", Directory: "group:ops@team-test.example"}) {
			t.Errorf("the role of edit %d is %+v", i, edit.Role)
		}
	}
	if edit := editing.Edits[3]; edit.Act != sidecar.AclPolicyEditPersonAdd || edit.RoleId != nil || edit.Role != nil {
		t.Errorf("a person's edit is %+v", edit)
	}
	if _, err := sidecarTeamRulesEditingOf([]*sidecarTeamRulesEdit{{act: sidecarTeamRulesEditRoleAdd, own: &sidecarTeamOwnRole{id: "no id"}}}, nil); err == nil {
		t.Error("a role without an id was sent")
	}
	if own, group := sidecarTeamCoreRoleKey(sidecarTeamOwnRoleKey(testTeamOwnRoleId)), sidecarTeamCoreRoleKey("group:ops"); own != "role:"+testTeamOwnRoleId || group != "group:ops" {
		t.Errorf("the questions' keys are %q and %q", own, group)
	}
}
