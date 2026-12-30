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
//   - Who may change the rules does so in a draft (sidecar_team_rules_draft.go), a
//     rule at a time (sidecar_team_rules_editor.go). The list shows the rules as
//     they will be, each with what the draft does to it. The draft is shown as one
//     change before it is saved (sidecar_team_rules_change.go).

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
	// an enclave of Subject's, a cloud computer that their agents work on, which becomes
	// one of their devices where people may not let one in themselves. It reads and
	// writes what those reach, and can't approve or let in anything
	SidecarTeamChangeEnclaveAdmit = "enclave_admit"
	SidecarTeamChangeDeviceRevoke = "device_revoke"
	SidecarTeamChangeSuspend      = "suspend"
	SidecarTeamChangeUnsuspend    = "unsuspend"
	// Subject's recovery code: the first that counts, or with Replaces another in its
	// place. Whoever has it can let in that person's next device
	SidecarTeamChangeRecoveryCode = "recovery_code"
	// one this app has no words for
	SidecarTeamChangeOther = "other"
)

// Why the person can't sign a waiting change (SidecarTeamAccessChange.ReasonId), beside
// SidecarTeamErrorAddressUnconfirmed for one that gives more to somebody whose address
// the server's list and the Team's rules don't agree on, SidecarTeamErrorUpgrade for one
// that takes a paid seat while the Team has none free,
// beside SidecarViewNotBuilt and SidecarViewUpdateRequired.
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
	// somebody who would gain by it has no device in the Team yet
	SidecarTeamChangeNoDevice = "no_device"
	// an Owner signs it before this person can
	SidecarTeamChangeOwnerFirst = "owner_first"
	// a device's: the approvals page signs it, and shows what that needs
	SidecarTeamChangeOnApprovals = "on_approvals"
	// the person's signature got no answer: it may be there, and the page says so when it
	// is opened anew
	SidecarTeamChangeNoAnswer = "no_answer"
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
	// SidecarTeamAddressUnconfirmed where the server's list and the Team's rules don't
	// name the same person by the address, else "". A change that gives them more can't
	// be signed then, which its ReasonId says; one that takes a role away can
	AddressId string `json:"address_id"`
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
	// the device is lost or stolen, so what it signed is held back too; of a recovery
	// code: somebody else may have the old one
	Compromised bool `json:"compromised"`
	// of a recovery code: the person has another that counts, which this one ends
	Replaces bool `json:"replaces"`
	// of an enclave: until when it is let in, and SHA-256 of its key in hex, which its
	// owner's device can compare
	EnclaveEndsMillis int64  `json:"enclave_ends_millis"`
	EnclaveKeySha256  string `json:"enclave_key_sha256"`
	// of the admins' roles, with how many of them a change takes before and
	// after, 0 where that stays
	Roles        *SidecarTeamAccessRoleChangeList `json:"roles"`
	NeededBefore int64                            `json:"needed_before"`
	NeededAfter  int64                            `json:"needed_after"`
	// of an own role's rights: its name, "" where the rules have no such role, what it
	// may do before and after, and what each person gains and loses
	RoleName     string                       `json:"role_name"`
	RightsBefore *StringList                  `json:"rights_before"`
	RightsAfter  *StringList                  `json:"rights_after"`
	People       *SidecarTeamRightsPersonList `json:"people"`
	// of a role that follows a group (SidecarTeamChangeRoleFollow), with RoleName or RoleId:
	// whether it follows one from then on, and which, as the provider called it: other
	// people's words
	Follows     bool   `json:"follows"`
	FollowGroup string `json:"follow_group"`
	// of a removal or a change of a role: the shared inboxes, the Team's record and the
	// projects that may be lost for everyone with it, as this device sees them. Named
	// before the person signs. It asks for no yes of its own, since whoever proposed the
	// change gave that
	InboxKeys *SidecarInboxKeysLossList `json:"inbox_keys"`

	// who signed, how many signatures count, and how many it takes
	Signers     *SidecarTeamAccessSubjectList `json:"signers"`
	SignedCount int64                         `json:"signed_count"`
	NeededCount int64                         `json:"needed_count"`
	// when it ends by itself
	EndsMillis int64 `json:"ends_millis"`
	// signed with a recovery key, so it waits for its time however many sign. False for
	// an Owner's that a later one of theirs overtook: an admin can't stop it, and it
	// doesn't take effect by itself
	RecoveryWait bool `json:"recovery_wait"`
	// with RecoveryWait: an Owner's recovery, which takes no other signature, and which
	// only an Owner or another device of that person can stop. False: an Owner or an
	// admin can
	RecoveryOwner bool `json:"recovery_owner"`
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
	// why the person can't change a rule here, "" where they can: also offline, since
	// a draft asks nobody. With SidecarTeamRulesNoPolicy the Team first takes a policy
	// of its own (StartPolicy)
	EditReasonId string `json:"edit_reason_id"`
	// the switches for people's own Bot sessions and for approving with a computer's own
	// unlock, and the change of the rules that is shown, nil for none
	OwnSessions    *SidecarTeamOwnSessions    `json:"own_sessions"`
	ComputerUnlock *SidecarTeamComputerUnlock `json:"computer_unlock"`
	Change         *SidecarTeamRulesChange    `json:"change"`
	// what the person changed in the policy and has not saved, and the rule that is
	// open, nil for none
	Draft  *SidecarTeamRulesDraftState `json:"draft"`
	Editor *SidecarTeamRuleEditor      `json:"editor"`
	// who saved the policy, nil where that is not known
	SavedBy *SidecarTeamAccessSubject `json:"saved_by"`
	// the policy's parts that this page can't show, by their key, and how many tests it
	// has. A change leaves them as they are
	KeptKeys  *StringList `json:"kept_keys"`
	TestCount int64       `json:"test_count"`
	// the rules that this device took as it found them after it was offline for very long,
	// for a person who may change the rules. Null for none
	Taken *SidecarTeamRulesTaken `json:"taken"`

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
	// the changes whose signature by the person got no answer on this page
	unanswered []string

	check      sidecarTeamAccessCheckState
	askerQuery string
	hostQuery  string
	// the check as it is shown
	shownCheck *SidecarTeamAccessCheck

	draft  *sidecarTeamRulesDraft
	editor *sidecarTeamRuleEditorState
	change *sidecarTeamRulesChangeState
	sign   *sidecarTeamSignState
	laid   sidecarTeamRulesLaid

	takenAct sidecarTeamRulesTakenAct
}

