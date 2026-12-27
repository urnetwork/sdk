//go:build !ios_extension

package sdk

// sidecar_team_view_controller_test.go -- the Team page's controller over a
// source the test moves: what each role sees, what a failed read leaves, the
// deletion's life, and the change to another network. The deletion's tests are
// the Android app's TeamDeletionTest, carried over with its code.

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const (
	testTeamNetworkId = "00000000-0000-0000-0000-000000000001"
	testTeamMemberId  = "00000000-0000-0000-0000-000000000002"
	testTeamOtherId   = "00000000-0000-0000-0000-000000000003"
	testTeamName      = "North Fleet"
)

// The sign-in of a test's view.
type testTeamMember struct {
	stateLock sync.Mutex
	left      bool
}

func (self *testTeamMember) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testTeamMember) leave() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.left = true
}

// A Team a test sets, and what was asked of it. Safe for concurrent use.
type testTeamSource struct {
	stateLock sync.Mutex
	// the Teams whose leaving the source was told of
	leftTargets []sidecarTeamTarget
	now         *sidecarTeamFacts
	readAt      time.Time
	changed     map[int]func()
	waiting     map[int]func(count int64)
	checks      map[int]func(checking *SidecarTeamChecking)
	nextId      int

	factsCount   int
	refreshCount int
	ownsCount    int
	// each deletion sent
	deleted []sidecarTeamTarget
	// the networks read and switched to
	networkReads int
	switched     []string

	// what the server says of the Team's charges, none for a server without them
	chargesNow   *sidecarTeamChargesNow
	chargesReads int
	// each value sent
	chargesSent []bool

	chargesErr    error
	setChargesErr error

	// what the rules say of the members' own keys, none on a device that read none
	ownKeysNow    *sidecarTeamOwnKeysNow
	ownKeysReads  int
	ownKeysSent   []bool
	ownKeysErr    error
	setOwnKeysErr error
	rulesChanged  func()

	// the projects that the Team's people show each other
	projectsOn  bool
	projectsNow int64
	agentsOn    bool
	agentsNow   int64

	// the changes that wait for the person's signature
	changesNow   int64
	changesReads int
	changesErr   error

	// what a leaving asks and is told
	left        []sidecarTeamTarget
	leaveErr    error
	signInHolds int
	stillInTeam bool
	stillInErr  error
	looks       int
	one         bool

	ownsErr     error
	deleteErr   error
	networksErr error
	switchErr   error
	// an Owner is refused, who may repair the sign-in
	switchRepairs bool
	repairErr     error
	repaired      []string
	closed        []sidecarTeamClosed
	// what a call waits for, nil for none
	hold chan struct{}
}

// An Owner's Team, wholly read.
func testTeamFacts() *sidecarTeamFacts {
	return &sidecarTeamFacts{
		networkId:   testTeamNetworkId,
		networkName: testTeamName,
		memberId:    testTeamMemberId,
		team:        true,
		tier:        "team",
		standing:    sidecarTeamStanding{member: true, role: SidecarTeamRoleOwner, roleSigned: true, readsConfig: true},

		people:       sidecarTeamCount{known: true, count: 7},
		devices:      sidecarTeamCount{known: true, count: 118},
		authKeys:     sidecarTeamCount{known: true, count: 2},
		oauthClients: sidecarTeamCount{known: true, count: 1},
		seatsKnown:   true,
		seatsPaid:    10,
		seatsUsed:    7,
	}
}

func newTestTeamSource() *testTeamSource {
	return &testTeamSource{
		now:     testTeamFacts(),
		readAt:  time.Now(),
		changed: map[int]func(){},
		waiting: map[int]func(count int64){},
		checks:  map[int]func(checking *SidecarTeamChecking){},
	}
}

func (self *testTeamSource) listen(changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.nextId += 1
	id := self.nextId
	self.changed[id] = changed
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.changed, id)
	})
}

func (self *testTeamSource) listenWaiting(waiting func(count int64)) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.nextId += 1
	id := self.nextId
	self.waiting[id] = waiting
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.waiting, id)
	})
}

func (self *testTeamSource) listenChecking(changed func(checking *SidecarTeamChecking)) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.nextId += 1
	id := self.nextId
	self.checks[id] = changed
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.checks, id)
	})
}

func (self *testTeamSource) facts() (*sidecarTeamFacts, time.Time) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.factsCount += 1
	return self.now, self.readAt
}

func (self *testTeamSource) refresh() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.refreshCount += 1
}

// Ends a read of the Team, with change made to what it answered last.
func (self *testTeamSource) read(change func(facts *sidecarTeamFacts)) {
	self.move(change, true)
}

// Moves the facts, as a read's end does or as the config alone does.
func (self *testTeamSource) move(change func(facts *sidecarTeamFacts), read bool) {
	changed := func() []func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		facts := testTeamFacts()
		if self.now != nil {
			*facts = *self.now
		}
		facts.unread = nil
		if change != nil {
			change(facts)
		}
		self.now = facts
		if read {
			self.readAt = self.readAt.Add(time.Second)
		}
		changed := []func(){}
		for _, each := range self.changed {
			changed = append(changed, each)
		}
		return changed
	}()
	for _, each := range changed {
		each()
	}
}

