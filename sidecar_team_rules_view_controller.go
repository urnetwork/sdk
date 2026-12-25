//go:build !ios_extension

package sdk

// sidecar_team_rules_view_controller.go -- the Team's access rules (DESIGN-UI.md's
// TM7): the check, the rules, and the admins' changes that wait for another admin
// (DESIGN §8.4 to §8.8, §7.9).
//
//   - The check asks one question, whether a role or a device reaches a port of a
//     device, of the policy this device last verified. An answer of a role is about
//     somebody who holds that role and nothing else, which the page says. Unknown is
//     never shown as denied.
//   - An answer stands on the policy it was given by: once another is read, the
//     same question is asked again.
//   - A change that this app can't show in words is listed without them, and nobody
//     signs what they could not read.
//   - A change of the rules is shown before it is saved
//     (sidecar_team_rules_change.go).

import (
	"context"
	"slices"
	"time"
)

// The protocols a check asks about.
const (
	SidecarTeamAccessTcp = "tcp"
	SidecarTeamAccessUdp = "udp"
)

// Where a check is (SidecarTeamAccessCheck.StateId).
const (
	SidecarTeamAccessCheckEdit     = "edit"
	SidecarTeamAccessCheckChecking = "checking"
	SidecarTeamAccessCheckDone     = "done"
	SidecarTeamAccessCheckFailed   = "failed"
)

// What a check answers (SidecarTeamAccessCheck.AnswerId).
const (
	SidecarTeamAccessAllowed = "allowed"
	SidecarTeamAccessDenied  = "denied"
	// it can't be told, and ReasonId says why
	SidecarTeamAccessUnknown = "unknown"
)

// Why (SidecarTeamAccessCheck.ReasonId), beside SidecarTeamAccessNotHeld,
// SidecarTeamAccessUpgrade and SidecarTeamAccessForked. An app has words for each,
// and of one it does not know says the answer alone.
const (
	// allowed: Rule says so, or somebody approved it (Granted)
	SidecarTeamAccessReasonRule = "rule"
	// denied: no rule names the one who asks
	SidecarTeamAccessReasonNoRule = "no_rule"
	// denied: Rule lets people reach their own devices alone
	SidecarTeamAccessReasonOwnDevices = "own_devices"
	// unknown: Rule opens the port only while the device shares a service on it
	SidecarTeamAccessReasonShared = "shared_services"
	// unknown: somebody approved something whose details this device can't open
	SidecarTeamAccessReasonSealed = "sealed_grant"
	// denied: one of the two devices may not be used. OfHost says which
	SidecarTeamAccessReasonUnadmitted = "unadmitted"
	SidecarTeamAccessReasonRevoked    = "revoked"
	SidecarTeamAccessReasonExpired    = "expired"
	SidecarTeamAccessReasonParked     = "parked"
	SidecarTeamAccessReasonSuspended  = "suspended"
)

// What a waiting change does (SidecarTeamAccessChange.ChangeId).
const (
	SidecarTeamChangeRoles        = "roles"
	SidecarTeamChangeMemberAdmit  = "member_admit"
	SidecarTeamChangeMemberRemove = "member_remove"
	SidecarTeamChangeDeviceAdmit  = "device_admit"
	SidecarTeamChangeDeviceRevoke = "device_revoke"
	SidecarTeamChangeSuspend      = "suspend"
	SidecarTeamChangeUnsuspend    = "unsuspend"
	// one this app has no words for
	SidecarTeamChangeOther = "other"
)

