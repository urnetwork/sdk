//go:build !ios_extension

package sdk

// sidecar_team_group_roles_view_controller.go -- roles that follow a group at the
// Team's identity provider (DESIGN-UI.md's TM8, "Groups and roles"): which group
// stands for which role, who waits to get a role because their group has it, and what
// the provider took away since.
//
//   - A role follows one group at the most, and a group stands for one role. The pair is
//     in the Team's signed access policy, so the server learns neither of them.
//   - What the provider says reaches the Team through the server, which could say
//     anything. So nobody gets a role by it alone: a person who may give that role
//     confirms everybody by name, once, in one press for all of them.
//   - Losing one is the other way round. Somebody who leaves the group at the provider
//     loses the role by themselves, at the next run of the directory sync or at their
//     next sign-in, with no press.
//   - Owner is no role a group can stand for. Nobody becomes one by a group, and none is
//     taken away by one.
//   - An Admin's going never lowers how many signatures the Team asks. Where it would,
//     the person is listed under Leaving and an Owner or Admin decides.
//   - What a change does step by step, and what of it is signed, is the core's
//     (sidecar's directory_roles_run.go).

import (
	"context"
	"maps"
	"slices"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamGroupRolesViewListener interface {
	TeamGroupRolesChanged()
}

// What told of a group (SidecarTeamProviderGroup.SourceId).
const (
	// the directory sync, which tells of a change when it happens
	SidecarTeamGroupBySync = "sync"
	// the people's own sign-ins, which tell of it at the next one
	SidecarTeamGroupBySignIn = "sign_in"
)

// What a press on the page does (SidecarTeamGroupRolesChange.ActId).
const (
	// a role follows a group from then on
	SidecarTeamGroupFollow = "follow"
	// it follows none any more. Whoever has the role keeps it
	SidecarTeamGroupUnfollow = "unfollow"
	// the chosen people get the role of their group
	SidecarTeamGroupGive = "give"
	// a person who left the group loses the role, where that takes a person's word
	SidecarTeamGroupTake = "take"
)

// Why a person who waits can't be given the role now, or somebody who leaves is still
// there (SidecarTeamGroupPerson.ReasonId). Why nobody can be given or lose one here is
// SidecarTeamGroupRolesSnapshot.ChangeReasonId, with the SidecarTeamNot* values.
const (
	// none of their devices is let in, and the role needs one
	SidecarTeamGroupNoDevice = "no_device"
	// another change of the Team's admins waits for its signatures
	SidecarTeamGroupWaits = "waits"
	// it would lower how many signatures the Team asks
	SidecarTeamGroupSignatures = "signatures"
	// they are an Owner, whom no group changes
	SidecarTeamGroupOwner = "owner"
	// two groups they are in stand for two built-in roles, and the first one counts
	SidecarTeamGroupOtherRole = "other_role"
)

// Why a change was not made (SidecarTeamGroupRolesChange.ErrorId), beside the refusals
// that a change of a role and of the rules have: the access policy doesn't take it, as
// where it still names somebody who left the Team. The access rules' page says what.
const SidecarTeamGroupErrorPolicy = "policy_refused"

// A waiting change: from then on a role follows a group at the provider, so whoever
// leaves the group loses the role, or it follows none any more
// (SidecarTeamAccessChange.ChangeId, Follows and FollowGroup).
const SidecarTeamChangeRoleFollow = "role_follow"

// A group at the provider.
type SidecarTeamProviderGroup struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// as the provider calls it: other people's words
	Name string `json:"name"`
	// a SidecarTeamGroupBy* value
	SourceId string `json:"source_id"`
	// its people who are in the Team, and those who aren't
	PersonCount  int64 `json:"person_count"`
	OutsideCount int64 `json:"outside_count"`
	// the role that follows it, nil for none
	Role *SidecarTeamAccessChoice `json:"role"`
	// a role follows it and the provider doesn't tell of it any more
	Gone bool `json:"gone"`
	// the policy names the role for it and the Owners and Admins haven't signed that it
	// follows, so nobody loses the role by leaving. Choosing the role again signs it
	Unsigned bool `json:"unsigned"`
}

func (self *SidecarTeamProviderGroup) rowKey() string {
	return self.Key
}

func (self *SidecarTeamProviderGroup) rowVersion() *int64 {
	return &self.Version
}

type SidecarTeamProviderGroupList struct {
	exportedList[*SidecarTeamProviderGroup]
}

