//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_settings_view_controller.go -- Settings > Agents (DESIGN-UI T72;
// COMPUTE §34.9, §34.11, §35.5, §36.9, §36.12 and §36.14): how the person's
// agents run, the folders that are watched, the weekly digest and the standing
// approvals. The instructions have a page of their own (T34).
//
// A choice is saved as it is made, by what was shown: when that moved, nothing
// is written and the page shows what it is now. Undo puts the last one back.
// What costs more, and what an Undo can't bring back, asks first.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

type SidecarAgentSettingsViewListener interface {
	// The snapshot changed. Called on a Go thread.
	AgentSettingsViewChanged()
}

// When a slow call is also sent to another copy of its model
// (SidecarAgentSettingsSnapshot.Hedge).
// Keep these untyped so gomobile exports them on every app platform.
const (
	// only while the person watches the run
	SidecarAgentHedgeAuto = "auto"
	SidecarAgentHedgeOn   = "on"
	SidecarAgentHedgeOff  = "off"
)

// What a run does when its session is busy (SidecarAgentSettingsSnapshot.WhenBusy).
const (
	SidecarAgentWhenBusyAuto       = "auto"
	SidecarAgentWhenBusyNewSession = "new_session"
	SidecarAgentWhenBusyQueue      = "queue"
)

// How far a folder's index is (SidecarAgentFolderRow.State), and what limits it
// (Warning).
const (
	SidecarAgentFolderReady       = "ready"
	SidecarAgentFolderIndexing    = "indexing"
	SidecarAgentFolderUnavailable = "unavailable"
	// looked through now and then: the system tells of no change here
	SidecarAgentFolderPeriodic = "periodic"
	// its index could not be kept
	SidecarAgentFolderCache = "cache"
)

// What waits for the person's word (SidecarAgentSettingsReview.Kind).
const (
	SidecarAgentReviewHedge  = "hedge"
	SidecarAgentReviewRevoke = "revoke"
	SidecarAgentReviewRemove = "remove_folder"
)

// The settings, for ErrorSetting and UndoSetting.
const (
	SidecarAgentSettingHedge       = "hedge"
	SidecarAgentSettingWhenBusy    = "when_busy"
	SidecarAgentSettingDeadline    = "deadline"
	SidecarAgentSettingProposalCap = "proposal_cap"
	SidecarAgentSettingFirstPass   = "first_pass"
	SidecarAgentSettingDigest      = "digest"
	SidecarAgentSettingApproval    = "approval"
	SidecarAgentSettingFolder      = "folder"
)

// Why the last change was not kept (SidecarAgentSettingsSnapshot.ErrorId),
// beside SidecarSaveNoKey and SidecarSaveNotConfirmed.
const (
	// it was changed elsewhere meanwhile, and shows what it is now
	SidecarAgentErrorChanged = "changed"
	SidecarAgentErrorOffline = "offline"
	// the folder can't be watched: a disk's root, the home folder, or none
	SidecarAgentErrorFolder = "folder_refused"
	// and a SidecarVault* or SidecarStorage* value, while it can't be saved for that
	SidecarAgentErrorFailed = "failed"
)

// The longest deadline, in minutes: it is kept in nanoseconds.
const sidecarAgentDeadlineMinutesMax = int64((1<<63 - 1) / int64(time.Minute))

// The tunables of the page.
type sidecarAgentSettingsViewSettings struct {
	view *sidecarViewSettings
	// Folders and approvals shown before more are asked for: more than the 100
	// that are shown whole, in groups.
	PageCount int
	// Between the reads of a folder's index while one is being made.
	IndexPollDelay time.Duration
	// How long the last change can be put back.
	UndoDelay time.Duration
}

func defaultSidecarAgentSettingsViewSettings() *sidecarAgentSettingsViewSettings {
	return &sidecarAgentSettingsViewSettings{
		view:           defaultSidecarViewSettings(),
		PageCount:      100,
		IndexPollDelay: 5 * time.Second,
		UndoDelay:      10 * time.Second,
	}
}

// Why a source did not keep a change.
type sidecarAgentSettingsError struct {
	// a SidecarAgentError* value
	id string
}

