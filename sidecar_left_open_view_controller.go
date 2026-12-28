//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_left_open_view_controller.go -- what is left open: the indicator over the bot (DESIGN-UI.md's T1), its page
// (T35), and the review of a Finish (T36), a Drop (T37) or a Restore before it is made.
//
// Nothing is done that was not shown. A choice is made on an item's revision and gives a review, which the core builds
// anew; Confirm names the review's version and sends the core's own digest of what it showed, once. A review whose items
// changed meanwhile cannot be confirmed until it is read again.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// What a review does. Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarLeftOpenFinish  = "finish"
	SidecarLeftOpenDrop    = "drop"
	SidecarLeftOpenRestore = "restore"
)

// How a branch is finished.
const (
	SidecarLeftOpenPracticeMerge = "merge"
	SidecarLeftOpenPracticePull  = "pull_request"
)

// What a review still needs of the person.
const (
	SidecarLeftOpenNeedNone = ""
	// a practice for the repository: SetPractice
	SidecarLeftOpenNeedPractice = "practice"
	// words for an answer: SetAnswer
	SidecarLeftOpenNeedAnswer = "answer"
	// choices for a question: Choose and SetOther
	SidecarLeftOpenNeedAnswers = "answers"
)

// What came of a decision.
const (
	SidecarLeftOpenOutcomeDone = "done"
	// what was shown is not so any more: nothing was done
	SidecarLeftOpenOutcomeChanged = "changed"
	// the core or the device would not: read the review again
	SidecarLeftOpenOutcomeRefused = "refused"
	// it never left this device, and can be confirmed again
	SidecarLeftOpenOutcomeOffline = "offline"
	// no answer came. It may have been done, so it is not sent again
	SidecarLeftOpenOutcomeUnknown = "unknown"
)

// The tunables of what is left open.
type sidecarLeftOpenSettings struct {
	// The rows from which a list has a search and filters: past two phone screens, as DESIGN-UI.md's second tier.
	SearchRowCount int
	// How often it is read whether folders are kept, while the page is there, and after a read that failed. Non-positive:
	// not again by itself.
	KeptPollInterval  time.Duration
	KeptRetryInterval time.Duration
	View              *sidecarViewSettings
	List              *sidecarListSettings
}

func defaultSidecarLeftOpenSettings() *sidecarLeftOpenSettings {
	return &sidecarLeftOpenSettings{
		SearchRowCount:    13,
		KeptPollInterval:  sidecarLeftOpenKeptPollInterval,
		KeptRetryInterval: sidecarLeftOpenKeptRetryInterval,
		View:              defaultSidecarViewSettings(),
		List:              defaultSidecarListSettings(),
	}
}

// The review of one decision. Immutable.
type SidecarLeftOpenReview struct {
	// what Confirm and the changes below name, 0 until it is read
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// SidecarLeftOpenFinish, SidecarLeftOpenDrop or SidecarLeftOpenRestore
	Verb string `json:"verb"`
	// the item it is of and its kind, or the group, or neither for the whole list
	ItemKey  string `json:"item_key"`
	Kind     string `json:"kind"`
	GroupKey string `json:"group_key"`
	// the item's own words
	Title     string `json:"title"`
	Untrusted bool   `json:"untrusted"`

	Notes *SidecarLeftOpenNoteList `json:"notes"`
	// what it does, in order: a window of rows
	List *SidecarListWindow         `json:"list"`
	Rows *SidecarLeftOpenEffectList `json:"rows"`
	// of all the rows, whatever they are limited to
	RowCount        int   `json:"row_count"`
	StepCount       int   `json:"step_count"`
	ConflictCount   int   `json:"conflict_count"`
	CommitFileCount int   `json:"commit_file_count"`
	LossCount       int   `json:"loss_count"`
	IgnoredCount    int   `json:"ignored_count"`
	IgnoredBytes    int64 `json:"ignored_bytes"`
	FileCount       int   `json:"file_count"`
	CommitCount     int   `json:"commit_count"`
	StashCount      int   `json:"stash_count"`
	// the rows are limited to these: words, and a SidecarLeftOpenEffect* value or "". A review that is limited cannot be
	// confirmed: all of it is shown first
	CanSearch bool   `json:"can_search"`
	Query     string `json:"query"`
	Filter    string `json:"filter"`

	// a SidecarLeftOpenNeed* value, and why it cannot be confirmed as it is, the core's name for it with what it is about:
	// the name of a device, which can be "", for open_harness, returning and other_device, an enclave's for enclave, a
	// folder for needs_branch and agent_folder, a branch for practice and other_first
	NeedId      string `json:"need_id"`
	BlockedId   string `json:"blocked_id"`
	BlockedText string `json:"blocked_text"`
	// the question with what is chosen so far, nil unless that is needed, and the words written for an answer
	Question *SidecarRunQuestion `json:"question"`
	Answer   string              `json:"answer"`
	// ReviewAnswer can show the answer whole
	CanReviewAnswer bool `json:"can_review_answer"`

	// changes offered, and as they are
	CanSetPractice  bool   `json:"can_set_practice"`
	Practice        string `json:"practice"`
	CanSetAlways    bool   `json:"can_set_always"`
	Always          bool   `json:"always"`
	CanSetClosePull bool   `json:"can_set_close_pull"`
	ClosePull       bool   `json:"close_pull"`

	CanConfirm bool `json:"can_confirm"`
	Confirming bool `json:"confirming"`
	// what came of the last try, a SidecarLeftOpenOutcome* value, "" for none
	OutcomeId string `json:"outcome_id"`
}

