//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_view_controller.go -- one program (DESIGN-UI T14): what it is
// and does now, its runs, and what the person may do with it. Its schedule, its
// file and its share, its template and its reviewer have controllers of their own;
// a new run, trust and refined runs are sheets of this one.
//
//   - The page follows the program. A status is shown as it is heard, and the page
//     is read again after it, one read at a time.
//   - An act names what it is about as it was shown: a link, a schedule, a
//     program's version. It is sent once. The page is read after it, so what is
//     shown is what the core has, not what was asked.
//   - A person trusts exactly the words shown. A character that can't be seen is
//     counted for them, since a model still reads it.

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

// The person's acts on the program shown (SidecarProgramSnapshot.Making and
// Failed), beside SidecarProgramActFavorite and SidecarProgramActStop.
const (
	SidecarProgramActRun        = "run"
	SidecarProgramActUnschedule = "unschedule"
	SidecarProgramActRevoke     = "revoke"
	SidecarProgramActNarrow     = "narrow"
	SidecarProgramActAttempts   = "attempts"
	SidecarProgramActNotify     = "notify"
)

// What is open over the page (SidecarProgramSnapshot.Sheet).
const (
	SidecarProgramSheetNone   = ""
	SidecarProgramSheetRun    = "run"
	SidecarProgramSheetTrust  = "trust"
	SidecarProgramSheetRefine = "refine"
)

// Where a program comes from. Each method runs off the view's goroutine.
type sidecarProgramSource interface {
	sidecarViewMember
	page(ctx context.Context) ([]byte, error)
	// the sidecar's id of the device in hand, "" for none yet
	deviceId() string
	// the person's devices' names by id, as far as they are known
	deviceNames(ctx context.Context) map[string]string
	// tells of each status of the program, and of each change of it that is no
	// status
	follow(changed func(), heard func(encoded []byte)) (Sub, error)
	// what its template's checks found
	checks(ctx context.Context) ([]byte, error)
	// whether this member is told when it finishes
	notifies(ctx context.Context) (bool, error)

	// each once, for a person who asked
	favorite(ctx context.Context, favorite bool) error
	stop(ctx context.Context) error
	// saves the text of that version again as the person's own, with the model of each agent on a personal plan
	keep(ctx context.Context, version string, planModels map[string]string) error
	unschedule(ctx context.Context) error
	revoke(ctx context.Context, shareId string) error
	narrow(ctx context.Context, shareId string) error
	setSingleAttempt(ctx context.Context, version string, singleAttempt bool) error
	// answers what the core has then
	setNotifies(ctx context.Context, notifies bool) (bool, error)
	// the person's enclaves that a run can be asked for now
	places(ctx context.Context) ([]*SidecarProgramRunPlace, error)
	// see sidecarModelTiersNeed
	waitModelTiers(ctx context.Context) (bool, error)
	// due is zero for the program's own deadline, and place "" for this device. An
	// answer that never came is errSidecarProgramRunUnsure
	run(ctx context.Context, inputs map[string]string, due time.Time, place string) ([]byte, error)
	reviewTrust(ctx context.Context) ([]byte, error)
	trust(ctx context.Context, version string) error
	// with no review, reads the one to confirm
	refine(ctx context.Context, on bool, model string, review string) ([]byte, error)
}

type SidecarProgramChangeListener interface {
	ProgramChanged()
}

// A new run, before it starts. Immutable.
type SidecarProgramRunForm struct {
	Inputs *SidecarProgramInputList `json:"inputs"`
	// when it must end, 0 for the program's own deadline; whether the time is one
	// it can have
	DueAtMillis int64 `json:"due_at_millis"`
	DueFits     bool  `json:"due_fits"`
	// whether the time can be chosen, for the place chosen: use this, not the page's
	CanRunBy bool `json:"can_run_by"`
	// where it can start, this device first, empty where there is no choice; and the
	// key of the place chosen, "" for this device
	Places   *SidecarProgramRunPlaceList `json:"places"`
	PlaceKey string                      `json:"place_key"`
	// nobody here has read what its agents are told: say so before the run
	Untrusted bool `json:"untrusted"`
	CanStart  bool `json:"can_start"`
}

// An agent whose instructions the person trusts. Immutable.
type SidecarProgramTrustAgent struct {
	// untrusted, all of it, and whole
	Name         string `json:"name"`
	Role         string `json:"role"`
	Model        string `json:"model"`
	Instructions string `json:"instructions"`
	// characters of the instructions that can't be seen, which a model still reads
	HiddenCount int `json:"hidden_count"`
}

type SidecarProgramTrustAgentList struct {
	exportedList[*SidecarProgramTrustAgent]
}

func NewSidecarProgramTrustAgentList() *SidecarProgramTrustAgentList {
	return &SidecarProgramTrustAgentList{
		exportedList: *newExportedList[*SidecarProgramTrustAgent](),
	}
}

// What the person confirms, one of the two. Immutable.
type sidecarProgramTerms struct {
	trust  *SidecarProgramTrustAgentList
	refine *SidecarProgramRefine
}

