//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_repository_folders_view_controller.go -- who may change files where in
// one repository (owner decisions 1593 and 1595; DESIGN-DETAILS 16): the rules,
// what they come to for each person and for each folder, the sheet that makes or
// changes one, and what somebody did against them.
//
//   - A rule holds a person, a role, a device or a kind of server to folders.
//     Whoever no rule names changes files everywhere while OthersWrite is on, as
//     it is until somebody turns it off, and nowhere while it is off.
//   - No rule keeps anybody from reading. Everybody who can read the repository
//     can read all of it: the page and the sheet say so (SidecarFoldersNote*),
//     and offer a repository of its own for what must not be read.
//   - No server checks the rules, since none may know a folder's name. Each
//     device does: it doesn't send what its own rules refuse, and it doesn't
//     follow what another sent against them. Breaches are those.
//   - A role's rule names its people. When they change, the device of an Admin
//     brings the rule up to date by itself, or the page asks for it
//     (RoleChangeId).

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

// What the rules are here (SidecarRepositoryFoldersSnapshot.StateId).
const (
	// nobody is held to a folder
	SidecarFoldersFree = "free"
	SidecarFoldersHeld = "held"
	// the newest rules haven't opened on this device; it changes nothing here until then
	SidecarFoldersWaiting = "waiting"
	// they were made with a newer version of the app
	SidecarFoldersUpdate = "update"
)

// Whom a rule is about (SidecarFoldersWho.KindId).
const (
	SidecarFoldersWhoPerson = "person"
	// a role or a group of the Team: Name, or for a built-in one RoleId
	SidecarFoldersWhoRole = "role"
	// one device alone
	SidecarFoldersWhoDevice = "device"
	// every server with a tag, which Name is
	SidecarFoldersWhoTag = "tag"
	// everybody and everything, every person, every server, and every temporary device
	SidecarFoldersWhoEveryone  = "everyone"
	SidecarFoldersWhoPeople    = "people"
	SidecarFoldersWhoServers   = "servers"
	SidecarFoldersWhoTemporary = "temporary"
)

// Where somebody may change files (SidecarFoldersPerson.WritesId).
const (
	SidecarFoldersWritesAll  = "all"
	SidecarFoldersWritesSome = "some"
	SidecarFoldersWritesNone = "none"
)

// Why it is so (SidecarFoldersPerson.WhyId).
const (
	// a rule names them, or a role they have
	SidecarFoldersWhyRule = "rule"
	SidecarFoldersWhyRole = "role"
	// no rule names them
	SidecarFoldersWhyOthers = "others"
	// they may read here and nothing else, whatever a rule says
	SidecarFoldersWhyReads = "reads"
)

// The sentences to show with the rules and in the sheet, in this order
// (SidecarRepositoryFoldersSnapshot.NoteIds, SidecarFoldersSheet.NoteIds).
const (
	// whoever can read here can read all of it: always
	SidecarFoldersNoteReadsAll = "reads_all"
	// the person that the rule is about can change the rules themselves
	SidecarFoldersNoteChangesRules = "changes_rules"
	// a role's rule follows its people, some minutes later
	SidecarFoldersNoteRoleFollows = "role_follows"
	// servers and agents that act under a tag aren't held by a person's rule
	SidecarFoldersNoteServers = "servers"
	// their agents and cloud computers are held as they are
	SidecarFoldersNoteAgents = "agents"
	// others can change files everywhere, or nowhere
	SidecarFoldersNoteOthersAll  = "others_all"
	SidecarFoldersNoteOthersNone = "others_none"
)

// What a role's change asks for (SidecarRepositoryFoldersSnapshot.RoleChangeId).
const (
	SidecarFoldersRolesUpToDate = ""
	// an Admin's device brings it up to date by itself
	SidecarFoldersRolesSoon = "soon"
	// this person has to: UpdateRoles
	SidecarFoldersRolesAsk = "ask"
	// an Admin has to
	SidecarFoldersRolesElsewhere = "elsewhere"
)

// How a branch stands to the newest rules (SidecarFoldersBranch.StateId).
const (
	SidecarFoldersBranchHeld = "held"
	// the newest rules hold here with the next change of it
	SidecarFoldersBranchNext = "next"
	// somebody pushed against the rules, and it doesn't move on until it is set back
	SidecarFoldersBranchStopped = "stopped"
)

// What somebody did against the rules (SidecarFoldersBreach.KindId).
const (
	SidecarFoldersBreachChanged = "changed"
	SidecarFoldersBreachAdded   = "added"
	SidecarFoldersBreachRemoved = "removed"
)

// What the person did (SidecarFoldersNotice.ActId), and what a question asks (SidecarFoldersQuestion.ActId).
const (
	SidecarFoldersActSave   = "save"
	SidecarFoldersActRemove = "remove"
	// takes all rules away
	SidecarFoldersActLift      = "lift"
	SidecarFoldersActOthersOn  = "others_on"
	SidecarFoldersActOthersOff = "others_off"
	SidecarFoldersActRoles     = "roles"
	SidecarFoldersActPutBack   = "put_back"
	SidecarFoldersActReset     = "reset"
)

// Why an act did nothing (an ErrorId here).
const (
	// somebody changed the rules meanwhile: the page shows them now
	SidecarFoldersErrorMoved = "moved"
	// whom it is about, or the repository, is gone
	SidecarFoldersErrorGone = "gone"
	// this person can't change the rules
	SidecarFoldersErrorElsewhere = "elsewhere"
	// the newest rules can't be read here, so nothing is built on them
	SidecarFoldersErrorWaiting = "waiting"
	SidecarFoldersErrorUpdate  = "update"
	// too many rules for one repository
	SidecarFoldersErrorTooMany = "too_many"
	// the rules of this repository changed as often as they can
	SidecarFoldersErrorFull = "full"
	// the repository has no rules for folders
	SidecarFoldersErrorOff = "off"
	// the person's fingerprint or key did not confirm it
	SidecarFoldersErrorNotConfirmed = "not_confirmed"
	SidecarFoldersErrorOffline      = "offline"
	// putting back: this device puts none back
	SidecarFoldersErrorNotAllowed = "not_allowed"
	// no answer came: it may have been done, and the page shows what is
	SidecarFoldersErrorUnsure = "unsure"
	SidecarFoldersErrorFailed = "failed"
)

// What is wrong with a folder that the person wrote (SidecarFoldersSheet.PathErrorId).
const (
	SidecarFoldersPathOk = ""
	// a name in it is empty, or holds what no folder's name does
	SidecarFoldersPathName = "name"
	SidecarFoldersPathDeep = "deep"
	// it is in the list, or in a folder that is
	SidecarFoldersPathTwice = "twice"
)

// Whom a rule names.
type SidecarFoldersWho struct {
	Key string `json:"key"`
	// a SidecarFoldersWho* value
	KindId string `json:"kind_id"`
	// "" where the network has none; for a built-in role RoleId says which: owner, admin, auditor
	Name   string `json:"name"`
	RoleId string `json:"role_id"`
	// a role's people and devices, a tag's devices
	PeopleCount int64 `json:"people_count"`
	DeviceCount int64 `json:"device_count"`
	// it is this person
	Own bool `json:"own"`
	// they can change the rules themselves, so a rule binds them as far as they want
	CanChangeRules bool `json:"can_change_rules"`
	// the network has them no longer
	Gone bool `json:"gone"`
}

