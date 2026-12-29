//go:build !ios_extension

package sdk

// sidecar_team_access.go -- the Team's roles and access rules as the pages about
// them share them (DESIGN-UI.md's TM5 to TM7; DESIGN §7.5, §8.4 to §8.8).
//
//   - What is shown is the network's own signed access policy, as this device
//     last verified it, with the time it is as of. No server says who holds a
//     role or what a rule is. The one thing a server says is the address of a
//     person whom the policy names by id alone, as the People page has it.
//   - A policy that this device does not hold is one that can't be told, and
//     never an empty one.
//   - Names, notes and the policy's selectors are other people's words: shown,
//     and nothing else.

import (
	"context"
	"slices"
	"strings"
	"time"
)

// What a role is made of (SidecarTeamAccessRoleRow.KindId), beside
// SidecarTeamAccessOwn. The groups and tags of the policy that no role of the Team's
// own is made of are listed as roles too (D-UI-64).
const (
	// one of the seven, SidecarTeamRole* in RoleId
	SidecarTeamAccessBuiltIn = "built_in"
	// people
	SidecarTeamAccessGroup = "group"
	// devices
	SidecarTeamAccessTag = "tag"
	// a single device, as one that asks or is asked for
	SidecarTeamAccessDevice = "device"
)

// A role has no address range (SidecarTeamAccessRoleRow.RangeId).
const SidecarTeamRangeNone = "not_set_up"

// Why an admitted device may not be used now (SidecarTeamAccessHolderRow.StateId),
// "" for one that may.
const (
	SidecarTeamAccessDeviceSuspended = "suspended"
	SidecarTeamAccessDeviceParked    = "parked"
	SidecarTeamAccessDeviceExpired   = "expired"
)

// What a rule does (SidecarTeamAccessRuleRow.KindId).
const (
	SidecarTeamAccessRuleGrant = "grant"
	// it lets people ask, and someone approve
	SidecarTeamAccessRuleRequest = "request"
)

// Why the policy can't be told (SidecarReadState.ErrorId, and a check's
// ReasonId).
const (
	// this device has not verified the Team's policy yet
	SidecarTeamAccessNotHeld = "not_held"
	// the Team uses rules that this version of the app can't read
	SidecarTeamAccessUpgrade = "upgrade_required"
	// the Team's log contradicts itself, so nothing of it is taken for true
	SidecarTeamAccessForked = "forked"
)

// What a role manages (SidecarTeamAccessRolePage.Manages), each a right of
// DESIGN's roles.
const (
	SidecarTeamManagesPeople       = "people"
	SidecarTeamManagesDevices      = "devices"
	SidecarTeamManagesAccessRules  = "access_rules"
	SidecarTeamManagesAuthKeys     = "auth_keys"
	SidecarTeamManagesSignIn       = "sign_in"
	SidecarTeamManagesDomains      = "domains"
	SidecarTeamManagesBilling      = "billing"
	SidecarTeamManagesAuditLog     = "audit_log"
	SidecarTeamManagesAuditSending = "audit_sending"
	SidecarTeamManagesDeletion     = "deletion"
)

var sidecarTeamManages = []struct {
	act sidecarTeamAct
	id  string
}{
	{act: sidecarTeamActInvite, id: SidecarTeamManagesPeople},
	{act: sidecarTeamActApproveDevices, id: SidecarTeamManagesDevices},
	{act: sidecarTeamActEditRules, id: SidecarTeamManagesAccessRules},
	{act: sidecarTeamActManageKeys, id: SidecarTeamManagesAuthKeys},
	{act: sidecarTeamActManageSignIn, id: SidecarTeamManagesSignIn},
	{act: sidecarTeamActManageDomains, id: SidecarTeamManagesDomains},
	{act: sidecarTeamActBuySeats, id: SidecarTeamManagesBilling},
	{act: sidecarTeamActReadAudit, id: SidecarTeamManagesAuditLog},
	{act: sidecarTeamActManageWebhooks, id: SidecarTeamManagesAuditSending},
	{act: sidecarTeamActDelete, id: SidecarTeamManagesDeletion},
}

