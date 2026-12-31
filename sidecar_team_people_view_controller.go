//go:build !ios_extension

package sdk

// sidecar_team_people_view_controller.go -- the Team's people (DESIGN-UI.md's
// TM1): the list with its search, one person's page, and removing a person.
//
//   - The list is the server's, page by page (sidecar_team_people.go), each role
//     the one the network's config signs where it signs one.
//   - A removal is two things: the server's denial, and the signature that ends
//     what the person's devices can read (§7.10). The page shows the plan of the
//     signature first, and removes only while the plan is still the one shown. It
//     is sent once. Where the denial stands and the signature could not be made,
//     the person is listed as owed until one is.
//   - A change of their role is in sidecar_team_role_change.go.

import (
	"context"
	"reflect"
	"strings"
	"time"
)

// How the signature of a removal went (SidecarTeamRemoval.SignatureId).
const (
	SidecarTeamSignatureNone = "none"
	// signed, and in the network's log
	SidecarTeamSignatureDone = "done"
	// signed here, and other admins must sign too
	SidecarTeamSignatureProposed = "proposed"
	// signed here, and waits for a connection
	SidecarTeamSignaturePending = "pending"
)

// A removal that was refused before anything was done, since keys would be lost for good that its review didn't show
// (SidecarTeamRemoval.ErrorId): opened again, it shows them, and takes the person's yes to it.
const SidecarTeamErrorInboxKeys = "inbox_keys"

// Why the person's own row offers no removal (SidecarTeamPerson.RemoveReasonId).
const SidecarTeamNotMe = "me"

// The people from which a list shows its search: the design groups and searches
// a list from its large form on (DESIGN-UI.md, Size-adaptive display).
const sidecarTeamSearchPeopleCount = 100

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamPeopleViewListener interface {
	TeamPeopleChanged()
}

// One person's page.
type SidecarTeamPerson struct {
	Row *SidecarTeamPersonRow `json:"row"`
	// removing them is offered; else why it is not, or "role" for a person whose
	// page shows nothing about it
	RemoveReasonId string `json:"remove_reason_id"`
	// changing their role is offered; else why it is not, or "role" as above
	// (sidecar_team_role_change.go)
	RoleReasonId string `json:"role_reason_id"`
	// their access can be ended here at once while they stay a member, or was and
	// may be given back (SuspendPerson and RestorePerson). Neither: the page shows
	// nothing about it, as RemoveReasonId says why
	CanSuspend bool `json:"can_suspend"`
	CanRestore bool `json:"can_restore"`
}

// A removal while it is open.
type SidecarTeamRemoval struct {
	// this opening's own, which ConfirmRemoval and CancelRemoval name
	Id       int64  `json:"id"`
	MemberId string `json:"member_id"`
	// "" for a person the server lists no more
	Email string `json:"email"`
	// a SidecarTeamStep* value
	StateId string `json:"state_id"`

	// the plan, from StateId confirm on. RoleId is the role the config signs
	RoleId string `json:"role_id"`
	// how many admins must sign, this device's among them; 0 for a person no admin
	// has admitted yet, whose removal needs no signature
	SignaturesNeeded int64 `json:"signatures_needed"`
	// as SidecarTeamRoleChange has it, for the removal of an Owner
	NeedsOwner bool `json:"needs_owner"`
	// the person's devices that lose access, the agents that stay, and the
	// projects that need a new key before their next write
	DeviceCount  int64 `json:"device_count"`
	AgentCount   int64 `json:"agent_count"`
	ProjectCount int64 `json:"project_count"`
	// what may be lost for good with the person's devices, each shown before the
	// removal. Where one of them Holds, AsksLoseKeys: the removal waits for a yes of
	// its own, which SetRemovalLosesKeys gives, and CanConfirm is false until then
	InboxKeys    *SidecarInboxKeysLossList `json:"inbox_keys"`
	AsksLoseKeys bool                      `json:"asks_lose_keys"`
	LosesKeys    bool                      `json:"loses_keys"`
	CanConfirm   bool                      `json:"can_confirm"`

	// the outcome, once done, or failed with signature_owed
	SignatureId string `json:"signature_id"`
	// what the server ended with the access
	EndedDeviceCount int64 `json:"ended_device_count"`
	EndedKeyCount    int64 `json:"ended_key_count"`
	// a copy of one of their auth keys can still admit a device until it ends
	KeyStillAdmits bool `json:"key_still_admits"`

	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
	// failed since the removal waits (sidecar_team_suspension.go): SuspendPerson
	// ends the access now, and whose removals the admins sign first
	CanSuspend        bool        `json:"can_suspend"`
	UnsignedMemberIds *StringList `json:"unsigned_member_ids"`
}