// A person whose group and role differ.
type SidecarTeamGroupPerson struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// as the server has it: other people's words
	Email string                   `json:"email"`
	Group string                   `json:"group"`
	Role  *SidecarTeamAccessChoice `json:"role"`
	// when the provider said so
	SinceMillis int64 `json:"since_millis"`
	// waiting people: the row's switch is on
	Chosen bool `json:"chosen"`
	// waiting people: why the row has no switch, "" where it has one. Leaving people: why
	// the role isn't gone by itself, "" for no cause that is known. A SidecarTeamGroup*
	// value above
	ReasonId string `json:"reason_id"`
	// people who left: the role goes once a device that has its keys is on, and at the latest
	// then; 0 for one who loses it without that wait
	KeysUntilMillis int64 `json:"keys_until_millis"`
	// leaving people: the row has the button, whatever its reason
	CanTake bool `json:"can_take"`
}

func (self *SidecarTeamGroupPerson) rowKey() string {
	return self.Key
}

func (self *SidecarTeamGroupPerson) rowVersion() *int64 {
	return &self.Version
}

type SidecarTeamGroupPersonList struct {
	exportedList[*SidecarTeamGroupPerson]
}

// A change that is shown, sent, or done.
type SidecarTeamGroupRolesChange struct {
	Id int64 `json:"id"`
	// a SidecarTeamGroup* value above: follow, unfollow, give or take
	ActId string `json:"act_id"`
	// SidecarTeamStepConfirm, and on
	StateId string `json:"state_id"`
	// follow and unfollow
	Group string                   `json:"group"`
	Role  *SidecarTeamAccessChoice `json:"role"`
	// follow: the role manages the Team, so the Owners and Admins sign that it follows
	// the group, and one of their devices may take it from somebody who left
	Manages bool `json:"manages"`
	// follow: how many people of the group don't have the role, and how many have the role
	// and aren't in the group. Those keep it: the provider never said that they left
	LackCount   int64 `json:"lack_count"`
	BesideCount int64 `json:"beside_count"`
	// follow: who has the role though the provider took them out of the group earlier. They
	// lose it as soon as it follows, so the page names them before the yes. One with a
	// ReasonId keeps it until a person takes it
	Losing *SidecarTeamGroupPersonList `json:"losing"`
	// follow: the group is known from sign-ins alone, and a sign-in in which the provider
	// names no groups counts as one of somebody who is in none: they lose the role
	BySignIn bool `json:"by_sign_in"`
	// give and take: whom
	People *SidecarTeamGroupPersonList `json:"people"`
	// how many signatures it takes, over 1 it waits for the other Owners and Admins, and
	// whether it is waiting for them now that it is done
	NeededCount int64 `json:"needed_count"`
	Waits       bool  `json:"waits"`
	// done: signed on this device, and whether it arrived isn't known, so it is sent again.
	// What else was asked for isn't begun, and stays in the page's lists
	Pending bool `json:"pending"`

	// what to think of twice, as the rules' page has it (SidecarTeamRulesChange). CanSend
	// takes the person's yes (SetChangeUnderstood) where one of them is Hard
	Warnings        *SidecarTeamRulesWarningList `json:"warnings"`
	NeedsUnderstood bool                         `json:"needs_understood"`
	Understood      bool                         `json:"understood"`
	// give and take: what it does to the addresses of the Team's devices, as the rules' page has it, nil for nothing
	Addresses *SidecarTeamAddressMoves `json:"addresses"`
	// give and take: what may be lost for good with the roles, as SidecarTeamRemoval has it.
	// SetChangeLosesKeys gives the yes that AsksLoseKeys waits for
	InboxKeys    *SidecarInboxKeysLossList `json:"inbox_keys"`
	AsksLoseKeys bool                      `json:"asks_lose_keys"`
	LosesKeys    bool                      `json:"loses_keys"`

	CanSend      bool   `json:"can_send"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
	// of SidecarTeamErrorPresence: a SidecarPresenceKey* value, "" where it is not known
	PresenceId string `json:"presence_id"`
}

// The page as it is now.
type SidecarTeamGroupRolesSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`

	// a provider or the directory sync is connected. Without one there is nothing to
	// follow, and the page says how to begin
	Connected bool `json:"connected"`
	// the directory sync is off, so a group is known from sign-ins alone
	SignInsOnly bool `json:"sign_ins_only"`

	Query  string                        `json:"query"`
	List   *SidecarListWindow            `json:"list"`
	Groups *SidecarTeamProviderGroupList `json:"groups"`
	// the group whose page is open, nil for none, and the roles it can stand for
	Group *SidecarTeamProviderGroup    `json:"group"`
	Roles *SidecarTeamAccessChoiceList `json:"roles"`

	// people whose group has a role that they lack, the longest first, how many are
	// chosen, and whether there are more than these
	Waiting     *SidecarTeamGroupPersonList `json:"waiting"`
	ChosenCount int64                       `json:"chosen_count"`
	HasMore     bool                        `json:"has_more"`
	// people who left the group, whom a person has to take the role from
	Leaving *SidecarTeamGroupPersonList `json:"leaving"`

	// why a group can't be given a role here, "" where it can
	ChangeReasonId string                       `json:"change_reason_id"`
	Change         *SidecarTeamGroupRolesChange `json:"change"`
}

