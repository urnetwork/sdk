//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_team_projects_view_controller.go -- the Team's projects: the
// repositories that somebody chose to show to their team, grouped by whose they
// are, with the person's own access and question on each, and the sheet that asks
// for access. The same controller is the "Access" part of one repository's page:
// whether the Team sees it, who has access, and ending one person's.
//
//   - Asking gives nothing. Whoever made the project answers, on the device that
//     administers it (AnsweredOnName), where the question waits in Pending
//     approvals. An agent can neither ask here nor answer.
//   - A question ends with the time it asks for, so nobody is given access that
//     is over already. "Look only" is chosen until the person picks more.
//   - The person can take their question back. They can't end access that was
//     given to them: that is for the device that administers the project.
//   - A name, a description and a reason are what people wrote: shown as text,
//     never followed.

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// What a project is to the person (SidecarTeamProject.StateId).
const (
	// they have no access, and no question of theirs is open
	SidecarTeamProjectNone = "none"
	// their question waits for an answer
	SidecarTeamProjectWaiting = "waiting"
	// their question was answered with yes, and this device is getting the access
	SidecarTeamProjectApproved = "approved"
	// they have access: AccessId and UntilMillis say what and until when
	SidecarTeamProjectAllowed = "allowed"
	SidecarTeamProjectDenied  = "denied"
	// nobody answered in time
	SidecarTeamProjectExpired = "expired"
	// they had access, and it is over
	SidecarTeamProjectEnded = "ended"
	// it is their own
	SidecarTeamProjectOwn = "own"
)

// Why an act on a project did nothing (an ErrorId here).
const (
	// they asked for as many as may be open at once
	SidecarTeamProjectErrorLimit = "limit"
	// it takes no questions, or no more
	SidecarTeamProjectErrorClosed = "closed"
	// it is not shown any more, or the question or the access is gone
	SidecarTeamProjectErrorGone = "gone"
	// another device administers it
	SidecarTeamProjectErrorElsewhere = "elsewhere"
	// the Team has none of this yet
	SidecarTeamProjectErrorOff = "off"
	// the person's fingerprint or key did not confirm it
	SidecarTeamProjectErrorNotConfirmed = "not_confirmed"
	SidecarTeamProjectErrorOffline      = "offline"
	// no answer came: it may have been done, and the list shows what is
	SidecarTeamProjectErrorUnsure = "unsure"
	SidecarTeamProjectErrorFailed = "failed"
)

// What the person did (SidecarTeamProjectNotice.ActId).
const (
	SidecarTeamProjectActAsk      = "ask"
	SidecarTeamProjectActTakeBack = "take_back"
	SidecarTeamProjectActShow     = "show"
	SidecarTeamProjectActHide     = "hide"
	SidecarTeamProjectActEnd      = "end"
)

// The most a question's reason holds, in bytes (SidecarTeamProjectAsk.ReasonMaxByteCount).
const sidecarTeamProjectReasonByteCount = 512

// One project of the Team.
type SidecarTeamProject struct {
	// the repository's id
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// whose it is: the address, "" where the network has none
	MemberId   string `json:"member_id"`
	PersonName string `json:"person_name"`
	// the device whose person answers questions, by its name; "" for one with none
	AnsweredOnName string `json:"answered_on_name"`
	// a SidecarTeamProject* value
	StateId string `json:"state_id"`
	// what the person may do there now, else what they ask for: a SidecarAccess* value, "" for nothing
	AccessId string `json:"access_id"`
	// when that ends, in unix milliseconds, 0 for until it is taken back
	UntilMillis int64 `json:"until_millis"`
	// waiting: until when somebody can answer
	AnswerUntilMillis int64 `json:"answer_until_millis"`
	// asking is offered, for something they can't do yet. Closed: the project takes no questions
	CanAsk bool `json:"can_ask"`
	Closed bool `json:"closed"`
	// their question can be taken back, on this device; and that runs now
	CanTakeBack  bool `json:"can_take_back"`
	IsTakingBack bool `json:"is_taking_back"`
	// the row "Rules for folders" is there: this person can read it (OpenRepositoryFoldersViewController)
	CanOpenFolders bool `json:"can_open_folders"`
}