func (self *testTeamSource) wait(count int64) {
	waiting := func() []func(count int64) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		waiting := []func(count int64){}
		for _, each := range self.waiting {
			waiting = append(waiting, each)
		}
		return waiting
	}()
	for _, each := range waiting {
		each(count)
	}
}

func (self *testTeamSource) set(change func(source *testTeamSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testTeamSource) held(ctx context.Context) error {
	self.stateLock.Lock()
	hold := self.hold
	self.stateLock.Unlock()
	if hold == nil {
		return nil
	}
	select {
	case <-hold:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (self *testTeamSource) networks(ctx context.Context) (sidecarTeamNetworks, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.networkReads += 1
	if self.networksErr != nil {
		return sidecarTeamNetworks{}, self.networksErr
	}
	return sidecarTeamNetworks{memberships: []sidecarTeamMembership{
		{networkId: testTeamNetworkId, name: testTeamName, role: SidecarTeamRoleOwner, tier: "team"},
		{networkId: testTeamOtherId, name: "Home", role: SidecarTeamRoleOwner, tier: "free"},
	}, closed: self.closed}, nil
}

func (self *testTeamSource) switchNetwork(ctx context.Context, networkId string) (sidecarTeamSwitched, error) {
	if err := self.held(ctx); err != nil {
		return sidecarTeamSwitched{}, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.switched = append(self.switched, networkId)
	if self.switchErr != nil {
		return sidecarTeamSwitched{canRepair: self.switchRepairs}, self.switchErr
	}
	return sidecarTeamSwitched{byJwt: "sign-in of " + networkId}, nil
}

func (self *testTeamSource) repairSignIn(ctx context.Context, networkId string) error {
	if err := self.held(ctx); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.repaired = append(self.repaired, networkId)
	return self.repairErr
}

func (self *testTeamSource) owns(ctx context.Context, target sidecarTeamTarget) error {
	self.set(func(source *testTeamSource) { source.ownsCount += 1 })
	if err := self.held(ctx); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.ownsErr
}

func (self *testTeamSource) charges(ctx context.Context, memberId string) (*sidecarTeamChargesNow, error) {
	self.stateLock.Lock()
	self.chargesReads += 1
	now, err := self.chargesNow, self.chargesErr
	self.stateLock.Unlock()
	// what the server had when it was asked, once it answers
	if heldErr := self.held(ctx); heldErr != nil {
		return nil, heldErr
	}
	switch {
	case err != nil:
		return nil, err
	case memberId != testTeamMemberId:
		return nil, &sidecarTeamError{code: SidecarTeamErrorChanged}
	case now == nil:
		return &sidecarTeamChargesNow{absent: true}, nil
	}
	return now, nil
}

func (self *testTeamSource) setCharges(ctx context.Context, memberId string, allowed bool) (bool, error) {
	self.set(func(source *testTeamSource) { source.chargesSent = append(source.chargesSent, allowed) })
	if err := self.held(ctx); err != nil {
		return false, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.setChargesErr != nil {
		return false, self.setChargesErr
	}
	self.chargesNow = &sidecarTeamChargesNow{allowed: allowed, canChange: self.chargesNow.canChange}
	return allowed, nil
}

func (self *testTeamSource) ownKeys(ctx context.Context) (*sidecarTeamOwnKeysNow, error) {
	self.stateLock.Lock()
	self.ownKeysReads += 1
	now, err := self.ownKeysNow, self.ownKeysErr
	self.stateLock.Unlock()
	if heldErr := self.held(ctx); heldErr != nil {
		return nil, heldErr
	}
	switch {
	case err != nil:
		return nil, err
	case now == nil:
		return &sidecarTeamOwnKeysNow{absent: true}, nil
	}
	return now, nil
}

// Without projectsOn a Team has none of it.
func (self *testTeamSource) projectCount(ctx context.Context) (int64, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.projectsOn {
		return 0, errSidecarViewUnavailable
	}
	return self.projectsNow, nil
}

// As projectCount.
func (self *testTeamSource) agentCount(ctx context.Context) (int64, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.agentsOn {
		return 0, errSidecarViewUnavailable
	}
	return self.agentsNow, nil
}

func (self *testTeamSource) waitingChanges(ctx context.Context) (int64, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changesReads += 1
	return self.changesNow, self.changesErr
}

func (self *testTeamSource) setOwnKeys(ctx context.Context, allowed bool) error {
	self.set(func(source *testTeamSource) { source.ownKeysSent = append(source.ownKeysSent, allowed) })
	if err := self.held(ctx); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.setOwnKeysErr != nil {
		return self.setOwnKeysErr
	}
	self.ownKeysNow = &sidecarTeamOwnKeysNow{allowed: allowed, reason: self.ownKeysNow.reason}
	return nil
}

func (self *testTeamSource) listenOwnKeys(changed func()) Sub {
	self.set(func(source *testTeamSource) { source.rulesChanged = changed })
	return newSub(func() {
		self.set(func(source *testTeamSource) { source.rulesChanged = nil })
	})
}

func (self *testTeamSource) deleteTeam(ctx context.Context, target sidecarTeamTarget) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.deleted = append(self.deleted, target)
	return self.deleteErr
}

// A Team page on a source, and an app that follows it.
type testTeamView struct {
	*SidecarTeamViewController
	t      *testing.T
	source *testTeamSource
	member *testTeamMember
	app    *sidecarTestApp[SidecarTeamSnapshot]
}

func openTestTeamView(t *testing.T, ownerCtx context.Context, source *testTeamSource) *testTeamView {
	t.Helper()
	self := &testTeamView{t: t, source: source, member: &testTeamMember{}}
	self.SidecarTeamViewController = newSidecarTeamViewController(ownerCtx, source, self.member)
	self.app = &sidecarTestApp[SidecarTeamSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarTeamSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(testTeamViewListener(self.app.changed))
	self.Start()
	sidecarViewSettle()
	return self
}

type testTeamViewListener func()

func (self testTeamViewListener) TeamChanged() {
	self()
}

type testTeamDeletedListener func(networkId string)

func (self testTeamDeletedListener) TeamDeleted(networkId string) {
	self(networkId)
}

// The rows shown, as section/row, with ! before one that opens nothing.
func testTeamRows(snapshot *SidecarTeamSnapshot) string {
	rows := []string{}
	for _, section := range snapshot.Sections.getAll() {
		for _, row := range section.Rows.getAll() {
			name := section.Id + "/" + row.Id
			if !row.Enabled {
				name = "!" + name
			}
			rows = append(rows, name)
		}
	}
	return strings.Join(rows, " ")
}

func testTeamRow(t *testing.T, snapshot *SidecarTeamSnapshot, id string) *SidecarTeamRow {
	t.Helper()
	for _, section := range snapshot.Sections.getAll() {
		for _, row := range section.Rows.getAll() {
			if row.Id == id {
				return row
			}
		}
	}
	t.Fatalf("no row %s in %s", id, testTeamRows(snapshot))
	return nil
}

// Each role sees its own rows, and no other.
func TestSidecarTeamViewShowsWhatTheRoleHas(t *testing.T) {
	member := "people/devices people/waiting access/auth_keys"
	for role, rows := range map[string]string{
		SidecarTeamRoleOwner: "people/people people/devices people/waiting access/auth_keys access/oauth_clients access/roles access/access_rules " +
			"settings/identity_provider settings/custom_domain settings/audit_log settings/billing",
		SidecarTeamRoleAdmin: "people/people people/devices people/waiting access/auth_keys access/oauth_clients access/roles access/access_rules " +
			"settings/identity_provider settings/custom_domain settings/audit_log",
		SidecarTeamRoleItAdmin:      member + " access/roles access/access_rules settings/audit_log",
		SidecarTeamRoleBillingAdmin: member + " access/roles access/access_rules settings/audit_log settings/billing",
		SidecarTeamRoleMember:       member,
	} {
		t.Run(role, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamSource()
				source.now.standing.role = role
				view := openTestTeamView(t, ownerCtx, source)
				snapshot := view.GetSnapshot()
				if shown := testTeamRows(snapshot); shown != rows {
					t.Errorf("shows %s, want %s", shown, rows)
				}
				owner := role == SidecarTeamRoleOwner
				admin := owner || role == SidecarTeamRoleAdmin
				if snapshot.RoleId != role || snapshot.AccountId != SidecarTeamAccountMember || snapshot.Read.State != SidecarReadContent {
					t.Errorf("role %q, account %q, read %q", snapshot.RoleId, snapshot.AccountId, snapshot.Read.State)
				}
				if snapshot.ShowAdd != admin || snapshot.ShowServices != admin || snapshot.SeatsKnown != admin || snapshot.ShowDelete != owner {
					t.Errorf("add %t, services %t, seats %t, delete %t", snapshot.ShowAdd, snapshot.ShowServices, snapshot.SeatsKnown, snapshot.ShowDelete)
				}
			})
		})
	}
}

// What the network is, told apart from what is not known yet.
func TestSidecarTeamViewTellsWhatTheNetworkIs(t *testing.T) {
	memberless := func(facts *sidecarTeamFacts) {
		facts.memberId = ""
		facts.standing = sidecarTeamStanding{readsConfig: true}
	}
	for _, test := range []struct {
		name    string
		change  func(facts *sidecarTeamFacts)
		account string
	}{
		{"a member", func(facts *sidecarTeamFacts) {}, SidecarTeamAccountMember},
		{"a converted team's earlier sign-in", memberless, SidecarTeamAccountStanding},
		{"a personal network", func(facts *sidecarTeamFacts) {
			memberless(facts)
			facts.team, facts.tier = false, "pro"
		}, SidecarTeamAccountPersonal},
		{"a tier that was not read", func(facts *sidecarTeamFacts) {
			memberless(facts)
			facts.team, facts.tier = false, ""
		}, SidecarTeamAccountUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamSource()
				test.change(source.now)
				view := openTestTeamView(t, ownerCtx, source)
				snapshot := view.GetSnapshot()
				if snapshot.AccountId != test.account {
					t.Fatalf("account %q, want %q", snapshot.AccountId, test.account)
				}
				if member := test.account == SidecarTeamAccountMember; snapshot.Sections.Len() == 0 == member || snapshot.ShowDelete != member || snapshot.ShowJoin != (test.account == SidecarTeamAccountPersonal) {
					t.Fatalf("shows %s, delete %t, join %t", testTeamRows(snapshot), snapshot.ShowDelete, snapshot.ShowJoin)
				}
			})
		})
	}
}

