//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_team_agents_view_controller.go -- the sessions that people show to
// their team (owner decisions 1490, 1513, 1516 and 1517), grouped by the harness
// and the device they are on, with the person's own access and request on each,
// the sheet that asks for one, and a teammate's session while the person uses it.
// The same controller is the "Access" part of an own session's page: whether the
// Team sees it, who has access, ending one person's, and the answers that wait
// for the person's word. Code says agent where a person reads session: one of
// these is a whole session, its helpers with it.
//
//   - Asking gives nothing. Whose session it is answers, on the device it is on,
//     where the request waits in Pending approvals. An agent can neither ask here
//     nor answer, nor use what a person was given.
//   - Every access ends, and one that gives tasks has a spending limit.
//   - What a session answered a teammate goes to them only once its person sent
//     it, and what is sent is to the letter what they read here.
//   - A task is sent once. Where no answer came to its sending, nothing sends it
//     again but the person.
//   - A name, a reason, a task and an answer are what people and agents wrote:
//     shown as text, never followed.

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// What a session is to the person (SidecarTeamAgent.StateId): as
// SidecarTeamProject*.
const (
	SidecarTeamAgentNone     = SidecarTeamProjectNone
	SidecarTeamAgentWaiting  = SidecarTeamProjectWaiting
	SidecarTeamAgentApproved = SidecarTeamProjectApproved
	SidecarTeamAgentAllowed  = SidecarTeamProjectAllowed
	SidecarTeamAgentDenied   = SidecarTeamProjectDenied
	SidecarTeamAgentExpired  = SidecarTeamProjectExpired
	SidecarTeamAgentEnded    = SidecarTeamProjectEnded
	SidecarTeamAgentOwn      = SidecarTeamProjectOwn
)

// What a person may do with a teammate's session (LevelId).
const (
	// see whether it works or waits
	SidecarAgentLevelLook = "look"
	// also give it tasks and stop it, up to a spending limit
	SidecarAgentLevelPrompt = "prompt"
)

// What a session does now (SidecarTeamAgent.WorkId).
const (
	SidecarAgentWorkWorks = "works"
	SidecarAgentWorkWaits = "waits"
	// its device doesn't answer
	SidecarAgentWorkAway = "away"
)

// What a teammate's session does while it is open (SidecarTeamAgentUse.StateId).
const (
	SidecarAgentUseLoading = "loading"
	SidecarAgentUseWorks   = "works"
	SidecarAgentUseWaits   = "waits"
	SidecarAgentUseAway    = "away"
	// the access is over
	SidecarAgentUseEnded = "ended"
)

// Why a session did nothing more for the person (SidecarTeamAgentUse.HeldId).
const (
	SidecarAgentHeldLimit = "limit"
	SidecarAgentHeldEnded = "ended"
	SidecarAgentHeldModel = "model"
	SidecarAgentHeldTool  = "tool"
)

// What came of the newest task (SidecarTeamAgentAnswer.StateId).
const (
	SidecarAgentAnswerWorking = "working"
	// whose session it is reads the answer before it goes out
	SidecarAgentAnswerWaiting = "waiting"
	SidecarAgentAnswerSent    = "sent"
	SidecarAgentAnswerNotSent = "not_sent"
	// the session ended without one
	SidecarAgentAnswerNone = "none"
)

// Why an answer can't be sent (SidecarTeamAgentWaitingAnswer.BlockedId).
const (
	SidecarAgentBlockedLong  = "long"
	SidecarAgentBlockedEnded = "ended"
)

// Why the team can't ask at all (SidecarTeamAgentsSnapshot.RulesId).
const SidecarTeamAgentRulesClosed = "closed"

// Why a session can't be shown to the team (SidecarTeamAgentPage.ShowReasonId).
const (
	// the team's rules don't allow asking for sessions
	SidecarAgentShowClosed = "closed"
)

// Why an act did nothing (an ErrorId here), beside the SidecarTeamProjectError*
// values.
const (
	// the team's rules don't allow it
	SidecarTeamAgentErrorRules = "rules"
	// the session takes no further task now
	SidecarTeamAgentErrorBusy = "busy"
	// the person was given less than this needs
	SidecarTeamAgentErrorLevel = "level"
)

// What the person did (SidecarTeamAgentNotice.ActId).
const (
	SidecarTeamAgentActAsk        = "ask"
	SidecarTeamAgentActTakeBack   = "take_back"
	SidecarTeamAgentActShow       = "show"
	SidecarTeamAgentActHide       = "hide"
	SidecarTeamAgentActEnd        = "end"
	SidecarTeamAgentActGiveUp     = "give_up"
	SidecarTeamAgentActTask       = "task"
	SidecarTeamAgentActStop       = "stop"
	SidecarTeamAgentActAnswerSend = "answer_send"
	SidecarTeamAgentActAnswerKeep = "answer_keep"
)

// The spending limits to choose from, in whole dollars, and the one chosen until
// the person picks another. The least has room for one long answer of a costly model.
var sidecarAgentLimits = []int64{5, 10, 25, 50, 100}

const sidecarAgentLimitUsd = 10

// One session of the Team's.
type SidecarTeamAgent struct {
	Key string `json:"key"`
	// the session's own id
	AgentId string `json:"agent_id"`
	// an own one's page is opened by it (OpenPage)
	Name string `json:"name"`
	// rows with the same one stand together, under one heading of HarnessName and
	// DeviceName; each "" where it isn't known
	GroupKey    string `json:"group_key"`
	HarnessName string `json:"harness_name"`
	DeviceName  string `json:"device_name"`
	// it is in another maker's harness: what somebody else asks for is worked on in
	// a copy of it, by our own
	IsCopied bool `json:"is_copied"`
	// whose it is: the address, "" where the network has none
	MemberId   string `json:"member_id"`
	PersonName string `json:"person_name"`
	// a SidecarTeamAgent* value
	StateId string `json:"state_id"`
	// what the person may do there now, also while a request for more waits; else
	// what they ask for: a SidecarAgentLevel* value, "" for nothing
	LevelId string `json:"level_id"`
	// when that ends, in unix milliseconds, and at the prompt level the most it may
	// cost, in dollars
	UntilMillis int64  `json:"until_millis"`
	LimitText   string `json:"limit_text"`
	// waiting: until when the person whose it is can answer
	AnswerUntilMillis int64 `json:"answer_until_millis"`
	// a SidecarAgentWork* value, "" for one that the person has no access to
	WorkId string `json:"work_id"`
	// asking is offered. Closed: the session takes no requests
	CanAsk bool `json:"can_ask"`
	Closed bool `json:"closed"`
	// their request can be taken back, on this device; and that runs now
	CanTakeBack  bool `json:"can_take_back"`
	IsTakingBack bool `json:"is_taking_back"`
	// it can be used (OpenUse)
	CanOpen bool `json:"can_open"`
}

// The sheet that asks for one session.
type SidecarTeamAgentAsk struct {
	// this opening's own, which the sheet's calls name
	Id    int64             `json:"id"`
	Agent *SidecarTeamAgent `json:"agent"`
	// SidecarTeamStep* edit, sending or failed; once it is sent the sheet is gone
	StateId string `json:"state_id"`
	// what can be asked for, and what is: SidecarAgentLevel* values
	LevelIds *StringList `json:"level_ids"`
	LevelId  string      `json:"level_id"`
	// for how long, in hours
	HourChoices *Int64List `json:"hour_choices"`
	Hours       int64      `json:"hours"`
	// the most it may cost, in whole dollars; no choices at the look level
	LimitChoices       *Int64List `json:"limit_choices"`
	LimitUsd           int64      `json:"limit_usd"`
	Reason             string     `json:"reason"`
	ReasonMaxByteCount int64      `json:"reason_max_byte_count"`
	ReasonTooLong      bool       `json:"reason_too_long"`
	CanSend            bool       `json:"can_send"`
	// the person has access already, which a yes replaces: until when
	Replaces            bool   `json:"replaces"`
	ReplacesUntilMillis int64  `json:"replaces_until_millis"`
	ErrorId             string `json:"error_id"`
}