// The sheet that asks for access to one project.
type SidecarTeamProjectAsk struct {
	// this opening's own, which the sheet's calls name
	Id      int64               `json:"id"`
	Project *SidecarTeamProject `json:"project"`
	// SidecarTeamStep* edit, sending or failed; once it is sent the sheet is gone
	StateId string `json:"state_id"`
	// what can be asked for, and what is: SidecarAccess* values
	AccessIds *StringList `json:"access_ids"`
	AccessId  string      `json:"access_id"`
	// for how long, in hours
	HourChoices        *Int64List `json:"hour_choices"`
	Hours              int64      `json:"hours"`
	Reason             string     `json:"reason"`
	ReasonMaxByteCount int64      `json:"reason_max_byte_count"`
	ReasonTooLong      bool       `json:"reason_too_long"`
	CanSend            bool       `json:"can_send"`
	// the person has access there already, which a yes replaces: until when, 0 for
	// until it is taken back
	Replaces            bool   `json:"replaces"`
	ReplacesUntilMillis int64  `json:"replaces_until_millis"`
	ErrorId             string `json:"error_id"`
}

// One person's or one device's access to the repository that is open.
type SidecarTeamProjectAccess struct {
	Key        string `json:"key"`
	MemberId   string `json:"member_id"`
	PersonName string `json:"person_name"`
	// it is for DeviceName alone, "" for a device with no name; else for all of the
	// person's devices
	OneDevice  bool   `json:"one_device"`
	DeviceName string `json:"device_name"`
	// a SidecarAccess* value
	AccessId    string `json:"access_id"`
	UntilMillis int64  `json:"until_millis"`
	IsEnding    bool   `json:"is_ending"`
}

// The repository whose page is open.
type SidecarTeamProjectPage struct {
	// the repository's id
	Key string `json:"key"`
	// a SidecarRead* value: loading until it was read, unavailable where the
	// repository takes no access by name or another device administers one that
	// isn't shown
	ReadId string `json:"read_id"`
	// this device administers it: it can be shown, and access can be ended. Else
	// AnsweredOnName says where
	CanManage      bool   `json:"can_manage"`
	AnsweredOnName string `json:"answered_on_name"`
	// the Team sees it and can ask, whether that can be changed here, and whether a
	// change of it runs now
	Shown      bool `json:"shown"`
	CanShow    bool `json:"can_show"`
	IsChanging bool `json:"is_changing"`
	// who has access by name, for CanManage alone
	Access *SidecarTeamProjectAccessList `json:"access"`
	// the question before one access ends; nil for none
	End *SidecarTeamProjectEnd `json:"end"`
}

// The question before access ends.
type SidecarTeamProjectEnd struct {
	// names the question for its confirmation
	Id     int64                     `json:"id"`
	Access *SidecarTeamProjectAccess `json:"access"`
}

// What came of the person's last act, until it is dismissed or the next one.
type SidecarTeamProjectNotice struct {
	// a SidecarTeamProjectAct* value
	ActId string `json:"act_id"`
	// "" where it was done, else a SidecarTeamProjectError* value
	ErrorId string `json:"error_id"`
	// the project's name, and whose access ended
	Name       string `json:"name"`
	PersonName string `json:"person_name"`
	// where a question is answered
	AnsweredOnName string `json:"answered_on_name"`
	// the access that it ended, by its key
	accessKey string
}

type SidecarTeamProjectList struct {
	exportedList[*SidecarTeamProject]
}

func NewSidecarTeamProjectList() *SidecarTeamProjectList {
	return &SidecarTeamProjectList{exportedList: *newExportedList[*SidecarTeamProject]()}
}

type SidecarTeamProjectAccessList struct {
	exportedList[*SidecarTeamProjectAccess]
}

func NewSidecarTeamProjectAccessList() *SidecarTeamProjectAccessList {
	return &SidecarTeamProjectAccessList{exportedList: *newExportedList[*SidecarTeamProjectAccess]()}
}

// The projects as they are now.
type SidecarTeamProjectsSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// all of them, those that match what is searched, and the size of the list (SidecarSize*)
	ProjectCount int64  `json:"project_count"`
	MatchCount   int64  `json:"match_count"`
	SizeId       string `json:"size_id"`
	Query        string `json:"query"`
	// one person's projects alone, "" for everybody's
	MemberId string `json:"member_id"`
	// by whose they are, the person's own last, then by name
	Projects     *SidecarTeamProjectList `json:"projects"`
	MoreProjects bool                    `json:"more_projects"`
	// nil for none
	Ask    *SidecarTeamProjectAsk    `json:"ask"`
	Page   *SidecarTeamProjectPage   `json:"page"`
	Notice *SidecarTeamProjectNotice `json:"notice"`
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamProjectsListener interface {
	TeamProjectsChanged()
}

type sidecarTeamProjectsSettings struct {
	View *sidecarViewSettings
	// How many projects each LoadMore shows.
	PageCount int
	// The time that a question asks for until the person picks another.
	AskHours int64
}