// Who reads the page, and who changes anything on it: an Owner or an Admin, as every
// other change of somebody's role. The provider itself is an Owner's alone.
const (
	sidecarTeamGroupRolesActRead   = sidecarTeamActReadSettings
	sidecarTeamGroupRolesActChange = sidecarTeamActRemovePeople
)

var (
	_ sidecarListRow = (*SidecarTeamProviderGroup)(nil)
	_ sidecarListRow = (*SidecarTeamGroupPerson)(nil)
)

// How many of the waiting and of the leaving people the page lists. One press is about
// the rows that are shown, and the rest follow once those are done.
const sidecarTeamGroupPersonRowCount = 200

// A group at the provider, as the core has it.
type sidecarTeamGroup struct {
	// as the policy writes it, which names it at the core
	key          string
	name         string
	source       string
	gone         bool
	personCount  int64
	outsideCount int64
	roleKey      string
}

// A role that can follow a group.
type sidecarTeamGroupRole struct {
	// the page's key, as of SidecarTeamAccessRoleRow
	key  string
	kind string
	name string
	// the log says that it follows its group
	signed bool
}

// Somebody whose group and role differ.
type sidecarTeamGroupPerson struct {
	memberId  string
	email     string
	group     string
	groupName string
	roleKey   string
	since     int64
	reason    string
	keysUntil int64
}

func (self *sidecarTeamGroupPerson) key() string {
	return self.memberId + " " + self.roleKey
}

// What the core answers. Immutable.
type sidecarTeamGroupsRead struct {
	connected bool
	syncOn    bool
	more      bool
	mayChange bool
	groups    []*sidecarTeamGroup
	roles     []*sidecarTeamGroupRole
	waiting   []*sidecarTeamGroupPerson
	leaving   []*sidecarTeamGroupPerson
	// by the key of a role that the policy lets follow a group: who loses it as soon as the
	// log says so too
	losing map[string][]*sidecarTeamGroupPerson
}

func (self *sidecarTeamGroupsRead) role(key string) *sidecarTeamGroupRole {
	for _, role := range self.roles {
		if role.key == key {
			return role
		}
	}
	return nil
}

func (self *sidecarTeamGroupsRead) group(key string) *sidecarTeamGroup {
	for _, group := range self.groups {
		if group.key == key {
			return group
		}
	}
	return nil
}

// How many people wait whom somebody can give the role now.
func (self *sidecarTeamGroupsRead) givableCount() int64 {
	count := int64(0)
	for _, person := range self.waiting {
		if person.reason == "" {
			count += 1
		}
	}
	return count
}

func (self *sidecarTeamGroupRole) choice() *SidecarTeamAccessChoice {
	choice := &SidecarTeamAccessChoice{Key: self.key, KindId: self.kind}
	if self.kind == SidecarTeamAccessBuiltIn {
		choice.RoleId = self.name
	} else {
		choice.Name = sidecarViewLine(self.name)
	}
	return choice
}

// What the person asks for.
type sidecarTeamGroupsAsked struct {
	act string
	// follow and unfollow
	roleKey string
	group   string
	// give and take
	people []*sidecarTeamGroupPerson
}

// What it does, as the core planned it. Immutable.
type sidecarTeamGroupsPlan struct {
	group       string
	manages     bool
	lackCount   int64
	besideCount int64
	losing      []*sidecarTeamGroupPerson
	bySignIn    bool
	people      []*sidecarTeamGroupPerson
	neededCount int64
	// what of the access policy's save to think of twice, and the policy that names whom it is about
	warnings []*sidecarTeamRulesPlanWarning
	access   *sidecarTeamAccess
	// what it does to the addresses of the Team's devices, nil for nothing
	addresses *sidecarTeamAddressMoves
	// what may be lost for good with the roles
	losses sidecarInboxKeysLosses
	// the source's own, which its signature takes
	planned any
}

// What signing it did. Immutable.
type sidecarTeamGroupsSigned struct {
	waits   bool
	pending bool
}