// The People page as it is now.
type SidecarTeamPeopleSnapshot struct {
	Version int64                     `json:"version"`
	Read    *SidecarReadState         `json:"read"`
	List    *SidecarListWindow        `json:"list"`
	Rows    *SidecarTeamPersonRowList `json:"rows"`
	// the list is long enough to search, or is being searched
	ShowSearch bool   `json:"show_search"`
	Query      string `json:"query"`
	// the member ids of people whose removal waits for a signature this person
	// can make
	OwedMemberIds *StringList `json:"owed_member_ids"`
	// a SidecarTeamAdmins* value, "" for a Team that can lose an admin
	AdminsStandingId string `json:"admins_standing_id"`
	// the person whose page is open, and the removal
	Person  *SidecarTeamPerson  `json:"person"`
	Removal *SidecarTeamRemoval `json:"removal"`
	// the change of the person's role, nil while none is open
	RoleChange *SidecarTeamRoleChange `json:"role_change"`
	// the end of a person's access, or its return, nil while none was asked for
	Suspension *SidecarTeamSuspension `json:"suspension"`
	// the Team has a single Owner, whose loss would leave nobody to name another:
	// for an Owner or an Admin, once it is known
	OneOwner bool `json:"one_owner"`
}

// What removing a person signs, as the config has it now.
type sidecarTeamRemovalPlan struct {
	// names the plan for its confirmation, "" for one that signs nothing
	planId         string
	role           string
	signatureCount int
	needsOwner     bool
	deviceIds      []string
	agentIds       []string
	repoIds        []string
	losses         sidecarInboxKeysLosses
}

// Whether the plan does what shown said, and loses nothing more.
func (self *sidecarTeamRemovalPlan) does(shown *sidecarTeamRemovalPlan) bool {
	if self == nil || shown == nil {
		return self == shown
	}
	now, was := *self, *shown
	now.losses, was.losses = nil, nil
	return reflect.DeepEqual(&now, &was) && self.losses.within(shown.losses)
}

// What a removal did.
type sidecarTeamRemovalOutcome struct {
	// a SidecarTeamSignature* value
	signature        string
	endedDeviceCount int64
	endedKeyCount    int64
	keyStillAdmits   bool
}

// The People controller's source.
type sidecarTeamPeopleSource interface {
	sidecarTeamSource
	sidecarTeamRoleSource
	sidecarTeamSuspensionSource
	// One page of the Team's people, a checked one.
	people(ctx context.Context, after string) (*sidecarTeamPeoplePage, error)
	planRemoval(ctx context.Context, memberId string) (*sidecarTeamRemovalPlan, error)
	// Removes a person as the plan of planId says, with losesKeys though keys are
	// lost for good. An outcome comes with an error where the denial stands and the
	// signature does not.
	removePerson(ctx context.Context, memberId string, planId string, losesKeys bool) (*sidecarTeamRemovalOutcome, error)
}

// A removal in the state. Immutable.
type sidecarTeamRemoval struct {
	id       int64
	memberId string
	email    string
	step     string
	plan     *sidecarTeamRemovalPlan
	// the person's yes to the keys that the plan loses
	losesKeys bool
	outcome   *sidecarTeamRemovalOutcome
	err       *sidecarTeamError
}

type sidecarTeamPeopleState struct {
	read     sidecarRead
	window   sidecarWindow[SidecarTeamPersonRow]
	query    string
	teamRead sidecarRead
	facts    *sidecarTeamFacts
	// the person whose page is open, as last seen
	person     *SidecarTeamPersonRow
	removal    *sidecarTeamRemoval
	roleChange *sidecarTeamRoleChange
	suspension *sidecarTeamSuspension
	ownerRead  sidecarRead
	oneOwner   bool
}

