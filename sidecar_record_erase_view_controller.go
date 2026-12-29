//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_record_erase_view_controller.go -- erasing from the record (owner decision 1614): finding a session or an
// entry, what goes and what stays, the person's yes, and what came of it.
//
//   - A yes is for the entries that were counted when it was given, by the revision of what was shown, and for nothing
//     that was written since. Each act has a yes of its own: what is left of one that stopped is shown and asked again.
//   - What came of an act is what the record says of those entries, never what a lost or a failed answer suggests.
//   - An act once sent isn't taken back. It goes on when the screen closes, and what is left of it goes on by itself
//     on the device whose record it is.

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Where the screen is (SidecarRecordEraseSnapshot.Step).
const (
	// finding what to erase: Rows
	SidecarRecordEraseStepFind = "find"
	// what goes is being counted. Plan, if there is one, is of the choice before
	SidecarRecordEraseStepPlanning = "planning"
	// nothing can be erased: ErrorId says why
	SidecarRecordEraseStepRefused = "refused"
	// Plan is shown, and Erase takes the person's yes
	SidecarRecordEraseStepReview = "review"
	// asked, and it can't be taken back
	SidecarRecordEraseStepErasing = "erasing"
	// the answer failed or was lost, and the record is asked what became of the entries
	SidecarRecordEraseStepChecking = "checking"
	SidecarRecordEraseStepDone     = "done"
	// begun, and it goes on by itself
	SidecarRecordEraseStepGoesOn = "goes_on"
	// some are erased or on their way, and the rest is as it was
	SidecarRecordEraseStepPartial = "partial"
	// nothing was erased
	SidecarRecordEraseStepFailed = "failed"
	// what became of them can't be read now
	SidecarRecordEraseStepUnsure = "unsure"
)

// Why nothing can be erased, or why an erasure stopped (ErrorId). Besides these, the ids of a vault or a storage that
// can't be used now, as in SidecarReadState.ErrorId.
const (
	SidecarRecordEraseErrorOffline = "offline"
	// only an admin of the log erases from it
	SidecarRecordEraseErrorNotAdmin = "not_admin"
	// the device didn't get the person's confirmation
	SidecarRecordEraseErrorNotConfirmed = "not_confirmed"
	// no entry of the record here
	SidecarRecordEraseErrorMissing = "missing"
	// all of it was erased before
	SidecarRecordEraseErrorGone = "gone"
	// an entry that lasts as long as the record, as one that says what was erased
	SidecarRecordEraseErrorForever  = "forever"
	SidecarRecordEraseErrorTooLarge = "too_large"
	// the search index, where the words must go too, can't be reached
	SidecarRecordEraseErrorIndex  = "index_unavailable"
	SidecarRecordEraseErrorFailed = "failed"
)

// What is erased (SidecarRecordErasePlan.Subject and SidecarRecordEraseRow.Kind).
const (
	SidecarRecordEraseSession = "session"
	SidecarRecordEraseMessage = "message"
	SidecarRecordEraseEntry   = "entry"
)

// How much of a session (ScopeId).
const (
	SidecarRecordEraseScopeAll = string(sidecar.RecordEraseRunAll)
	// its messages and their files, and not what its tools and models did
	SidecarRecordEraseScopeContext = string(sidecar.RecordEraseRunContext)
	// the files and long outputs alone
	SidecarRecordEraseScopeFiles = string(sidecar.RecordEraseRunBlobs)
)

// What goes, each with its count (SidecarRecordErasePlan.Goes).
const (
	SidecarRecordEraseGoesMessages = "messages"
	SidecarRecordEraseGoesFiles    = "files"
	SidecarRecordEraseGoesTools    = "tools"
	SidecarRecordEraseGoesModels   = "models"
	SidecarRecordEraseGoesOther    = "other"
)

// What stays, or is cut (SidecarRecordErasePlan.Stays). Those with a count say of how many.
const (
	// the rest of the session, where the person chose a part of it
	SidecarRecordEraseStaysRest = "rest"
	// sessions that go on from this one lose their earlier part. Count
	SidecarRecordEraseStaysRuns = "runs"
	// the sessions of the helpers that worked for this one. Count
	SidecarRecordEraseStaysHelpers = "helpers"
	// messages elsewhere that share a part with one that goes, and lose that part. Count
	SidecarRecordEraseStaysShared = "shared"
	// model calls that stay, without the context that goes. Count
	SidecarRecordEraseStaysCalls = "calls"
	// the session's name beside its other entries in the search index. Count
	SidecarRecordEraseStaysSearch = "search"
	// what the session writes from now on, as it is open
	SidecarRecordEraseStaysOpen = "open"
	// entries of this device that aren't in the record yet
	SidecarRecordEraseStaysUnsent = "unsent"
	// what the Team's record holds of it
	SidecarRecordEraseStaysTeam = "team"
	// what the author's own record holds of an entry of the Team's
	SidecarRecordEraseStaysAuthor = "author"
	// what the bot remembered from it
	SidecarRecordEraseStaysMemory = "memory"
	// the same words in other messages and files
	SidecarRecordEraseStaysWords = "words"
	// exports, backups and copies
	SidecarRecordEraseStaysCopies = "copies"
	// that there was an entry, when, and on which device
	SidecarRecordEraseStaysFacts = "facts"
)