// What came of a decision whose review closed. Immutable.
type SidecarLeftOpenOutcome struct {
	// rises with each one
	Number    int64  `json:"number"`
	OutcomeId string `json:"outcome_id"`
	Verb      string `json:"verb"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
}

// What is left open. Immutable. Version rises with every change.
type SidecarLeftOpenSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`

	// the indicator's: what is open, whether something waits on the person for too long, and an unread reminder
	OpenCount     int  `json:"open_count"`
	QuestionCount int  `json:"question_count"`
	WorkCount     int  `json:"work_count"`
	ProblemCount  int  `json:"problem_count"`
	Amber         bool `json:"amber"`
	HasReminder   bool `json:"has_reminder"`
	// a SidecarLeftOpenKept* value: whether this device keeps folders with unsaved work, and how many. Whatever Read says
	KeptId    string `json:"kept_id"`
	KeptCount int    `json:"kept_count"`
	// the one leave to say that nothing is left behind: the review, the folders and the messages that wait for the person
	// (SidecarDeliveriesViewController) were read, and there is nothing
	NothingLeft bool `json:"nothing_left"`
	// of what is open, what waits on the person; and what closed and was dropped lately
	WaitingCount int `json:"waiting_count"`
	ClosedCount  int `json:"closed_count"`
	DroppedCount int `json:"dropped_count"`

	Groups *SidecarLeftOpenGroupList `json:"groups"`
	List   *SidecarListWindow        `json:"list"`
	Rows   *SidecarLeftOpenRowList   `json:"rows"`
	// how many Finish all takes, 0 for none, and while the rows are limited
	FinishCount int `json:"finish_count"`
	// what the rows are limited to: words, and a group
	CanSearch bool   `json:"can_search"`
	Query     string `json:"query"`
	GroupKey  string `json:"group_key"`
	NoMatch   bool   `json:"no_match"`

	// the item that is open, nil for none; Opening while one from another screen is looked up, and Gone once it was not
	// there
	Item    *SidecarLeftOpenItem `json:"item"`
	Opening bool                 `json:"opening"`
	Gone    bool                 `json:"gone"`

	Review  *SidecarLeftOpenReview  `json:"review"`
	Outcome *SidecarLeftOpenOutcome `json:"outcome"`
}

type SidecarLeftOpenListener interface {
	LeftOpenChanged()
}

// What the person chose, for the core to resolve anew. A value.
type sidecarLeftOpenChoice struct {
	verb string
	// one item, or a repository's work, or all of it, or a backlog
	itemKey     string
	all         bool
	repository  string
	backlog     string
	practice    string
	always      bool
	closePull   bool
	recommended bool
	answer      string
	answers     []sidecarRunQuestionAnswer
}

// What the core shows of a choice before it is confirmed. Immutable.
type sidecarLeftOpenPreview struct {
	// the core's, over all it showed, "" for one that cannot be confirmed
	digest      string
	title       string
	untrusted   bool
	notes       []SidecarLeftOpenNote
	effects     []*SidecarLeftOpenEffect
	needId      string
	blockedId   string
	blockedText string
	question    *sidecarRunQuestionAsked
	canAlways   bool
	canClose    bool
}

// Its item is of another program, run or version than was asked for, or it is gone.
var errSidecarLeftOpenChanged = errors.New("what is left open changed since it was shown")

// Where what is left open is read and decided. Its calls are made off the controller's goroutine.
type sidecarLeftOpenSource interface {
	// calls changed, on any goroutine, once at first and whenever a read would answer another way
	watch(changed func()) Sub
	read(ctx context.Context) (*sidecarLeftOpenAnswer, error)
	// how many folders with unsaved work this device keeps, an error where that can't be told, and
	// errSidecarViewUnavailable where there is no Bot
	keptCount(ctx context.Context) (int, error)
	// tells whether no message that a run would send waits for the person (SidecarDeliveriesViewController's), on any
	// goroutine, once it is known and at each change
	watchNoneHeld(told func(none bool)) Sub
	// the person saw the reminder
	acknowledge(ctx context.Context, notice string) error
	preview(ctx context.Context, choice *sidecarLeftOpenChoice) (*sidecarLeftOpenPreview, error)
	// makes the choice if its preview still has the digest. errSidecarLeftOpenChanged when it does not, and
	// errSidecarLeftOpenUnsure when no answer came
	apply(ctx context.Context, choice *sidecarLeftOpenChoice, digest string) error
}

var errSidecarLeftOpenUnsure = errors.New("no answer came to the decision")

// An item that another screen names: a problem of a program, or work of a run.
type sidecarLeftOpenLink struct {
	itemKey   string
	programId string
	runId     string
	agentId   string
}

func (self *sidecarLeftOpenLink) leadsTo(item *sidecarLeftOpenItem) bool {
	switch {
	case item == nil || !item.isOpen():
		return false
	case self.programId != "":
		return item.row.Kind == SidecarLeftOpenProblem && item.programId == self.programId && 0 < len(item.runIds)
	}
	return item.row.Kind == SidecarLeftOpenWork && item.row.RunId == self.runId && item.row.AgentId == self.agentId && item.row.CanFinish
}

// A decision that is under review. Immutable: a change is another value.
type sidecarLeftOpenReviewing struct {
	// rises with each choice, and so does a reading's
	number int64
	choice sidecarLeftOpenChoice
	// the versions of what it is about, as the person saw them
	scope    string
	kind     string
	groupKey string
	// of number, nil until it is read
	reading *sidecarLeftOpenReading
	draft   []sidecarRunQuestionAnswer
	answer  string

	confirming bool
	outcomeId  string
}

// One reading of a review.
type sidecarLeftOpenReading struct {
	// the reviewing's number, and the reading's own version
	number  int64
	version int64
	// its counts alone
	counts SidecarLeftOpenReview
	*sidecarLeftOpenPreview
}