// The controller. Safe for concurrent use.
type SidecarTeamPeopleViewController struct {
	*sidecarView[sidecarTeamPeopleState]
	source sidecarTeamPeopleSource

	// the goroutine's own
	reading       *sidecarTeamReading[sidecarTeamPeopleState]
	people        *sidecarTeamPeopleList
	list          *sidecarList[sidecarTeamPeopleState, SidecarTeamPersonRow]
	peopleStamp   uint64
	queryAsks     sidecarViewAsks
	planAsks      sidecarViewAsks
	removals      sidecarViewSends
	nextRemovalId int64

	roleAsks         sidecarViewAsks
	roleSends        sidecarViewSends
	nextRoleChangeId int64

	ownerReader *sidecarReader[sidecarTeamPeopleState, bool]
	ownerPace   sidecarViewPace
}

// The people of the Team of the person signed in to api. Close it with the
// screen.
func (self *Sidecar) OpenTeamPeopleViewController(api *Api) *SidecarTeamPeopleViewController {
	return newSidecarTeamPeopleViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api))
}

func newSidecarTeamPeopleViewController(ctx context.Context, source sidecarTeamPeopleSource, member sidecarViewMember) *SidecarTeamPeopleViewController {
	self := &SidecarTeamPeopleViewController{source: source}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamPeopleState{}, sidecarViewHooks[sidecarTeamPeopleState]{
		member: member,
		left: func(state *sidecarTeamPeopleState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
			state.roleChange = nil
			state.suspension = nil
			state.ownerRead, state.oneOwner = sidecarRead{}, false
		},
		start: self.start,
		stop:  self.dropActs,
	})
	self.people = newSidecarTeamPeopleList(func(ctx context.Context, after string) (*sidecarTeamPeoplePage, error) {
		page, err := self.source.people(ctx, after)
		if err != nil {
			facts, _ := self.source.facts()
			return nil, sidecarTeamReadError(err, facts != nil && facts.standing.offline)
		}
		return page, nil
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarTeamPeopleState, SidecarTeamPersonRow]{
		source:   self.people,
		settings: defaultSidecarListSettings(),
		windowOf: func(state *sidecarTeamPeopleState) *sidecarWindow[SidecarTeamPersonRow] { return &state.window },
		readOf:   func(state *sidecarTeamPeopleState) *sidecarRead { return &state.read },
		compare: func(a *SidecarTeamPersonRow, b *SidecarTeamPersonRow) int {
			// the first person is the newest end
			return strings.Compare(b.Key, a.Key)
		},
		newestFirst: true,
	})
	self.reading = &sidecarTeamReading[sidecarTeamPeopleState]{
		view:    self.sidecarView,
		source:  source,
		readOf:  func(state *sidecarTeamPeopleState) *sidecarRead { return &state.teamRead },
		factsOf: func(state *sidecarTeamPeopleState) **sidecarTeamFacts { return &state.facts },
		moved:   self.factsMoved,
	}
	self.ownerReader = self.newOwnerReader()
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamPeopleViewController) AddListener(listener SidecarTeamPeopleViewListener) Sub {
	return self.listen(listener.TeamPeopleChanged)
}

func (self *SidecarTeamPeopleViewController) start() {
	self.reading.start()
	if self.current().read.hidden == "" {
		self.list.open()
	}
}

// Whether the person may see the list. Not known yet is yes: the server decides,
// and refuses.
func (self *SidecarTeamPeopleViewController) sees() bool {
	facts := self.current().facts
	if facts == nil || facts.refused != nil {
		return true
	}
	switch facts.standing.not(sidecarTeamActReadPeople) {
	case SidecarTeamNotRole, SidecarTeamNotUnsigned, SidecarTeamNotTeam:
		return false
	}
	return true
}