// A teammate's session that is open.
type SidecarTeamAgentUse struct {
	// this opening's own, which its calls name
	Id    int64             `json:"id"`
	Agent *SidecarTeamAgent `json:"agent"`
	// a SidecarAgentUse* value
	StateId string `json:"state_id"`
	// a task can be sent, and the session stopped; and that runs now
	CanSend    bool `json:"can_send"`
	CanStop    bool `json:"can_stop"`
	IsSending  bool `json:"is_sending"`
	IsStopping bool `json:"is_stopping"`
	// how many tasks were taken since it was opened: once it grows the field is
	// emptied, and not before
	SentCount int64 `json:"sent_count"`
	// a SidecarAgentHeld* value, "" for nothing
	HeldId string `json:"held_id"`
	// of the newest task, nil before the first
	Answer *SidecarTeamAgentAnswer `json:"answer"`
}

// What came of a task.
type SidecarTeamAgentAnswer struct {
	// a SidecarAgentAnswer* value
	StateId string `json:"state_id"`
	// of one that was sent, whole. Another person's agent wrote it: text alone
	Text string `json:"text"`
}

// One person's access to the own session that is open.
type SidecarTeamAgentAccess struct {
	Key        string `json:"key"`
	MemberId   string `json:"member_id"`
	PersonName string `json:"person_name"`
	// the device it is for
	DeviceName string `json:"device_name"`
	// a SidecarAgentLevel* value
	LevelId     string `json:"level_id"`
	UntilMillis int64  `json:"until_millis"`
	// at the prompt level: what their work cost so far, and the most it may, in dollars
	SpentText string `json:"spent_text"`
	LimitText string `json:"limit_text"`
	// the session works for them now
	IsWorking bool `json:"is_working"`
	IsEnding  bool `json:"is_ending"`
}

// What an own session answered a teammate, which waits for the person's word.
type SidecarTeamAgentWaitingAnswer struct {
	// of this very text: once the session adds to it, SendAnswer with the earlier
	// Id sends nothing
	Id        string `json:"id"`
	AgentName string `json:"agent_name"`
	// who asked; their device where the network has no address
	PersonName string `json:"person_name"`
	// what they asked, and the whole answer: what is sent is this, to the letter
	TaskText string `json:"task_text"`
	Text     string `json:"text"`
	// until when it can be sent; after it, it counts as not sent
	UntilMillis int64 `json:"until_millis"`
	CanSend     bool  `json:"can_send"`
	IsSending   bool  `json:"is_sending"`
	IsKeeping   bool  `json:"is_keeping"`
	// a SidecarAgentBlocked* value, "" for one that can be sent
	BlockedId string `json:"blocked_id"`
	// the answer whatever its text, and the text's own, as the source names them
	answerId string
	digest   string
}

// The own session whose page is open.
type SidecarTeamAgentPage struct {
	// as OpenPage was given it
	Name string `json:"name"`
	// "" until it was read, and for one on another device that isn't known here
	AgentId     string `json:"agent_id"`
	HarnessName string `json:"harness_name"`
	// a SidecarRead* value: loading until it was read, unavailable where there is
	// nothing to say of sharing it
	ReadId string `json:"read_id"`
	// it is on this device: it can be shown, access can be ended and answers sent.
	// Else AnsweredOnName says where
	CanManage      bool   `json:"can_manage"`
	AnsweredOnName string `json:"answered_on_name"`
	// the Team sees it and can ask, whether that can be changed here and, where it
	// can't, why (SidecarAgentShow*, "" for nothing to say), and whether a change of
	// it runs now
	Shown        bool   `json:"shown"`
	CanShow      bool   `json:"can_show"`
	ShowReasonId string `json:"show_reason_id"`
	IsChanging   bool   `json:"is_changing"`
	// the session is in another maker's harness: what a teammate asks for is worked
	// on in a copy of it, by our own
	IsCopied bool `json:"is_copied"`
	// for such a one, on its own device alone: the folder whose tracked files a copy
	// gets, "" where none is known and no file is copied. Its person reads which it is
	// before they show the session
	Folder string `json:"folder"`
	// while such a one is shown: how many files the copy got, and how many were left
	// out: too large, too many or with a secret that this device knows
	CopiedFileCount  int64 `json:"copied_file_count"`
	LeftOutFileCount int64 `json:"left_out_file_count"`
	// for CanManage alone
	Access  *SidecarTeamAgentAccessList        `json:"access"`
	Answers *SidecarTeamAgentWaitingAnswerList `json:"answers"`
}

// The question before access ends: a teammate's to the session whose page is
// open, or the person's own.
type SidecarTeamAgentEnd struct {
	// names the question for its confirmation
	Id int64 `json:"id"`
	// whose access; for the person's own, whose session it is
	PersonName string `json:"person_name"`
	DeviceName string `json:"device_name"`
	// the person gives their own access up
	IsOwnAccess bool `json:"is_own_access"`
}

// What came of the person's last act, until it is dismissed or the next one. A
// task that was taken and a session that stopped have none: the page shows them.
type SidecarTeamAgentNotice struct {
	// a SidecarTeamAgentAct* value
	ActId string `json:"act_id"`
	// "" where it was done, else a SidecarTeamAgentError* or SidecarTeamProjectError* value
	ErrorId string `json:"error_id"`
	// the session's name, and the other person's
	Name       string `json:"name"`
	PersonName string `json:"person_name"`
	// the device where a request is answered
	AnsweredOnName string `json:"answered_on_name"`
	// the access that it ended, and the session it is of
	accessKey string
	pageName  string
	useKey    string
}

type SidecarTeamAgentList struct {
	exportedList[*SidecarTeamAgent]
}

func NewSidecarTeamAgentList() *SidecarTeamAgentList {
	return &SidecarTeamAgentList{exportedList: *newExportedList[*SidecarTeamAgent]()}
}

type SidecarTeamAgentAccessList struct {
	exportedList[*SidecarTeamAgentAccess]
}

func NewSidecarTeamAgentAccessList() *SidecarTeamAgentAccessList {
	return &SidecarTeamAgentAccessList{exportedList: *newExportedList[*SidecarTeamAgentAccess]()}
}

type SidecarTeamAgentWaitingAnswerList struct {
	exportedList[*SidecarTeamAgentWaitingAnswer]
}

func NewSidecarTeamAgentWaitingAnswerList() *SidecarTeamAgentWaitingAnswerList {
	return &SidecarTeamAgentWaitingAnswerList{exportedList: *newExportedList[*SidecarTeamAgentWaitingAnswer]()}
}