// One rule: who, and where they may change files.
type SidecarFoldersRule struct {
	// its who's
	Key string             `json:"key"`
	Who *SidecarFoldersWho `json:"who"`
	// everywhere, else in Folders and in what is in them, by path
	Everywhere bool        `json:"everywhere"`
	Folders    *StringList `json:"folders"`
	CanChange  bool        `json:"can_change"`
	IsChanging bool        `json:"is_changing"`
}

// What the rules come to for one person.
type SidecarFoldersPerson struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	Own  bool   `json:"own"`
	// a SidecarFoldersWrites* value, and the folders for some
	WritesId string      `json:"writes_id"`
	Folders  *StringList `json:"folders"`
	// a SidecarFoldersWhy* value
	WhyId string `json:"why_id"`
	// one of their devices has a rule of its own, or acts as a server
	DeviceDiffers bool `json:"device_differs"`
}

// Folders of the repository to pick from.
type SidecarFoldersBrowse struct {
	// where it stands, "" for the repository's top
	Path string `json:"path"`
	// a SidecarRead* value. Unavailable where this device can't list them: the person writes the folder then
	ReadId string `json:"read_id"`
	// by name
	Names *StringList `json:"names"`
	// more than fit; the person writes the folder then
	More bool `json:"more"`
}

// One folder, and who may change files in it.
type SidecarFoldersFolder struct {
	Path string `json:"path"`
	// everybody who can change files here
	Everybody bool `json:"everybody"`
	// in all of it, and in some folders in it alone (each one's Folders)
	Writers *SidecarFoldersPersonList `json:"writers"`
	Partly  *SidecarFoldersPersonList `json:"partly"`
	// rules for who isn't a person: devices, tags and servers
	Rules  *SidecarFoldersRuleList `json:"rules"`
	Browse *SidecarFoldersBrowse   `json:"browse"`
}

// The sheet that makes a rule or changes one.
type SidecarFoldersSheet struct {
	// this opening's own, which the sheet's calls name
	Id    int64 `json:"id"`
	IsNew bool  `json:"is_new"`
	// SidecarTeamStep* edit, sending or failed; once it is sent the sheet is gone
	StateId string `json:"state_id"`
	// whom it can be about, those that match WhoQuery; empty for a rule that stands
	Choices     *SidecarFoldersWhoList `json:"choices"`
	MoreChoices bool                   `json:"more_choices"`
	WhoQuery    string                 `json:"who_query"`
	// nil until one was picked
	Who *SidecarFoldersWho `json:"who"`
	// where they may change files, by path
	Folders     *StringList           `json:"folders"`
	Browse      *SidecarFoldersBrowse `json:"browse"`
	PathErrorId string                `json:"path_error_id"`
	// the sentences under it, SidecarFoldersNote* values
	NoteIds *StringList `json:"note_ids"`
	CanSave bool        `json:"can_save"`
	ErrorId string      `json:"error_id"`
}

// The question before something that takes a yes.
type SidecarFoldersQuestion struct {
	// names the question for its confirmation
	Id int64 `json:"id"`
	// a SidecarFoldersAct* value: remove, lift, others_on, others_off or reset
	ActId string `json:"act_id"`
	// whose rule, for remove
	Who *SidecarFoldersWho `json:"who"`
	// the branch, for reset
	BranchName string `json:"branch_name"`
}

// One branch, or the files of a repository without git, and the newest rules.
type SidecarFoldersBranch struct {
	Key string `json:"key"`
	// "" for the repository's files, which have no branch
	Name string `json:"name"`
	// a SidecarFoldersBranch* value
	StateId string `json:"state_id"`
	// stopped: whose push, by their address and their device's name
	PersonName string `json:"person_name"`
	DeviceName string `json:"device_name"`
	// stopped: the first file or folder of the push that the rules refuse
	Path string `json:"path"`
	// setting it back is offered now; while another act runs it isn't
	CanReset bool `json:"can_reset"`
	// stopped, and this person can't set it back: an administrator of the repository does it
	ResetElsewhere bool `json:"reset_elsewhere"`
	IsResetting    bool `json:"is_resetting"`
}

// One change that somebody made against the rules, which no device follows.
type SidecarFoldersBreach struct {
	Key  string `json:"key"`
	Path string `json:"path"`
	// a SidecarFoldersBreach* value
	KindId     string `json:"kind_id"`
	PersonName string `json:"person_name"`
	DeviceName string `json:"device_name"`
	AtMillis   int64  `json:"at_millis"`
}

// One change of the rules, newest first.
type SidecarFoldersChange struct {
	Key string `json:"key"`
	// 0 where this device doesn't know
	AtMillis   int64  `json:"at_millis"`
	PersonName string `json:"person_name"`
	DeviceName string `json:"device_name"`
	// these are the rules now
	Now bool `json:"now"`
	// they can't be read, so they change nothing: the ones before hold
	Unreadable bool `json:"unreadable"`
}

// What came of the person's last act, until it is dismissed or the next one.
type SidecarFoldersNotice struct {
	// a SidecarFoldersAct* value
	ActId string `json:"act_id"`
	// "" where it was done, else a SidecarFoldersError* value
	ErrorId string `json:"error_id"`
	// save and remove: whose rule
	Who *SidecarFoldersWho `json:"who"`
	// put_back: how many files were put back, and how many weren't
	Count     int64 `json:"count"`
	LeftCount int64 `json:"left_count"`
}

type SidecarFoldersWhoList struct {
	exportedList[*SidecarFoldersWho]
}

func NewSidecarFoldersWhoList() *SidecarFoldersWhoList {
	return &SidecarFoldersWhoList{exportedList: *newExportedList[*SidecarFoldersWho]()}
}

type SidecarFoldersRuleList struct {
	exportedList[*SidecarFoldersRule]
}

func NewSidecarFoldersRuleList() *SidecarFoldersRuleList {
	return &SidecarFoldersRuleList{exportedList: *newExportedList[*SidecarFoldersRule]()}
}

type SidecarFoldersPersonList struct {
	exportedList[*SidecarFoldersPerson]
}

func NewSidecarFoldersPersonList() *SidecarFoldersPersonList {
	return &SidecarFoldersPersonList{exportedList: *newExportedList[*SidecarFoldersPerson]()}
}

type SidecarFoldersBranchList struct {
	exportedList[*SidecarFoldersBranch]
}

func NewSidecarFoldersBranchList() *SidecarFoldersBranchList {
	return &SidecarFoldersBranchList{exportedList: *newExportedList[*SidecarFoldersBranch]()}
}

type SidecarFoldersBreachList struct {
	exportedList[*SidecarFoldersBreach]
}

func NewSidecarFoldersBreachList() *SidecarFoldersBreachList {
	return &SidecarFoldersBreachList{exportedList: *newExportedList[*SidecarFoldersBreach]()}
}