// The rules with a draft in them, and of which policy and draft. Immutable.
type sidecarTeamRulesLaid struct {
	book          *sidecarTeamAccessBook
	draft         *sidecarTeamRulesDraft
	entries       []*sidecarTeamRuleEntry
	byKey         map[string]*sidecarTeamRuleEntry
	conflictCount int
	editCount     int64
	// the Team's own roles
	roles []*sidecarTeamOwnRoleEntry
	// a role of the draft has a name that can't be saved
	unnamed bool
}

// The rules of book with draft in them; as they are where neither moved.
func (self *sidecarTeamRulesLaid) of(book *sidecarTeamAccessBook, draft *sidecarTeamRulesDraft) sidecarTeamRulesLaid {
	if self.book == book && self.draft == draft {
		return *self
	}
	laid := sidecarTeamRulesLaid{book: book, draft: draft, byKey: map[string]*sidecarTeamRuleEntry{}}
	if book != nil {
		laid.entries, laid.conflictCount = draft.lay(book.sidecarTeamAccess.rules)
		roles, conflictCount := draft.layRoles(book.ownRoles)
		laid.roles, laid.conflictCount = roles, laid.conflictCount+conflictCount
		laid.unnamed = slices.ContainsFunc(roles, func(entry *sidecarTeamOwnRoleEntry) bool {
			return (entry.mark == SidecarTeamRulesMarkAdded || entry.mark == SidecarTeamRulesMarkChanged) && laid.roleNameError(entry) != ""
		})
	}
	for _, entry := range laid.entries {
		laid.byKey[entry.key()] = entry
	}
	laid.editCount = draft.count(laid.entries)
	return laid
}

func (self *sidecarTeamRulesState) entry(key string) *sidecarTeamRuleEntry {
	return self.laid.byKey[key]
}