func defaultSidecarTeamProjectsSettings() *sidecarTeamProjectsSettings {
	return &sidecarTeamProjectsSettings{
		View:      defaultSidecarViewSettings(),
		PageCount: sidecarSizeMediumCount,
		// a question ends with the time it asks for, so an hour would leave an hour for the answer
		AskHours: 24,
	}
}

// A project as its source has it. Immutable.
type sidecarTeamProjectFact struct {
	repoId      string
	name        string
	description string
	shown       bool
	// showing and asking is on here
	offered    bool
	memberId   string
	personName string
	deviceName string
	own        bool
	open       bool
	// what it offers, and what the person may do now
	read, write       bool
	mayRead, mayWrite bool
	// they have access by name, until untilMillis, 0 for until it is taken back
	named       bool
	untilMillis int64
	request     *sidecarTeamProjectRequest
	admin       bool
	access      []*SidecarTeamProjectAccess
}

// The person's newest question for a project. Immutable.
type sidecarTeamProjectRequest struct {
	id string
	// pending, approved, denied or expired
	state             string
	accessId          string
	answerUntilMillis int64
	accessUntilMillis int64
	landing           bool
	mine              bool
}

type sidecarTeamProjectsReading struct {
	projects []*sidecarTeamProjectFact
	// the repository that is open, nil where there is nothing to say of it
	page *sidecarTeamProjectFact
}

// What the person asks for.
type sidecarTeamProjectAsking struct {
	repoId   string
	accessId string
	hours    int64
	reason   string
}

// Where the projects are. Safe for concurrent use. An act's error is told with sidecarTeamProjectError.
type sidecarTeamProjectsSource interface {
	// calls changed, on any goroutine, for what may have changed the list
	follow(changed func()) Sub
	// everything that is shown, and pageId's repository where that is not ""
	read(ctx context.Context, pageId string) (*sidecarTeamProjectsReading, error)
	// the person's own acts, each confirmed on the screen
	ask(ctx context.Context, asking sidecarTeamProjectAsking) error
	takeBack(ctx context.Context, requestId string) error
	setShown(ctx context.Context, repoId string, name string, shown bool) error
	endAccess(ctx context.Context, repoId string, subjectId string) error
}

// An act that did nothing, or of which no answer came: id is a SidecarTeamProjectError* value.
type sidecarTeamProjectError struct {
	id string
	// what it was made of, nil for none
	cause error
}

func (self *sidecarTeamProjectError) Error() string {
	return "the project's act: " + self.id
}

func (self *sidecarTeamProjectError) Unwrap() error {
	return self.cause
}

// "" for none.
func sidecarTeamProjectErrorIdOf(err error) string {
	var refused *sidecarTeamProjectError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &refused):
		return refused.id
	}
	return SidecarTeamProjectErrorFailed
}

// The sheet in the state. Immutable.
type sidecarTeamProjectAsk struct {
	id      int64
	asking  sidecarTeamProjectAsking
	sending bool
	errorId string
}

type sidecarTeamProjectsState struct {
	read     sidecarRead
	projects []*sidecarTeamProjectFact
	page     *sidecarTeamProjectFact
	pageId   string
	// the name that the app has for the repository that is open, and that it was read
	pageName string
	pageRead bool

	query    string
	memberId string
	shown    int

	ask *sidecarTeamProjectAsk
	// the access that a question is open about, by its key
	endId  int64
	endKey string
	// what runs, by the project's id, and by the access's key
	takingBack map[string]bool
	changing   map[string]bool
	ending     map[string]bool
	notice     *SidecarTeamProjectNotice
}

// The controller. Safe for concurrent use.
type SidecarTeamProjectsViewController struct {
	*sidecarView[sidecarTeamProjectsState]
	source   sidecarTeamProjectsSource
	settings *sidecarTeamProjectsSettings
	now      func() time.Time

	// the rest is the view's goroutine's
	news   sidecarViewPace
	reader sidecarReader[sidecarTeamProjectsState, *sidecarTeamProjectsReading]
	sends  sidecarViewSends
	// the ids given to sheets and questions so far
	idCount int64
}