// Why the person can't sign a waiting change (SidecarTeamAccessChange.ReasonId),
// beside SidecarViewNotBuilt.
const (
	// they did, on this device
	SidecarTeamChangeSigned = "signed"
	// this device's signature would not count: the person's role has none, or the
	// change is about them
	SidecarTeamChangeNotCounted = "not_counted"
	// this app can't show what it does
	SidecarTeamChangeNotShown = "not_shown"
	// a later change of the admins waits: that one is signed
	SidecarTeamChangeSuperseded = "superseded"
	// from then on every admin would have to sign, so it isn't to be signed
	SidecarTeamChangeAllAdmins = "all_admins"
	// a device's: the approvals page signs it, and shows what that needs
	SidecarTeamChangeOnApprovals = "on_approvals"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamRulesViewListener interface {
	TeamRulesChanged()
}

// A role or a device to choose for a check.
type SidecarTeamAccessChoice struct {
	Key string `json:"key"`
	// SidecarTeamAccessBuiltIn, SidecarTeamAccessGroup, SidecarTeamAccessTag or
	// SidecarTeamAccessDevice
	KindId string `json:"kind_id"`
	// a built-in role's SidecarTeamRole* value, else ""
	RoleId string `json:"role_id"`
	// a group's, a tag's or a device's name, "" for a device without one
	Name string `json:"name"`
	// a device's: whose it is, and its address, "" where they are not known
	Email   string `json:"email"`
	Address string `json:"address"`
}

type SidecarTeamAccessChoiceList struct {
	exportedList[*SidecarTeamAccessChoice]
}

// The check: "Can <Asker> reach port <Port> of <Host>?"
type SidecarTeamAccessCheck struct {
	// nil until chosen
	Asker *SidecarTeamAccessChoice `json:"asker"`
	Host  *SidecarTeamAccessChoice `json:"host"`
	// SidecarTeamAccessTcp or SidecarTeamAccessUdp
	ProtocolId string `json:"protocol_id"`
	// 0 until chosen
	Port     int64 `json:"port"`
	CanCheck bool  `json:"can_check"`
	// a SidecarTeamAccessCheck* value
	StateId string `json:"state_id"`

	// of done
	AnswerId string `json:"answer_id"`
	ReasonId string `json:"reason_id"`
	OfHost   bool   `json:"of_host"`
	// the rule it stands on, nil for none
	Rule *SidecarTeamAccessRuleRow `json:"rule"`
	// what it stands on is a permission that somebody approved, and no rule
	Granted    bool  `json:"granted"`
	AsOfMillis int64 `json:"as_of_millis"`

	// the first roles and devices, or hosts, that have the query in them, and
	// whether there are more
	AskerQuery string                       `json:"asker_query"`
	Askers     *SidecarTeamAccessChoiceList `json:"askers"`
	MoreAskers bool                         `json:"more_askers"`
	HostQuery  string                       `json:"host_query"`
	Hosts      *SidecarTeamAccessChoiceList `json:"hosts"`
	MoreHosts  bool                         `json:"more_hosts"`
}

// One person's role before and after a change of the admins.
type SidecarTeamAccessRoleChange struct {
	Person *SidecarTeamAccessSubject `json:"person"`
	// SidecarTeamRole* values
	BeforeRoleId string `json:"before_role_id"`
	AfterRoleId  string `json:"after_role_id"`
	// their devices, which tell who they are beside an address
	Devices *SidecarTeamAccessSubjectList `json:"devices"`
}

type SidecarTeamAccessRoleChangeList struct {
	exportedList[*SidecarTeamAccessRoleChange]
}

// A change that waits for more admins.
type SidecarTeamAccessChange struct {
	Key string `json:"key"`
	// a SidecarTeamChange* value
	ChangeId string `json:"change_id"`
	// whom or what it is about, nil for a change of the admins' roles
	Subject *SidecarTeamAccessSubject `json:"subject"`
	// a new person's role, and a new device's tags
	RoleId string      `json:"role_id"`
	Tags   *StringList `json:"tags"`
	// the device is lost or stolen, so what it signed is held back too
	Compromised bool `json:"compromised"`
	// of the admins' roles, with how many of them a change takes before and
	// after, 0 where that stays
	Roles        *SidecarTeamAccessRoleChangeList `json:"roles"`
	NeededBefore int64                            `json:"needed_before"`
	NeededAfter  int64                            `json:"needed_after"`

	// who signed, how many signatures count, and how many it takes
	Signers     *SidecarTeamAccessSubjectList `json:"signers"`
	SignedCount int64                         `json:"signed_count"`
	NeededCount int64                         `json:"needed_count"`
	// when it ends by itself
	EndsMillis int64 `json:"ends_millis"`
	// signed with a recovery key, so it waits for its time however many sign
	RecoveryWait bool `json:"recovery_wait"`
	// why the person can't sign it here, "" where they can
	ReasonId string `json:"reason_id"`
	// the person's signature is the last one it takes
	Completes bool `json:"completes"`
	// it makes or removes an Owner and no Owner has signed it, the person's own
	// signature counted: it waits until one does
	NeedsOwner bool `json:"needs_owner"`
}

type SidecarTeamAccessChangeList struct {
	exportedList[*SidecarTeamAccessChange]
}

// The page as it is now.
type SidecarTeamRulesSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// when the policy shown was signed
	AsOfMillis int64 `json:"as_of_millis"`
	// the Team's policy is one that somebody wrote, else the rules are the ones
	// every Team has
	HasPolicy bool `json:"has_policy"`
	// why the person can't change a rule here, "" where they can
	EditReasonId string `json:"edit_reason_id"`
	// the switch for people's own Bot sessions, and the change of the rules that is
	// shown, nil for none
	OwnSessions *SidecarTeamOwnSessions `json:"own_sessions"`
	Change      *SidecarTeamRulesChange `json:"change"`

	Check *SidecarTeamAccessCheck `json:"check"`

	Query string `json:"query"`
	// the role whose rules alone are listed, nil for all
	Role *SidecarTeamAccessChoice      `json:"role"`
	List *SidecarListWindow            `json:"list"`
	Rows *SidecarTeamAccessRuleRowList `json:"rows"`

	// the changes that wait, the first to end first, and of how many admins a
	// change takes how many
	Waiting     *SidecarTeamAccessChangeList `json:"waiting"`
	NeededCount int64                        `json:"needed_count"`
	AdminCount  int64                        `json:"admin_count"`
	// the Team has a single Owner, whose loss would leave nobody to name another
	OneOwner bool `json:"one_owner"`
	// the one the person signs, nil while none is open (sidecar_team_sign.go)
	Sign *SidecarTeamChangeSign `json:"sign"`
}