// Nothing is shown before the first read, a read that fails for a moment takes
// nothing away and says so, and one the sign-in is refused hides it all.
func TestSidecarTeamViewKeepsWhatItHeld(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		facts := source.now
		source.now = nil
		view := openTestTeamView(t, ownerCtx, source)
		if state := view.GetSnapshot().Read.State; state != SidecarReadLoading {
			t.Fatalf("before the first read: %q", state)
		}
		source.set(func(source *testTeamSource) { source.now = facts })
		source.read(nil)
		sidecarViewSettle()
		before := view.GetSnapshot()

		view.Refresh()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); !snapshot.Read.Refreshing || source.refreshCount != 1 {
			t.Fatalf("refreshing %t after %d reads", snapshot.Read.Refreshing, source.refreshCount)
		}
		failed := &sidecarTeamError{code: SidecarTeamErrorFailed}
		source.read(func(facts *sidecarTeamFacts) {
			*facts = sidecarTeamFacts{
				networkId: testTeamNetworkId, networkName: testTeamName, memberId: testTeamMemberId,
				standing: facts.standing,
				unread: map[string]*sidecarTeamError{
					sidecarTeamViewUsage: failed, sidecarTeamViewMembers: failed, sidecarTeamViewDevices: failed,
					sidecarTeamViewAuthKeys: failed, sidecarTeamViewOauthClients: failed, sidecarTeamViewSettings: failed,
				},
			}
			facts.standing.offline = true
		})
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadContent || snapshot.Read.Stale != SidecarStaleOffline || snapshot.Read.Refreshing {
			t.Fatalf("after a failed read: %+v", snapshot.Read)
		}
		if snapshot.Read.UpdatedAtMillis != before.Read.UpdatedAtMillis || testTeamRows(snapshot) != testTeamRows(before) ||
			testTeamRow(t, snapshot, SidecarTeamRowDevices).Count != 118 || snapshot.SeatsPaid != 10 || snapshot.TierId != "team" {
			t.Fatalf("a failed read took something away: %s", sidecarTestJson(t, snapshot))
		}
		if snapshot.AddReasonId != SidecarTeamNotOffline || snapshot.DeleteReasonId != SidecarTeamNotOffline {
			t.Fatalf("offline, add %q, delete %q", snapshot.AddReasonId, snapshot.DeleteReasonId)
		}

		source.read(func(facts *sidecarTeamFacts) {
			facts.refused = &sidecarTeamError{code: SidecarTeamErrorSignedOut}
		})
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		if snapshot.Read.State != SidecarReadUnavailable || snapshot.Read.ErrorId != SidecarTeamErrorSignedOut ||
			snapshot.NetworkName != "" || snapshot.Sections.Len() != 0 {
			t.Fatalf("after the sign-in was refused: %s", sidecarTestJson(t, snapshot))
		}
		view.app.checkGiven()
	})
}

