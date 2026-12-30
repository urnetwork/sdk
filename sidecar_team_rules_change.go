//go:build !ios_extension

package sdk

// sidecar_team_rules_change.go -- a change of the Team's access rules on their page
// (DESIGN-UI.md's TM7; DESIGN §8.8): what exactly it changes, shown to be confirmed,
// then its save by that plan alone.
//
//   - The core works the change out on the policy in force and says every rule that
//     the save adds and takes out, as the policy writes them. The save names that
//     plan, so a policy that changed meanwhile is not written over: StateId is then
//     SidecarTeamRulesStepChanged, and the person asks for the change again.
//   - A save can end without an answer, at a time limit or as the daemon goes. ErrorId is
//     then SidecarTeamErrorUnknown, since the policy may have it. The policy is read
//     again before the next save, and what it has of the draft leaves the draft, so that
//     no rule is added twice.
//   - The person's own edits of the rules (sidecar_team_rules_draft.go) are one
//     change: every rule before and after, who gains and who loses what, and what to
//     think of twice. A warning that is Hard takes a yes of its own (Understood).
//   - Where the policy can't be saved as it would be, StateId is
//     SidecarTeamRulesStepBlocked and the change says why, with what puts it right: a
//     test of the policy that fails is taken out (RemoveCheck), and a person who left
//     the Team is taken out of the rules (DropDeparted). Either is an edit of the
//     draft, and the change is worked out again.
//   - Another change is the switch for people's own Bot sessions (owner decision
//     1144). On: "People can open their own Bot sessions on their other devices and
//     cloud computers." Below it: "When this is off, a person can't watch or steer a
//     session that runs on another of their devices or cloud computers. Their devices
//     still sync their own sessions, so they can read them and continue them there."

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Where the switch for people's own Bot sessions stands
// (SidecarTeamOwnSessions.StateId).
const (
	SidecarTeamOwnSessionsOn = "on"
	// rules let some people alone. Turning it on lets everyone, and turning it off
	// takes those rules out
	SidecarTeamOwnSessionsSome = "some"
	SidecarTeamOwnSessionsOff  = "off"
	// the network has not turned on what these sessions stand on
	SidecarTeamOwnSessionsEnclavesOff = "enclaves_off"
)

// Where the switch for approving with a computer's own unlock stands
// (SidecarTeamComputerUnlock.StateId).
const (
	SidecarTeamUnlockOn = "on"
	// off, but for what some rules let people ask for
	SidecarTeamUnlockSome = "some"
	SidecarTeamUnlockOff  = "off"
)

// Why the person can't turn it here (SidecarTeamOwnSessions.EditReasonId), beside
// a role's or an offline Team's reason and SidecarTeamOwnSessionsEnclavesOff: the
// Team has the rules that every Team has, and no policy of its own to change.
const SidecarTeamRulesNoPolicy = "no_policy"

// What a change does (SidecarTeamRulesChange.ChangeId).
const (
	SidecarTeamRulesOwnSessionsOn  = "own_sessions_on"
	SidecarTeamRulesOwnSessionsOff = "own_sessions_off"
	SidecarTeamRulesUnlockOn       = "computer_unlock_on"
	SidecarTeamRulesUnlockOff      = "computer_unlock_off"
	// the person's edits of the rules, or of a group's people
	SidecarTeamRulesEdits  = "rules_edit"
	SidecarTeamRulesPeople = "group_people"
	// a Team without a policy of its own takes the one that a new Team starts with
	SidecarTeamRulesStart = "rules_start"
)

// Where a change is (SidecarTeamRulesChange.StateId).
const (
	// it is being worked out
	SidecarTeamRulesStepReading = "reading"
	SidecarTeamRulesStepConfirm = "confirm"
	// it can't be saved as it is: Problems, Failed or Departed says why
	SidecarTeamRulesStepBlocked = "blocked"
	SidecarTeamRulesStepSaving  = "saving"
	SidecarTeamRulesStepDone    = "done"
	// the policy changed, or it stands so already: nothing was saved
	SidecarTeamRulesStepChanged = "changed"
	// the policy says all of it already, so there is nothing to save
	SidecarTeamRulesStepSame   = "same"
	SidecarTeamRulesStepFailed = "failed"
)

// What somebody gains or loses (SidecarTeamRulesEffect.KindId).
const (
	// To's devices, by Ports
	SidecarTeamRulesEffectReach = "reach"
	// other networks, through To's devices
	SidecarTeamRulesEffectRoute = "route"
	// each their own devices, by Ports, and other networks through them
	SidecarTeamRulesEffectOwn      = "own"
	SidecarTeamRulesEffectOwnRoute = "own_route"
	// Ways on What, or asking for them
	SidecarTeamRulesEffectResource = "resource"
	SidecarTeamRulesEffectAsk      = "ask"
	// owning the tag What: letting devices in as it. Whole people alone, as is approve
	SidecarTeamRulesEffectTag = "tag"
	// approving what others ask for: What, by Ways
	SidecarTeamRulesEffectApprove = "approve"
	// approving what they ask for themselves, so that nobody else has to: What, by Ways
	SidecarTeamRulesEffectApproveOwn = "approve_own"
)

// What to think of twice (SidecarTeamRulesWarning.WarningId).
const (
	// the person loses something that they reach
	SidecarTeamRulesWarnYou = "you_lose"
	// no admin reaches Subjects' devices any more
	SidecarTeamRulesWarnAdmins = "admins_lose"
	// no rule is left
	SidecarTeamRulesWarnNobody = "no_rules"
	// Subjects reach their own devices no more
	SidecarTeamRulesWarnOwn = "own_devices"
	// Parts outside the Team get something
	SidecarTeamRulesWarnOutside = "outside"
	// everybody in the Team reaches every device
	SidecarTeamRulesWarnEveryone = "everyone"
	// people may ask, and Parts, who would approve, are nobody
	SidecarTeamRulesWarnApprover = "nobody_approves"
	// Subjects get a role that follows a group at the sign-in provider, which Parts names:
	// whoever of them has left the group loses the role again within minutes
	SidecarTeamRulesWarnFollows = "follows_group"
)