// The rule above or below entry among those of its kind that stand, nil for none.
func (self *sidecarTeamRulesState) beside(entry *sidecarTeamRuleEntry, down bool) *sidecarTeamRuleEntry {
	var last *sidecarTeamRuleEntry
	passed := false
	for _, each := range self.laid.entries {
		switch {
		case each.kind != entry.kind:
		case each == entry:
			if !down {
				return last
			}
			passed = true
		case !each.stands():
		case passed:
			return each
		default:
			last = each
		}
	}
	return nil
}

// Why the person can't change the policy here, "" where they can. A draft needs no
// connection.
func sidecarTeamRulesEditReason(facts *sidecarTeamFacts, book *sidecarTeamAccessBook) string {
	if facts == nil {
		return SidecarTeamNotUnread
	}
	if reason := facts.standing.not(sidecarTeamActEditRules); reason != "" && reason != SidecarTeamNotOffline {
		return reason
	}
	switch {
	case book == nil:
		return SidecarTeamNotUnread
	case !book.hasDocument:
		return SidecarTeamRulesNoPolicy
	case len(book.sidecarTeamAccess.rules) != 0 && book.sidecarTeamAccess.rules[0].text == "":
		// an older daemon doesn't say how the policy writes them
		return SidecarViewUpdateRequired
	}
	return ""
}

// The draft as a page shows it.
func sidecarTeamRulesDraftState(facts *sidecarTeamFacts, book *sidecarTeamAccessBook, laid *sidecarTeamRulesLaid) *SidecarTeamRulesDraftState {
	shown := &SidecarTeamRulesDraftState{EditCount: laid.editCount, ConflictCount: int64(laid.conflictCount)}
	shown.ReviewReasonId = sidecarTeamRulesEditReason(facts, book)
	switch {
	case shown.ReviewReasonId != "":
	case facts.standing.offline:
		shown.ReviewReasonId = SidecarTeamNotOffline
	case 0 < shown.ConflictCount:
		shown.ReviewReasonId = SidecarTeamRulesMarkConflict
	case laid.unnamed:
		shown.ReviewReasonId = SidecarTeamRulesRoleName
	}
	return shown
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
	changes      *sidecarTeamRulesChanger[sidecarTeamRulesState]
	nextEditorId int64
	signSends    sidecarViewSends
	takenSends   sidecarViewSends
	// the groups that a change to sign is about, read as it is opened
	groups     sidecarTeamGroupsSource
	signAsks   sidecarViewAsks
	nextSignId int64
}

// The access rules of the Team of the person signed in to api. Close it with the
// screen.
func (self *Sidecar) OpenTeamRulesViewController(api *Api) *SidecarTeamRulesViewController {
	source := newSidecarTeamViewSource(self, api)
	view := newSidecarTeamRulesViewController(self.ctx, source, source, newSidecarViewPersonMember(self, api), &self.teamRulesDrafts)
	view.groups = source
	return view
}