// A part that was never read says so in its row, and no other part's row does.
func TestSidecarTeamViewTellsAPartThatWasNotRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		source.now.devices = sidecarTeamCount{}
		source.now.unread = map[string]*sidecarTeamError{sidecarTeamViewDevices: {code: SidecarTeamErrorFailed}}
		view := openTestTeamView(t, ownerCtx, source)
		snapshot := view.GetSnapshot()
		devices := testTeamRow(t, snapshot, SidecarTeamRowDevices)
		if devices.HasCount || devices.ReasonId != SidecarTeamNotUnread || !devices.Enabled || snapshot.Read.State != SidecarReadContent {
			t.Fatalf("devices %+v, read %q", *devices, snapshot.Read.State)
		}
		if people := testTeamRow(t, snapshot, SidecarTeamRowPeople); !people.HasCount || people.ReasonId != "" {
			t.Fatalf("people %+v", *people)
		}
	})
}

// A role that moved in the config takes its rows with it at once, without a
// read, and one the config does not sign shows none.
func TestSidecarTeamViewFollowsTheRole(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := openTestTeamView(t, ownerCtx, source)
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleMember }, false)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.RoleId != SidecarTeamRoleMember || snapshot.ShowAdd || snapshot.SeatsKnown {
			t.Fatalf("still shows an Owner's page: %s", sidecarTestJson(t, snapshot))
		}
		source.move(func(facts *sidecarTeamFacts) {
			facts.standing.role = SidecarTeamRoleOwner
			facts.standing.roleSigned = false
		}, false)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.RoleId != "" || snapshot.ShowAdd || snapshot.AddReasonId != SidecarTeamNotUnsigned {
			t.Fatalf("an unsigned role shows %s", sidecarTestJson(t, snapshot))
		}
		if source.refreshCount != 0 {
			t.Fatalf("%d reads for a role that moved", source.refreshCount)
		}
	})
}