// Why a change can't be saved here (SidecarTeamRulesChange.ErrorId), beside
// SidecarTeamErrorRole, SidecarTeamErrorPresence, SidecarTeamErrorFailed and, for a save
// that ended without an answer, SidecarTeamErrorUnknown: this device writes nothing of
// the network's config.
const SidecarTeamRulesErrorDevice = "not_config_writer"

// Of a switch: a test in the policy fails, which refuses any save until somebody
// changes the test or the rule.
const SidecarTeamRulesErrorTests = "tests_fail"

// The switch for people's own Bot sessions.
type SidecarTeamOwnSessions struct {
	// a SidecarTeamOwnSessions* value, "" where an older daemon does not say
	StateId string `json:"state_id"`
	// why the person can't turn it here, "" where they can
	EditReasonId string `json:"edit_reason_id"`
}

// The switch for approving a request of an agent on the person's own computer with
// that computer's unlock: Windows Hello, Touch ID or the password, for one request at
// a time (owner decision 1151). Once it is off, no request that is open then takes an
// unlock either: it stays open for another device of the person.
type SidecarTeamComputerUnlock struct {
	// a SidecarTeamUnlock* value, "" where an older daemon does not say
	StateId string `json:"state_id"`
	// why the person can't turn it here, "" where they can. With
	// SidecarTeamRulesNoPolicy each person decides on their own computer
	EditReasonId string `json:"edit_reason_id"`
	// how many rules that let people ask for something say otherwise than the switch:
	// with on they take no unlock, with some they do. The switch leaves them alone
	RuleCount int64 `json:"rule_count"`
}

// What of the Team's settings somebody changed (SidecarTeamLeftOut.RecordId).
const (
	SidecarTeamRecordServices = "service_settings"
	SidecarTeamRecordVersions = "versioning_rules"
	// the access rules, with all that belongs to them
	SidecarTeamRecordPolicy = "policy.hujson"
	// the addresses that the Team has on Bridge, and the shares it gave with them
	SidecarTeamRecordBridge = "bridge/block"
)

// Settings that a save leaves out, since the one who signed or saved them may not
// change them, or that it puts in force with its own.
type SidecarTeamLeftOut struct {
	// a SidecarTeamRecord* value
	RecordId string                    `json:"record_id"`
	Signer   *SidecarTeamAccessSubject `json:"signer"`
}

type SidecarTeamLeftOutList struct {
	exportedList[*SidecarTeamLeftOut]
}

// One rule or person that a change adds, changes, moves or takes out.
type SidecarTeamRulesChangeItem struct {
	// a SidecarTeamRulesMark* value
	MarkId string `json:"mark_id"`
	// SidecarTeamAccessRuleGrant or SidecarTeamAccessRuleRequest, SidecarTeamAccessOwn
	// for a role of the Team's own, "" for a group's person and for a test of the policy
	KindId string `json:"kind_id"`
	// the text in the policy with its comments, "" where there is none
	Before string `json:"before"`
	After  string `json:"after"`
	// a group's name, or a tag's, or an own role's, and whose address
	Group string `json:"group"`
	Email string `json:"email"`
	// of a role: the group at the sign-in provider that it follows from then on, or followed where the change takes it out,
	// as the provider called it; "" for none
	FollowsGroup string `json:"follows_group"`
}

type SidecarTeamRulesChangeItemList struct {
	exportedList[*SidecarTeamRulesChangeItem]
}

// People and devices that gain or lose the same.
type SidecarTeamRulesEffect struct {
	// a SidecarTeamRulesEffect* value
	KindId string `json:"kind_id"`
	// the first of them, and how many there are
	Who      *SidecarTeamAccessSubjectList `json:"who"`
	WhoCount int64                         `json:"who_count"`
	To       *SidecarTeamAccessSubjectList `json:"to"`
	ToCount  int64                         `json:"to_count"`
	// what it is about where that is no device, nil for none
	What *SidecarTeamRulePart `json:"what"`
	// DESIGN §8.4's names for what may be done, and the ports, none for every port
	Ways  *StringList `json:"ways"`
	Ports *StringList `json:"ports"`
}

type SidecarTeamRulesEffectList struct {
	exportedList[*SidecarTeamRulesEffect]
}

// A repo whose readers the change moves.
type SidecarTeamRulesRepo struct {
	RepoId string `json:"repo_id"`
	// how many devices may read it from then on, and how many may no longer
	AddedCount   int64 `json:"added_count"`
	RemovedCount int64 `json:"removed_count"`
}

type SidecarTeamRulesRepoList struct {
	exportedList[*SidecarTeamRulesRepo]
}

type SidecarTeamRulesWarning struct {
	// a SidecarTeamRulesWarn* value
	WarningId string `json:"warning_id"`
	// the change is saved only after the person said yes to it
	Hard bool `json:"hard"`
	// the first of whom it is about, and how many there are
	Subjects     *SidecarTeamAccessSubjectList `json:"subjects"`
	SubjectCount int64                         `json:"subject_count"`
	Parts        *SidecarTeamRulePartList      `json:"parts"`
}

type SidecarTeamRulesWarningList struct {
	exportedList[*SidecarTeamRulesWarning]
}

// A test of the policy that it would fail.
type SidecarTeamRulesFailedCheck struct {
	Key string `json:"key"`
	// whom the test asks for, and what it asks: a resource#action, "" for a test that
	// can't run at all
	Asker *SidecarTeamRulePart `json:"asker"`
	Check string               `json:"check"`
	// the test wants it allowed, else refused
	WantsAllowed bool `json:"wants_allowed"`
	// this device can't tell, and another may
	Unknown bool `json:"unknown"`
}

type SidecarTeamRulesFailedCheckList struct {
	exportedList[*SidecarTeamRulesFailedCheck]
}

