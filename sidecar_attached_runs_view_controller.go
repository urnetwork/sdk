//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_attached_runs_view_controller.go -- the runs sent to sessions that are open in the person's harnesses
// (DESIGN-UI.md's T19), a session's prompt (T21), and the send of a new one: to which session (T20), after its
// harness's disclosure (T22).
//
//   - Each act is the person's own tap, made once on what was shown. The core checks it again as it is made, and an act
//     whose answer never came is not made again until the runs were read.
//   - A send goes to one session. When several offer the model the person picks one, and what the session and its
//     harness are is read again before the task leaves: when it is not what was shown, nothing is sent.
//   - The task stays with the send until it was taken, so an app keeps what was typed until SentRunId changes.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
)

// Where a send is (SidecarAttachedSend.Step).
const (
	SidecarAttachedSendNone    = ""
	SidecarAttachedSendReading = "reading"
	// Sessions has several: ChooseSession
	SidecarAttachedSendChoose = "choose"
	// the harness's disclosure is to be read first: Understand
	SidecarAttachedSendDisclosure = "disclosure"
	// the page of the privacy tiers is to be accepted first: NeedsTiers
	SidecarAttachedSendTiers   = "tiers"
	SidecarAttachedSendSending = "sending"
	// no session with the model is open. Harnesses are those that would offer it
	SidecarAttachedSendNoSession = "no_session"
	// it was not taken, for FailedReason
	SidecarAttachedSendFailed = "failed"
)

// The tunables of the attached runs.
type sidecarAttachedSettings struct {
	// The runs and sessions from which a list has a search and filters: past two phone screens, as DESIGN-UI.md's
	// second tier.
	SearchRowCount int
	// How many runs the chat has cards for: a phone's first tier. What waits for the person is among them always.
	OpenRunCount int
	// What a row carries of a task, of the last words and of a result; OpenRun has them whole. Some lines of a card.
	RowTextByteCount int
	// The sessions to pick from that are given at once. A search finds the others.
	SessionCount int
	View         *sidecarViewSettings
	List         *sidecarListSettings
}

func defaultSidecarAttachedSettings() *sidecarAttachedSettings {
	return &sidecarAttachedSettings{
		SearchRowCount:   13,
		OpenRunCount:     12,
		RowTextByteCount: 1024,
		SessionCount:     100,
		View:             defaultSidecarViewSettings(),
		List:             defaultSidecarListSettings(),
	}
}

// A task on its way to a session. Immutable.
type SidecarAttachedSend struct {
	// what ChooseSession, Understand and Resend name
	Version int64 `json:"version"`
	// a SidecarAttachedSend* value
	Step string `json:"step"`
	// what is sent
	Task      string `json:"task"`
	Model     string `json:"model"`
	ModelName string `json:"model_name"`
	WhenBusy  string `json:"when_busy"`

	// to pick from, with how many there are, limited to words
	Sessions     *SidecarAttachedSessionList `json:"sessions"`
	SessionCount int                         `json:"session_count"`
	CanSearch    bool                        `json:"can_search"`
	Query        string                      `json:"query"`
	HasMore      bool                        `json:"has_more"`
	Harnesses    *StringList                 `json:"harnesses"`

	// the one picked, nil until one is
	Session *SidecarAttachedSession `json:"session"`
	// the page of the privacy tiers (SidecarModelTiersViewController) is to be shown over this one. Once it is
	// accepted, here or on another device, the send goes on by itself. CancelSend is Not now
	NeedsTiers bool `json:"needs_tiers"`
	// its harness's disclosure, whole, nil until it is read, which DisclosureRead tells of
	Disclosure     *SidecarDisclosureText `json:"disclosure"`
	DisclosureRead *SidecarReadState      `json:"disclosure_read"`

	// a SidecarAttachedFailed* value, "" for none, and the core's name for a refusal
	FailedReason string `json:"failed_reason"`
	FailedCode   string `json:"failed_code"`
	CanResend    bool   `json:"can_resend"`
}