func newSidecarTeamProjectsViewController(
	ownerCtx context.Context,
	source sidecarTeamProjectsSource,
	member sidecarViewMember,
	settings *sidecarTeamProjectsSettings,
) *SidecarTeamProjectsViewController {
	self := &SidecarTeamProjectsViewController{source: source, settings: settings, now: time.Now}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarTeamProjectsState{shown: settings.PageCount}, sidecarViewHooks[sidecarTeamProjectsState]{
		member: member,
		left: func(state *sidecarTeamProjectsState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: func() {
			sidecarViewFollow(self.sidecarView, &self.news, source.follow, func() { self.reader.ask(false) })
			self.reader.ask(false)
		},
		stop: func() { self.reader.drop() },
		forget: func(state *sidecarTeamProjectsState) {
			// a question isn't answered by whoever opens the page next
			state.endId, state.endKey = 0, ""
			if state.read.hidden != "" {
				state.projects, state.page, state.pageRead, state.ask, state.notice = nil, nil, false, nil, nil
			}
		},
	})
	self.reader = sidecarReader[sidecarTeamProjectsState, *sidecarTeamProjectsReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamProjectsState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarTeamProjectsReading, error) {
			return source.read(ctx, self.current().pageId)
		},
		set: self.set,
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarTeamProjectsViewController) AddListener(listener SidecarTeamProjectsListener) Sub {
	return self.listen(listener.TeamProjectsChanged)
}

// Sets an answer in state. For the state's change.
func (self *SidecarTeamProjectsViewController) set(state *sidecarTeamProjectsState, reading *sidecarTeamProjectsReading) (empty bool) {
	state.projects = slices.Clone(reading.projects)
	slices.SortStableFunc(state.projects, func(a *sidecarTeamProjectFact, b *sidecarTeamProjectFact) int {
		if a.own != b.own {
			if a.own {
				return 1
			}
			return -1
		}
		return cmp.Or(
			strings.Compare(strings.ToLower(a.personName), strings.ToLower(b.personName)), strings.Compare(a.memberId, b.memberId),
			strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)), strings.Compare(a.repoId, b.repoId),
		)
	})
	state.page, state.pageRead = nil, state.pageId != ""
	if reading.page != nil && reading.page.repoId == state.pageId {
		state.page = reading.page
	}
	if state.endKey != "" && state.accessOf(state.endKey) == nil {
		state.endId, state.endKey = 0, ""
	}
	if notice := state.notice; notice != nil && notice.ErrorId == SidecarTeamProjectErrorUnsure && notice.accessKey != "" &&
		state.page != nil && state.page.admin && state.accessOf(notice.accessKey) == nil {
		// no answer came, and it did end
		state.notice = notice.with("")
	}
	if ask := state.ask; ask != nil && !ask.sending {
		if project := state.projectOf(ask.asking.repoId); project == nil {
			gone := *ask
			gone.errorId = SidecarTeamProjectErrorGone
			state.ask = &gone
		} else if offers := project.offers(self.now()); len(offers) != 0 && !slices.Contains(offers, ask.asking.accessId) {
			// what was chosen can't be asked for any more: the least that can is
			less := *ask
			less.asking.accessId = offers[0]
			state.ask = &less
		}
	}
	return len(state.projects) == 0
}

// What the person can ask for there, the least first; none where asking is not offered.
func (self *sidecarTeamProjectFact) offers(now time.Time) []string {
	state := self.stateId(now)
	if !self.shown || !self.open || self.own || state == SidecarTeamProjectWaiting || state == SidecarTeamProjectApproved {
		return nil
	}
	offers := []string{}
	if self.read && !self.mayRead {
		offers = append(offers, sidecarAccessLook)
	}
	if self.write && !self.mayWrite {
		offers = append(offers, sidecarAccessChange)
	}
	return offers
}

// Whether the person's question waits still at now.
func (self *sidecarTeamProjectRequest) waits(now time.Time) bool {
	return self != nil && self.state == sidecarTeamRequestPending && !sidecarTeamProjectOver(self.answerUntilMillis, now) &&
		!sidecarTeamProjectOver(self.accessUntilMillis, now)
}

func sidecarTeamProjectOver(untilMillis int64, now time.Time) bool {
	return untilMillis != 0 && untilMillis <= now.UnixMilli()
}

// The states of a request, as the core spells them.
const (
	sidecarTeamRequestPending  = "pending"
	sidecarTeamRequestApproved = "approved"
	sidecarTeamRequestDenied   = "denied"
	sidecarTeamRequestExpired  = "expired"
)