type SidecarFoldersChangeList struct {
	exportedList[*SidecarFoldersChange]
}

func NewSidecarFoldersChangeList() *SidecarFoldersChangeList {
	return &SidecarFoldersChangeList{exportedList: *newExportedList[*SidecarFoldersChange]()}
}

// The page of one repository as it is now.
type SidecarRepositoryFoldersSnapshot struct {
	Version int64 `json:"version"`
	// the repository's id and the name that the page has for it
	Key  string            `json:"key"`
	Name string            `json:"name"`
	Read *SidecarReadState `json:"read"`
	// a SidecarFolders* state
	StateId string `json:"state_id"`
	// this person can change the rules here
	CanChange bool `json:"can_change"`
	// "Add a rule" is offered now: with no sheet and no question open, and no act running
	CanStart bool `json:"can_start"`
	// the sentences under the title, SidecarFoldersNote* values
	NoteIds *StringList `json:"note_ids"`
	// "New repository" is offered beside them, for what not everybody may read
	OffersRepository bool `json:"offers_repository"`
	// what the person themself may do; nil while it isn't known
	Own   *SidecarFoldersPerson   `json:"own"`
	Rules *SidecarFoldersRuleList `json:"rules"`
	// whoever no rule names can change files everywhere, and whether that can be changed here
	OthersWrite    bool `json:"others_write"`
	CanSetOthers   bool `json:"can_set_others"`
	IsSavingOthers bool `json:"is_saving_others"`
	// "Take all rules away" is offered
	CanLift bool `json:"can_lift"`
	// a SidecarFoldersRoles* value, and whether UpdateRoles runs
	RoleChangeId   string `json:"role_change_id"`
	IsUpdatingRole bool   `json:"is_updating_role"`
	// everybody who can read here, by name, those that match PersonQuery
	People      *SidecarFoldersPersonList `json:"people"`
	PersonCount int64                     `json:"person_count"`
	MorePeople  bool                      `json:"more_people"`
	PersonQuery string                    `json:"person_query"`
	// nil while no folder is open
	Folder   *SidecarFoldersFolder     `json:"folder"`
	Branches *SidecarFoldersBranchList `json:"branches"`
	// newest first, and how many there are in all
	Breaches      *SidecarFoldersBreachList `json:"breaches"`
	BreachCount   int64                     `json:"breach_count"`
	CanPutBack    bool                      `json:"can_put_back"`
	IsPuttingBack bool                      `json:"is_putting_back"`
	Changes       *SidecarFoldersChangeList `json:"changes"`
	// nil for none
	Sheet    *SidecarFoldersSheet    `json:"sheet"`
	Question *SidecarFoldersQuestion `json:"question"`
	Notice   *SidecarFoldersNotice   `json:"notice"`
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarRepositoryFoldersListener interface {
	RepositoryFoldersChanged()
}

type sidecarRepositoryFoldersSettings struct {
	View *sidecarViewSettings
	// How many people and choices are shown at first, and how many more each time.
	PageCount int
	// The most breaches, changes and folders of one browse that a snapshot holds.
	RowCount    int
	FolderCount int
	// A path's most names.
	PathDepth int
}

func defaultSidecarRepositoryFoldersSettings() *sidecarRepositoryFoldersSettings {
	return &sidecarRepositoryFoldersSettings{View: defaultSidecarViewSettings(), PageCount: sidecarSizeMediumCount, RowCount: 20, FolderCount: 200, PathDepth: 32}
}

// The page as its source has it. Immutable.
type sidecarFoldersReading struct {
	// a SidecarFolders* state
	stateId     string
	canChange   bool
	at          int64
	othersWrite bool
	// the sets are nearly used up, so nobody changes them any more
	full              bool
	rules             []*SidecarFoldersRule
	people            []*SidecarFoldersPerson
	choices           []*SidecarFoldersWho
	branches          []*SidecarFoldersBranch
	breaches          []*SidecarFoldersBreach
	breachCount       int
	canPutBack        bool
	changes           []*SidecarFoldersChange
	roleChangeId      string
	canMakeRepository bool
}

// Folders in one folder.
type sidecarFoldersListing struct {
	names []string
	more  bool
}

// One change of the rules. at is the position of the rules that the person saw.
type sidecarFoldersSaving struct {
	repoId string
	at     int64
	// a SidecarFoldersAct* value
	actId   string
	whoKey  string
	folders []string
}

// Where the rules are. Safe for concurrent use. An act's error is told with sidecarFoldersError.
type sidecarRepositoryFoldersSource interface {
	// calls changed, on any goroutine, for what may have changed the page
	follow(changed func()) Sub
	read(ctx context.Context, repoId string) (*sidecarFoldersReading, error)
	// the folders in path; errSidecarViewUnavailable where this device can't list them
	folders(ctx context.Context, repoId string, path string) (*sidecarFoldersListing, error)
	// the person's own acts, each confirmed on the screen
	save(ctx context.Context, saving sidecarFoldersSaving) error
	// how many files were put back, and how many weren't
	putBack(ctx context.Context, repoId string) (count int, left int, err error)
	reset(ctx context.Context, repoId string, branchKey string) error
}

// An act that did nothing, or of which no answer came: id is a SidecarFoldersError* value.
type sidecarFoldersError struct {
	id string
	// what it was made of, nil for none
	cause error
}

func (self *sidecarFoldersError) Error() string {
	return "the folders' act: " + self.id
}

func (self *sidecarFoldersError) Unwrap() error {
	return self.cause
}

// "" for none.
func sidecarFoldersErrorIdOf(err error) string {
	var refused *sidecarFoldersError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &refused):
		return refused.id
	}
	return SidecarFoldersErrorFailed
}

// Folders that are looked through, in the sheet or on a folder's own page. Immutable.
type sidecarFoldersBrowse struct {
	path string
	// a SidecarRead* value
	readId  string
	listing *sidecarFoldersListing
}

// The sheet in the state. Immutable.
type sidecarFoldersSheet struct {
	id int64
	// the position of the rules that it was opened over, so that a change of somebody else's since is told and not written
	// over; -1 once it was told, for those that the page shows then
	at       int64
	isNew    bool
	who      *SidecarFoldersWho
	whoQuery string
	shown    int
	folders  []string
	browse   *sidecarFoldersBrowse
	pathErr  string
	sending  bool
	errorId  string
}

type sidecarRepositoryFoldersState struct {
	read    sidecarRead
	key     string
	name    string
	reading *sidecarFoldersReading

	personQuery string
	shown       int

	folderOpen bool
	folder     *sidecarFoldersBrowse
	sheet      *sidecarFoldersSheet
	question   *SidecarFoldersQuestion
	// what the question's yes does, for reset the branch's key, and the position of the rules that it was asked over
	questionKey string
	questionAt  int64
	// the act that runs, "" for none, and whose rule or which branch it is about
	runs    string
	runsKey string
	notice  *SidecarFoldersNotice
}