// Somebody whom the policy names for the first time.
type SidecarTeamRulesPerson struct {
	Email    string `json:"email"`
	MemberId string `json:"member_id"`
	// a SidecarTeamRole* value
	RoleId      string `json:"role_id"`
	DeviceCount int64  `json:"device_count"`
}

type SidecarTeamRulesPersonList struct {
	exportedList[*SidecarTeamRulesPerson]
}

// Whether the addresses of a Team's devices move with their roles
// (SidecarTeamAddressMoves.StateId), as the core names it.
const (
	// a device whose role changes takes an address in the new one's range
	SidecarTeamAddressesMove = "on"
	// this save turns that on, for good
	SidecarTeamAddressesTurnOn = "ready"
	// every device keeps its address until the devices in Updates are updated
	SidecarTeamAddressesStay = "waiting"
)

// A device whose address lies elsewhere by the changed roles.
type SidecarTeamAddressMove struct {
	Device *SidecarTeamAccessSubject `json:"device"`
	// the address that it leaves
	Address string `json:"address"`
	// whose range it belongs in: a built-in role's SidecarTeamRole* value or an own
	// role's name, and both "" for a device that belongs in no role's
	RoleId string `json:"role_id"`
	Role   string `json:"role"`
	Range  string `json:"range"`
	// it keeps its address for now: no address is free there, or it changed its own
	// too often of late
	Waits bool `json:"waits"`
}

type SidecarTeamAddressMoveList struct {
	exportedList[*SidecarTeamAddressMove]
}

// What a save that changes a role does to the addresses of the Team's devices. A
// device that moves connects again.
type SidecarTeamAddressMoves struct {
	// a SidecarTeamAddresses* value
	StateId string `json:"state_id"`
	// while all of them stay, the first devices to update, and whether there are more
	Updates     *SidecarTeamAccessSubjectList `json:"updates"`
	MoreUpdates bool                          `json:"more_updates"`
	// the first devices whose address lies elsewhere, and how many there are
	Moves     *SidecarTeamAddressMoveList `json:"moves"`
	MoveCount int64                       `json:"move_count"`
}

// A change of the rules that is shown.
type SidecarTeamRulesChange struct {
	Id int64 `json:"id"`
	// what it does: SidecarTeamRulesOwnSessionsOn, SidecarTeamRulesOwnSessionsOff,
	// SidecarTeamRulesUnlockOn, SidecarTeamRulesUnlockOff, SidecarTeamRulesEdits, SidecarTeamRulesPeople or SidecarTeamRulesStart
	ChangeId string `json:"change_id"`
	// a SidecarTeamRulesStep* value
	StateId string `json:"state_id"`
	// the rules that the save of a switch adds and takes out, as the policy writes
	// them
	Added   *StringList `json:"added"`
	Removed *StringList `json:"removed"`
	// what others changed: LeftOut is dropped by the save, and Pending, which isn't in
	// force yet, comes in force with it
	LeftOut *SidecarTeamLeftOutList `json:"left_out"`
	Pending *SidecarTeamLeftOutList `json:"pending"`
	ErrorId string                  `json:"error_id"`
	// of SidecarTeamErrorPresence: a SidecarPresenceKey* value, "" where it is not known
	PresenceId string `json:"presence_id"`

	// of the person's own edits
	Items *SidecarTeamRulesChangeItemList `json:"items"`
	Gains *SidecarTeamRulesEffectList     `json:"gains"`
	Loses *SidecarTeamRulesEffectList     `json:"loses"`
	// how many more there are than Gains and Loses hold
	MoreEffectCount int64                        `json:"more_effect_count"`
	Warnings        *SidecarTeamRulesWarningList `json:"warnings"`
	// the person said yes to what is Hard among them (SetChangeUnderstood)
	NeedsUnderstood bool `json:"needs_understood"`
	Understood      bool `json:"understood"`
	CanConfirm      bool `json:"can_confirm"`
	// people whom the policy names for the first time
	People *SidecarTeamRulesPersonList `json:"people"`
	// how many repos other devices may read afterwards
	RepoCount int64 `json:"repo_count"`
	// the first of those repos, then the ones that can't seat a device
	Repos *SidecarTeamRulesRepoList `json:"repos"`
	// enclaves that an SSH rule names and lets nobody into yet
	ClosedEnclaves *SidecarTeamRulePartList `json:"closed_enclaves"`
	// what it does to the addresses of the Team's devices, nil where it changes no role
	Addresses *SidecarTeamAddressMoves `json:"addresses"`
	// why it can't be saved as it is
	Problems *SidecarTeamRuleProblemList      `json:"problems"`
	Failed   *SidecarTeamRulesFailedCheckList `json:"failed"`
	Departed *StringList                      `json:"departed"`
}

type sidecarTeamLeftOut struct {
	record   string
	memberId string
	deviceId string
}

// What the core worked a change out to be. Immutable.
type sidecarTeamRulesPlan struct {
	added   []string
	removed []string
	leftOut []sidecarTeamLeftOut
	pending []sidecarTeamLeftOut
	// names the plan at its save, "" where there is nothing to save
	digest string
	// this device can show the change and not save it
	previewOnly bool
	// of a switch: how many of the policy's own tests fail, which refuse its save
	failedTests int

	// of edits
	unchanged bool
	// an edit's rule is no more as the person saw it
	conflict    bool
	items       []*SidecarTeamRulesChangeItem
	problems    []*sidecarTeamRulesPlanProblem
	failed      []*sidecarTeamRulesPlanFailed
	departed    []string
	people      []*SidecarTeamRulesPerson
	effects     []*sidecarTeamRulesPlanEffect
	effectCount int
	warnings    []*sidecarTeamRulesPlanWarning
	repoCount   int64
	repos       []*SidecarTeamRulesRepo
	// what the ssh rules that let nobody in yet name
	closedEnclaves []string
	addresses      *sidecarTeamAddressMoves
	// the exact text of each rule that the edits add or change, once it is saved, by
	// the edit's serial
	texts map[int64]string
}

type sidecarTeamAddressMoves struct {
	stateId     string
	updateIds   []string
	moreUpdates bool
	moves       []*sidecarTeamAddressMove
	moveCount   int
}