func (self *sidecarTeamProjectFact) stateId(now time.Time) string {
	switch request := self.request; {
	case self.own:
		return SidecarTeamProjectOwn
	case request.waits(now):
		return SidecarTeamProjectWaiting
	case request != nil && request.state == sidecarTeamRequestApproved && request.landing && !sidecarTeamProjectOver(request.accessUntilMillis, now):
		return SidecarTeamProjectApproved
	case self.mayRead || self.mayWrite:
		return SidecarTeamProjectAllowed
	case request == nil:
		return SidecarTeamProjectNone
	case request.state == sidecarTeamRequestDenied:
		return SidecarTeamProjectDenied
	case request.state == sidecarTeamRequestApproved:
		return SidecarTeamProjectEnded
	case request.state == sidecarTeamRequestExpired || request.state == sidecarTeamRequestPending:
		return SidecarTeamProjectExpired
	}
	return SidecarTeamProjectNone
}

func (self *sidecarTeamProjectFact) row(takingBack map[string]bool, now time.Time) *SidecarTeamProject {
	row := &SidecarTeamProject{
		Key: self.repoId, Name: self.name, Description: self.description, MemberId: self.memberId, PersonName: self.personName,
		AnsweredOnName: self.deviceName, StateId: self.stateId(now), CanAsk: len(self.offers(now)) != 0, Closed: !self.open,
		CanOpenFolders: self.own || self.mayRead,
	}
	switch row.StateId {
	case SidecarTeamProjectWaiting:
		row.AccessId, row.UntilMillis = self.request.accessId, self.request.accessUntilMillis
		row.AnswerUntilMillis = self.request.answerUntilMillis
		row.IsTakingBack = takingBack[self.repoId]
		row.CanTakeBack = self.request.mine && !row.IsTakingBack
	case SidecarTeamProjectApproved:
		row.AccessId, row.UntilMillis = self.request.accessId, self.request.accessUntilMillis
	case SidecarTeamProjectAllowed:
		row.AccessId, row.UntilMillis = sidecarAccessLook, self.untilMillis
		if self.mayWrite {
			row.AccessId = sidecarAccessChange
		}
	}
	return row
}

// nil for none.
func (self *sidecarTeamProjectsState) projectOf(repoId string) *sidecarTeamProjectFact {
	i := slices.IndexFunc(self.projects, func(project *sidecarTeamProjectFact) bool { return project.repoId == repoId })
	if i < 0 {
		return nil
	}
	return self.projects[i]
}

// nil for none.
func (self *sidecarTeamProjectsState) accessOf(key string) *SidecarTeamProjectAccess {
	if self.page == nil || !self.page.admin {
		return nil
	}
	i := slices.IndexFunc(self.page.access, func(access *SidecarTeamProjectAccess) bool { return access.Key == key })
	if i < 0 {
		return nil
	}
	return self.page.access[i]
}