// One role of the list.
type SidecarTeamAccessRoleRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// SidecarTeamAccessOwn, SidecarTeamAccessBuiltIn, SidecarTeamAccessGroup or
	// SidecarTeamAccessTag
	KindId string `json:"kind_id"`
	// a built-in role's SidecarTeamRole* value, else ""
	RoleId string `json:"role_id"`
	// an own role's, a group's or a tag's name as its writer has it, else ""
	Name string `json:"name"`
	// an identity provider keeps the group
	Directory bool `json:"directory"`
	// the people who hold it, and their devices, or the devices of a tag
	PersonCount int64 `json:"person_count"`
	DeviceCount int64 `json:"device_count"`
	// the rules that let its holders reach something
	RuleCount int64 `json:"rule_count"`
	// SidecarTeamRangeNone or SidecarTeamRangeSet
	RangeId string `json:"range_id"`
	// the range, "" where this device can't read the Team's block, how many addresses it
	// has, and how many of them devices have. An address says nothing about who somebody
	// is: a device may choose its own
	Range      string `json:"range"`
	RangeSize  int64  `json:"range_size"`
	RangeTaken int64  `json:"range_taken"`
	// what the person's draft does with an own role, a SidecarTeamRulesMark* value, ""
	// for nothing
	MarkId string `json:"mark_id"`
}

type SidecarTeamAccessRoleRowList struct {
	exportedList[*SidecarTeamAccessRoleRow]
}

func (self *SidecarTeamAccessRoleRow) rowKey() string {
	return self.Key
}

func (self *SidecarTeamAccessRoleRow) rowVersion() *int64 {
	return &self.Version
}

// One rule of the policy, each list of it as DESIGN §8.4 writes the selectors:
// group:design, tag:db, autogroup:member, an address, a device's name, "*".
type SidecarTeamAccessRuleRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// SidecarTeamAccessRuleGrant or SidecarTeamAccessRuleRequest
	KindId string `json:"kind_id"`
	// its place among the policy's rules of its kind, from 1
	Number int64 `json:"number"`
	// the name and the note its writer gave it, "" for none
	Name string `json:"name"`
	Note string `json:"note"`
	// who, what they reach, and what they may do there
	From  *StringList `json:"from"`
	To    *StringList `json:"to"`
	Allow *StringList `json:"allow"`
	// none for every port
	Ports *StringList `json:"ports"`
	Via   *StringList `json:"via"`
	// 0 for a rule without an end
	ExpiresMillis int64 `json:"expires_millis"`
	Expired       bool  `json:"expired"`
	// a request rule's: who approves, how many of them, and for how long at most
	Approvers         *StringList `json:"approvers"`
	ApproverCount     int64       `json:"approver_count"`
	MaxDurationMillis int64       `json:"max_duration_millis"`

	// what the person's draft does with it (sidecar_team_rules_draft.go): a
	// SidecarTeamRulesMark* value, "" for nothing. A changed rule is as it will be
	MarkId string `json:"mark_id"`
	// of a conflict, which says what the person wanted: SidecarTeamRulesMarkChanged or
	// SidecarTeamRulesMarkRemoved
	WantedId string `json:"wanted_id"`
	// it can stand elsewhere among the rules of its kind, which changes nobody's
	// access: not while a search or a role leaves rules out
	CanMove     bool `json:"can_move"`
	CanMoveUp   bool `json:"can_move_up"`
	CanMoveDown bool `json:"can_move_down"`
	// what the policy says of it beside all this: the comment above it, and the names
	// of its other keys
	Comment  string      `json:"comment"`
	KeptKeys *StringList `json:"kept_keys"`
}

type SidecarTeamAccessRuleRowList struct {
	exportedList[*SidecarTeamAccessRuleRow]
}

func (self *SidecarTeamAccessRuleRow) rowKey() string {
	return self.Key
}

func (self *SidecarTeamAccessRuleRow) rowVersion() *int64 {
	return &self.Version
}