// A check in the state. Immutable.
type sidecarTeamAccessCheckState struct {
	// a role's key or a device's id, of askerDevice
	asker       string
	askerDevice bool
	host        string
	protocol    string
	port        int64
	step        string
	answer      *sidecarTeamAccessAnswer
}

func (self *sidecarTeamAccessCheckState) whole() bool {
	return self.asker != "" && self.host != "" && self.asker != self.host && 0 < self.port && self.port <= 65535
}

type sidecarTeamRulesState struct {
	read     sidecarRead
	teamRead sidecarRead
	facts    *sidecarTeamFacts
	book     *sidecarTeamAccessBook

	query   string
	roleKey string
	limit   int
	rows    sidecarWindow[SidecarTeamAccessRuleRow]
	waiting *SidecarTeamAccessChangeList

	check      sidecarTeamAccessCheckState
	askerQuery string
	hostQuery  string
	// the check as it is shown
	shownCheck *SidecarTeamAccessCheck

	change *sidecarTeamRulesChangeState
	sign   *sidecarTeamSignState
}

// The controller. Safe for concurrent use.
type SidecarTeamRulesViewController struct {
	*sidecarView[sidecarTeamRulesState]
	source sidecarTeamAccessSource
	writer sidecarTeamRulesWriter

	// the goroutine's own
	reading      *sidecarTeamAccessReading[sidecarTeamRulesState]
	rowKeeper    sidecarRowKeeper[SidecarTeamAccessRuleRow]
	checkAsks    sidecarViewAsks
	changeAsks   sidecarViewAsks
	changeSends  sidecarViewSends
	nextChangeId int64
	signSends    sidecarViewSends
	nextSignId   int64
}