func (self *SidecarTeamPeopleViewController) factsMoved(facts *sidecarTeamFacts) {
	self.readOwners()
	state := self.current()
	switch {
	case !self.sees():
		if state.read.hidden == SidecarReadNotAllowed {
			return
		}
		// the role went: what it showed goes at once
		self.list.asks.drop()
		self.queryAsks.drop()
		self.dropActs()
		self.change(func(state *sidecarTeamPeopleState) {
			state.window = sidecarWindow[SidecarTeamPersonRow]{}
			state.person = nil
			state.read.fail(facts.notSeen(sidecarTeamActReadPeople), time.Time{})
		})
	case state.read.hidden == SidecarReadNotAllowed:
		// the role came back
		self.change(func(state *sidecarTeamPeopleState) {
			state.read = sidecarRead{}
		})
		self.peopleStamp = facts.peopleStamp
		self.list.openNewest()
	case facts.peopleStamp != 0 && facts.peopleStamp != self.peopleStamp:
		if self.peopleStamp != 0 && self.list.opened {
			self.list.refresh(false)
		}
		self.peopleStamp = facts.peopleStamp
	}
	if removal := self.current().removal; removal != nil && removal.step == SidecarTeamStepConfirm &&
		!facts.standing.sees(sidecarTeamActRemovePeople) {
		self.dropRemoval()
	}
	if change := self.current().roleChange; change != nil && change.step != SidecarTeamStepDone && change.step != SidecarTeamStepFailed &&
		!facts.standing.sees(sidecarTeamActRemovePeople) {
		self.dropRoleChange()
	}
}

// Reads the list again, as the person asked.
func (self *SidecarTeamPeopleViewController) Refresh() {
	self.do(func() {
		if !self.sees() {
			self.reading.refresh()
			return
		}
		self.list.refresh(true)
		self.source.refresh()
	})
}