// Reads the projects again: the person's Retry or pull.
func (self *SidecarTeamProjectsViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// Shows those that have every word of query in their name, their description or
// whose they are, "" for all.
func (self *SidecarTeamProjectsViewController) SetQuery(query string) {
	self.do(func() {
		self.change(func(state *sidecarTeamProjectsState) {
			if state.query != query {
				state.query, state.shown = query, self.settings.PageCount
			}
		})
	})
}

// Shows one person's projects alone, "" for everybody's.
func (self *SidecarTeamProjectsViewController) SetMember(memberId string) {
	memberId = idTextOf(memberId)
	self.do(func() {
		self.change(func(state *sidecarTeamProjectsState) {
			if state.memberId != memberId {
				state.memberId, state.shown = memberId, self.settings.PageCount
			}
		})
	})
}

func (self *SidecarTeamProjectsViewController) LoadMore() {
	self.do(func() {
		self.change(func(state *sidecarTeamProjectsState) {
			if state.shown < len(state.projects) {
				state.shown += self.settings.PageCount
			}
		})
	})
}

// Opens the sheet that asks for access to the project of key. Nothing where asking is not offered.
func (self *SidecarTeamProjectsViewController) StartAsk(key string) {
	self.do(func() {
		state := self.current()
		project := state.projectOf(key)
		if project == nil || state.ask != nil && state.ask.sending {
			return
		}
		offers := project.offers(self.now())
		if len(offers) == 0 {
			return
		}
		self.idCount += 1
		ask := &sidecarTeamProjectAsk{id: self.idCount, asking: sidecarTeamProjectAsking{repoId: key, accessId: offers[0], hours: self.settings.AskHours}}
		self.change(func(state *sidecarTeamProjectsState) { state.ask, state.notice = ask, nil })
	})
}

// Changes the sheet of askId while it can be. change has the state's lock, so it reads the state that it is given.
func (self *SidecarTeamProjectsViewController) edit(askId int64, change func(state *sidecarTeamProjectsState, asking *sidecarTeamProjectAsking)) {
	self.do(func() {
		self.change(func(state *sidecarTeamProjectsState) {
			if state.ask == nil || state.ask.id != askId || state.ask.sending {
				return
			}
			ask := *state.ask
			change(state, &ask.asking)
			ask.errorId = ""
			state.ask = &ask
		})
	})
}

// Asks for accessId, one of the sheet's AccessIds.
func (self *SidecarTeamProjectsViewController) SetAskAccess(askId int64, accessId string) {
	self.edit(askId, func(state *sidecarTeamProjectsState, asking *sidecarTeamProjectAsking) {
		if project := state.projectOf(asking.repoId); project != nil && slices.Contains(project.offers(self.now()), accessId) {
			asking.accessId = accessId
		}
	})
}

// Asks for so many hours, one of the sheet's HourChoices.
func (self *SidecarTeamProjectsViewController) SetAskHours(askId int64, hours int64) {
	self.edit(askId, func(_ *sidecarTeamProjectsState, asking *sidecarTeamProjectAsking) {
		if slices.Contains(sidecarAccessHours, hours) {
			asking.hours = hours
		}
	})
}

// Why the person asks, "" for nothing said.
func (self *SidecarTeamProjectsViewController) SetAskReason(askId int64, reason string) {
	self.edit(askId, func(_ *sidecarTeamProjectsState, asking *sidecarTeamProjectAsking) { asking.reason = reason })
}

// Leaves the sheet with nothing asked. One that is being sent stays until it was.
func (self *SidecarTeamProjectsViewController) CloseAsk() {
	self.do(func() {
		self.change(func(state *sidecarTeamProjectsState) {
			if state.ask != nil && !state.ask.sending {
				state.ask = nil
			}
		})
	})
}

func (self *sidecarTeamProjectAsk) canSend(project *sidecarTeamProjectFact, now time.Time) bool {
	return !self.sending && project != nil && slices.Contains(project.offers(now), self.asking.accessId) &&
		len(strings.TrimSpace(self.asking.reason)) <= sidecarTeamProjectReasonByteCount && utf8.ValidString(self.asking.reason)
}

// Sends what the sheet of askId asks, once.
func (self *SidecarTeamProjectsViewController) SendAsk(askId int64) {
	self.do(func() {
		state := self.current()
		if state.ask == nil || state.ask.id != askId || !state.ask.canSend(state.projectOf(state.ask.asking.repoId), self.now()) {
			return
		}
		asking := state.ask.asking
		asking.reason = strings.TrimSpace(asking.reason)
		notice := self.noticeOf(SidecarTeamProjectActAsk, asking.repoId)
		self.change(func(state *sidecarTeamProjectsState) {
			sending := *state.ask
			sending.sending, sending.errorId = true, ""
			state.ask = &sending
		})
		self.send(func(ctx context.Context) error { return self.source.ask(ctx, asking) }, func(errorId string) {
			self.change(func(state *sidecarTeamProjectsState) {
				if errorId == "" || errorId == SidecarTeamProjectErrorUnsure {
					// it may stand, so it isn't offered to be sent again
					state.ask, state.notice = nil, notice.with(errorId)
				} else if state.ask != nil && state.ask.id == askId {
					failed := *state.ask
					failed.sending, failed.errorId = false, errorId
					state.ask = &failed
				}
			})
		})
	})
}

// Takes the person's own waiting question for the project of key back.
func (self *SidecarTeamProjectsViewController) TakeBack(key string) {
	self.do(func() {
		state := self.current()
		project := state.projectOf(key)
		if project == nil || !project.row(state.takingBack, self.now()).CanTakeBack {
			return
		}
		requestId, notice := project.request.id, self.noticeOf(SidecarTeamProjectActTakeBack, key)
		self.change(func(state *sidecarTeamProjectsState) {
			state.takingBack, state.notice = sidecarTeamProjectsWith(state.takingBack, key, true), nil
		})
		self.send(func(ctx context.Context) error { return self.source.takeBack(ctx, requestId) }, func(errorId string) {
			self.change(func(state *sidecarTeamProjectsState) {
				state.takingBack, state.notice = sidecarTeamProjectsWith(state.takingBack, key, false), notice.with(errorId)
			})
		})
	})
}

// Opens the access part of one repository's page, by its id and the name that
// the page has for it; "" to leave it.
func (self *SidecarTeamProjectsViewController) OpenPage(key string, name string) {
	self.do(func() {
		state := self.current()
		if state.pageId == key && state.pageName == name {
			return
		}
		self.change(func(state *sidecarTeamProjectsState) {
			if state.pageId != key {
				state.page, state.pageRead, state.endId, state.endKey, state.notice = nil, false, 0, "", nil
			}
			state.pageId, state.pageName = key, name
		})
		if key != "" && state.pageId != key {
			self.reader.drop()
			self.reader.ask(false)
		}
	})
}

// Shows the repository that is open to the Team, whose people can ask for
// access then, or takes it out of what they see. Who has access keeps it.
func (self *SidecarTeamProjectsViewController) SetShown(shown bool) {
	self.do(func() {
		state := self.current()
		key, name := state.pageId, state.pageName
		if state.page == nil || !state.page.admin || !state.page.offered || state.page.shown == shown || state.changing[key] || shown && strings.TrimSpace(name) == "" {
			return
		}
		actId := SidecarTeamProjectActHide
		if shown {
			actId = SidecarTeamProjectActShow
		}
		notice := &SidecarTeamProjectNotice{ActId: actId, Name: name}
		self.change(func(state *sidecarTeamProjectsState) {
			state.changing, state.notice = sidecarTeamProjectsWith(state.changing, key, true), nil
		})
		self.send(func(ctx context.Context) error { return self.source.setShown(ctx, key, name, shown) }, func(errorId string) {
			self.change(func(state *sidecarTeamProjectsState) {
				state.changing, state.notice = sidecarTeamProjectsWith(state.changing, key, false), notice.with(errorId)
			})
		})
	})
}

// Asks before the access of accessKey ends.
func (self *SidecarTeamProjectsViewController) AskEnd(accessKey string) {
	self.do(func() {
		state := self.current()
		if state.accessOf(accessKey) == nil || state.ending[accessKey] {
			return
		}
		self.idCount += 1
		self.change(func(state *sidecarTeamProjectsState) {
			state.endId, state.endKey, state.notice = self.idCount, accessKey, nil
		})
	})
}

// Leaves the question with nothing done.
func (self *SidecarTeamProjectsViewController) CancelEnd() {
	self.do(func() {
		self.change(func(state *sidecarTeamProjectsState) { state.endId, state.endKey = 0, "" })
	})
}

// Ends the access that the question of endId is about.
func (self *SidecarTeamProjectsViewController) ConfirmEnd(endId int64) {
	self.do(func() {
		state := self.current()
		access := state.accessOf(state.endKey)
		if endId == 0 || state.endId != endId || access == nil || state.ending[access.Key] {
			return
		}
		key, accessKey := state.pageId, access.Key
		notice := &SidecarTeamProjectNotice{ActId: SidecarTeamProjectActEnd, Name: state.pageName, PersonName: access.PersonName, accessKey: accessKey}
		self.change(func(state *sidecarTeamProjectsState) {
			state.endId, state.endKey = 0, ""
			state.ending = sidecarTeamProjectsWith(state.ending, accessKey, true)
		})
		self.send(func(ctx context.Context) error { return self.source.endAccess(ctx, key, accessKey) }, func(errorId string) {
			self.change(func(state *sidecarTeamProjectsState) {
				state.ending, state.notice = sidecarTeamProjectsWith(state.ending, accessKey, false), notice.with(errorId)
			})
		})
	})
}

func (self *SidecarTeamProjectsViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarTeamProjectsState) { state.notice = nil })
	})
}

