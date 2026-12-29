//go:build !ios_extension

package sdk

// sidecar_team_roles_view_controller_test.go -- the roles' pages over a policy a
// test sets: who sees it, what stays of it offline, and that a policy that can't be
// told is never shown as one with nothing in it.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// A policy, over a Team.
type testTeamAccessSource struct {
	*testTeamSource
	policy    *sidecarTeamAccess
	policyErr error
	readCount int

	questions []sidecarTeamAccessQuestion
	answerOf  func(question *sidecarTeamAccessQuestion) (*sidecarTeamAccessAnswer, error)

	planOf func(on bool) (*sidecarTeamRulesPlan, error)
	// the digests of the plans that were saved, and what a save answers
	saved   []string
	saveErr error
	// the edits that were planned, and what a plan answers, nil for one to confirm
	planned     []*testTeamRulesPlanned
	rulesPlanOf func(edits []*sidecarTeamRulesEdit) (*sidecarTeamRulesPlan, error)
	// what the pages over this source share
	drafts sidecarTeamRulesDrafts

	// what was signed of the changes that wait (sidecar_team_sign_test.go)
	signed  []string
	signDid *sidecarTeamSigned
	signErr error

	// the versions that were seen, and what seeing answers
	seen   []uint64
	seeErr error
}

type testTeamRulesPlanned struct {
	edits   []*sidecarTeamRulesEdit
	members map[string]string
}

// The core's own word for what a rule takes, which asks nobody.
var testTeamRuleWriter = &sidecarTeamCoreSource{}

func (self *testTeamAccessSource) planOwnSessions(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	if err := self.held(ctx); err != nil {
		return nil, err
	}
	return self.planOf(on)
}

func (self *testTeamAccessSource) saveOwnSessions(ctx context.Context, on bool, digest string) error {
	if err := self.held(ctx); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.saveErr == nil {
		self.saved = append(self.saved, digest)
	}
	return self.saveErr
}

func (self *testTeamAccessSource) planComputerUnlock(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	return self.planOwnSessions(ctx, on)
}

func (self *testTeamAccessSource) saveComputerUnlock(ctx context.Context, on bool, digest string) error {
	return self.saveOwnSessions(ctx, on, digest)
}

// Forgets the rules taken up to version, as a core does.
func (self *testTeamAccessSource) seeRulesTaken(ctx context.Context, version uint64) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.seen = append(self.seen, version)
	if self.seeErr == nil && self.policy != nil {
		policy := *self.policy
		policy.rulesTaken = slices.DeleteFunc(slices.Clone(policy.rulesTaken), func(taken *sidecarTeamRulesTaken) bool { return taken.version <= version })
		self.policy = &policy
	}
	return self.seeErr
}

func (self *testTeamAccessSource) planRules(ctx context.Context, edits []*sidecarTeamRulesEdit, members map[string]string) (*sidecarTeamRulesPlan, error) {
	if err := self.held(ctx); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.planned = append(self.planned, &testTeamRulesPlanned{edits: edits, members: members})
	if self.rulesPlanOf == nil {
		return &sidecarTeamRulesPlan{digest: "rules"}, nil
	}
	return self.rulesPlanOf(edits)
}

func (self *testTeamAccessSource) saveRules(ctx context.Context, edits []*sidecarTeamRulesEdit, members map[string]string, digest string) error {
	return self.saveOwnSessions(ctx, false, digest)
}

func (self *testTeamAccessSource) ruleWords(kind string, fieldId string) []string {
	return testTeamRuleWriter.ruleWords(kind, fieldId)
}

func (self *testTeamAccessSource) rulePart(kind string, fieldId string, text string) (string, *SidecarTeamRuleProblem) {
	return testTeamRuleWriter.rulePart(kind, fieldId, text)
}

func (self *testTeamAccessSource) checkRule(kind string, fields *sidecarTeamRuleFields) *SidecarTeamRuleProblem {
	return testTeamRuleWriter.checkRule(kind, fields)
}

func (self *testTeamAccessSource) access(ctx context.Context) (*sidecarTeamAccess, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.readCount += 1
	if self.policyErr != nil {
		return nil, self.policyErr
	}
	return self.policy, nil
}

func (self *testTeamAccessSource) check(ctx context.Context, question *sidecarTeamAccessQuestion) (*sidecarTeamAccessAnswer, error) {
	self.stateLock.Lock()
	self.questions = append(self.questions, *question)
	answerOf := self.answerOf
	self.stateLock.Unlock()
	if err := self.held(ctx); err != nil {
		return nil, err
	}
	return answerOf(question)
}