// Someone or something that holds a role: a person, or a device of a tag.
type SidecarTeamAccessHolderRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a person, else a device
	IsPerson bool `json:"is_person"`
	// "" for an address in a group that is nobody's in the Team
	MemberId string `json:"member_id"`
	// the person's, or of whom a tagged device is; "" where it is not known
	Email string `json:"email"`
	Me    bool   `json:"me"`
	// the person is in the Team, and holds the role by the rules in force: a
	// group's new person does from the Team's next saved policy on
	InTeam  bool `json:"in_team"`
	InForce bool `json:"in_force"`
	// a person's devices
	DeviceCount int64 `json:"device_count"`

	// a device's
	DeviceId   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	// "" where this device can't read it
	Address   string `json:"address"`
	Ephemeral bool   `json:"ephemeral"`
	// a SidecarTeamAccessDevice* value
	StateId string `json:"state_id"`
	// what let the device in, nil for a person and where this device can't tell
	LetIn *SidecarDeviceLetIn `json:"let_in"`
}

type SidecarTeamAccessHolderRowList struct {
	exportedList[*SidecarTeamAccessHolderRow]
}

func (self *SidecarTeamAccessHolderRow) rowKey() string {
	return self.Key
}

func (self *SidecarTeamAccessHolderRow) rowVersion() *int64 {
	return &self.Version
}

// The Team's own block of addresses.
type SidecarTeamAddresses struct {
	// such as 100.80.0.0/16
	Block string `json:"block"`
	// its first part, which stays with the Team's services
	Services string `json:"services"`
	// how many addresses devices can have, and how many are taken or kept
	DeviceLimit int64 `json:"device_limit"`
	TakenCount  int64 `json:"taken_count"`
}

// A person or a device of a waiting change.
type SidecarTeamAccessSubject struct {
	// "" for a device alone
	MemberId string `json:"member_id"`
	Email    string `json:"email"`
	Me       bool   `json:"me"`
	// "" for a person alone
	DeviceId   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	// signed with a recovery key, which is no device's
	Recovery bool `json:"recovery"`
}

type SidecarTeamAccessSubjectList struct {
	exportedList[*SidecarTeamAccessSubject]
}

// The policy as one verified state has it. Immutable once a source gave it: the
// lists in it are given to apps as copies.
type sidecarTeamAccess struct {
	// the state it is as of
	stateNumber uint64
	timeMillis  int64
	hasDocument bool
	roles       []*sidecarTeamAccessRole
	rules       []*sidecarTeamAccessRule
	devices     []*sidecarTeamAccessDevice
	// the addresses of the Team's people that the People page lists, by member id:
	// for whom the policy names by id alone
	emails    map[string]string
	addresses *SidecarTeamAddresses
	proposals []*sidecarTeamAccessProposal
	// how many of the admins a change of theirs takes
	signaturesNeeded int64
	adminCount       int64
	oneOwner         bool
	// a SidecarTeamOwnSessions* value
	ownSessions string
	// a SidecarTeamUnlock* value, and how many rules say otherwise
	computerUnlock  string
	unlockRuleCount int64

	// how many tests the policy has, its parts that no page draws, and who saved it,
	// "" where that is not known
	testCount     int64
	keptKeys      []string
	savedMemberId string
	savedDeviceId string
	// the rules that this device took as it found them and nobody has looked at, oldest
	// first, empty for a person who can't change the rules
	rulesTaken []*sidecarTeamRulesTaken

	// the Team's own roles, and the ranges of the built-in ones, as the policy has them
	ownRoles []*sidecarTeamOwnRole
	// what the log signs for each role, the Team can make roles, and the rights that this
	// person can sign for and those that too few people could
	rights      []*sidecarTeamRoleRights
	ownRolesOn  bool
	mayGive     []string
	notSignable []string
}

type sidecarTeamAccessRole struct {
	key       string
	kind      string
	name      string
	directory bool
	people    []*sidecarTeamAccessPerson
	deviceIds []string
	owners    []string
	// the places in rules of those that take a holder of this role
	reach []int
	// of an own role: its range, and that it is made of a group of people
	addressRange string
	ofPeople     bool
}