// The provider's groups and the changes of them. Safe for concurrent use.
type sidecarTeamGroupsSource interface {
	sidecarTeamSource
	directoryGroups(ctx context.Context) (*sidecarTeamGroupsRead, error)
	// signs nothing
	planGroups(ctx context.Context, asked *sidecarTeamGroupsAsked) (*sidecarTeamGroupsPlan, error)
	// signs what plan says, step by step. losesKeys is the person's yes to its losses
	signGroups(ctx context.Context, plan *sidecarTeamGroupsPlan, losesKeys bool) (*sidecarTeamGroupsSigned, error)
}

// A change in the state. Immutable.
type sidecarTeamGroupsChange struct {
	id    int64
	asked *sidecarTeamGroupsAsked
	step  string
	plan  *sidecarTeamGroupsPlan
	// the person said yes to the warnings that ask one
	understood bool
	// the person said yes to the keys that go for good
	losesKeys bool
	signed    *sidecarTeamGroupsSigned
	err       *sidecarTeamError
}

func (self *sidecarTeamGroupsChange) hard() bool {
	return self.plan != nil && slices.ContainsFunc(self.plan.warnings, func(warning *sidecarTeamRulesPlanWarning) bool { return warning.hard })
}

func (self *sidecarTeamGroupsChange) asksLoseKeys() bool {
	return self.plan != nil && self.plan.losses.holds()
}

func (self *sidecarTeamGroupsChange) canSend() bool {
	return self.step == SidecarTeamStepConfirm && (self.understood || !self.hard()) && (self.losesKeys || !self.asksLoseKeys())
}

type sidecarTeamGroupRolesState struct {
	read     sidecarRead
	teamRead sidecarRead
	facts    *sidecarTeamFacts
	held     *sidecarTeamGroupsRead

	query string
	limit int
	rows  sidecarWindow[SidecarTeamProviderGroup]
	// the key of the group whose page is open, "" for none
	groupKey string
	// the keys of the waiting people that are chosen
	chosen map[string]bool

	waiting sidecarWindow[SidecarTeamGroupPerson]
	leaving sidecarWindow[SidecarTeamGroupPerson]
	change  *sidecarTeamGroupsChange
}

// Why the person can't change anything here, "" where they can.
func (self *sidecarTeamGroupRolesState) notChangeable() string {
	if self.facts == nil || self.facts.refused != nil {
		return SidecarTeamNotUnread
	}
	if reason := self.facts.standing.not(sidecarTeamGroupRolesActChange); reason != "" {
		return reason
	}
	switch {
	case self.held == nil:
		return SidecarTeamNotUnread
	case !self.held.mayChange:
		return SidecarTeamNotRole
	}
	return ""
}

func (self *sidecarTeamGroupRolesState) sending() bool {
	return self.change != nil && self.change.step == SidecarTeamStepSending
}

// The controller. Safe for concurrent use.
type SidecarTeamGroupRolesViewController struct {
	*sidecarView[sidecarTeamGroupRolesState]
	source sidecarTeamGroupsSource

	// the goroutine's own
	reading       *sidecarTeamReading[sidecarTeamGroupRolesState]
	reader        *sidecarReader[sidecarTeamGroupRolesState, *sidecarTeamGroupsRead]
	pace          sidecarViewPace
	asks          sidecarViewAsks
	sends         sidecarViewSends
	nextId        int64
	rowKeeper     sidecarRowKeeper[SidecarTeamProviderGroup]
	waitingKeeper sidecarRowKeeper[SidecarTeamGroupPerson]
	leavingKeeper sidecarRowKeeper[SidecarTeamGroupPerson]
}

// The provider's groups and the roles that follow them, for the Team of the person
// signed in to api. Close it with the screen.
func (self *Sidecar) OpenTeamGroupRolesViewController(api *Api) *SidecarTeamGroupRolesViewController {
	return newSidecarTeamGroupRolesViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api))
}

func newSidecarTeamGroupRolesViewController(ctx context.Context, source sidecarTeamGroupsSource, member sidecarViewMember) *SidecarTeamGroupRolesViewController {
	self := &SidecarTeamGroupRolesViewController{source: source}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamGroupRolesState{limit: sidecarTeamAccessPageRowCount}, sidecarViewHooks[sidecarTeamGroupRolesState]{
		member: member,
		left: func(state *sidecarTeamGroupRolesState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: func() { self.reading.start() },
		stop:  func() { self.dropChange() },
	})
	self.reader = &sidecarReader[sidecarTeamGroupRolesState, *sidecarTeamGroupsRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamGroupRolesState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarTeamGroupsRead, error) {
			read, err := self.source.directoryGroups(ctx)
			if err != nil {
				return nil, sidecarTeamReadError(err, false)
			}
			return read, nil
		},
		set: func(state *sidecarTeamGroupRolesState, read *sidecarTeamGroupsRead) bool {
			state.held = read
			self.show(state)
			return false
		},
		done: func(err error) {
			if err != nil && self.current().read.hidden != "" {
				self.clear()
			}
		},
	}
	self.reading = &sidecarTeamReading[sidecarTeamGroupRolesState]{
		view: self.sidecarView, source: source,
		readOf:  func(state *sidecarTeamGroupRolesState) *sidecarRead { return &state.teamRead },
		factsOf: func(state *sidecarTeamGroupRolesState) **sidecarTeamFacts { return &state.facts },
		moved:   self.moved,
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamGroupRolesViewController) AddListener(listener SidecarTeamGroupRolesViewListener) Sub {
	return self.listen(listener.TeamGroupRolesChanged)
}