func newSidecarTeamRulesViewController(ctx context.Context, source sidecarTeamAccessSource, writer sidecarTeamRulesWriter, member sidecarViewMember,
	drafts *sidecarTeamRulesDrafts,
) *SidecarTeamRulesViewController {
	self := &SidecarTeamRulesViewController{source: source, writer: writer}
	opened := sidecarTeamRulesState{limit: sidecarTeamAccessPageRowCount, check: sidecarTeamAccessCheckState{protocol: SidecarTeamAccessTcp, step: SidecarTeamAccessCheckEdit}}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), opened, sidecarViewHooks[sidecarTeamRulesState]{
		member: member,
		left: func(state *sidecarTeamRulesState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: func() {
			self.reading.start()
			self.changes.start()
		},
		stop: func() {
			if self.current().check.step == SidecarTeamAccessCheckChecking {
				self.editCheck(func(check *sidecarTeamAccessCheckState) {})
			}
			self.changes.stop()
			self.dropSign()
		},
	})
	self.changes = &sidecarTeamRulesChanger[sidecarTeamRulesState]{
		view: self.sidecarView, writer: writer, drafts: drafts,
		changeOf: func(state *sidecarTeamRulesState) **sidecarTeamRulesChangeState { return &state.change },
		draftOf:  func(state *sidecarTeamRulesState) **sidecarTeamRulesDraft { return &state.draft },
		bookOf:   func(state *sidecarTeamRulesState) *sidecarTeamAccessBook { return state.book },
		factsOf:  func(state *sidecarTeamRulesState) *sidecarTeamFacts { return state.facts },
		show:     self.show,
		refresh:  func() { self.reading.refresh(self.current().facts) },
	}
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
	state.laid = state.laid.of(state.book, state.draft)
	if book := state.book; book != nil {
		query := sidecarTeamAccessQuery(state.query)
		var reach map[*sidecarTeamAccessRule]bool
		// how a rule of the draft names the role's holders
		names := []string{state.roleKey}
		if role := book.roles[state.roleKey]; role != nil {
			reach = map[*sidecarTeamAccessRule]bool{}
			for _, i := range role.reach {
				reach[book.sidecarTeamAccess.rules[i]] = true
			}
			for _, own := range book.ownRoles {
				if sidecarTeamOwnRoleKey(own.id) == state.roleKey {
					names = append(names, own.group, own.tag)
				}
			}
		} else {
			// the policy has the role no more, so its rules are none to choose by
			state.roleKey = ""
		}
		whole := query == "" && reach == nil
		firsts, lasts := map[string]*sidecarTeamRuleEntry{}, map[string]*sidecarTeamRuleEntry{}
		if whole && sidecarTeamRulesEditReason(state.facts, book) == "" {
			for _, entry := range state.laid.entries {
				if entry.stands() {
					if firsts[entry.kind] == nil {
						firsts[entry.kind] = entry
					}
					lasts[entry.kind] = entry
				}
			}
		}
		for _, entry := range state.laid.entries {
			if reach != nil && !(entry.rule != nil && reach[entry.rule]) && !slices.ContainsFunc(entry.now().from, func(from string) bool { return slices.Contains(names, from) }) {
				continue
			}
			if !whole {
				fields := entry.now()
				texts := slices.Concat([]string{fields.name, fields.note}, fields.from, fields.to, fields.allow, fields.ports, fields.via, fields.approvers)
				if !sidecarTeamAccessFinds(query, texts...) {
					continue
				}
			}
			if matchCount += 1; matchCount <= state.limit {
				row := entry.row()
				if last := lasts[entry.kind]; last != nil && entry.stands() {
					row.CanMoveUp, row.CanMoveDown = entry != firsts[entry.kind], entry != last
					row.CanMove = row.CanMoveUp || row.CanMoveDown
				}
				rows = append(rows, row)
			}
		}
		for _, proposal := range book.proposals {
			change := book.change(proposal, state.signsChanges())
			change.ReasonId = state.notSignable(proposal)
			state.waiting.Add(change)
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
	self.showEditor(state)
}

// A waiting change as the page shows it, for a person whose role signs such changes,
// or for one whose role doesn't.
func (self *sidecarTeamAccessBook) change(proposal *sidecarTeamAccessProposal, signs bool) *SidecarTeamAccessChange {
	owners := proposal.window && proposal.stopBy == "owner"
	overtaken := owners && !proposal.alone
	change := &SidecarTeamAccessChange{
		Key: proposal.id, ChangeId: proposal.change, RoleId: proposal.role, Tags: sidecarTeamAccessTexts(proposal.tags), Compromised: proposal.compromised, Replaces: proposal.replaces,
		EnclaveEndsMillis: proposal.enclaveEndsMillis, EnclaveKeySha256: proposal.enclaveKeySha256,
		Roles: &SidecarTeamAccessRoleChangeList{}, Signers: &SidecarTeamAccessSubjectList{}, SignedCount: proposal.counted, NeededCount: proposal.needed,
		EndsMillis: proposal.notAfterMillis, RecoveryWait: proposal.window && !overtaken, RecoveryOwner: owners && proposal.alone, ReasonId: self.whyNotSignable(proposal, signs), Completes: proposal.completes && !overtaken, NeedsOwner: proposal.needsOwner,
	}
	if change.RecoveryOwner {
		// the code alone is enough
		change.NeededCount = change.SignedCount
	}
	if proposal.memberId != "" || proposal.deviceId != "" {
		change.Subject = self.signedFor(proposal.memberId, proposal.deviceId)
	}
	for _, role := range proposal.roles {
		change.Roles.Add(&SidecarTeamAccessRoleChange{
			Person: self.signedFor(role.memberId, ""), BeforeRoleId: role.before, AfterRoleId: role.after, Devices: self.devicesOf(role.memberId),
			AddressId: self.addressId(role.memberId, self.emails[role.memberId]),
		})
	}
	change.RightsBefore, change.RightsAfter = sidecarTeamAccessTexts(proposal.rightsBefore), sidecarTeamAccessTexts(proposal.rightsAfter)
	change.People, change.InboxKeys = self.rightsPeople(proposal.rightsMoved), proposal.losses.list()
	if role := self.roles[sidecarTeamOwnRoleKey(proposal.ownRoleId)]; role != nil {
		change.RoleName = sidecarViewLine(role.name)
	}
	change.Follows, change.FollowGroup = proposal.follows, sidecarViewLine(proposal.followGroup)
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

// Changes the draft or the open rule, for who may change the policy and while
// nothing of it is being saved.
func (self *SidecarTeamRulesViewController) edit(change func(state *sidecarTeamRulesState)) {
	self.do(func() {
		if state := self.current(); self.changes.saving() || sidecarTeamRulesEditReason(state.facts, state.book) != "" {
			return
		}
		sidecarViewSet(self.sidecarView, func(state *sidecarTeamRulesState) {
			change(state)
			self.show(state)
		})
	})
}

// Changes what the draft does with the row with key.
func (self *SidecarTeamRulesViewController) draftRow(key string, change func(state *sidecarTeamRulesState, entry *sidecarTeamRuleEntry) *sidecarTeamRulesDraft) {
	self.edit(func(state *sidecarTeamRulesState) {
		if entry := state.entry(key); entry != nil {
			if draft := change(state, entry); draft != state.draft {
				self.changes.redraft(state, draft)
			}
		}
	})
}

// Takes a row's rule out of the policy, in the draft.
func (self *SidecarTeamRulesViewController) RemoveRule(key string) {
	self.draftRow(key, func(state *sidecarTeamRulesState, entry *sidecarTeamRuleEntry) *sidecarTeamRulesDraft {
		if !entry.stands() {
			return state.draft
		}
		return state.draft.remove(entry)
	})
}

// Takes back whatever the draft does with a row's rule.
func (self *SidecarTeamRulesViewController) UndoRule(key string) {
	self.draftRow(key, func(state *sidecarTeamRulesState, entry *sidecarTeamRuleEntry) *sidecarTeamRulesDraft {
		if entry.mark == "" {
			return state.draft
		}
		return state.draft.undo(entry)
	})
}

// Has a conflict's rule, as the person wrote it, as a rule of its own at the end of
// the list. The rule that somebody else changed stays as they have it.
func (self *SidecarTeamRulesViewController) KeepConflict(key string) {
	self.draftRow(key, func(state *sidecarTeamRulesState, entry *sidecarTeamRuleEntry) *sidecarTeamRulesDraft {
		if entry.mark != SidecarTeamRulesMarkConflict || entry.edit.act == sidecarTeamRulesEditRemove {
			return state.draft
		}
		return state.draft.keep(entry)
	})
}

// Puts a row's rule right below the one with afterKey, "" for the first place among
// the rules of its kind. Where a rule stands changes nobody's access.
func (self *SidecarTeamRulesViewController) MoveRule(key string, afterKey string) {
	self.draftRow(key, func(state *sidecarTeamRulesState, entry *sidecarTeamRuleEntry) *sidecarTeamRulesDraft {
		var after *sidecarTeamRuleEntry
		if afterKey != "" {
			if after = state.entry(afterKey); after == nil || after == entry || after.kind != entry.kind || !after.stands() {
				return state.draft
			}
		}
		return state.moved(entry, after)
	})
}

// The draft with entry below after, nil for the first place.
func (self *sidecarTeamRulesState) moved(entry *sidecarTeamRuleEntry, after *sidecarTeamRuleEntry) *sidecarTeamRulesDraft {
	if !entry.stands() {
		return self.draft
	}
	var at *sidecarTeamRuleAt
	if after != nil {
		named := after.at()
		at = &named
	}
	return self.draft.move(entry, at, self.book.sidecarTeamAccess.rules)
}

func (self *SidecarTeamRulesViewController) MoveRuleUp(key string) {
	self.draftRow(key, func(state *sidecarTeamRulesState, entry *sidecarTeamRuleEntry) *sidecarTeamRulesDraft {
		above := state.beside(entry, false)
		if above == nil {
			return state.draft
		}
		return state.moved(entry, state.beside(above, false))
	})
}

func (self *SidecarTeamRulesViewController) MoveRuleDown(key string) {
	self.draftRow(key, func(state *sidecarTeamRulesState, entry *sidecarTeamRuleEntry) *sidecarTeamRulesDraft {
		below := state.beside(entry, true)
		if below == nil {
			return state.draft
		}
		return state.moved(entry, below)
	})
}

// Forgets what the person changed in the policy and has not saved, on this page and
// in groups.
func (self *SidecarTeamRulesViewController) DiscardDraft() {
	self.edit(func(state *sidecarTeamRulesState) {
		state.editor = nil
		self.changes.redraft(state, nil)
	})
}

// Works out what the draft changes, and shows it to be confirmed.
func (self *SidecarTeamRulesViewController) Review() {
	self.do(func() {
		state := self.current()
		if sidecarTeamRulesDraftState(state.facts, state.book, &state.laid).ReviewReasonId == "" {
			self.changes.review()
		}
	})
}

// Works out what it changes that a Team without a policy of its own takes the one
// that a new Team starts with, and shows it to be confirmed.
func (self *SidecarTeamRulesViewController) StartPolicy() {
	self.do(func() {
		state := self.current()
		if self.changes.saving() || state.facts == nil || state.facts.standing.offline || sidecarTeamRulesEditReason(state.facts, state.book) != SidecarTeamRulesNoPolicy {
			return
		}
		self.changes.openEdits(SidecarTeamRulesStart, nil, []*sidecarTeamRulesEdit{{act: sidecarTeamRulesEditStart}}, nil)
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

// A policy was read: the draft is laid over it, and an answer by the one before is
// asked for again.
func (self *SidecarTeamRulesViewController) policyRead() {
	self.changes.takeUp()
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
		Version:        nowVersion,
		Read:           sidecarTeamAccessReadState(&state.read, &state.teamRead, state.facts),
		EditReasonId:   sidecarTeamRulesEditReason(state.facts, state.book),
		Check:          state.shownCheck,
		Query:          state.query,
		List:           sidecarListWindowOf(&state.rows, heldRows, rows.Add),
		Rows:           rows,
		Waiting:        state.waiting,
		OwnSessions:    state.ownSessions(),
		ComputerUnlock: state.computerUnlock(),
		Draft:          sidecarTeamRulesDraftState(state.facts, state.book, &state.laid),
		KeptKeys:       NewStringList(),
		Sign:           state.sign.snapshot(),
		Taken:          state.taken(),
	}
	if state.change != nil {
		snapshot.Change = state.change.shown
	}
	if state.editor != nil {
		snapshot.Editor = state.editor.shown
	}
	if snapshot.Check == nil {
		snapshot.Check = &SidecarTeamAccessCheck{ProtocolId: state.check.protocol, StateId: state.check.step, Askers: &SidecarTeamAccessChoiceList{}, Hosts: &SidecarTeamAccessChoiceList{}}
	}
	if snapshot.Waiting == nil {
		snapshot.Waiting = &SidecarTeamAccessChangeList{}
	}
	if book := state.book; book != nil {
		snapshot.AsOfMillis, snapshot.HasPolicy = book.timeMillis, book.hasDocument
		snapshot.NeededCount, snapshot.AdminCount, snapshot.OneOwner = book.signaturesNeeded, book.adminCount, book.oneOwner
		snapshot.KeptKeys, snapshot.TestCount = sidecarTeamAccessTexts(book.keptKeys), book.testCount
		if book.savedMemberId != "" || book.savedDeviceId != "" {
			snapshot.SavedBy = book.subject(book.savedMemberId, book.savedDeviceId)
		}
		if role := book.roles[state.roleKey]; role != nil {
			snapshot.Role = role.choice()
		}
	}
	return snapshot
}