// What waits comes first, and only what this person can do something about.
func TestSidecarTeamViewAttention(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		source.now.owedMemberIds = []string{testTeamOtherId}
		source.now.adminsStanding = SidecarTeamAdminsOneLeft
		view := openTestTeamView(t, ownerCtx, source)
		if standing := view.GetSnapshot().AdminsStandingId; standing != SidecarTeamAdminsOneLeft {
			t.Fatalf("the admins stand %q", standing)
		}
		attention := func() string {
			ids := []string{}
			for _, each := range view.GetSnapshot().Attention.getAll() {
				ids = append(ids, each.Id)
			}
			return strings.Join(ids, " ")
		}
		if ids := attention(); ids != SidecarTeamAttentionRemovals {
			t.Fatalf("waits: %q", ids)
		}
		source.wait(3)
		sidecarViewSettle()
		if ids := attention(); ids != SidecarTeamAttentionWaiting+" "+SidecarTeamAttentionRemovals {
			t.Fatalf("waits: %q", ids)
		}
		// said once: the row is back when the card is gone
		if rows := testTeamRows(view.GetSnapshot()); strings.Contains(rows, SidecarTeamSectionPeople+"/"+SidecarTeamRowWaiting) || view.GetSnapshot().Attention.Get(0).Count != 3 {
			t.Fatalf("the rows are %q", rows)
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleItAdmin }, false)
		source.wait(0)
		sidecarViewSettle()
		if ids := attention(); ids != "" || view.GetSnapshot().AdminsStandingId != "" {
			t.Fatalf("waits: %q %q", ids, view.GetSnapshot().AdminsStandingId)
		}
		if row := testTeamRow(t, view.GetSnapshot(), SidecarTeamRowWaiting); !row.HasCount || row.Count != 0 {
			t.Fatalf("the row says %+v", *row)
		}
	})
}

// Every member finds the projects that the Team shows, an ordinary one too, and a Team with none of it has no row.
func TestSidecarTeamViewLeadsToTheProjects(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := openTestTeamView(t, ownerCtx, source)
		row := SidecarTeamSectionPeople + "/" + SidecarTeamRowProjects
		if rows := testTeamRows(view.GetSnapshot()); strings.Contains(rows, row) {
			t.Fatalf("the rows are %q", rows)
		}
		source.stateLock.Lock()
		source.projectsOn, source.projectsNow = true, 2
		source.stateLock.Unlock()
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleMember }, false)
		sidecarViewSettle()
		if row := testTeamRow(t, view.GetSnapshot(), SidecarTeamRowProjects); !row.Enabled || !row.HasCount || row.Count != 2 {
			t.Fatalf("the row says %+v", *row)
		}
	})
}

// The sessions that people show each other have a row under the projects, for every member too.
func TestSidecarTeamViewLeadsToTheSessions(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := openTestTeamView(t, ownerCtx, source)
		row := SidecarTeamSectionPeople + "/" + SidecarTeamRowAgents
		if rows := testTeamRows(view.GetSnapshot()); strings.Contains(rows, row) {
			t.Fatalf("the rows are %q", rows)
		}
		source.stateLock.Lock()
		source.projectsOn, source.agentsOn, source.agentsNow = true, true, 3
		source.stateLock.Unlock()
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleMember }, false)
		sidecarViewSettle()
		rows := testTeamRows(view.GetSnapshot())
		if at := strings.Index(rows, row); at < strings.Index(rows, SidecarTeamRowProjects) {
			t.Fatalf("the rows are %q", rows)
		}
		if row := testTeamRow(t, view.GetSnapshot(), SidecarTeamRowAgents); !row.Enabled || !row.HasCount || row.Count != 3 {
			t.Fatalf("the row says %+v", *row)
		}
	})
}

// While this device checks the network's log the page says how far it is, and looks at the role again at the end.
func TestSidecarTeamViewTellsTheCheckOfTheLog(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		source.now.standing.roleSigned = false
		view := openTestTeamView(t, ownerCtx, source)
		tell := func(checking *SidecarTeamChecking) *SidecarTeamSnapshot {
			source.stateLock.Lock()
			told := slices.Collect(maps.Values(source.checks))
			source.stateLock.Unlock()
			if len(told) != 1 {
				t.Fatalf("%d listeners", len(told))
			}
			told[0](checking)
			sidecarViewSettle()
			return view.GetSnapshot()
		}
		if snapshot := view.GetSnapshot(); snapshot.Checking != nil || snapshot.AddReasonId != SidecarTeamNotUnsigned {
			t.Fatalf("before: %+v, %q", snapshot.Checking, snapshot.AddReasonId)
		}
		if snapshot := tell(&SidecarTeamChecking{DoneCount: 640, TotalCount: 10000}); snapshot.Checking == nil || snapshot.Checking.DoneCount != 640 || snapshot.Checking.TotalCount != 10000 ||
			snapshot.AddReasonId != SidecarTeamNotUnsigned {
			t.Fatalf("meanwhile: %+v, %q", snapshot.Checking, snapshot.AddReasonId)
		}
		source.stateLock.Lock()
		facts := *source.now
		facts.standing.roleSigned = true
		source.now = &facts
		source.stateLock.Unlock()
		if snapshot := tell(nil); snapshot.Checking != nil || snapshot.AddReasonId != "" {
			t.Fatalf("after: %+v, %q", snapshot.Checking, snapshot.AddReasonId)
		}
	})
}

// A check that ended while the page was hidden is not on the page that comes back.
func TestSidecarTeamViewForgetsACheckThatEndedWhileItWasHidden(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := openTestTeamView(t, ownerCtx, source)
		source.stateLock.Lock()
		told := slices.Collect(maps.Values(source.checks))
		source.stateLock.Unlock()
		told[0](&SidecarTeamChecking{DoneCount: 640, TotalCount: 10000})
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Checking == nil {
			t.Fatal("the check is not told")
		}
		view.Stop()
		sidecarViewSettle()
		// the source tells nothing of a check that no longer runs
		view.Start()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Checking != nil {
			t.Errorf("the page still checks: %+v", snapshot.Checking)
		}
	})
}