// The access rules of the Team of the person signed in to api. Close it with the
// screen.
func (self *Sidecar) OpenTeamRulesViewController(api *Api) *SidecarTeamRulesViewController {
	source := newSidecarTeamViewSource(self, api)
	return newSidecarTeamRulesViewController(self.ctx, source, source, newSidecarViewPersonMember(self, api))
}

func newSidecarTeamRulesViewController(ctx context.Context, source sidecarTeamAccessSource, writer sidecarTeamRulesWriter, member sidecarViewMember) *SidecarTeamRulesViewController {
	self := &SidecarTeamRulesViewController{source: source, writer: writer}
	opened := sidecarTeamRulesState{limit: sidecarTeamAccessPageRowCount, check: sidecarTeamAccessCheckState{protocol: SidecarTeamAccessTcp, step: SidecarTeamAccessCheckEdit}}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), opened, sidecarViewHooks[sidecarTeamRulesState]{
		member: member,
		left: func(state *sidecarTeamRulesState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
			state.change, state.sign = nil, nil
		},
		start: func() { self.reading.start() },
		stop: func() {
			if self.current().check.step == SidecarTeamAccessCheckChecking {
				self.editCheck(func(check *sidecarTeamAccessCheckState) {})
			}
			self.stopChange()
			self.dropSign()
		},
	})
	self.reading = newSidecarTeamAccessReading(self.sidecarView, source,
		func(state *sidecarTeamRulesState) *sidecarRead { return &state.read },
		func(state *sidecarTeamRulesState) *sidecarRead { return &state.teamRead },
		func(state *sidecarTeamRulesState) **sidecarTeamFacts { return &state.facts },
		func(state *sidecarTeamRulesState) **sidecarTeamAccessBook { return &state.book },
		self.show, self.policyRead)
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamRulesViewController) AddListener(listener SidecarTeamRulesViewListener) Sub {
	return self.listen(listener.TeamRulesChanged)
}

// The choices a check offers at once.
const sidecarTeamAccessChoiceCount = 20

func (self *sidecarTeamAccessRole) choice() *SidecarTeamAccessChoice {
	choice := &SidecarTeamAccessChoice{Key: self.key, KindId: self.kind}
	if self.kind == SidecarTeamAccessBuiltIn {
		choice.RoleId = self.name
	} else {
		choice.Name = sidecarViewLine(self.name)
	}
	return choice
}

func (self *sidecarTeamAccessBook) deviceChoice(device *sidecarTeamAccessDevice) *SidecarTeamAccessChoice {
	memberId := device.memberId
	if memberId == "" {
		memberId = device.sponsorId
	}
	return &SidecarTeamAccessChoice{
		Key: device.id, KindId: SidecarTeamAccessDevice, Name: sidecarViewLine(device.name), Email: sidecarViewLine(self.emails[memberId]), Address: device.address,
	}
}

// The first choices that have query in them, of the roles where askers is set, and
// of the devices, and whether there are more.
func (self *sidecarTeamAccessBook) choices(query string, askers bool) (*SidecarTeamAccessChoiceList, bool) {
	query = sidecarTeamAccessQuery(query)
	list := &SidecarTeamAccessChoiceList{}
	add := func(choice *SidecarTeamAccessChoice, texts ...string) bool {
		if !sidecarTeamAccessFinds(query, texts...) {
			return true
		}
		if list.Len() == sidecarTeamAccessChoiceCount {
			return false
		}
		list.Add(choice)
		return true
	}
	if askers {
		for _, role := range self.sidecarTeamAccess.roles {
			if !add(role.choice(), role.name) {
				return list, true
			}
		}
	}
	for _, device := range self.sidecarTeamAccess.devices {
		if choice := self.deviceChoice(device); !add(choice, choice.Name, choice.Email, choice.Address, choice.Key) {
			return list, true
		}
	}
	return list, false
}