// Sends the person's act after those before it, then runs done with what came of
// it and reads the projects again: a read that began before may miss it.
func (self *SidecarTeamProjectsViewController) send(act func(ctx context.Context) error, done func(errorId string)) {
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, act(ctx)
	}, func(_ struct{}, err error) {
		if errors.Is(err, errSidecarViewLeft) {
			return
		}
		done(sidecarTeamProjectErrorIdOf(err))
		if !self.stopped {
			self.reader.drop()
			self.reader.ask(false)
		}
	})
}

func (self *SidecarTeamProjectsViewController) noticeOf(actId string, repoId string) *SidecarTeamProjectNotice {
	notice := &SidecarTeamProjectNotice{ActId: actId}
	if project := self.current().projectOf(repoId); project != nil {
		notice.Name, notice.PersonName, notice.AnsweredOnName = project.name, project.personName, project.deviceName
	}
	return notice
}

func (self *SidecarTeamProjectNotice) with(errorId string) *SidecarTeamProjectNotice {
	notice := *self
	notice.ErrorId = errorId
	return &notice
}

// running with key in it or not, as another map: a state's own is never written.
func sidecarTeamProjectsWith(running map[string]bool, key string, runs bool) map[string]bool {
	next := map[string]bool{}
	for other := range running {
		next[other] = true
	}
	delete(next, key)
	if runs {
		next[key] = true
	}
	return next
}