// Whether the role can follow a group at the sign-in provider: one of the Team's own that
// is made of a group, and the built-in ones that the core lets follow one
// (config_role_follow.go). Never Owner.
func (self *sidecarTeamAccessRole) canFollow() bool {
	switch self.kind {
	case SidecarTeamAccessOwn:
		return self.ofPeople
	case SidecarTeamAccessBuiltIn:
		return self.name == "admin" || self.name == "billing_admin" || self.name == "auditor"
	}
	return false
}

type sidecarTeamAccessPerson struct {
	memberId string
	email    string
	inTeam   bool
	inForce  bool
}

type sidecarTeamAccessRule struct {
	id            string
	kind          string
	number        int64
	name          string
	note          string
	from          []string
	to            []string
	allow         []string
	ports         []string
	via           []string
	expiresMillis int64
	expired       bool
	approvers     []string
	approverCount int64
	maxMillis     int64

	// its exact text in the policy, by which an edit names it, "" where an older
	// daemon doesn't say
	text     string
	comment  string
	keptKeys []string
}

type sidecarTeamAccessDevice struct {
	id        string
	memberId  string
	sponsorId string
	name      string
	tags      []string
	ephemeral bool
	address   string
	state     string
	letIn     *SidecarDeviceLetIn
}

// One change that waits for more admins (sidecar_team_rules_view_controller.go).
type sidecarTeamAccessProposal struct {
	id             string
	change         string
	shown          bool
	notAfterMillis int64
	window         bool
	signers        []*sidecarTeamAccessSigner
	counted        int64
	needed         int64
	signed         bool
	maySign        bool
	memberId       string
	deviceId       string
	role           string
	tags           []string
	compromised    bool
	replaces       bool
	// of an enclave
	enclaveEndsMillis int64
	enclaveKeySha256  string
	roles             []*sidecarTeamAccessRoleChange
	neededBefore      int64
	neededAfter       int64
	// the signature of this device is the last it takes
	completes bool
	// it makes or removes an Owner, and no Owner has signed, this device's signature
	// counted
	needsOwner bool
	// of a recovery: who can stop it, as SidecarApprovalItem.StopBy, and whether no
	// other signature is needed
	stopBy string
	alone  bool
	// a later set of the admins waits
	superseded bool
	// every admin would have to sign from then on
	locking bool
	// somebody who would gain by it has no device of their own yet
	noDevice bool
	// an Owner has to sign before this device
	ownerFirst bool
	// it takes a paid seat and the Team has none free: nobody signs it before one is
	// bought or freed
	needsSeat bool
	// the members it gives more, by the core: their address has to be confirmed
	gaining []string
	// names at its signature what this says it does, "" from an older daemon
	digest string
	// of a role that follows a group, or none any more
	follows     bool
	followGroup string
	// of an own role's rights
	ownRoleId    string
	rightsBefore []string
	rightsAfter  []string
	rightsMoved  []*sidecarTeamRightsMoved
	// what a removal or a change of a role takes along
	losses sidecarInboxKeysLosses
}

type sidecarTeamAccessSigner struct {
	memberId string
	deviceId string
	recovery bool
}

type sidecarTeamAccessRoleChange struct {
	memberId string
	before   string
	after    string
}

// What a question asks: a role's key or a device, and the port of a device.
type sidecarTeamAccessQuestion struct {
	role     string
	deviceId string
	hostId   string
	protocol string
	port     int64
}

// What the policy says to it.
type sidecarTeamAccessAnswer struct {
	answer string
	reason string
	// the reason is the asked device's, not the asker's
	host bool
	// the id of the policy's rule it stands on, "" for none
	ruleId string
	// a permission that somebody approved, and no rule, is what it stands on
	granted    bool
	timeMillis int64
}