// Works out what is shown. On the view's goroutine.
func (self *SidecarTeamRulesViewController) show(state *sidecarTeamRulesState) {
	rows, matchCount := []*SidecarTeamAccessRuleRow{}, 0
	state.waiting = &SidecarTeamAccessChangeList{}
	check := &SidecarTeamAccessCheck{
		ProtocolId: state.check.protocol, Port: state.check.port, StateId: state.check.step, AskerQuery: state.askerQuery, HostQuery: state.hostQuery,
		Askers: &SidecarTeamAccessChoiceList{}, Hosts: &SidecarTeamAccessChoiceList{},
	}
	state.shownCheck = check
	if book := state.book; book != nil {
		query := sidecarTeamAccessQuery(state.query)
		add := func(rule *sidecarTeamAccessRule) {
			texts := slices.Concat([]string{rule.name, rule.note}, rule.from, rule.to, rule.allow, rule.ports, rule.via, rule.approvers)
			if !sidecarTeamAccessFinds(query, texts...) {
				return
			}
			if matchCount += 1; matchCount <= state.limit {
				rows = append(rows, rule.row())
			}
		}
		if state.roleKey == "" {
			for _, rule := range book.sidecarTeamAccess.rules {
				add(rule)
			}
		} else if role := book.roles[state.roleKey]; role != nil {
			for _, i := range role.reach {
				add(book.sidecarTeamAccess.rules[i])
			}
		}
		for _, proposal := range book.proposals {
			state.waiting.Add(book.change(proposal, state.signsChanges()))
		}

		if state.check.askerDevice {
			if device := book.devices[state.check.asker]; device != nil {
				check.Asker = book.deviceChoice(device)
			}
		} else if role := book.roles[state.check.asker]; role != nil {
			check.Asker = role.choice()
		}
		if device := book.devices[state.check.host]; device != nil {
			check.Host = book.deviceChoice(device)
		}
		check.CanCheck = check.Asker != nil && check.Host != nil && state.check.whole() && state.check.step != SidecarTeamAccessCheckChecking
		check.Askers, check.MoreAskers = book.choices(state.askerQuery, true)
		check.Hosts, check.MoreHosts = book.choices(state.hostQuery, false)
		if answer := state.check.answer; answer != nil && state.check.step == SidecarTeamAccessCheckDone {
			check.AnswerId, check.ReasonId, check.OfHost, check.Granted, check.AsOfMillis = answer.answer, answer.reason, answer.host, answer.granted, answer.timeMillis
			if rule := book.rules[answer.ruleId]; rule != nil {
				check.Rule = rule.row()
			}
		}
	}
	state.rows = self.rowKeeper.keep(&state.rows, rows, matchCount)
}

// A waiting change as the page shows it, for a person whose role signs such changes,
// or for one whose role doesn't.
func (self *sidecarTeamAccessBook) change(proposal *sidecarTeamAccessProposal, signs bool) *SidecarTeamAccessChange {
	change := &SidecarTeamAccessChange{
		Key: proposal.id, ChangeId: proposal.change, RoleId: proposal.role, Tags: sidecarTeamAccessTexts(proposal.tags), Compromised: proposal.compromised,
		Roles: &SidecarTeamAccessRoleChangeList{}, Signers: &SidecarTeamAccessSubjectList{}, SignedCount: proposal.counted, NeededCount: proposal.needed,
		EndsMillis: proposal.notAfterMillis, RecoveryWait: proposal.window, ReasonId: proposal.notSignable(signs), Completes: proposal.completes, NeedsOwner: proposal.needsOwner,
	}
	if proposal.memberId != "" || proposal.deviceId != "" {
		change.Subject = self.signedFor(proposal.memberId, proposal.deviceId)
	}
	for _, role := range proposal.roles {
		change.Roles.Add(&SidecarTeamAccessRoleChange{
			Person: self.signedFor(role.memberId, ""), BeforeRoleId: role.before, AfterRoleId: role.after, Devices: self.devicesOf(role.memberId),
		})
	}
	if proposal.neededBefore != proposal.neededAfter {
		change.NeededBefore, change.NeededAfter = proposal.neededBefore, proposal.neededAfter
	}
	for _, signer := range proposal.signers {
		subject := self.subject(signer.memberId, signer.deviceId)
		subject.Recovery = signer.recovery
		change.Signers.Add(subject)
	}
	if !proposal.shown {
		change.ChangeId = SidecarTeamChangeOther
	}
	return change
}

