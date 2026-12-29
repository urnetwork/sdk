//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_view_controller.go -- one of the member's agents (DESIGN-UI.md's T8): what it is and does, its newest
// summaries, the threads it is in with their messages, the agents it started, and its runs that this device holds.
//
// Its texts are its own words, with who stands behind them beside it. Its card and its runs are read apart: runs that
// cannot be read hide nothing of the card. What it asks to be approved is SidecarAgentApprovalsViewController's, and End agent
// sidecar_agent_end.go's.

import (
	"cmp"
	"context"
	"slices"
	"sync/atomic"
	"time"

	"github.com/urnetwork/sidecar"
)

// The tunables of an agent's page.
type sidecarAgentSettings struct {
	// The most of each list given, the newest: a page is no archive, and the runs are all in the sessions.
	SummaryCount int
	ThreadCount  int
	ChildCount   int
	RunCount     int
	// The most messages of the open thread, its first and its newest.
	MessageCount int
	// How long after the updates ended they are begun again.
	FollowRetryInterval time.Duration
	View                *sidecarViewSettings
}

func defaultSidecarAgentSettings() *sidecarAgentSettings {
	return &sidecarAgentSettings{
		SummaryCount:        20,
		ThreadCount:         100,
		ChildCount:          100,
		RunCount:            100,
		MessageCount:        200,
		FollowRetryInterval: 15 * time.Second,
		View:                defaultSidecarViewSettings(),
	}
}

// What an agent is and does. Immutable.
type SidecarAgentFacts struct {
	Name     string `json:"name"`
	HostName string `json:"host_name"`
	Harness  string `json:"harness"`
	Model    string `json:"model"`
	// the model as every screen names it, "" where Model is
	ModelName string `json:"model_name"`
	// how much structure its harness gives it, by the harness's own word: "" when its run is not open here
	Strength string `json:"strength"`
	// its session that is open in this device's harness, by the id the harness gave it, "" for none
	OpenAgentId string `json:"open_agent_id"`
	// a SidecarAgentState* value
	State    string `json:"state"`
	Activity string `json:"activity"`
	Task     string `json:"task"`
	// the run its state is of, "" for none
	RunId string `json:"run_id"`
	// the agent that started it, "" for the person
	ParentName string `json:"parent_name"`
	Retired    bool   `json:"retired"`
	// it was stopped: a message starts no turn of it, and it reads what waits at its next prompt. Shown in place of its
	// state
	Stopped bool `json:"stopped"`
	// its words are of a writer this device trusts
	Trusted         bool  `json:"trusted"`
	StartedAtMillis int64 `json:"started_at_millis"`
	UpdatedAtMillis int64 `json:"updated_at_millis"`
}

// One summary the agent or its harness wrote. Immutable.
type SidecarAgentSummary struct {
	Text     string `json:"text"`
	AtMillis int64  `json:"at_millis"`
	Trusted  bool   `json:"trusted"`
	Withheld bool   `json:"withheld"`
}

type SidecarAgentSummaryList struct {
	exportedList[*SidecarAgentSummary]
}

func NewSidecarAgentSummaryList() *SidecarAgentSummaryList {
	return &SidecarAgentSummaryList{
		exportedList: *newExportedList[*SidecarAgentSummary](),
	}
}

// One thread the agent is in. Immutable.
type SidecarAgentThread struct {
	Key string `json:"key"`
	// the agents it is with, and whether the person is in it: neither for a thread to every agent
	Names        *StringList `json:"names"`
	Person       bool        `json:"person"`
	MessageCount int64       `json:"message_count"`
	Closed       bool        `json:"closed"`
	// 0 when it is not known
	LastMillis int64 `json:"last_millis"`
}

type SidecarAgentThreadList struct {
	exportedList[*SidecarAgentThread]
}

func NewSidecarAgentThreadList() *SidecarAgentThreadList {
	return &SidecarAgentThreadList{
		exportedList: *newExportedList[*SidecarAgentThread](),
	}
}