// What the screen draws. Immutable.
type SidecarProgramSnapshot struct {
	Version   int64             `json:"version"`
	ProgramId string            `json:"program_id"`
	Read      *SidecarReadState `json:"read"`
	// nil until it is read
	Page *SidecarProgramPage `json:"page"`
	// its agents drawn, nil until SetGraphColumns said how many fit side by side
	Graph *SidecarProgramGraph `json:"graph"`
	// of its template, nil for a program of none, and until they are read
	Checks *SidecarTemplateChecks `json:"checks"`
	// the live status could not start: it is unavailable until Refresh
	StatusFailed bool `json:"status_failed"`
	// "Tell me when it finishes", this member's own; and whether it is known here.
	// Where it is not, the switch is unavailable, not off
	Notifies  bool `json:"notifies"`
	CanNotify bool `json:"can_notify"`

	// how many runs there are, the form that gives their list, a SidecarSize* value,
	// and those held, the newest first
	RunCount int                    `json:"run_count"`
	RunsSize string                 `json:"runs_size"`
	RunsList *SidecarListWindow     `json:"runs_list"`
	Runs     *SidecarProgramRunList `json:"runs"`

	// the act that is being made, and the one that failed and was not made again: a
	// SidecarProgramAct* value, "" for none, with the link it is about
	Making    string `json:"making"`
	MakingKey string `json:"making_key"`
	Failed    string `json:"failed"`
	FailedKey string `json:"failed_key"`
	// SidecarSaveNoKey or SidecarSaveNotConfirmed where the browser's key was the reason,
	// "" for any other
	FailedReason string `json:"failed_reason"`
	// why the run that Failed names did not start and what the person can do, nil for
	// any other act and for FailedReason
	Refusal *SidecarProgramRunRefusal `json:"refusal"`

	// a SidecarProgramSheet* value
	Sheet string `json:"sheet"`
	// a new run; nil without its sheet
	Form *SidecarProgramRunForm `json:"form"`
	// the sheets that confirm: where that is, and what is confirmed, nil until it is
	// read
	Review *SidecarReview                `json:"review"`
	Trust  *SidecarProgramTrustAgentList `json:"trust"`
	Refine *SidecarProgramRefine         `json:"refine"`
	// the run last started here, "" for none
	StartedRunId string `json:"started_run_id"`
}

// The snapshot's state. Immutable.
type sidecarProgramState struct {
	read         sidecarRead
	page         *SidecarProgramPage
	graph        *SidecarProgramGraph
	checks       *SidecarTemplateChecks
	statusFailed bool
	notifies     bool
	canNotify    bool
	// what the person's act sets, while it is made
	notifiesNext bool

	runCount int
	runs     sidecarWindow[SidecarProgramRun]
	runsRead sidecarRead

	making    string
	makingKey string
	failed    string
	failedKey string
	// why, where the browser's key was the reason
	failedReason string
	// of a run alone
	refusal *SidecarProgramRunRefusal

	sheet   string
	inputs  []*SidecarProgramInput
	due     time.Time
	dueFits bool
	// the enclaves to choose from, and the one chosen
	places       []*SidecarProgramRunPlace
	placeKey     string
	review       sidecarReviewState[sidecarProgramTerms]
	startedRunId string
}

// The tunables of a program's page.
type sidecarProgramSettings struct {
	// The time between a status and the read of the page it changed, and so the
	// least between two such reads: a run at work has many statuses a second, and
	// each is shown without the page. Long enough that the reads cost little, short
	// enough that a new agent or run is there as the person looks for it.
	RefreshInterval time.Duration
	Graph           *sidecarProgramGraphSettings
}

func defaultSidecarProgramSettings() *sidecarProgramSettings {
	return &sidecarProgramSettings{
		RefreshInterval: 3 * time.Second,
		Graph:           defaultSidecarProgramGraphSettings(),
	}
}

type SidecarProgramViewController struct {
	*sidecarView[sidecarProgramState]
	source    sidecarProgramSource
	programId string
	settings  *sidecarProgramSettings
	// between Start and Stop
	shown bool

	// the page as it was read, nil before
	page       *SidecarProgramPage
	pages      sidecarViewAsks
	answeredAt time.Time
	runs       *sidecarList[sidecarProgramState, SidecarProgramRun]
	held       *sidecarProgramRunsHeld
	follows    Sub
	// how many agents fit side by side in the drawing, and how many more the person
	// opened of those folded under one
	graphColumnCount int
	graphOpened      map[string]int
	graphVersion     int64
	// the pause before the page is read again after a status
	refreshes sidecarViewAsks
	// the next time the status changes with no word from the core
	ticks sidecarViewAsks

	// the status shown, and how many were heard
	status     *sidecarProgramStatus
	heardCount int64

	// the template's checks are read once for each look at the page
	checks     sidecarViewAsks
	checksRead bool
	// so is the member's own switch
	notices     sidecarViewAsks
	noticesRead bool

	// the places of the form that is open
	placeAsks sidecarViewAsks
	// a refused run waits for the page of the privacy tiers
	tierWaits sidecarViewAsks

	acts sidecarViewSends
	// what a favorite sets, while it is being made
	favorite bool
	// the act was made, and shows in the next page
	made bool

	// the change of refined runs that is confirmed
	refineOn    bool
	refineModel string
	reviewer    *sidecarReviewer[sidecarProgramState, sidecarProgramTerms]
}