// Reads the people after and before the ones held.
func (self *SidecarTeamPeopleViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

func (self *SidecarTeamPeopleViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Whether the list is scrolled to its top.
func (self *SidecarTeamPeopleViewController) SetAtNewest(atNewest bool) {
	self.do(func() {
		self.list.setAtNewest(atNewest)
	})
}

// How long the search waits for the next key: shorter than a person notices,
// longer than between two keys of one word.
const sidecarTeamSearchWait = 200 * time.Millisecond

// Lists the people whose address has query in it, once it is typed; "" for
// everyone.
func (self *SidecarTeamPeopleViewController) SetQuery(query string) {
	self.do(func() {
		if self.current().query == query || !self.sees() {
			return
		}
		self.change(func(state *sidecarTeamPeopleState) {
			state.query = query
		})
		sidecarViewAsk(self.sidecarView, &self.queryAsks, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, sidecarViewWait(ctx, sidecarTeamSearchWait)
		}, func(_ struct{}, err error) {
			if err == nil {
				self.people.search(strings.ToLower(strings.TrimSpace(query)))
				self.list.openNewest()
			}
		})
	})
}

// Opens the page of a person who is in the list.
func (self *SidecarTeamPeopleViewController) OpenPerson(memberId string) {
	memberId = idTextOf(memberId)
	self.do(func() {
		if row := self.list.row(memberId); row != nil {
			self.change(func(state *sidecarTeamPeopleState) {
				state.person = row
			})
		}
	})
}

func (self *SidecarTeamPeopleViewController) ClosePerson() {
	self.do(func() {
		self.dropActs()
		self.change(func(state *sidecarTeamPeopleState) {
			state.person = nil
		})
	})
}

// Why removing memberId is not offered, "" where it is.
func (self *sidecarTeamPeopleState) notRemovable(memberId string) string {
	if self.facts == nil {
		return SidecarTeamNotUnread
	}
	if memberId == self.facts.memberId {
		return SidecarTeamNotMe
	}
	if not := self.facts.standing.not(sidecarTeamActRemovePeople); not != "" {
		return not
	}
	if self.removal != nil && self.removal.step == SidecarTeamStepSending || self.roleChange != nil && self.roleChange.step == SidecarTeamStepSending ||
		self.suspension != nil && self.suspension.step == SidecarTeamStepSending {
		return SidecarTeamNotBusy
	}
	return ""
}

// Opens the removal of the person whose page is open, or of one whose removal is
// owed, with the plan of what it signs.
func (self *SidecarTeamPeopleViewController) OpenRemoval(memberId string) {
	memberId = idTextOf(memberId)
	self.do(func() {
		state := self.current()
		if state.notRemovable(memberId) != "" {
			return
		}
		email := ""
		owed := false
		for _, each := range state.facts.owedMemberIds {
			owed = owed || each == memberId
		}
		if state.person != nil && state.person.Key == memberId {
			email = state.person.Email
		} else if !owed {
			return
		}
		self.dropSuspension()
		self.nextRemovalId += 1
		id := self.nextRemovalId
		self.setRemoval(&sidecarTeamRemoval{id: id, memberId: memberId, email: email, step: SidecarTeamStepChecking})
		sidecarViewAsk(self.sidecarView, &self.planAsks, func(ctx context.Context) (*sidecarTeamRemovalPlan, error) {
			return self.source.planRemoval(ctx, memberId)
		}, func(plan *sidecarTeamRemovalPlan, err error) {
			removal := self.current().removal
			if removal == nil || removal.id != id {
				return
			}
			next := *removal
			next.step, next.plan = SidecarTeamStepConfirm, plan
			if err != nil {
				next.step, next.plan, next.err = SidecarTeamStepFailed, nil, sidecarTeamErrorOf(err)
			}
			self.setRemoval(&next)
		})
	})
}

func (self *SidecarTeamPeopleViewController) setRemoval(removal *sidecarTeamRemoval) {
	self.change(func(state *sidecarTeamPeopleState) {
		state.removal = removal
	})
}

// Closes what is open about the person and not being sent.
func (self *SidecarTeamPeopleViewController) dropActs() {
	self.dropRemoval()
	self.dropRoleChange()
	self.dropSuspension()
}

// Closes a removal that is not being sent.
func (self *SidecarTeamPeopleViewController) dropRemoval() {
	self.planAsks.drop()
	if removal := self.current().removal; removal != nil && removal.step != SidecarTeamStepSending {
		self.setRemoval(nil)
	}
}

// Closes the removal of id, and its outcome.
func (self *SidecarTeamPeopleViewController) CancelRemoval(id int64) {
	self.do(func() {
		if removal := self.current().removal; removal != nil && removal.id == id {
			self.dropRemoval()
		}
	})
}

// The person's yes, or its end, to the keys that the removal of id loses for good
// (SidecarTeamRemoval.AsksLoseKeys).
func (self *SidecarTeamPeopleViewController) SetRemovalLosesKeys(id int64, loses bool) {
	self.do(func() {
		removal := self.current().removal
		if removal == nil || removal.id != id || removal.step != SidecarTeamStepConfirm || !removal.plan.losses.holds() || removal.losesKeys == loses {
			return
		}
		next := *removal
		next.losesKeys = loses
		self.setRemoval(&next)
	})
}

// Whether its plan is confirmed as it stands: what it loses for good has a yes of
// its own.
func (self *sidecarTeamRemoval) confirmable() bool {
	return self.step == SidecarTeamStepConfirm && (self.losesKeys || !self.plan.losses.holds())
}

// Removes the person of the removal id, whose plan the person saw. The plan is
// made again first: one that differs is not sent, and the outcome says so
// (SidecarTeamErrorChanged).
func (self *SidecarTeamPeopleViewController) ConfirmRemoval(id int64) {
	self.do(func() {
		state := self.current()
		if state.removal == nil || state.removal.id != id || !state.removal.confirmable() ||
			state.notRemovable(state.removal.memberId) != "" {
			return
		}
		sending := *state.removal
		sending.step = SidecarTeamStepSending
		self.setRemoval(&sending)
		sidecarViewSend(self.sidecarView, &self.removals, func(ctx context.Context) (*sidecarTeamRemovalOutcome, error) {
			plan, err := self.source.planRemoval(ctx, sending.memberId)
			if err != nil {
				return nil, err
			}
			if !plan.does(sending.plan) {
				return nil, &sidecarTeamError{code: SidecarTeamErrorChanged}
			}
			return self.source.removePerson(ctx, sending.memberId, sending.plan.planId, sending.losesKeys)
		}, func(outcome *sidecarTeamRemovalOutcome, err error) {
			next := sending
			next.step, next.outcome = SidecarTeamStepDone, outcome
			if err != nil {
				next.step, next.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
			}
			self.setRemoval(&next)
			if outcome != nil {
				// denied at the server: no longer one of the people
				self.list.remove(sending.memberId)
			}
			self.source.refresh()
		})
	})
}

// The snapshot now, whole.
func (self *SidecarTeamPeopleViewController) GetSnapshot() *SidecarTeamPeopleSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, its rows as what changed since the version the app holds.
func (self *SidecarTeamPeopleViewController) GetSnapshotSince(version int64) *SidecarTeamPeopleSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarTeamPersonRow]
	if held != nil {
		heldWindow = &held.window
	}
	rows := &SidecarTeamPersonRowList{}
	snapshot := &SidecarTeamPeopleSnapshot{
		Version:       nowVersion,
		Read:          sidecarTeamReadState(&state.read),
		List:          sidecarListWindowOf(&state.window, heldWindow, rows.Add),
		Rows:          rows,
		Query:         state.query,
		OwedMemberIds: NewStringList(),
	}
	snapshot.ShowSearch = state.query != "" || snapshot.List.TotalCount < 0 || sidecarTeamSearchPeopleCount < snapshot.List.TotalCount
	if state.facts != nil && state.facts.standing.sees(sidecarTeamActRemovePeople) {
		snapshot.OwedMemberIds.addAll(state.facts.owedMemberIds...)
		snapshot.AdminsStandingId = state.facts.adminsStanding
		snapshot.OneOwner = state.oneOwner && state.read.answered
	}
	if state.person != nil {
		row := state.personRow()
		snapshot.Person = &SidecarTeamPerson{Row: row, RemoveReasonId: state.notRemovable(row.Key), RoleReasonId: state.notRoleChangeable(row), CanSuspend: state.endable(row), CanRestore: state.restorable(row)}
	}
	if state.removal != nil {
		snapshot.Removal = state.removal.snapshot()
		snapshot.Removal.CanSuspend = state.suspendable(state.removal.memberId)
	}
	if state.roleChange != nil {
		snapshot.RoleChange = state.roleChange.snapshot()
	}
	if state.suspension != nil {
		snapshot.Suspension = state.suspension.snapshot()
	}
	return snapshot
}