// One run of the agent that this device holds. Immutable.
type SidecarAgentRun struct {
	Key         string `json:"key"`
	Model       string `json:"model"`
	ModelName   string `json:"model_name"`
	FirstMillis int64  `json:"first_millis"`
	LastMillis  int64  `json:"last_millis"`
	EntryCount  int64  `json:"entry_count"`
	// it is open on this device
	Open bool `json:"open"`
}

type SidecarAgentRunList struct {
	exportedList[*SidecarAgentRun]
}

func NewSidecarAgentRunList() *SidecarAgentRunList {
	return &SidecarAgentRunList{
		exportedList: *newExportedList[*SidecarAgentRun](),
	}
}

// What an agent's page draws. Immutable, and its lists are shared by the snapshots that have the same.
type SidecarAgentSnapshot struct {
	Version int64 `json:"version"`
	// empty when the member has no such agent now
	Read *SidecarReadState `json:"read"`
	Name string            `json:"name"`
	// nil until it is read
	Facts *SidecarAgentFacts `json:"facts"`
	// the newest first, and how many there are of each
	Summaries    *SidecarAgentSummaryList `json:"summaries"`
	SummaryCount int64                    `json:"summary_count"`
	Threads      *SidecarAgentThreadList  `json:"threads"`
	ThreadCount  int64                    `json:"thread_count"`
	Children     *SidecarFeedAgentList    `json:"children"`
	ChildCount   int64                    `json:"child_count"`

	RunsRead *SidecarReadState    `json:"runs_read"`
	Runs     *SidecarAgentRunList `json:"runs"`
	RunCount int64                `json:"run_count"`

	// a message can be written to it: it is not retired and not offline
	CanMessage bool `json:"can_message"`

	// End agent may be offered: it works on this device. Never on the person's own, a retired one or another device's
	CanEnd bool `json:"can_end"`
	// End is at work
	Ending bool `json:"ending"`
	// a SidecarAgentEnd* value, and once it is done how many of its runs were at work and are stopped, and whether it left the
	// lists: false while the network can't be reached, and the device sees to it later
	EndOutcome      string `json:"end_outcome"`
	EndStoppedCount int64  `json:"end_stopped_count"`
	EndRetired      bool   `json:"end_retired"`

	// Whether its session may use the skill library, from its next search on. Without
	// CanSetSkillLibrary leave the switch out: the agent leads no session that this device
	// holds, or the device keeps no library
	SkillLibraryOn     bool `json:"skill_library_on"`
	CanSetSkillLibrary bool `json:"can_set_skill_library"`
	// why the last change of it was not saved: a SidecarSkillLibraryError* value or one of
	// those named beside them, "" for none, with the core's words, untrusted, for
	// SidecarSkillLibraryErrorFailed
	SkillLibraryErrorId   string `json:"skill_library_error_id"`
	SkillLibraryErrorText string `json:"skill_library_error_text"`

	// the thread that is open, "" for none, and it whole
	OpenThreadKey string            `json:"open_thread_key"`
	ThreadRead    *SidecarReadState `json:"thread_read"`
	Thread        *SidecarFeedRow   `json:"thread"`
}

// A new snapshot can be read. Several changes are one call.
type SidecarAgentListener interface {
	AgentChanged()
}

// An agent as it was read. It is never written once made.
type sidecarAgentCard struct {
	facts SidecarAgentFacts
	// it works on the device whose core answers
	here      bool
	summaries []SidecarAgentSummary
	threads   []sidecarAgentThread
	children  []sidecarFeedAgent
}

type sidecarAgentThread struct {
	id           string
	names        []string
	person       bool
	messageCount int64
	closed       bool
	lastMillis   int64
}

// The runs, and how much structure the one that is open here has.
type sidecarAgentRuns struct {
	runs        []SidecarAgentRun
	strength    string
	openAgentId string
}