// The access pages' source. Safe for concurrent use.
type sidecarTeamAccessSource interface {
	sidecarTeamSource
	// The whole policy as this device last verified it. It asks no server, save for the
	// people of a Team that has more of them than the Team's own read lists.
	access(ctx context.Context) (*sidecarTeamAccess, error)
	check(ctx context.Context, question *sidecarTeamAccessQuestion) (*sidecarTeamAccessAnswer, error)
}

// The policy as a page looks things up in it.
type sidecarTeamAccessBook struct {
	*sidecarTeamAccess
	// the person's own membership
	memberId string
	devices  map[string]*sidecarTeamAccessDevice
	emails   map[string]string
	rules    map[string]*sidecarTeamAccessRule
	roles    map[string]*sidecarTeamAccessRole
	// each member's devices
	deviceCounts map[string]int64
	// the Team's people whose address is known, by address, and each one's member
	people    []*sidecarTeamAccessPerson
	memberIds map[string]string
	// the Team's own roles, and the keys of the groups and tags that they are made of
	own  []*sidecarTeamAccessRole
	made map[string]bool
}

func newSidecarTeamAccessBook(access *sidecarTeamAccess, facts *sidecarTeamFacts) *sidecarTeamAccessBook {
	book := &sidecarTeamAccessBook{
		sidecarTeamAccess: access, devices: map[string]*sidecarTeamAccessDevice{}, emails: map[string]string{},
		rules: map[string]*sidecarTeamAccessRule{}, roles: map[string]*sidecarTeamAccessRole{}, deviceCounts: map[string]int64{},
		memberIds: map[string]string{},
	}
	if facts != nil {
		book.memberId = facts.memberId
	}
	inTeam := func(memberId string, email string) {
		if key := strings.ToLower(email); key != "" && memberId != "" && book.memberIds[key] == "" {
			book.memberIds[key] = memberId
			book.people = append(book.people, &sidecarTeamAccessPerson{memberId: memberId, email: email, inTeam: true})
		}
	}
	for memberId, email := range access.emails {
		book.emails[memberId] = email
		inTeam(memberId, email)
	}
	for _, device := range access.devices {
		book.devices[device.id] = device
		if device.memberId != "" {
			book.deviceCounts[device.memberId] += 1
		}
	}
	for _, rule := range access.rules {
		book.rules[rule.id] = rule
	}
	for _, role := range access.roles {
		book.roles[role.key] = role
		for _, person := range role.people {
			if person.memberId != "" && person.email != "" {
				book.emails[person.memberId] = person.email
			}
			if person.inTeam {
				inTeam(person.memberId, person.email)
			}
		}
	}
	slices.SortFunc(book.people, func(a *sidecarTeamAccessPerson, b *sidecarTeamAccessPerson) int {
		return strings.Compare(a.email, b.email)
	})
	book.addOwnRoles()
	return book
}

// The list as an app has it, each text as a screen may draw it.
func sidecarTeamAccessTexts(texts []string) *StringList {
	list := NewStringList()
	for _, text := range texts {
		list.Add(sidecarViewLine(text))
	}
	return list
}

func (self *sidecarTeamAccessRole) row() *SidecarTeamAccessRoleRow {
	row := &SidecarTeamAccessRoleRow{
		Key: self.key, KindId: self.kind, Directory: self.directory, PersonCount: int64(len(self.people)), DeviceCount: int64(len(self.deviceIds)),
		RuleCount: int64(len(self.reach)), RangeId: SidecarTeamRangeNone,
	}
	if self.kind == SidecarTeamAccessBuiltIn {
		row.RoleId = self.name
	} else {
		row.Name = sidecarViewLine(self.name)
	}
	return row
}

func (self *sidecarTeamAccessRule) row() *SidecarTeamAccessRuleRow {
	return &SidecarTeamAccessRuleRow{
		Key: self.id, KindId: self.kind, Number: self.number, Name: sidecarViewLine(self.name), Note: sidecarViewLine(self.note),
		From: sidecarTeamAccessTexts(self.from), To: sidecarTeamAccessTexts(self.to), Allow: sidecarTeamAccessTexts(self.allow),
		Ports: sidecarTeamAccessTexts(self.ports), Via: sidecarTeamAccessTexts(self.via), ExpiresMillis: self.expiresMillis, Expired: self.expired,
		Approvers: sidecarTeamAccessTexts(self.approvers), ApproverCount: self.approverCount, MaxDurationMillis: self.maxMillis,
		Comment: sidecarShownText(self.comment), KeptKeys: sidecarTeamAccessTexts(self.keptKeys),
	}
}