// The attached runs. Immutable. Version rises with every change.
type SidecarAttachedRunsSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`

	// the cards of the chat, the first sent first: what has not ended, and what ended since this was opened
	Open *SidecarAttachedRunList `json:"open"`

	// of all the runs, whatever the rows are limited to
	RunCount      int `json:"run_count"`
	NeedsYouCount int `json:"needs_you_count"`
	WorkingCount  int `json:"working_count"`
	QueuedCount   int `json:"queued_count"`
	EndedCount    int `json:"ended_count"`

	// all of them, a window of rows: what needs the person first, then by where they are
	List *SidecarListWindow      `json:"list"`
	Rows *SidecarAttachedRunList `json:"rows"`
	// what the rows are limited to: words, and a SidecarAttachedFilter* value or ""
	CanSearch bool   `json:"can_search"`
	Query     string `json:"query"`
	Filter    string `json:"filter"`
	NoMatch   bool   `json:"no_match"`

	// the run that OpenRun opened, its texts whole, nil for none
	Run *SidecarAttachedRun `json:"run"`

	Send *SidecarAttachedSend `json:"send"`
	// the run of the last send that was taken, "" for none
	SentRunId string `json:"sent_run_id"`
}

type SidecarAttachedRunsListener interface {
	AttachedRunsChanged()
}

// A task for one offer.
type sidecarAttachedStart struct {
	offerId  string
	task     string
	whenBusy string
	// the disclosure that the person read just now, nil when it was acknowledged before
	understood *sidecarAttachedNotice
}

var (
	// what was shown is not so any more: nothing was done
	errSidecarAttachedChanged = errors.New("the attached run or session changed since it was shown")
	// no answer came to a write
	errSidecarAttachedUnsure = errors.New("no answer came to the attached run's write")
)

// A write that the core refused, with its name for why.
type sidecarAttachedRefusal struct {
	code string
}

func (self *sidecarAttachedRefusal) Error() string {
	return self.code
}

// Where the runs and the sessions are. Its calls are made off the controller's goroutine.
type sidecarAttachedSource interface {
	sidecarModelTiersNeed
	// calls changed, on any goroutine, whenever a read may answer another way
	watch(changed func()) Sub
	runs(ctx context.Context) ([]*sidecarAttachedRunRead, error)
	offers(ctx context.Context) ([]*sidecarAttachedOffer, error)
	disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error)
	// the id of the run
	start(ctx context.Context, start *sidecarAttachedStart) (string, error)
	answer(ctx context.Context, runId string, promptId string, allow bool) error
	steer(ctx context.Context, runId string, text string) error
	switchTo(ctx context.Context, runId string, whenBusy string) error
	stop(ctx context.Context, runId string) error
}

// A send. Immutable: a change is another value.
type sidecarAttachedSending struct {
	version  int64
	step     string
	offerId  string
	model    string
	effort   string
	whenBusy string
	task     string

	sessions  []*sidecarAttachedSession
	rows      []*SidecarAttachedSession
	harnesses []string
	query     string
	// the one picked, as it was shown
	key    string
	picked *sidecarAttachedOffer

	disclosure     *SidecarDisclosureText
	disclosureRead sidecarRead

	failedReason string
	failedCode   string
	// the read of the runs after which it can be sent again, 0 for at once
	afterRead uint64
	// it was refused for a change, and the sessions are read to decide again
	hasChanged bool
}

type sidecarAttachedRunsState struct {
	read   sidecarRead
	window sidecarWindow[SidecarAttachedRun]
	facts  sidecarAttachedFacts
	query  string
	filter string

	runKey string
	run    *SidecarAttachedRun

	send      *sidecarAttachedSending
	sentRunId string
}

// What an answer says beside its rows.
type sidecarAttachedFacts struct {
	runCount int
	counts   map[string]int
	open     []*SidecarAttachedRun
}

// The controller. Its methods are safe for concurrent use; its fields are its goroutine's.
type SidecarAttachedRunsViewController struct {
	*sidecarView[sidecarAttachedRunsState]

	source   sidecarAttachedSource
	settings *sidecarAttachedSettings
	pages    *sidecarAttachedPages
	list     *sidecarList[sidecarAttachedRunsState, SidecarAttachedRun]

	news            sidecarViewPace
	wake            sidecarViewAsks
	offerReads      sidecarViewAsks
	disclosureReads sidecarViewAsks
	tierWaits       sidecarViewAsks
	starts          sidecarViewSends
	sendCount       int64
}

// The runs of the member signed in to api. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenAttachedRunsViewController(api *Api) *SidecarAttachedRunsViewController {
	return newSidecarAttachedRunsViewController(self.ctx, newSidecarAttachedSource(self), newSidecarViewMember(self, api), defaultSidecarAttachedSettings())
}

func newSidecarAttachedRunsViewController(
	ownerCtx context.Context,
	source sidecarAttachedSource,
	member sidecarViewMember,
	settings *sidecarAttachedSettings,
) *SidecarAttachedRunsViewController {
	self := &SidecarAttachedRunsViewController{
		source:   source,
		settings: settings,
		pages:    newSidecarAttachedPages(source, settings),
	}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarAttachedRunsState{}, sidecarViewHooks[sidecarAttachedRunsState]{
		member: member,
		left: func(state *sidecarAttachedRunsState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: func() {
			sidecarViewFollow(self.sidecarView, &self.news, source.watch, func() { self.reread(false) })
			self.list.open()
			self.goOn()
		},
		stop: self.pages.forget,
	})
	self.pages.built = func(readNumber uint64, changesAtMillis int64) {
		self.do(func() {
			self.wakeAt(changesAtMillis)
			if send := self.current().send; send != nil && send.afterRead != 0 && send.afterRead <= readNumber {
				self.changeSend(func(send *sidecarAttachedSending) { send.afterRead = 0 })
			}
		})
	}
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarAttachedRunsState, SidecarAttachedRun]{
		source:      self.pages,
		settings:    settings.List,
		windowOf:    func(state *sidecarAttachedRunsState) *sidecarWindow[SidecarAttachedRun] { return &state.window },
		readOf:      func(state *sidecarAttachedRunsState) *sidecarRead { return &state.read },
		compare:     compareSidecarAttachedRuns,
		newestFirst: true,
		setFacts: func(state *sidecarAttachedRunsState, facts any) {
			state.facts = facts.(sidecarAttachedFacts)
			// what was asked of a run since the page was built shows
			state.facts.open = self.pages.cardsNow()
			if state.runKey != "" {
				// one that is gone from the runs stays as it was last
				if run := self.pages.row(state.runKey); run != nil {
					state.run = run.following(state.run)
				}
			}
		},
	})
	return self
}

func (self *SidecarAttachedRunsViewController) AddListener(listener SidecarAttachedRunsListener) Sub {
	return self.listen(listener.AttachedRunsChanged)
}

// The snapshot with every row held. An app that draws many of them asks GetSnapshotSince.
func (self *SidecarAttachedRunsViewController) GetSnapshot() *SidecarAttachedRunsSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, its rows as what changed since version, the last snapshot the app holds; 0 for none.
func (self *SidecarAttachedRunsViewController) GetSnapshotSince(version int64) *SidecarAttachedRunsSnapshot {
	now, nowVersion, held := self.since(version)
	var heldRows *sidecarWindow[SidecarAttachedRun]
	if held != nil {
		heldRows = &held.window
	}
	facts := &now.facts
	snapshot := &SidecarAttachedRunsSnapshot{
		Version:       nowVersion,
		Read:          now.read.snapshot(),
		Open:          NewSidecarAttachedRunList(),
		RunCount:      facts.runCount,
		NeedsYouCount: facts.counts[SidecarAttachedFilterNeedsYou],
		WorkingCount:  facts.counts[SidecarAttachedFilterWorking],
		QueuedCount:   facts.counts[SidecarAttachedFilterQueued],
		EndedCount:    facts.counts[SidecarAttachedFilterEnded],
		Rows:          NewSidecarAttachedRunList(),
		CanSearch:     self.settings.SearchRowCount <= facts.runCount || now.query != "" || now.filter != "",
		Query:         now.query,
		Filter:        now.filter,
		NoMatch:       now.read.answered && now.window.empty() && 0 < facts.runCount,
		Send:          self.sendOf(now),
		SentRunId:     now.sentRunId,
	}
	snapshot.List = sidecarListWindowOf(&now.window, heldRows, snapshot.Rows.Add)
	if now.read.hidden != "" {
		return snapshot
	}
	snapshot.Open.addAll(facts.open...)
	if now.runKey != "" {
		snapshot.Run = now.run
	}
	return snapshot
}

func (self *SidecarAttachedRunsViewController) sendOf(state *sidecarAttachedRunsState) *SidecarAttachedSend {
	shown := &SidecarAttachedSend{
		Sessions:  NewSidecarAttachedSessionList(),
		Harnesses: NewStringList(),
	}
	send := state.send
	if send == nil {
		return shown
	}
	shown.Version = send.version
	shown.Step = send.step
	shown.NeedsTiers = send.step == SidecarAttachedSendTiers
	shown.Task = send.task
	shown.Model = send.model
	shown.ModelName = sidecarModelShownName(nil, send.model)
	shown.WhenBusy = send.whenBusy
	shown.SessionCount = len(send.rows)
	shown.CanSearch = self.settings.SearchRowCount <= len(send.rows) || send.query != ""
	shown.Query = send.query
	shown.Harnesses.addAll(send.harnesses...)
	words := strings.ToLower(strings.TrimSpace(send.query))
	for _, session := range send.rows {
		if !session.has(words) {
			continue
		}
		if self.settings.SessionCount <= shown.Sessions.Len() {
			shown.HasMore = true
			break
		}
		shown.Sessions.Add(session)
	}
	if send.picked != nil {
		shown.Session = send.picked.shown(send.key)
		shown.Session.Version = 1
	}
	shown.Disclosure = send.disclosure
	shown.DisclosureRead = send.disclosureRead.snapshot()
	shown.FailedReason = send.failedReason
	shown.FailedCode = send.failedCode
	shown.CanResend = send.step == SidecarAttachedSendFailed && send.afterRead == 0
	return shown
}

// Reads the runs again.
func (self *SidecarAttachedRunsViewController) Retry() {
	self.do(func() { self.reread(true) })
}

// Reads the rows after the last one shown.
func (self *SidecarAttachedRunsViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

// Reads the rows before the first one again, once they were dropped.
func (self *SidecarAttachedRunsViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Whether the person is at the top of the list, as its scrolling says.
func (self *SidecarAttachedRunsViewController) SetAtNewest(atNewest bool) {
	self.do(func() { self.list.setAtNewest(atNewest) })
}

// Limits the rows to a SidecarAttachedFilter* value, "" for all, and to those with words in them, as they are typed.
func (self *SidecarAttachedRunsViewController) Search(filter string, words string) {
	self.do(func() {
		if state := self.current(); state.filter == filter && state.query == words {
			return
		}
		self.pages.limitTo(filter, words)
		self.change(func(state *sidecarAttachedRunsState) {
			state.filter = filter
			state.query = words
		})
		self.list.openNewest()
	})
}

// Opens a run, its texts whole; CloseRun closes it.
func (self *SidecarAttachedRunsViewController) OpenRun(runId string) {
	self.do(func() {
		run := self.pages.row(runId)
		if run == nil {
			return
		}
		self.change(func(state *sidecarAttachedRunsState) {
			state.runKey = runId
			state.run = run.following(nil)
		})
	})
}

func (self *SidecarAttachedRunsViewController) CloseRun() {
	self.do(func() {
		self.change(func(state *sidecarAttachedRunsState) {
			state.runKey = ""
			state.run = nil
		})
	})
}

// Answers the one prompt that was shown, for this once.
func (self *SidecarAttachedRunsViewController) Answer(runId string, promptId string, allow bool) {
	act := SidecarAttachedActDeny
	if allow {
		act = SidecarAttachedActAllow
	}
	self.act(runId, act, func(run *SidecarAttachedRun) bool {
		return run.Prompt != nil && run.Prompt.CanAnswer && run.Prompt.Id == promptId
	}, sidecarAttachedMark{answeredPromptId: promptId}, "", func(ctx context.Context) error {
		return self.source.answer(ctx, runId, promptId, allow)
	})
}

// Gives a run more words, now or after its turn, as its Steer says.
func (self *SidecarAttachedRunsViewController) Steer(runId string, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	self.act(runId, SidecarAttachedActSteer, func(run *SidecarAttachedRun) bool {
		return run.Steer != ""
	}, sidecarAttachedMark{}, text, func(ctx context.Context) error {
		return self.source.steer(ctx, runId, text)
	})
}

// Changes what a queued run waits for to whenBusy, its SwitchTo as it was shown.
func (self *SidecarAttachedRunsViewController) SwitchTo(runId string, whenBusy string) {
	self.act(runId, SidecarAttachedActSwitch, func(run *SidecarAttachedRun) bool {
		return run.SwitchTo != "" && run.SwitchTo == whenBusy
	}, sidecarAttachedMark{}, "", func(ctx context.Context) error {
		return self.source.switchTo(ctx, runId, whenBusy)
	})
}

// Stops a run, or withdraws one that is queued.
func (self *SidecarAttachedRunsViewController) StopRun(runId string) {
	self.act(runId, SidecarAttachedActStop, func(run *SidecarAttachedRun) bool {
		return run.CanStop
	}, sidecarAttachedMark{}, "", func(ctx context.Context) error {
		return self.source.stop(ctx, runId)
	})
}

// Makes one act on a run, where the run as it is held allows it and nothing else is on its way for it. taken is the
// mark of the run once it was taken, and text what is given back when it was not.
func (self *SidecarAttachedRunsViewController) act(runId string, act string, allows func(run *SidecarAttachedRun) bool,
	taken sidecarAttachedMark, text string, write func(ctx context.Context) error) {
	self.do(func() {
		run := self.pages.row(runId)
		if run == nil || run.Sending != "" || self.current().read.hidden != "" || !allows(run) {
			return
		}
		self.mark(runId, sidecarAttachedMark{sending: act})
		sidecarViewSend(self.sidecarView, &sidecarViewSends{}, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, write(ctx)
		}, func(_ struct{}, err error) {
			mark := taken
			if err != nil {
				reason, _ := sidecarAttachedFailure(err)
				mark = sidecarAttachedMark{failedAct: act, failedReason: reason, unsentText: text}
				if reason == SidecarAttachedFailedUnsure {
					mark.afterRead = self.pages.nextRead()
				}
			}
			self.mark(runId, mark)
			self.reread(false)
		})
	})
}

// Why a write was not taken, and the core's name for it, "" for none.
func sidecarAttachedFailure(err error) (reason string, code string) {
	var refusal *sidecarAttachedRefusal
	switch {
	case errors.Is(err, errSidecarAttachedUnsure):
		return SidecarAttachedFailedUnsure, ""
	case errors.Is(err, errSidecarAttachedChanged):
		return SidecarAttachedFailedChanged, ""
	case errors.As(err, &refusal):
		return SidecarAttachedFailedOther, refusal.code
	case sidecarIsOffline(err):
		return SidecarAttachedFailedOffline, ""
	}
	return SidecarAttachedFailedOther, ""
}

// Shows what the person did to a run, at once.
func (self *SidecarAttachedRunsViewController) mark(runId string, mark sidecarAttachedMark) {
	self.pages.mark(runId, &mark)
	run := self.pages.row(runId)
	if run == nil {
		return
	}
	cards := self.pages.putCard(run)
	self.change(func(state *sidecarAttachedRunsState) {
		state.facts.open = cards
		if state.runKey == runId {
			state.run = run.following(state.run)
		}
	})
	if self.list.row(runId) != nil {
		self.list.put(self.pages.listRow(run))
	}
}

// Reads again what the send was waiting for when the page was left.
func (self *SidecarAttachedRunsViewController) goOn() {
	send := self.current().send
	switch {
	case send == nil:
	case send.hasChanged:
		self.changed()
	case send.step == SidecarAttachedSendReading:
		self.readSessions(true)
	case send.step == SidecarAttachedSendChoose || send.step == SidecarAttachedSendNoSession:
		self.readSessions(false)
	case send.step == SidecarAttachedSendDisclosure && send.disclosure == nil && !send.disclosureRead.failed:
		self.readDisclosure(send.picked.notice)
	case send.step == SidecarAttachedSendTiers:
		self.waitTiers()
	}
}

func (self *SidecarAttachedRunsViewController) reread(asked bool) {
	self.pages.forget()
	self.list.refresh(asked)
	if send := self.current().send; send != nil {
		switch send.step {
		case SidecarAttachedSendChoose, SidecarAttachedSendNoSession:
			self.readSessions(false)
		}
	}
}

// Builds the rows again when time alone changes one: a device that has been away for a minute, a prompt that can be
// answered no more.
func (self *SidecarAttachedRunsViewController) wakeAt(at int64) {
	if at == 0 {
		self.wake.drop()
		return
	}
	sidecarViewAsk(self.sidecarView, &self.wake, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, sidecarViewWait(ctx, time.Until(time.UnixMilli(at)))
	}, func(_ struct{}, err error) {
		if err == nil {
			// the runs are held: nothing is read
			self.list.refresh(false)
		}
	})
}

// Sends a task to a session that has a model open. offerId names the one offer that a list of models showed, "" for any.
// effort is as the model's own names, "" for its greatest, and whenBusy a SidecarAttachedAuto, Queue or NewSession,
// "" for the person's setting. One session whose disclosure was read before takes it at once; otherwise the snapshot's
// Send says what is needed first.
func (self *SidecarAttachedRunsViewController) Send(offerId string, model string, effort string, whenBusy string, task string) {
	if strings.TrimSpace(task) == "" || offerId == "" && model == "" {
		return
	}
	switch whenBusy {
	case "", SidecarAttachedAuto, SidecarAttachedQueue, SidecarAttachedNewSession:
	default:
		return
	}
	self.do(func() {
		if send := self.current().send; send != nil && send.step == SidecarAttachedSendSending {
			return
		}
		self.setSend(&sidecarAttachedSending{
			step:     SidecarAttachedSendReading,
			offerId:  offerId,
			model:    model,
			effort:   effort,
			whenBusy: whenBusy,
			task:     task,
		})
		self.readSessions(true)
	})
}

// Leaves the send. One that is on its way goes on.
func (self *SidecarAttachedRunsViewController) CancelSend() {
	self.do(func() {
		if send := self.current().send; send == nil || send.step == SidecarAttachedSendSending {
			return
		}
		self.setSend(nil)
	})
}

// Limits the sessions to pick from to those with words in them.
func (self *SidecarAttachedRunsViewController) SearchSessions(words string) {
	self.do(func() {
		self.changeSend(func(send *sidecarAttachedSending) { send.query = words })
	})
}

// Picks the session to send to, out of those that Send's version showed.
func (self *SidecarAttachedRunsViewController) ChooseSession(version int64, key string) {
	self.do(func() {
		send := self.current().send
		if send == nil || send.version != version || send.step != SidecarAttachedSendChoose {
			return
		}
		for _, session := range send.sessions {
			if offer := session.at(send.effort); offer != nil && offer.rowKey(session.key) == key {
				self.pick(send, session.key, offer)
				return
			}
		}
	})
}

// Sends, the person having read the disclosure that Send's version showed.
func (self *SidecarAttachedRunsViewController) Understand(version int64) {
	self.do(func() {
		send := self.current().send
		if send == nil || send.version != version || send.step != SidecarAttachedSendDisclosure || send.disclosure == nil {
			return
		}
		self.start(send, send.picked.notice)
	})
}

// Sends again what was not taken. One that may have been taken waits until the runs were read, for the person to look.
func (self *SidecarAttachedRunsViewController) Resend(version int64) {
	self.do(func() {
		send := self.current().send
		if send == nil || send.version != version || send.step != SidecarAttachedSendFailed || send.afterRead != 0 {
			return
		}
		next := *send
		next.step = SidecarAttachedSendReading
		next.failedReason, next.failedCode = "", ""
		self.setSend(&next)
		self.readSessions(true)
	})
}

// Another step of the send, nil for none: what was shown of the last one can be decided no more.
func (self *SidecarAttachedRunsViewController) setSend(send *sidecarAttachedSending) {
	self.offerReads.drop()
	self.disclosureReads.drop()
	self.tierWaits.drop()
	if send != nil {
		self.sendCount += 1
		send.version = self.sendCount
	}
	self.change(func(state *sidecarAttachedRunsState) { state.send = send })
}

// Changes the send within its step.
func (self *SidecarAttachedRunsViewController) changeSend(change func(send *sidecarAttachedSending)) {
	self.change(func(state *sidecarAttachedRunsState) {
		if state.send != nil {
			next := *state.send
			change(&next)
			state.send = &next
		}
	})
}

// Reads the sessions for the send. goes is whether the send goes on by itself where nothing is left to decide.
func (self *SidecarAttachedRunsViewController) readSessions(goes bool) {
	sidecarViewAsk(self.sidecarView, &self.offerReads, self.source.offers, func(offers []*sidecarAttachedOffer, err error) {
		send := self.current().send
		if send == nil {
			return
		}
		if err != nil {
			if goes {
				self.failSend(send, err)
			}
			return
		}
		self.settle(send, offers, goes, "")
	})
}

func (self *SidecarAttachedRunsViewController) failSend(send *sidecarAttachedSending, err error) {
	next := *send
	next.step = SidecarAttachedSendFailed
	next.hasChanged = false
	next.failedReason, next.failedCode = sidecarAttachedFailure(err)
	if next.failedReason == SidecarAttachedFailedUnsure {
		next.afterRead = self.pages.nextRead()
	}
	self.setSend(&next)
	if next.afterRead != 0 {
		self.reread(false)
	}
}

// Sets what there is to send to. With failedReason the last step was refused for it, and the person decides again.
func (self *SidecarAttachedRunsViewController) settle(send *sidecarAttachedSending, offers []*sidecarAttachedOffer, goes bool, failedReason string) {
	next := *send
	next.hasChanged = false
	named := slices.IndexFunc(offers, func(offer *sidecarAttachedOffer) bool { return next.offerId != "" && offer.id == next.offerId })
	if 0 <= named {
		next.model = offers[named].model
		next.effort = offers[named].effort
	} else if next.offerId != "" {
		failedReason = SidecarAttachedFailedChanged
	}
	next.sessions = nil
	next.harnesses = nil
	for _, session := range sidecarAttachedSessionsOf(offers) {
		offer := session.at(next.effort)
		if offer == nil || next.model == "" || offer.model != next.model && offer.modelName != next.model {
			continue
		}
		if offer.closed || !offer.isWhole() {
			if offer.harness != "" && !slices.Contains(next.harnesses, offer.harness) {
				next.harnesses = append(next.harnesses, offer.harness)
			}
			continue
		}
		if 0 <= named && !slices.Contains(session.offers, offers[named]) {
			continue
		}
		next.sessions = append(next.sessions, session)
	}
	next.setRows()
	next.failedReason = failedReason
	next.failedCode = ""
	set := func() {
		settled := next
		self.change(func(state *sidecarAttachedRunsState) { state.send = &settled })
	}
	if 0 < len(next.sessions) {
		next.harnesses = nil
	}
	if goes && failedReason == "" {
		if next.picked != nil {
			// it was picked before, and is sent again
			if offer := sidecarAttachedAsShown(offers, next.key, next.picked); offer != nil {
				self.pick(&next, next.key, offer)
				return
			}
			next.failedReason = SidecarAttachedFailedChanged
		} else if len(next.sessions) == 1 {
			session := next.sessions[0]
			self.pick(&next, session.key, session.at(next.effort))
			return
		}
	}
	before := next.step
	next.step = SidecarAttachedSendChoose
	if len(next.sessions) == 0 {
		next.step = SidecarAttachedSendNoSession
	}
	next.picked = nil
	// what a list of models named is not there any more: any session of the model from now on
	next.offerId = ""
	if next.step == before && !goes && failedReason == "" {
		// the same choice, as its sessions are now
		next.failedReason = send.failedReason
		set()
		return
	}
	self.setSend(&next)
}

// The rows to pick from, each with the version it takes after the one that is held.
func (self *sidecarAttachedSending) setRows() {
	rows := []*SidecarAttachedSession{}
	for _, session := range self.sessions {
		row := session.at(self.effort).shown(session.key)
		row.Version = 1
		if i := slices.IndexFunc(self.rows, func(other *SidecarAttachedSession) bool { return other.Key == row.Key }); 0 <= i {
			row.Version = self.rows[i].Version
			if *row != *self.rows[i] {
				row.Version += 1
			}
		}
		rows = append(rows, row)
	}
	slices.SortStableFunc(rows, func(a *SidecarAttachedSession, b *SidecarAttachedSession) int {
		return strings.Compare(strings.ToLower(a.Device), strings.ToLower(b.Device))
	})
	self.rows = rows
}

// The send goes to one offer: at once, or after its harness's disclosure.
func (self *SidecarAttachedRunsViewController) pick(send *sidecarAttachedSending, key string, offer *sidecarAttachedOffer) {
	next := *send
	next.key = key
	next.picked = offer
	next.failedReason, next.failedCode = "", ""
	next.disclosure = nil
	next.disclosureRead = sidecarRead{}
	if offer.notice.isSettled() {
		self.start(&next, nil)
		return
	}
	next.step = SidecarAttachedSendDisclosure
	self.setSend(&next)
	self.readDisclosure(offer.notice)
}

// Reads the picked harness's disclosure whole. One that is not the text its offer is bound to is not shown for it.
func (self *SidecarAttachedRunsViewController) readDisclosure(notice *sidecarAttachedNotice) {
	sidecarViewAsk(self.sidecarView, &self.disclosureReads, func(ctx context.Context) (*SidecarDisclosureText, error) {
		text, err := self.source.disclosure(ctx, notice.id)
		if err == nil && (text.Id != notice.id || text.TextVersion != notice.version || text.TextRevision != notice.revision || text.Locale != notice.locale) {
			return nil, errSidecarAttachedChanged
		}
		return text, err
	}, func(text *SidecarDisclosureText, err error) {
		if errors.Is(err, errSidecarAttachedChanged) {
			self.changed()
			return
		}
		self.changeSend(func(send *sidecarAttachedSending) {
			if err != nil {
				send.disclosureRead.fail(err, time.Time{})
				return
			}
			send.disclosure = text.following(nil)
			send.disclosureRead.answer(false)
		})
	})
}

// Reads the disclosure again after a failure.
func (self *SidecarAttachedRunsViewController) RetryDisclosure() {
	self.do(func() {
		send := self.current().send
		if send == nil || send.step != SidecarAttachedSendDisclosure || send.disclosure != nil {
			return
		}
		self.changeSend(func(send *sidecarAttachedSending) { send.disclosureRead.begin(true) })
		self.readDisclosure(send.picked.notice)
	})
}

// What was shown is not so any more: the person decides again on what is.
func (self *SidecarAttachedRunsViewController) changed() {
	self.changeSend(func(send *sidecarAttachedSending) { send.hasChanged = true })
	sidecarViewAsk(self.sidecarView, &self.offerReads, self.source.offers, func(offers []*sidecarAttachedOffer, err error) {
		send := self.current().send
		if send == nil {
			return
		}
		if err != nil {
			self.failSend(send, err)
			return
		}
		self.settle(send, offers, false, SidecarAttachedFailedChanged)
	})
}

// Goes on with the send once the page of the privacy tiers is accepted. Its sessions are read again first, as for any
// other start.
func (self *SidecarAttachedRunsViewController) waitTiers() {
	sidecarViewAsk(self.sidecarView, &self.tierWaits, self.source.waitModelTiers, func(accepted bool, err error) {
		if send := self.current().send; accepted && err == nil && send != nil && send.step == SidecarAttachedSendTiers {
			self.start(send, nil)
		}
	})
}

// Sends the task to the offer picked, once. understood is the disclosure that the person read just now, nil when it was
// acknowledged before. The sessions are read again first, and the offer must still show as it did.
func (self *SidecarAttachedRunsViewController) start(picked *sidecarAttachedSending, understood *sidecarAttachedNotice) {
	send := *picked
	send.step = SidecarAttachedSendSending
	self.setSend(&send)
	version := send.version
	sidecarViewSend(self.sidecarView, &self.starts, func(ctx context.Context) (string, error) {
		if err := self.source.askModelTiers(ctx); err != nil {
			return "", err
		}
		offers, err := self.source.offers(ctx)
		if err != nil {
			return "", err
		}
		offer := sidecarAttachedAsShown(offers, send.key, send.picked)
		if offer == nil || !offer.notice.isSettled() && understood == nil {
			return "", errSidecarAttachedChanged
		}
		start := &sidecarAttachedStart{offerId: offer.id, task: send.task, whenBusy: send.whenBusy}
		if start.whenBusy == "" {
			start.whenBusy = offer.whenBusy
		}
		if !offer.notice.isSettled() {
			start.understood = understood
		}
		runId, err := self.source.start(ctx, start)
		if err == nil && runId == "" {
			// it was taken, or it was not: the answer does not say
			err = errSidecarAttachedUnsure
		}
		return runId, err
	}, func(runId string, err error) {
		send := self.current().send
		if send == nil || send.version != version {
			return
		}
		switch {
		case err == nil:
			self.pages.follow(runId)
			self.setSend(nil)
			self.change(func(state *sidecarAttachedRunsState) { state.sentRunId = runId })
			self.reread(false)
		case sidecarNeedsModelTiers(err):
			next := *send
			next.step = SidecarAttachedSendTiers
			self.setSend(&next)
			self.waitTiers()
		case errors.Is(err, errSidecarAttachedChanged):
			self.changed()
		default:
			self.failSend(send, err)
		}
	})
}

// The offer that is now what picked was shown as, nil for none.
func sidecarAttachedAsShown(offers []*sidecarAttachedOffer, key string, picked *sidecarAttachedOffer) *sidecarAttachedOffer {
	for _, session := range sidecarAttachedSessionsOf(offers) {
		if session.key != key {
			continue
		}
		if offer := session.at(picked.effort); offer != nil && !offer.closed && offer.isWhole() && offer.showsAs(picked) {
			return offer
		}
	}
	return nil
}

// The run with the version it takes after held, nil for none.
func (self *SidecarAttachedRun) following(held *SidecarAttachedRun) *SidecarAttachedRun {
	next := *self
	next.Version = 1
	if held == nil || held.Key != next.Key {
		return &next
	}
	next.Version = held.Version
	if sidecarAttachedSame(&next, held) {
		return held
	}
	next.Version += 1
	return &next
}

func sidecarAttachedSame(a *SidecarAttachedRun, b *SidecarAttachedRun) bool {
	runA, runB := *a, *b
	promptA, promptB := SidecarAttachedPrompt{}, SidecarAttachedPrompt{}
	if runA.Prompt != nil {
		promptA = *runA.Prompt
	}
	if runB.Prompt != nil {
		promptB = *runB.Prompt
	}
	isSame := (runA.Prompt == nil) == (runB.Prompt == nil) && promptA == promptB
	runA.Prompt, runB.Prompt = nil, nil
	return isSame && runA == runB
}

// The list's source: the runs that match, out of the one answer they come as, with what the person did to them here.
// Safe for concurrent use.
type sidecarAttachedPages struct {
	source   sidecarAttachedSource
	settings *sidecarAttachedSettings
	// tells, on a read's goroutine, of the last answer's number, and of when the rows are to be built again, 0 for never
	built func(readNumber uint64, changesAtMillis int64)

	stateLock sync.Mutex
	// nil when they must be read
	answer []*sidecarAttachedRunRead
	// the last answer, which stays while the next is read
	runs map[string]*sidecarAttachedRunRead
	// how many answers came to a read that began after the last forget
	readNumber uint64
	// rises with each forget, so that a read begun before one does not undo it
	generation uint64
	marks      map[string]*sidecarAttachedMark
	// the runs that had not ended when they were first read here, or that were sent from here
	followed map[string]bool
	// the cards of the chat as they are shown now. A change is another slice
	open   []*SidecarAttachedRun
	filter string
	words  string
}

func newSidecarAttachedPages(source sidecarAttachedSource, settings *sidecarAttachedSettings) *sidecarAttachedPages {
	return &sidecarAttachedPages{
		source:   source,
		settings: settings,
		runs:     map[string]*sidecarAttachedRunRead{},
		marks:    map[string]*sidecarAttachedMark{},
		followed: map[string]bool{},
	}
}

// The next page reads the runs again.
func (self *sidecarAttachedPages) forget() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answer = nil
	self.generation += 1
}

func (self *sidecarAttachedPages) limitTo(filter string, words string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.filter = filter
	self.words = strings.ToLower(strings.TrimSpace(words))
}

func (self *sidecarAttachedPages) mark(runId string, mark *sidecarAttachedMark) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if held := self.marks[runId]; held != nil && mark.answeredPromptId == "" {
		// a prompt that was answered stays so, whatever is asked of its run next
		mark.answeredPromptId = held.answeredPromptId
	}
	self.marks[runId] = mark
}

// The run has a card in the chat, ended or not.
func (self *sidecarAttachedPages) follow(runId string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.followed[runId] = true
}

// The number of the first answer to a read that begins from now on.
func (self *sidecarAttachedPages) nextRead() uint64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answer = nil
	self.generation += 1
	return self.readNumber + 1
}

// A run as it is shown now, its texts whole, nil for none.
func (self *sidecarAttachedPages) row(runId string) *SidecarAttachedRun {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	run := self.runs[runId]
	if run == nil {
		return nil
	}
	return run.shown(self.marks[runId], time.Now().UnixMilli(), self.readNumber)
}

func (self *sidecarAttachedPages) listRow(run *SidecarAttachedRun) *SidecarAttachedRun {
	row := *run
	return row.cut(self.settings.RowTextByteCount)
}

func (self *sidecarAttachedPages) cardsNow() []*SidecarAttachedRun {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.open
}

// The cards with run as it is now, where it has one.
func (self *sidecarAttachedPages) putCard(run *SidecarAttachedRun) []*SidecarAttachedRun {
	card := self.listRow(run)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if i := sidecarRowIndex(self.open, run.Key); 0 <= i {
		self.open = slices.Clone(self.open)
		self.open[i] = card.following(self.open[i])
	}
	return self.open
}

func (self *sidecarAttachedPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarAttachedRun]) (*sidecarPage[SidecarAttachedRun], error) {
	held, generation := func() ([]*sidecarAttachedRunRead, uint64) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.answer, self.generation
	}()
	if held == nil {
		runs, err := self.source.runs(ctx)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		self.came(runs, generation)
	}
	page, readNumber, changesAtMillis := self.pageOf(request)
	self.built(readNumber, changesAtMillis)
	return page, nil
}

// Keeps an answer. generation is what the read began under.
func (self *sidecarAttachedPages) came(runs []*sidecarAttachedRunRead, generation uint64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if runs == nil {
		runs = []*sidecarAttachedRunRead{}
	}
	if self.generation == generation {
		self.answer = runs
		self.readNumber += 1
	}
	self.runs = make(map[string]*sidecarAttachedRunRead, len(runs))
	for _, run := range runs {
		self.runs[run.id] = run
		if !(&SidecarAttachedRun{State: run.state}).hasEnded() {
			self.followed[run.id] = true
		}
	}
	for runId := range self.marks {
		if self.runs[runId] == nil {
			delete(self.marks, runId)
		}
	}
}

func (self *sidecarAttachedPages) pageOf(request *sidecarPageRequest[SidecarAttachedRun]) (
	page *sidecarPage[SidecarAttachedRun], readNumber uint64, changesAtMillis int64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	nowMillis := time.Now().UnixMilli()
	facts := sidecarAttachedFacts{runCount: len(self.runs), counts: map[string]int{}}
	rows := make([]*SidecarAttachedRun, 0, len(self.runs))
	open := []*SidecarAttachedRun{}
	for runId, run := range self.runs {
		row := run.shown(self.marks[runId], nowMillis, self.readNumber)
		filter := row.filter()
		facts.counts[filter] += 1
		if at := run.changesAtMillis(nowMillis); at != 0 && (changesAtMillis == 0 || at < changesAtMillis) {
			changesAtMillis = at
		}
		isShown := (self.filter == "" || self.filter == filter) && (self.words == "" || row.has(self.words))
		row.cut(self.settings.RowTextByteCount)
		if self.followed[runId] {
			open = append(open, row)
		}
		if isShown {
			rows = append(rows, row)
		}
	}
	facts.open = self.cards(open)
	page = sidecarPageOf(rows, request, compareSidecarAttachedRuns)
	page.facts = facts
	return page, self.readNumber, changesAtMillis
}

// The cards of the chat, in the order they were sent: the last ones, and before them those that need the person.
func (self *sidecarAttachedPages) cards(open []*SidecarAttachedRun) []*SidecarAttachedRun {
	slices.SortFunc(open, func(a *SidecarAttachedRun, b *SidecarAttachedRun) int {
		if a.SentMillis != b.SentMillis {
			return int(min(1, max(-1, a.SentMillis-b.SentMillis)))
		}
		return strings.Compare(a.Key, b.Key)
	})
	extra := len(open) - self.settings.OpenRunCount
	cards := []*SidecarAttachedRun{}
	for _, run := range open {
		if 0 < extra && !run.needsYou() {
			extra -= 1
			continue
		}
		var held *SidecarAttachedRun
		if i := sidecarRowIndex(self.open, run.Key); 0 <= i {
			held = self.open[i]
		}
		cards = append(cards, run.following(held))
	}
	self.open = cards
	return cards
}