type sidecarTeamAddressMove struct {
	deviceId string
	address  string
	// a built-in role's id, or an own role's
	builtIn      string
	roleId       string
	addressRange string
	waits        bool
}

// A problem of the edit at a place among those sent, -1 for none of them.
type sidecarTeamRulesPlanProblem struct {
	edit     int
	fieldId  string
	reasonId string
	value    string
}

type sidecarTeamRulesPlanFailed struct {
	at      sidecarTeamRuleAt
	list    string
	asker   string
	check   string
	unknown bool
}

type sidecarTeamRulesPlanEffect struct {
	gains       bool
	kind        string
	memberIds   []string
	deviceIds   []string
	toMemberIds []string
	toDeviceIds []string
	what        string
	ways        []string
	ports       []string
}

type sidecarTeamRulesPlanWarning struct {
	id        string
	hard      bool
	memberIds []string
	deviceIds []string
	texts     []string
}

// The writes of the rules' pages. Safe for concurrent use.
type sidecarTeamRulesWriter interface {
	planOwnSessions(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error)
	// saves the plan that digest names, and nothing else
	saveOwnSessions(ctx context.Context, on bool, digest string) error
	// the same of the switch for approving with a computer's own unlock
	planComputerUnlock(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error)
	saveComputerUnlock(ctx context.Context, on bool, digest string) error
	// the person looked at the rules that this device took as it found them, up to
	// version
	seeRulesTaken(ctx context.Context, version uint64) error
	// works out edits, with the members behind the addresses that they name
	planRules(ctx context.Context, edits []*sidecarTeamRulesEdit, members map[string]string) (*sidecarTeamRulesPlan, error)
	saveRules(ctx context.Context, edits []*sidecarTeamRulesEdit, members map[string]string, digest string) error
	// the policy now, which says what became of a save without an answer
	access(ctx context.Context) (*sidecarTeamAccess, error)

	// what a field of a rule takes without a name of the Team's, an entry as the
	// policy writes it or why it can't stand there, and why no policy takes a rule,
	// nil where one may. Each answers at once and asks nobody
	ruleWords(kind string, fieldId string) []string
	rulePart(kind string, fieldId string, text string) (string, *SidecarTeamRuleProblem)
	checkRule(kind string, fields *sidecarTeamRuleFields) *SidecarTeamRuleProblem
	sidecarTeamSigner
}

// A change in a page's state. Immutable.
type sidecarTeamRulesChangeState struct {
	id       int64
	changeId string
	step     string
	plan     *sidecarTeamRulesPlan
	errorId  string
	// why the person's unlock did not work
	presenceId string
	// the draft it was worked out from, and the edits as they were sent
	draft *sidecarTeamRulesDraft
	edits []*sidecarTeamRulesEdit
	// the policy as it was worked out from it
	before     *sidecarTeamAccess
	understood bool
	save       func(ctx context.Context, digest string) error
	// of a switch: whether the policy has it as it was to be saved, nil where it had so
	// before
	made func(access *sidecarTeamAccess) bool
	// what was saved of the draft, once it was confirmed
	saved *sidecarTeamRulesSave
	// as it is drawn
	shown *SidecarTeamRulesChange
}

func (self *sidecarTeamRulesChangeState) hard() bool {
	return self.plan != nil && slices.ContainsFunc(self.plan.warnings, func(warning *sidecarTeamRulesPlanWarning) bool { return warning.hard })
}

func (self *sidecarTeamRulesChangeState) canConfirm() bool {
	return self.step == SidecarTeamRulesStepConfirm && (self.understood || !self.hard())
}

// What of the draft it puts into the policy: nothing for a change that comes from none.
func (self *sidecarTeamRulesChangeState) saves() *sidecarTeamRulesSave {
	save := &sidecarTeamRulesSave{before: self.before}
	if !self.draft.empty() {
		save.edits, save.texts = self.draft.edits, self.plan.texts
	}
	return save
}

// Whether a save that ended without an answer was made after all, as access has it.
func (self *sidecarTeamRulesChangeState) turnedOutMade(access *sidecarTeamAccess) bool {
	if self.step != SidecarTeamRulesStepFailed || self.saved == nil || !sidecarTeamRulesMayBeMade(self.errorId) {
		return false
	}
	if self.made != nil {
		return self.made(access)
	}
	return len(self.saved.edits) != 0 && len(self.saved.madeIn(access)) == len(self.saved.edits)
}

// Why the person can't turn a switch of the policy that stands at stateId, "" where they
// can. The book is read.
func (self *sidecarTeamRulesState) switchReason(stateId string) string {
	reasonId := SidecarTeamNotUnread
	if self.facts != nil {
		reasonId = self.facts.standing.not(sidecarTeamActEditRules)
	}
	switch {
	case self.book == nil:
	case stateId == "":
		return SidecarViewUpdateRequired
	case reasonId != "":
	case stateId == SidecarTeamOwnSessionsEnclavesOff:
		return SidecarTeamOwnSessionsEnclavesOff
	case !self.book.hasDocument:
		return SidecarTeamRulesNoPolicy
	}
	return reasonId
}

func (self *sidecarTeamRulesState) ownSessions() *SidecarTeamOwnSessions {
	shown := &SidecarTeamOwnSessions{}
	if self.book != nil {
		shown.StateId = self.book.ownSessions
	}
	shown.EditReasonId = self.switchReason(shown.StateId)
	return shown
}

func (self *sidecarTeamRulesState) computerUnlock() *SidecarTeamComputerUnlock {
	shown := &SidecarTeamComputerUnlock{}
	if self.book != nil {
		shown.StateId, shown.RuleCount = self.book.computerUnlock, self.book.unlockRuleCount
	}
	shown.EditReasonId = self.switchReason(shown.StateId)
	return shown
}

// The most people and devices that one line names.
const sidecarTeamRulesSubjectCount = 20