// The sessions as they are now.
type SidecarTeamAgentsSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// all of them, those that match what is searched, and the size of the list (SidecarSize*)
	AgentCount int64  `json:"agent_count"`
	MatchCount int64  `json:"match_count"`
	SizeId     string `json:"size_id"`
	Query      string `json:"query"`
	// one person's sessions alone, "" for everybody's
	MemberId string `json:"member_id"`
	// SidecarTeamAgentRulesClosed where the team's rules don't allow asking, else
	// ""; and whether this person may change them
	RulesId        string `json:"rules_id"`
	CanChangeRules bool   `json:"can_change_rules"`
	// by whose they are and the harness they are in, the person's own last
	Agents     *SidecarTeamAgentList `json:"agents"`
	MoreAgents bool                  `json:"more_agents"`
	// nil for none
	Ask    *SidecarTeamAgentAsk    `json:"ask"`
	Use    *SidecarTeamAgentUse    `json:"use"`
	Page   *SidecarTeamAgentPage   `json:"page"`
	End    *SidecarTeamAgentEnd    `json:"end"`
	Notice *SidecarTeamAgentNotice `json:"notice"`
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamAgentsListener interface {
	TeamAgentsChanged()
}

type sidecarTeamAgentsSettings struct {
	View *sidecarViewSettings
	// How many sessions each LoadMore shows.
	PageCount int
	// The time that a request asks for until the person picks another.
	AskHours int64
}

func defaultSidecarTeamAgentsSettings() *sidecarTeamAgentsSettings {
	return &sidecarTeamAgentsSettings{
		View:      defaultSidecarViewSettings(),
		PageCount: sidecarSizeMediumCount,
		// a request ends with the time it asks for, so an hour would leave an hour for the answer
		AskHours: 24,
	}
}

// What somebody was given of a session. Immutable.
type sidecarTeamAgentGiven struct {
	// names the access where it ends
	key          string
	levelId      string
	untilMillis  int64
	limitNanoUsd int64
}

// A session as its source has it. Immutable.
type sidecarTeamAgentFact struct {
	key         string
	agentId     string
	name        string
	deviceId    string
	harnessName string
	copied      bool
	deviceName  string
	memberId    string
	personName  string
	own         bool
	open        bool
	// what the person was given of it, nil for nothing, and then what it does
	given   *sidecarTeamAgentGiven
	workId  string
	request *sidecarTeamAgentRequest
}

// The person's newest request for a session. Immutable.
type sidecarTeamAgentRequest struct {
	id string
	// pending, approved, denied or expired
	state string
	// when the person asked
	atMillis          int64
	levelId           string
	limitNanoUsd      int64
	answerUntilMillis int64
	accessUntilMillis int64
	landing           bool
	mine              bool
}

// An own session as its source has it. Immutable.
type sidecarTeamAgentPageFact struct {
	name        string
	agentId     string
	harnessName string
	here        bool
	deviceName  string
	offered     bool
	shown       bool
	// what is worked on for others is a copy of it, whose files it gets, and what that got
	copied       bool
	folder       string
	copiedCount  int64
	leftOutCount int64
	// its harness doesn't have it open now: who has access and what waits stand all the same
	notOpen bool
	access  []*SidecarTeamAgentAccess
	answers []*SidecarTeamAgentWaitingAnswer
}

type sidecarTeamAgentsReading struct {
	agents         []*sidecarTeamAgentFact
	closed         bool
	canChangeRules bool
	// the own session that is open, nil where there is nothing to say of it
	page *sidecarTeamAgentPageFact
}

// A teammate's session as its device answers. Immutable.
type sidecarTeamAgentUseFact struct {
	// a SidecarAgentUse* value
	stateId string
	heldId  string
	canSend bool
	canStop bool
	answer  *SidecarTeamAgentAnswer
}

// What the person asks for.
type sidecarTeamAgentAsking struct {
	key      string
	levelId  string
	hours    int64
	limitUsd int64
	reason   string
}

// use's error, and in task's and stop's, where the person was asked for this computer's unlock before a session's device is
// reached, and didn't give it. Only they themselves have it asked again.
var errSidecarTeamAgentNotOpened = errors.New("the way to the session's device was not opened")

// Where the sessions are. Safe for concurrent use. An act's error is told with sidecarTeamProjectError.
type sidecarTeamAgentsSource interface {
	// calls changed, on any goroutine, for what may have changed the list
	follow(changed func()) Sub
	// calls due as often as an open session is asked again
	followUse(due func()) Sub
	// everything that is shown, and the own session of pageName where that is not ""
	read(ctx context.Context, pageName string) (*sidecarTeamAgentsReading, error)
	// a teammate's session that the person was given, asked of its device; errSidecarTeamAgentNotOpened
	use(ctx context.Context, key string) (*sidecarTeamAgentUseFact, error)
	// the person's own acts, each confirmed on the screen
	ask(ctx context.Context, asking sidecarTeamAgentAsking) error
	takeBack(ctx context.Context, requestId string) error
	task(ctx context.Context, key string, text string) error
	stop(ctx context.Context, key string) error
	setShown(ctx context.Context, agentId string, shown bool) error
	// ends an access by its key, the person's own too
	end(ctx context.Context, accessKey string) error
	// sends the answer that digest names the text of, or keeps it
	answer(ctx context.Context, answerId string, digest string, send bool) error
}

// The sheet in the state. Immutable.
type sidecarTeamAgentAsk struct {
	id      int64
	asking  sidecarTeamAgentAsking
	sending bool
	errorId string
}

// The teammate's session that is open, in the state. Immutable.
type sidecarTeamAgentUse struct {
	id  int64
	key string
	// the session as the list last had it: it can leave the list while it is open
	agent *sidecarTeamAgentFact
	// nil until its device answered
	fact      *sidecarTeamAgentUseFact
	sending   bool
	stopping  bool
	sentCount int64
	// the person didn't open the way to its device, so nothing but their Retry asks for it again
	notOpened bool
}

// The question before access ends, in the state. Immutable.
type sidecarTeamAgentEnd struct {
	id        int64
	accessKey string
	// the teammate's session that the person gives up, "" for ending a teammate's access
	useKey     string
	name       string
	personName string
	deviceName string
}

type sidecarTeamAgentsState struct {
	read           sidecarRead
	agents         []*sidecarTeamAgentFact
	closed         bool
	canChangeRules bool
	page           *sidecarTeamAgentPageFact
	pageName       string
	pageRead       bool

	query    string
	memberId string
	shown    int

	ask     *sidecarTeamAgentAsk
	use     *sidecarTeamAgentUse
	useRead sidecarRead
	end     *sidecarTeamAgentEnd
	// what runs, by the session's key or id, the access's key and the answer's id
	takingBack map[string]bool
	changing   map[string]bool
	ending     map[string]bool
	sending    map[string]bool
	keeping    map[string]bool
	notice     *SidecarTeamAgentNotice
}

// The controller. Safe for concurrent use.
type SidecarTeamAgentsViewController struct {
	*sidecarView[sidecarTeamAgentsState]
	source   sidecarTeamAgentsSource
	settings *sidecarTeamAgentsSettings
	now      func() time.Time

	// the rest is the view's goroutine's
	news      sidecarViewPace
	useNews   sidecarViewPace
	reader    sidecarReader[sidecarTeamAgentsState, *sidecarTeamAgentsReading]
	useReader sidecarReader[sidecarTeamAgentsState, *sidecarTeamAgentUseFact]
	sends     sidecarViewSends
	// a stop doesn't wait for a task whose sending gets no answer
	stops sidecarViewSends
	// the ids given to sheets, pages and questions so far
	idCount int64
}