// What an agent's page is read from. Each call may take as long as its ctx lets it.
type sidecarAgentSource interface {
	sidecarAgentSkillLibrarySource
	// tells of each change of the agents, and of the thread of each new message, until ctx ends or the updates do. began
	// is called once they are told
	follow(ctx context.Context, began func(), changed func(), heard func(threadId string)) error
	// nil for no such agent
	card(ctx context.Context, name string) (*sidecarAgentCard, error)
	// the runs of the agent, in any order
	runs(ctx context.Context, name string) (*sidecarAgentRuns, error)
	// ends the agent on this device, as the person: they said yes to it. sidecar.ErrAgentNotHere for one that isn't here, and
	// errSidecarAgentEndUnsure where the answer was lost
	end(ctx context.Context, name string) (*sidecar.AgentEnd, error)
	// nil for no such thread
	thread(ctx context.Context, threadId string) (*sidecarFeedThread, error)
}

type sidecarAgentState struct {
	read      sidecarRead
	facts     *SidecarAgentFacts
	here      bool
	ending    sidecarAgentEnding
	summaries *SidecarAgentSummaryList
	threads   *SidecarAgentThreadList
	children  *SidecarFeedAgentList
	// how many there are of each
	summaryCount int64
	threadCount  int64
	childCount   int64

	runsRead    sidecarRead
	runs        *SidecarAgentRunList
	runCount    int64
	strength    string
	openAgentId string

	skillLibrary sidecarAgentSkillLibrary

	openThreadKey string
	threadRead    sidecarRead
	thread        *SidecarFeedRow
}

// An agent's controller. Safe for concurrent use.
type SidecarAgentViewController struct {
	*sidecarView[sidecarAgentState]
	source   sidecarAgentSource
	settings *sidecarAgentSettings
	name     string
	ends     sidecarViewSends
	// the changes of the skill library's switch
	librarySets sidecarViewSends

	// the rest is the view's goroutine's
	isStarted   bool
	news        sidecarViewPace
	threadNews  sidecarViewPace
	cards       sidecarReader[sidecarAgentState, *sidecarAgentCard]
	runReads    sidecarReader[sidecarAgentState, *sidecarAgentRuns]
	threadReads sidecarReader[sidecarAgentState, *sidecarFeedThread]
	// of the skill library's switch
	libraryReads sidecarViewAsks
	// the thread that is read
	threadKey atomic.Pointer[string]
}

func newSidecarAgentViewController(
	ownerCtx context.Context,
	source sidecarAgentSource,
	member sidecarViewMember,
	name string,
	settings *sidecarAgentSettings,
) *SidecarAgentViewController {
	self := &SidecarAgentViewController{source: source, settings: settings, name: name}
	opening := sidecarAgentState{
		summaries: NewSidecarAgentSummaryList(),
		threads:   NewSidecarAgentThreadList(),
		children:  NewSidecarFeedAgentList(),
		runs:      NewSidecarAgentRunList(),
	}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, opening, sidecarViewHooks[sidecarAgentState]{
		member: member,
		left: func(state *sidecarAgentState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
			state.runsRead = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: self.start,
		stop: func() {
			if !self.isStarted {
				return
			}
			self.isStarted = false
			self.cards.drop()
			self.runReads.drop()
			self.threadReads.drop()
		},
	})
	self.cards = sidecarReader[sidecarAgentState, *sidecarAgentCard]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAgentState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarAgentCard, error) {
			return source.card(ctx, name)
		},
		set: func(state *sidecarAgentState, answer *sidecarAgentCard) bool {
			self.setCard(state, answer)
			return answer == nil
		},
		done: func(err error) {
			self.change(func(state *sidecarAgentState) {
				if state.read.hidden != "" {
					self.setCard(state, nil)
				}
			})
			self.readSkillLibrary()
		},
	}
	self.runReads = sidecarReader[sidecarAgentState, *sidecarAgentRuns]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAgentState) *sidecarRead { return &state.runsRead },
		read: func(ctx context.Context) (*sidecarAgentRuns, error) {
			return source.runs(ctx, name)
		},
		set: func(state *sidecarAgentState, answer *sidecarAgentRuns) bool {
			self.setRuns(state, answer)
			return state.runCount == 0
		},
		done: func(err error) {
			self.change(func(state *sidecarAgentState) {
				if state.runsRead.hidden != "" {
					self.setRuns(state, nil)
				}
			})
		},
	}
	self.threadReads = sidecarReader[sidecarAgentState, *sidecarFeedThread]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAgentState) *sidecarRead { return &state.threadRead },
		read: func(ctx context.Context) (*sidecarFeedThread, error) {
			return source.thread(ctx, *self.threadKey.Load())
		},
		set: func(state *sidecarAgentState, answer *sidecarFeedThread) bool {
			self.setThread(state, answer)
			return state.thread == nil
		},
		done: func(err error) {
			self.change(func(state *sidecarAgentState) {
				if state.threadRead.hidden != "" {
					self.setThread(state, nil)
				}
			})
		},
	}
	return self
}