// The controller. Safe for concurrent use.
type SidecarRepositoryFoldersViewController struct {
	*sidecarView[sidecarRepositoryFoldersState]
	source   sidecarRepositoryFoldersSource
	settings *sidecarRepositoryFoldersSettings

	// the rest is the view's goroutine's
	news   sidecarViewPace
	reader sidecarReader[sidecarRepositoryFoldersState, *sidecarFoldersReading]
	sends  sidecarViewSends
	// what the folder that is open, and the sheet, list now
	folderAsks sidecarViewAsks
	sheetAsks  sidecarViewAsks
	// the ids given to sheets and questions so far
	idCount int64
}

func newSidecarRepositoryFoldersViewController(
	ownerCtx context.Context,
	source sidecarRepositoryFoldersSource,
	member sidecarViewMember,
	settings *sidecarRepositoryFoldersSettings,
) *SidecarRepositoryFoldersViewController {
	self := &SidecarRepositoryFoldersViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarRepositoryFoldersState{shown: settings.PageCount}, sidecarViewHooks[sidecarRepositoryFoldersState]{
		member: member,
		left: func(state *sidecarRepositoryFoldersState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: func() {
			sidecarViewFollow(self.sidecarView, &self.news, source.follow, func() { self.reader.ask(false) })
			self.reader.ask(false)
			// what a stop left half listed
			if state := self.current(); state.folderOpen && state.folder != nil && state.folder.readId == SidecarReadLoading {
				self.browseFolder(state.folder.path)
			}
			if state := self.current(); state.sheet != nil && state.sheet.browse != nil && state.sheet.browse.readId == SidecarReadLoading {
				self.browseSheet(state.sheet.id, state.sheet.browse.path)
			}
		},
		stop: func() {
			self.reader.drop()
			self.folderAsks.drop()
			self.sheetAsks.drop()
		},
		forget: func(state *sidecarRepositoryFoldersState) {
			// a question isn't answered by whoever opens the page next
			state.question, state.questionKey = nil, ""
			if state.read.hidden != "" {
				state.reading, state.sheet, state.folderOpen, state.folder, state.notice = nil, nil, false, nil, nil
			}
		},
	})
	self.reader = sidecarReader[sidecarRepositoryFoldersState, *sidecarFoldersReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarRepositoryFoldersState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarFoldersReading, error) {
			key := self.current().key
			if key == "" {
				return nil, errSidecarViewUnavailable
			}
			return source.read(ctx, key)
		},
		set: self.set,
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarRepositoryFoldersViewController) AddListener(listener SidecarRepositoryFoldersListener) Sub {
	return self.listen(listener.RepositoryFoldersChanged)
}

// Sets an answer in state. For the state's change.
func (self *SidecarRepositoryFoldersViewController) set(state *sidecarRepositoryFoldersState, reading *sidecarFoldersReading) (empty bool) {
	state.reading = reading
	if question := state.question; question != nil && (!reading.canChange ||
		question.ActId == SidecarFoldersActRemove && reading.ruleOf(state.questionKey) == nil ||
		question.ActId == SidecarFoldersActReset && !reading.canReset(state.questionKey)) {
		state.question, state.questionKey = nil, ""
	}
	if sheet := state.sheet; sheet != nil && !sheet.sending && !sheet.isNew && reading.ruleOf(sheet.who.Key) == nil {
		gone := *sheet
		gone.errorId = SidecarFoldersErrorGone
		state.sheet = &gone
	}
	return false
}

// nil for none.
func (self *sidecarFoldersReading) ruleOf(key string) *SidecarFoldersRule {
	if self == nil {
		return nil
	}
	i := slices.IndexFunc(self.rules, func(rule *SidecarFoldersRule) bool { return rule.Key == key })
	if i < 0 {
		return nil
	}
	return self.rules[i]
}

func (self *sidecarFoldersReading) canReset(key string) bool {
	return self != nil && slices.ContainsFunc(self.branches, func(branch *SidecarFoldersBranch) bool { return branch.Key == key && branch.CanReset })
}

// Whether the rules can be changed here now.
func (self *sidecarRepositoryFoldersState) canChange() bool {
	return self.reading != nil && self.reading.canChange && !self.reading.full && self.runs == "" &&
		(self.reading.stateId == SidecarFoldersFree || self.reading.stateId == SidecarFoldersHeld)
}