// Opens a program for the member signed in to api.
func (self *Sidecar) OpenProgramViewController(api *Api, programId string) *SidecarProgramViewController {
	programId = idTextOf(programId)
	return newSidecarProgramViewController(
		self.ctx, newSidecarProgramSource(self, api, programId), programId,
		defaultSidecarViewSettings(), defaultSidecarListSettings(), defaultSidecarReviewSettings(), defaultSidecarProgramSettings(),
	)
}

func newSidecarProgramViewController(
	ownerCtx context.Context,
	source sidecarProgramSource,
	programId string,
	viewSettings *sidecarViewSettings,
	listSettings *sidecarListSettings,
	reviewSettings *sidecarReviewSettings,
	settings *sidecarProgramSettings,
) *SidecarProgramViewController {
	self := &SidecarProgramViewController{source: source, programId: programId, settings: settings, held: &sidecarProgramRunsHeld{}}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarProgramState{}, sidecarViewHooks[sidecarProgramState]{
		member: source,
		left: func(state *sidecarProgramState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		stop: func() {
			self.shown = false
			self.follows = nil
			self.reviewer.stop()
		},
	})
	// The runs are a section of the page: an app asks for the older ones at its end and
	// for nothing at its start, so a run that is shown is never dropped for them. The
	// page came with all of them.
	runSettings := *listSettings
	runSettings.RowLimit = math.MaxInt
	self.runs = newSidecarList(self.sidecarView, sidecarListConfig[sidecarProgramState, SidecarProgramRun]{
		source:      self.held,
		settings:    &runSettings,
		windowOf:    func(state *sidecarProgramState) *sidecarWindow[SidecarProgramRun] { return &state.runs },
		readOf:      func(state *sidecarProgramState) *sidecarRead { return &state.runsRead },
		compare:     compareSidecarProgramRuns,
		newestFirst: true,
	})
	self.reviewer = newSidecarReviewer(self.sidecarView, sidecarReviewerConfig[sidecarProgramState, sidecarProgramTerms]{
		settings: reviewSettings,
		stateOf: func(state *sidecarProgramState) *sidecarReviewState[sidecarProgramTerms] {
			return &state.review
		},
		review: self.readReview,
		act:    self.act,
	})
	return self
}

func (self *SidecarProgramViewController) AddListener(listener SidecarProgramChangeListener) Sub {
	return self.listen(listener.ProgramChanged)
}

func (self *SidecarProgramViewController) GetSnapshot() *SidecarProgramSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot, its runs as what changed since the version the app holds.
func (self *SidecarProgramViewController) GetSnapshotSince(version int64) *SidecarProgramSnapshot {
	state, nowVersion, held := self.since(version)
	snapshot := &SidecarProgramSnapshot{
		Version: nowVersion, ProgramId: self.programId, Read: state.read.snapshot(), Page: state.page, Graph: state.graph, Checks: state.checks, StatusFailed: state.statusFailed,
		RunCount: state.runCount, RunsSize: sidecarSizeOf(state.runCount), Runs: NewSidecarProgramRunList(),
		Making: state.making, MakingKey: state.makingKey, Failed: state.failed, FailedKey: state.failedKey, FailedReason: state.failedReason, Refusal: state.refusal,
		Sheet: state.sheet, Review: state.review.snapshot(state.sheet == SidecarProgramSheetTrust || state.sheet == SidecarProgramSheetRefine, true),
		StartedRunId: state.startedRunId, Notifies: state.notifies, CanNotify: state.canNotify,
	}
	if state.making == SidecarProgramActNotify {
		snapshot.Notifies = state.notifiesNext
	}
	if state.sheet == SidecarProgramSheetRun && state.page != nil {
		snapshot.Form = &SidecarProgramRunForm{
			Inputs: NewSidecarProgramInputList(), DueFits: state.due.IsZero() || state.dueFits, Untrusted: !state.page.Trusted, CanStart: state.canStart(),
			CanRunBy: state.page.CanRunBy && state.placeKey == "", Places: state.shownPlaces(), PlaceKey: state.placeKey,
		}
		snapshot.Form.Inputs.addAll(state.inputs...)
		if !state.due.IsZero() {
			snapshot.Form.DueAtMillis = state.due.UnixMilli()
		}
	}
	if state.review.shown != nil {
		snapshot.Trust = state.review.shown.trust
		snapshot.Refine = state.review.shown.refine
	}
	var heldRuns *sidecarWindow[SidecarProgramRun]
	if held != nil {
		heldRuns = &held.runs
	}
	snapshot.RunsList = sidecarListWindowOf(&state.runs, heldRuns, func(run *SidecarProgramRun) {
		snapshot.Runs.Add(run)
	})
	return snapshot
}

// Whether the run of the form can start.
func (self *sidecarProgramState) canStart() bool {
	return self.page != nil && self.page.CanRun && self.making == "" && (self.due.IsZero() || self.dueFits && self.page.CanRunBy) &&
		!slices.ContainsFunc(self.inputs, func(input *SidecarProgramInput) bool { return !input.Fits })
}

// The runs of the page read last, the older first. Safe for concurrent use.
type sidecarProgramRunsHeld struct {
	stateLock sync.Mutex
	runs      []*SidecarProgramRun
}

