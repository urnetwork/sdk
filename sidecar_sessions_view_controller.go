//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_sessions_view_controller.go -- the bot's sessions (DESIGN-UI.md's T9), going on with one here that another
// device ran (T10), and one that another device runs now, joined to watch it and prompt it.
//
//   - Every session, newest first, read when the page shows and when the person asks, never by a timer: the read syncs
//     the history and checks its storage limits (QD-1799). The rows are sidecar_sessions_rows.go's. For a moment after the
//     app's start a read can't say of any session who holds it, or says that this device does while its harness hasn't
//     opened it again yet, and such a row offers nothing: it is read again a few times then (HolderReadCount). While a
//     session waits to go on here, as after a start without a network, the agents here alone are asked for (WaitingReadDelay).
//   - Where the history was never read, as after a start without a network, the sessions that this device has open are
//     listed all the same.
//   - A search over what was said and the files named, in the same rows with the same actions. It runs as the person
//     types, and at once on Enter.
//   - Choose does what the row showed, or nothing: it takes the row's version, so a row that changed under the finger
//     asks again.
//   - Going on with a session is planned before it is asked: where it ran, the model, and the marks that come over. The
//     person confirms the plan they saw (SidecarSessionSwitch.Plan), and it is sent once.
//   - A run named from elsewhere, as by an agent's card, is placed by a read made after it was opened. Nothing is
//     guessed from what was read before.
//   - A joined session is a link of its own to the device that runs it. When it ends, or the page or the sign-in does,
//     its text is cleared, and it is not opened again nor anything sent again by itself.
//
// The harness is the one the bot opened on this Sidecar. The controller opens none: that would take its place.

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// What a search over the sessions came to (SidecarSessionsSnapshot.Search). Keep these untyped so gomobile exports them
// on every app platform.
const (
	// no words to search for: every session is listed
	SidecarSessionSearchNone    = "none"
	SidecarSessionSearchRunning = "running"
	// everything held here was searched
	SidecarSessionSearchComplete = "complete"
	// what was found, and some of the history could not be searched
	SidecarSessionSearchPartial = "partial"
	// none of the history could be searched
	SidecarSessionSearchUnavailable = "unavailable"
	SidecarSessionSearchFailed      = "failed"
)

// Where going on with a session here stands (SidecarSessionSwitch.State).
const (
	// finding the session of a run opened from elsewhere
	SidecarSessionSwitchFinding = "finding"
	// the plan is being read
	SidecarSessionSwitchPlanning = "planning"
	// the plan is shown
	SidecarSessionSwitchPlanned = "planned"
	// it cannot go on here: ErrorId says why
	SidecarSessionSwitchRefused = "refused"
	// asked, and not answered yet: it cannot be taken back
	SidecarSessionSwitchSending = "sending"
	// it was refused when asked: ErrorId says why, and it can be asked again
	SidecarSessionSwitchFailed = "failed"
)

// Where a joined session stands (SidecarSessionJoin.State).
const (
	SidecarSessionJoinConnecting = "connecting"
	SidecarSessionJoinLive       = "live"
	// the link ended, and the text with it
	SidecarSessionJoinEnded = "ended"
)

// Why a session cannot go on here, or could not be read (ErrorId).
const (
	// the bot has not opened its harness on this device
	SidecarSessionErrorNoHarness = "no_harness"
	// it is at work, or whether it is could not be read
	SidecarSessionErrorLive        = "session_live"
	SidecarSessionErrorLiveUnknown = "session_live_unknown"
	// the end of it is not held on this device
	SidecarSessionErrorNotHeld = "session_not_held"
	// something in it may not be carried over
	SidecarSessionErrorContext = "session_context_refused"
	// what it would go on from is from a device that was removed before any device of the person had checked it
	// (SidecarSessionSwitch.NotCheckedDeviceName). LastChecked is what was
	SidecarSessionErrorNotChecked = "session_not_checked"
	// no session here is that run's, or another device holds it
	SidecarSessionErrorNotFound = "session_not_found"
	SidecarSessionErrorHeld     = "session_held"
)

// The tunables of the sessions.
type sidecarSessionsSettings struct {
	// The fewest sessions that can be narrowed to one device. 101 is the design's large size (T9).
	FilterRowCount int
	// The share of the model's window from which the current session's meter warns, in percent. 90 as in the bot (Q-UI-37).
	ContextWarnPercent int
	// How long the words rest before a search runs. 300ms is past the gap between two keys and short of a wait.
	SearchDelay time.Duration
	// After a read that couldn't say who holds any session, or while the harness here opens one again: how long until the
	// next, and how many of them until the page shows again or the person asks. 3s, five times, is past the link to the
	// store coming up after the app's start, and past the harness's own next try (HarnessSettings.SessionClaimAskAgainAfter).
	HolderReadDelay time.Duration
	HolderReadCount int
	// While a session waits to go on here: how long until this device's harness is asked again. 10s is the harness's own next
	// try (HarnessSettings.SessionClaimAskAgainAfter), and it reads nothing of the history.
	WaitingReadDelay time.Duration
	// The most messages of a joined session kept. 400 is several hours of a conversation.
	JoinMessageCount int
	// The most characters of one joined message shown, its end kept. 65,536 as in the bot's own run.
	JoinMessageCharCount int
	// The most bytes of them together. 4 MiB is small beside what a phone gives an app.
	JoinByteCount int
	List          *sidecarListSettings
	View          *sidecarViewSettings
}

func defaultSidecarSessionsSettings() *sidecarSessionsSettings {
	list := defaultSidecarListSettings()
	// the pages are read from memory
	list.RefreshInterval = 0
	return &sidecarSessionsSettings{
		FilterRowCount:       101,
		ContextWarnPercent:   90,
		SearchDelay:          300 * time.Millisecond,
		HolderReadDelay:      3 * time.Second,
		HolderReadCount:      5,
		WaitingReadDelay:     10 * time.Second,
		JoinMessageCount:     400,
		JoinMessageCharCount: 65536,
		JoinByteCount:        4 * 1024 * 1024,
		List:                 list,
		View:                 defaultSidecarViewSettings(),
	}
}

// A file named in a session: a path in the workspace of the agent of AgentId, or a whole ur:// one with no agent.
type SidecarSessionFile struct {
	Path    string `json:"path"`
	AgentId string `json:"agent_id"`
}

type SidecarSessionFileList struct {
	exportedList[*SidecarSessionFile]
}

func NewSidecarSessionFileList() *SidecarSessionFileList {
	return &SidecarSessionFileList{
		exportedList: *newExportedList[*SidecarSessionFile](),
	}
}