// Who holds role, the person's own row first and then as the policy has them.
func (self *sidecarTeamAccessBook) holders(role *sidecarTeamAccessRole) []*SidecarTeamAccessHolderRow {
	rows := []*SidecarTeamAccessHolderRow{}
	if role.kind == SidecarTeamAccessOwn {
		// its people, then its devices
		people := &sidecarTeamAccessRole{kind: SidecarTeamAccessGroup, people: role.people}
		devices := &sidecarTeamAccessRole{kind: SidecarTeamAccessTag, deviceIds: role.deviceIds}
		return append(self.holders(people), self.holders(devices)...)
	}
	if role.kind == SidecarTeamAccessTag {
		for _, deviceId := range role.deviceIds {
			if device := self.devices[deviceId]; device != nil {
				memberId := device.memberId
				if memberId == "" {
					memberId = device.sponsorId
				}
				rows = append(rows, &SidecarTeamAccessHolderRow{
					Key: device.id, MemberId: memberId, Email: sidecarViewLine(self.emails[memberId]), Me: memberId != "" && memberId == self.memberId, InTeam: true, InForce: true,
					DeviceId: device.id, DeviceName: sidecarViewLine(device.name), Address: device.address, Ephemeral: device.ephemeral, StateId: device.state,
					LetIn: device.letIn,
				})
			}
		}
		return rows
	}
	for _, person := range role.people {
		row := &SidecarTeamAccessHolderRow{
			Key: person.memberId, IsPerson: true, MemberId: person.memberId, Email: sidecarViewLine(person.email), InTeam: person.inTeam, InForce: person.inForce,
			DeviceCount: self.deviceCounts[person.memberId],
		}
		if row.Email == "" {
			row.Email = sidecarViewLine(self.emails[person.memberId])
		}
		if row.MemberId == "" {
			row.Key, row.DeviceCount = person.email, 0
		}
		row.Me = row.MemberId != "" && row.MemberId == self.memberId
		rows = append(rows, row)
	}
	slices.SortStableFunc(rows, func(a *SidecarTeamAccessHolderRow, b *SidecarTeamAccessHolderRow) int {
		switch {
		case a.Me == b.Me:
			return 0
		case a.Me:
			return -1
		}
		return 1
	})
	return rows
}

// The person or device of a change.
func (self *sidecarTeamAccessBook) subject(memberId string, deviceId string) *SidecarTeamAccessSubject {
	subject := &SidecarTeamAccessSubject{MemberId: memberId, DeviceId: deviceId}
	if device := self.devices[deviceId]; device != nil {
		subject.DeviceName = sidecarViewLine(device.name)
		if subject.MemberId == "" {
			subject.MemberId = device.memberId
		}
	}
	subject.Email = sidecarViewLine(self.emails[subject.MemberId])
	subject.Me = subject.MemberId != "" && subject.MemberId == self.memberId
	return subject
}

// Whether query is in one of texts, whatever its case; an empty query is in all.
func sidecarTeamAccessFinds(query string, texts ...string) bool {
	if query == "" {
		return true
	}
	return slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(strings.ToLower(text), query) })
}

func sidecarTeamAccessQuery(query string) string {
	return strings.ToLower(strings.TrimSpace(query))
}

// How a page reads the policy: once the person may see it, again when the Team or
// its config moved, and never for a role that may not.
type sidecarTeamAccessReading[S any] struct {
	*sidecarTeamReading[S]
	view   *sidecarView[S]
	source sidecarTeamAccessSource
	reader *sidecarReader[S, *sidecarTeamAccess]
	pace   sidecarViewPace
	// where the policy is in the state, nil until it was read
	bookOf func(state *S) **sidecarTeamAccessBook
	// works the page's rows out of the state, in the same change
	show func(state *S)
	// runs once a new policy is in the state; nil for nothing
	taken func()
}