// Reads the page again: the person's Retry or pull.
func (self *SidecarRepositoryFoldersViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// Opens one repository's page, by its id and the name that the app has for it; "" to leave it.
func (self *SidecarRepositoryFoldersViewController) OpenPage(key string, name string) {
	self.do(func() {
		state := self.current()
		if state.key == key && state.name == name {
			return
		}
		self.change(func(next *sidecarRepositoryFoldersState) {
			if next.key != key {
				*next = sidecarRepositoryFoldersState{shown: self.settings.PageCount}
			}
			next.key, next.name = key, name
		})
		if state.key != key {
			self.reader.drop()
			if key != "" {
				self.reader.ask(false)
			}
		}
	})
}

// Shows the people alone who have every word of query in their name, "" for all.
func (self *SidecarRepositoryFoldersViewController) SetPersonQuery(query string) {
	self.do(func() {
		self.change(func(state *sidecarRepositoryFoldersState) {
			if state.personQuery != query {
				state.personQuery, state.shown = query, self.settings.PageCount
			}
		})
	})
}

func (self *SidecarRepositoryFoldersViewController) LoadMorePeople() {
	self.do(func() {
		self.change(func(state *sidecarRepositoryFoldersState) {
			if state.reading != nil && state.shown < len(state.reading.people) {
				state.shown += self.settings.PageCount
			}
		})
	})
}

// Opens a folder: who may change files in it, and the folders in it. "" is the repository's top.
func (self *SidecarRepositoryFoldersViewController) OpenFolder(path string) {
	self.do(func() {
		names, errorId := sidecarFoldersPathOf(path, self.settings.PathDepth)
		if errorId != SidecarFoldersPathOk || self.current().reading == nil {
			return
		}
		self.change(func(state *sidecarRepositoryFoldersState) { state.folderOpen = true })
		self.browseFolder(strings.Join(names, "/"))
	})
}

func (self *SidecarRepositoryFoldersViewController) browseFolder(path string) {
	self.browse(&self.folderAsks, path, func(state *sidecarRepositoryFoldersState, browse *sidecarFoldersBrowse) bool {
		if !state.folderOpen || browse.readId != SidecarReadLoading && (state.folder == nil || state.folder.path != browse.path) {
			return false
		}
		state.folder = browse
		return true
	})
}

func (self *SidecarRepositoryFoldersViewController) CloseFolder() {
	self.do(func() {
		self.change(func(state *sidecarRepositoryFoldersState) { state.folderOpen, state.folder = false, nil })
	})
}

// Lists path's folders into place, which answers whether it still wants them: first as loading, then with what came.
func (self *SidecarRepositoryFoldersViewController) browse(asks *sidecarViewAsks, path string, place func(state *sidecarRepositoryFoldersState, browse *sidecarFoldersBrowse) bool) {
	key, wanted := self.current().key, false
	self.change(func(state *sidecarRepositoryFoldersState) {
		wanted = place(state, &sidecarFoldersBrowse{path: path, readId: SidecarReadLoading})
	})
	if !wanted {
		return
	}
	sidecarViewAsk(self.sidecarView, asks, func(ctx context.Context) (*sidecarFoldersListing, error) {
		return self.source.folders(ctx, key, path)
	}, func(listing *sidecarFoldersListing, err error) {
		browse := &sidecarFoldersBrowse{path: path, readId: SidecarReadContent, listing: listing}
		switch {
		case err != nil || listing == nil:
			browse.readId, browse.listing = SidecarReadUnavailable, nil
		case len(listing.names) == 0:
			browse.readId = SidecarReadEmpty
		}
		self.change(func(state *sidecarRepositoryFoldersState) {
			if state.key == key {
				place(state, browse)
			}
		})
	})
}

// Opens the sheet for a new rule.
func (self *SidecarRepositoryFoldersViewController) StartRule() {
	self.do(func() { self.openSheet(&sidecarFoldersSheet{isNew: true, shown: self.settings.PageCount}) })
}

// Opens the sheet for a new rule about one folder, which it has already: "Say who may change files here" on a folder.
func (self *SidecarRepositoryFoldersViewController) StartRuleFor(path string) {
	self.do(func() {
		names, errorId := sidecarFoldersPathOf(path, self.settings.PathDepth)
		if errorId == SidecarFoldersPathOk && len(names) != 0 {
			self.openSheet(&sidecarFoldersSheet{isNew: true, shown: self.settings.PageCount, folders: []string{strings.Join(names, "/")}})
		}
	})
}

// Opens the sheet with the rule of key to change it.
func (self *SidecarRepositoryFoldersViewController) EditRule(key string) {
	self.do(func() {
		rule := self.current().reading.ruleOf(key)
		if rule == nil {
			return
		}
		sheet := &sidecarFoldersSheet{who: rule.Who}
		for i := range rule.Folders.Len() {
			sheet.folders = append(sheet.folders, rule.Folders.Get(i))
		}
		self.openSheet(sheet)
	})
}

func (self *SidecarRepositoryFoldersViewController) openSheet(sheet *sidecarFoldersSheet) {
	state := self.current()
	if !state.canChange() || state.sheet != nil && state.sheet.sending {
		return
	}
	self.idCount += 1
	sheet.id, sheet.at = self.idCount, state.reading.at
	self.change(func(state *sidecarRepositoryFoldersState) { state.sheet, state.notice = sheet, nil })
	self.browseSheet(sheet.id, "")
}

func (self *SidecarRepositoryFoldersViewController) browseSheet(sheetId int64, path string) {
	self.browse(&self.sheetAsks, path, func(state *sidecarRepositoryFoldersState, browse *sidecarFoldersBrowse) bool {
		if state.sheet == nil || state.sheet.id != sheetId || state.sheet.sending ||
			browse.readId != SidecarReadLoading && state.sheet.browse.path != browse.path {
			return false
		}
		sheet := *state.sheet
		sheet.browse = browse
		state.sheet = &sheet
		return true
	})
}

// Changes the sheet of sheetId while it can be. change has the state's lock, so it reads the state that it is given.
func (self *SidecarRepositoryFoldersViewController) edit(sheetId int64, change func(state *sidecarRepositoryFoldersState, sheet *sidecarFoldersSheet)) {
	self.do(func() {
		self.change(func(state *sidecarRepositoryFoldersState) {
			if state.sheet == nil || state.sheet.id != sheetId || state.sheet.sending {
				return
			}
			sheet := *state.sheet
			sheet.folders = slices.Clone(sheet.folders)
			sheet.errorId = ""
			change(state, &sheet)
			state.sheet = &sheet
		})
	})
}

// Shows the choices alone that have every word of query, "" for all.
func (self *SidecarRepositoryFoldersViewController) SetWhoQuery(sheetId int64, query string) {
	self.edit(sheetId, func(_ *sidecarRepositoryFoldersState, sheet *sidecarFoldersSheet) {
		sheet.whoQuery, sheet.shown = query, self.settings.PageCount
	})
}

func (self *SidecarRepositoryFoldersViewController) LoadMoreChoices(sheetId int64) {
	self.edit(sheetId, func(_ *sidecarRepositoryFoldersState, sheet *sidecarFoldersSheet) {
		sheet.shown += self.settings.PageCount
	})
}

// Makes the rule about the choice of key; "" to pick again. One who has a rule already gets it to change.
func (self *SidecarRepositoryFoldersViewController) SetWho(sheetId int64, key string) {
	self.edit(sheetId, func(state *sidecarRepositoryFoldersState, sheet *sidecarFoldersSheet) {
		if !sheet.isNew || state.reading == nil {
			return
		}
		sheet.who = nil
		if i := slices.IndexFunc(state.reading.choices, func(who *SidecarFoldersWho) bool { return who.Key == key }); 0 <= i {
			sheet.who = state.reading.choices[i]
		}
		if rule := state.reading.ruleOf(key); rule != nil {
			for i := range rule.Folders.Len() {
				sheet.add(rule.Folders.Get(i))
			}
		}
	})
}

// Looks into a folder of the sheet's browse; "" is the repository's top.
func (self *SidecarRepositoryFoldersViewController) BrowseTo(sheetId int64, path string) {
	self.do(func() {
		if names, errorId := sidecarFoldersPathOf(path, self.settings.PathDepth); errorId == SidecarFoldersPathOk {
			self.browseSheet(sheetId, strings.Join(names, "/"))
		}
	})
}

// Adds a folder, picked or written: design/logos, with or without slashes around it. One that isn't there is fine: the
// rule holds once it is.
func (self *SidecarRepositoryFoldersViewController) AddFolder(sheetId int64, path string) {
	self.edit(sheetId, func(_ *sidecarRepositoryFoldersState, sheet *sidecarFoldersSheet) {
		names, errorId := sidecarFoldersPathOf(path, self.settings.PathDepth)
		if errorId == SidecarFoldersPathOk && len(names) == 0 {
			errorId = SidecarFoldersPathName
		}
		sheet.pathErr = errorId
		if errorId == SidecarFoldersPathOk && !sheet.add(strings.Join(names, "/")) {
			sheet.pathErr = SidecarFoldersPathTwice
		}
	})
}

func (self *SidecarRepositoryFoldersViewController) RemoveFolder(sheetId int64, path string) {
	self.edit(sheetId, func(_ *sidecarRepositoryFoldersState, sheet *sidecarFoldersSheet) {
		sheet.pathErr = SidecarFoldersPathOk
		sheet.folders = slices.DeleteFunc(sheet.folders, func(folder string) bool { return folder == path })
	})
}

// Adds a folder in its place, in place of those in it. False where the list has it already.
func (self *sidecarFoldersSheet) add(path string) bool {
	if slices.ContainsFunc(self.folders, func(folder string) bool { return sidecarFoldersIn(path, folder) }) {
		return false
	}
	self.folders = append(slices.DeleteFunc(self.folders, func(folder string) bool { return sidecarFoldersIn(folder, path) }), path)
	slices.Sort(self.folders)
	return true
}

// Whether path is folder or in it; "" is the repository's top.
func sidecarFoldersIn(path string, folder string) bool {
	return folder == "" || path == folder || strings.HasPrefix(path, folder+"/")
}

// A folder's names as a person wrote it, none for the repository's top, and a SidecarFoldersPath* value.
func sidecarFoldersPathOf(path string, depth int) ([]string, string) {
	path = strings.Trim(strings.TrimSpace(path), "/")
	if path == "" {
		return nil, SidecarFoldersPathOk
	}
	names := strings.Split(path, "/")
	if depth < len(names) {
		return nil, SidecarFoldersPathDeep
	}
	for _, name := range names {
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "\x00\n\r") || !utf8.ValidString(name) || 255 < len(name) {
			return nil, SidecarFoldersPathName
		}
	}
	return names, SidecarFoldersPathOk
}