// One session.
type SidecarSessionRow struct {
	// the id of its newest run
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// the agent's name, "" for none. A person's or a model's text
	Label string `json:"label"`
	// when it last ran, in unix milliseconds; 0 for one that is only starting
	LastMillis int64 `json:"last_millis"`
	// the heading it stands under, a SidecarSessionPeriod* value
	Period string `json:"period"`
	// the device it last ran on, its name "" when not known
	DeviceId   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	// that is this device
	Here bool `json:"here"`
	// the agent here that holds it, "" for none
	AgentId   string `json:"agent_id"`
	InUseHere bool   `json:"in_use_here"`
	// the app closed while that agent was at work, and nothing went on since
	CutOff bool `json:"cut_off"`
	// the bot shows it now
	Current bool `json:"current"`
	// of the current session alone: the tokens of its context and of the model's window, and the one of the other in
	// percent, -1 when not known
	ContextTokens   int64 `json:"context_tokens"`
	ContextWindow   int64 `json:"context_window"`
	ContextPercent  int64 `json:"context_percent"`
	ContextNearFull bool  `json:"context_near_full"`
	// the other harness that has it open now, "" for none: "device:" and an id or "enclave:" and a name, as a call to it
	// takes it, with its agent there where that is known
	HarnessId      string `json:"harness_id"`
	HarnessAgentId string `json:"harness_agent_id"`
	// the device that is, an enclave's harness id where its device is not known, and the harness's name
	HolderDeviceId string `json:"holder_device_id"`
	HolderName     string `json:"holder_name"`
	// a SidecarSessionAction* value
	Action string `json:"action"`
	// some of it is from the device of DeviceId, which was removed before any device of the person had checked it. It can
	// be read and copied, and going on with it is refused (SidecarSessionErrorNotChecked)
	NotChecked bool `json:"not_checked"`
	// the files a search found named in it. A model's text: nothing opens one before the person taps it
	Files *SidecarSessionFileList `json:"files"`
}

func (self *SidecarSessionRow) rowKey() string {
	return self.Key
}

func (self *SidecarSessionRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarSessionRowList struct {
	exportedList[*SidecarSessionRow]
}

func NewSidecarSessionRowList() *SidecarSessionRowList {
	return &SidecarSessionRowList{
		exportedList: *newExportedList[*SidecarSessionRow](),
	}
}

// A heading and how many of all the rows stand under it, those outside the window among them.
type SidecarSessionGroup struct {
	Period string `json:"period"`
	Count  int    `json:"count"`
}

type SidecarSessionGroupList struct {
	exportedList[*SidecarSessionGroup]
}

func NewSidecarSessionGroupList() *SidecarSessionGroupList {
	return &SidecarSessionGroupList{
		exportedList: *newExportedList[*SidecarSessionGroup](),
	}
}

// A device the sessions last ran on, to list its sessions alone.
type SidecarSessionDevice struct {
	DeviceId string `json:"device_id"`
	Name     string `json:"name"`
	Here     bool   `json:"here"`
	Count    int    `json:"count"`
}

type SidecarSessionDeviceList struct {
	exportedList[*SidecarSessionDevice]
}

func NewSidecarSessionDeviceList() *SidecarSessionDeviceList {
	return &SidecarSessionDeviceList{
		exportedList: *newExportedList[*SidecarSessionDevice](),
	}
}

// Going on here with a session that no one runs now.
type SidecarSessionSwitch struct {
	// the session's newest run
	Key string `json:"key"`
	// the agent's name, "" for none
	Label string `json:"label"`
	// a SidecarSessionSwitch* value
	State string `json:"state"`
	// a SidecarSessionError* value, "" for none or one with no words of its own
	ErrorId string `json:"error_id"`
	// the plan shown, for ConfirmSwitch: it rises with each one
	Plan int64 `json:"plan"`
	// the plan may be sent
	CanSwitch bool `json:"can_switch"`

	// where it last ran
	DeviceId   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	Here       bool   `json:"here"`
	// the model it goes on with, "" while the person has to choose one, and the one it used
	Model    string `json:"model"`
	OldModel string `json:"old_model"`
	// both as every screen names them, "" where they are
	ModelName    string `json:"model_name"`
	OldModelName string `json:"old_model_name"`
	// this device can run the old one
	OldModelHere bool `json:"old_model_here"`
	// what comes over: it has read outside content, it is private, its use is limited
	Tainted    bool `json:"tainted"`
	Private    bool `json:"private"`
	LimitedUse bool `json:"limited_use"`
	// a part of it is not held here, and stays behind
	Cut bool `json:"cut"`

	// with SidecarSessionErrorNotChecked: the device that wrote what nobody checked, by its name or the start of its id
	NotCheckedDeviceId   string `json:"not_checked_device_id"`
	NotCheckedDeviceName string `json:"not_checked_device_name"`
	// the last entry before it that was checked, which PlanFromLastChecked plans to start from; nil where none was, and
	// then nothing of the session can be gone on with
	LastChecked *SidecarSessionChecked `json:"last_checked"`
	// the plan is of a new session that starts at LastChecked: what came after it stays in the old one
	FromLastChecked bool `json:"from_last_checked"`
}

// An entry of a session that a device of the person checked.
type SidecarSessionChecked struct {
	// when it was written, in unix milliseconds
	TimeMillis int64 `json:"time_millis"`

	start sidecarSessionStart
}

// A session another harness runs, watched from here. Its messages are JoinRows.
type SidecarSessionJoin struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// the harness that runs it, and the device that is
	HarnessId  string `json:"harness_id"`
	DeviceId   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	// a SidecarSessionJoin* value
	State string `json:"state"`
	// why no link was opened, "" for a link that ended: a SidecarUnlock* or SidecarHarnessDeniedBy* value,
	// SidecarErrorUnsupported from an older ur, or SidecarReadNotAllowed for a ur of another member's
	ErrorId string `json:"error_id"`
	// its files can be opened on its own device alone: an app attached to ur daemon says so, and offers no file, change or
	// editor of it
	FilesElsewhere bool `json:"files_elsewhere"`
	// a prompt is on its way
	Sending bool `json:"sending"`
	// how many prompts arrived: the composer clears when it rises
	SentCount int64 `json:"sent_count"`
}

// One message of a joined session. Its text is in JoinTexts.
type SidecarSessionJoinRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a person's, not the agent's
	Person bool `json:"person"`

	sequence int64
	text     sidecarText
}

func (self *SidecarSessionJoinRow) rowKey() string {
	return self.Key
}

func (self *SidecarSessionJoinRow) rowVersion() *int64 {
	return &self.Version
}

func (self *SidecarSessionJoinRow) rowText() *sidecarText {
	return &self.text
}

type SidecarSessionJoinRowList struct {
	exportedList[*SidecarSessionJoinRow]
}

func NewSidecarSessionJoinRowList() *SidecarSessionJoinRowList {
	return &SidecarSessionJoinRowList{
		exportedList: *newExportedList[*SidecarSessionJoinRow](),
	}
}