type sidecarLeftOpenState struct {
	read   sidecarRead
	answer *sidecarLeftOpenAnswer
	kept   sidecarLeftOpenKept
	// no message that a run would send waits for the person
	noneHeld bool
	// how many items of each group have the words that the rows are limited to
	matches map[string]int
	window  sidecarWindow[SidecarLeftOpenRow]
	query   string
	group   string

	itemKey string
	link    *sidecarLeftOpenLink
	gone    bool

	review       *sidecarLeftOpenReviewing
	reviewRead   sidecarRead
	effects      sidecarWindow[SidecarLeftOpenEffect]
	reviewQuery  string
	reviewFilter string
	outcome      SidecarLeftOpenOutcome
}

// The controller. Its methods are safe for concurrent use; its fields are its goroutine's.
type SidecarLeftOpenViewController struct {
	*sidecarView[sidecarLeftOpenState]

	source      sidecarLeftOpenSource
	settings    *sidecarLeftOpenSettings
	pages       *sidecarLeftOpenPages
	list        *sidecarList[sidecarLeftOpenState, SidecarLeftOpenRow]
	effectPages *sidecarLeftOpenEffectPages
	effectList  *sidecarList[sidecarLeftOpenState, SidecarLeftOpenEffect]
	sends       sidecarViewSends
	reminders   sidecarViewSends
	news        sidecarViewPace
	keptReads   sidecarViewAsks
	// a read of the kept folders is out, and news came since
	keptReading bool
	keptAgain   bool

	reviewCount int64
	looking     bool
	// the reminder of the last read, and the one that was said to be seen
	notice string
	seen   string
}

func newSidecarLeftOpenViewController(
	ownerCtx context.Context,
	source sidecarLeftOpenSource,
	member sidecarViewMember,
	settings *sidecarLeftOpenSettings,
) *SidecarLeftOpenViewController {
	self := &SidecarLeftOpenViewController{
		source:      source,
		settings:    settings,
		effectPages: &sidecarLeftOpenEffectPages{source: source},
	}
	self.pages = &sidecarLeftOpenPages{source: source, answered: func(answer *sidecarLeftOpenAnswer) {
		self.do(func() {
			self.notice = answer.notice
			self.sayMissed()
		})
	}}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarLeftOpenState{}, sidecarViewHooks[sidecarLeftOpenState]{
		member: member,
		left: func(state *sidecarLeftOpenState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: func() {
			self.startKept()
			self.keep(source.watchNoneHeld(func(none bool) {
				self.do(func() {
					self.change(func(state *sidecarLeftOpenState) { state.noneHeld = none })
				})
			}))
			sidecarViewFollow(self.sidecarView, &self.news, source.watch, func() { self.reread(false) })
			if review := self.current().review; review != nil && (review.reading == nil || review.reading.number != review.number) {
				// it was being read when the page was left
				self.effectList.open()
			}
		},
		stop: func() {
			self.looking = false
			self.pages.keep(nil)
		},
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarLeftOpenState, SidecarLeftOpenRow]{
		source:      self.pages,
		settings:    settings.List,
		windowOf:    func(state *sidecarLeftOpenState) *sidecarWindow[SidecarLeftOpenRow] { return &state.window },
		readOf:      func(state *sidecarLeftOpenState) *sidecarRead { return &state.read },
		compare:     compareSidecarLeftOpenRows,
		newestFirst: true,
		setFacts:    func(state *sidecarLeftOpenState, facts any) { state.came(facts.(*sidecarLeftOpenFacts)) },
	})
	self.effectList = newSidecarList(self.sidecarView, sidecarListConfig[sidecarLeftOpenState, SidecarLeftOpenEffect]{
		source:      self.effectPages,
		settings:    settings.List,
		windowOf:    func(state *sidecarLeftOpenState) *sidecarWindow[SidecarLeftOpenEffect] { return &state.effects },
		readOf:      func(state *sidecarLeftOpenState) *sidecarRead { return &state.reviewRead },
		compare:     compareSidecarLeftOpenEffects,
		newestFirst: true,
		setFacts:    func(state *sidecarLeftOpenState, facts any) { state.reviewCame(facts.(*sidecarLeftOpenReading)) },
	})
	return self
}

func (self *SidecarLeftOpenViewController) AddListener(listener SidecarLeftOpenListener) Sub {
	return self.listen(listener.LeftOpenChanged)
}

// Sets what a read said, and settles what the person has open by it.
func (self *sidecarLeftOpenState) came(facts *sidecarLeftOpenFacts) {
	self.matches = facts.matches
	answer := facts.answer
	if answer == self.answer {
		return
	}
	self.answer = answer
	if self.itemKey != "" && answer.item(self.itemKey) == nil {
		self.itemKey = ""
		self.gone = true
	}
	if link := self.link; link != nil {
		self.link = nil
		if link.leadsTo(answer.item(link.itemKey)) {
			self.itemKey = link.itemKey
		} else {
			self.gone = true
		}
	}
	if review := self.review; review != nil && !review.confirming && review.canTryAgain() && answer.scope(&review.choice) != review.scope {
		next := *review
		next.outcomeId = SidecarLeftOpenOutcomeChanged
		self.review = &next
	}
}

// Sets what the core shows of the choice, if it is still that one.
func (self *sidecarLeftOpenState) reviewCame(reading *sidecarLeftOpenReading) {
	review := self.review
	if review == nil || review.number != reading.number || review.reading == reading {
		return
	}
	next := *review
	next.reading = reading
	if question := reading.question; question != nil && len(next.draft) != len(question.parts) {
		next.draft = make([]sidecarRunQuestionAnswer, len(question.parts))
	}
	self.review = &next
}