func (self *sidecarAgentSettingsError) Error() string {
	return "agent settings: " + self.id
}

// Where the page reads and writes. Every write is given what was shown, and
// makes none when that is not so any more (SidecarAgentErrorChanged).
type sidecarAgentSettingsSource interface {
	sidecarViewMember
	defaults(ctx context.Context) (*sidecarAgentDefaults, error)
	digest(ctx context.Context) (*sidecarAgentDigest, error)
	approvals(ctx context.Context) ([]sidecarAgentApproval, error)
	folders(ctx context.Context) ([]sidecarAgentFolder, error)
	setParallel(ctx context.Context, vault string, before sidecarAgentParallel, next sidecarAgentParallel) error
	setDeadlines(ctx context.Context, vault string, before sidecarAgentDeadlines, next sidecarAgentDeadlines) error
	setDigest(ctx context.Context, before sidecarAgentDigest, next sidecarAgentDigest) error
	revoke(ctx context.Context, approval sidecarAgentApproval) error
	addFolder(ctx context.Context, before []string, path string) error
	removeFolder(ctx context.Context, before []string, path string) error
	// told has what is left open now, with its digest; or why there is none.
	listen(told func(digest *sidecarAgentDigest, err error)) Sub
}

// What the person's runs start with.
type sidecarAgentDefaults struct {
	vault string
	// false for a member with no vault to keep them in
	writable                bool
	instructionsByteCount   int
	instructionsChangedTime time.Time
	// nil for one that this build does not know: it is not changed here
	parallel  *sidecarAgentParallel
	deadlines *sidecarAgentDeadlines
}

type sidecarAgentParallel struct {
	hedge    string
	whenBusy string
}

func (self sidecarAgentParallel) valid() bool {
	return slices.Contains([]string{SidecarAgentHedgeAuto, SidecarAgentHedgeOn, SidecarAgentHedgeOff}, self.hedge) &&
		slices.Contains([]string{SidecarAgentWhenBusyAuto, SidecarAgentWhenBusyNewSession, SidecarAgentWhenBusyQueue}, self.whenBusy)
}

type sidecarAgentDeadlines struct {
	defaultMinutes     int64
	proposalCapMinutes int64
	notifyFirstPass    bool
}

func (self sidecarAgentDeadlines) valid() bool {
	return 0 < self.defaultMinutes && self.defaultMinutes <= sidecarAgentDeadlineMinutesMax &&
		0 < self.proposalCapMinutes && self.proposalCapMinutes <= sidecarAgentDeadlineMinutesMax
}

// When the week's digest comes, in the device's time: day 0 is Sunday.
type sidecarAgentDigest struct {
	on     bool
	day    int
	hour   int
	minute int
}

func (self sidecarAgentDigest) valid() bool {
	return !self.on && self == (sidecarAgentDigest{}) ||
		self.on && 0 <= self.day && self.day < 7 && 0 <= self.hour && self.hour < 24 && 0 <= self.minute && self.minute < 60
}

// How finished work of a repository is merged, and whether it asks.
type sidecarAgentApproval struct {
	repository  string
	target      string
	remote      string
	destination string
	practice    string
	standing    bool
	// the approval that standing came from and when, "" and 0 for none on record. Another yes is another approval
	approvalId string
	allowedMs  int64
}

func (self sidecarAgentApproval) key() string {
	return sidecarDigestOf(self)
}

type sidecarAgentFolder struct {
	path            string
	state           string
	fileCount       int64
	repositoryCount int64
	warning         string
}

// The change that Undo puts back.
type sidecarAgentUndo struct {
	setting   string
	parallel  sidecarAgentParallel
	deadlines sidecarAgentDeadlines
	digest    sidecarAgentDigest
}

type sidecarAgentReview struct {
	kind     string
	approval sidecarAgentApproval
	path     string
}