// Leaves the sheet with nothing saved. One that is being sent stays until it was.
func (self *SidecarRepositoryFoldersViewController) CloseSheet() {
	self.do(func() {
		self.change(func(state *sidecarRepositoryFoldersState) {
			if state.sheet != nil && !state.sheet.sending {
				state.sheet = nil
			}
		})
	})
}

func (self *sidecarRepositoryFoldersState) canSave() bool {
	sheet := self.sheet
	if sheet == nil || sheet.sending || sheet.who == nil || len(sheet.folders) == 0 || !self.canChange() {
		return false
	}
	rule := self.reading.ruleOf(sheet.who.Key)
	return rule == nil && sheet.isNew || rule != nil && (rule.Everywhere || !slices.Equal(sidecarFoldersTexts(rule.Folders), sheet.folders))
}

func sidecarFoldersTexts(list *StringList) []string {
	texts := []string{}
	for i := range list.Len() {
		texts = append(texts, list.Get(i))
	}
	return texts
}

// Saves the sheet of sheetId, once.
func (self *SidecarRepositoryFoldersViewController) SaveRule(sheetId int64) {
	self.do(func() {
		state := self.current()
		if state.sheet == nil || state.sheet.id != sheetId || !state.canSave() {
			return
		}
		sheet := state.sheet
		saving := sidecarFoldersSaving{repoId: state.key, at: sheet.at, actId: SidecarFoldersActSave, whoKey: sheet.who.Key, folders: sheet.folders}
		if sheet.at < 0 {
			saving.at = state.reading.at
		}
		self.change(func(state *sidecarRepositoryFoldersState) {
			sending := *state.sheet
			sending.sending, sending.errorId = true, ""
			state.sheet, state.runs, state.runsKey = &sending, SidecarFoldersActSave, sheet.who.Key
		})
		self.send(func(ctx context.Context) (*SidecarFoldersNotice, error) {
			return &SidecarFoldersNotice{}, self.source.save(ctx, saving)
		},
			func(notice *SidecarFoldersNotice, errorId string) {
				self.change(func(state *sidecarRepositoryFoldersState) {
					if errorId == "" || errorId == SidecarFoldersErrorUnsure {
						// it may stand, so it isn't offered to be sent again
						state.sheet, state.notice = nil, &SidecarFoldersNotice{ActId: SidecarFoldersActSave, ErrorId: errorId, Who: sheet.who}
					} else if state.sheet != nil && state.sheet.id == sheetId {
						failed := *state.sheet
						failed.sending, failed.errorId = false, errorId
						if errorId == SidecarFoldersErrorMoved {
							failed.at = -1
						}
						state.sheet = &failed
					}
				})
			})
	})
}

// Asks before the rule of key goes.
func (self *SidecarRepositoryFoldersViewController) AskRemove(key string) {
	self.do(func() {
		if rule := self.current().reading.ruleOf(key); rule != nil {
			self.ask(&SidecarFoldersQuestion{ActId: SidecarFoldersActRemove, Who: rule.Who}, key)
		}
	})
}

// Asks before all rules go.
func (self *SidecarRepositoryFoldersViewController) AskLift() {
	self.do(func() {
		if reading := self.current().reading; reading != nil && reading.stateId == SidecarFoldersHeld {
			self.ask(&SidecarFoldersQuestion{ActId: SidecarFoldersActLift}, "")
		}
	})
}

// Asks before it changes what whoever no rule names may do.
func (self *SidecarRepositoryFoldersViewController) AskOthersWrite(on bool) {
	self.do(func() {
		if reading := self.current().reading; reading != nil && reading.stateId == SidecarFoldersHeld && reading.othersWrite != on {
			actId := SidecarFoldersActOthersOff
			if on {
				actId = SidecarFoldersActOthersOn
			}
			self.ask(&SidecarFoldersQuestion{ActId: actId}, "")
		}
	})
}

// Asks before a stopped branch is set back to what it was before the push that the rules refuse.
func (self *SidecarRepositoryFoldersViewController) AskReset(branchKey string) {
	self.do(func() {
		reading := self.current().reading
		if !reading.canReset(branchKey) {
			return
		}
		i := slices.IndexFunc(reading.branches, func(branch *SidecarFoldersBranch) bool { return branch.Key == branchKey })
		self.ask(&SidecarFoldersQuestion{ActId: SidecarFoldersActReset, BranchName: reading.branches[i].Name}, branchKey)
	})
}

func (self *SidecarRepositoryFoldersViewController) ask(question *SidecarFoldersQuestion, key string) {
	state := self.current()
	if question.ActId != SidecarFoldersActReset && !state.canChange() || state.runs != "" {
		return
	}
	self.idCount += 1
	question.Id = self.idCount
	self.change(func(state *sidecarRepositoryFoldersState) {
		state.question, state.questionKey, state.questionAt, state.notice = question, key, state.reading.at, nil
	})
}

// Leaves the question with nothing done.
func (self *SidecarRepositoryFoldersViewController) CancelQuestion() {
	self.do(func() {
		self.change(func(state *sidecarRepositoryFoldersState) { state.question, state.questionKey = nil, "" })
	})
}

// Does what the question of questionId asks.
func (self *SidecarRepositoryFoldersViewController) ConfirmQuestion(questionId int64) {
	self.do(func() {
		state := self.current()
		question, key := state.question, state.questionKey
		if question == nil || question.Id != questionId || state.runs != "" {
			return
		}
		saving := sidecarFoldersSaving{repoId: state.key, at: state.questionAt, actId: question.ActId, whoKey: key}
		self.change(func(state *sidecarRepositoryFoldersState) { state.question, state.questionKey = nil, "" })
		self.run(question.ActId, key, question.Who, func(ctx context.Context) (*SidecarFoldersNotice, error) {
			if saving.actId == SidecarFoldersActReset {
				return &SidecarFoldersNotice{}, self.source.reset(ctx, saving.repoId, key)
			}
			return &SidecarFoldersNotice{}, self.source.save(ctx, saving)
		})
	})
}

// Brings the rules of roles up to date with their people of now (RoleChangeId ask).
func (self *SidecarRepositoryFoldersViewController) UpdateRoles() {
	self.do(func() {
		state := self.current()
		if !state.canChange() || state.reading.roleChangeId != SidecarFoldersRolesAsk {
			return
		}
		saving := sidecarFoldersSaving{repoId: state.key, at: state.reading.at, actId: SidecarFoldersActRoles}
		self.run(SidecarFoldersActRoles, "", nil, func(ctx context.Context) (*SidecarFoldersNotice, error) {
			return &SidecarFoldersNotice{}, self.source.save(ctx, saving)
		})
	})
}