func (self *sidecarProgramRunsHeld) set(runs []*SidecarProgramRun) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.runs = runs
}

// Gives the run a status is of that status, which says more than its page does. A
// copy of the run, nil for none.
func (self *sidecarProgramRunsHeld) setStatus(status *sidecarProgramStatus) *SidecarProgramRun {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	// the newest runs are the ones at work
	for i, held := range slices.Backward(self.runs) {
		if held.Key == status.runId {
			run := *held
			run.Status = status.status
			self.runs[i] = &run
			given := run
			return &given
		}
	}
	return nil
}

func (self *sidecarProgramRunsHeld) readPage(ctx context.Context, request *sidecarPageRequest[SidecarProgramRun]) (*sidecarPage[SidecarProgramRun], error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return sidecarPageOf(self.runs, request, compareSidecarProgramRuns), nil
}

func (self *SidecarProgramViewController) start() {
	self.shown = true
	self.reviewer.start()
	if self.runs.opened {
		// a page that was being read as the view was hidden never came
		self.runs.refresh(false)
	}
	self.checksRead = false
	self.noticesRead = false
	self.follow()
	self.tick()
	self.ask(false)
	if self.page != nil && self.current().sheet == SidecarProgramSheetRun {
		// they were being read as the view was hidden, or changed since
		self.askPlaces()
	}
	self.waitTiers()
}

func (self *SidecarProgramViewController) follow() {
	if self.follows != nil || !self.checkMember() {
		return
	}
	sub, err := self.source.follow(func() {
		self.do(self.changed)
	}, func(encoded []byte) {
		if status := newSidecarProgramStatus(newSidecarJsonObject(encoded), time.Now()); status != nil && status.programId == self.programId {
			self.do(func() {
				self.heardCount += 1
				self.status = status
				self.showStatus()
				self.changed()
			})
		}
	})
	if err == nil {
		self.follows = sub
		self.keep(sub)
	}
	self.change(func(state *sidecarProgramState) {
		state.statusFailed = err != nil
	})
	self.showStatus()
}

// Reads the page again, and starts the live status where it could not: the
// person's pull or Retry.
func (self *SidecarProgramViewController) Refresh() {
	self.do(func() {
		self.change(func(state *sidecarProgramState) {
			state.failed = ""
			state.failedKey = ""
			state.failedReason = ""
		})
		self.checksRead = false
		self.noticesRead = false
		self.follow()
		self.ask(true)
	})
}

// Adds the runs before those held, as the person comes near the last. The newest
// ones stay, and a new run still goes in before them.
func (self *SidecarProgramViewController) LoadOlderRuns() {
	self.do(func() {
		self.runs.loadOlder()
		self.runs.setAtNewest(true)
	})
}

func (self *SidecarProgramViewController) LoadNewerRuns() {
	self.do(self.runs.loadNewer)
}

// Whether the newest run is in view.
func (self *SidecarProgramViewController) SetAtNewestRun(atNewest bool) {
	self.do(func() {
		self.runs.setAtNewest(atNewest)
	})
}

// Reads the page again after a moment, for all that happens until then.
func (self *SidecarProgramViewController) changed() {
	if self.refreshes.asking() {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.refreshes, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.RefreshInterval)
	}, func(_ bool, err error) {
		switch {
		case err != nil:
		case self.pages.asking():
			// it may be older than what was heard since
			self.changed()
		default:
			self.ask(false)
		}
	})
}

func (self *SidecarProgramViewController) ask(asked bool) {
	if !self.shown {
		return
	}
	heardCount := self.heardCount
	self.change(func(state *sidecarProgramState) {
		state.read.begin(asked)
	})
	sidecarViewAsk(self.sidecarView, &self.pages, func(ctx context.Context) (*SidecarProgramPage, error) {
		encoded, err := self.source.page(ctx)
		if err != nil {
			return nil, err
		}
		page := newSidecarProgramPage(encoded, self.programId, time.Now())
		if page == nil {
			return nil, &sidecarReadError{}
		}
		if page.Times != nil {
			page.Times.setDevice(self.source.deviceId())
		}
		if page.namesDevices() {
			page.setDeviceNames(self.source.deviceNames(ctx))
		}
		return page, nil
	}, func(page *SidecarProgramPage, err error) {
		self.settleAct()
		if err != nil {
			self.unread(err)
			return
		}
		if self.status == nil || heardCount == self.heardCount {
			// none is newer
			self.status = page.status
		}
		self.setPage(page)
	})
}

// The page could not be read. What is held stays, unless it may not be shown any
// more.
func (self *SidecarProgramViewController) unread(err error) {
	hidden := false
	self.change(func(state *sidecarProgramState) {
		hidden = state.read.fail(err, self.answeredAt)
	})
	if !hidden {
		return
	}
	self.page = nil
	self.status = nil
	self.held.set(nil)
	self.reviewer.giveUp("")
	self.change(func(state *sidecarProgramState) {
		*state = sidecarProgramState{read: state.read, statusFailed: state.statusFailed}
	})
}