type sidecarAgentSettingsState struct {
	read     sidecarRead
	defaults *sidecarAgentDefaults
	// chosen and on its way, nil for none
	nextParallel  *sidecarAgentParallel
	nextDeadlines *sidecarAgentDeadlines

	digestRead sidecarRead
	digest     *sidecarAgentDigest
	nextDigest *sidecarAgentDigest

	approvalsRead  sidecarRead
	approvals      []sidecarAgentApproval
	approvalsShown int

	foldersRead  sidecarRead
	folders      []sidecarAgentFolder
	foldersShown int
	folderQuery  string

	review *sidecarAgentReview
	undo   *sidecarAgentUndo

	errorSetting string
	errorId      string
}

func (self *sidecarAgentSettingsState) canChange() bool {
	return self.defaults != nil && self.defaults.writable
}

// As the page shows it: what is on its way counts already.
func (self *sidecarAgentSettingsState) parallelNow() *sidecarAgentParallel {
	if self.nextParallel != nil {
		return self.nextParallel
	}
	if self.defaults == nil {
		return nil
	}
	return self.defaults.parallel
}

func (self *sidecarAgentSettingsState) deadlinesNow() *sidecarAgentDeadlines {
	if self.nextDeadlines != nil {
		return self.nextDeadlines
	}
	if self.defaults == nil {
		return nil
	}
	return self.defaults.deadlines
}

func (self *sidecarAgentSettingsState) digestNow() *sidecarAgentDigest {
	if self.nextDigest != nil {
		return self.nextDigest
	}
	return self.digest
}

func (self *sidecarAgentSettingsState) isSaving() bool {
	return self.nextParallel != nil || self.nextDeadlines != nil || self.nextDigest != nil
}

func (self *sidecarAgentSettingsState) paths() []string {
	paths := []string{}
	for _, folder := range self.folders {
		paths = append(paths, folder.path)
	}
	return paths
}

// Names what the open review shows, "" for none.
func (self *sidecarAgentSettingsState) reviewRevision() string {
	review := self.review
	if review == nil {
		return ""
	}
	return sidecarDigestOf(review.kind, review.approval, review.path)
}

func (self *sidecarAgentSettingsState) begin() {
	self.review, self.undo, self.errorSetting, self.errorId = nil, nil, "", ""
}

// The page of the agents' settings. It is safe for concurrent use.
type SidecarAgentSettingsViewController struct {
	*sidecarView[sidecarAgentSettingsState]

	settings *sidecarAgentSettingsViewSettings
	source   sidecarAgentSettingsSource

	defaultsReader  sidecarReader[sidecarAgentSettingsState, *sidecarAgentDefaults]
	digestReader    sidecarReader[sidecarAgentSettingsState, *sidecarAgentDigest]
	approvalsReader sidecarReader[sidecarAgentSettingsState, []sidecarAgentApproval]
	foldersReader   sidecarReader[sidecarAgentSettingsState, []sidecarAgentFolder]
	indexPolls      sidecarViewAsks
	undoWaits       sidecarViewAsks
	// in order: a second choice is made on the first
	writes sidecarViewSends
}

// Opens Settings > Agents.
func (self *Sidecar) OpenAgentSettingsViewController(api *Api) *SidecarAgentSettingsViewController {
	return newSidecarAgentSettingsViewController(self.ctx, newSidecarAgentSettingsSource(self, api), defaultSidecarAgentSettingsViewSettings())
}