// Where the record is read and erased from. Each method runs off the view's goroutine.
type sidecarRecordEraseSource interface {
	sidecarViewMember
	// the member's runs, with their devices' names by id
	sessions(ctx context.Context) (*sidecarRecordEraseRuns, error)
	search(ctx context.Context, query string) (*sidecar.SessionSearchResult, error)
	// what spec would erase; nothing is erased
	plan(ctx context.Context, spec *sidecar.SessionPruneSpec) (*sidecar.SessionPrunePlan, error)
	// the person's act: exactly the entries that spec names
	erase(ctx context.Context, spec *sidecar.SessionPruneSpec) (*sidecar.SessionPruned, error)
}

type sidecarRecordEraseRuns struct {
	sizes       *sidecar.SessionSizes
	deviceNames map[string]string
}

type SidecarRecordEraseListener interface {
	RecordEraseChanged()
}

// Something to erase, newest first. Immutable.
type SidecarRecordEraseRow struct {
	// what Choose takes
	Key string `json:"key"`
	// SidecarRecordEraseSession, or SidecarRecordEraseEntry for the id that the person typed
	Kind string `json:"kind"`
	// the agent's name, "" for none. A person's or a model's text
	Label string `json:"label"`
	// the device it last ran on, "" when not known
	DeviceName string `json:"device_name"`
	LastMillis int64  `json:"last_millis"`
	// of the session and the runs it goes on from
	ByteCount int64 `json:"byte_count"`
	InUse     bool  `json:"in_use"`
	// a helper's, whose session was erased
	Helper bool `json:"helper"`
}

type SidecarRecordEraseRowList struct {
	exportedList[*SidecarRecordEraseRow]
}

func NewSidecarRecordEraseRowList() *SidecarRecordEraseRowList {
	return &SidecarRecordEraseRowList{
		exportedList: *newExportedList[*SidecarRecordEraseRow](),
	}
}

// One line of what goes or stays. Immutable.
type SidecarRecordEraseLine struct {
	// a SidecarRecordEraseGoes* or SidecarRecordEraseStays* value
	Id string `json:"id"`
	// 0 for a line that counts nothing
	Count int `json:"count"`
}

type SidecarRecordEraseLineList struct {
	exportedList[*SidecarRecordEraseLine]
}

func NewSidecarRecordEraseLineList() *SidecarRecordEraseLineList {
	return &SidecarRecordEraseLineList{
		exportedList: *newExportedList[*SidecarRecordEraseLine](),
	}
}

// What an erasure would take and leave. Immutable.
type SidecarRecordErasePlan struct {
	// of what is shown, for Erase, which refuses any other
	Revision int64 `json:"revision"`
	// SidecarRecordEraseSession, SidecarRecordEraseMessage or SidecarRecordEraseEntry
	Subject string `json:"subject"`
	// see SidecarRecordEraseRow; "" when not known
	Label      string `json:"label"`
	DeviceName string `json:"device_name"`
	// when the newest of it was written, 0 when not known
	LastMillis int64 `json:"last_millis"`
	// it is in the Team's record
	Team bool `json:"team"`
	// how many runs a session takes: itself, those it goes on from, and its helpers' if they go
	RunCount int `json:"run_count"`

	// a SidecarRecordEraseScope* value, and whether the person can choose another (ChooseScope)
	ScopeId        string `json:"scope_id"`
	CanChooseScope bool   `json:"can_choose_scope"`
	// the helpers' sessions, and whether they go too (SetHelpers). 0 for none to ask about
	HelperCount int  `json:"helper_count"`
	WithHelpers bool `json:"with_helpers"`

	// the entries that go, and those among them that others wrote
	EntryCount  int `json:"entry_count"`
	OthersCount int `json:"others_count"`
	// those of it that are erased already or on their way
	BeforeCount int                         `json:"before_count"`
	Goes        *SidecarRecordEraseLineList `json:"goes"`
	Stays       *SidecarRecordEraseLineList `json:"stays"`

	// the whole session can be taken in place of a part of it (TakeSession), and what the Team's record holds of it
	// can be looked at (TakeTeam)
	CanTakeSession bool `json:"can_take_session"`
	CanTakeTeam    bool `json:"can_take_team"`
}

// What the screen draws. Immutable.
type SidecarRecordEraseSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarRecordEraseStep* value
	Step string `json:"step"`

	// finding: the sessions, those that match Query where it has one
	Read  *SidecarReadState `json:"read"`
	Query string            `json:"query"`
	// a SidecarSessionSearch* value
	Search    string                     `json:"search"`
	Rows      *SidecarRecordEraseRowList `json:"rows"`
	MoreCount int                        `json:"more_count"`

	// nil until there is one
	Plan *SidecarRecordErasePlan `json:"plan"`

	// of the last act: the entries that are erased, that are on their way, and that are as they were
	ErasedCount  int `json:"erased_count"`
	PendingCount int `json:"pending_count"`
	LeftCount    int `json:"left_count"`

	// a SidecarRecordEraseError* value, "" for none
	ErrorId  string `json:"error_id"`
	CanErase bool   `json:"can_erase"`
	CanRetry bool   `json:"can_retry"`
}