func (self *SidecarProgramViewController) setPage(page *SidecarProgramPage) {
	self.page = page
	runCount := len(page.runs)
	self.held.set(page.runs)
	page.runs = nil
	self.held.setStatus(self.status)
	self.answeredAt = time.Now()
	self.change(func(state *sidecarProgramState) {
		sidecarReadAnswered(state, func(state *sidecarProgramState) *sidecarRead { return &state.read }, self.answeredAt, func() bool {
			state.page = self.shownPage(state)
			state.graph = self.newGraph()
			state.runCount = runCount
			state.inputs = state.inputsOf(page)
			return false
		})
	})
	if self.runs.opened {
		self.runs.refresh(false)
	} else {
		self.runs.open()
	}
	self.wake()
	if !self.sheetFits() {
		self.closeSheet()
	}
	self.readChecks()
	self.readNotices()
}

// The page to draw: with the newest status, and the act that is being made.
func (self *SidecarProgramViewController) shownPage(state *sidecarProgramState) *SidecarProgramPage {
	if self.page == nil {
		return nil
	}
	page := *self.page
	status := self.status
	if state.statusFailed {
		// what was read of it stops being so
		status = newSidecarProgramStatusUnavailable(self.programId)
	}
	page.Row = page.Row.shown(status, SidecarProgramGroupingSection)
	if state.making == SidecarProgramActFavorite {
		page.Row.Favorite = self.favorite
	}
	page.status = nil
	return &page
}

func (self *SidecarProgramViewController) newGraph() *SidecarProgramGraph {
	graph := newSidecarProgramGraph(self.page, self.graphColumnCount, self.graphOpened, self.settings.Graph)
	if graph != nil {
		self.graphVersion += 1
		graph.Version = self.graphVersion
	}
	return graph
}

// How many agents fit side by side, as the app lays the drawing out. With none said
// there is none, for an app that shows them as a list.
func (self *SidecarProgramViewController) SetGraphColumns(count int64) {
	self.do(func() {
		columnCount := int(min(max(count, 0), int64(self.settings.Graph.ColumnMaxCount)))
		if self.graphColumnCount != columnCount {
			self.graphColumnCount = columnCount
			self.change(func(state *sidecarProgramState) {
				state.graph = self.newGraph()
			})
		}
	})
}

// Draws more of the agents folded in the box of that name.
func (self *SidecarProgramViewController) OpenGraphFold(name string) {
	self.do(func() {
		graph := self.current().graph
		if graph == nil || !slices.ContainsFunc(graph.Boxes.getAll(), func(box *SidecarProgramGraphBox) bool { return 0 < box.FoldedCount && box.Name == name }) {
			return
		}
		if self.graphOpened == nil {
			self.graphOpened = map[string]int{}
		}
		self.graphOpened[name] += self.settings.Graph.BoxCount
		self.change(func(state *sidecarProgramState) {
			state.graph = self.newGraph()
		})
	})
}

// Shows a status that was heard, or that time changed.
func (self *SidecarProgramViewController) showStatus() {
	if self.page == nil {
		return
	}
	if run := self.held.setStatus(self.status); run != nil && self.runs.opened {
		self.runs.put(run)
	}
	self.change(func(state *sidecarProgramState) {
		state.page = self.shownPage(state)
	})
	self.wake()
}

// Looks again at the time the status changes by itself.
func (self *SidecarProgramViewController) wake() {
	self.ticks.drop()
	if self.status == nil || self.status.changesAt.IsZero() {
		return
	}
	at := self.status.changesAt
	sidecarViewAsk(self.sidecarView, &self.ticks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, time.Until(at))
	}, func(_ bool, err error) {
		if err == nil {
			self.tick()
		}
	})
}

func (self *SidecarProgramViewController) tick() {
	if self.status != nil && !self.status.changesAt.IsZero() {
		self.status = self.status.at(time.Now())
		self.showStatus()
	}
}

func (self *SidecarProgramViewController) readChecks() {
	if self.checksRead || self.page.Row.Kind != SidecarProgramKindTemplate || !self.page.IsOwner {
		return
	}
	self.checksRead = true
	sidecarViewAsk(self.sidecarView, &self.checks, self.source.checks, func(encoded []byte, err error) {
		var checks *SidecarTemplateChecks
		if err == nil {
			checks = newSidecarTemplateChecks(encoded, self.programId)
		}
		self.change(func(state *sidecarProgramState) {
			state.checks = checks
		})
	})
}

func (self *SidecarProgramViewController) readNotices() {
	if self.noticesRead || self.current().making == SidecarProgramActNotify {
		return
	}
	self.noticesRead = true
	sidecarViewAsk(self.sidecarView, &self.notices, self.source.notifies, func(notifies bool, err error) {
		if err != nil {
			// asked again with the next page only where it can come back: a core without
			// it is asked once
			readErr := &sidecarReadError{}
			self.noticesRead = !errors.As(err, &readErr) || !readErr.offline
			return
		}
		self.change(func(state *sidecarProgramState) {
			state.notifies = notifies
			state.canNotify = true
		})
	})
}