func newSidecarTeamAgentsViewController(
	ownerCtx context.Context,
	source sidecarTeamAgentsSource,
	member sidecarViewMember,
	settings *sidecarTeamAgentsSettings,
) *SidecarTeamAgentsViewController {
	self := &SidecarTeamAgentsViewController{source: source, settings: settings, now: time.Now}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarTeamAgentsState{shown: settings.PageCount}, sidecarViewHooks[sidecarTeamAgentsState]{
		member: member,
		left: func(state *sidecarTeamAgentsState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: func() {
			sidecarViewFollow(self.sidecarView, &self.news, source.follow, func() { self.reader.ask(false) })
			sidecarViewFollow(self.sidecarView, &self.useNews, source.followUse, self.readUse)
			self.reader.ask(false)
			self.readUse()
		},
		stop: func() {
			self.reader.drop()
			self.useReader.drop()
		},
		forget: func(state *sidecarTeamAgentsState) {
			// a question isn't answered by whoever opens the page next
			state.end = nil
			if state.read.hidden != "" {
				state.agents, state.closed, state.canChangeRules, state.page, state.pageRead = nil, false, false, nil, false
				state.ask, state.use, state.useRead, state.notice = nil, nil, sidecarRead{}, nil
			}
		},
	})
	self.reader = sidecarReader[sidecarTeamAgentsState, *sidecarTeamAgentsReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamAgentsState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarTeamAgentsReading, error) {
			return source.read(ctx, self.current().pageName)
		},
		set: self.set,
	}
	self.useReader = sidecarReader[sidecarTeamAgentsState, *sidecarTeamAgentUseFact]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamAgentsState) *sidecarRead { return &state.useRead },
		read: func(ctx context.Context) (*sidecarTeamAgentUseFact, error) {
			use := self.current().use
			if use == nil {
				return nil, errSidecarViewUnavailable
			}
			return source.use(ctx, use.key)
		},
		set:  self.setUse,
		done: self.useAsked,
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarTeamAgentsViewController) AddListener(listener SidecarTeamAgentsListener) Sub {
	return self.listen(listener.TeamAgentsChanged)
}

// Notes whether the way to the open session's device was refused. For the view's goroutine.
func (self *SidecarTeamAgentsViewController) useAsked(err error) {
	notOpened := errors.Is(err, errSidecarTeamAgentNotOpened)
	if notOpened {
		// the person just said no, so what came due meanwhile doesn't ask them again
		self.useReader.askNext = false
	}
	if use := self.current().use; use != nil && use.notOpened != notOpened {
		self.changeUse(use.id, func(_ *sidecarTeamAgentsState, use *sidecarTeamAgentUse) { use.notOpened = notOpened })
	}
}

// Asks the open session's device again. For the view's goroutine.
func (self *SidecarTeamAgentsViewController) readUse() {
	if use := self.current().use; use != nil && !use.over(self.now()) && !use.notOpened {
		self.useReader.ask(false)
	}
}

// Sets an answer in state. For the state's change.
func (self *SidecarTeamAgentsViewController) set(state *sidecarTeamAgentsState, reading *sidecarTeamAgentsReading) (empty bool) {
	now := self.now()
	state.closed, state.canChangeRules = reading.closed, reading.canChangeRules
	state.agents = slices.Clone(reading.agents)
	slices.SortStableFunc(state.agents, func(a *sidecarTeamAgentFact, b *sidecarTeamAgentFact) int {
		if a.own != b.own {
			if a.own {
				return 1
			}
			return -1
		}
		return cmp.Or(
			strings.Compare(strings.ToLower(a.personName), strings.ToLower(b.personName)), strings.Compare(a.memberId, b.memberId),
			strings.Compare(strings.ToLower(a.deviceName), strings.ToLower(b.deviceName)), strings.Compare(a.deviceId, b.deviceId),
			strings.Compare(strings.ToLower(a.harnessName), strings.ToLower(b.harnessName)), strings.Compare(a.harnessName, b.harnessName),
			strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)), strings.Compare(a.key, b.key),
		)
	})
	state.page, state.pageRead = nil, state.pageName != ""
	if reading.page != nil && reading.page.name == state.pageName {
		state.page = reading.page
	}
	if use := state.use; use != nil {
		next := *use
		if agent := state.agentOf(use.key); agent != nil {
			next.agent = agent
		} else {
			// neither shown nor given any more
			gone := *use.agent
			gone.open, gone.given = false, nil
			next.agent = &gone
		}
		state.use = &next
	}
	if end := state.end; end != nil && !state.stands(end) {
		state.end = nil
	}
	if notice := state.notice; notice != nil && notice.ErrorId == SidecarTeamProjectErrorUnsure && notice.accessKey != "" && state.ended(notice) {
		// no answer came, and it did end
		state.notice = notice.with("")
	}
	if ask := state.ask; ask != nil && !ask.sending {
		if agent := state.agentOf(ask.asking.key); agent == nil {
			gone := *ask
			gone.errorId = SidecarTeamProjectErrorGone
			state.ask = &gone
		} else if offers := agent.offers(state.closed, now); len(offers) != 0 && !slices.Contains(offers, ask.asking.levelId) {
			// what was chosen can't be asked for any more: the least that can is
			less := *ask
			less.asking.levelId = offers[0]
			state.ask = &less
		}
	}
	return len(state.agents) == 0
}

// Whether what end asks about is there still.
func (self *sidecarTeamAgentsState) stands(end *sidecarTeamAgentEnd) bool {
	if end.useKey == "" {
		return self.accessOf(end.accessKey) != nil
	}
	agent := self.knownOf(end.useKey)
	return agent != nil && agent.given != nil && agent.given.key == end.accessKey
}

// Whether the access that notice is of is gone, as far as what was read says.
func (self *sidecarTeamAgentsState) ended(notice *SidecarTeamAgentNotice) bool {
	if notice.useKey != "" {
		agent := self.knownOf(notice.useKey)
		return agent == nil || agent.given == nil || agent.given.key != notice.accessKey
	}
	return self.page != nil && self.page.here && self.page.name == notice.pageName && self.accessOf(notice.accessKey) == nil
}

// Sets what the open session's device answered. For the state's change.
func (self *SidecarTeamAgentsViewController) setUse(state *sidecarTeamAgentsState, fact *sidecarTeamAgentUseFact) (empty bool) {
	if state.use != nil {
		use := *state.use
		use.fact = fact
		state.use = &use
	}
	return false
}

// What the person can ask for there, the least first; none where asking is not
// offered. closed is whether the team's rules allow none. Who has access can ask
// for more, or for as much anew, which replaces it.
func (self *sidecarTeamAgentFact) offers(closed bool, now time.Time) []string {
	state := self.stateId(now)
	if closed || self.own || !self.open || state == SidecarTeamAgentWaiting || state == SidecarTeamAgentApproved {
		return nil
	}
	if state == SidecarTeamAgentAllowed {
		return []string{SidecarAgentLevelPrompt}
	}
	return []string{SidecarAgentLevelLook, SidecarAgentLevelPrompt}
}

// Whether the person's request waits still at now.
func (self *sidecarTeamAgentRequest) waits(now time.Time) bool {
	return self != nil && self.state == sidecarTeamRequestPending && !sidecarTeamProjectOver(self.answerUntilMillis, now) &&
		!sidecarTeamProjectOver(self.accessUntilMillis, now)
}

func (self *sidecarTeamAgentGiven) stands(now time.Time) bool {
	return self != nil && !sidecarTeamProjectOver(self.untilMillis, now)
}