// The items a choice takes, each with the version that was shown: another string when any of them changed.
func (self *sidecarLeftOpenAnswer) scope(choice *sidecarLeftOpenChoice) string {
	scope := strings.Builder{}
	for _, item := range self.items {
		isIn := false
		switch {
		case choice.itemKey != "":
			isIn = item.row.Key == choice.itemKey
		case choice.backlog != "":
			group := self.group(item.row.GroupKey)
			isIn = group != nil && group.backlog == choice.backlog
		case choice.all:
			isIn = item.finishesInBatch() && (choice.repository == "" || choice.repository == item.row.Repository)
		}
		if isIn {
			scope.WriteString(item.row.Key + " " + item.row.Revision + " " + item.row.State + "\n")
		}
	}
	return scope.String()
}

// Whether Finish all takes it.
func (self *sidecarLeftOpenItem) finishesInBatch() bool {
	return self.row.Kind == SidecarLeftOpenWork && self.row.CanFinish
}

// The snapshot with every row held. An app that draws many of them asks GetSnapshotSince.
func (self *SidecarLeftOpenViewController) GetSnapshot() *SidecarLeftOpenSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, its lists as what changed since version, the last snapshot the app holds; 0 for none.
func (self *SidecarLeftOpenViewController) GetSnapshotSince(version int64) *SidecarLeftOpenSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := &SidecarLeftOpenSnapshot{
		Version:  nowVersion,
		Read:     now.read.snapshot(),
		Groups:   NewSidecarLeftOpenGroupList(),
		Rows:     NewSidecarLeftOpenRowList(),
		Query:    now.query,
		GroupKey: now.group,
		Opening:  now.link != nil,
		Gone:     now.gone,

		KeptId:      now.kept.id,
		KeptCount:   now.kept.count,
		NothingLeft: now.nothingLeft(),
	}
	if now.outcome.Number != 0 {
		outcome := now.outcome
		snapshot.Outcome = &outcome
	}
	var heldRows *sidecarWindow[SidecarLeftOpenRow]
	if held != nil {
		heldRows = &held.window
	}
	snapshot.List = sidecarListWindowOf(&now.window, heldRows, snapshot.Rows.Add)
	if answer := now.answer; answer != nil && now.read.hidden == "" {
		snapshot.QuestionCount = answer.questionCount
		snapshot.WorkCount = answer.workCount
		snapshot.ProblemCount = answer.problemCount
		snapshot.OpenCount = answer.questionCount + answer.workCount + answer.problemCount
		snapshot.Amber = answer.amber
		snapshot.HasReminder = answer.notice != ""
		snapshot.WaitingCount = answer.waitingCount
		snapshot.ClosedCount = answer.closedCount
		snapshot.DroppedCount = answer.droppedCount
		isLimited := now.query != "" || now.group != ""
		// a short list that is limited still has what clears it
		snapshot.CanSearch = self.settings.SearchRowCount <= len(answer.items) || isLimited
		if !isLimited {
			snapshot.FinishCount = answer.finishCount
		}
		for _, group := range answer.groups {
			shown := *group
			shown.MatchCount = now.matches[group.Key]
			if isLimited {
				// a part of a group is not decided as the whole
				shown.FinishCount = 0
				shown.CanDropAll = false
			}
			snapshot.Groups.Add(&shown)
		}
		snapshot.NoMatch = isLimited && now.window.empty() && 0 < len(answer.items) && now.read.answered
		if item := answer.item(now.itemKey); item != nil {
			snapshot.Item = item.shown()
		}
		snapshot.Review = self.reviewOf(now, held)
	}
	return snapshot
}

func sidecarLeftOpenWords(query string) string {
	return strings.ToLower(strings.TrimSpace(query))
}

func (self *SidecarLeftOpenViewController) reviewOf(now *sidecarLeftOpenState, held *sidecarLeftOpenState) *SidecarLeftOpenReview {
	review := now.review
	if review == nil {
		return nil
	}
	reading := review.reading
	shown := &SidecarLeftOpenReview{}
	if reading != nil {
		*shown = reading.counts
	}
	shown.Read = now.reviewRead.snapshot()
	shown.Verb = review.choice.verb
	shown.ItemKey = review.choice.itemKey
	shown.Kind = review.kind
	shown.GroupKey = review.groupKey
	shown.Notes = NewSidecarLeftOpenNoteList()
	shown.Rows = NewSidecarLeftOpenEffectList()
	shown.Query = now.reviewQuery
	shown.Filter = now.reviewFilter
	shown.Answer = review.answer
	shown.Practice = review.choice.practice
	shown.Always = review.choice.always
	shown.ClosePull = review.choice.closePull
	shown.Confirming = review.confirming
	shown.OutcomeId = review.outcomeId
	var heldEffects *sidecarWindow[SidecarLeftOpenEffect]
	if held != nil && held.review != nil && held.review.number == review.number {
		heldEffects = &held.effects
	}
	shown.List = sidecarListWindowOf(&now.effects, heldEffects, shown.Rows.Add)
	if reading == nil {
		return shown
	}
	isCurrent := now.review.isCurrent(&now.reviewRead)
	shown.Version = reading.version
	shown.Title = reading.title
	shown.Untrusted = reading.untrusted
	shown.NeedId = reading.needId
	shown.BlockedId = reading.blockedId
	shown.BlockedText = reading.blockedText
	for _, note := range reading.notes {
		shown.Notes.Add(&note)
	}
	shown.CanSearch = self.settings.SearchRowCount <= len(reading.effects) || now.reviewQuery != "" || now.reviewFilter != ""
	if reading.question != nil {
		shown.Question = review.card()
		shown.Question.CanSend = isCurrent && shown.Question.CanSend
	}
	shown.CanSetPractice = isCurrent && reading.needId == SidecarLeftOpenNeedPractice && (review.choice.itemKey != "" || review.choice.repository != "")
	shown.CanSetAlways = isCurrent && reading.digest != "" && (reading.canAlways || review.choice.always)
	shown.CanSetClosePull = isCurrent && reading.digest != "" && (reading.canClose || review.choice.closePull)
	shown.CanReviewAnswer = isCurrent && review.answers() != nil
	shown.CanConfirm = isCurrent && reading.digest != "" && now.reviewQuery == "" && now.reviewFilter == ""
	return shown
}