// Has the config hold the policy that change makes of the one before.
func (self *testTeamAccessSource) save(change func(policy *sidecarTeamAccess)) {
	self.set(func(source *testTeamSource) {
		policy := *self.policy
		policy.stateNumber += 1
		policy.timeMillis += 1000
		change(&policy)
		self.policy = &policy
	})
	self.move(nil, false)
}

// Two groups, one of them a directory's, a tag, four rules, and one waiting change.
func newTestTeamAccessSource() *testTeamAccessSource {
	return &testTeamAccessSource{
		testTeamSource: newTestTeamSource(),
		policy: &sidecarTeamAccess{
			stateNumber: 40, timeMillis: 1_700_000_000_000, hasDocument: true, signaturesNeeded: 2, adminCount: 3,
			emails:    map[string]string{"member-ben": "ben@fleet.example"},
			addresses: &SidecarTeamAddresses{Block: "100.80.0.0/16", Services: "100.80.0.0/24", DeviceLimit: 65278, TakenCount: 4},
			roles: []*sidecarTeamAccessRole{
				{key: "built_in:owner", kind: SidecarTeamAccessBuiltIn, name: SidecarTeamRoleOwner, reach: []int{0, 1},
					people: []*sidecarTeamAccessPerson{{memberId: testTeamMemberId, email: "ana@fleet.example", inTeam: true, inForce: true}}},
				{key: "built_in:auditor", kind: SidecarTeamAccessBuiltIn, name: SidecarTeamRoleAuditor, reach: []int{0}},
				{key: "group:design", kind: SidecarTeamAccessGroup, name: "design", directory: true, reach: []int{0, 2}, people: []*sidecarTeamAccessPerson{
					{memberId: "member-ben", inTeam: true, inForce: true},
					{email: "guest@elsewhere.example"},
					{memberId: testTeamMemberId, email: "ana@fleet.example", inTeam: true, inForce: false},
				}},
				{key: "tag:db", kind: SidecarTeamAccessTag, name: "db", deviceIds: []string{"device-db"}, owners: []string{"autogroup:admin"}},
			},
			rules: []*sidecarTeamAccessRule{
				{id: "rule-own", kind: SidecarTeamAccessRuleGrant, number: 1, from: []string{"autogroup:member"}, to: []string{"autogroup:self"}, allow: []string{"dial"}},
				{id: "rule-admin", kind: SidecarTeamAccessRuleGrant, number: 2, name: "admins", from: []string{"autogroup:admin"}, to: []string{"*"}, allow: []string{"dial"}},
				{id: "rule-db", kind: SidecarTeamAccessRuleGrant, number: 3, note: "Design reads the\ncatalog \u202edb", from: []string{"group:design"}, to: []string{"tag:db"}, allow: []string{"dial"}, ports: []string{"tcp:5432"}},
				{id: "rule-ask", kind: SidecarTeamAccessRuleRequest, number: 1, from: []string{"autogroup:member"}, to: []string{"tag:db"}, allow: []string{"dial"}, approvers: []string{"autogroup:admin"}, approverCount: 1, maxMillis: 3_600_000},
			},
			devices: []*sidecarTeamAccessDevice{
				{id: "device-ana", memberId: testTeamMemberId, name: "Ana's laptop", address: "100.80.1.1"},
				{id: "device-ben", memberId: "member-ben", name: "Ben's phone", address: "100.80.1.2"},
				{id: "device-db", sponsorId: "member-ben", name: "catalog", tags: []string{"tag:db"}, address: "100.80.1.3"},
			},
			proposals: []*sidecarTeamAccessProposal{
				{id: "proposal-1", change: SidecarTeamChangeMemberRemove, shown: true, notAfterMillis: 1_700_000_500_000, counted: 1, needed: 2, maySign: true, memberId: "member-ben", digest: "removes ben",
					signers: []*sidecarTeamAccessSigner{{memberId: testTeamMemberId, deviceId: "device-ana"}}},
			},
		},
	}
}

type testTeamRolesListener func()

func (self testTeamRolesListener) TeamRolesChanged() {
	self()
}

type testTeamRolesView struct {
	*SidecarTeamRolesViewController
	member  *testTeamMember
	app     *sidecarTestApp[SidecarTeamRolesSnapshot]
	roles   *sidecarTestHolder[SidecarTeamAccessRoleRow]
	holders *sidecarTestHolder[SidecarTeamAccessHolderRow]
}