// The row of the person whose page is open, as the list has it now.
func (self *sidecarTeamPeopleState) personRow() *SidecarTeamPersonRow {
	if i := sidecarRowIndex(self.window.rows, self.person.Key); 0 <= i {
		return self.window.rows[i]
	}
	return self.person
}

func (self *sidecarTeamRemoval) snapshot() *SidecarTeamRemoval {
	snapshot := &SidecarTeamRemoval{
		Id:          self.id,
		MemberId:    self.memberId,
		Email:       self.email,
		StateId:     self.step,
		SignatureId: SidecarTeamSignatureNone,

		UnsignedMemberIds: NewStringList(),
		InboxKeys:         NewSidecarInboxKeysLossList(),
	}
	if self.err != nil {
		snapshot.UnsignedMemberIds.addAll(self.err.unsignedMemberIds...)
	}
	if plan := self.plan; plan != nil {
		snapshot.RoleId = plan.role
		snapshot.SignaturesNeeded, snapshot.NeedsOwner = int64(plan.signatureCount), plan.needsOwner
		snapshot.DeviceCount = int64(len(plan.deviceIds))
		snapshot.AgentCount = int64(len(plan.agentIds))
		snapshot.ProjectCount = int64(len(plan.repoIds))
		snapshot.InboxKeys = plan.losses.list()
		snapshot.AsksLoseKeys, snapshot.LosesKeys, snapshot.CanConfirm = plan.losses.holds(), self.losesKeys, self.confirmable()
	}
	if outcome := self.outcome; outcome != nil {
		snapshot.SignatureId = outcome.signature
		snapshot.EndedDeviceCount = outcome.endedDeviceCount
		snapshot.EndedKeyCount = outcome.endedKeyCount
		snapshot.KeyStillAdmits = outcome.keyStillAdmits
	}
	snapshot.ErrorId, snapshot.ErrorMessage = self.err.snapshot()
	return snapshot
}