// Whether what was read is of the choice as it is, and can be decided on.
func (self *sidecarLeftOpenReviewing) isCurrent(read *sidecarRead) bool {
	return self.reading != nil && self.reading.number == self.number && read.hidden == "" && read.answered &&
		!read.refreshing && !read.failed && !self.confirming && self.canTryAgain()
}

// Whether nothing came of it yet: it was not tried, or never left this device.
func (self *sidecarLeftOpenReviewing) canTryAgain() bool {
	return self.outcomeId == "" || self.outcomeId == SidecarLeftOpenOutcomeOffline
}

// The question with the person's draft.
func (self *sidecarLeftOpenReviewing) card() *SidecarRunQuestion {
	entry := &sidecarRunQuestionEntry{question: self.reading.question, waiting: true, draft: self.draft}
	return entry.card()
}

// The choice with the answer the person gave, nil when it needs none or has none yet.
func (self *sidecarLeftOpenReviewing) answers() *sidecarLeftOpenChoice {
	choice := self.choice
	switch {
	case self.reading == nil:
		return nil
	case self.reading.needId == SidecarLeftOpenNeedAnswer:
		if strings.TrimSpace(self.answer) == "" {
			return nil
		}
		choice.answer = self.answer
	case self.reading.needId == SidecarLeftOpenNeedAnswers && self.reading.question != nil:
		if !self.reading.question.takes(self.draft) {
			return nil
		}
		choice.answers = self.draft
	default:
		return nil
	}
	return &choice
}

func (self *SidecarLeftOpenReview) count(effects []*SidecarLeftOpenEffect) {
	self.RowCount = len(effects)
	for _, effect := range effects {
		switch effect.Kind {
		case SidecarLeftOpenEffectStep:
			self.StepCount += 1
			if effect.Step.Conflict {
				self.ConflictCount += 1
			}
		case SidecarLeftOpenEffectCommitFile:
			self.CommitFileCount += 1
		case SidecarLeftOpenEffectLoss:
			self.LossCount += 1
		case SidecarLeftOpenEffectIgnoredFile:
			self.IgnoredCount += 1
			self.IgnoredBytes += effect.ByteCount
		case SidecarLeftOpenEffectFile:
			self.FileCount += 1
		case SidecarLeftOpenEffectCommit:
			self.CommitCount += 1
		case SidecarLeftOpenEffectStash:
			self.StashCount += 1
		}
	}
}

// Reads what is left open again: asked, or as the source said it changed.
func (self *SidecarLeftOpenViewController) reread(asked bool) {
	self.readKept()
	self.pages.keep(nil)
	if self.list.opened {
		self.list.refresh(asked)
	} else {
		self.list.open()
	}
}

// Reads it again, for the person's Retry or pull.
func (self *SidecarLeftOpenViewController) Retry() {
	self.do(func() { self.reread(true) })
}