// readOf is the page's own read, and teamReadOf and factsOf the Team's behind it.
func newSidecarTeamAccessReading[S any](
	view *sidecarView[S],
	source sidecarTeamAccessSource,
	readOf func(state *S) *sidecarRead,
	teamReadOf func(state *S) *sidecarRead,
	factsOf func(state *S) **sidecarTeamFacts,
	bookOf func(state *S) **sidecarTeamAccessBook,
	show func(state *S),
	taken func(),
) *sidecarTeamAccessReading[S] {
	self := &sidecarTeamAccessReading[S]{view: view, source: source, bookOf: bookOf, show: show, taken: taken}
	self.reader = &sidecarReader[S, *sidecarTeamAccess]{
		view:   view,
		readOf: readOf,
		read: func(ctx context.Context) (*sidecarTeamAccess, error) {
			access, err := source.access(ctx)
			if err != nil {
				return nil, sidecarTeamReadError(err, false)
			}
			return access, nil
		},
		set: func(state *S, access *sidecarTeamAccess) bool {
			*bookOf(state) = newSidecarTeamAccessBook(access, *factsOf(state))
			show(state)
			return false
		},
		done: func(err error) {
			switch {
			case err == nil && taken != nil:
				taken()
			case err != nil && readOf(view.current()).hidden != "":
				// a policy that can't be told now shows nothing of the one before
				self.clear()
			}
		},
	}
	self.sidecarTeamReading = &sidecarTeamReading[S]{
		view:    view,
		source:  source,
		readOf:  teamReadOf,
		factsOf: factsOf,
		moved: func(facts *sidecarTeamFacts) {
			if !self.sees(facts) {
				// the role went, or never was: what is shown goes at once
				self.reader.drop()
				self.clear()
				view.change(func(state *S) {
					read := readOf(state)
					*read = sidecarRead{}
					// a Team that was refused says why by its own read
					if facts.refused == nil {
						read.fail(facts.notSeen(sidecarTeamActReadRules), time.Time{})
					}
				})
				return
			}
			if readOf(view.current()).hidden == SidecarReadNotAllowed {
				view.change(func(state *S) {
					*readOf(state) = sidecarRead{}
				})
			}
			// a Team that moved may have moved its config
			sidecarViewPaced(view, &self.pace, func() { self.reader.ask(false) })
		},
	}
	return self
}

// Takes the policy off the page.
func (self *sidecarTeamAccessReading[S]) clear() {
	if *self.bookOf(self.view.current()) == nil {
		return
	}
	sidecarViewSet(self.view, func(state *S) {
		*self.bookOf(state) = nil
		self.show(state)
	})
}

// Whether the person may see the policy: every role but Member, as DESIGN's log is
// read. Not known is no: this device holds the policy, and nobody refuses later.
func (self *sidecarTeamAccessReading[S]) sees(facts *sidecarTeamFacts) bool {
	return facts != nil && facts.refused == nil && facts.standing.sees(sidecarTeamActReadRules)
}

// Reads the policy again, as the person asked.
func (self *sidecarTeamAccessReading[S]) refresh(facts *sidecarTeamFacts) {
	if self.sees(facts) {
		self.reader.ask(true)
	}
	self.source.refresh()
}

// The page's read as it is drawn, within the Team's own read, which it waits for.
func sidecarTeamAccessReadState(read *sidecarRead, teamRead *sidecarRead, facts *sidecarTeamFacts) *SidecarReadState {
	shown := *read
	switch {
	case *read == sidecarRead{} && (teamRead.hidden != "" || teamRead.failed):
		shown = *teamRead
	case read.answered && facts != nil && facts.standing.offline:
		// the last verified policy, with when it was signed
		shown.offline = true
	}
	return sidecarTeamReadState(&shown)
}

// The rows of a list that is worked out whole, as far as the app came.
const sidecarTeamAccessPageRowCount = 50