// The tunables of the screen.
type sidecarRecordEraseSettings struct {
	// The time the words of a search rest before it runs.
	SearchDelay time.Duration
	// The rows shown; more are counted, and a search finds them.
	RowCount int
	// The time until the record is asked again how an erasure that goes on stands.
	CheckInterval time.Duration
}

func defaultSidecarRecordEraseSettings() *sidecarRecordEraseSettings {
	return &sidecarRecordEraseSettings{
		SearchDelay:   300 * time.Millisecond,
		RowCount:      100,
		CheckInterval: 15 * time.Second,
	}
}

// A session, as the person knows one: its newest run with those it goes on from. Immutable.
type sidecarRecordEraseFolded struct {
	runIds     []string
	label      string
	deviceName string
	lastMillis int64
	byteCount  int64
	inUse      bool
	helper     bool
}

// What the person asks to erase. Immutable.
type sidecarRecordEraseAsk struct {
	subject string
	// the session, or the one a message is of; nil when not known
	runId    *sidecar.Id
	entryIds []sidecar.Id
	// nil and "" for the member's own record
	logId   *sidecar.Id
	logName string
	scope   string
	helpers bool
	// an id that the person typed, which may be a run's that no list has
	typed bool
}

func (self *sidecarRecordEraseAsk) spec() *sidecar.SessionPruneSpec {
	if self.subject == SidecarRecordEraseSession {
		return &sidecar.SessionPruneSpec{RunId: self.runId, Scope: sidecar.RecordEraseRunScope(self.scope), Session: true, Helpers: self.helpers,
			LogId: self.logId, LogName: self.logName}
	}
	return &sidecar.SessionPruneSpec{EntryIds: self.entryIds, LogId: self.logId, LogName: self.logName}
}

// The entries that the person's yes was for. Immutable.
type sidecarRecordEraseAct struct {
	logId    sidecar.Id
	entryIds []sidecar.Id
	reason   string
}

func (self *sidecarRecordEraseAct) spec() *sidecar.SessionPruneSpec {
	return &sidecar.SessionPruneSpec{EntryIds: self.entryIds, LogId: &self.logId, Reason: self.reason}
}

// What became of the entries of an act. Immutable.
type sidecarRecordEraseCounts struct {
	erased  int
	pending int
	left    int
}

// The snapshot's state. Immutable.
type sidecarRecordEraseState struct {
	read     sidecarRead
	sessions []*sidecarRecordEraseFolded
	query    string
	search   string
	// the runs that the search found, nil while it has not answered
	found map[string]bool

	step     string
	ask      *sidecarRecordEraseAsk
	plan     *sidecar.SessionPrunePlan
	revision int64
	// of the ask's session, whether or not they go
	helperCount int
	act         *sidecarRecordEraseAct
	counts      sidecarRecordEraseCounts
	errorId     string
}

type SidecarRecordEraseViewController struct {
	*sidecarView[sidecarRecordEraseState]
	source   sidecarRecordEraseSource
	settings *sidecarRecordEraseSettings
	// the other controllers of its Sidecar, nil for none
	recordNews *sidecarRecordNews

	reader   *sidecarReader[sidecarRecordEraseState, *sidecarRecordEraseRuns]
	searches sidecarViewAsks
	plans    sidecarViewAsks
	checks   sidecarViewAsks
	waits    sidecarViewAsks
	acts     sidecarViewSends
}

// Opens the page that erases from the record of the member signed in to api.
func (self *Sidecar) OpenRecordEraseViewController(api *Api) *SidecarRecordEraseViewController {
	view := newSidecarRecordEraseViewController(self.ctx, newSidecarRecordEraseSource(self, api), defaultSidecarViewSettings(), defaultSidecarRecordEraseSettings())
	view.recordNews = &self.recordNews
	return view
}

func newSidecarRecordEraseViewController(
	ownerCtx context.Context,
	source sidecarRecordEraseSource,
	viewSettings *sidecarViewSettings,
	settings *sidecarRecordEraseSettings,
) *SidecarRecordEraseViewController {
	self := &SidecarRecordEraseViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarRecordEraseState{
		step:   SidecarRecordEraseStepFind,
		search: SidecarSessionSearchNone,
	}, sidecarViewHooks[sidecarRecordEraseState]{
		member: source,
		left: func(state *sidecarRecordEraseState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			self.reader.ask(false)
			state := self.current()
			if state.search == SidecarSessionSearchRunning {
				self.runSearch(0)
			}
			switch state.step {
			case SidecarRecordEraseStepPlanning:
				self.runPlan()
			case SidecarRecordEraseStepChecking, SidecarRecordEraseStepUnsure, SidecarRecordEraseStepGoesOn, SidecarRecordEraseStepPartial:
				self.check()
			}
		},
	})
	self.reader = &sidecarReader[sidecarRecordEraseState, *sidecarRecordEraseRuns]{
		view:   self.sidecarView,
		readOf: func(state *sidecarRecordEraseState) *sidecarRead { return &state.read },
		read:   source.sessions,
		set: func(state *sidecarRecordEraseState, runs *sidecarRecordEraseRuns) bool {
			state.sessions = sidecarRecordEraseFold(runs)
			return len(state.sessions) == 0
		},
	}
	return self
}