// An act on the page of kind, about key. One at a time, sent once.
func (self *SidecarProgramViewController) send(kind string, key string, write func(ctx context.Context) error, done func()) {
	self.tierWaits.drop()
	self.change(func(state *sidecarProgramState) {
		state.making = kind
		state.makingKey = key
		state.failed = ""
		state.failedKey = ""
		state.failedReason = ""
		state.refusal = nil
		state.page = self.shownPage(state)
	})
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
		return true, write(ctx)
	}, func(_ bool, err error) {
		if err == nil {
			self.made = true
			done()
		} else {
			self.change(func(state *sidecarProgramState) {
				state.making = ""
				state.makingKey = ""
				state.failed = kind
				state.failedKey = key
				state.failedReason = sidecarSaveKeyReason(err)
				if kind == SidecarProgramActRun {
					state.refusal = newSidecarProgramRunRefusal(err, self.page, state.due, state.places, time.Now())
					state.inputs = state.inputsOf(self.page)
				}
				state.page = self.shownPage(state)
			})
			self.waitTiers()
		}
		// what it came to is on the page, whether or not the answer came. Hidden, it
		// is read as the view shows again
		self.ask(false)
	})
}

// Ends the act whose page came, or will not.
func (self *SidecarProgramViewController) settleAct() {
	if self.made {
		self.made = false
		self.change(func(state *sidecarProgramState) {
			state.making = ""
			state.makingKey = ""
			state.page = self.shownPage(state)
		})
	}
}

// Whether the person may act on the page now.
func (self *SidecarProgramViewController) canAct() bool {
	return self.page != nil && self.current().making == ""
}

func (self *SidecarProgramViewController) SetFavorite(favorite bool) {
	self.do(func() {
		if self.canAct() && self.page.IsOwner && self.page.Row.Favorite != favorite {
			self.favorite = favorite
			self.send(SidecarProgramActFavorite, "", func(ctx context.Context) error { return self.source.favorite(ctx, favorite) }, func() {})
		}
	})
}

// Stops the program's agents on this device. Those elsewhere go on, and the page
// shows where.
func (self *SidecarProgramViewController) StopProgram() {
	self.do(func() {
		if self.canAct() && self.page.CanStop {
			self.send(SidecarProgramActStop, "", self.source.stop, func() {})
		}
	})
}

// Ends the schedule with the key shown.
func (self *SidecarProgramViewController) Unschedule(key string) {
	self.do(func() {
		if self.canAct() && self.page.CanUnschedule && self.page.Times.Key == key {
			self.send(SidecarProgramActUnschedule, key, self.source.unschedule, func() {})
		}
	})
}

// Ends a link the program is shared at.
func (self *SidecarProgramViewController) Revoke(key string) {
	self.do(func() {
		if self.canAct() && self.page.CanShare && slices.ContainsFunc(self.page.Links.getAll(), func(link *SidecarProgramLink) bool { return link.Key == key }) {
			self.send(SidecarProgramActRevoke, key, func(ctx context.Context) error { return self.source.revoke(ctx, key) }, func() {})
		}
	})
}

// Leaves a link that is for any account to the network's members alone, for good.
func (self *SidecarProgramViewController) Narrow(key string) {
	self.do(func() {
		if self.canAct() && self.page.CanShare && slices.ContainsFunc(self.page.Links.getAll(), func(link *SidecarProgramLink) bool {
			return link.Key == key && link.Audience == SidecarShareAnyone
		}) {
			self.send(SidecarProgramActNarrow, key, func(ctx context.Context) error { return self.source.narrow(ctx, key) }, func() {})
		}
	})
}

// Whether several attempts are made at once, for the version of the program
// shown: Models.Version.
func (self *SidecarProgramViewController) SetParallelAttempts(version string, parallel bool) {
	self.do(func() {
		models := (*SidecarProgramModels)(nil)
		if self.canAct() {
			models = self.page.Models
		}
		if models != nil && models.HasAttempts && models.Version == version && models.ParallelAttempts != parallel {
			self.send(SidecarProgramActAttempts, "", func(ctx context.Context) error {
				return self.source.setSingleAttempt(ctx, version, !parallel)
			}, func() {})
		}
	})
}

// Whether this member is told, on this device, when the program's goal is done or
// its run stops or fails.
func (self *SidecarProgramViewController) SetNotifies(notifies bool) {
	self.do(func() {
		state := self.current()
		if !self.canAct() || !state.canNotify || state.notifies == notifies {
			return
		}
		// one that is being read is of before this, and the next page asks what the
		// core has
		self.notices.drop()
		self.noticesRead = false
		self.change(func(state *sidecarProgramState) {
			state.notifiesNext = notifies
		})
		self.send(SidecarProgramActNotify, "", func(ctx context.Context) error {
			set, err := self.source.setNotifies(ctx, notifies)
			if err == nil && set != notifies {
				return errSidecarReview
			}
			return err
		}, func() {
			self.change(func(state *sidecarProgramState) {
				state.notifies = notifies
			})
		})
	})
}

// Whether the sheet open is still of what the page allows. One whose act was sent
// stays until its answer.
func (self *SidecarProgramViewController) sheetFits() bool {
	switch self.current().sheet {
	case SidecarProgramSheetRun:
		return self.page.CanRun || self.current().making == SidecarProgramActRun
	case SidecarProgramSheetTrust:
		return self.page.CanTrust || self.current().review.acting
	case SidecarProgramSheetRefine:
		return self.page.CanRefine || self.current().review.acting
	}
	return true
}