// Writes the files back that somebody changed against the rules, as every device shows them already. A computer does it
// by itself some minutes later.
func (self *SidecarRepositoryFoldersViewController) PutBack() {
	self.do(func() {
		state := self.current()
		if state.reading == nil || !state.reading.canPutBack || state.runs != "" {
			return
		}
		key := state.key
		self.run(SidecarFoldersActPutBack, "", nil, func(ctx context.Context) (*SidecarFoldersNotice, error) {
			count, left, err := self.source.putBack(ctx, key)
			return &SidecarFoldersNotice{Count: int64(count), LeftCount: int64(left)}, err
		})
	})
}

func (self *SidecarRepositoryFoldersViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarRepositoryFoldersState) { state.notice = nil })
	})
}

// Runs one act of the person's and says what came of it.
func (self *SidecarRepositoryFoldersViewController) run(actId string, key string, who *SidecarFoldersWho, act func(ctx context.Context) (*SidecarFoldersNotice, error)) {
	self.change(func(state *sidecarRepositoryFoldersState) { state.runs, state.runsKey, state.notice = actId, key, nil })
	self.send(act, func(notice *SidecarFoldersNotice, errorId string) {
		if notice == nil {
			notice = &SidecarFoldersNotice{}
		}
		notice.ActId, notice.ErrorId, notice.Who = actId, errorId, who
		self.change(func(state *sidecarRepositoryFoldersState) { state.notice = notice })
	})
}

// Sends the person's act after those before it, then runs done with what came of
// it and reads the page again: a read that began before may miss it.
func (self *SidecarRepositoryFoldersViewController) send(act func(ctx context.Context) (*SidecarFoldersNotice, error), done func(notice *SidecarFoldersNotice, errorId string)) {
	sidecarViewSend(self.sidecarView, &self.sends, act, func(notice *SidecarFoldersNotice, err error) {
		if errors.Is(err, errSidecarViewLeft) {
			return
		}
		self.change(func(state *sidecarRepositoryFoldersState) { state.runs, state.runsKey = "", "" })
		done(notice, sidecarFoldersErrorIdOf(err))
		if !self.stopped {
			self.reader.drop()
			self.reader.ask(false)
		}
	})
}

// The page as it is now, never nil.
func (self *SidecarRepositoryFoldersViewController) GetSnapshot() *SidecarRepositoryFoldersSnapshot {
	state, version, _ := self.since(0)
	return state.snapshot(version, self.settings)
}

func (self *sidecarRepositoryFoldersState) snapshot(version int64, settings *sidecarRepositoryFoldersSettings) *SidecarRepositoryFoldersSnapshot {
	snapshot := &SidecarRepositoryFoldersSnapshot{
		Version: version, Key: self.key, Name: self.name, Read: self.read.snapshot(), StateId: SidecarFoldersFree, NoteIds: NewStringList(),
		Rules: NewSidecarFoldersRuleList(), People: NewSidecarFoldersPersonList(), PersonQuery: self.personQuery,
		Branches: NewSidecarFoldersBranchList(), Breaches: NewSidecarFoldersBreachList(), Changes: NewSidecarFoldersChangeList(),
		OthersWrite: true,
	}
	// true of every repository, so it stands there before the rules were read and where they can't be
	snapshot.NoteIds.Add(SidecarFoldersNoteReadsAll)
	if self.notice != nil {
		notice := *self.notice
		notice.Who = notice.Who.copied()
		snapshot.Notice = &notice
	}
	reading := self.reading
	if reading == nil {
		return snapshot
	}
	canChange := self.canChange()
	snapshot.StateId, snapshot.CanChange, snapshot.OthersWrite = reading.stateId, reading.canChange, reading.othersWrite
	snapshot.CanStart = canChange && self.sheet == nil && self.question == nil
	snapshot.CanSetOthers, snapshot.CanLift = canChange && reading.stateId == SidecarFoldersHeld, canChange && reading.stateId == SidecarFoldersHeld
	snapshot.IsSavingOthers = self.runs == SidecarFoldersActOthersOn || self.runs == SidecarFoldersActOthersOff
	snapshot.RoleChangeId, snapshot.IsUpdatingRole = reading.roleChangeId, self.runs == SidecarFoldersActRoles
	snapshot.OffersRepository = reading.canMakeRepository
	if reading.stateId == SidecarFoldersHeld {
		snapshot.NoteIds.Add(sidecarFoldersOthersNote(reading.othersWrite))
	}
	for _, rule := range reading.rules {
		snapshot.Rules.Add(rule.copied(canChange, self.runsKey))
	}
	words := strings.Fields(strings.ToLower(self.personQuery))
	for _, person := range reading.people {
		if person.Own {
			snapshot.Own = person.copied()
		}
		if !sidecarFoldersMatch(person.Name, words) {
			continue
		}
		snapshot.PersonCount += 1
		if snapshot.PersonCount <= int64(self.shown) {
			snapshot.People.Add(person.copied())
		}
	}
	snapshot.MorePeople = int64(self.shown) < snapshot.PersonCount
	for _, branch := range reading.branches {
		row := *branch
		row.IsResetting = self.runs == SidecarFoldersActReset && self.runsKey == branch.Key
		row.ResetElsewhere = row.StateId == SidecarFoldersBranchStopped && !row.CanReset
		row.CanReset = row.CanReset && self.runs == ""
		snapshot.Branches.Add(&row)
	}
	for _, breach := range reading.breaches[:min(len(reading.breaches), settings.RowCount)] {
		row := *breach
		snapshot.Breaches.Add(&row)
	}
	snapshot.BreachCount = int64(reading.breachCount)
	snapshot.CanPutBack, snapshot.IsPuttingBack = reading.canPutBack && self.runs == "", self.runs == SidecarFoldersActPutBack
	for _, change := range reading.changes[:min(len(reading.changes), settings.RowCount)] {
		row := *change
		snapshot.Changes.Add(&row)
	}
	if self.folderOpen {
		snapshot.Folder = self.folderSnapshot(settings)
	}
	snapshot.Sheet = self.sheetSnapshot(settings)
	if self.question != nil {
		question := *self.question
		question.Who = question.Who.copied()
		snapshot.Question = &question
	}
	return snapshot
}

func sidecarFoldersOthersNote(othersWrite bool) string {
	if othersWrite {
		return SidecarFoldersNoteOthersAll
	}
	return SidecarFoldersNoteOthersNone
}

func sidecarFoldersMatch(text string, words []string) bool {
	text = strings.ToLower(text)
	return !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) })
}

func (self *sidecarFoldersBrowse) snapshot(settings *sidecarRepositoryFoldersSettings) *SidecarFoldersBrowse {
	browse := &SidecarFoldersBrowse{ReadId: SidecarReadLoading, Names: NewStringList()}
	if self == nil {
		return browse
	}
	browse.Path, browse.ReadId = self.path, self.readId
	if self.listing != nil {
		browse.Names.addAll(self.listing.names[:min(len(self.listing.names), settings.FolderCount)]...)
		browse.More = self.listing.more || settings.FolderCount < len(self.listing.names)
	}
	return browse
}