// Reads the rows after the last one shown.
func (self *SidecarLeftOpenViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

// Reads the rows before the first one again, once they were dropped.
func (self *SidecarLeftOpenViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Whether the person is at the top of the list, as its scrolling says.
func (self *SidecarLeftOpenViewController) SetAtNewest(atNewest bool) {
	self.do(func() { self.list.setAtNewest(atNewest) })
}

// The person looks at the list, not only at the indicator, so its reminder is seen.
func (self *SidecarLeftOpenViewController) SetLooking(looking bool) {
	self.do(func() {
		self.looking = looking
		self.sayMissed()
	})
}

// Says once that the reminder was seen.
func (self *SidecarLeftOpenViewController) sayMissed() {
	notice := self.notice
	if !self.looking || notice == "" || notice == self.seen {
		return
	}
	self.seen = notice
	sidecarViewSend(self.sidecarView, &self.reminders, func(ctx context.Context) (bool, error) {
		return true, self.source.acknowledge(ctx, notice)
	}, func(_ bool, err error) {
		if err != nil && self.seen == notice {
			// said again after the next read
			self.seen = ""
		}
	})
}

// Limits the rows to one group, "" for all, and to those with words in them, as they are typed.
func (self *SidecarLeftOpenViewController) Search(groupKey string, words string) {
	self.do(func() {
		before := self.current()
		self.change(func(state *sidecarLeftOpenState) {
			state.group = groupKey
			state.query = words
		})
		if now := self.current(); now != before {
			self.pages.limitTo(now.group, sidecarLeftOpenWords(now.query))
			self.list.openNewest()
		}
	})
}

// Opens an item of the list.
func (self *SidecarLeftOpenViewController) OpenItem(key string) {
	self.do(func() {
		if self.current().answer.item(key) == nil {
			return
		}
		self.change(func(state *sidecarLeftOpenState) {
			state.itemKey = key
			state.link = nil
			state.gone = false
			state.closeReview()
		})
	})
}

// Opens a problem that a program's runs reported, from the program's page (T14). What is left open is read first.
func (self *SidecarLeftOpenViewController) OpenProblem(programId string, itemKey string) {
	self.follow(&sidecarLeftOpenLink{itemKey: itemKey, programId: programId}, programId != "")
}

// Opens a run's own work, from its page (T29). What is left open is read first.
func (self *SidecarLeftOpenViewController) OpenWork(runId string, agentId string, itemKey string) {
	self.follow(&sidecarLeftOpenLink{itemKey: itemKey, runId: runId, agentId: agentId}, runId != "" && agentId != "")
}

func (self *SidecarLeftOpenViewController) follow(link *sidecarLeftOpenLink, valid bool) {
	self.do(func() {
		if !valid || link.itemKey == "" {
			return
		}
		self.change(func(state *sidecarLeftOpenState) {
			state.itemKey = ""
			state.link = link
			state.gone = false
			state.closeReview()
		})
		self.reread(true)
	})
}

// Closes the review that is open, else the item: Back.
func (self *SidecarLeftOpenViewController) Back() {
	self.do(func() {
		self.change(func(state *sidecarLeftOpenState) {
			if state.review != nil {
				state.closeReview()
				return
			}
			state.itemKey = ""
			state.link = nil
			state.gone = false
		})
	})
}

func (self *sidecarLeftOpenState) closeReview() {
	self.review = nil
	self.reviewRead = sidecarRead{}
	self.effects = sidecarWindow[SidecarLeftOpenEffect]{}
	self.reviewQuery = ""
	self.reviewFilter = ""
}

// Reviews finishing an item as it was shown at revision: its work, the answer to its question, or that its problem is
// fixed.
func (self *SidecarLeftOpenViewController) Finish(key string, revision string) {
	self.reviewItem(key, revision, sidecarLeftOpenChoice{verb: SidecarLeftOpenFinish})
}

// Reviews answering an item's question as recommended.
func (self *SidecarLeftOpenViewController) FinishRecommended(key string, revision string) {
	self.reviewItem(key, revision, sidecarLeftOpenChoice{verb: SidecarLeftOpenFinish, recommended: true})
}

func (self *SidecarLeftOpenViewController) Drop(key string, revision string) {
	self.reviewItem(key, revision, sidecarLeftOpenChoice{verb: SidecarLeftOpenDrop})
}

func (self *SidecarLeftOpenViewController) Restore(key string, revision string) {
	self.reviewItem(key, revision, sidecarLeftOpenChoice{verb: SidecarLeftOpenRestore})
}

func (self *SidecarLeftOpenViewController) reviewItem(key string, revision string, choice sidecarLeftOpenChoice) {
	self.do(func() {
		item := self.current().answer.item(key)
		if item == nil || item.row.Revision != revision {
			return
		}
		choice.itemKey = key
		can := map[string]bool{
			SidecarLeftOpenFinish:  item.row.CanFinish && (!choice.recommended || item.row.CanRecommend),
			SidecarLeftOpenDrop:    item.row.CanDrop,
			SidecarLeftOpenRestore: item.row.CanRestore,
		}
		if can[choice.verb] {
			self.review(choice, item.row.Kind, "")
		}
	})
}

// Reviews finishing all the work of a group, "" for all of the list.
func (self *SidecarLeftOpenViewController) FinishAll(groupKey string) {
	self.do(func() {
		state := self.current()
		if state.answer == nil || state.query != "" || state.group != "" {
			return
		}
		choice := sidecarLeftOpenChoice{verb: SidecarLeftOpenFinish, all: true}
		if groupKey != "" {
			group := state.answer.group(groupKey)
			if group == nil || group.FinishCount == 0 {
				return
			}
			choice.repository = group.Repository
		}
		if state.answer.scope(&choice) != "" {
			self.review(choice, SidecarLeftOpenWork, groupKey)
		}
	})
}

// Reviews dropping a whole group, what a first scan found from before it.
func (self *SidecarLeftOpenViewController) DropAll(groupKey string) {
	self.do(func() {
		state := self.current()
		if group := state.answer.group(groupKey); group != nil && group.CanDropAll && state.query == "" && state.group == "" {
			self.review(sidecarLeftOpenChoice{verb: SidecarLeftOpenDrop, backlog: group.backlog}, SidecarLeftOpenWork, groupKey)
		}
	})
}

// Shows what choice does. One that is on its way to the core is not left for another.
func (self *SidecarLeftOpenViewController) review(choice sidecarLeftOpenChoice, kind string, groupKey string) {
	before := self.current().review
	if before != nil && before.confirming {
		return
	}
	self.reviewCount += 1
	review := &sidecarLeftOpenReviewing{number: self.reviewCount, choice: choice, kind: kind, groupKey: groupKey, scope: self.current().answer.scope(&choice)}
	isSame := before != nil && before.choice.verb == choice.verb && before.choice.itemKey == choice.itemKey && before.groupKey == groupKey
	self.change(func(state *sidecarLeftOpenState) {
		if isSame {
			// the same review with something changed: what is shown stays until it is read
			review.reading, review.draft, review.answer = before.reading, before.draft, before.answer
		} else {
			state.closeReview()
		}
		state.review = review
	})
	now := self.current()
	self.effectPages.begin(review.number, &choice)
	self.effectPages.limitTo(now.reviewFilter, sidecarLeftOpenWords(now.reviewQuery))
	self.effectList.openNewest()
}

// Reads the review again: the conflicts, the losses and the versions as they are now.
func (self *SidecarLeftOpenViewController) RetryReview() {
	self.do(func() {
		if review := self.current().review; review != nil {
			self.review(review.choice, review.kind, review.groupKey)
		}
	})
}

// Reads the review's rows after the last one shown.
func (self *SidecarLeftOpenViewController) LoadOlderOfReview() {
	self.do(self.effectList.loadOlder)
}

// Reads the review's rows before the first one again, once they were dropped.
func (self *SidecarLeftOpenViewController) LoadNewerOfReview() {
	self.do(self.effectList.loadNewer)
}

// Whether the person is at the top of the review, as its scrolling says.
func (self *SidecarLeftOpenViewController) SetAtNewestOfReview(atNewest bool) {
	self.do(func() { self.effectList.setAtNewest(atNewest) })
}

// Limits the review's rows to a kind, a SidecarLeftOpenEffect* value, "" for all, and to those with words in them.
func (self *SidecarLeftOpenViewController) SearchReview(kind string, words string) {
	self.do(func() {
		before := self.current()
		if before.review == nil {
			return
		}
		self.change(func(state *sidecarLeftOpenState) {
			state.reviewFilter = kind
			state.reviewQuery = words
		})
		if now := self.current(); now != before {
			self.effectPages.limitTo(now.reviewFilter, sidecarLeftOpenWords(now.reviewQuery))
			self.effectList.openNewest()
		}
	})
}

// Changes the choice of the review shown at version, and shows what it does then.
func (self *SidecarLeftOpenViewController) amend(version int64, change func(review *SidecarLeftOpenReview, choice *sidecarLeftOpenChoice) bool) {
	self.amendFrom(version, func(_ *sidecarLeftOpenReviewing, review *SidecarLeftOpenReview, choice *sidecarLeftOpenChoice) bool {
		return change(review, choice)
	})
}

// As amend, change with the review as it is held too.
func (self *SidecarLeftOpenViewController) amendFrom(version int64,
	change func(held *sidecarLeftOpenReviewing, review *SidecarLeftOpenReview, choice *sidecarLeftOpenChoice) bool) {
	self.do(func() {
		state := self.current()
		if shown := self.reviewOf(state, nil); shown != nil && shown.Version == version && version != 0 {
			choice := state.review.choice
			if change(state.review, shown, &choice) {
				self.review(choice, state.review.kind, state.review.groupKey)
			}
		}
	})
}

// Finishes the repository's work by a practice, a SidecarLeftOpenPractice* value.
func (self *SidecarLeftOpenViewController) SetPractice(version int64, practice string) {
	self.amend(version, func(review *SidecarLeftOpenReview, choice *sidecarLeftOpenChoice) bool {
		choice.practice = practice
		return review.CanSetPractice && (practice == SidecarLeftOpenPracticeMerge || practice == SidecarLeftOpenPracticePull)
	})
}

// Whether this repository's work finishes without asking from now on.
func (self *SidecarLeftOpenViewController) SetAlways(version int64, always bool) {
	self.amend(version, func(review *SidecarLeftOpenReview, choice *sidecarLeftOpenChoice) bool {
		choice.always = always
		return review.CanSetAlways && review.Always != always
	})
}

// Whether the drop asks, after it, to close the pull request too.
func (self *SidecarLeftOpenViewController) SetClosePull(version int64, closePull bool) {
	self.amend(version, func(review *SidecarLeftOpenReview, choice *sidecarLeftOpenChoice) bool {
		choice.closePull = closePull
		return review.CanSetClosePull && review.ClosePull != closePull
	})
}

// The words the person writes for an answer, as they are typed.
func (self *SidecarLeftOpenViewController) SetAnswer(answer string) {
	self.edit(func(review *sidecarLeftOpenReviewing) { review.answer = answer })
}

// Chooses an option of a part of the question, or with chosen false takes it back.
func (self *SidecarLeftOpenViewController) Choose(part int, option int, chosen bool) {
	self.edit(func(review *sidecarLeftOpenReviewing) {
		if question := review.question(part); question != nil {
			review.draft = slices.Clone(review.draft)
			review.draft[part], _ = question.choose(review.draft[part], option, chosen)
		}
	})
}

// Answers a part of the question with the person's own words, or with chosen false with its choices again.
func (self *SidecarLeftOpenViewController) SetOther(part int, chosen bool, text string) {
	self.edit(func(review *sidecarLeftOpenReviewing) {
		if review.question(part) != nil {
			review.draft = slices.Clone(review.draft)
			review.draft[part] = review.draft[part].withOther(chosen, text)
		}
	})
}

func (self *sidecarLeftOpenReviewing) question(part int) *sidecarRunQuestionPart {
	if self.reading == nil || self.reading.question == nil || part < 0 || len(self.draft) <= part {
		return nil
	}
	return &self.reading.question.parts[part]
}

func (self *SidecarLeftOpenViewController) edit(change func(review *sidecarLeftOpenReviewing)) {
	self.do(func() {
		if review := self.current().review; review != nil && !review.confirming {
			next := *review
			change(&next)
			self.change(func(state *sidecarLeftOpenState) { state.review = &next })
		}
	})
}

// Shows the whole answer the person gave, before it is sent.
func (self *SidecarLeftOpenViewController) ReviewAnswer(version int64) {
	self.amendFrom(version, func(held *sidecarLeftOpenReviewing, review *SidecarLeftOpenReview, choice *sidecarLeftOpenChoice) bool {
		answered := held.answers()
		if !review.CanReviewAnswer || answered == nil {
			return false
		}
		*choice = *answered
		return true
	})
}

// Makes the choice as the review of version shows it.
func (self *SidecarLeftOpenViewController) Confirm(version int64) {
	self.do(func() {
		state := self.current()
		shown := self.reviewOf(state, nil)
		if shown == nil || shown.Version != version || !shown.CanConfirm {
			return
		}
		review := state.review
		self.setReview(review.number, func(review *sidecarLeftOpenReviewing) {
			review.confirming = true
			review.outcomeId = ""
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return true, self.source.apply(ctx, &review.choice, review.reading.digest)
		}, func(_ bool, err error) {
			self.decided(review, shown.Title, sidecarLeftOpenOutcomeOf(err))
		})
	})
}

func sidecarLeftOpenOutcomeOf(err error) string {
	switch {
	case err == nil:
		return SidecarLeftOpenOutcomeDone
	case errors.Is(err, errSidecarLeftOpenChanged):
		return SidecarLeftOpenOutcomeChanged
	case errors.Is(err, errSidecarLeftOpenUnsure):
		return SidecarLeftOpenOutcomeUnknown
	case sidecarIsOffline(err):
		return SidecarLeftOpenOutcomeOffline
	}
	return SidecarLeftOpenOutcomeRefused
}

// A decision was answered. It is said in its review while that is open, else apart.
func (self *SidecarLeftOpenViewController) decided(review *sidecarLeftOpenReviewing, title string, outcomeId string) {
	self.change(func(state *sidecarLeftOpenState) {
		isOpen := state.review != nil && state.review.number == review.number
		if isOpen && outcomeId != SidecarLeftOpenOutcomeDone {
			next := *state.review
			next.confirming = false
			next.outcomeId = outcomeId
			state.review = &next
			return
		}
		if isOpen {
			state.closeReview()
			state.itemKey = ""
		}
		state.outcome = SidecarLeftOpenOutcome{
			Number: state.outcome.Number + 1, OutcomeId: outcomeId, Verb: review.choice.verb, Kind: review.kind, Title: title,
		}
	})
	self.reread(false)
}

func (self *SidecarLeftOpenViewController) setReview(number int64, change func(review *sidecarLeftOpenReviewing)) {
	self.change(func(state *sidecarLeftOpenState) {
		if state.review != nil && state.review.number == number {
			next := *state.review
			change(&next)
			state.review = &next
		}
	})
}

// What a page of the list says beside its rows.
type sidecarLeftOpenFacts struct {
	answer  *sidecarLeftOpenAnswer
	matches map[string]int
}

// The list's source: the rows that match, out of the one answer all of it comes as. Safe for concurrent use.
type sidecarLeftOpenPages struct {
	source   sidecarLeftOpenSource
	answered func(answer *sidecarLeftOpenAnswer)

	stateLock sync.Mutex
	// nil when it must be read
	answer *sidecarLeftOpenAnswer
	// rises with each keep, so that a read begun before one does not undo it
	generation uint64
	group      string
	words      string
}

// Pages answer from now on, nil to read it again.
func (self *sidecarLeftOpenPages) keep(answer *sidecarLeftOpenAnswer) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answer = answer
	self.generation += 1
}

func (self *sidecarLeftOpenPages) limitTo(group string, words string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.group = group
	self.words = words
}

func (self *sidecarLeftOpenPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarLeftOpenRow]) (*sidecarPage[SidecarLeftOpenRow], error) {
	answer, generation, group, words := func() (*sidecarLeftOpenAnswer, uint64, string, string) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.answer, self.generation, self.group, self.words
	}()
	if answer == nil {
		read, err := self.source.read(ctx)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		answer = read
		answer.settle()
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.generation == generation {
				self.answer = answer
			}
		}()
		self.answered(answer)
	}
	rows := make([]*SidecarLeftOpenRow, 0, len(answer.items))
	matches := map[string]int{}
	for _, item := range answer.items {
		if !item.has(words) {
			continue
		}
		matches[item.row.GroupKey] += 1
		if group == "" || item.row.GroupKey == group {
			rows = append(rows, &item.row)
		}
	}
	page := sidecarPageOf(rows, request, compareSidecarLeftOpenRows)
	page.facts = &sidecarLeftOpenFacts{answer: answer, matches: matches}
	return page, nil
}