func openTestTeamRolesView(t *testing.T, ownerCtx context.Context, source *testTeamAccessSource) *testTeamRolesView {
	t.Helper()
	self := &testTeamRolesView{member: &testTeamMember{}, roles: &sidecarTestHolder[SidecarTeamAccessRoleRow]{}, holders: &sidecarTestHolder[SidecarTeamAccessHolderRow]{}}
	self.SidecarTeamRolesViewController = newSidecarTeamRolesViewController(ownerCtx, source, source, self.member, &source.drafts)
	self.app = &sidecarTestApp[SidecarTeamRolesSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarTeamRolesSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarTeamRolesSnapshot) {
			self.roles.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
			self.holders.apply(t, snapshot.Holders, snapshot.HolderRows.getAll(), nil)
		},
	}
	self.AddListener(testTeamRolesListener(self.app.changed))
	self.Start()
	sidecarViewSettle()
	return self
}

func (self *testTeamRolesView) shown() string {
	rows := []string{}
	for _, row := range self.roles.rows {
		rows = append(rows, fmt.Sprintf("%s people %d devices %d rules %d", row.Key, row.PersonCount, row.DeviceCount, row.RuleCount))
	}
	return strings.Join(rows, "\n")
}

// The roles as the policy has them, one role's holders and what it manages.
func TestSidecarTeamRolesShowThePolicy(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAccessSource()
		view := openTestTeamRolesView(t, ownerCtx, source)
		want := "built_in:owner people 1 devices 0 rules 2\nbuilt_in:auditor people 0 devices 0 rules 1\n" +
			"group:design people 3 devices 0 rules 2\ntag:db people 0 devices 1 rules 0"
		if shown := view.shown(); shown != want {
			t.Errorf("shows\n%s\nwant\n%s", shown, want)
		}
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadContent || snapshot.Read.Stale != SidecarStaleNone || snapshot.AsOfMillis != source.policy.timeMillis || !snapshot.HasPolicy ||
			snapshot.Addresses.TakenCount != 4 || snapshot.Role != nil || view.roles.rows[2].RangeId != SidecarTeamRangeNone || !view.roles.rows[2].Directory {
			t.Errorf("snapshot %+v, read %+v", snapshot, snapshot.Read)
		}

		view.OpenRole("group:design")
		sidecarViewSettle()
		role := view.GetSnapshot().Role
		if role.Row == nil || role.Row.Name != "design" || role.Manages.Len() != 0 || role.Rules.Len() != 2 || role.Rules.Get(1).Key != "rule-db" {
			t.Errorf("the group's page is %+v", role)
		}
		// the person's own row first; Ben's address comes from the Team's list, and
		// the guest is nobody's in the Team
		holders := []string{}
		for _, row := range view.holders.rows {
			holders = append(holders, fmt.Sprintf("%s me %t team %t in force %t devices %d", row.Email, row.Me, row.InTeam, row.InForce, row.DeviceCount))
		}
		if want := []string{"ana@fleet.example me true team true in force false devices 1", "ben@fleet.example me false team true in force true devices 1",
			"guest@elsewhere.example me false team false in force false devices 0"}; !slices.Equal(holders, want) {
			t.Errorf("holders %q", holders)
		}
		// a stranger's words are one line, with nothing that turns the text around
		if note := role.Rules.Get(1).Note; strings.ContainsAny(note, "\n\u202e") {
			t.Errorf("the note is %q", note)
		}

		view.OpenRole("built_in:auditor")
		sidecarViewSettle()
		if manages := view.GetSnapshot().Role.Manages.getAll(); !slices.Equal(manages, []string{SidecarTeamManagesAuditLog}) || len(view.holders.rows) != 0 {
			t.Errorf("an Auditor manages %q", manages)
		}
		view.OpenRole("tag:db")
		sidecarViewSettle()
		if row := view.holders.rows[0]; row.IsPerson || row.DeviceName != "catalog" || row.Email != "ben@fleet.example" || row.Address != "100.80.1.3" {
			t.Errorf("the tag's device is %+v", row)
		}

		// a role the policy lost keeps its page, which says so
		source.save(func(policy *sidecarTeamAccess) { policy.roles = policy.roles[:3] })
		sidecarViewSettle()
		if role := view.GetSnapshot().Role; role == nil || role.Row != nil || role.Key != "tag:db" || len(view.holders.rows) != 0 || len(view.roles.rows) != 3 {
			t.Errorf("the page of a role that is gone is %+v", role)
		}
		view.CloseRole()
		view.SetQuery(" DES ")
		sidecarViewSettle()
		if shown := view.shown(); view.GetSnapshot().Role != nil || shown != "group:design people 3 devices 0 rules 2" {
			t.Errorf("finds %q", shown)
		}
	})
}