// Adds a listener for a changed snapshot.
func (self *SidecarAgentViewController) AddListener(listener SidecarAgentListener) Sub {
	return self.listen(listener.AgentChanged)
}

func (self *SidecarAgentViewController) GetSnapshot() *SidecarAgentSnapshot {
	now, version, _ := self.since(0)
	snapshot := &SidecarAgentSnapshot{
		Version:       version,
		Read:          now.read.snapshot(),
		Name:          self.name,
		Summaries:     now.summaries,
		SummaryCount:  now.summaryCount,
		Threads:       now.threads,
		ThreadCount:   now.threadCount,
		Children:      now.children,
		ChildCount:    now.childCount,
		RunsRead:      now.runsRead.snapshot(),
		Runs:          now.runs,
		RunCount:      now.runCount,
		OpenThreadKey: now.openThreadKey,
		ThreadRead:    now.threadRead.snapshot(),
		Thread:        now.thread,

		CanEnd:          now.canEnd(),
		Ending:          now.ending.running,
		EndOutcome:      now.ending.outcome,
		EndStoppedCount: now.ending.stoppedCount,
		EndRetired:      now.ending.retired,

		SkillLibraryOn:        now.skillLibrary.on.on(),
		CanSetSkillLibrary:    now.skillLibrary.canSet,
		SkillLibraryErrorId:   now.skillLibrary.errorId,
		SkillLibraryErrorText: now.skillLibrary.errorText,
	}
	if now.facts != nil {
		facts := *now.facts
		facts.Strength = now.strength
		facts.OpenAgentId = now.openAgentId
		snapshot.Facts = &facts
		snapshot.CanMessage = !facts.Retired && facts.State != SidecarAgentStateOffline && !now.read.offline
	}
	return snapshot
}

// Reads the agent and its runs again, for the person's Retry or pull.
func (self *SidecarAgentViewController) Retry() {
	self.do(func() {
		self.cards.ask(true)
		self.runReads.ask(true)
		if self.current().openThreadKey != "" {
			self.threadReads.ask(true)
		}
	})
}

// Opens a thread of the agent, whole.
func (self *SidecarAgentViewController) OpenThread(key string) {
	self.do(func() {
		if self.current().openThreadKey == key {
			return
		}
		self.threadReads.drop()
		self.threadReads.answeredAt = time.Time{}
		self.change(func(state *sidecarAgentState) {
			state.openThreadKey, state.threadRead, state.thread = key, sidecarRead{}, nil
		})
		if key == "" {
			return
		}
		self.threadKey.Store(&key)
		self.threadReads.ask(false)
	})
}

func (self *SidecarAgentViewController) CloseThread() {
	self.OpenThread("")
}