// The review's source: the rows that match, out of the one preview of a choice. Safe for concurrent use.
type sidecarLeftOpenEffectPages struct {
	source   sidecarLeftOpenSource
	versions atomic.Int64

	stateLock sync.Mutex
	number    int64
	choice    *sidecarLeftOpenChoice
	reading   *sidecarLeftOpenReading
	kind      string
	words     string
}

// Pages what choice does from now on, whole.
func (self *sidecarLeftOpenEffectPages) begin(number int64, choice *sidecarLeftOpenChoice) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.number = number
	self.choice = choice
	self.reading = nil
}

func (self *sidecarLeftOpenEffectPages) limitTo(kind string, words string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.kind = kind
	self.words = words
}

func (self *sidecarLeftOpenEffectPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarLeftOpenEffect]) (*sidecarPage[SidecarLeftOpenEffect], error) {
	number, choice, reading, kind, words := func() (int64, *sidecarLeftOpenChoice, *sidecarLeftOpenReading, string, string) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.number, self.choice, self.reading, self.kind, self.words
	}()
	if choice == nil {
		return &sidecarPage[SidecarLeftOpenEffect]{}, nil
	}
	if reading == nil {
		preview, err := self.source.preview(ctx, choice)
		if err != nil {
			return nil, err
		}
		reading = &sidecarLeftOpenReading{number: number, version: self.versions.Add(1), sidecarLeftOpenPreview: preview}
		reading.counts.count(preview.effects)
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.number == number {
				self.reading = reading
			}
		}()
	}
	rows := reading.effects
	if kind != "" || words != "" {
		rows = slices.DeleteFunc(slices.Clone(rows), func(effect *SidecarLeftOpenEffect) bool {
			return kind != "" && effect.Kind != kind || !effect.has(words)
		})
	}
	page := sidecarPageOf(rows, request, compareSidecarLeftOpenEffects)
	page.facts = reading
	return page, nil
}