func newSidecarAgentSettingsViewController(ctx context.Context, source sidecarAgentSettingsSource, settings *sidecarAgentSettingsViewSettings) *SidecarAgentSettingsViewController {
	self := &SidecarAgentSettingsViewController{settings: settings, source: source}
	opening := sidecarAgentSettingsState{approvalsShown: settings.PageCount, foldersShown: settings.PageCount}
	self.sidecarView = newSidecarView(ctx, settings.view, opening, sidecarViewHooks[sidecarAgentSettingsState]{
		member: source,
		left: func(state *sidecarAgentSettingsState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.digestRead, state.approvalsRead, state.foldersRead = state.read, state.read, state.read
		},
		start: self.start,
	})
	self.defaultsReader = sidecarReader[sidecarAgentSettingsState, *sidecarAgentDefaults]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAgentSettingsState) *sidecarRead { return &state.read },
		read:   source.defaults,
		set: func(state *sidecarAgentSettingsState, defaults *sidecarAgentDefaults) bool {
			state.defaults = defaults
			return false
		},
	}
	self.digestReader = sidecarReader[sidecarAgentSettingsState, *sidecarAgentDigest]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAgentSettingsState) *sidecarRead { return &state.digestRead },
		read:   source.digest,
		set: func(state *sidecarAgentSettingsState, digest *sidecarAgentDigest) bool {
			state.digest = digest
			return false
		},
	}
	self.approvalsReader = sidecarReader[sidecarAgentSettingsState, []sidecarAgentApproval]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAgentSettingsState) *sidecarRead { return &state.approvalsRead },
		read:   source.approvals,
		set: func(state *sidecarAgentSettingsState, approvals []sidecarAgentApproval) bool {
			state.approvals = approvals
			if review := state.review; review != nil && review.kind == SidecarAgentReviewRevoke && !slices.Contains(approvals, review.approval) {
				state.review = nil
			}
			return len(approvals) == 0
		},
	}
	self.foldersReader = sidecarReader[sidecarAgentSettingsState, []sidecarAgentFolder]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAgentSettingsState) *sidecarRead { return &state.foldersRead },
		read: func(ctx context.Context) ([]sidecarAgentFolder, error) {
			folders, err := source.folders(ctx)
			self.do(func() {
				self.followIndexes(folders)
			})
			return folders, err
		},
		set: func(state *sidecarAgentSettingsState, folders []sidecarAgentFolder) bool {
			state.folders = folders
			if review := state.review; review != nil && review.kind == SidecarAgentReviewRemove && !slices.Contains(state.paths(), review.path) {
				state.review = nil
			}
			return len(folders) == 0
		},
	}
	return self
}

func (self *SidecarAgentSettingsViewController) AddListener(listener SidecarAgentSettingsViewListener) Sub {
	return self.listen(listener.AgentSettingsViewChanged)
}

func (self *SidecarAgentSettingsViewController) start() {
	self.defaultsReader.ask(false)
	self.approvalsReader.ask(false)
	self.foldersReader.ask(false)
	first := true
	self.keep(self.source.listen(func(digest *sidecarAgentDigest, err error) {
		self.do(func() {
			// what is left open brings its digest, so it is not read as well
			self.digestReader.asks.drop()
			self.digestReader.answered(digest, err)
			if !first {
				// a Finish may have left an approval
				self.approvalsReader.ask(false)
			}
			first = false
		})
	}))
	// the wait for its end was dropped with the page's stop
	self.waitForUndo()
}

// Reads the folders again while the index of one is being made.
func (self *SidecarAgentSettingsViewController) followIndexes(folders []sidecarAgentFolder) {
	self.indexPolls.drop()
	if !slices.ContainsFunc(folders, func(folder sidecarAgentFolder) bool { return folder.state == SidecarAgentFolderIndexing }) {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.indexPolls, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.IndexPollDelay)
	}, func(_ bool, err error) {
		if err == nil {
			self.foldersReader.ask(false)
		}
	})
}

// Reads all of it again, for the person's Retry or pull.
func (self *SidecarAgentSettingsViewController) Refresh() {
	self.do(func() {
		self.defaultsReader.ask(true)
		self.digestReader.ask(true)
		self.approvalsReader.ask(true)
		self.foldersReader.ask(true)
	})
}

// Takes back what the last change said.
func (self *SidecarAgentSettingsViewController) ClearError() {
	self.do(func() {
		self.change(func(state *sidecarAgentSettingsState) {
			state.errorSetting, state.errorId = "", ""
		})
	})
}

// -- the defaults

// Chooses when a slow call is hedged (SidecarAgentHedge*). On asks first, since
// both copies are paid for.
func (self *SidecarAgentSettingsViewController) SetHedge(hedge string) {
	self.do(func() {
		state := self.current()
		now := state.parallelNow()
		if now == nil || now.hedge == hedge || !state.canChange() {
			return
		}
		if hedge == SidecarAgentHedgeOn {
			self.openReview(&sidecarAgentReview{kind: SidecarAgentReviewHedge})
			return
		}
		next := *now
		next.hedge = hedge
		self.setParallel(SidecarAgentSettingHedge, next, true)
	})
}