func (self *sidecarTeamAccessBook) subjects(memberIds []string, deviceIds []string) (*SidecarTeamAccessSubjectList, int64) {
	list := &SidecarTeamAccessSubjectList{}
	for _, memberId := range memberIds[:min(len(memberIds), sidecarTeamRulesSubjectCount)] {
		list.Add(self.subject(memberId, ""))
	}
	for _, deviceId := range deviceIds[:min(len(deviceIds), sidecarTeamRulesSubjectCount-list.Len())] {
		list.Add(self.subject("", deviceId))
	}
	return list, int64(len(memberIds) + len(deviceIds))
}

func (self *sidecarTeamAccessBook) effect(effect *sidecarTeamRulesPlanEffect) *SidecarTeamRulesEffect {
	drawn := &SidecarTeamRulesEffect{KindId: effect.kind, Ways: sidecarTeamAccessTexts(effect.ways), Ports: sidecarTeamAccessTexts(effect.ports)}
	drawn.Who, drawn.WhoCount = self.subjects(effect.memberIds, effect.deviceIds)
	drawn.To, drawn.ToCount = self.subjects(effect.toMemberIds, effect.toDeviceIds)
	if effect.what != "" {
		drawn.What = self.part(effect.what)
	}
	return drawn
}

func (self *sidecarTeamAccessBook) leftOut(record sidecarTeamLeftOut) *SidecarTeamLeftOut {
	return &SidecarTeamLeftOut{RecordId: record.record, Signer: self.subject(record.memberId, record.deviceId)}
}

// What the change does to addresses, nil for nothing. An own role is named as the
// change has it, else as the policy in force does.
func (self *sidecarTeamRulesChangeState) drawAddresses(book *sidecarTeamAccessBook) *SidecarTeamAddressMoves {
	names := map[string]string{}
	for _, edit := range self.edits {
		if edit.own != nil && edit.own.name != "" {
			names[edit.own.id] = edit.own.name
		}
	}
	return book.addressMoves(self.plan.addresses, names)
}

// changed has the names that a change gives own roles, by their ids.
func (self *sidecarTeamAccessBook) addressMoves(addresses *sidecarTeamAddressMoves, changed map[string]string) *SidecarTeamAddressMoves {
	if addresses == nil {
		return nil
	}
	names := map[string]string{}
	for _, role := range self.sidecarTeamAccess.ownRoles {
		names[role.id] = role.name
	}
	maps.Copy(names, changed)
	shown := &SidecarTeamAddressMoves{
		StateId: addresses.stateId, MoreUpdates: addresses.moreUpdates || sidecarTeamRulesSubjectCount < len(addresses.updateIds),
		Moves: &SidecarTeamAddressMoveList{}, MoveCount: int64(addresses.moveCount),
	}
	shown.Updates, _ = self.subjects(nil, addresses.updateIds)
	for _, move := range addresses.moves {
		shown.Moves.Add(&SidecarTeamAddressMove{
			Device: self.subject("", move.deviceId), Address: move.address, RoleId: move.builtIn, Role: sidecarViewLine(names[move.roleId]),
			Range: move.addressRange, Waits: move.waits,
		})
	}
	return shown
}

func (self *sidecarTeamAccessBook) warnings(warnings []*sidecarTeamRulesPlanWarning) *SidecarTeamRulesWarningList {
	list := &SidecarTeamRulesWarningList{}
	for _, warning := range warnings {
		drawn := &SidecarTeamRulesWarning{WarningId: warning.id, Hard: warning.hard, Parts: self.parts(warning.texts)}
		drawn.Subjects, drawn.SubjectCount = self.subjects(warning.memberIds, warning.deviceIds)
		list.Add(drawn)
	}
	return list
}

// A change as it is drawn. book is nil where the policy isn't read.
func (self *sidecarTeamRulesChangeState) draw(book *sidecarTeamAccessBook) *SidecarTeamRulesChange {
	shown := &SidecarTeamRulesChange{
		Id: self.id, ChangeId: self.changeId, StateId: self.step, ErrorId: self.errorId, PresenceId: self.presenceId, Understood: self.understood, NeedsUnderstood: self.hard(), CanConfirm: self.canConfirm(),
		Added: NewStringList(), Removed: NewStringList(), LeftOut: &SidecarTeamLeftOutList{}, Pending: &SidecarTeamLeftOutList{}, Items: &SidecarTeamRulesChangeItemList{},
		Gains: &SidecarTeamRulesEffectList{}, Loses: &SidecarTeamRulesEffectList{}, Warnings: &SidecarTeamRulesWarningList{}, People: &SidecarTeamRulesPersonList{},
		Problems: &SidecarTeamRuleProblemList{}, Failed: &SidecarTeamRulesFailedCheckList{}, Departed: NewStringList(),
		Repos: &SidecarTeamRulesRepoList{}, ClosedEnclaves: &SidecarTeamRulePartList{},
	}
	plan := self.plan
	if plan == nil {
		return shown
	}
	if book == nil {
		book = newSidecarTeamAccessBook(&sidecarTeamAccess{}, nil)
	}
	shown.Added, shown.Removed, shown.Departed = sidecarTeamAccessTexts(plan.added), sidecarTeamAccessTexts(plan.removed), sidecarTeamAccessTexts(plan.departed)
	for _, record := range plan.leftOut {
		shown.LeftOut.Add(book.leftOut(record))
	}
	for _, record := range plan.pending {
		shown.Pending.Add(book.leftOut(record))
	}
	for _, item := range plan.items {
		shown.Items.Add(item)
	}
	for _, effect := range plan.effects {
		drawn := book.effect(effect)
		if effect.gains {
			shown.Gains.Add(drawn)
		} else {
			shown.Loses.Add(drawn)
		}
	}
	shown.MoreEffectCount = int64(max(0, plan.effectCount-len(plan.effects)))
	shown.Warnings = book.warnings(plan.warnings)
	for _, person := range plan.people {
		shown.People.Add(person)
	}
	shown.RepoCount, shown.Addresses, shown.ClosedEnclaves = plan.repoCount, self.drawAddresses(book), book.parts(plan.closedEnclaves)
	for _, repo := range plan.repos {
		shown.Repos.Add(repo)
	}
	entries := []*sidecarTeamRuleEntry{}
	if len(plan.problems) != 0 {
		entries, _ = self.draft.lay(book.sidecarTeamAccess.rules)
	}
	for _, problem := range plan.problems {
		drawn := &SidecarTeamRuleProblem{FieldId: problem.fieldId, ReasonId: problem.reasonId, Value: sidecarViewLine(problem.value)}
		if 0 <= problem.edit && problem.edit < len(self.edits) {
			drawn.RowKey = sidecarTeamRulesRowOf(entries, self.edits[problem.edit])
		}
		shown.Problems.Add(drawn)
	}
	for i, failed := range plan.failed {
		shown.Failed.Add(&SidecarTeamRulesFailedCheck{
			Key: strconv.Itoa(i), Asker: book.part(failed.asker), Check: sidecarViewLine(failed.check), WantsAllowed: failed.list == "accept", Unknown: failed.unknown || failed.list == "src",
		})
	}
	return shown
}