// What the sessions screen draws.
type SidecarSessionsSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`

	// the rows, narrowed by the words and the device, newest first
	List *SidecarListWindow     `json:"list"`
	Rows *SidecarSessionRowList `json:"rows"`
	// the headings over all of them, by when each last ran; empty until the screen named its days (SetDays)
	Groups *SidecarSessionGroupList `json:"groups"`

	// how many sessions there are, before the words and the device narrow them
	SessionCount int `json:"session_count"`
	// the devices they last ran on, and the one chosen, "" for all
	Devices  *SidecarSessionDeviceList `json:"devices"`
	DeviceId string                    `json:"device_id"`
	// there are enough sessions, on more than one device, to choose one; or one is chosen
	CanFilter bool `json:"can_filter"`

	// the words the rows are for, and a SidecarSessionSearch* value
	Query          string `json:"query"`
	Search         string `json:"search"`
	CanRetrySearch bool   `json:"can_retry_search"`

	// nil when none is open
	Switching *SidecarSessionSwitch `json:"switching"`

	// why no session that another device runs can be joined from here, "" for no such reason: a SidecarHarnessDeniedBy*
	// value, SidecarUnlockUnsupported, or SidecarErrorUnsupported for an older ur. Their rows then offer nothing
	// (SidecarSessionActionUnavailable), and a screen says this in words
	JoinDeniedBy string `json:"join_denied_by"`
	// nil when none is joined
	Join      *SidecarSessionJoin        `json:"join"`
	JoinList  *SidecarListWindow         `json:"join_list"`
	JoinRows  *SidecarSessionJoinRowList `json:"join_rows"`
	JoinTexts *SidecarTextEditList       `json:"join_texts"`

	// the agent the bot is to show now, "" for none. OpenTaken once it does
	OpenAgentId string `json:"open_agent_id"`
}

// A new snapshot can be read. Several changes are one call.
type SidecarSessionsListener interface {
	SessionsChanged()
}

// What a read of the sessions answers.
type sidecarSessionsRead struct {
	deviceId    string
	deviceNames map[string]string
	// see SidecarSessionsSnapshot
	joinDeniedBy string
	runs         []sidecarSessionRun
	// the history could not be read, and the agents could
	runsErr error
	agents  []sidecarSessionAgent
}

// What a search answers.
type sidecarSessionsFound struct {
	matches []sidecarSessionMatch
	// some of the history was not searched, or none could be
	partial     bool
	unavailable bool
}

// Where a session goes on from: the end of a run, or with nodeId the entry of it that a new one starts at.
type sidecarSessionStart struct {
	runId  string
	nodeId string
}

// Why a session doesn't go on: an entry is from a device that was removed before any device of the person had checked it.
type sidecarSessionNotCheckedError struct {
	deviceId string
	// the last entry before it that was checked, nil where none was
	last *SidecarSessionChecked
}

// The refusal's id.
func (self *sidecarSessionNotCheckedError) Error() string {
	return SidecarSessionErrorNotChecked
}

// See sidecarErrorIdOf.
func (self *sidecarSessionNotCheckedError) Unwrap() error {
	return &sidecarReadError{id: SidecarSessionErrorNotChecked}
}

// The start of an id, which stands for a device with no name.
func sidecarSessionIdStart(id string) string {
	return id[:min(len(id), 8)]
}

// What going on with a run would take.
type sidecarSessionPlan struct {
	runId        string
	deviceId     string
	model        string
	oldModel     string
	oldModelHere bool
	tainted      bool
	private      bool
	limitedUse   bool
	cut          bool
	live         bool
	liveUnknown  bool
}

// What the sessions are read from and done on. Each call may take as long as its ctx lets it, and is made off the
// controller's goroutine. An error of a kind the screen tells apart is a *sidecarReadError.
type sidecarSessionsSource interface {
	read(ctx context.Context) (*sidecarSessionsRead, error)
	// the agents of the harness alone, from memory
	agents(ctx context.Context) ([]sidecarSessionAgent, error)
	search(ctx context.Context, query string) (*sidecarSessionsFound, error)
	// model is "" for the run's own
	plan(ctx context.Context, start sidecarSessionStart, model string) (*sidecarSessionPlan, error)
	// goes on from there, and names the agent here that does, "" when it is not known
	continueRun(ctx context.Context, start sidecarSessionStart, model string) (agentId string, err error)
	// the sessions open on the member's other harnesses, which are asked: it may take longer than the record
	elsewhere(ctx context.Context) ([]sidecarSessionElsewhere, error)
	// links to the harness that runs it. Its messages come to receive until close, and nil when the link ends
	join(ctx context.Context, harnessId string, runId string, receive func(message *sidecarSessionMessage)) (sidecarSessionLink, error)
	// whether the files of a joined session can be opened on its own device alone
	joinedFilesElsewhere() bool
}

// One message of a joined session, whole.
type sidecarSessionMessage struct {
	sequence int64
	person   bool
	text     string
}

// A joined session.
type sidecarSessionLink interface {
	prompt(ctx context.Context, text string) error
	// ends the link and waits for that
	close()
}

// What a snapshot is made of.
type sidecarSessionsState struct {
	read sidecarRead
	// the rows, and whether a page of them was read
	list     sidecarWindow[SidecarSessionRow]
	listRead sidecarRead

	groups       *SidecarSessionGroupList
	devices      *SidecarSessionDeviceList
	sessionCount int
	deviceId     string
	// see SidecarSessionsSnapshot
	joinDeniedBy string

	query  string
	search string

	switching *SidecarSessionSwitch
	join      *SidecarSessionJoin
	joinList  sidecarWindow[SidecarSessionJoinRow]
	joinRead  sidecarRead

	openAgentId string
}

func sidecarSessionsReadOf(state *sidecarSessionsState) *sidecarRead {
	return &state.read
}

// The rows and what is said of all of them, which are shown together. It is never written once made.
type sidecarSessionsShown struct {
	rows    *sidecarSessions
	groups  *SidecarSessionGroupList
	devices *SidecarSessionDeviceList
	// before the words and the device narrow them
	sessionCount int
	// see SidecarSessionsSnapshot
	joinDeniedBy string
}

// The pages of the rows, read from memory.
type sidecarSessionPages struct {
	shown atomic.Pointer[sidecarSessionsShown]
}

func (self *sidecarSessionPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarSessionRow]) (*sidecarPage[SidecarSessionRow], error) {
	shown := self.shown.Load()
	if shown == nil {
		return &sidecarPage[SidecarSessionRow]{}, nil
	}
	page := shown.rows.page(request)
	page.facts = shown
	return page, nil
}

// The messages of the joined session, which nothing but this keeps.
type sidecarSessionJoinPages struct {
	stateLock sync.Mutex
	messages  []*sidecarSessionMessage
	byteCount int
}

// Adds the newest message and lets go of the oldest past the settings' limits.
func (self *sidecarSessionJoinPages) add(message *sidecarSessionMessage, settings *sidecarSessionsSettings) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.messages = append(self.messages, message)
	self.byteCount += len(message.text)
	for 1 < len(self.messages) && (settings.JoinMessageCount < len(self.messages) || settings.JoinByteCount < self.byteCount) {
		self.byteCount -= len(self.messages[0].text)
		self.messages[0] = nil
		self.messages = self.messages[1:]
	}
}

func (self *sidecarSessionJoinPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarSessionJoinRow]) (*sidecarPage[SidecarSessionJoinRow], error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	rows := make([]*SidecarSessionJoinRow, 0, len(self.messages))
	for _, message := range self.messages {
		rows = append(rows, sidecarSessionJoinRowOf(message))
	}
	return sidecarPageOf(rows, request, compareSidecarSessionJoinRows), nil
}

func compareSidecarSessionJoinRows(a *SidecarSessionJoinRow, b *SidecarSessionJoinRow) int {
	return cmp.Compare(a.sequence, b.sequence)
}

func sidecarSessionJoinRowOf(message *sidecarSessionMessage) *SidecarSessionJoinRow {
	return &SidecarSessionJoinRow{
		Key:      strconv.FormatInt(message.sequence, 10),
		Person:   message.person,
		sequence: message.sequence,
		text:     sidecarTextOf(message.text),
	}
}

// Lets go of every message.
func (self *sidecarSessionJoinPages) clear() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.messages = nil
	self.byteCount = 0
}

// One joined session, from the tap to its end.
type sidecarSessionJoined struct {
	// ends as the session is left, and with it a link still being made
	ctx    context.Context
	cancel context.CancelFunc
	// the newest message shown
	sequence int64
	// for the writes of joinSends alone, which run one at a time
	link sidecarSessionLink
}

// The controller. Its methods are safe for concurrent use; its fields are its goroutine's.
type SidecarSessionsViewController struct {
	*sidecarView[sidecarSessionsState]

	source   sidecarSessionsSource
	settings *sidecarSessionsSettings
	// the other controllers of its Sidecar, nil for none
	recordNews *sidecarRecordNews

	reads          sidecarViewAsks
	agentReads     sidecarViewAsks
	elsewhereReads sidecarViewAsks
	waitingReads   sidecarViewAsks
	answeredAt     time.Time
	// the last of the waits for a session that waits to go on here
	waitingWait int64
	// the reads for the holders since the page showed or the person asked, and of all of them the one that waits
	holderReads int
	holderWait  int64
	// how often the session chosen was looked for among the agents here since it was chosen, as one that is live here
	liveReads int
	scope     sidecarSessionsScope
	// the runs of the last read, nil before one, and those of the device chosen
	runs      *sidecarSessionRuns
	shownRuns *sidecarSessionRuns
	deviceId  string
	// every session, whatever the rows are narrowed to
	sessions *sidecarSessions
	pages    *sidecarSessionPages
	list     *sidecarList[sidecarSessionsState, SidecarSessionRow]

	searches sidecarViewAsks
	// what the last search found, nil for none
	found *sidecarSessionsFound

	plans sidecarViewAsks
	sends sidecarViewSends
	// the plans shown so far
	planCount int64
	// the model the person chose to go on with, "" for the session's own
	chosenModel string
	// the run opened from elsewhere, until a read places it, "" for none
	openingRunId string

	joinSends    sidecarViewSends
	joined       *sidecarSessionJoined
	joinMessages *sidecarSessionJoinPages
	joinList     *sidecarList[sidecarSessionsState, SidecarSessionJoinRow]
}

// The sessions of the member signed in to api.
func (self *Sidecar) OpenSessionsViewController(api *Api) *SidecarSessionsViewController {
	member := newSidecarViewMember(self, api)
	view := newSidecarSessionsViewController(self.ctx, newSidecarSessionsSource(self, member), member, defaultSidecarSessionsSettings())
	view.recordNews = &self.recordNews
	return view
}

func newSidecarSessionsViewController(ctx context.Context, source sidecarSessionsSource, member sidecarViewMember,
	settings *sidecarSessionsSettings) *SidecarSessionsViewController {
	self := &SidecarSessionsViewController{
		source:       source,
		settings:     settings,
		scope:        sidecarSessionsScope{settings: settings},
		pages:        &sidecarSessionPages{},
		joinMessages: &sidecarSessionJoinPages{},
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarSessionsState{
		groups:  NewSidecarSessionGroupList(),
		devices: NewSidecarSessionDeviceList(),
		search:  SidecarSessionSearchNone,
	}, sidecarViewHooks[sidecarSessionsState]{
		member: member,
		left: func(state *sidecarSessionsState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.shown,
		// the sessions that were read stay, so a row can be chosen as soon as the page is back
		stop: self.leaveJoin,
		forget: func(state *sidecarSessionsState) {
			// a joined session's text does not outlast the screen
			state.join = nil
			state.joinList = sidecarWindow[SidecarSessionJoinRow]{}
		},
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarSessionsState, SidecarSessionRow]{
		source:   self.pages,
		settings: settings.List,
		windowOf: func(state *sidecarSessionsState) *sidecarWindow[SidecarSessionRow] {
			return &state.list
		},
		readOf: func(state *sidecarSessionsState) *sidecarRead {
			return &state.listRead
		},
		compare:     compareSidecarSessionRows,
		newestFirst: true,
		setFacts: func(state *sidecarSessionsState, facts any) {
			shown := facts.(*sidecarSessionsShown)
			state.groups = shown.groups
			state.devices = shown.devices
			state.sessionCount = shown.sessionCount
			state.joinDeniedBy = shown.joinDeniedBy
			state.read.empty = shown.sessionCount == 0
		},
	})
	self.joinList = newSidecarList(self.sidecarView, sidecarListConfig[sidecarSessionsState, SidecarSessionJoinRow]{
		source:   self.joinMessages,
		settings: settings.List,
		windowOf: func(state *sidecarSessionsState) *sidecarWindow[SidecarSessionJoinRow] {
			return &state.joinList
		},
		readOf: func(state *sidecarSessionsState) *sidecarRead {
			return &state.joinRead
		},
		compare: compareSidecarSessionJoinRows,
	})
	return self
}

// Adds a listener for a changed snapshot.
func (self *SidecarSessionsViewController) AddListener(listener SidecarSessionsListener) Sub {
	return self.listen(listener.SessionsChanged)
}

// The screen now, whole.
func (self *SidecarSessionsViewController) GetSnapshot() *SidecarSessionsSnapshot {
	return self.GetSnapshotSince(0)
}

// The screen now, its lists as what changed since the snapshot of version.
func (self *SidecarSessionsViewController) GetSnapshotSince(version int64) *SidecarSessionsSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := &SidecarSessionsSnapshot{
		Version:      nowVersion,
		Read:         now.read.snapshot(),
		Rows:         NewSidecarSessionRowList(),
		Groups:       NewSidecarSessionGroupList(),
		SessionCount: now.sessionCount,
		Devices:      NewSidecarSessionDeviceList(),
		DeviceId:     now.deviceId,
		Query:        now.query,
		Search:       now.search,
		CanRetrySearch: now.search == SidecarSessionSearchFailed || now.search == SidecarSessionSearchPartial ||
			now.search == SidecarSessionSearchUnavailable,
		JoinDeniedBy: now.joinDeniedBy,
		JoinRows:     NewSidecarSessionJoinRowList(),
		OpenAgentId:  now.openAgentId,
	}
	if now.read.answered && !now.listRead.answered {
		// the sessions were read, and their first page is on its way
		snapshot.Read.State = SidecarReadLoading
	}
	var heldList *sidecarWindow[SidecarSessionRow]
	var heldJoinList *sidecarWindow[SidecarSessionJoinRow]
	if held != nil {
		heldList, heldJoinList = &held.list, &held.joinList
	}
	snapshot.List = sidecarListWindowOf(&now.list, heldList, snapshot.Rows.Add)
	snapshot.JoinList = sidecarListWindowOf(&now.joinList, heldJoinList, snapshot.JoinRows.Add)
	snapshot.JoinTexts = sidecarTextEditsOf(&now.joinList, heldJoinList)
	// copies: a binding can write to what it is given
	for i := range now.groups.Len() {
		group := *now.groups.Get(i)
		snapshot.Groups.Add(&group)
	}
	for i := range now.devices.Len() {
		device := *now.devices.Get(i)
		snapshot.Devices.Add(&device)
	}
	snapshot.CanFilter = now.deviceId != "" || self.settings.FilterRowCount <= now.sessionCount && 1 < now.devices.Len()
	if now.switching != nil {
		switching := *now.switching
		snapshot.Switching = &switching
	}
	if now.join != nil {
		join := *now.join
		snapshot.Join = &join
	}
	return snapshot
}

// Reads the sessions again, and searches again when words are set.
func (self *SidecarSessionsViewController) Retry() {
	self.do(func() {
		self.holderReads = 0
		self.readSessions(true)
		if self.searching() {
			self.runSearch(0)
		}
	})
}

// Reads the next older rows, as the end of those shown comes near.
func (self *SidecarSessionsViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

// Reads the newer rows again, as the start of those shown comes near.
func (self *SidecarSessionsViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Whether the list is scrolled to its start.
func (self *SidecarSessionsViewController) SetAtNewest(atNewest bool) {
	self.do(func() {
		self.list.setAtNewest(atNewest)
	})
}

// When today, yesterday and the past week began by the app's calendar, in unix milliseconds, for the headings: at the
// open, and as the day or the time zone changes. With none there are no headings.
func (self *SidecarSessionsViewController) SetDays(todayStartMillis int64, yesterdayStartMillis int64, weekStartMillis int64) {
	self.do(func() {
		days := sidecarSessionDays{
			todayStartMillis:     todayStartMillis,
			yesterdayStartMillis: yesterdayStartMillis,
			weekStartMillis:      weekStartMillis,
		}
		if self.scope.days != days {
			self.scope.days = days
			self.show(false)
		}
	})
}

// The agent whose session the bot shows, "" for none.
func (self *SidecarSessionsViewController) SetCurrentAgent(agentId string) {
	agentId = idTextOf(agentId)
	self.do(func() {
		if self.scope.currentAgentId == agentId {
			return
		}
		self.scope.currentAgentId = agentId
		self.show(false)
		// its context and whether it works are the harness's to say
		sidecarViewAsk(self.sidecarView, &self.agentReads, self.source.agents, func(agents []sidecarSessionAgent, err error) {
			if err == nil {
				self.scope.agents = agents
				self.show(false)
			}
		})
	})
}

// Lists the sessions of one device alone, "" for all.
func (self *SidecarSessionsViewController) SetDevice(deviceId string) {
	deviceId = idTextOf(deviceId)
	self.do(func() {
		if self.deviceId == deviceId {
			return
		}
		self.deviceId = deviceId
		self.shownRuns = nil
		self.change(func(state *sidecarSessionsState) {
			state.deviceId = deviceId
		})
		self.show(true)
	})
}

// The words of the search, as they are typed. The rows stay until the search answers.
func (self *SidecarSessionsViewController) SetQuery(query string) {
	self.do(func() {
		if self.current().query == query {
			return
		}
		self.change(func(state *sidecarSessionsState) {
			state.query = query
		})
		if self.searching() {
			self.runSearch(self.settings.SearchDelay)
			return
		}
		self.searches.drop()
		self.found = nil
		self.change(func(state *sidecarSessionsState) {
			state.search = SidecarSessionSearchNone
		})
		self.show(true)
	})
}

// Searches at once, as for Enter.
func (self *SidecarSessionsViewController) Search() {
	self.do(func() {
		if self.searching() {
			self.runSearch(0)
		}
	})
}

// Does what the row of key offers, as it stood at version. A row that changed since does nothing.
func (self *SidecarSessionsViewController) Choose(key string, version int64) {
	self.do(func() {
		shown := self.list.row(key)
		state := self.current()
		if shown == nil || shown.Version != version || self.sessions == nil || state.switching != nil || state.join != nil {
			return
		}
		index := self.sessions.indexOf(key)
		if index < 0 {
			return
		}
		// the row as it is now, which the app cannot have written to
		row := self.sessions.row(index)
		if row.Action != shown.Action || row.HarnessId != shown.HarnessId || row.AgentId != shown.AgentId {
			return
		}
		switch row.Action {
		case SidecarSessionActionOpen:
			self.openAgent(row.AgentId)
		case SidecarSessionActionJoin:
			self.openJoin(row)
		case SidecarSessionActionSwitch:
			self.openSwitch(row)
		}
	})
}

// Opens the session of a run named elsewhere, as an agent's card does, label the name shown there: the bot shows it
// where an agent here holds it, and going on with it here is planned where nothing does.
func (self *SidecarSessionsViewController) OpenRun(runId string, label string) {
	runId = idTextOf(runId)
	self.do(func() {
		state := self.current()
		if runId == "" || state.join != nil || state.switching != nil && state.switching.State == SidecarSessionSwitchSending {
			return
		}
		self.plans.drop()
		self.openingRunId = runId
		self.setSwitch(&SidecarSessionSwitch{Key: runId, Label: label, State: SidecarSessionSwitchFinding})
		self.readSessions(false)
	})
}

// The bot shows the agent of OpenAgentId.
func (self *SidecarSessionsViewController) OpenTaken() {
	self.do(func() {
		self.openAgent("")
	})
}

// Chooses the model the session goes on with, and plans again for it.
func (self *SidecarSessionsViewController) ChooseModel(model string) {
	self.do(func() {
		switching := self.current().switching
		if switching == nil || model == "" {
			return
		}
		switch switching.State {
		case SidecarSessionSwitchPlanning, SidecarSessionSwitchPlanned, SidecarSessionSwitchFailed:
			self.chosenModel = model
			self.planSwitch()
		}
	})
}

// Goes on with the session here, as the plan numbered plan showed it. Once: a plan that is not the one shown, or that
// may not be sent, does nothing.
func (self *SidecarSessionsViewController) ConfirmSwitch(plan int64) {
	self.do(func() {
		switching := self.current().switching
		if switching == nil || !switching.CanSwitch || switching.Plan != plan {
			return
		}
		start, model := switching.start(), self.chosenModel
		self.changeSwitch(func(switching *SidecarSessionSwitch) {
			switching.State = SidecarSessionSwitchSending
			switching.ErrorId = ""
			switching.CanSwitch = false
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (string, error) {
			return self.source.continueRun(ctx, start, model)
		}, self.switched)
	})
}

// Plans a new session from the last entry that was checked, where the session itself goes on from one that nobody checked:
// a press of its own, which the screen offers with LastChecked. ConfirmSwitch starts it.
func (self *SidecarSessionsViewController) PlanFromLastChecked() {
	self.do(func() {
		switching := self.current().switching
		if switching == nil || switching.State != SidecarSessionSwitchRefused || switching.ErrorId != SidecarSessionErrorNotChecked ||
			switching.LastChecked == nil || switching.FromLastChecked {
			return
		}
		self.changeSwitch(func(switching *SidecarSessionSwitch) {
			switching.FromLastChecked = true
		})
		self.planSwitch()
	})
}

// Closes the plan. One that was sent stays until it is answered.
func (self *SidecarSessionsViewController) DismissSwitch() {
	self.do(func() {
		if switching := self.current().switching; switching != nil && switching.State != SidecarSessionSwitchSending {
			self.endSwitch()
		}
	})
}

// Sends the joined session a prompt.
func (self *SidecarSessionsViewController) SendToJoined(text string) {
	self.do(func() {
		joined, join := self.joined, self.current().join
		if joined == nil || join == nil || join.State != SidecarSessionJoinLive || join.Sending || strings.TrimSpace(text) == "" {
			return
		}
		self.changeJoin(func(join *SidecarSessionJoin) {
			join.Sending = true
		})
		sidecarViewSend(self.sidecarView, &self.joinSends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, joined.link.prompt(ctx, text)
		}, func(_ struct{}, err error) {
			switch {
			case self.joined != joined:
			case err != nil:
				self.endJoin()
			default:
				self.changeJoin(func(join *SidecarSessionJoin) {
					join.Sending = false
					join.SentCount += 1
				})
			}
		})
	})
}

// Leaves the joined session, which goes on on its device.
func (self *SidecarSessionsViewController) LeaveJoined() {
	self.do(self.leaveJoin)
}

// Reads the next older messages of the joined session.
func (self *SidecarSessionsViewController) LoadOlderJoined() {
	self.do(self.joinList.loadOlder)
}

// Reads the next newer ones.
func (self *SidecarSessionsViewController) LoadNewerJoined() {
	self.do(self.joinList.loadNewer)
}

// Whether the joined session is scrolled to its end.
func (self *SidecarSessionsViewController) SetAtNewestJoined(atNewest bool) {
	self.do(func() {
		self.joinList.setAtNewest(atNewest)
	})
}

// The screen shows: the sessions are read, and what a Stop cut short is asked again.
func (self *SidecarSessionsViewController) shown() {
	self.holderReads = 0
	// a session's row says what its messages do, and one that is erased leaves the list
	self.keep(self.recordNews.listen(self, func() { self.do(func() { self.readSessions(false) }) }))
	self.readSessions(false)
	state := self.current()
	if state.search == SidecarSessionSearchRunning {
		self.runSearch(0)
	}
	if state.switching != nil && state.switching.State == SidecarSessionSwitchPlanning {
		self.planSwitch()
	}
}

func (self *SidecarSessionsViewController) searching() bool {
	return strings.TrimSpace(self.current().query) != ""
}

// Reads the sessions and the agents here, then places a run that was opened from elsewhere.
func (self *SidecarSessionsViewController) readSessions(asked bool) {
	self.change(func(state *sidecarSessionsState) {
		state.read.begin(asked)
	})
	type answer struct {
		*sidecarSessionsRead
		listed *sidecarSessionRuns
	}
	sidecarViewAskShown(self.sidecarView, &self.reads, func(ctx context.Context) (answer, error) {
		read, err := self.source.read(ctx)
		if err != nil {
			return answer{}, err
		}
		if read.runsErr != nil {
			return answer{sidecarSessionsRead: read}, nil
		}
		// over the whole history, so off the controller's goroutine
		return answer{sidecarSessionsRead: read, listed: newSidecarSessionRuns(read.runs)}, nil
	}, func(read answer, err error) {
		if err == nil {
			// it is later than one of the agents alone
			self.agentReads.drop()
			self.scope.deviceId = read.deviceId
			self.scope.deviceNames = read.deviceNames
			self.scope.joinDeniedBy = read.joinDeniedBy
			self.scope.agents = read.agents
			err = read.runsErr
		} else {
			read = answer{}
		}
		if err == nil {
			self.answeredAt = time.Now()
			self.runs = read.listed
			self.shownRuns = nil
			self.change(func(state *sidecarSessionsState) {
				sidecarReadAnswered(state, sidecarSessionsReadOf, self.answeredAt, func() bool {
					return state.read.empty
				})
			})
		} else {
			if read.sidecarSessionsRead != nil {
				self.listOpenAlone()
			}
			self.readFailed(err)
		}
		self.show(false)
		self.readWaitingLater()
		self.place(read.sidecarSessionsRead, err)
		if err == nil {
			self.readElsewhere()
			self.readHoldersLater()
		}
	})
}

// Whether the last read says of some session who holds it, and of none that this device does where no agent here has it.
func (self *SidecarSessionsViewController) holdersKnown() bool {
	known := false
	for i := range self.runs.runs {
		run := &self.runs.runs[i]
		if !run.claimKnown {
			continue
		}
		known = true
		if self.scope.deviceId != "" && run.holder == sidecarSessionHolderDevice+self.scope.deviceId &&
			!slices.ContainsFunc(self.scope.agents, func(agent sidecarSessionAgent) bool { return agent.runId == run.runId && !agent.waits }) {
			return false
		}
	}
	return known
}

// Reads the sessions again soon where the store didn't answer yet who holds them, or the harness here is still to open one
// that it holds: nothing tells when either is done.
func (self *SidecarSessionsViewController) readHoldersLater() {
	self.holderWait += 1
	if len(self.runs.runs) == 0 || self.settings.HolderReadCount <= self.holderReads || self.holdersKnown() {
		return
	}
	self.holderReads += 1
	wait := self.holderWait
	go func() {
		if sidecarViewWait(self.ctx, self.settings.HolderReadDelay) != nil {
			return
		}
		self.do(func() {
			if !self.stopped && wait == self.holderWait {
				self.readSessions(false)
			}
		})
	}()
}

// Asks the harness here again soon while a session waits to go on in it: nothing tells when it does.
func (self *SidecarSessionsViewController) readWaitingLater() {
	self.waitingWait += 1
	if !slices.ContainsFunc(self.scope.agents, sidecarSessionAgentWaits) {
		return
	}
	wait := self.waitingWait
	go func() {
		if sidecarViewWait(self.ctx, self.settings.WaitingReadDelay) != nil {
			return
		}
		self.do(func() {
			if self.stopped || wait != self.waitingWait {
				return
			}
			sidecarViewAsk(self.sidecarView, &self.waitingReads, self.source.agents, func(agents []sidecarSessionAgent, err error) {
				if wait != self.waitingWait {
					return
				}
				if err == nil && !slices.ContainsFunc(agents, sidecarSessionAgentWaits) {
					self.readSessions(false)
					return
				}
				if err == nil {
					self.scope.agents = agents
					self.show(false)
				}
				self.readWaitingLater()
			})
		})
	}()
}

// Lists the sessions that this device has open where the history was never read, and nothing where it has none.
func (self *SidecarSessionsViewController) listOpenAlone() {
	hasOpen := 0 < len(self.scope.agents)
	if !self.answeredAt.IsZero() || !hasOpen && self.runs == nil {
		return
	}
	self.shownRuns = nil
	if hasOpen {
		self.runs = newSidecarSessionRuns(nil)
	} else {
		self.dropRuns()
	}
	self.change(func(state *sidecarSessionsState) {
		state.read.answered = hasOpen
		if !hasOpen {
			state.dropRows()
		}
	})
}

// Asks the member's other harnesses for the sessions open there. The rows are shown before they answer, and stay as the
// record has them where they do not.
func (self *SidecarSessionsViewController) readElsewhere() {
	sidecarViewAskShown(self.sidecarView, &self.elsewhereReads, self.source.elsewhere, func(elsewhere []sidecarSessionElsewhere, err error) {
		if err != nil {
			elsewhere = nil
		}
		if !slices.Equal(elsewhere, self.scope.elsewhere) {
			self.scope.elsewhere = elsewhere
			self.show(false)
		}
	})
}

// A failed read keeps the rows, and one that says why there can be none takes them away.
func (self *SidecarSessionsViewController) readFailed(err error) {
	hidden := false
	self.change(func(state *sidecarSessionsState) {
		if hidden = state.read.fail(err, self.answeredAt); hidden {
			state.dropRows()
		}
	})
	if hidden {
		self.dropRuns()
	}
}

// Takes the rows away.
func (self *sidecarSessionsState) dropRows() {
	self.list = sidecarWindow[SidecarSessionRow]{}
	self.listRead = sidecarRead{}
	self.groups = NewSidecarSessionGroupList()
	self.devices = NewSidecarSessionDeviceList()
	self.sessionCount = 0
	self.joinDeniedBy = ""
}

// Forgets the runs that the rows are of.
func (self *SidecarSessionsViewController) dropRuns() {
	self.runs = nil
	self.shownRuns = nil
	self.sessions = nil
	self.pages.shown.Store(nil)
	self.list.asks.drop()
}

// Makes the rows again from what is held, from the first of them when they are others than before.
func (self *SidecarSessionsViewController) show(others bool) {
	if self.runs == nil {
		return
	}
	scope := self.scope
	self.sessions = newSidecarSessions(&scope, self.runs, "")
	rows := self.sessions
	switch {
	case self.found != nil:
		rows = self.sessions.matching(self.found.matches, self.deviceId)
	case self.deviceId != "":
		if self.shownRuns == nil {
			self.shownRuns = self.runs.on(self.deviceId)
		}
		rows = newSidecarSessions(&scope, self.shownRuns, self.deviceId)
	}
	self.pages.shown.Store(&sidecarSessionsShown{
		rows:         rows,
		groups:       rows.groups(),
		devices:      self.sessions.devices(),
		sessionCount: self.sessions.count(),
		joinDeniedBy: scope.joinDeniedBy,
	})
	if others {
		self.list.openNewest()
	} else {
		self.list.open()
	}
}

// Searches for the words, once they rested for wait.
func (self *SidecarSessionsViewController) runSearch(wait time.Duration) {
	query := self.current().query
	self.change(func(state *sidecarSessionsState) {
		state.search = SidecarSessionSearchRunning
	})
	sidecarViewAsk(self.sidecarView, &self.searches, func(ctx context.Context) (*sidecarSessionsFound, error) {
		if 0 < wait {
			if err := sidecarViewWait(ctx, wait); err != nil {
				return nil, err
			}
		}
		return self.source.search(ctx, query)
	}, func(found *sidecarSessionsFound, err error) {
		search := SidecarSessionSearchComplete
		switch {
		case err != nil || found == nil:
			// rows for other words would read as these words' matches
			found = &sidecarSessionsFound{}
			search = SidecarSessionSearchFailed
		case found.unavailable && len(found.matches) == 0:
			search = SidecarSessionSearchUnavailable
		case found.partial || found.unavailable:
			search = SidecarSessionSearchPartial
		}
		self.found = found
		self.change(func(state *sidecarSessionsState) {
			state.search = search
		})
		self.show(true)
	})
}

func (self *SidecarSessionsViewController) openAgent(agentId string) {
	self.change(func(state *sidecarSessionsState) {
		state.openAgentId = agentId
	})
}

// Finds the session of the run that was opened from elsewhere in what a read made since said: err is that read's, and
// read is nil when it said nothing.
func (self *SidecarSessionsViewController) place(read *sidecarSessionsRead, err error) {
	runId := self.openingRunId
	if runId == "" {
		return
	}
	self.openingRunId = ""
	if read == nil {
		self.refuseSwitch(sidecarErrorIdOf(err))
		return
	}
	sessions := self.sessions
	if err != nil {
		// the history was not read, and an agent here that runs this very run is still found
		scope := self.scope
		sessions = newSidecarSessions(&scope, newSidecarSessionRunsOf(nil, true), "")
	}
	index := sessions.sessionIndexOf(runId)
	if index < 0 && err == nil {
		// a helper's run, which the list leaves out, is opened from its own card
		scope := self.scope
		sessions = newSidecarSessions(&scope, newSidecarSessionRunsOf(self.runs.runs, true), "")
		index = sessions.sessionIndexOf(runId)
	}
	if index < 0 {
		errorId := SidecarSessionErrorNotFound
		if err != nil {
			errorId = sidecarErrorIdOf(err)
		}
		self.refuseSwitch(errorId)
		return
	}
	row := sessions.row(index)
	switch {
	case row.HarnessId != "":
		self.refuseSwitch(SidecarSessionErrorHeld)
	case row.AgentId != "":
		self.endSwitch()
		self.openAgent(row.AgentId)
	case row.Action == SidecarSessionActionSwitch && 0 < self.liveReads:
		self.planSwitch()
	case row.Action == SidecarSessionActionSwitch:
		self.openSwitch(row)
	case 0 < self.liveReads && self.findLive(runId):
	default:
		self.refuseSwitch(SidecarSessionErrorLiveUnknown)
	}
}

// Looks for the session chosen among the agents here, soon, since the plan says that it is live on this device: after the
// app's start the harness opens again by itself what was open. False once it was looked for often enough.
func (self *SidecarSessionsViewController) findLive(runId string) bool {
	if self.settings.HolderReadCount <= self.liveReads {
		return false
	}
	wait := time.Duration(0)
	if 0 < self.liveReads {
		wait = self.settings.HolderReadDelay
	}
	self.liveReads += 1
	reads := self.liveReads
	go func() {
		if 0 < wait && sidecarViewWait(self.ctx, wait) != nil {
			return
		}
		self.do(func() {
			switching := self.current().switching
			if !self.stopped && reads == self.liveReads && switching != nil && switching.Key == runId && switching.State == SidecarSessionSwitchPlanning {
				self.openingRunId = runId
				self.readSessions(false)
			}
		})
	}()
	return true
}

// Sets what is planned; nil for nothing.
func (self *SidecarSessionsViewController) setSwitch(switching *SidecarSessionSwitch) {
	self.change(func(state *sidecarSessionsState) {
		state.switching = switching
	})
}

// Changes a copy of what is planned, if anything is.
func (self *SidecarSessionsViewController) changeSwitch(change func(switching *SidecarSessionSwitch)) {
	self.change(func(state *sidecarSessionsState) {
		if state.switching != nil {
			switching := *state.switching
			change(&switching)
			state.switching = &switching
		}
	})
}

func (self *SidecarSessionsViewController) refuseSwitch(errorId string) {
	self.changeSwitch(func(switching *SidecarSessionSwitch) {
		switching.State = SidecarSessionSwitchRefused
		switching.ErrorId = errorId
		switching.CanSwitch = false
	})
}

func (self *SidecarSessionsViewController) endSwitch() {
	self.plans.drop()
	self.openingRunId = ""
	self.liveReads = 0
	self.setSwitch(nil)
}

func (self *SidecarSessionsViewController) openSwitch(row *SidecarSessionRow) {
	self.openingRunId = ""
	self.liveReads = 0
	self.chosenModel = ""
	self.setSwitch(&SidecarSessionSwitch{
		Key:        row.Key,
		Label:      row.Label,
		DeviceId:   row.DeviceId,
		DeviceName: row.DeviceName,
		Here:       row.Here,
	})
	self.planSwitch()
}

// Reads what going on with the session would take, on the model chosen. Nothing is started.
func (self *SidecarSessionsViewController) planSwitch() {
	self.changeSwitch(func(switching *SidecarSessionSwitch) {
		switching.State = SidecarSessionSwitchPlanning
		switching.ErrorId = ""
		switching.CanSwitch = false
	})
	runId, start, model := self.current().switching.Key, self.current().switching.start(), self.chosenModel
	sidecarViewAsk(self.sidecarView, &self.plans, func(ctx context.Context) (*sidecarSessionPlan, error) {
		return self.source.plan(ctx, start, model)
	}, func(plan *sidecarSessionPlan, err error) {
		if notChecked := (*sidecarSessionNotCheckedError)(nil); errors.As(err, &notChecked) {
			self.refuseNotChecked(notChecked)
			return
		}
		if err != nil || plan == nil || plan.runId != start.runId {
			self.refuseSwitch(sidecarErrorIdOf(err))
			return
		}
		deviceId, deviceNames := self.scope.deviceId, self.scope.deviceNames
		if plan.live && deviceId != "" && plan.deviceId == deviceId && self.findLive(runId) {
			return
		}
		self.planCount += 1
		self.changeSwitch(func(switching *SidecarSessionSwitch) {
			switching.Plan = self.planCount
			if plan.deviceId != "" && deviceId != "" {
				switching.DeviceId = plan.deviceId
				switching.DeviceName = deviceNames[plan.deviceId]
				switching.Here = plan.deviceId == deviceId
			}
			switching.OldModel = plan.model
			if model != "" && plan.oldModel != "" {
				switching.OldModel = plan.oldModel
			}
			switching.OldModelHere = plan.oldModelHere
			switching.Model = ""
			if plan.oldModelHere || model != "" {
				switching.Model = plan.model
			}
			switching.ModelName = sidecarModelShownName(nil, switching.Model)
			switching.OldModelName = sidecarModelShownName(nil, switching.OldModel)
			switching.Tainted = plan.tainted
			switching.Private = plan.private
			switching.LimitedUse = plan.limitedUse
			switching.Cut = plan.cut
			switch {
			case plan.live:
				switching.State = SidecarSessionSwitchRefused
				switching.ErrorId = SidecarSessionErrorLive
			case plan.liveUnknown:
				switching.State = SidecarSessionSwitchRefused
				switching.ErrorId = SidecarSessionErrorLiveUnknown
			default:
				switching.State = SidecarSessionSwitchPlanned
				switching.CanSwitch = switching.Model != ""
			}
		})
	})
}

// Says which device's entry nobody checked, and offers the last one before it that was. Nothing starts from there by
// itself.
func (self *SidecarSessionsViewController) refuseNotChecked(notChecked *sidecarSessionNotCheckedError) {
	deviceName := self.scope.deviceNames[notChecked.deviceId]
	self.changeSwitch(func(switching *SidecarSessionSwitch) {
		switching.NotCheckedDeviceId = notChecked.deviceId
		switching.NotCheckedDeviceName = cmp.Or(deviceName, sidecarSessionIdStart(notChecked.deviceId))
		switching.LastChecked, switching.FromLastChecked = notChecked.last, false
	})
	self.refuseSwitch(SidecarSessionErrorNotChecked)
}

// Where the session goes on from: its end, or the last entry that was checked.
func (self *SidecarSessionSwitch) start() sidecarSessionStart {
	if self.FromLastChecked && self.LastChecked != nil {
		return self.LastChecked.start
	}
	return sidecarSessionStart{runId: self.Key}
}

// The answer to a plan that was sent: the bot takes the session's new agent, or the person hears why not.
func (self *SidecarSessionsViewController) switched(agentId string, err error) {
	var readError *sidecarReadError
	var notChecked *sidecarSessionNotCheckedError
	switch {
	case err == nil:
		self.endSwitch()
		if agentId != "" {
			self.openAgent(agentId)
		}
		self.readSessions(false)
	case errors.As(err, &readError) && readError.state != "":
		// the harness closed under it
		self.endSwitch()
		self.readFailed(err)
	case errors.As(err, &notChecked):
		self.refuseNotChecked(notChecked)
	default:
		self.changeSwitch(func(switching *SidecarSessionSwitch) {
			switching.State = SidecarSessionSwitchFailed
			switching.ErrorId = sidecarErrorIdOf(err)
			switching.CanSwitch = true
		})
	}
}

// Changes a copy of the joined session, if one is shown.
func (self *SidecarSessionsViewController) changeJoin(change func(join *SidecarSessionJoin)) {
	self.change(func(state *sidecarSessionsState) {
		if state.join != nil {
			join := *state.join
			change(&join)
			state.join = &join
		}
	})
}

// Links to the device that runs the session. A link of its own, which manages nothing there.
func (self *SidecarSessionsViewController) openJoin(row *SidecarSessionRow) {
	joined := &sidecarSessionJoined{}
	joined.ctx, joined.cancel = context.WithCancel(self.ownerCtx)
	self.joined = joined
	filesElsewhere := self.source.joinedFilesElsewhere()
	self.change(func(state *sidecarSessionsState) {
		state.join = &SidecarSessionJoin{
			Key:            row.Key,
			Label:          row.Label,
			HarnessId:      row.HarnessId,
			DeviceId:       row.HolderDeviceId,
			DeviceName:     row.HolderName,
			State:          SidecarSessionJoinConnecting,
			FilesElsewhere: filesElsewhere,
		}
	})
	self.joinList.openNewest()
	receive := func(message *sidecarSessionMessage) {
		self.do(func() {
			self.joinSaid(joined, message)
		})
	}
	sidecarViewSend(self.sidecarView, &self.joinSends, func(context.Context) (struct{}, error) {
		link, err := self.source.join(joined.ctx, row.HarnessId, row.Key, receive)
		joined.link = link
		return struct{}{}, err
	}, func(_ struct{}, err error) {
		switch {
		case self.joined != joined:
		case err != nil:
			self.endJoin()
			self.changeJoin(func(join *SidecarSessionJoin) {
				join.ErrorId = sidecarErrorIdOf(err)
			})
		default:
			self.changeJoin(func(join *SidecarSessionJoin) {
				join.State = SidecarSessionJoinLive
			})
		}
	})
}

// A message of the joined session, nil for the end of its link.
func (self *SidecarSessionsViewController) joinSaid(joined *sidecarSessionJoined, message *sidecarSessionMessage) {
	if self.joined != joined {
		return
	}
	if message == nil || !self.checkMember() {
		self.endJoin()
		return
	}
	if message.sequence <= joined.sequence || strings.TrimSpace(message.text) == "" {
		return
	}
	joined.sequence = message.sequence
	self.joinMessages.add(message, self.settings)
	self.joinList.put(sidecarSessionJoinRowOf(message))
}

// The link ended: its text goes, and the person hears that it did.
func (self *SidecarSessionsViewController) endJoin() {
	self.closeJoin()
	self.change(func(state *sidecarSessionsState) {
		state.joinList = sidecarWindow[SidecarSessionJoinRow]{}
	})
	self.changeJoin(func(join *SidecarSessionJoin) {
		join.State = SidecarSessionJoinEnded
		join.Sending = false
	})
}

// The person or the screen left it.
func (self *SidecarSessionsViewController) leaveJoin() {
	self.closeJoin()
	self.change(func(state *sidecarSessionsState) {
		state.join = nil
		state.joinList = sidecarWindow[SidecarSessionJoinRow]{}
	})
}

// Ends the link. It waits for what is on its way there, and the next join waits for it: the two may be to one device.
func (self *SidecarSessionsViewController) closeJoin() {
	joined := self.joined
	if joined == nil {
		return
	}
	self.joined = nil
	self.joinList.asks.drop()
	self.joinMessages.clear()
	joined.cancel()
	// whoever is signed in now, so not a send of the view's
	self.joinSends.add(func() {
		if joined.link != nil {
			joined.link.close()
		}
	})
}

// The id of a refusal, "" for one without.
func sidecarErrorIdOf(err error) string {
	if reason := sidecarVaultWaiting(err); reason != "" {
		return reason
	}
	var readError *sidecarReadError
	if errors.As(err, &readError) {
		return readError.id
	}
	return ""
}