func (self *sidecarTeamAgentFact) stateId(now time.Time) string {
	switch request := self.request; {
	case self.own:
		return SidecarTeamAgentOwn
	case request.waits(now):
		return SidecarTeamAgentWaiting
	case request != nil && request.state == sidecarTeamRequestApproved && request.landing && !sidecarTeamProjectOver(request.accessUntilMillis, now):
		return SidecarTeamAgentApproved
	case self.given.stands(now):
		return SidecarTeamAgentAllowed
	case self.given != nil && (request == nil || request.atMillis <= self.given.untilMillis):
		// a request that was made after it ended says what is newer
		return SidecarTeamAgentEnded
	case request == nil:
		return SidecarTeamAgentNone
	case request.state == sidecarTeamRequestDenied:
		return SidecarTeamAgentDenied
	case request.state == sidecarTeamRequestApproved:
		return SidecarTeamAgentEnded
	case request.state == sidecarTeamRequestExpired || request.state == sidecarTeamRequestPending:
		return SidecarTeamAgentExpired
	}
	return SidecarTeamAgentNone
}

func (self *sidecarTeamAgentFact) row(state *sidecarTeamAgentsState, now time.Time) *SidecarTeamAgent {
	row := &SidecarTeamAgent{
		Key: self.key, AgentId: self.agentId, Name: self.name, GroupKey: self.deviceId + "/" + self.harnessName, HarnessName: self.harnessName,
		DeviceName: self.deviceName, IsCopied: self.copied, MemberId: self.memberId, PersonName: self.personName,
		StateId: self.stateId(now), CanAsk: len(self.offers(state.closed, now)) != 0, Closed: !self.own && !self.open,
		// what stands can be used also while a request for more waits
		CanOpen: !self.own && self.given.stands(now),
	}
	if row.CanOpen {
		row.WorkId = self.workId
	}
	switch {
	case row.CanOpen:
		row.LevelId, row.UntilMillis = self.given.levelId, self.given.untilMillis
		row.LimitText = sidecarTeamAgentLimitText(row.LevelId, self.given.limitNanoUsd)
	case row.StateId == SidecarTeamAgentWaiting, row.StateId == SidecarTeamAgentApproved:
		row.LevelId, row.UntilMillis = self.request.levelId, self.request.accessUntilMillis
		row.LimitText = sidecarTeamAgentLimitText(row.LevelId, self.request.limitNanoUsd)
	}
	if row.StateId == SidecarTeamAgentWaiting {
		row.AnswerUntilMillis = self.request.answerUntilMillis
		row.IsTakingBack = state.takingBack[self.key]
		row.CanTakeBack = self.request.mine && !row.IsTakingBack
	}
	return row
}

// The most that somebody's work may cost, in dollars; "" at the look level.
func sidecarTeamAgentLimitText(levelId string, limitNanoUsd int64) string {
	if levelId != SidecarAgentLevelPrompt {
		return ""
	}
	return sidecarUsdText(limitNanoUsd)
}

// nil for none.
func (self *sidecarTeamAgentsState) agentOf(key string) *sidecarTeamAgentFact {
	i := slices.IndexFunc(self.agents, func(agent *sidecarTeamAgentFact) bool { return agent.key == key })
	if i < 0 {
		return nil
	}
	return self.agents[i]
}

// The session of key in the list, or the one that is open. nil for none.
func (self *sidecarTeamAgentsState) knownOf(key string) *sidecarTeamAgentFact {
	if self.use != nil && self.use.key == key {
		return self.use.agent
	}
	return self.agentOf(key)
}

// nil for none.
func (self *sidecarTeamAgentsState) accessOf(key string) *SidecarTeamAgentAccess {
	if self.page == nil || !self.page.here {
		return nil
	}
	i := slices.IndexFunc(self.page.access, func(access *SidecarTeamAgentAccess) bool { return access.Key == key })
	if i < 0 {
		return nil
	}
	return self.page.access[i]
}

// nil for none.
func (self *sidecarTeamAgentsState) answerOf(id string) *SidecarTeamAgentWaitingAnswer {
	if self.page == nil || !self.page.here {
		return nil
	}
	i := slices.IndexFunc(self.page.answers, func(answer *SidecarTeamAgentWaitingAnswer) bool { return answer.Id == id })
	if i < 0 {
		return nil
	}
	return self.page.answers[i]
}

// Reads the sessions again, and the one that is open: the person's Retry or pull.
func (self *SidecarTeamAgentsViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
		if self.current().use != nil {
			self.useReader.ask(true)
		}
	})
}

// Shows those that have every word of query in their name, their harness, their
// device or whose they are, "" for all.
func (self *SidecarTeamAgentsViewController) SetQuery(query string) {
	self.do(func() {
		self.change(func(state *sidecarTeamAgentsState) {
			if state.query != query {
				state.query, state.shown = query, self.settings.PageCount
			}
		})
	})
}

// Shows one person's sessions alone, "" for everybody's.
func (self *SidecarTeamAgentsViewController) SetMember(memberId string) {
	self.do(func() {
		self.change(func(state *sidecarTeamAgentsState) {
			if state.memberId != memberId {
				state.memberId, state.shown = memberId, self.settings.PageCount
			}
		})
	})
}

func (self *SidecarTeamAgentsViewController) LoadMore() {
	self.do(func() {
		self.change(func(state *sidecarTeamAgentsState) {
			if state.shown < len(state.agents) {
				state.shown += self.settings.PageCount
			}
		})
	})
}

// Opens the sheet that asks for the session of key. Nothing where asking is not offered.
func (self *SidecarTeamAgentsViewController) StartAsk(key string) {
	self.do(func() {
		state := self.current()
		agent := state.agentOf(key)
		if agent == nil || state.ask != nil && state.ask.sending {
			return
		}
		offers := agent.offers(state.closed, self.now())
		if len(offers) == 0 {
			return
		}
		self.idCount += 1
		ask := &sidecarTeamAgentAsk{id: self.idCount, asking: sidecarTeamAgentAsking{
			key: key, levelId: offers[0], hours: self.settings.AskHours, limitUsd: sidecarAgentLimitUsd,
		}}
		self.change(func(state *sidecarTeamAgentsState) { state.ask, state.notice = ask, nil })
	})
}