// The row among entries that edit is about, "" for none: a group's person has none.
func sidecarTeamRulesRowOf(entries []*sidecarTeamRuleEntry, edit *sidecarTeamRulesEdit) string {
	for _, entry := range entries {
		if edit.kind != "" && edit.of(entry) {
			return entry.key()
		}
	}
	return ""
}

// The change that a page shows, and the draft that it comes from: worked out, shown,
// confirmed and saved. On the view's goroutine.
type sidecarTeamRulesChanger[S any] struct {
	view   *sidecarView[S]
	writer sidecarTeamRulesWriter
	// where the page's state has them
	changeOf func(state *S) **sidecarTeamRulesChangeState
	draftOf  func(state *S) **sidecarTeamRulesDraft
	bookOf   func(state *S) *sidecarTeamAccessBook
	factsOf  func(state *S) *sidecarTeamFacts
	// draws the page after its draft changed, and reads the policy again
	show    func(state *S)
	refresh func()
	// where the draft stays while the app runs, for every page about the policy
	drafts *sidecarTeamRulesDrafts

	asks   sidecarViewAsks
	sends  sidecarViewSends
	nextId int64
}

func (self *sidecarTeamRulesChanger[S]) set(change *sidecarTeamRulesChangeState) {
	sidecarViewSet(self.view, func(state *S) {
		if change != nil {
			change.shown = change.draw(self.bookOf(state))
		}
		*self.changeOf(state) = change
	})
}

func (self *sidecarTeamRulesChanger[S]) current() *sidecarTeamRulesChangeState {
	return *self.changeOf(self.view.current())
}

func (self *sidecarTeamRulesChanger[S]) saving() bool {
	change := self.current()
	return change != nil && change.step == SidecarTeamRulesStepSaving
}

// Whose draft the page shows, "" before that is known.
func (self *sidecarTeamRulesChanger[S]) keyOf(state *S) string {
	facts := self.factsOf(state)
	if facts == nil || facts.memberId == "" {
		return ""
	}
	return facts.networkId + "/" + facts.memberId
}

// Follows the draft that another page changes, while the page is shown.
func (self *sidecarTeamRulesChanger[S]) start() {
	self.view.keep(self.drafts.listen(func() { self.view.do(self.takeUp) }))
	self.takeUp()
}

// Puts draft in state's place, and keeps it for the other pages and the next time.
func (self *sidecarTeamRulesChanger[S]) redraft(state *S, draft *sidecarTeamRulesDraft) {
	if draft.empty() {
		draft = nil
	}
	*self.draftOf(state) = draft
	if key := self.keyOf(state); key != "" {
		self.drafts.keep(key, draft)
	}
}

// Takes up the person's draft as it is kept, once it is known who they are, without what
// the policy has of a save that no answer came of.
func (self *sidecarTeamRulesChanger[S]) takeUp() {
	state := self.view.current()
	key := self.keyOf(state)
	if key == "" || self.saving() {
		return
	}
	if book := self.bookOf(state); book != nil {
		self.drafts.settle(key, book.sidecarTeamAccess)
		if change := self.current(); change != nil && change.turnedOutMade(book.sidecarTeamAccess) {
			made := *change
			made.step, made.errorId, made.presenceId = SidecarTeamRulesStepDone, "", ""
			self.set(&made)
		}
	}
	if draft := self.drafts.get(key); draft != *self.draftOf(state) {
		sidecarViewSet(self.view, func(state *S) {
			*self.draftOf(state) = draft
			self.show(state)
		})
	}
}

// Works a change out and shows it.
func (self *sidecarTeamRulesChanger[S]) open(change sidecarTeamRulesChangeState, plan func(ctx context.Context) (*sidecarTeamRulesPlan, error)) {
	self.nextId += 1
	change.id, change.step = self.nextId, SidecarTeamRulesStepReading
	self.set(&change)
	sidecarViewAsk(self.view, &self.asks, plan, func(plan *sidecarTeamRulesPlan, err error) {
		next := change
		switch {
		case err != nil:
			next.step, next.errorId = sidecarTeamRulesStep(err)
		case plan.unchanged:
			next.step = SidecarTeamRulesStepSame
		case plan.conflict:
			next.step = SidecarTeamRulesStepChanged
		case len(plan.problems) != 0 || len(plan.failed) != 0 || len(plan.departed) != 0:
			next.step, next.plan = SidecarTeamRulesStepBlocked, plan
		case plan.digest == "":
			next.step = SidecarTeamRulesStepChanged
		case plan.previewOnly:
			next.step, next.plan, next.errorId = SidecarTeamRulesStepFailed, plan, SidecarTeamRulesErrorDevice
		case plan.failedTests != 0:
			next.step, next.plan, next.errorId = SidecarTeamRulesStepFailed, plan, SidecarTeamRulesErrorTests
		default:
			next.step, next.plan = SidecarTeamRulesStepConfirm, plan
		}
		self.set(&next)
		if next.step == SidecarTeamRulesStepSame {
			self.forget(next.draft)
		}
		if next.step == SidecarTeamRulesStepChanged || err == nil && plan.conflict {
			self.refresh()
		}
	})
}