func (self *SidecarTeamRulesViewController) set(change func(state *sidecarTeamRulesState)) {
	self.do(func() {
		sidecarViewSet(self.sidecarView, func(state *sidecarTeamRulesState) {
			change(state)
			self.show(state)
		})
	})
}

// Reads the policy again, as the person asked.
func (self *SidecarTeamRulesViewController) Refresh() {
	self.do(func() {
		self.reading.refresh(self.current().facts)
	})
}

// Lists the rules that have query in their name, their note, or whom or what they
// name; "" for all.
func (self *SidecarTeamRulesViewController) SetQuery(query string) {
	self.set(func(state *sidecarTeamRulesState) {
		state.query, state.limit = query, sidecarTeamAccessPageRowCount
	})
}

// Lists the rules alone that let holders of the role with key reach something; ""
// for all.
func (self *SidecarTeamRulesViewController) SetRole(key string) {
	self.set(func(state *sidecarTeamRulesState) {
		state.roleKey, state.limit = key, sidecarTeamAccessPageRowCount
	})
}

func (self *SidecarTeamRulesViewController) LoadOlder() {
	self.set(func(state *sidecarTeamRulesState) {
		if state.rows.hasOlder {
			state.limit += sidecarTeamAccessPageRowCount
		}
	})
}

// Changes the question, which has no answer then. On the view's goroutine.
func (self *SidecarTeamRulesViewController) editCheck(change func(check *sidecarTeamAccessCheckState)) {
	self.checkAsks.drop()
	sidecarViewSet(self.sidecarView, func(state *sidecarTeamRulesState) {
		change(&state.check)
		state.check.step, state.check.answer = SidecarTeamAccessCheckEdit, nil
		self.show(state)
	})
}

// Chooses who asks, by the key of one of the check's Askers or of a role's row.
func (self *SidecarTeamRulesViewController) SetAsker(key string) {
	self.do(func() {
		book := self.current().book
		if book == nil {
			return
		}
		isDevice := book.devices[key] != nil
		if key != "" && !isDevice && book.roles[key] == nil {
			return
		}
		self.editCheck(func(check *sidecarTeamAccessCheckState) {
			check.asker, check.askerDevice = key, isDevice
		})
	})
}

// Chooses the device asked for, by the key of one of the check's Hosts.
func (self *SidecarTeamRulesViewController) SetHost(key string) {
	self.do(func() {
		if book := self.current().book; book == nil || key != "" && book.devices[key] == nil {
			return
		}
		self.editCheck(func(check *sidecarTeamAccessCheckState) { check.host = key })
	})
}

// SidecarTeamAccessTcp or SidecarTeamAccessUdp.
func (self *SidecarTeamRulesViewController) SetProtocol(protocolId string) {
	if protocolId != SidecarTeamAccessTcp && protocolId != SidecarTeamAccessUdp {
		return
	}
	self.do(func() {
		self.editCheck(func(check *sidecarTeamAccessCheckState) { check.protocol = protocolId })
	})
}

// 1 to 65535, else none is chosen.
func (self *SidecarTeamRulesViewController) SetPort(port int64) {
	if port < 1 || 65535 < port {
		port = 0
	}
	self.do(func() {
		self.editCheck(func(check *sidecarTeamAccessCheckState) { check.port = port })
	})
}

// Finds roles and devices to choose from.
func (self *SidecarTeamRulesViewController) SetAskerQuery(query string) {
	self.set(func(state *sidecarTeamRulesState) { state.askerQuery = query })
}

func (self *SidecarTeamRulesViewController) SetHostQuery(query string) {
	self.set(func(state *sidecarTeamRulesState) { state.hostQuery = query })
}