// Who may change files in the folder that is open, from what the rules come to for each person.
func (self *sidecarRepositoryFoldersState) folderSnapshot(settings *sidecarRepositoryFoldersSettings) *SidecarFoldersFolder {
	folder := &SidecarFoldersFolder{
		Everybody: true, Writers: NewSidecarFoldersPersonList(), Partly: NewSidecarFoldersPersonList(), Rules: NewSidecarFoldersRuleList(),
		Browse: self.folder.snapshot(settings),
	}
	folder.Path = folder.Browse.Path
	for _, person := range self.reading.people {
		switch person.reachOf(folder.Path) {
		case SidecarFoldersWritesAll:
			folder.Writers.Add(person.copied())
		case SidecarFoldersWritesSome:
			partly := person.copied()
			partly.Folders = NewStringList()
			for _, path := range sidecarFoldersTexts(person.Folders) {
				if sidecarFoldersIn(path, folder.Path) {
					partly.Folders.Add(path)
				}
			}
			folder.Partly.Add(partly)
			folder.Everybody = false
		default:
			folder.Everybody = folder.Everybody && person.WhyId == SidecarFoldersWhyReads
		}
	}
	for _, rule := range self.reading.rules {
		switch rule.Who.KindId {
		case SidecarFoldersWhoPerson, SidecarFoldersWhoRole, SidecarFoldersWhoPeople:
			continue
		}
		if rule.Everywhere || slices.ContainsFunc(sidecarFoldersTexts(rule.Folders), func(path string) bool {
			return sidecarFoldersIn(folder.Path, path) || sidecarFoldersIn(path, folder.Path)
		}) {
			folder.Rules.Add(rule.copied(self.canChange(), self.runsKey))
		}
	}
	return folder
}

// How much of folder the person may change, a SidecarFoldersWrites* value.
func (self *SidecarFoldersPerson) reachOf(folder string) string {
	if self.WritesId != SidecarFoldersWritesSome {
		return self.WritesId
	}
	reach := SidecarFoldersWritesNone
	for _, path := range sidecarFoldersTexts(self.Folders) {
		if sidecarFoldersIn(folder, path) {
			return SidecarFoldersWritesAll
		}
		if sidecarFoldersIn(path, folder) {
			reach = SidecarFoldersWritesSome
		}
	}
	return reach
}

// nil for none.
func (self *sidecarRepositoryFoldersState) sheetSnapshot(settings *sidecarRepositoryFoldersSettings) *SidecarFoldersSheet {
	sheet := self.sheet
	if sheet == nil {
		return nil
	}
	shown := &SidecarFoldersSheet{
		Id: sheet.id, IsNew: sheet.isNew, StateId: SidecarTeamStepEdit, Choices: NewSidecarFoldersWhoList(), WhoQuery: sheet.whoQuery,
		Who: sheet.who.copied(), Folders: NewStringList(), Browse: sheet.browse.snapshot(settings), PathErrorId: sheet.pathErr,
		NoteIds: NewStringList(), CanSave: self.canSave(), ErrorId: sheet.errorId,
	}
	switch {
	case sheet.sending:
		shown.StateId = SidecarTeamStepSending
	case sheet.errorId != "":
		shown.StateId = SidecarTeamStepFailed
	}
	shown.Folders.addAll(sheet.folders...)
	if sheet.isNew {
		words, count := strings.Fields(strings.ToLower(sheet.whoQuery)), 0
		for _, who := range self.reading.choices {
			if !sidecarFoldersMatch(who.Name+" "+who.RoleId, words) {
				continue
			}
			count += 1
			if count <= sheet.shown {
				shown.Choices.Add(who.copied())
			}
		}
		shown.MoreChoices = sheet.shown < count
	}
	shown.NoteIds.addAll(sheet.noteIds(self.reading.othersWrite)...)
	return shown
}

// The sentences under the sheet: what the rule can't do comes first.
func (self *sidecarFoldersSheet) noteIds(othersWrite bool) []string {
	noteIds := []string{SidecarFoldersNoteReadsAll}
	if self.who != nil {
		switch self.who.KindId {
		case SidecarFoldersWhoPerson, SidecarFoldersWhoPeople:
			noteIds = append(noteIds, SidecarFoldersNoteAgents, SidecarFoldersNoteServers)
		case SidecarFoldersWhoRole:
			noteIds = append(noteIds, SidecarFoldersNoteRoleFollows, SidecarFoldersNoteAgents, SidecarFoldersNoteServers)
		}
		if self.who.CanChangeRules {
			noteIds = append(noteIds, SidecarFoldersNoteChangesRules)
		}
	}
	return append(noteIds, sidecarFoldersOthersNote(othersWrite))
}

// Values of their own for an app, which could write to them. Nil of none.
func (self *SidecarFoldersWho) copied() *SidecarFoldersWho {
	if self == nil {
		return nil
	}
	copied := *self
	return &copied
}

func (self *SidecarFoldersRule) copied(canChange bool, runsKey string) *SidecarFoldersRule {
	copied := *self
	copied.Who, copied.Folders = self.Who.copied(), NewStringList()
	copied.Folders.addAll(sidecarFoldersTexts(self.Folders)...)
	copied.IsChanging = runsKey != "" && runsKey == self.Key
	copied.CanChange = canChange
	return &copied
}

func (self *SidecarFoldersPerson) copied() *SidecarFoldersPerson {
	copied := *self
	copied.Folders = NewStringList()
	copied.Folders.addAll(sidecarFoldersTexts(self.Folders)...)
	return &copied
}

// Rules and people in the order that the page has them: the person themself first, then by name.
func sidecarFoldersSort(reading *sidecarFoldersReading) {
	kinds := []string{
		SidecarFoldersWhoPerson, SidecarFoldersWhoRole, SidecarFoldersWhoPeople, SidecarFoldersWhoTag, SidecarFoldersWhoDevice,
		SidecarFoldersWhoServers, SidecarFoldersWhoTemporary, SidecarFoldersWhoEveryone,
	}
	compare := func(a *SidecarFoldersWho, b *SidecarFoldersWho) int {
		return cmp.Or(
			cmp.Compare(slices.Index(kinds, a.KindId), slices.Index(kinds, b.KindId)),
			strings.Compare(strings.ToLower(a.Name+a.RoleId), strings.ToLower(b.Name+b.RoleId)), strings.Compare(a.Key, b.Key),
		)
	}
	slices.SortStableFunc(reading.rules, func(a *SidecarFoldersRule, b *SidecarFoldersRule) int { return compare(a.Who, b.Who) })
	slices.SortStableFunc(reading.choices, compare)
	slices.SortStableFunc(reading.people, func(a *SidecarFoldersPerson, b *SidecarFoldersPerson) int {
		if a.Own != b.Own {
			if a.Own {
				return -1
			}
			return 1
		}
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.Key, b.Key))
	})
}