func (self *SidecarRecordEraseViewController) AddListener(listener SidecarRecordEraseListener) Sub {
	return self.listen(listener.RecordEraseChanged)
}

func (self *SidecarRecordEraseViewController) GetSnapshot() *SidecarRecordEraseSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarRecordEraseSnapshot{
		Version: version, Step: state.step, Read: state.read.snapshot(), Query: state.query, Search: state.search,
		ErasedCount: state.counts.erased, PendingCount: state.counts.pending, LeftCount: state.counts.left, ErrorId: state.errorId,
	}
	snapshot.Rows, snapshot.MoreCount = state.rows(self.settings.RowCount)
	if state.plan != nil {
		snapshot.Plan = state.planShown()
	}
	allowed := state.read.hidden != SidecarReadNotAllowed
	snapshot.CanErase = allowed && state.step == SidecarRecordEraseStepReview && 0 < snapshot.Plan.EntryCount
	switch state.step {
	case SidecarRecordEraseStepRefused, SidecarRecordEraseStepPartial, SidecarRecordEraseStepFailed, SidecarRecordEraseStepUnsure:
		snapshot.CanRetry = allowed && state.errorId != SidecarRecordEraseErrorGone
	}
	return snapshot
}

// Folds the runs into sessions, newest first. A run is one that goes on if a listed one names it; a helper's stands in
// the session it worked for, and by itself once that one is gone. What is erased already is left out.
func sidecarRecordEraseFold(runs *sidecarRecordEraseRuns) []*sidecarRecordEraseFolded {
	sessions := []*sidecarRecordEraseFolded{}
	if runs == nil || runs.sizes == nil {
		return sessions
	}
	byId := map[sidecar.Id]*sidecar.SessionRunSize{}
	for _, run := range runs.sizes.Runs {
		if run != nil && run.RunId != (sidecar.Id{}) && !sidecarSessionRunGone(run) {
			byId[run.RunId] = run
		}
	}
	wentOn := map[sidecar.Id]bool{}
	for _, run := range byId {
		if run.ContinuesRunId != nil && *run.ContinuesRunId != run.RunId {
			wentOn[*run.ContinuesRunId] = true
		}
	}
	for _, run := range byId {
		helped := run.HelperOfRunId != nil && byId[*run.HelperOfRunId] != nil
		if wentOn[run.RunId] || helped {
			continue
		}
		session := &sidecarRecordEraseFolded{
			label:      sidecarSessionLine(run.AgentLabel),
			deviceName: runs.deviceNames[run.WriterSidecarId.String()],
			lastMillis: run.LastMillis,
			helper:     run.HelperOfRunId != nil,
		}
		for part, taken := run, map[sidecar.Id]bool{}; part != nil && !taken[part.RunId]; {
			taken[part.RunId] = true
			session.runIds = append(session.runIds, part.RunId.String())
			session.byteCount += part.ByteCount()
			session.inUse = session.inUse || part.Open || 0 < len(part.ClaimedBy)
			if session.label == "" {
				session.label = sidecarSessionLine(part.AgentLabel)
			}
			if part.ContinuesRunId == nil {
				break
			}
			part = byId[*part.ContinuesRunId]
		}
		sessions = append(sessions, session)
	}
	slices.SortFunc(sessions, func(a *sidecarRecordEraseFolded, b *sidecarRecordEraseFolded) int {
		if a.lastMillis != b.lastMillis {
			if a.lastMillis < b.lastMillis {
				return 1
			}
			return -1
		}
		return strings.Compare(a.runIds[0], b.runIds[0])
	})
	return sessions
}

// The id that the person typed or pasted in place of words, "" for words.
func (self *sidecarRecordEraseState) typedId() string {
	id, err := sidecar.ParseId(self.query)
	if err != nil {
		return ""
	}
	return id.String()
}

func (self *sidecarRecordEraseState) rows(count int) (*SidecarRecordEraseRowList, int) {
	rows := NewSidecarRecordEraseRowList()
	if self.read.hidden != "" {
		return rows, 0
	}
	more := 0
	typedId := self.typedId()
	isRun := false
	words := strings.ToLower(self.query)
	for _, session := range self.sessions {
		found := words == ""
		for _, runId := range session.runIds {
			found = found || self.found[runId] || runId == typedId
			isRun = isRun || runId == typedId
		}
		if !found && !strings.Contains(strings.ToLower(session.label), words) && !strings.Contains(strings.ToLower(session.deviceName), words) {
			continue
		}
		if count <= rows.Len() {
			more += 1
			continue
		}
		rows.Add(&SidecarRecordEraseRow{
			Key: session.runIds[0], Kind: SidecarRecordEraseSession, Label: session.label, DeviceName: session.deviceName,
			LastMillis: session.lastMillis, ByteCount: session.byteCount, InUse: session.inUse, Helper: session.helper,
		})
	}
	if typedId != "" && !isRun {
		rows.Add(&SidecarRecordEraseRow{Key: typedId, Kind: SidecarRecordEraseEntry})
	}
	return rows, more
}