// Takes draft off the page, if it is still the one there.
func (self *sidecarTeamRulesChanger[S]) forget(draft *sidecarTeamRulesDraft) {
	if draft == nil || *self.draftOf(self.view.current()) != draft {
		return
	}
	sidecarViewSet(self.view, func(state *S) {
		self.redraft(state, nil)
		self.show(state)
	})
}

// Works out the person's edits, and shows them to be confirmed.
func (self *sidecarTeamRulesChanger[S]) review() {
	state := self.view.current()
	draft, book := *self.draftOf(state), self.bookOf(state)
	if draft.empty() || book == nil || self.saving() {
		return
	}
	changeId := SidecarTeamRulesPeople
	if slices.ContainsFunc(draft.edits, func(edit *sidecarTeamRulesEdit) bool { return edit.group == "" }) {
		changeId = SidecarTeamRulesEdits
	}
	edits := book.sentRoles(draft.sent(book.sidecarTeamAccess.rules))
	if len(edits) == 0 {
		// somebody else did all of it already
		self.forget(draft)
		return
	}
	self.openEdits(changeId, draft, edits, book.membersOf(draft))
}

func (self *sidecarTeamRulesChanger[S]) openEdits(changeId string, draft *sidecarTeamRulesDraft, edits []*sidecarTeamRulesEdit, members map[string]string) {
	change := sidecarTeamRulesChangeState{changeId: changeId, draft: draft, edits: edits, save: func(ctx context.Context, digest string) error {
		return self.writer.saveRules(ctx, edits, members, digest)
	}}
	state := self.view.current()
	if book := self.bookOf(state); book != nil {
		change.before = book.sidecarTeamAccess
	}
	key := self.keyOf(state)
	self.open(change, func(ctx context.Context) (*sidecarTeamRulesPlan, error) {
		plan, err := self.writer.planRules(ctx, edits, members)
		if err != nil || draft.empty() || !self.drafts.isOpen(key) {
			return plan, err
		}
		// The policy may have some of it already, from a save without an answer. It is read
		// after the plan, so that it is no older: a save by this plan is refused where the
		// policy goes on after it.
		access, err := self.writer.access(ctx)
		if err != nil {
			return nil, err
		}
		if self.drafts.settle(key, access) {
			return &sidecarTeamRulesPlan{unchanged: self.drafts.get(key).empty(), conflict: true}, nil
		}
		return plan, nil
	})
}

// The members behind the addresses that draft names, as the Team's people have them.
func (self *sidecarTeamAccessBook) membersOf(draft *sidecarTeamRulesDraft) map[string]string {
	members := map[string]string{}
	add := func(email string) {
		if memberId := self.memberIds[strings.ToLower(email)]; memberId != "" {
			members[strings.ToLower(email)] = memberId
		}
	}
	for _, edit := range draft.edits {
		if edit.act == sidecarTeamRulesEditPersonAdd {
			add(edit.email)
			if edit.memberId != "" {
				members[strings.ToLower(edit.email)] = edit.memberId
			}
		}
		if edit.fields == nil || edit.act == sidecarTeamRulesEditRemove {
			continue
		}
		for _, text := range slices.Concat(edit.fields.from, edit.fields.to, edit.fields.via, edit.fields.approvers) {
			if email, person := strings.CutPrefix(text, "user:"); person {
				add(email)
			}
		}
	}
	return members
}

func (self *sidecarTeamRulesChanger[S]) confirm(id int64) {
	change := self.current()
	if change == nil || change.id != id || !change.canConfirm() {
		return
	}
	saving := *change
	saving.step, saving.saved = SidecarTeamRulesStepSaving, change.saves()
	self.set(&saving)
	key := self.keyOf(self.view.current())
	self.drafts.saves(key, saving.saved)
	sidecarViewSend(self.view, &self.sends, func(ctx context.Context) (struct{}, error) {
		err := saving.save(ctx, saving.plan.digest)
		// here, since a page that closed meanwhile hears nothing of it
		if err == nil {
			self.drafts.saved(key, saving.saved)
		} else if !sidecarTeamRulesMayBeMade(sidecarTeamErrorOf(err).code) {
			self.drafts.refused(key, saving.saved)
		}
		return struct{}{}, err
	}, func(_ struct{}, err error) {
		// what is left of the draft, with what another page changed meanwhile
		defer self.takeUp()
		if held := self.current(); held == nil || held.id != id {
			// the person signed out meanwhile
			return
		}
		ended := saving
		ended.step = SidecarTeamRulesStepDone
		if err != nil {
			ended.step, ended.errorId = sidecarTeamRulesStep(err)
			ended.presenceId = sidecarTeamErrorOf(err).presence()
		}
		self.set(&ended)
		// the page shows what is in force now, whatever became of the save
		self.refresh()
	})
}

func (self *sidecarTeamRulesChanger[S]) close(id int64) {
	if change := self.current(); change != nil && change.id == id && change.step != SidecarTeamRulesStepSaving {
		self.asks.drop()
		self.set(nil)
	}
}

func (self *sidecarTeamRulesChanger[S]) understand(id int64, understood bool) {
	if change := self.current(); change != nil && change.id == id && change.step == SidecarTeamRulesStepConfirm {
		next := *change
		next.understood = understood
		self.set(&next)
	}
}

// Puts edits that let a blocked change be saved into the draft, and works it out
// again.
func (self *sidecarTeamRulesChanger[S]) repair(id int64, edits func(plan *sidecarTeamRulesPlan) []sidecarTeamRulesEdit) {
	change := self.current()
	if change == nil || change.id != id || change.step != SidecarTeamRulesStepBlocked || change.draft == nil || *self.draftOf(self.view.current()) != change.draft {
		return
	}
	added := edits(change.plan)
	if len(added) == 0 {
		return
	}
	sidecarViewSet(self.view, func(state *S) {
		draft := change.draft
		for _, edit := range added {
			draft = draft.add(edit)
		}
		self.redraft(state, draft)
		self.show(state)
	})
	self.review()
}