// The deletion opened and checked, waiting for the name.
func (self *testTeamView) confirmOwner() *SidecarTeamDeletion {
	self.t.Helper()
	self.OpenDeletion()
	sidecarViewSettle()
	deletion := self.GetSnapshot().Deletion
	if deletion == nil || deletion.StateId != SidecarTeamStepConfirm || deletion.NetworkName != testTeamName || deletion.CanConfirm {
		self.t.Fatalf("the deletion opened as %+v", deletion)
	}
	return deletion
}

// Exactly the Team's name, and an Owner checked again, make one request.
func TestSidecarTeamDeletionNeedsTheNameAndTheOwner(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := openTestTeamView(t, ownerCtx, source)
		gone := []string{}
		listener := testTeamDeletedListener(func(networkId string) { gone = append(gone, networkId) })
		deletion := view.confirmOwner()
		for _, typed := range []string{"", " North Fleet", "North Fleet ", "north fleet", "North  Fleet"} {
			view.SetDeletionName(deletion.Id, typed)
			view.ConfirmDeletion(deletion.Id, listener)
			sidecarViewSettle()
			if len(source.deleted) != 0 || view.GetSnapshot().Deletion.CanConfirm {
				t.Fatalf("%q was taken for the name", typed)
			}
		}
		view.SetDeletionName(deletion.Id, testTeamName)
		view.ConfirmDeletion(deletion.Id+1, listener)
		sidecarViewSettle()
		if len(source.deleted) != 0 || !view.GetSnapshot().Deletion.CanConfirm {
			t.Fatal("another opening's confirmation was taken")
		}
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		checks := source.ownsCount
		view.ConfirmDeletion(deletion.Id, listener)
		view.ConfirmDeletion(deletion.Id, listener)
		view.CancelDeletion(deletion.Id)
		view.OpenDeletion()
		sidecarViewSettle()
		if len(source.deleted) != 0 || view.GetSnapshot().Deletion.StateId != SidecarTeamStepSending ||
			view.GetSnapshot().DeleteReasonId != SidecarTeamNotBusy {
			t.Fatalf("before the check answered: %d sent, %+v", len(source.deleted), view.GetSnapshot().Deletion)
		}
		close(hold)
		sidecarViewSettle()
		target := sidecarTeamTarget{networkId: testTeamNetworkId, networkName: testTeamName, memberId: testTeamMemberId}
		if !slices.Equal(source.deleted, []sidecarTeamTarget{target}) || source.ownsCount != checks+1 {
			t.Fatalf("sent %v after %d checks", source.deleted, source.ownsCount-checks)
		}
		view.ConfirmDeletion(deletion.Id, listener)
		sidecarViewSettle()
		if state := view.GetSnapshot().Deletion.StateId; state != SidecarTeamStepDone || len(source.deleted) != 1 || !slices.Equal(gone, []string{testTeamNetworkId}) {
			t.Fatalf("state %q, %d sent, told %v", state, len(source.deleted), gone)
		}
	})
}

// Every change of whose Team it is ends the prompt that was open, and a cancel
// does.
func TestSidecarTeamDeletionEndsWithItsScope(t *testing.T) {
	for name, change := range map[string]func(facts *sidecarTeamFacts){
		"another member":  func(facts *sidecarTeamFacts) { facts.memberId = testTeamOtherId },
		"another name":    func(facts *sidecarTeamFacts) { facts.networkName = "Renamed" },
		"another network": func(facts *sidecarTeamFacts) { facts.networkId = testTeamOtherId },
		"another role":    func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleAdmin },
		"no membership":   func(facts *sidecarTeamFacts) { facts.standing.member = false },
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamSource()
				view := openTestTeamView(t, ownerCtx, source)
				before := source.now
				deletion := view.confirmOwner()
				view.SetDeletionName(deletion.Id, testTeamName)
				source.read(change)
				view.ConfirmDeletion(deletion.Id, nil)
				sidecarViewSettle()
				if view.GetSnapshot().Deletion != nil {
					t.Fatal("the prompt outlived what it was opened for")
				}
				source.read(func(facts *sidecarTeamFacts) { *facts = *before })
				view.ConfirmDeletion(deletion.Id, nil)
				sidecarViewSettle()
				if len(source.deleted) != 0 {
					t.Fatal("an earlier prompt was taken")
				}
			})
		})
	}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := openTestTeamView(t, ownerCtx, source)
		deletion := view.confirmOwner()
		view.SetDeletionName(deletion.Id, testTeamName)
		view.CancelDeletion(deletion.Id)
		view.ConfirmDeletion(deletion.Id, nil)
		sidecarViewSettle()
		if view.GetSnapshot().Deletion != nil || len(source.deleted) != 0 {
			t.Fatal("a cancelled prompt was taken")
		}
	})
}