func (self *SidecarProgramViewController) openSheet(sheet string) {
	self.tierWaits.drop()
	self.reviewer.giveUp("")
	self.change(func(state *sidecarProgramState) {
		state.sheet = sheet
		state.failed = ""
		state.failedKey = ""
		state.failedReason = ""
		state.refusal = nil
		state.startedRunId = ""
	})
}

func (self *SidecarProgramViewController) closeSheet() {
	self.reviewer.giveUp("")
	self.placeAsks.drop()
	self.change(func(state *sidecarProgramState) {
		state.sheet = SidecarProgramSheetNone
		state.inputs = nil
		state.due = time.Time{}
		state.dueFits = false
		state.places, state.placeKey = nil, ""
	})
}

// Closes the sheet, unless its act was sent.
func (self *SidecarProgramViewController) CloseSheet() {
	self.do(func() {
		if state := self.current(); !state.review.acting && state.making != SidecarProgramActRun {
			self.closeSheet()
		}
	})
}

// Opens the form of a new run.
func (self *SidecarProgramViewController) OpenRun() {
	self.do(func() {
		if self.canAct() && self.page.CanRun && self.current().sheet == SidecarProgramSheetNone {
			self.openSheet(SidecarProgramSheetRun)
			self.change(func(state *sidecarProgramState) {
				state.inputs = state.inputsOf(self.page)
			})
			self.askPlaces()
		}
	})
}

// The inputs the page asks for, with what the person gave for each so far; nil
// without the form.
func (self *sidecarProgramState) inputsOf(page *SidecarProgramPage) []*SidecarProgramInput {
	if self.sheet != SidecarProgramSheetRun {
		return nil
	}
	inputs := []*SidecarProgramInput{}
	for _, input := range page.inputs {
		for _, held := range self.inputs {
			if held.Name == input.Name && held.Kind == input.Kind {
				input = input.with(held.Value)
				if self.refusal != nil && self.refusal.ReasonId == SidecarProgramRunRefusedInput && self.refusal.Input == input.Name {
					// the core said no to this value
					refused := *input
					refused.Fits = false
					input = &refused
				}
			}
		}
		inputs = append(inputs, input)
	}
	return inputs
}

func (self *SidecarProgramViewController) SetInput(name string, value string) {
	self.do(func() {
		if self.canAct() && self.current().sheet == SidecarProgramSheetRun {
			self.change(func(state *sidecarProgramState) {
				if state.refusal != nil && state.refusal.ReasonId == SidecarProgramRunRefusedInput && state.refusal.Input == name {
					state.forgetRefusal()
				}
				state.inputs = slices.Clone(state.inputs)
				for i, input := range state.inputs {
					if input.Name == name {
						state.inputs[i] = input.with(value)
					}
				}
			})
		}
	})
}

// The time the run must end by, 0 for the program's own deadline.
func (self *SidecarProgramViewController) SetDueAtMillis(dueAtMillis int64) {
	self.do(func() {
		if !self.canAct() || self.current().sheet != SidecarProgramSheetRun {
			return
		}
		due := time.Time{}
		if dueAtMillis != 0 {
			due = time.UnixMilli(dueAtMillis)
		}
		self.change(func(state *sidecarProgramState) {
			state.due = due
			state.dueFits = sidecarDueFits(due, time.Now())
			if state.refusal != nil && state.refusal.ReasonId == SidecarProgramRunRefusedDue {
				state.forgetRefusal()
			}
		})
	})
}

// A time ahead, that RFC 3339 can say.
func sidecarDueFits(due time.Time, now time.Time) bool {
	return now.Before(due) && due.UTC().Year() <= 9999
}

// Starts the run of the form.
func (self *SidecarProgramViewController) StartRun() {
	self.do(func() {
		state := self.current()
		if state.sheet != SidecarProgramSheetRun || !state.canStart() {
			return
		}
		due := state.due
		if !due.IsZero() && !sidecarDueFits(due, time.Now()) {
			// it passed while the form was open. The run is not started with another
			self.change(func(state *sidecarProgramState) {
				state.dueFits = false
			})
			return
		}
		inputs := map[string]string{}
		for _, input := range state.inputs {
			inputs[input.Name] = input.Value
		}
		runId, place := "", state.placeKey
		self.send(SidecarProgramActRun, "", func(ctx context.Context) error {
			encoded, err := self.source.run(ctx, inputs, due, place)
			if err != nil {
				return err
			}
			result := newSidecarJsonObject(encoded)
			programId, _ := result.id("program")
			startedRunId, _ := result.id("run")
			if programId != self.programId || startedRunId == "" {
				// something was started, and nobody can say what
				return errSidecarProgramRunUnsure
			}
			runId = startedRunId
			return nil
		}, func() {
			self.closeSheet()
			self.change(func(state *sidecarProgramState) {
				state.startedRunId = runId
			})
		})
	})
}

// Opens what each agent of the program is told, for the person to trust.
func (self *SidecarProgramViewController) ReviewTrust() {
	self.do(func() {
		if self.canAct() && self.page.CanTrust {
			self.review(SidecarProgramSheetTrust)
		}
	})
}