// The projects as they are now, never nil.
func (self *SidecarTeamProjectsViewController) GetSnapshot() *SidecarTeamProjectsSnapshot {
	state, version, _ := self.since(0)
	return state.snapshot(version, self.now())
}

func (self *sidecarTeamProjectsState) snapshot(version int64, now time.Time) *SidecarTeamProjectsSnapshot {
	snapshot := &SidecarTeamProjectsSnapshot{
		Version:      version,
		Read:         self.read.snapshot(),
		ProjectCount: int64(len(self.projects)),
		SizeId:       sidecarSizeOf(len(self.projects)),
		Query:        self.query,
		MemberId:     self.memberId,
		Projects:     NewSidecarTeamProjectList(),
		Ask:          self.askSnapshot(now),
		Page:         self.pageSnapshot(),
	}
	words := strings.Fields(strings.ToLower(self.query))
	for _, project := range self.projects {
		text := strings.ToLower(project.name + "\n" + project.description + "\n" + project.personName)
		if self.memberId != "" && project.memberId != self.memberId ||
			slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) }) {
			continue
		}
		snapshot.MatchCount += 1
		if snapshot.MatchCount <= int64(self.shown) {
			snapshot.Projects.Add(project.row(self.takingBack, now))
		}
	}
	snapshot.MoreProjects = int64(self.shown) < snapshot.MatchCount
	if self.notice != nil {
		notice := *self.notice
		snapshot.Notice = &notice
	}
	return snapshot
}

// nil for none.
func (self *sidecarTeamProjectsState) askSnapshot(now time.Time) *SidecarTeamProjectAsk {
	if self.ask == nil {
		return nil
	}
	project := self.projectOf(self.ask.asking.repoId)
	ask := &SidecarTeamProjectAsk{
		Id: self.ask.id, StateId: SidecarTeamStepEdit, AccessIds: NewStringList(), AccessId: self.ask.asking.accessId,
		HourChoices: NewInt64List(), Hours: self.ask.asking.hours, Reason: self.ask.asking.reason,
		ReasonMaxByteCount: sidecarTeamProjectReasonByteCount,
		ReasonTooLong:      sidecarTeamProjectReasonByteCount < len(strings.TrimSpace(self.ask.asking.reason)),
		CanSend:            self.ask.canSend(project, now), ErrorId: self.ask.errorId,
	}
	ask.HourChoices.addAll(sidecarAccessHours...)
	switch {
	case self.ask.sending:
		ask.StateId = SidecarTeamStepSending
	case self.ask.errorId != "":
		ask.StateId = SidecarTeamStepFailed
	}
	if project != nil {
		ask.Project = project.row(self.takingBack, now)
		ask.AccessIds.addAll(project.offers(now)...)
		ask.Replaces, ask.ReplacesUntilMillis = project.named, project.untilMillis
	}
	return ask
}

// nil for none.
func (self *sidecarTeamProjectsState) pageSnapshot() *SidecarTeamProjectPage {
	if self.pageId == "" {
		return nil
	}
	page := &SidecarTeamProjectPage{Key: self.pageId, ReadId: SidecarReadContent, Access: NewSidecarTeamProjectAccessList(), IsChanging: self.changing[self.pageId]}
	switch {
	case self.read.hidden != "":
		page.ReadId = self.read.hidden
	case self.page == nil && self.pageRead:
		page.ReadId = SidecarReadUnavailable
	case self.page == nil:
		page.ReadId = self.read.snapshot().State
		if page.ReadId == SidecarReadContent || page.ReadId == SidecarReadEmpty {
			// the list was read, and this repository not yet
			page.ReadId = SidecarReadLoading
		}
	default:
		page.CanManage, page.Shown, page.AnsweredOnName = self.page.admin, self.page.shown, self.page.deviceName
		page.CanShow = self.page.admin && self.page.offered
		for _, access := range self.page.access {
			page.Access.Add(access.copied(self.ending))
		}
		if access := self.accessOf(self.endKey); access != nil {
			page.End = &SidecarTeamProjectEnd{Id: self.endId, Access: access.copied(self.ending)}
		}
	}
	return page
}

// A value of its own for an app, which could write to it.
func (self *SidecarTeamProjectAccess) copied(ending map[string]bool) *SidecarTeamProjectAccess {
	copied := *self
	copied.IsEnding = ending[self.Key]
	return &copied
}