// Only a signed Owner is offered it, and a check that says no opens nothing.
func TestSidecarTeamDeletionIsAnOwnersAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := openTestTeamView(t, ownerCtx, source)
		for _, change := range []func(facts *sidecarTeamFacts){
			func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleAdmin },
			func(facts *sidecarTeamFacts) {
				facts.standing.role, facts.standing.roleSigned = SidecarTeamRoleOwner, false
			},
			func(facts *sidecarTeamFacts) { facts.standing.roleSigned, facts.networkName = true, "" },
		} {
			source.read(change)
			view.OpenDeletion()
			sidecarViewSettle()
			if view.GetSnapshot().Deletion != nil || source.ownsCount != 0 {
				t.Fatalf("opened for %+v", source.now.standing)
			}
		}
		source.set(func(source *testTeamSource) { source.ownsErr = &sidecarTeamError{code: SidecarTeamErrorRole} })
		source.read(func(facts *sidecarTeamFacts) { facts.networkName = testTeamName })
		view.OpenDeletion()
		sidecarViewSettle()
		deletion := view.GetSnapshot().Deletion
		if deletion == nil || deletion.StateId != SidecarTeamStepFailed || deletion.ErrorId != SidecarTeamErrorRole {
			t.Fatalf("a check that said no: %+v", deletion)
		}
	})
}

// A refusal and an answer that was lost keep their explanation, are not sent
// again by themselves, and let the person open another.
func TestSidecarTeamDeletionIsSentOnce(t *testing.T) {
	for _, refusal := range []*sidecarTeamError{
		{code: "refused", message: "Owner changed"},
		{code: SidecarTeamErrorUnknown},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamSource()
			source.deleteErr = refusal
			view := openTestTeamView(t, ownerCtx, source)
			told := false
			first := view.confirmOwner()
			view.SetDeletionName(first.Id, testTeamName)
			view.ConfirmDeletion(first.Id, testTeamDeletedListener(func(networkId string) { told = true }))
			sidecarViewSettle()
			deletion := view.GetSnapshot().Deletion
			if deletion.StateId != SidecarTeamStepFailed || deletion.ErrorId != refusal.code || deletion.ErrorMessage != refusal.message || told {
				t.Fatalf("after %q: %+v, told %t", refusal.code, deletion, told)
			}
			if source.refreshCount != 1 {
				t.Fatalf("%d reads of what is true now", source.refreshCount)
			}
			source.read(nil)
			view.ConfirmDeletion(first.Id, nil)
			sidecarViewSettle()
			if len(source.deleted) != 1 || view.GetSnapshot().Deletion.ErrorId != refusal.code {
				t.Fatalf("%d sent, %+v", len(source.deleted), view.GetSnapshot().Deletion)
			}
			if next := view.confirmOwner(); next.Id == first.Id || next.ErrorId != "" {
				t.Fatalf("the next opening is %+v", next)
			}
		})
	}
}

// The app hears that the Team is gone though its screen closed meanwhile.
func TestSidecarTeamDeletionIsToldAfterTheScreen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := openTestTeamView(t, ownerCtx, source)
		deletion := view.confirmOwner()
		view.SetDeletionName(deletion.Id, testTeamName)
		sidecarViewSettle()
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		gone := ""
		view.ConfirmDeletion(deletion.Id, testTeamDeletedListener(func(networkId string) { gone = networkId }))
		synctest.Wait()
		view.Close()
		close(hold)
		sidecarViewSettle()
		if gone != testTeamNetworkId || len(source.deleted) != 1 {
			t.Fatalf("told %q, %d sent", gone, len(source.deleted))
		}
	})
}

// A stop closes what was not sent.
func TestSidecarTeamDeletionEndsWithItsScreen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := openTestTeamView(t, ownerCtx, source)
		view.confirmOwner()
		view.Stop()
		view.Start()
		sidecarViewSettle()
		if view.GetSnapshot().Deletion != nil {
			t.Fatal("the prompt was there when the screen came back")
		}
	})
}

// The switcher reads when it is opened, signs in once to a network it lists,
// and forgets the sign-in with the screen.
func TestSidecarTeamViewSwitchesNetwork(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := openTestTeamView(t, ownerCtx, source)
		if source.networkReads != 0 {
			t.Fatal("the networks were read before the switcher opened")
		}
		view.OpenNetworks()
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		rows := snapshot.Networks.getAll()
		if snapshot.NetworksRead.State != SidecarReadContent || len(rows) != 2 || !rows[0].Current || rows[1].Current {
			t.Fatalf("the switcher has %s", sidecarTestJson(t, snapshot.Networks))
		}
		view.SwitchNetwork(testTeamNetworkId)
		view.SwitchNetwork("not listed")
		sidecarViewSettle()
		if len(source.switched) != 0 {
			t.Fatalf("switched to %v", source.switched)
		}
		view.SwitchNetwork(testTeamOtherId)
		view.SwitchNetwork(testTeamOtherId)
		sidecarViewSettle()
		switching := view.GetSnapshot().Switching
		if len(source.switched) != 1 || switching == nil || switching.StateId != SidecarTeamStepDone || switching.ByJwt == "" {
			t.Fatalf("%d sent, %+v", len(source.switched), switching)
		}
		// whoever stays after all can choose again
		view.StayHere()
		sidecarViewSettle()
		if view.GetSnapshot().Switching != nil {
			t.Fatal("the sign-in is kept though the person stays")
		}
		view.SwitchNetwork(testTeamOtherId)
		sidecarViewSettle()
		if switching := view.GetSnapshot().Switching; len(source.switched) != 2 || switching == nil || switching.ByJwt == "" {
			t.Fatalf("chosen again: %d sent, %+v", len(source.switched), switching)
		}
		view.Stop()
		if view.GetSnapshot().Switching != nil {
			t.Fatal("the sign-in outlived the screen")
		}
	})
}