func (self *sidecarTeamRulesChanger[S]) removeCheck(id int64, key string) {
	self.repair(id, func(plan *sidecarTeamRulesPlan) []sidecarTeamRulesEdit {
		i, err := strconv.Atoi(key)
		if err != nil || i < 0 || len(plan.failed) <= i {
			return nil
		}
		return []sidecarTeamRulesEdit{{act: sidecarTeamRulesEditCheckRemove, at: plan.failed[i].at, list: plan.failed[i].list, check: plan.failed[i].check}}
	})
}

func (self *sidecarTeamRulesChanger[S]) dropDeparted(id int64) {
	self.repair(id, func(plan *sidecarTeamRulesPlan) []sidecarTeamRulesEdit {
		edits := []sidecarTeamRulesEdit{}
		for _, email := range plan.departed {
			edits = append(edits, sidecarTeamRulesEdit{act: sidecarTeamRulesEditPersonDrop, email: email})
		}
		return edits
	})
}

// A view that stops has no answer to wait for: a change that was being worked out
// is gone, and one that is shown was worked out before, so it is asked for again.
func (self *sidecarTeamRulesChanger[S]) stop() {
	if change := self.current(); change != nil && change.step != SidecarTeamRulesStepSaving {
		self.set(nil)
	}
}

// Works out what turning the switch for people's own Bot sessions changes, and
// shows it to be confirmed.
func (self *SidecarTeamRulesViewController) OpenOwnSessions(on bool) {
	self.do(func() {
		if self.changes.saving() || self.current().ownSessions().EditReasonId != "" {
			return
		}
		changeId, stateId := SidecarTeamRulesOwnSessionsOff, SidecarTeamOwnSessionsOff
		if on {
			changeId, stateId = SidecarTeamRulesOwnSessionsOn, SidecarTeamOwnSessionsOn
		}
		self.openSwitch(changeId, func(access *sidecarTeamAccess) bool { return access.ownSessions == stateId }, func(ctx context.Context, digest string) error {
			return self.writer.saveOwnSessions(ctx, on, digest)
		}, func(ctx context.Context) (*sidecarTeamRulesPlan, error) {
			return self.writer.planOwnSessions(ctx, on)
		})
	})
}

// Works out what turning the switch for approving with a computer's own unlock
// changes, and shows it to be confirmed.
func (self *SidecarTeamRulesViewController) OpenComputerUnlock(on bool) {
	self.do(func() {
		if self.changes.saving() || self.current().computerUnlock().EditReasonId != "" {
			return
		}
		changeId, stateId := SidecarTeamRulesUnlockOff, SidecarTeamUnlockOff
		if on {
			changeId, stateId = SidecarTeamRulesUnlockOn, SidecarTeamUnlockOn
		}
		self.openSwitch(changeId, func(access *sidecarTeamAccess) bool { return access.computerUnlock == stateId }, func(ctx context.Context, digest string) error {
			return self.writer.saveComputerUnlock(ctx, on, digest)
		}, func(ctx context.Context) (*sidecarTeamRulesPlan, error) {
			return self.writer.planComputerUnlock(ctx, on)
		})
	})
}

// Works out the change of a switch. stands says whether a policy has it as asked, which
// tells what became of a save without an answer, unless it stands so already.
func (self *SidecarTeamRulesViewController) openSwitch(changeId string, stands func(access *sidecarTeamAccess) bool, save func(ctx context.Context, digest string) error,
	plan func(ctx context.Context) (*sidecarTeamRulesPlan, error)) {
	change := sidecarTeamRulesChangeState{changeId: changeId, save: save}
	if book := self.current().book; book != nil && !stands(book.sidecarTeamAccess) {
		change.made = stands
	}
	self.changes.open(change, plan)
}

// Saves the change that is shown, once.
func (self *SidecarTeamRulesViewController) ConfirmChange(id int64) {
	self.do(func() { self.changes.confirm(id) })
}

// Closes a change that is not being saved. One that was not confirmed changes
// nothing, and the draft stays.
func (self *SidecarTeamRulesViewController) CloseChange(id int64) {
	self.do(func() { self.changes.close(id) })
}

// Says yes to what the change warns of, or takes it back.
func (self *SidecarTeamRulesViewController) SetChangeUnderstood(id int64, understood bool) {
	self.do(func() { self.changes.understand(id, understood) })
}

// Takes the test with key, one of a blocked change's Failed, out of the policy too.
func (self *SidecarTeamRulesViewController) RemoveCheck(id int64, key string) {
	self.do(func() { self.changes.removeCheck(id, key) })
}

// Takes the people who left the Team, a blocked change's Departed, out of the rules
// and groups too.
func (self *SidecarTeamRulesViewController) DropDeparted(id int64) {
	self.do(func() { self.changes.dropDeparted(id) })
}

// Whether a save that ended with errorId may have been made: one without an answer, and
// one that failed for a reason that nobody gave.
func sidecarTeamRulesMayBeMade(errorId string) bool {
	return errorId == SidecarTeamErrorUnknown || errorId == SidecarTeamErrorFailed
}

func sidecarTeamRulesStep(err error) (step string, errorId string) {
	var refusal *sidecarTeamError
	if errors.As(err, &refusal) {
		switch refusal.code {
		case SidecarTeamErrorChanged:
			return SidecarTeamRulesStepChanged, ""
		case SidecarTeamErrorRole, SidecarTeamRulesErrorDevice, SidecarViewNotBuilt, SidecarViewUpdateRequired, SidecarTeamOwnSessionsEnclavesOff, SidecarTeamRulesNoPolicy,
			SidecarTeamErrorPresence, SidecarTeamErrorUnknown:
			return SidecarTeamRulesStepFailed, refusal.code
		}
	}
	return SidecarTeamRulesStepFailed, SidecarTeamErrorFailed
}

// How long the core may take over a plan or a save.
const sidecarTeamRulesTimeout = 60 * time.Second