// Opens the change that refines each run with model, or with on false stops that.
func (self *SidecarProgramViewController) ReviewRefine(on bool, model string) {
	self.do(func() {
		if self.canAct() && self.page.CanRefine && (on && sidecarModelNameFits(model) || !on && model == "" && self.page.Refine != nil) {
			self.refineOn = on
			self.refineModel = model
			self.review(SidecarProgramSheetRefine)
		}
	})
}

func (self *SidecarProgramViewController) review(sheet string) {
	if state := self.current(); state.review.acting || state.sheet != SidecarProgramSheetNone && state.sheet != sheet {
		return
	}
	self.openSheet(sheet)
	self.reviewer.ask()
}

// Does what the review of version says: trusts the words shown, or changes how
// runs are refined.
func (self *SidecarProgramViewController) Confirm(reviewVersion int64) {
	self.do(func() {
		self.reviewer.actOn(reviewVersion)
	})
}

func (self *SidecarProgramViewController) readReview() func(ctx context.Context, now time.Time) (*sidecarHeldReview[sidecarProgramTerms], error) {
	on, model := self.refineOn, self.refineModel
	switch self.current().sheet {
	case SidecarProgramSheetTrust:
		return func(ctx context.Context, now time.Time) (*sidecarHeldReview[sidecarProgramTerms], error) {
			encoded, err := self.source.reviewTrust(ctx)
			if err != nil {
				return nil, err
			}
			return newSidecarProgramTrust(encoded, self.programId)
		}
	case SidecarProgramSheetRefine:
		return func(ctx context.Context, now time.Time) (*sidecarHeldReview[sidecarProgramTerms], error) {
			encoded, err := self.source.refine(ctx, on, model, "")
			if err != nil {
				return nil, err
			}
			return newSidecarProgramRefineReview(encoded, self.programId, on)
		}
	}
	return nil
}

// The instructions to trust (sidecar.ProgramTrustReview). Its version is what is
// trusted, so one that changes after this is refused.
func newSidecarProgramTrust(encoded []byte, programId string) (*sidecarHeldReview[sidecarProgramTerms], error) {
	object := newSidecarJsonObject(encoded)
	reviewProgramId, _ := object.id("program_id")
	version, _ := object.id("version")
	agents, agentsRead := object.wholeObjects("agents")
	if reviewProgramId != programId || version == "" || !object.has("trusted") || object.flag("trusted") || !agentsRead || len(agents) == 0 {
		return nil, errSidecarReview
	}
	list := NewSidecarProgramTrustAgentList()
	for _, one := range agents {
		instructions, ok := one.text("instructions")
		agent := &SidecarProgramTrustAgent{
			Name: one.shownText("name"), Role: one.shownText("role"), Model: one.shownText("model"),
			Instructions: sidecarShownText(instructions), HiddenCount: sidecarHiddenCount(instructions),
		}
		if !ok || agent.Name == "" {
			return nil, errSidecarReview
		}
		list.Add(agent)
	}
	return &sidecarHeldReview[sidecarProgramTerms]{token: version, shown: &sidecarProgramTerms{trust: list}}, nil
}

// The change of refined runs to confirm (sidecar.ProgramRefineView), whole: who
// could see what, and what it costs more.
func newSidecarProgramRefineReview(encoded []byte, programId string, on bool) (*sidecarHeldReview[sidecarProgramTerms], error) {
	object := newSidecarJsonObject(encoded)
	reviewProgramId, _ := object.id("program")
	review, _ := object.text("review")
	refine := newSidecarProgramRefine(object)
	if reviewProgramId != programId || strings.TrimSpace(review) == "" || refine.On != on ||
		on && (!sidecarModelNameFits(refine.Model) || !sidecarLabelKnown(refine.Label) || refine.Label != "local" && refine.Disclosure == "" ||
			refine.Cost == "" || refine.Approval == "") {
		return nil, errSidecarReview
	}
	return &sidecarHeldReview[sidecarProgramTerms]{token: review, shown: &sidecarProgramTerms{refine: refine}}, nil
}

func (self *SidecarProgramViewController) act(review *sidecarHeldReview[sidecarProgramTerms]) func(ctx context.Context) (*sidecarReviewOutcome, error) {
	on, model := self.refineOn, self.refineModel
	write := func(ctx context.Context) error {
		if review.shown.trust != nil {
			return self.source.trust(ctx, review.token)
		}
		encoded, err := self.source.refine(ctx, on, model, review.token)
		if err != nil {
			return err
		}
		object := newSidecarJsonObject(encoded)
		refine := newSidecarProgramRefine(object)
		programId, _ := object.id("program")
		if programId != self.programId || refine.On != on || on && (refine.Model != review.shown.refine.Model || refine.Label != review.shown.refine.Label) {
			return errSidecarReview
		}
		return nil
	}
	return func(ctx context.Context) (*sidecarReviewOutcome, error) {
		if err := write(ctx); err != nil {
			// it may have been done all the same: the page says
			self.do(func() { self.ask(false) })
			return nil, err
		}
		return &sidecarReviewOutcome{stage: SidecarReviewStageDone, then: func() {
			self.closeSheet()
			self.ask(false)
		}}, nil
	}
}