// The session that holds runId, nil for one that isn't listed.
func (self *sidecarRecordEraseState) sessionOf(runId *sidecar.Id) *sidecarRecordEraseFolded {
	if runId == nil {
		return nil
	}
	for _, session := range self.sessions {
		if slices.Contains(session.runIds, runId.String()) {
			return session
		}
	}
	return nil
}

// The line of what goes that counts an entry of kind.
func sidecarRecordEraseGoesOf(kind string) string {
	switch kind {
	case sidecar.RecordKindSessionEntry.String(), sidecar.RecordKindTranscript.String():
		return SidecarRecordEraseGoesMessages
	case sidecar.RecordKindSessionBlob.String(), sidecar.RecordKindBlob.String():
		return SidecarRecordEraseGoesFiles
	case sidecar.RecordKindToolCall.String(), sidecar.RecordKindHookEvent.String():
		return SidecarRecordEraseGoesTools
	case sidecar.RecordKindModelCall.String():
		return SidecarRecordEraseGoesModels
	}
	return SidecarRecordEraseGoesOther
}

// The plan as the screen draws it.
func (self *sidecarRecordEraseState) planShown() *SidecarRecordErasePlan {
	ask, plan := self.ask, self.plan
	isSession := ask.subject == SidecarRecordEraseSession
	shown := &SidecarRecordErasePlan{
		Revision: self.revision, Subject: ask.subject, Team: plan.Team, RunCount: len(plan.RunIds),
		ScopeId: ask.scope, CanChooseScope: isSession, HelperCount: self.helperCount, WithHelpers: ask.helpers,
		Goes: NewSidecarRecordEraseLineList(), Stays: NewSidecarRecordEraseLineList(),
		CanTakeSession: !isSession && ask.runId != nil, CanTakeTeam: isSession && plan.TeamKeeps,
	}
	goes := map[string]int{}
	kept := 0
	for _, item := range plan.Items {
		shown.LastMillis = max(shown.LastMillis, item.TimeMillis)
		if item.Erased || item.Pending {
			shown.BeforeCount += 1
			continue
		}
		shown.EntryCount += 1
		if item.Other {
			shown.OthersCount += 1
		}
		goes[sidecarRecordEraseGoesOf(item.Kind)] += 1
		kept += item.KeptContextCount
	}
	for _, id := range []string{
		SidecarRecordEraseGoesMessages, SidecarRecordEraseGoesFiles, SidecarRecordEraseGoesTools, SidecarRecordEraseGoesModels, SidecarRecordEraseGoesOther,
	} {
		if 0 < goes[id] {
			shown.Goes.Add(&SidecarRecordEraseLine{Id: id, Count: goes[id]})
		}
	}
	impact := plan.Impact
	if impact == nil {
		impact = &sidecar.RecordEraseSessionImpact{}
	}
	session := self.sessionOf(ask.runId)
	if session != nil {
		shown.Label, shown.DeviceName = session.label, session.deviceName
	}
	counted := func(id string, count int) {
		if 0 < count {
			shown.Stays.Add(&SidecarRecordEraseLine{Id: id, Count: count})
		}
	}
	said := func(id string, stays bool) {
		if stays {
			shown.Stays.Add(&SidecarRecordEraseLine{Id: id})
		}
	}
	said(SidecarRecordEraseStaysRest, isSession && ask.scope != SidecarRecordEraseScopeAll)
	counted(SidecarRecordEraseStaysRuns, len(impact.Runs))
	counted(SidecarRecordEraseStaysHelpers, len(impact.Helpers))
	counted(SidecarRecordEraseStaysShared, len(impact.SameAs))
	counted(SidecarRecordEraseStaysCalls, len(impact.Calls))
	counted(SidecarRecordEraseStaysSearch, kept)
	said(SidecarRecordEraseStaysOpen, isSession && !plan.Team && session != nil && session.inUse)
	said(SidecarRecordEraseStaysUnsent, plan.Unsent)
	said(SidecarRecordEraseStaysTeam, plan.TeamKeeps)
	said(SidecarRecordEraseStaysAuthor, plan.Team)
	said(SidecarRecordEraseStaysMemory, isSession && !plan.Team)
	said(SidecarRecordEraseStaysWords, !isSession)
	said(SidecarRecordEraseStaysCopies, true)
	said(SidecarRecordEraseStaysFacts, true)
	return shown
}