func (self *SidecarTeamGroupRolesViewController) sees(facts *sidecarTeamFacts) bool {
	return facts != nil && facts.refused == nil && facts.standing.sees(sidecarTeamGroupRolesActRead)
}

// The Team was read, or its config moved: the groups are read with it, for who may see
// them alone.
func (self *SidecarTeamGroupRolesViewController) moved(facts *sidecarTeamFacts) {
	if !self.sees(facts) {
		self.reader.drop()
		self.clear()
		self.change(func(state *sidecarTeamGroupRolesState) {
			state.read = sidecarRead{}
			if facts.refused == nil {
				state.read.fail(facts.notSeen(sidecarTeamGroupRolesActRead), time.Time{})
			}
		})
		return
	}
	self.set(func(state *sidecarTeamGroupRolesState) {
		if state.read.hidden == SidecarReadNotAllowed {
			state.read = sidecarRead{}
		}
	})
	sidecarViewPaced(self.sidecarView, &self.pace, func() { self.reader.ask(false) })
}

// Takes everything off the page.
func (self *SidecarTeamGroupRolesViewController) clear() {
	self.dropChange()
	if self.current().held == nil {
		return
	}
	self.set(func(state *sidecarTeamGroupRolesState) { state.held, state.chosen = nil, nil })
}

// Works out what is shown. On the view's goroutine.
func (self *SidecarTeamGroupRolesViewController) show(state *sidecarTeamGroupRolesState) {
	held := state.held
	if held == nil {
		held = &sidecarTeamGroupsRead{}
	}
	rows, matchCount := []*SidecarTeamProviderGroup{}, 0
	query := sidecarTeamAccessQuery(state.query)
	for _, group := range held.groups {
		if !sidecarTeamAccessFinds(query, group.name) {
			continue
		}
		if matchCount += 1; matchCount <= state.limit {
			rows = append(rows, held.groupRow(group))
		}
	}
	state.rows = self.rowKeeper.keep(&state.rows, rows, matchCount)

	chosen := map[string]bool{}
	waiting := []*SidecarTeamGroupPerson{}
	for _, person := range held.waiting[:min(len(held.waiting), sidecarTeamGroupPersonRowCount)] {
		row := held.personRow(person)
		// somebody who can't be given the role any more isn't chosen either
		if row.Chosen = state.chosen[row.Key] && row.ReasonId == ""; row.Chosen {
			chosen[row.Key] = true
		}
		waiting = append(waiting, row)
	}
	state.chosen = chosen
	state.waiting = self.waitingKeeper.keep(&state.waiting, waiting, len(held.waiting))

	leaving := []*SidecarTeamGroupPerson{}
	for _, person := range held.leaving[:min(len(held.leaving), sidecarTeamGroupPersonRowCount)] {
		row := held.personRow(person)
		// another change of the admins would take the place of the one that waits
		row.CanTake = state.notChangeable() == "" && row.ReasonId != SidecarTeamGroupWaits
		leaving = append(leaving, row)
	}
	state.leaving = self.leavingKeeper.keep(&state.leaving, leaving, len(held.leaving))
}

func (self *sidecarTeamGroupsRead) groupRow(group *sidecarTeamGroup) *SidecarTeamProviderGroup {
	row := &SidecarTeamProviderGroup{
		Key: group.key, Name: sidecarViewLine(group.name), SourceId: group.source, PersonCount: group.personCount, OutsideCount: group.outsideCount, Gone: group.gone,
	}
	if role := self.role(group.roleKey); role != nil {
		row.Role, row.Unsigned = role.choice(), !role.signed
	}
	return row
}