func (self *SidecarAgentViewController) start() {
	self.isStarted = true
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	told := func(action func()) {
		self.do(func() {
			if ctx.Err() == nil && self.checkMember() {
				action()
			}
		})
	}
	readAll := func() {
		self.cards.ask(false)
		self.runReads.ask(false)
		if self.current().openThreadKey != "" {
			self.threadReads.ask(false)
		}
	}
	go func() {
		isAgain := false
		for ctx.Err() == nil {
			self.source.follow(ctx, func() {
				if isAgain {
					// what happened meanwhile was not heard
					told(readAll)
				}
			}, func() {
				told(func() {
					sidecarViewPaced(self.sidecarView, &self.news, func() {
						if self.isStarted {
							self.cards.ask(false)
							self.runReads.ask(false)
						}
					})
				})
			}, func(threadId string) {
				told(func() {
					if self.current().openThreadKey != threadId {
						return
					}
					sidecarViewPaced(self.sidecarView, &self.threadNews, func() {
						if self.isStarted && self.current().openThreadKey != "" {
							self.threadReads.ask(false)
						}
					})
				})
			})
			isAgain = true
			if sidecarViewWait(ctx, self.settings.FollowRetryInterval) != nil {
				return
			}
		}
	}()
	readAll()
}

func (self *SidecarAgentViewController) setCard(state *sidecarAgentState, card *sidecarAgentCard) {
	state.facts, state.here = nil, false
	state.summaries, state.threads, state.children = NewSidecarAgentSummaryList(), NewSidecarAgentThreadList(), NewSidecarFeedAgentList()
	state.summaryCount, state.threadCount, state.childCount = 0, 0, 0
	if card == nil {
		return
	}
	facts := card.facts
	state.facts, state.here = &facts, card.here
	summaries := slices.Clone(card.summaries)
	slices.SortStableFunc(summaries, func(a SidecarAgentSummary, b SidecarAgentSummary) int { return cmp.Compare(b.AtMillis, a.AtMillis) })
	state.summaryCount = int64(len(summaries))
	for i := range summaries[:min(len(summaries), self.settings.SummaryCount)] {
		state.summaries.Add(&summaries[i])
	}
	threads := slices.Clone(card.threads)
	slices.SortFunc(threads, func(a sidecarAgentThread, b sidecarAgentThread) int {
		return cmp.Or(cmp.Compare(b.lastMillis, a.lastMillis), cmp.Compare(a.id, b.id))
	})
	state.threadCount = int64(len(threads))
	for _, thread := range threads[:min(len(threads), self.settings.ThreadCount)] {
		shown := &SidecarAgentThread{Key: thread.id, Names: NewStringList(), Person: thread.person, MessageCount: thread.messageCount,
			Closed: thread.closed, LastMillis: thread.lastMillis}
		shown.Names.addAll(thread.names...)
		state.threads.Add(shown)
	}
	children := slices.Clone(card.children)
	slices.SortFunc(children, compareSidecarFeedAgents)
	slices.Reverse(children)
	state.childCount = int64(len(children))
	for i := range children[:min(len(children), self.settings.ChildCount)] {
		state.children.Add(sidecarFeedAgentOf(&children[i]))
	}
}

func (self *SidecarAgentViewController) setRuns(state *sidecarAgentState, runs *sidecarAgentRuns) {
	state.runs, state.runCount, state.strength, state.openAgentId = NewSidecarAgentRunList(), 0, "", ""
	if runs == nil {
		return
	}
	sorted := slices.Clone(runs.runs)
	slices.SortFunc(sorted, func(a SidecarAgentRun, b SidecarAgentRun) int {
		return cmp.Or(cmp.Compare(b.LastMillis, a.LastMillis), cmp.Compare(b.Key, a.Key))
	})
	state.runCount = int64(len(sorted))
	state.strength = runs.strength
	state.openAgentId = runs.openAgentId
	for i := range sorted[:min(len(sorted), self.settings.RunCount)] {
		state.runs.Add(&sorted[i])
	}
}

func (self *SidecarAgentViewController) setThread(state *sidecarAgentState, thread *sidecarFeedThread) {
	state.thread = nil
	if thread == nil {
		return
	}
	held := &sidecarFeedThread{id: thread.id, closed: thread.closed}
	for _, message := range thread.messages {
		held.add(message, self.settings.MessageCount)
	}
	if 0 < len(held.messages) {
		state.thread = sidecarFeedThreadItem([]*sidecarFeedThread{held}, self.settings.MessageCount).row(0, true)
	}
}