// Asks the question as it was chosen.
func (self *SidecarTeamRulesViewController) Check() {
	self.do(func() {
		if check := self.current().shownCheck; check != nil && check.CanCheck {
			self.ask()
		}
	})
}

// A policy was read: an answer by the one before is asked for again.
func (self *SidecarTeamRulesViewController) policyRead() {
	if step := self.current().check.step; step == SidecarTeamAccessCheckDone || step == SidecarTeamAccessCheckFailed {
		self.ask()
	}
}

func (self *SidecarTeamRulesViewController) ask() {
	state := self.current()
	if state.shownCheck.Asker == nil || state.shownCheck.Host == nil {
		// one of the two is gone from the policy
		self.editCheck(func(check *sidecarTeamAccessCheckState) {})
		return
	}
	question := &sidecarTeamAccessQuestion{hostId: state.check.host, protocol: state.check.protocol, port: state.check.port}
	if state.check.askerDevice {
		question.deviceId = state.check.asker
	} else {
		question.role = state.check.asker
	}
	step := func(step string, answer *sidecarTeamAccessAnswer) {
		sidecarViewSet(self.sidecarView, func(state *sidecarTeamRulesState) {
			state.check.step, state.check.answer = step, answer
			self.show(state)
		})
	}
	if state.check.step != SidecarTeamAccessCheckDone {
		step(SidecarTeamAccessCheckChecking, nil)
	}
	sidecarViewAsk(self.sidecarView, &self.checkAsks, func(ctx context.Context) (*sidecarTeamAccessAnswer, error) {
		return self.source.check(ctx, question)
	}, func(answer *sidecarTeamAccessAnswer, err error) {
		if err != nil {
			step(SidecarTeamAccessCheckFailed, nil)
			return
		}
		step(SidecarTeamAccessCheckDone, answer)
	})
}

// The snapshot now, with every row.
func (self *SidecarTeamRulesViewController) GetSnapshot() *SidecarTeamRulesSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, with the rows that changed since the snapshot of version,
// which the app holds; all of them for a version that is held no more.
func (self *SidecarTeamRulesViewController) GetSnapshotSince(version int64) *SidecarTeamRulesSnapshot {
	state, nowVersion, held := self.since(version)
	var heldRows *sidecarWindow[SidecarTeamAccessRuleRow]
	if held != nil {
		heldRows = &held.rows
	}
	rows := &SidecarTeamAccessRuleRowList{}
	snapshot := &SidecarTeamRulesSnapshot{
		Version:      nowVersion,
		Read:         sidecarTeamAccessReadState(&state.read, &state.teamRead, state.facts),
		EditReasonId: SidecarTeamNotUnread,
		Check:        state.shownCheck,
		Query:        state.query,
		List:         sidecarListWindowOf(&state.rows, heldRows, rows.Add),
		Rows:         rows,
		Waiting:      state.waiting,
		OwnSessions:  state.ownSessions(),
		Change:       state.shownChange(),
		Sign:         state.sign.snapshot(),
	}
	if snapshot.Check == nil {
		snapshot.Check = &SidecarTeamAccessCheck{ProtocolId: state.check.protocol, StateId: state.check.step, Askers: &SidecarTeamAccessChoiceList{}, Hosts: &SidecarTeamAccessChoiceList{}}
	}
	if snapshot.Waiting == nil {
		snapshot.Waiting = &SidecarTeamAccessChangeList{}
	}
	if facts := state.facts; facts != nil {
		if snapshot.EditReasonId = facts.standing.not(sidecarTeamActEditRules); snapshot.EditReasonId == "" {
			snapshot.EditReasonId = SidecarViewNotBuilt
		}
	}
	if book := state.book; book != nil {
		snapshot.AsOfMillis, snapshot.HasPolicy = book.timeMillis, book.hasDocument
		snapshot.NeededCount, snapshot.AdminCount, snapshot.OneOwner = book.signaturesNeeded, book.adminCount, book.oneOwner
		if role := book.roles[state.roleKey]; role != nil {
			snapshot.Role = role.choice()
		}
	}
	return snapshot
}