func (self *sidecarTeamGroupsRead) personRow(person *sidecarTeamGroupPerson) *SidecarTeamGroupPerson {
	row := &SidecarTeamGroupPerson{
		Key: person.key(), Email: sidecarViewLine(person.email), Group: sidecarViewLine(person.groupName), SinceMillis: person.since, ReasonId: person.reason,
		KeysUntilMillis: person.keysUntil,
	}
	if role := self.role(person.roleKey); role != nil {
		row.Role = role.choice()
	}
	return row
}

func (self *SidecarTeamGroupRolesViewController) set(change func(state *sidecarTeamGroupRolesState)) {
	sidecarViewSet(self.sidecarView, func(state *sidecarTeamGroupRolesState) {
		change(state)
		self.show(state)
	})
}

// Reads again, as the person asked.
func (self *SidecarTeamGroupRolesViewController) Refresh() {
	self.do(self.refresh)
}

func (self *SidecarTeamGroupRolesViewController) refresh() {
	if self.sees(self.current().facts) {
		self.reader.ask(true)
	}
	self.reading.refresh()
}

// The groups whose name has query in it.
func (self *SidecarTeamGroupRolesViewController) SetQuery(query string) {
	self.do(func() {
		self.set(func(state *sidecarTeamGroupRolesState) {
			state.query, state.limit = query, sidecarTeamAccessPageRowCount
		})
	})
}

// More groups of the list.
func (self *SidecarTeamGroupRolesViewController) LoadOlder() {
	self.do(func() {
		self.set(func(state *sidecarTeamGroupRolesState) {
			if state.rows.hasOlder {
				state.limit += sidecarTeamAccessPageRowCount
			}
		})
	})
}

// Opens a group's page, by its key.
func (self *SidecarTeamGroupRolesViewController) OpenGroup(key string) {
	self.do(func() {
		self.dropChange()
		self.set(func(state *sidecarTeamGroupRolesState) { state.groupKey = key })
	})
}

func (self *SidecarTeamGroupRolesViewController) CloseGroup() {
	self.OpenGroup("")
}

// Asks that the open group's role is the one of that key, "" for none. The change is
// shown first.
func (self *SidecarTeamGroupRolesViewController) ChooseRole(roleKey string) {
	self.do(func() {
		state := self.current()
		if state.held == nil {
			return
		}
		group := state.held.group(state.groupKey)
		if group == nil {
			return
		}
		asked := &sidecarTeamGroupsAsked{act: SidecarTeamGroupFollow, roleKey: roleKey, group: group.key}
		role := state.held.role(roleKey)
		switch {
		case roleKey == "" && group.roleKey == "":
			return
		case roleKey == "":
			asked.act, asked.roleKey = SidecarTeamGroupUnfollow, group.roleKey
		case role == nil || group.gone || group.roleKey == roleKey && role.signed:
			return
		}
		self.openChange(asked)
	})
}

// Whether a person who waits is among those that Give is about.
func (self *SidecarTeamGroupRolesViewController) ChoosePerson(key string, on bool) {
	self.do(func() {
		self.set(func(state *sidecarTeamGroupRolesState) {
			state.chosen = maps.Clone(state.chosen)
			state.chosen[key] = on
		})
	})
}

// Every row that has a switch.
func (self *SidecarTeamGroupRolesViewController) ChooseAll(on bool) {
	self.do(func() {
		self.set(func(state *sidecarTeamGroupRolesState) {
			state.chosen = map[string]bool{}
			for _, row := range state.waiting.rows {
				state.chosen[row.Key] = on
			}
		})
	})
}

// Shows what giving the chosen people their role does.
func (self *SidecarTeamGroupRolesViewController) OpenGive() {
	self.do(func() {
		state := self.current()
		if state.held == nil {
			return
		}
		asked := &sidecarTeamGroupsAsked{act: SidecarTeamGroupGive}
		for _, person := range state.held.waiting {
			if state.chosen[person.key()] {
				asked.people = append(asked.people, person)
			}
		}
		if len(asked.people) != 0 {
			self.openChange(asked)
		}
	})
}

// Shows what taking the role from one who left does, by their key under Leaving.
func (self *SidecarTeamGroupRolesViewController) OpenTake(key string) {
	self.do(func() {
		state := self.current()
		if state.held == nil {
			return
		}
		i := slices.IndexFunc(state.held.leaving, func(person *sidecarTeamGroupPerson) bool { return person.key() == key })
		if 0 <= i && state.held.leaving[i].reason != SidecarTeamGroupWaits {
			self.openChange(&sidecarTeamGroupsAsked{act: SidecarTeamGroupTake, people: state.held.leaving[i : i+1 : i+1]})
		}
	})
}

func (self *SidecarTeamGroupRolesViewController) setChange(change *sidecarTeamGroupsChange) {
	self.change(func(state *sidecarTeamGroupRolesState) { state.change = change })
}