// Reads the sessions again, for the person's pull.
func (self *SidecarRecordEraseViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// Sets what to look for: words of a session, or an entry's or a run's id. "" lists every session.
func (self *SidecarRecordEraseViewController) SetQuery(query string) {
	self.do(func() {
		query = strings.TrimSpace(query)
		if query == self.current().query {
			return
		}
		self.searches.drop()
		self.change(func(state *sidecarRecordEraseState) {
			state.query, state.found, state.search = query, nil, SidecarSessionSearchNone
		})
		if query != "" && self.current().typedId() == "" {
			self.runSearch(self.settings.SearchDelay)
		}
	})
}

// Searches again for the same words, for Retry beside a search that failed.
func (self *SidecarRecordEraseViewController) SearchAgain() {
	self.do(func() {
		if state := self.current(); state.query != "" && state.typedId() == "" {
			self.runSearch(0)
		}
	})
}

func (self *SidecarRecordEraseViewController) runSearch(wait time.Duration) {
	query := self.current().query
	self.change(func(state *sidecarRecordEraseState) { state.search = SidecarSessionSearchRunning })
	sidecarViewAsk(self.sidecarView, &self.searches, func(ctx context.Context) (*sidecar.SessionSearchResult, error) {
		if 0 < wait {
			if err := sidecarViewWait(ctx, wait); err != nil {
				return nil, err
			}
		}
		return self.source.search(ctx, query)
	}, func(result *sidecar.SessionSearchResult, err error) {
		found := map[string]bool{}
		search := SidecarSessionSearchComplete
		if err != nil || result == nil {
			search = SidecarSessionSearchFailed
		} else {
			for _, run := range result.Runs {
				if run != nil {
					found[run.RunId.String()] = true
				}
			}
			switch {
			case result.Incomplete == nil:
			case result.Incomplete.HistoryUnavailable && len(found) == 0:
				search = SidecarSessionSearchUnavailable
			default:
				search = SidecarSessionSearchPartial
			}
		}
		self.change(func(state *sidecarRecordEraseState) { state.found, state.search = found, search })
	})
}

// Opens a row of what was found.
func (self *SidecarRecordEraseViewController) Choose(key string) {
	self.do(func() {
		id, err := sidecar.ParseId(key)
		if err != nil {
			return
		}
		if self.current().sessionOf(&id) != nil {
			self.open(&sidecarRecordEraseAsk{subject: SidecarRecordEraseSession, runId: &id, scope: SidecarRecordEraseScopeAll})
			return
		}
		self.open(&sidecarRecordEraseAsk{subject: SidecarRecordEraseEntry, entryIds: []sidecar.Id{id}, typed: true})
	})
}

// Opens a session with the runs it goes on from, by any of its runs, as from the session's own menu.
func (self *SidecarRecordEraseViewController) OpenSession(runId string) {
	self.do(func() {
		if id, err := sidecar.ParseId(runId); err == nil {
			self.open(&sidecarRecordEraseAsk{subject: SidecarRecordEraseSession, runId: &id, scope: SidecarRecordEraseScopeAll})
		}
	})
}

// Opens one message of a run, as from the message's own menu: its SidecarThreadRow's RunId and EntryIds.
func (self *SidecarRecordEraseViewController) OpenMessage(runId string, entryIds string) {
	self.do(func() {
		ask := &sidecarRecordEraseAsk{subject: SidecarRecordEraseMessage}
		if id, err := sidecar.ParseId(runId); err == nil {
			ask.runId = &id
		}
		for _, entryId := range strings.Split(entryIds, ",") {
			id, err := sidecar.ParseId(entryId)
			if err != nil {
				// a part of a message is not what the person pointed at
				return
			}
			ask.entryIds = append(ask.entryIds, id)
		}
		self.open(ask)
	})
}

// Opens an entry of the Team's record, as from what Privacy flags there: its SidecarPrivacyTeamFlag's LogId and EntryId.
func (self *SidecarRecordEraseViewController) OpenTeamEntry(logId string, entryId string) {
	self.do(func() {
		log, logErr := sidecar.ParseId(logId)
		entry, entryErr := sidecar.ParseId(entryId)
		if logErr == nil && entryErr == nil {
			self.open(&sidecarRecordEraseAsk{subject: SidecarRecordEraseEntry, logId: &log, entryIds: []sidecar.Id{entry}})
		}
	})
}

// Chooses how much of the session goes, a SidecarRecordEraseScope* value.
func (self *SidecarRecordEraseViewController) ChooseScope(scopeId string) {
	self.do(func() {
		switch scopeId {
		case SidecarRecordEraseScopeAll, SidecarRecordEraseScopeContext, SidecarRecordEraseScopeFiles:
			self.choose(func(ask *sidecarRecordEraseAsk) { ask.scope = scopeId })
		}
	})
}

// Chooses whether the helpers' sessions go too.
func (self *SidecarRecordEraseViewController) SetHelpers(on bool) {
	self.do(func() {
		self.choose(func(ask *sidecarRecordEraseAsk) { ask.helpers = on })
	})
}

// Changes a choice of the session that is reviewed, and counts again.
func (self *SidecarRecordEraseViewController) choose(change func(ask *sidecarRecordEraseAsk)) {
	state := self.current()
	if state.ask == nil || state.ask.subject != SidecarRecordEraseSession {
		return
	}
	switch state.step {
	case SidecarRecordEraseStepReview, SidecarRecordEraseStepPlanning, SidecarRecordEraseStepRefused:
	default:
		return
	}
	next := *state.ask
	change(&next)
	if next.scope == state.ask.scope && next.helpers == state.ask.helpers {
		return
	}
	self.change(func(state *sidecarRecordEraseState) { state.ask = &next })
	self.runPlan()
}

// Takes the whole session in place of the message that is reviewed.
func (self *SidecarRecordEraseViewController) TakeSession() {
	self.do(func() {
		state := self.current()
		if state.step == SidecarRecordEraseStepReview && state.ask.subject != SidecarRecordEraseSession && state.ask.runId != nil {
			self.open(&sidecarRecordEraseAsk{subject: SidecarRecordEraseSession, runId: state.ask.runId, scope: SidecarRecordEraseScopeAll,
				logId: state.ask.logId, logName: state.ask.logName})
		}
	})
}

// Shows what the Team's record holds of the session, once the person's own is reviewed or erased.
func (self *SidecarRecordEraseViewController) TakeTeam() {
	self.do(func() {
		state := self.current()
		if state.plan == nil || !state.plan.TeamKeeps || state.ask.subject != SidecarRecordEraseSession {
			return
		}
		switch state.step {
		case SidecarRecordEraseStepReview, SidecarRecordEraseStepDone, SidecarRecordEraseStepGoesOn:
			self.open(&sidecarRecordEraseAsk{subject: SidecarRecordEraseSession, runId: state.ask.runId, scope: SidecarRecordEraseScopeAll,
				logName: sidecar.RecordLogNameTeam})
		}
	})
}

// Goes back to finding. What was asked to be erased goes on.
func (self *SidecarRecordEraseViewController) Back() {
	self.do(func() {
		switch self.current().step {
		case SidecarRecordEraseStepFind, SidecarRecordEraseStepErasing, SidecarRecordEraseStepChecking:
			return
		}
		self.dropAsks()
		self.change(func(state *sidecarRecordEraseState) {
			state.step = SidecarRecordEraseStepFind
			state.ask, state.plan, state.act, state.helperCount, state.counts, state.errorId = nil, nil, nil, 0, sidecarRecordEraseCounts{}, ""
		})
		self.reader.ask(false)
	})
}

func (self *SidecarRecordEraseViewController) dropAsks() {
	self.plans.drop()
	self.checks.drop()
	self.waits.drop()
}

// Counts what ask takes, for the person to review.
func (self *SidecarRecordEraseViewController) open(ask *sidecarRecordEraseAsk) {
	switch self.current().step {
	case SidecarRecordEraseStepErasing, SidecarRecordEraseStepChecking:
		// an act has the screen until it is known what came of it
		return
	}
	self.dropAsks()
	self.change(func(state *sidecarRecordEraseState) {
		state.ask, state.plan, state.act, state.helperCount, state.counts = ask, nil, nil, 0, sidecarRecordEraseCounts{}
	})
	self.runPlan()
}

func (self *SidecarRecordEraseViewController) runPlan() {
	ask := self.current().ask
	if ask == nil {
		return
	}
	self.change(func(state *sidecarRecordEraseState) {
		state.step, state.errorId = SidecarRecordEraseStepPlanning, ""
	})
	sidecarViewAskOnce(self.sidecarView, &self.plans, func(ctx context.Context) (*sidecar.SessionPrunePlan, error) {
		return self.source.plan(ctx, ask.spec())
	}, func(plan *sidecar.SessionPrunePlan, err error) {
		if err == nil && plan == nil {
			err = errSidecarRecordEraseUnread
		}
		if err != nil {
			self.change(func(state *sidecarRecordEraseState) {
				state.step, state.errorId, state.plan = SidecarRecordEraseStepRefused, sidecarRecordEraseErrorId(err), nil
			})
			return
		}
		if ask.typed && ask.subject == SidecarRecordEraseEntry && len(plan.Items) == 0 {
			// no entry's: a run's, as one whose messages are erased and that no list has
			runAsk := &sidecarRecordEraseAsk{subject: SidecarRecordEraseSession, runId: &ask.entryIds[0], scope: SidecarRecordEraseScopeAll, typed: true}
			self.change(func(state *sidecarRecordEraseState) { state.ask = runAsk })
			self.runPlan()
			return
		}
		counts, act := sidecarRecordEraseCountsOf(plan), sidecarRecordEraseActOf(plan)
		self.change(func(state *sidecarRecordEraseState) {
			state.plan = plan
			state.revision += 1
			if !ask.helpers {
				state.helperCount = 0
				if plan.Impact != nil {
					state.helperCount = len(plan.Impact.Helpers)
				}
			}
			switch {
			case 0 < counts.left:
				state.step = SidecarRecordEraseStepReview
			case 0 < counts.pending:
				// it was asked before, here or by a command
				state.step, state.act, state.counts = SidecarRecordEraseStepGoesOn, act, counts
			case len(plan.Items) == 0 && (0 < len(plan.Missing) || ask.typed):
				state.step, state.errorId = SidecarRecordEraseStepRefused, SidecarRecordEraseErrorMissing
			default:
				state.step, state.errorId = SidecarRecordEraseStepRefused, SidecarRecordEraseErrorGone
			}
		})
		if self.current().step == SidecarRecordEraseStepGoesOn {
			self.checkLater()
		}
	})
}

// Where the entries of plan stand.
func sidecarRecordEraseCountsOf(plan *sidecar.SessionPrunePlan) sidecarRecordEraseCounts {
	counts := sidecarRecordEraseCounts{}
	for _, item := range plan.Items {
		switch {
		case item.Pending:
			counts.pending += 1
		case item.Erased:
			counts.erased += 1
		default:
			counts.left += 1
		}
	}
	return counts
}

// The entries of plan that an erasure takes; with none left to take, those that are on their way.
func sidecarRecordEraseActOf(plan *sidecar.SessionPrunePlan) *sidecarRecordEraseAct {
	act := &sidecarRecordEraseAct{logId: plan.LogId, reason: sidecar.RecordErasureReasonNamePerson}
	pending := []sidecar.Id{}
	for _, item := range plan.Items {
		switch {
		case item.Pending:
			pending = append(pending, item.EntryId)
		case !item.Erased:
			act.entryIds = append(act.entryIds, item.EntryId)
			if item.Other {
				act.reason = sidecar.RecordErasureReasonNameModeration
			}
		}
	}
	if len(act.entryIds) == 0 {
		act.entryIds = pending
	}
	return act
}

// Erases what the plan of revision counts, for good: the person's yes to exactly that.
func (self *SidecarRecordEraseViewController) Erase(revision int64) {
	self.do(func() {
		state := self.current()
		if state.step != SidecarRecordEraseStepReview || state.plan == nil || state.revision != revision || state.read.hidden == SidecarReadNotAllowed {
			return
		}
		act := sidecarRecordEraseActOf(state.plan)
		self.change(func(state *sidecarRecordEraseState) {
			state.step, state.act, state.counts, state.errorId = SidecarRecordEraseStepErasing, act, sidecarRecordEraseCounts{}, ""
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (*sidecar.SessionPruned, error) {
			return self.source.erase(ctx, act.spec())
		}, func(pruned *sidecar.SessionPruned, err error) {
			if err == nil && pruned != nil && pruned.PendingCount == 0 && len(pruned.Missing) == 0 {
				self.settle(sidecarRecordEraseCounts{erased: len(act.entryIds)}, "")
				return
			}
			errorId := ""
			if err != nil {
				errorId = sidecarRecordEraseErrorId(err)
			}
			self.change(func(state *sidecarRecordEraseState) {
				state.step, state.errorId = SidecarRecordEraseStepChecking, errorId
			})
			self.check()
		})
	})
}

// Asks the record what became of the act's entries.
func (self *SidecarRecordEraseViewController) check() {
	act := self.current().act
	if act == nil {
		return
	}
	self.waits.drop()
	sidecarViewAsk(self.sidecarView, &self.checks, func(ctx context.Context) (*sidecar.SessionPrunePlan, error) {
		return self.source.plan(ctx, act.spec())
	}, func(plan *sidecar.SessionPrunePlan, err error) {
		if err != nil || plan == nil {
			if self.current().step == SidecarRecordEraseStepChecking {
				self.change(func(state *sidecarRecordEraseState) { state.step = SidecarRecordEraseStepUnsure })
			}
			// what was known before stays shown
			self.checkLater()
			return
		}
		counts := sidecarRecordEraseCountsOf(plan)
		counts.left += len(plan.Missing)
		self.settle(counts, self.current().errorId)
	})
}

// Sets what became of the act's entries.
func (self *SidecarRecordEraseViewController) settle(counts sidecarRecordEraseCounts, errorId string) {
	self.change(func(state *sidecarRecordEraseState) {
		state.counts, state.errorId = counts, errorId
		switch {
		case counts.left == 0 && counts.pending == 0:
			state.step, state.errorId = SidecarRecordEraseStepDone, ""
		case counts.left == 0:
			state.step, state.errorId = SidecarRecordEraseStepGoesOn, ""
		case counts.erased == 0 && counts.pending == 0:
			state.step = SidecarRecordEraseStepFailed
		default:
			state.step = SidecarRecordEraseStepPartial
		}
		if state.errorId == "" && (state.step == SidecarRecordEraseStepFailed || state.step == SidecarRecordEraseStepPartial) {
			state.errorId = SidecarRecordEraseErrorFailed
		}
	})
	if 0 < counts.pending {
		self.checkLater()
	}
	// a session that is gone leaves the list
	self.reader.ask(false)
	if 0 < counts.erased+counts.pending {
		self.recordNews.tell(self)
	}
}

// Checks again in a while, as nobody asked for.
func (self *SidecarRecordEraseViewController) checkLater() {
	sidecarViewAsk(self.sidecarView, &self.waits, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.CheckInterval)
	}, func(_ bool, err error) {
		if err == nil {
			self.asking(true, self.check)
		}
	})
}

// Goes on after a failure, by where the screen is: counts again what is left, for a new yes, or asks the record again.
// It never erases.
func (self *SidecarRecordEraseViewController) Retry() {
	self.do(func() {
		switch self.current().step {
		case SidecarRecordEraseStepRefused, SidecarRecordEraseStepPartial, SidecarRecordEraseStepFailed:
			self.dropAsks()
			self.change(func(state *sidecarRecordEraseState) { state.act, state.counts = nil, sidecarRecordEraseCounts{} })
			self.runPlan()
		case SidecarRecordEraseStepUnsure:
			self.change(func(state *sidecarRecordEraseState) { state.step = SidecarRecordEraseStepChecking })
			self.check()
		}
	})
}