// Chooses what a run does when its session is busy (SidecarAgentWhenBusy*).
func (self *SidecarAgentSettingsViewController) SetWhenBusy(whenBusy string) {
	self.do(func() {
		if now := self.current().parallelNow(); now != nil {
			next := *now
			next.whenBusy = whenBusy
			self.setParallel(SidecarAgentSettingWhenBusy, next, true)
		}
	})
}

// The deadline of a run that has none of its own, in minutes.
func (self *SidecarAgentSettingsViewController) SetDefaultMinutes(minutes int64) {
	self.do(func() {
		if now := self.current().deadlinesNow(); now != nil {
			next := *now
			next.defaultMinutes = minutes
			self.setDeadlines(SidecarAgentSettingDeadline, next, true)
		}
	})
}

// The longest deadline that an agent may propose, in minutes.
func (self *SidecarAgentSettingsViewController) SetProposalCapMinutes(minutes int64) {
	self.do(func() {
		if now := self.current().deadlinesNow(); now != nil {
			next := *now
			next.proposalCapMinutes = minutes
			self.setDeadlines(SidecarAgentSettingProposalCap, next, true)
		}
	})
}

// Whether the person is told that a first pass is ready.
func (self *SidecarAgentSettingsViewController) SetNotifyFirstPass(notify bool) {
	self.do(func() {
		if now := self.current().deadlinesNow(); now != nil {
			next := *now
			next.notifyFirstPass = notify
			self.setDeadlines(SidecarAgentSettingFirstPass, next, true)
		}
	})
}

// Turns the weekly digest off, or on at a day (0 is Sunday) and a time of this
// device.
func (self *SidecarAgentSettingsViewController) SetDigest(on bool, day int, hour int, minute int) {
	self.do(func() {
		next := sidecarAgentDigest{on: on, day: day, hour: hour, minute: minute}
		if !on {
			next = sidecarAgentDigest{}
		}
		self.setDigest(next, true)
	})
}

// Saves a choice of a setting, shown as chosen at once.
func (self *SidecarAgentSettingsViewController) setParallel(setting string, next sidecarAgentParallel, canUndo bool) {
	state := self.current()
	now := state.parallelNow()
	if now == nil || !state.canChange() || *now == next || !next.valid() {
		return
	}
	before, vault := *now, state.defaults.vault
	self.beginChange(setting, canUndo, sidecarAgentUndo{setting: setting, parallel: before}, func(state *sidecarAgentSettingsState) {
		state.nextParallel = &next
	})
	self.write(setting, func(ctx context.Context) error {
		return self.source.setParallel(ctx, vault, before, next)
	}, func(state *sidecarAgentSettingsState, kept bool) {
		if kept && state.defaults != nil {
			defaults := *state.defaults
			defaults.parallel = &next
			state.defaults = &defaults
		}
		if !kept || state.nextParallel != nil && *state.nextParallel == next {
			state.nextParallel = nil
		}
	}, func() {
		self.defaultsReader.asks.drop()
		self.defaultsReader.ask(false)
	})
}

func (self *SidecarAgentSettingsViewController) setDeadlines(setting string, next sidecarAgentDeadlines, canUndo bool) {
	state := self.current()
	now := state.deadlinesNow()
	if now == nil || !state.canChange() || *now == next || !next.valid() {
		return
	}
	before, vault := *now, state.defaults.vault
	self.beginChange(setting, canUndo, sidecarAgentUndo{setting: setting, deadlines: before}, func(state *sidecarAgentSettingsState) {
		state.nextDeadlines = &next
	})
	self.write(setting, func(ctx context.Context) error {
		return self.source.setDeadlines(ctx, vault, before, next)
	}, func(state *sidecarAgentSettingsState, kept bool) {
		if kept && state.defaults != nil {
			defaults := *state.defaults
			defaults.deadlines = &next
			state.defaults = &defaults
		}
		if !kept || state.nextDeadlines != nil && *state.nextDeadlines == next {
			state.nextDeadlines = nil
		}
	}, func() {
		self.defaultsReader.asks.drop()
		self.defaultsReader.ask(false)
	})
}