// A network that asks for its own sign-in changes nothing, and says why.
func TestSidecarTeamViewKeepsTheNetworkASwitchRefused(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		source.switchErr = &sidecarTeamError{code: "refused", message: "This team signs in with its own provider."}
		view := openTestTeamView(t, ownerCtx, source)
		view.OpenNetworks()
		sidecarViewSettle()
		view.SwitchNetwork(testTeamOtherId)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Switching.StateId != SidecarTeamStepFailed || snapshot.Switching.ErrorId != "refused" || snapshot.Switching.ErrorMessage == "" ||
			snapshot.Switching.ByJwt != "" || snapshot.NetworkName != testTeamName {
			t.Fatalf("after a refusal: %+v", snapshot.Switching)
		}
	})
}

// An Owner whom the Team's own provider keeps out asks to repair its sign-in, from the
// refused switch or from the closed Team. It is no sign-in, and nobody else is offered it.
func TestSidecarTeamViewAsksForTheRepairOfASignIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		const due, waits, member = "team due", "team waits", "team of others"
		source := newTestTeamSource()
		source.switchErr = &sidecarTeamError{code: SidecarTeamErrorOwnProvider, message: "This team signs in only through its IdP."}
		source.closed = []sidecarTeamClosed{
			{networkId: due, name: "Due", role: SidecarTeamRoleOwner, reason: SidecarTeamClosedSignInDue},
			{networkId: waits, name: "Waits", role: SidecarTeamRoleOwner, reason: SidecarTeamClosedAwaitsAdmin},
			{networkId: member, name: "Others", role: SidecarTeamRoleMember, reason: SidecarTeamClosedSignInDue},
		}
		view := openTestTeamView(t, ownerCtx, source)
		view.OpenNetworks()
		sidecarViewSettle()
		rows := view.GetSnapshot().NetworksClosed.getAll()
		if len(rows) != 3 || !rows[0].CanRepair || rows[1].CanRepair || rows[2].CanRepair || rows[1].ReasonId != SidecarTeamClosedAwaitsAdmin {
			t.Fatalf("the closed Teams are %s", sidecarTestJson(t, view.GetSnapshot().NetworksClosed))
		}
		// a closed Team is no network to switch to, and a refusal that offers nothing asks nothing
		view.SwitchNetwork(due)
		view.SwitchNetwork(testTeamOtherId)
		sidecarViewSettle()
		for _, networkId := range []string{testTeamOtherId, testTeamNetworkId, waits, member, "not listed"} {
			view.RepairSignIn(networkId)
		}
		sidecarViewSettle()
		if len(source.switched) != 1 || len(source.repaired) != 0 {
			t.Fatalf("switched %v, repaired %v", source.switched, source.repaired)
		}

		source.set(func(source *testTeamSource) { source.switchRepairs = true })
		view.SwitchNetwork(testTeamOtherId)
		sidecarViewSettle()
		if switching := view.GetSnapshot().Switching; switching.StateId != SidecarTeamStepFailed || switching.ErrorId != SidecarTeamErrorOwnProvider || !switching.CanRepair {
			t.Fatalf("an Owner's refusal: %+v", switching)
		}
		// an old sign-in is asked again first, after which the same press works
		source.set(func(source *testTeamSource) { source.repairErr = &sidecarTeamError{code: SidecarTeamErrorSignInAgain} })
		view.RepairSignIn(testTeamOtherId)
		sidecarViewSettle()
		if switching := view.GetSnapshot().Switching; switching.ErrorId != SidecarTeamErrorSignInAgain || !switching.CanRepair {
			t.Fatalf("an old sign-in: %+v", switching)
		}
		source.set(func(source *testTeamSource) { source.repairErr = nil })
		for _, networkId := range []string{testTeamOtherId, due} {
			view.RepairSignIn(networkId)
			sidecarViewSettle()
			if switching := view.GetSnapshot().Switching; switching.NetworkId != networkId || switching.StateId != SidecarTeamStepRepair || switching.ByJwt != "" || switching.ErrorId != "" {
				t.Fatalf("the repair of %q: %+v", networkId, switching)
			}
		}
		if !slices.Equal(source.repaired, []string{testTeamOtherId, testTeamOtherId, due}) {
			t.Fatalf("asked for %v", source.repaired)
		}
	})
}

// Another sign-in, the same person's included, ends the page for good.
func TestSidecarTeamViewEndsWithItsSignIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := openTestTeamView(t, ownerCtx, source)
		view.OpenNetworks()
		sidecarViewSettle()
		view.member.leave()
		source.read(nil)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadUnavailable || snapshot.Read.ErrorId != SidecarTeamErrorSignedOut || snapshot.NetworkName != "" ||
			snapshot.Networks.Len() != 0 || snapshot.Sections.Len() != 0 {
			t.Fatalf("after the sign-in ended: %s", sidecarTestJson(t, snapshot))
		}
		view.OpenDeletion()
		view.OpenNetworks()
		sidecarViewSettle()
		if source.ownsCount != 0 || source.networkReads != 1 {
			t.Fatalf("%d checks and %d reads for a sign-in that ended", source.ownsCount, source.networkReads)
		}
	})
}