// Changes the sheet of askId while it can be. change has the state's lock, so it reads the state that it is given.
func (self *SidecarTeamAgentsViewController) edit(askId int64, change func(state *sidecarTeamAgentsState, asking *sidecarTeamAgentAsking)) {
	self.do(func() {
		self.change(func(state *sidecarTeamAgentsState) {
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

// Asks for levelId, one of the sheet's LevelIds.
func (self *SidecarTeamAgentsViewController) SetAskLevel(askId int64, levelId string) {
	self.edit(askId, func(state *sidecarTeamAgentsState, asking *sidecarTeamAgentAsking) {
		if agent := state.agentOf(asking.key); agent != nil && slices.Contains(agent.offers(state.closed, self.now()), levelId) {
			asking.levelId = levelId
		}
	})
}

// Asks for so many hours, one of the sheet's HourChoices.
func (self *SidecarTeamAgentsViewController) SetAskHours(askId int64, hours int64) {
	self.edit(askId, func(_ *sidecarTeamAgentsState, asking *sidecarTeamAgentAsking) {
		if slices.Contains(sidecarAccessHours, hours) {
			asking.hours = hours
		}
	})
}

// Asks for work that costs at most limitUsd, one of the sheet's LimitChoices.
func (self *SidecarTeamAgentsViewController) SetAskLimit(askId int64, limitUsd int64) {
	self.edit(askId, func(_ *sidecarTeamAgentsState, asking *sidecarTeamAgentAsking) {
		if asking.levelId == SidecarAgentLevelPrompt && slices.Contains(sidecarAgentLimits, limitUsd) {
			asking.limitUsd = limitUsd
		}
	})
}

// Why the person asks, "" for nothing said.
func (self *SidecarTeamAgentsViewController) SetAskReason(askId int64, reason string) {
	self.edit(askId, func(_ *sidecarTeamAgentsState, asking *sidecarTeamAgentAsking) { asking.reason = reason })
}

// Leaves the sheet with nothing asked. One that is being sent stays until it was.
func (self *SidecarTeamAgentsViewController) CloseAsk() {
	self.do(func() {
		self.change(func(state *sidecarTeamAgentsState) {
			if state.ask != nil && !state.ask.sending {
				state.ask = nil
			}
		})
	})
}

func (self *sidecarTeamAgentAsk) canSend(state *sidecarTeamAgentsState, now time.Time) bool {
	agent := state.agentOf(self.asking.key)
	return !self.sending && agent != nil && slices.Contains(agent.offers(state.closed, now), self.asking.levelId) &&
		len(strings.TrimSpace(self.asking.reason)) <= sidecarTeamProjectReasonByteCount && utf8.ValidString(self.asking.reason)
}

// Sends what the sheet of askId asks, once.
func (self *SidecarTeamAgentsViewController) SendAsk(askId int64) {
	self.do(func() {
		state := self.current()
		if state.ask == nil || state.ask.id != askId || !state.ask.canSend(state, self.now()) {
			return
		}
		asking := state.ask.asking
		asking.reason = strings.TrimSpace(asking.reason)
		if asking.levelId != SidecarAgentLevelPrompt {
			// nothing is spent there
			asking.limitUsd = 0
		}
		notice := self.noticeOf(SidecarTeamAgentActAsk, asking.key)
		self.change(func(state *sidecarTeamAgentsState) {
			sending := *state.ask
			sending.sending, sending.errorId = true, ""
			state.ask = &sending
		})
		self.send(&self.sends, func(ctx context.Context) error { return self.source.ask(ctx, asking) }, func(errorId string) {
			self.change(func(state *sidecarTeamAgentsState) {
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

// Takes the person's own waiting request for the session of key back.
func (self *SidecarTeamAgentsViewController) TakeBack(key string) {
	self.do(func() {
		state := self.current()
		agent := state.agentOf(key)
		if agent == nil || !agent.row(state, self.now()).CanTakeBack {
			return
		}
		requestId, notice := agent.request.id, self.noticeOf(SidecarTeamAgentActTakeBack, key)
		self.change(func(state *sidecarTeamAgentsState) {
			state.takingBack, state.notice = sidecarTeamProjectsWith(state.takingBack, key, true), nil
		})
		self.send(&self.sends, func(ctx context.Context) error { return self.source.takeBack(ctx, requestId) }, func(errorId string) {
			self.change(func(state *sidecarTeamAgentsState) {
				state.takingBack, state.notice = sidecarTeamProjectsWith(state.takingBack, key, false), notice.with(errorId)
			})
		})
	})
}

// Opens a teammate's session that the person was given. Nothing for any other.
func (self *SidecarTeamAgentsViewController) OpenUse(key string) {
	self.do(func() {
		state := self.current()
		agent := state.agentOf(key)
		if agent == nil || agent.own || !agent.given.stands(self.now()) || state.use != nil && state.use.key == key {
			return
		}
		self.idCount += 1
		use := &sidecarTeamAgentUse{id: self.idCount, key: key, agent: agent}
		self.useReader.drop()
		self.change(func(state *sidecarTeamAgentsState) {
			state.use, state.useRead, state.end, state.notice = use, sidecarRead{}, nil, nil
		})
		if !self.stopped {
			self.useReader.ask(false)
		}
	})
}

// Leaves the teammate's session. What it works on for the person goes on.
func (self *SidecarTeamAgentsViewController) CloseUse() {
	self.do(func() {
		self.useReader.drop()
		self.change(func(state *sidecarTeamAgentsState) {
			if state.end != nil && state.end.useKey != "" {
				state.end = nil
			}
			state.use, state.useRead = nil, sidecarRead{}
		})
	})
}

// Whether the access that the session is used by is over.
func (self *sidecarTeamAgentUse) over(now time.Time) bool {
	return !self.agent.given.stands(now) || self.fact != nil && self.fact.stateId == SidecarAgentUseEnded
}

// Whether the open session's device answered last, and the person may give tasks there.
func (self *sidecarTeamAgentsState) prompts(now time.Time) bool {
	return self.use != nil && self.use.fact != nil && !self.useRead.failed && !self.use.over(now) && self.use.agent.given.levelId == SidecarAgentLevelPrompt
}

func (self *sidecarTeamAgentsState) canSendTask(now time.Time) bool {
	return self.prompts(now) && self.use.fact.canSend && !self.use.sending
}

func (self *sidecarTeamAgentsState) canStopTask(now time.Time) bool {
	return self.prompts(now) && self.use.fact.canStop && !self.use.stopping
}

// Changes the open session of useId, which is another one once the person left it.
func (self *SidecarTeamAgentsViewController) changeUse(useId int64, change func(state *sidecarTeamAgentsState, use *sidecarTeamAgentUse)) {
	self.change(func(state *sidecarTeamAgentsState) {
		if state.use == nil || state.use.id != useId {
			return
		}
		use := *state.use
		change(state, &use)
		state.use = &use
	})
}

// Gives the open session of useId a task, once. SentCount says that it was taken.
func (self *SidecarTeamAgentsViewController) SendTask(useId int64, text string) {
	self.do(func() {
		state := self.current()
		use, text := state.use, strings.TrimSpace(text)
		if use == nil || use.id != useId || !state.canSendTask(self.now()) || text == "" || !utf8.ValidString(text) {
			return
		}
		key, notice := use.key, self.noticeOf(SidecarTeamAgentActTask, use.key)
		self.changeUse(useId, func(state *sidecarTeamAgentsState, use *sidecarTeamAgentUse) { use.sending, state.notice = true, nil })
		self.send(&self.sends, func(ctx context.Context) error { return self.source.task(ctx, key, text) }, func(errorId string) {
			self.changeUse(useId, func(state *sidecarTeamAgentsState, use *sidecarTeamAgentUse) {
				use.sending = false
				if errorId == "" {
					use.sentCount += 1
				} else {
					state.notice = notice.with(errorId)
				}
			})
		})
	})
}

// Stops what the open session of useId does for the person.
func (self *SidecarTeamAgentsViewController) StopTask(useId int64) {
	self.do(func() {
		state := self.current()
		use := state.use
		if use == nil || use.id != useId || !state.canStopTask(self.now()) {
			return
		}
		key, notice := use.key, self.noticeOf(SidecarTeamAgentActStop, use.key)
		self.changeUse(useId, func(state *sidecarTeamAgentsState, use *sidecarTeamAgentUse) { use.stopping, state.notice = true, nil })
		self.send(&self.stops, func(ctx context.Context) error { return self.source.stop(ctx, key) }, func(errorId string) {
			self.changeUse(useId, func(state *sidecarTeamAgentsState, use *sidecarTeamAgentUse) {
				use.stopping = false
				if errorId != "" {
					state.notice = notice.with(errorId)
				}
			})
		})
	})
}

// Sends the answer whose Id is id to who asked for it, as it was on the page when
// the person pressed.
func (self *SidecarTeamAgentsViewController) SendAnswer(id string) {
	self.decideAnswer(id, true)
}

// Keeps the answer whose Id is id from who asked for it, for good.
func (self *SidecarTeamAgentsViewController) KeepAnswer(id string) {
	self.decideAnswer(id, false)
}

func (self *SidecarTeamAgentsViewController) decideAnswer(id string, send bool) {
	self.do(func() {
		state := self.current()
		notice := &SidecarTeamAgentNotice{ActId: SidecarTeamAgentActAnswerKeep}
		if send {
			notice.ActId = SidecarTeamAgentActAnswerSend
		}
		answer := state.answerOf(id)
		if answer == nil {
			if state.page != nil && state.page.here {
				// decided elsewhere, over, or its text is another one now: the page has what is there
				self.change(func(state *sidecarTeamAgentsState) { state.notice = notice.with(SidecarTeamProjectErrorGone) })
			}
			return
		}
		answerId, digest := answer.answerId, answer.digest
		if state.sending[answerId] || state.keeping[answerId] || send && !answer.copied(state, self.now()).CanSend {
			return
		}
		notice.Name, notice.PersonName = answer.AgentName, answer.PersonName
		runs := func(state *sidecarTeamAgentsState, runs bool) {
			if send {
				state.sending = sidecarTeamProjectsWith(state.sending, answerId, runs)
			} else {
				state.keeping = sidecarTeamProjectsWith(state.keeping, answerId, runs)
			}
		}
		self.change(func(state *sidecarTeamAgentsState) {
			runs(state, true)
			state.notice = nil
		})
		self.send(&self.sends, func(ctx context.Context) error { return self.source.answer(ctx, answerId, digest, send) }, func(errorId string) {
			self.change(func(state *sidecarTeamAgentsState) {
				runs(state, false)
				state.notice = notice.with(errorId)
				if errorId == "" && state.page != nil {
					// it is decided, and isn't offered again before the next reading
					page := *state.page
					page.answers = slices.DeleteFunc(slices.Clone(page.answers), func(answer *SidecarTeamAgentWaitingAnswer) bool { return answer.answerId == answerId })
					state.page = &page
				}
			})
		})
	})
}

// Opens the access part of an own session's page, by the name that OpenAgentViewController
// takes, also for one on another device; "" to leave it.
func (self *SidecarTeamAgentsViewController) OpenPage(name string) {
	self.do(func() {
		if self.current().pageName == name {
			return
		}
		self.change(func(state *sidecarTeamAgentsState) {
			state.pageName, state.page, state.pageRead, state.notice = name, nil, false, nil
			if state.end != nil && state.end.useKey == "" {
				state.end = nil
			}
		})
		if name != "" {
			self.reader.drop()
			self.reader.ask(false)
		}
	})
}

// Shows the own session that is open to the Team, whose people can ask for it
// then, or takes it out of what they see. Who has access keeps it.
func (self *SidecarTeamAgentsViewController) SetShown(shown bool) {
	self.do(func() {
		state := self.current()
		page := state.page
		// one that is shown can always be hidden
		if page == nil || !page.here || page.shown == shown || state.changing[page.agentId] || shown && !page.canShow(state.closed) {
			return
		}
		agentId := page.agentId
		actId := SidecarTeamAgentActHide
		if shown {
			actId = SidecarTeamAgentActShow
		}
		notice := &SidecarTeamAgentNotice{ActId: actId, Name: page.name}
		self.change(func(state *sidecarTeamAgentsState) {
			state.changing, state.notice = sidecarTeamProjectsWith(state.changing, agentId, true), nil
		})
		self.send(&self.sends, func(ctx context.Context) error { return self.source.setShown(ctx, agentId, shown) }, func(errorId string) {
			self.change(func(state *sidecarTeamAgentsState) {
				state.changing, state.notice = sidecarTeamProjectsWith(state.changing, agentId, false), notice.with(errorId)
			})
		})
	})
}

// It can be shown, or is. closed is whether the team's rules allow nobody to ask for one.
func (self *sidecarTeamAgentPageFact) canShow(closed bool) bool {
	return self.here && self.offered && (self.shown || !self.notOpen && !closed)
}

// Asks before the access of accessKey, to the own session that is open, ends.
func (self *SidecarTeamAgentsViewController) AskEnd(accessKey string) {
	self.do(func() {
		state := self.current()
		access := state.accessOf(accessKey)
		if access == nil || state.ending[accessKey] {
			return
		}
		self.idCount += 1
		end := &sidecarTeamAgentEnd{id: self.idCount, accessKey: accessKey, personName: access.PersonName, deviceName: access.DeviceName}
		self.change(func(state *sidecarTeamAgentsState) { state.end, state.notice = end, nil })
	})
}

// Asks before the person gives up what they were given of the session of key.
func (self *SidecarTeamAgentsViewController) AskGiveUp(key string) {
	self.do(func() {
		state := self.current()
		agent := state.knownOf(key)
		if agent == nil || !agent.given.stands(self.now()) || state.ending[agent.given.key] {
			return
		}
		self.idCount += 1
		end := &sidecarTeamAgentEnd{
			id: self.idCount, accessKey: agent.given.key, useKey: key, name: agent.name, personName: agent.personName, deviceName: agent.deviceName,
		}
		self.change(func(state *sidecarTeamAgentsState) { state.end, state.notice = end, nil })
	})
}

// Leaves the question with nothing done.
func (self *SidecarTeamAgentsViewController) CancelEnd() {
	self.do(func() {
		self.change(func(state *sidecarTeamAgentsState) { state.end = nil })
	})
}

// Ends the access that the question of endId is about.
func (self *SidecarTeamAgentsViewController) ConfirmEnd(endId int64) {
	self.do(func() {
		state := self.current()
		end := state.end
		if end == nil || end.id != endId || !state.stands(end) || state.ending[end.accessKey] {
			return
		}
		notice := &SidecarTeamAgentNotice{
			ActId: SidecarTeamAgentActEnd, Name: end.name, PersonName: end.personName, accessKey: end.accessKey, pageName: state.pageName, useKey: end.useKey,
		}
		if end.useKey != "" {
			notice.ActId = SidecarTeamAgentActGiveUp
		}
		self.change(func(state *sidecarTeamAgentsState) {
			state.end, state.ending = nil, sidecarTeamProjectsWith(state.ending, end.accessKey, true)
		})
		self.send(&self.sends, func(ctx context.Context) error { return self.source.end(ctx, end.accessKey) }, func(errorId string) {
			self.change(func(state *sidecarTeamAgentsState) {
				state.ending, state.notice = sidecarTeamProjectsWith(state.ending, end.accessKey, false), notice.with(errorId)
			})
		})
	})
}

func (self *SidecarTeamAgentsViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarTeamAgentsState) { state.notice = nil })
	})
}

// Sends the person's act after those before it in sends, then runs done with what
// came of it and reads again: a read that began before may miss it.
func (self *SidecarTeamAgentsViewController) send(sends *sidecarViewSends, act func(ctx context.Context) error, done func(errorId string)) {
	opened := self.current().use
	sidecarViewSend(self.sidecarView, sends, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, act(ctx)
	}, func(_ struct{}, err error) {
		if errors.Is(err, errSidecarViewLeft) {
			return
		}
		done(sidecarTeamProjectErrorIdOf(err))
		if opened != nil && errors.Is(err, errSidecarTeamAgentNotOpened) {
			// their no to the task is one to the page's next question to that device too, as in useAsked
			self.changeUse(opened.id, func(state *sidecarTeamAgentsState, use *sidecarTeamAgentUse) {
				use.notOpened = true
				state.useRead.fail(err, self.useReader.answeredAt)
			})
		}
		if !self.stopped {
			self.reader.drop()
			self.reader.ask(false)
			self.useReader.drop()
			self.readUse()
		}
	})
}

func (self *SidecarTeamAgentsViewController) noticeOf(actId string, key string) *SidecarTeamAgentNotice {
	notice := &SidecarTeamAgentNotice{ActId: actId}
	state := self.current()
	if agent := state.knownOf(key); agent != nil {
		notice.Name, notice.PersonName, notice.AnsweredOnName = agent.name, agent.personName, agent.deviceName
	}
	return notice
}

func (self *SidecarTeamAgentNotice) with(errorId string) *SidecarTeamAgentNotice {
	notice := *self
	notice.ErrorId = errorId
	return &notice
}

// The sessions as they are now, never nil.
func (self *SidecarTeamAgentsViewController) GetSnapshot() *SidecarTeamAgentsSnapshot {
	state, version, _ := self.since(0)
	return state.snapshot(version, self.now())
}

func (self *sidecarTeamAgentsState) snapshot(version int64, now time.Time) *SidecarTeamAgentsSnapshot {
	snapshot := &SidecarTeamAgentsSnapshot{
		Version:        version,
		Read:           self.read.snapshot(),
		AgentCount:     int64(len(self.agents)),
		SizeId:         sidecarSizeOf(len(self.agents)),
		Query:          self.query,
		MemberId:       self.memberId,
		CanChangeRules: self.canChangeRules,
		Agents:         NewSidecarTeamAgentList(),
		Ask:            self.askSnapshot(now),
		Use:            self.useSnapshot(now),
		Page:           self.pageSnapshot(now),
	}
	if self.closed {
		snapshot.RulesId = SidecarTeamAgentRulesClosed
	}
	words := strings.Fields(strings.ToLower(self.query))
	for _, agent := range self.agents {
		text := strings.ToLower(agent.name + "\n" + agent.harnessName + "\n" + agent.deviceName + "\n" + agent.personName)
		if self.memberId != "" && agent.memberId != self.memberId ||
			slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) }) {
			continue
		}
		snapshot.MatchCount += 1
		if snapshot.MatchCount <= int64(self.shown) {
			snapshot.Agents.Add(agent.row(self, now))
		}
	}
	snapshot.MoreAgents = int64(self.shown) < snapshot.MatchCount
	if self.end != nil {
		snapshot.End = &SidecarTeamAgentEnd{
			Id: self.end.id, PersonName: self.end.personName, DeviceName: self.end.deviceName, IsOwnAccess: self.end.useKey != "",
		}
	}
	if self.notice != nil {
		notice := *self.notice
		snapshot.Notice = &notice
	}
	return snapshot
}

// nil for none.
func (self *sidecarTeamAgentsState) askSnapshot(now time.Time) *SidecarTeamAgentAsk {
	if self.ask == nil {
		return nil
	}
	ask := &SidecarTeamAgentAsk{
		Id: self.ask.id, StateId: SidecarTeamStepEdit, LevelIds: NewStringList(), LevelId: self.ask.asking.levelId,
		HourChoices: NewInt64List(), Hours: self.ask.asking.hours, LimitChoices: NewInt64List(), Reason: self.ask.asking.reason,
		ReasonMaxByteCount: sidecarTeamProjectReasonByteCount,
		ReasonTooLong:      sidecarTeamProjectReasonByteCount < len(strings.TrimSpace(self.ask.asking.reason)),
		CanSend:            self.ask.canSend(self, now), ErrorId: self.ask.errorId,
	}
	ask.HourChoices.addAll(sidecarAccessHours...)
	if ask.LevelId == SidecarAgentLevelPrompt {
		ask.LimitChoices.addAll(sidecarAgentLimits...)
		ask.LimitUsd = self.ask.asking.limitUsd
	}
	switch {
	case self.ask.sending:
		ask.StateId = SidecarTeamStepSending
	case self.ask.errorId != "":
		ask.StateId = SidecarTeamStepFailed
	}
	if agent := self.agentOf(self.ask.asking.key); agent != nil {
		ask.Agent = agent.row(self, now)
		ask.LevelIds.addAll(agent.offers(self.closed, now)...)
		if agent.given.stands(now) {
			ask.Replaces, ask.ReplacesUntilMillis = true, agent.given.untilMillis
		}
	}
	return ask
}

// nil for none.
func (self *sidecarTeamAgentsState) useSnapshot(now time.Time) *SidecarTeamAgentUse {
	if self.use == nil {
		return nil
	}
	use := &SidecarTeamAgentUse{
		Id: self.use.id, Agent: self.use.agent.row(self, now), StateId: SidecarAgentUseLoading, SentCount: self.use.sentCount,
		IsSending: self.use.sending, IsStopping: self.use.stopping, CanSend: self.canSendTask(now), CanStop: self.canStopTask(now),
	}
	if fact := self.use.fact; fact != nil {
		use.StateId, use.HeldId = fact.stateId, fact.heldId
		if fact.answer != nil {
			answer := *fact.answer
			use.Answer = &answer
		}
	}
	switch {
	case self.use.over(now):
		use.StateId = SidecarAgentUseEnded
	case self.useRead.failed && use.StateId != SidecarAgentUseEnded:
		// nobody knows what it does now
		use.StateId = SidecarAgentUseAway
	}
	return use
}

// nil for none.
func (self *sidecarTeamAgentsState) pageSnapshot(now time.Time) *SidecarTeamAgentPage {
	if self.pageName == "" {
		return nil
	}
	page := &SidecarTeamAgentPage{
		Name: self.pageName, ReadId: SidecarReadContent,
		Access: NewSidecarTeamAgentAccessList(), Answers: NewSidecarTeamAgentWaitingAnswerList(),
	}
	switch {
	case self.read.hidden != "":
		page.ReadId = self.read.hidden
	case self.page == nil && self.pageRead:
		page.ReadId = SidecarReadUnavailable
	case self.page == nil:
		page.ReadId = self.read.snapshot().State
		if page.ReadId == SidecarReadContent || page.ReadId == SidecarReadEmpty {
			// the list was read, and this session not yet
			page.ReadId = SidecarReadLoading
		}
	default:
		page.AgentId, page.IsChanging = self.page.agentId, self.changing[self.page.agentId]
		page.HarnessName, page.CanManage, page.AnsweredOnName, page.Shown = self.page.harnessName, self.page.here, self.page.deviceName, self.page.shown
		if page.CanShow = self.page.canShow(self.closed); self.page.here && self.page.offered && !page.CanShow && self.closed {
			page.ShowReasonId = SidecarAgentShowClosed
		}
		if page.IsCopied = self.page.copied; page.IsCopied && page.Shown {
			page.CopiedFileCount, page.LeftOutFileCount = self.page.copiedCount, self.page.leftOutCount
		}
		if self.page.here {
			page.Folder = self.page.folder
			for _, access := range self.page.access {
				page.Access.Add(access.copied(self.ending))
			}
		}
		// on another device's session they come without Send
		for _, answer := range self.page.answers {
			page.Answers.Add(answer.copied(self, now))
		}
	}
	return page
}

// A value of its own for an app, which could write to it.
func (self *SidecarTeamAgentAccess) copied(ending map[string]bool) *SidecarTeamAgentAccess {
	copied := *self
	copied.IsEnding = ending[self.Key]
	return &copied
}

// A value of its own for an app, with what can be done with it at now.
func (self *SidecarTeamAgentWaitingAnswer) copied(state *sidecarTeamAgentsState, now time.Time) *SidecarTeamAgentWaitingAnswer {
	copied := *self
	copied.IsSending, copied.IsKeeping = state.sending[self.answerId], state.keeping[self.answerId]
	if copied.BlockedId == "" && sidecarTeamProjectOver(self.UntilMillis, now) {
		copied.BlockedId = SidecarAgentBlockedEnded
	}
	copied.CanSend = self.CanSend && copied.BlockedId == "" && !copied.IsSending && !copied.IsKeeping && state.page != nil && state.page.here
	return &copied
}