func (self *SidecarAgentSettingsViewController) setDigest(next sidecarAgentDigest, canUndo bool) {
	now := self.current().digestNow()
	if now == nil || *now == next || !next.valid() {
		return
	}
	before := *now
	self.beginChange(SidecarAgentSettingDigest, canUndo, sidecarAgentUndo{setting: SidecarAgentSettingDigest, digest: before}, func(state *sidecarAgentSettingsState) {
		state.nextDigest = &next
	})
	self.write(SidecarAgentSettingDigest, func(ctx context.Context) error {
		return self.source.setDigest(ctx, before, next)
	}, func(state *sidecarAgentSettingsState, kept bool) {
		if kept {
			state.digest = &next
		}
		if !kept || state.nextDigest != nil && *state.nextDigest == next {
			state.nextDigest = nil
		}
	}, func() {
		self.digestReader.asks.drop()
		self.digestReader.ask(false)
	})
}

// Shows a change as made, and that it can be put back.
func (self *SidecarAgentSettingsViewController) beginChange(setting string, canUndo bool, undo sidecarAgentUndo, set func(state *sidecarAgentSettingsState)) {
	self.undoWaits.drop()
	self.change(func(state *sidecarAgentSettingsState) {
		state.begin()
		set(state)
		if canUndo {
			state.undo = &undo
		}
	})
}

// Ends Undo a while after what it puts back was saved, which can take long where
// a key confirms it.
func (self *SidecarAgentSettingsViewController) waitForUndo() {
	if state := self.current(); state.undo == nil || state.isSaving() {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.undoWaits, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.UndoDelay)
	}, func(_ bool, err error) {
		if err == nil {
			self.change(func(state *sidecarAgentSettingsState) {
				state.undo = nil
			})
		}
	})
}

// Writes a change off the view's goroutine. When it is not kept, the page says
// so and shows what stands.
func (self *SidecarAgentSettingsViewController) write(setting string, write func(ctx context.Context) error, set func(state *sidecarAgentSettingsState, kept bool), read func()) {
	sidecarViewSend(self.sidecarView, &self.writes, func(ctx context.Context) (bool, error) {
		return true, write(ctx)
	}, func(_ bool, err error) {
		self.change(func(state *sidecarAgentSettingsState) {
			set(state, err == nil)
			if errorId := sidecarAgentSettingsErrorOf(err); errorId != "" {
				state.undo = nil
				state.errorSetting, state.errorId = setting, errorId
			}
		})
		self.waitForUndo()
		read()
	})
}

func sidecarAgentSettingsErrorOf(err error) string {
	if reason := sidecarSaveKeyReason(err); reason != "" {
		return reason
	}
	var settingsError *sidecarAgentSettingsError
	switch {
	case err == nil, errors.Is(err, errSidecarViewLeft), errors.Is(err, context.Canceled):
		return ""
	case errors.As(err, &settingsError):
		return settingsError.id
	case sidecarVaultWaiting(err) != "":
		return sidecarVaultWaiting(err)
	case sidecarIsOffline(err):
		return SidecarAgentErrorOffline
	}
	return SidecarAgentErrorFailed
}

// Puts back the last choice, while UndoSetting names it.
func (self *SidecarAgentSettingsViewController) Undo() {
	self.do(func() {
		undo := self.current().undo
		if undo == nil {
			return
		}
		switch undo.setting {
		case SidecarAgentSettingHedge, SidecarAgentSettingWhenBusy:
			self.setParallel(undo.setting, undo.parallel, false)
		case SidecarAgentSettingDigest:
			self.setDigest(undo.digest, false)
		default:
			self.setDeadlines(undo.setting, undo.deadlines, false)
		}
	})
}

// -- the approvals and the folders

// Asks before a standing approval is taken back.
func (self *SidecarAgentSettingsViewController) AskRevoke(approvalKey string) {
	self.do(func() {
		for _, approval := range self.current().approvals {
			if approval.key() == approvalKey && approval.standing {
				self.openReview(&sidecarAgentReview{kind: SidecarAgentReviewRevoke, approval: approval})
				return
			}
		}
	})
}