// Works out what asked does, and shows it. In place of a change that is open and not
// being sent.
func (self *SidecarTeamGroupRolesViewController) openChange(asked *sidecarTeamGroupsAsked) {
	if state := self.current(); state.notChangeable() != "" || state.sending() {
		return
	}
	self.asks.drop()
	self.nextId += 1
	checking := &sidecarTeamGroupsChange{id: self.nextId, asked: asked, step: SidecarTeamStepChecking}
	self.setChange(checking)
	sidecarViewAsk(self.sidecarView, &self.asks, func(ctx context.Context) (*sidecarTeamGroupsPlan, error) {
		return self.source.planGroups(ctx, asked)
	}, func(plan *sidecarTeamGroupsPlan, err error) {
		next := *checking
		if next.step, next.plan = SidecarTeamStepConfirm, plan; err != nil {
			next.step, next.plan, next.err = SidecarTeamStepFailed, nil, sidecarTeamErrorOf(err)
			// what is shown isn't so any more
			self.reader.ask(false)
		}
		self.setChange(&next)
	})
}

// Does what is shown, by its Id. It asks for the unlock of this device where the Team's
// log asks one.
func (self *SidecarTeamGroupRolesViewController) ConfirmChange(id int64) {
	self.do(func() {
		state := self.current()
		change := state.change
		if change == nil || change.id != id || !change.canSend() || state.notChangeable() != "" {
			return
		}
		sending := *change
		sending.step = SidecarTeamStepSending
		self.setChange(&sending)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarTeamGroupsSigned, error) {
			return self.source.signGroups(ctx, sending.plan, sending.losesKeys)
		}, func(signed *sidecarTeamGroupsSigned, err error) {
			if held := self.current().change; held == nil || held.id != id {
				// the person signed out meanwhile
				return
			}
			next := sending
			next.step, next.signed = SidecarTeamStepDone, signed
			if err != nil {
				// what was made before it stays, and the lists say what is left
				next.step, next.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
			}
			self.setChange(&next)
			self.refresh()
		})
	})
}

// The person's yes to the warnings of the change that is shown, or its end.
func (self *SidecarTeamGroupRolesViewController) SetChangeUnderstood(id int64, understood bool) {
	self.do(func() {
		if change := self.current().change; change != nil && change.id == id && change.step == SidecarTeamStepConfirm {
			next := *change
			next.understood = understood
			self.setChange(&next)
		}
	})
}

// The person's yes, or its end, to the keys that the change shown loses for good.
func (self *SidecarTeamGroupRolesViewController) SetChangeLosesKeys(id int64, loses bool) {
	self.do(func() {
		if change := self.current().change; change != nil && change.id == id && change.step == SidecarTeamStepConfirm && change.asksLoseKeys() {
			next := *change
			next.losesKeys = loses
			self.setChange(&next)
		}
	})
}

func (self *SidecarTeamGroupRolesViewController) CloseChange(id int64) {
	self.do(func() {
		if change := self.current().change; change != nil && change.id == id {
			self.dropChange()
		}
	})
}

// Closes a change that is not being sent.
func (self *SidecarTeamGroupRolesViewController) dropChange() {
	self.asks.drop()
	if state := self.current(); state.change != nil && !state.sending() {
		self.setChange(nil)
	}
}

// The snapshot now, whole.
func (self *SidecarTeamGroupRolesViewController) GetSnapshot() *SidecarTeamGroupRolesSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, its rows whole where they changed since version.
func (self *SidecarTeamGroupRolesViewController) GetSnapshotSince(version int64) *SidecarTeamGroupRolesSnapshot {
	state, nowVersion, before := self.since(version)
	var heldRows *sidecarWindow[SidecarTeamProviderGroup]
	if before != nil {
		heldRows = &before.rows
	}
	groups := &SidecarTeamProviderGroupList{}
	snapshot := &SidecarTeamGroupRolesSnapshot{
		Version: nowVersion, Read: sidecarTeamAccessReadState(&state.read, &state.teamRead, state.facts),
		Query: state.query, List: sidecarListWindowOf(&state.rows, heldRows, groups.Add), Groups: groups, Roles: &SidecarTeamAccessChoiceList{},
		Waiting: &SidecarTeamGroupPersonList{}, Leaving: &SidecarTeamGroupPersonList{}, HasMore: state.waiting.hasOlder,
		ChangeReasonId: state.notChangeable(),
	}
	for _, row := range state.waiting.rows {
		snapshot.Waiting.Add(row)
		if row.Chosen {
			snapshot.ChosenCount += 1
		}
	}
	for _, row := range state.leaving.rows {
		snapshot.Leaving.Add(row)
	}
	held := state.held
	if held == nil {
		return snapshot
	}
	snapshot.Connected, snapshot.SignInsOnly = held.connected, held.connected && !held.syncOn
	snapshot.HasMore = snapshot.HasMore || held.more
	if group := held.group(state.groupKey); group != nil {
		snapshot.Group = held.groupRow(group)
	}
	for _, role := range held.roles {
		snapshot.Roles.Add(role.choice())
	}
	if state.change != nil {
		snapshot.Change = held.changeShown(state.change, state.facts, snapshot.ChangeReasonId)
	}
	return snapshot
}