// A Member sees none of it and reads nothing; the policy goes from the page with the
// role, and comes back with it.
func TestSidecarTeamRolesFollowTheRole(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAccessSource()
		source.now.standing.role = SidecarTeamRoleMember
		view := openTestTeamRolesView(t, ownerCtx, source)
		if read := view.GetSnapshot().Read; read.State != SidecarReadNotAllowed || read.ErrorId != SidecarTeamNotRole || source.readCount != 0 || len(view.roles.rows) != 0 {
			t.Errorf("a Member's read is %+v after %d reads", read, source.readCount)
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleItAdmin }, false)
		sidecarViewSettle()
		if view.GetSnapshot().Read.State != SidecarReadContent || len(view.roles.rows) != 4 {
			t.Errorf("an IT admin sees %q", view.shown())
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleMember }, false)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadNotAllowed || snapshot.AsOfMillis != 0 || snapshot.Addresses != nil || len(view.roles.rows) != 0 {
			t.Errorf("after the role went it shows %q, read %+v", view.shown(), snapshot.Read)
		}
		// a role that the config does not sign shows nothing either
		source.move(func(facts *sidecarTeamFacts) {
			facts.standing.role, facts.standing.roleSigned = SidecarTeamRoleOwner, false
		}, false)
		sidecarViewSettle()
		if read := view.GetSnapshot().Read; read.State != SidecarReadNotAllowed || read.ErrorId != SidecarTeamNotUnsigned || len(view.roles.rows) != 0 {
			t.Errorf("a role the server alone says shows %q, read %+v", view.shown(), read)
		}
	})
}

// Offline shows the last verified policy and says that it is one. A policy that
// can't be told takes the one before off the page.
func TestSidecarTeamRolesOfflineAndUntold(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAccessSource()
		view := openTestTeamRolesView(t, ownerCtx, source)
		source.move(func(facts *sidecarTeamFacts) { facts.standing.offline = true }, false)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadContent || snapshot.Read.Stale != SidecarStaleOffline || snapshot.AsOfMillis == 0 || len(view.roles.rows) != 4 {
			t.Errorf("offline shows %q, read %+v", view.shown(), snapshot.Read)
		}
		source.set(func(*testTeamSource) { source.policyErr = &sidecarTeamError{code: SidecarTeamAccessForked} })
		source.move(func(facts *sidecarTeamFacts) { facts.standing.offline = false }, false)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadUnavailable || snapshot.Read.ErrorId != SidecarTeamAccessForked || len(view.roles.rows) != 0 || snapshot.AsOfMillis != 0 {
			t.Errorf("a forked log shows %q, read %+v", view.shown(), snapshot.Read)
		}
		source.set(func(*testTeamSource) { source.policyErr = nil })
		source.move(nil, false)
		sidecarViewSettle()
		if view.GetSnapshot().Read.State != SidecarReadContent || len(view.roles.rows) != 4 {
			t.Errorf("shows %q once it is told again", view.shown())
		}
	})
}

// A large policy crosses a page at a time, and one change of it as one row.
func TestSidecarTeamRolesCrossByTheirChanges(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAccessSource()
		roles := []*sidecarTeamAccessRole{}
		for i := range 180 {
			name := fmt.Sprintf("team-%03d", i)
			roles = append(roles, &sidecarTeamAccessRole{key: "group:" + name, kind: SidecarTeamAccessGroup, name: name})
		}
		source.policy.roles = roles
		view := openTestTeamRolesView(t, ownerCtx, source)
		if window := view.GetSnapshot().List; len(view.roles.rows) != sidecarTeamAccessPageRowCount || !window.HasOlder || window.TotalCount != 180 {
			t.Errorf("%d rows, window %+v", len(view.roles.rows), window)
		}
		view.LoadOlder()
		sidecarViewSettle()
		if len(view.roles.rows) != 2*sidecarTeamAccessPageRowCount {
			t.Errorf("%d rows after one more page", len(view.roles.rows))
		}
		crossed := view.roles.addedRowCount
		source.save(func(policy *sidecarTeamAccess) {
			policy.roles = slices.Clone(policy.roles)
			changed := *policy.roles[7]
			changed.directory = true
			policy.roles[7] = &changed
		})
		time.Sleep(time.Minute)
		sidecarViewSettle()
		if added := view.roles.addedRowCount - crossed; added != 1 || !view.roles.rows[7].Directory {
			t.Errorf("one changed role crossed as %d rows", added)
		}
	})
}