// Asks before a folder is watched no more.
func (self *SidecarAgentSettingsViewController) AskRemoveFolder(path string) {
	self.do(func() {
		if slices.Contains(self.current().paths(), path) {
			self.openReview(&sidecarAgentReview{kind: SidecarAgentReviewRemove, path: path})
		}
	})
}

// Watches a folder that the person picked with the system's own picker.
func (self *SidecarAgentSettingsViewController) AddFolder(path string) {
	self.do(func() {
		state := self.current()
		if !state.foldersRead.answered || slices.Contains(state.paths(), path) {
			return
		}
		before := state.paths()
		self.beginChange(SidecarAgentSettingFolder, false, sidecarAgentUndo{}, func(state *sidecarAgentSettingsState) {})
		self.write(SidecarAgentSettingFolder, func(ctx context.Context) error {
			return self.source.addFolder(ctx, before, path)
		}, func(state *sidecarAgentSettingsState, kept bool) {}, self.readFolders)
	})
}

func (self *SidecarAgentSettingsViewController) readFolders() {
	self.foldersReader.asks.drop()
	self.foldersReader.ask(false)
}

func (self *SidecarAgentSettingsViewController) openReview(review *sidecarAgentReview) {
	self.change(func(state *sidecarAgentSettingsState) {
		state.begin()
		state.review = review
	})
}

// Leaves the open review with nothing done.
func (self *SidecarAgentSettingsViewController) CancelReview() {
	self.do(func() {
		self.change(func(state *sidecarAgentSettingsState) {
			state.review = nil
		})
	})
}

// Does what the open review asks about, by its Revision.
func (self *SidecarAgentSettingsViewController) Confirm(revision string) {
	self.do(func() {
		state := self.current()
		review := state.review
		if review == nil || state.reviewRevision() != revision {
			return
		}
		switch review.kind {
		case SidecarAgentReviewHedge:
			if now := state.parallelNow(); now != nil {
				next := *now
				next.hedge = SidecarAgentHedgeOn
				self.setParallel(SidecarAgentSettingHedge, next, true)
			}
			self.change(func(state *sidecarAgentSettingsState) {
				state.review = nil
			})
		case SidecarAgentReviewRevoke:
			self.beginChange(SidecarAgentSettingApproval, false, sidecarAgentUndo{}, func(state *sidecarAgentSettingsState) {})
			self.write(SidecarAgentSettingApproval, func(ctx context.Context) error {
				return self.source.revoke(ctx, review.approval)
			}, func(state *sidecarAgentSettingsState, kept bool) {}, func() {
				self.approvalsReader.asks.drop()
				self.approvalsReader.ask(false)
			})
		case SidecarAgentReviewRemove:
			before := state.paths()
			self.beginChange(SidecarAgentSettingFolder, false, sidecarAgentUndo{}, func(state *sidecarAgentSettingsState) {})
			self.write(SidecarAgentSettingFolder, func(ctx context.Context) error {
				return self.source.removeFolder(ctx, before, review.path)
			}, func(state *sidecarAgentSettingsState, kept bool) {}, self.readFolders)
		}
	})
}

// Shows the folders whose path has every word of query, "" for all.
func (self *SidecarAgentSettingsViewController) SetFolderQuery(query string) {
	self.do(func() {
		self.change(func(state *sidecarAgentSettingsState) {
			state.folderQuery, state.foldersShown = query, self.settings.PageCount
		})
	})
}

func (self *SidecarAgentSettingsViewController) LoadMoreFolders() {
	self.do(func() {
		self.change(func(state *sidecarAgentSettingsState) {
			state.foldersShown += self.settings.PageCount
		})
	})
}

func (self *SidecarAgentSettingsViewController) LoadMoreApprovals() {
	self.do(func() {
		self.change(func(state *sidecarAgentSettingsState) {
			state.approvalsShown += self.settings.PageCount
		})
	})
}

func (self sidecarAgentFolder) matches(words []string) bool {
	path := strings.ToLower(self.path)
	for _, word := range words {
		if !strings.Contains(path, word) {
			return false
		}
	}
	return true
}