func (self *sidecarTeamGroupsRead) changeShown(change *sidecarTeamGroupsChange, facts *sidecarTeamFacts, reasonId string) *SidecarTeamGroupRolesChange {
	shown := &SidecarTeamGroupRolesChange{
		Id: change.id, ActId: change.asked.act, StateId: change.step, People: &SidecarTeamGroupPersonList{}, Losing: &SidecarTeamGroupPersonList{}, Warnings: &SidecarTeamRulesWarningList{},
		NeedsUnderstood: change.hard(), Understood: change.understood, CanSend: change.canSend() && reasonId == "",
		InboxKeys: NewSidecarInboxKeysLossList(), AsksLoseKeys: change.asksLoseKeys(), LosesKeys: change.losesKeys,
	}
	if signed := change.signed; signed != nil {
		shown.Waits, shown.Pending = signed.waits, signed.pending
	}
	if role := self.role(change.asked.roleKey); role != nil {
		shown.Role = role.choice()
	}
	if group := self.group(change.asked.group); group != nil {
		shown.Group = sidecarViewLine(group.name)
	}
	people := change.asked.people
	if plan := change.plan; plan != nil {
		if plan.group != "" {
			shown.Group = sidecarViewLine(plan.group)
		}
		shown.Manages, shown.LackCount, shown.BesideCount, shown.NeededCount = plan.manages, plan.lackCount, plan.besideCount, plan.neededCount
		people, shown.InboxKeys = plan.people, plan.losses.list()
		shown.BySignIn = plan.bySignIn
		for _, person := range plan.losing {
			shown.Losing.Add(self.personRow(person))
		}
		if len(plan.warnings) != 0 || plan.addresses != nil {
			book := newSidecarTeamAccessBook(plan.access, facts)
			shown.Warnings, shown.Addresses = book.warnings(plan.warnings), book.addressMoves(plan.addresses, nil)
		}
	}
	for _, person := range people {
		shown.People.Add(self.personRow(person))
	}
	shown.ErrorId, shown.ErrorMessage = change.err.snapshot()
	shown.PresenceId = change.err.presence()
	return shown
}

// Reads how many people wait for the role of their group, for the row that opens this
// page (SidecarTeamSignInSnapshot.GroupsWaitingCount). A read that fails leaves the row
// without a count: the page itself says why.
func newSidecarTeamGroupsWaitingReader(view *sidecarView[sidecarTeamSignInState], source sidecarTeamGroupsSource) *sidecarReader[sidecarTeamSignInState, int64] {
	return &sidecarReader[sidecarTeamSignInState, int64]{
		view:   view,
		readOf: func(state *sidecarTeamSignInState) *sidecarRead { return &state.groupsRead },
		read: func(ctx context.Context) (int64, error) {
			read, err := source.directoryGroups(ctx)
			if err != nil {
				return 0, nil
			}
			return read.givableCount(), nil
		},
		set: func(state *sidecarTeamSignInState, count int64) bool {
			state.groupsWaiting = count
			return false
		},
	}
}

// Why the page of groups and roles isn't offered from the sign-in's, "" where it is.
func (self *sidecarTeamSignInState) groupsReason() string {
	if self.facts == nil || self.facts.refused != nil {
		return SidecarTeamNotUnread
	}
	if self.facts.standing.sees(sidecarTeamGroupRolesActRead) {
		// what it shows without a connection, it says itself
		return ""
	}
	return self.facts.standing.not(sidecarTeamGroupRolesActRead)
}

// The Team was read, or its config moved: who waits is counted again, for who may see it.
func (self *SidecarTeamSignInViewController) countGroups(sees bool) {
	if self.groupsReader == nil {
		return
	}
	if !sees {
		self.groupsReader.drop()
		self.change(func(state *sidecarTeamSignInState) { state.groupsWaiting = 0 })
		return
	}
	sidecarViewPaced(self.sidecarView, &self.groupsPace, func() { self.groupsReader.ask(false) })
}
