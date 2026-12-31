//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_go_app_view_controller.go -- the pages of one Go app: its build, what
// it may do, what it publishes, how it runs and where else it could (DESIGN-UI
// T73 to T77; DESIGN-COMPUTE.md §58). Its log grows by the line, so that is a
// controller of its own (sidecar_go_app_log_view_controller.go).
//
//   - The core holds the build and the runs. The controller reads the whole page
//     again at each word of a change, a few times a second at the most, and what
//     the person asked for shows as being done until a page read after it.
//   - Whatever decides for the person names the digest of what was shown. One
//     that moved on is refused here, or by the core, and the card is read again.
//     Nothing is ever allowed by itself: the kept permissions of a file that was
//     built again start with none ticked, and a budget with nothing.
//   - Stop goes past whatever else is being done.

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The tunables of a Go app's pages.
type sidecarGoAppSettings struct {
	// how long a name may be published for, as far as the network lets it, beside
	// the time the core proposes and the longest it allows
	PublishDurations []time.Duration
	// the most files of the source that a page lists. A folder of more is opened in
	// the editor's own search
	SourceRowCount int
	// how many faults are given, and how many more as the person scrolls
	FaultPageRowCount int
}

func defaultSidecarGoAppSettings() *sidecarGoAppSettings {
	return &sidecarGoAppSettings{
		PublishDurations:  []time.Duration{time.Hour, 24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour},
		SourceRowCount:    200,
		FaultPageRowCount: 50,
	}
}

type SidecarGoAppChangeListener interface {
	GoAppChanged()
}

// A review with what is worked out of it.
type sidecarGoAppReviewed struct {
	review *sidecarGoAppReview
	// of each change, in order, whole
	lines []*SidecarDiffLineList
}

// The snapshot's state. Immutable.
type sidecarGoAppState struct {
	read sidecarRead
	page *sidecarGoAppPage

	faultSearch   string
	faultPath     string
	faultFiltered bool
	faultFound    int
	faultGroups   *SidecarGoAppFaultGroupList
	faults        sidecarWindow[SidecarGoAppFault]

	// the build that waits for a yes to the download of the tools, nil for none
	toolsAsk *sidecarGoAppToolsAsk

	// what the person chose of a publish, for the question with this digest
	choiceDigest   string
	audienceId     string
	durationMillis int64

	// the card before a run, nil when it is not open
	reviewed  *sidecarGoAppReviewed
	keptKeys  []string
	openPaths []string

	placesOpen     bool
	placesRead     sidecarRead
	places         *sidecarGoAppPlaces
	placesReviewed *sidecarGoAppReviewed
	pickedDeviceId string

	makingId         string
	makingKey        string
	stopping         bool
	startingDeviceId string
	failedId         string
	errorId          string
	errorText        string
}

// A build that the person asked for. Immutable.
type sidecarGoAppToolsAsk struct {
	addModules bool
}

type SidecarGoAppViewController struct {
	*sidecarView[sidecarGoAppState]
	source   sidecarGoAppsSource
	settings *sidecarGoAppSettings
	// what the page was opened by: a key, a folder or a file in one
	opened string

	// the goroutine's own
	reader          *sidecarReader[sidecarGoAppState, *sidecarGoAppPage]
	faultKeeper     sidecarRowKeeper[SidecarGoAppFault]
	faultShownCount int
	pace            sidecarViewPace
	reviews         sidecarViewAsks
	// the card before a run is being read, and the person's Run waits for it
	reviewing    bool
	reviewStarts bool
	placeReader  *sidecarReader[sidecarGoAppState, *sidecarGoAppPlaces]
	// Stop is apart, so that it waits for nothing, and so is what another device
	// has to do, so that nothing waits for that
	acts   sidecarViewSends
	stops  sidecarViewSends
	starts sidecarViewSends
	// the core has what is being made, or what is being stopped: the next page
	// shows it
	made        bool
	stoppedMade bool
	// the core was asked to make its compiler ready, once for each page that opens:
	// what the person ended is not begun again
	prepared bool
	prepares sidecarViewSends
}

// Opens the Go app of the member signed in to api that key names: the Key of a
// row, a folder with a go.mod, or a file in one, as the editor has it.
func (self *Sidecar) OpenGoAppViewController(api *Api, key string) *SidecarGoAppViewController {
	return newSidecarGoAppViewController(self.ctx, newSidecarGoAppsSource(self, api), key, defaultSidecarViewSettings(), defaultSidecarGoAppSettings())
}

func newSidecarGoAppViewController(
	ownerCtx context.Context,
	source sidecarGoAppsSource,
	key string,
	viewSettings *sidecarViewSettings,
	settings *sidecarGoAppSettings,
) *SidecarGoAppViewController {
	self := &SidecarGoAppViewController{
		source:          source,
		settings:        settings,
		opened:          key,
		faultShownCount: settings.FaultPageRowCount,
	}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarGoAppState{
		faultGroups: NewSidecarGoAppFaultGroupList(),
	}, sidecarViewHooks[sidecarGoAppState]{
		member: source,
		left: func(state *sidecarGoAppState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		stop: func() {
			self.dropReview()
			// a page that comes back asks nothing that nobody waits for any more
			self.dropToolsAsk()
		},
		forget: func(state *sidecarGoAppState) {
			if state.read.hidden != "" {
				*state = sidecarGoAppState{read: state.read, faultGroups: NewSidecarGoAppFaultGroupList()}
			}
		},
	})
	self.reader = &sidecarReader[sidecarGoAppState, *sidecarGoAppPage]{
		view:   self.sidecarView,
		readOf: func(state *sidecarGoAppState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarGoAppPage, error) {
			return source.page(ctx, key)
		},
		set: func(state *sidecarGoAppState, page *sidecarGoAppPage) bool {
			state.page = page
			self.showFaults(state)
			return false
		},
		done: self.settle,
	}
	self.placeReader = &sidecarReader[sidecarGoAppState, *sidecarGoAppPlaces]{
		view:   self.sidecarView,
		readOf: func(state *sidecarGoAppState) *sidecarRead { return &state.placesRead },
		read: func(ctx context.Context) (*sidecarGoAppPlaces, error) {
			return source.places(ctx, key)
		},
		set: func(state *sidecarGoAppState, places *sidecarGoAppPlaces) bool {
			// what was ticked was ticked for something else
			if !places.shows(state.placesReviewed) {
				state.keptKeys, state.openPaths = nil, nil
				state.placesReviewed = newSidecarGoAppReviewed(places.review)
			}
			state.places = places
			if !slices.ContainsFunc(places.places, func(place *sidecarGoAppPlace) bool {
				return place.deviceId == state.pickedDeviceId && place.canPick()
			}) {
				state.pickedDeviceId = ""
			}
			return len(places.places) == 0
		},
	}
	return self
}

func (self *SidecarGoAppViewController) AddListener(listener SidecarGoAppChangeListener) Sub {
	return self.listen(listener.GoAppChanged)
}

func (self *SidecarGoAppViewController) start() {
	sidecarViewFollow(self.sidecarView, &self.pace, func(changed func()) Sub {
		return self.source.follow(func(key string, logOnly bool) {
			// the view's own state is read here with its lock alone
			page := self.current().page
			if !logOnly && (key == "" || page == nil || key == page.app.key) {
				changed()
			}
		})
	}, func() { self.read(false) })
	self.read(false)
	if state := self.current(); state.reviewed != nil && state.makingId == "" {
		self.readReview(false)
	}
}

// Reads the page again, and the card Keep running on with it.
func (self *SidecarGoAppViewController) read(asked bool) {
	self.reader.ask(asked)
	if self.current().placesOpen {
		self.placeReader.ask(asked)
	}
}

// Reads the pages again: the person's pull or Retry.
func (self *SidecarGoAppViewController) Refresh() {
	self.do(func() {
		if !self.stopped {
			self.read(true)
		}
	})
}

// A page was read, or could not be: what the core had by then is shown in it.
func (self *SidecarGoAppViewController) settle(err error) {
	if self.reader.askNext {
		// this one was asked for before
		return
	}
	made, stoppedMade := self.made, self.stoppedMade
	self.made, self.stoppedMade = false, false
	self.change(func(state *sidecarGoAppState) {
		if made {
			state.makingId, state.makingKey = "", ""
		}
		if stoppedMade {
			state.stopping = false
		}
	})
	if page := self.current().actable(); page != nil && !self.prepared && page.canBuild() && page.toolsByteCount() == 0 {
		self.prepared = true
		// the core tells of it once it has begun, and why it could not be is said by
		// the build that meets it
		sidecarViewSend(self.sidecarView, &self.prepares, func(ctx context.Context) (bool, error) {
			return true, self.source.prepare(ctx, page.app.key)
		}, func(_ bool, err error) {})
	}
}

// The page while it can be acted on, nil else.
func (self *sidecarGoAppState) actable() *sidecarGoAppPage {
	if self.read.hidden != "" {
		return nil
	}
	return self.page
}

func (self *sidecarGoAppPage) building() bool {
	return self.app.building || self.build != nil && self.build.phaseId != SidecarGoAppPhaseNone && !self.preparing()
}

// The app's compiler gets ready, and nobody is building.
func (self *sidecarGoAppPage) preparing() bool {
	return !self.app.building && self.build != nil && self.build.phaseId == SidecarGoAppPhasePrepare
}

// There is a go file to build.
func (self *sidecarGoAppPage) hasSource() bool {
	return slices.ContainsFunc(self.files, func(file *sidecarGoAppSource) bool { return strings.HasSuffix(file.path, ".go") })
}

// The last build ended with no file.
func (self *sidecarGoAppPage) buildFailed() bool {
	return self.build != nil && (0 < len(self.build.faults) || 0 < len(self.build.missingModules) || self.build.errorText != "")
}

func (self *sidecarGoAppPage) runsHere() bool {
	return slices.ContainsFunc(self.app.runs, func(run *sidecarGoAppRun) bool { return run.thisDevice && run.running() })
}

func (self *sidecarGoAppPlace) canPick() bool {
	return self.online && !self.running
}

// Sends one thing the person asked for. Nothing else is asked for until a page
// shows it. done runs first, with the state, when it went through.
func (self *SidecarGoAppViewController) act(makingId string, makingKey string, write func(ctx context.Context, key string) error, done func(state *sidecarGoAppState)) {
	page := self.current().actable()
	if page == nil || self.current().makingId != "" {
		return
	}
	self.made = false
	self.change(func(state *sidecarGoAppState) {
		state.makingId, state.makingKey = makingId, makingKey
		state.dropError()
	})
	self.send(&self.acts, page.app.key, write, func(err error) {
		if err != nil {
			self.change(func(state *sidecarGoAppState) { state.makingId, state.makingKey = "", "" })
			self.failed(makingId, err)
			if state := self.current(); state.errorId == SidecarGoAppErrorChanged && state.reviewed != nil {
				self.readReview(false)
			}
			return
		}
		self.made = true
		self.change(func(state *sidecarGoAppState) {
			if done != nil {
				done(state)
			}
		})
	})
}

func (self *SidecarGoAppViewController) send(sends *sidecarViewSends, key string, write func(ctx context.Context, key string) error, done func(err error)) {
	sidecarViewSend(self.sidecarView, sends, func(ctx context.Context) (bool, error) {
		return true, write(ctx, key)
	}, func(_ bool, err error) {
		done(err)
		// what it did, or what moved on before it
		self.read(false)
	})
}

func (self *sidecarGoAppState) dropError() {
	self.failedId, self.errorId, self.errorText = "", "", ""
}

func (self *SidecarGoAppViewController) failed(failedId string, err error) {
	errorId, errorText := sidecarGoAppErrorOf(err)
	self.change(func(state *sidecarGoAppState) {
		state.failedId, state.errorId, state.errorText = failedId, errorId, errorText
	})
}

// What was shown is not so any more, and nothing was sent.
func (self *SidecarGoAppViewController) moved(failedId string) {
	self.failed(failedId, &sidecarGoAppRefusal{id: SidecarGoAppErrorChanged})
}

// The error was seen.
func (self *SidecarGoAppViewController) DismissError() {
	self.do(func() { self.change((*sidecarGoAppState).dropError) })
}

// Builds the source. The file that was built before stays until this one is
// there. The first build in a browser downloads its tools, so it asks before
// (Build.AsksTools).
func (self *SidecarGoAppViewController) Build() {
	self.do(func() { self.build(false) })
}

// Adds the module of each of Build.MissingImports to the go.mod, and builds.
func (self *SidecarGoAppViewController) AddModules() {
	self.do(func() {
		if page := self.current().actable(); page != nil && page.build != nil && 0 < len(page.build.missingImports()) {
			self.build(true)
		}
	})
}

func (self *SidecarGoAppViewController) build(addModules bool) {
	page := self.current().actable()
	if page == nil || self.current().makingId != "" || !page.canBuild() {
		return
	}
	if 0 < page.toolsByteCount() {
		self.change(func(state *sidecarGoAppState) { state.toolsAsk = &sidecarGoAppToolsAsk{addModules: addModules} })
		return
	}
	self.startBuild(addModules)
}

func (self *SidecarGoAppViewController) startBuild(addModules bool) {
	self.act(SidecarGoAppDoBuild, "", func(ctx context.Context, key string) error {
		return self.source.build(ctx, key, addModules)
	}, nil)
}

// The person's yes to the download of the build tools, of the size they were
// shown (Build.ToolsByteCount), and the build that waited for it begins. One that
// is of another size by now is asked again with that.
func (self *SidecarGoAppViewController) AllowTools(byteCount int64) {
	self.do(func() {
		state := self.current()
		page := state.actable()
		if page == nil || !state.asksTools() || page.toolsByteCount() != byteCount {
			return
		}
		self.change(func(state *sidecarGoAppState) { state.toolsAsk = nil })
		self.startBuild(state.toolsAsk.addModules)
	})
}

// Their no: nothing is downloaded, and nothing is built.
func (self *SidecarGoAppViewController) DismissTools() {
	self.do(self.dropToolsAsk)
}

func (self *SidecarGoAppViewController) dropToolsAsk() {
	if self.current().toolsAsk != nil {
		self.change(func(state *sidecarGoAppState) { state.toolsAsk = nil })
	}
}

// The download is still to be asked for: nothing else brought the tools since.
func (self *sidecarGoAppState) asksTools() bool {
	page := self.actable()
	return self.toolsAsk != nil && self.makingId == "" && page != nil && page.canBuild() && 0 < page.toolsByteCount()
}

func (self *sidecarGoAppPage) toolsByteCount() int64 {
	if self.build == nil {
		return 0
	}
	return self.build.toolsByteCount
}

// The packages that no module of the go.mod has, in the order of the faults.
func (self *sidecarGoAppBuild) missingImports() []string {
	names := []string{}
	for _, fault := range self.faults {
		if fault.missingImport != "" && !slices.Contains(names, fault.missingImport) {
			names = append(names, fault.missingImport)
		}
	}
	return names
}

// Not while this device can't, and not before the size of what it would download
// is known.
func (self *sidecarGoAppPage) canBuild() bool {
	return self.hasSource() && !self.building() && 0 <= self.toolsByteCount() && (self.build == nil || self.build.cannotBuildId == "")
}

// Ends the build that is out, or what makes the compiler ready before one. The
// next build makes it ready then, or the next page that opens.
func (self *SidecarGoAppViewController) CancelBuild() {
	self.do(func() {
		if page := self.current().actable(); page != nil && (page.building() || page.preparing()) {
			self.act(SidecarGoAppDoCancelBuild, "", self.source.cancelBuild, nil)
		}
	})
}

// An engine that is too old for the compiler is too old for a Go app too.
func (self *sidecarGoAppPage) canRun() bool {
	return self.app.file != nil && !self.runsHere() && !self.building() &&
		(self.build == nil || self.build.cannotBuildId != SidecarGoAppCannotBuildEngine)
}

// Runs the file here. One that ran here before starts at once, and for another
// the card opens first (T74).
func (self *SidecarGoAppViewController) Run() {
	self.do(func() {
		state := self.current()
		if page := state.actable(); page == nil || !page.canRun() || state.makingId != "" || state.reviewed != nil {
			return
		}
		self.made = false
		if state.placesOpen {
			// a review stands on one card at a time
			self.placeReader.drop()
		}
		self.change(func(state *sidecarGoAppState) {
			state.closePlaces()
			state.makingId, state.makingKey = SidecarGoAppDoRun, ""
			state.dropError()
		})
		self.readReview(true)
	})
}

// Reads what the person sees before the run. When that is nothing, as for a file
// that ran before, it starts by itself, but only right after they tapped Run.
func (self *SidecarGoAppViewController) readReview(starts bool) {
	page := self.current().actable()
	if page == nil {
		return
	}
	self.reviewing, self.reviewStarts = true, starts
	sidecarViewAsk(self.sidecarView, &self.reviews, func(ctx context.Context) (*sidecarGoAppReviewed, error) {
		review, err := self.source.review(ctx, page.app.key)
		if err != nil {
			return nil, err
		}
		return newSidecarGoAppReviewed(review), nil
	}, func(reviewed *sidecarGoAppReviewed, err error) {
		self.reviewing = false
		if starts {
			self.change(func(state *sidecarGoAppState) { state.makingId = "" })
		}
		switch {
		case err != nil:
			self.failed(SidecarGoAppDoRun, err)
		case reviewed.review.seen:
			self.change((*sidecarGoAppState).closeReview)
			if starts {
				self.run(reviewed.review.digest, nil)
			}
		default:
			self.change(func(state *sidecarGoAppState) {
				if state.reviewed == nil || state.reviewed.review.digest != reviewed.review.digest {
					// what was ticked was ticked for something else
					state.keptKeys, state.openPaths = nil, nil
				}
				state.reviewed = reviewed
			})
		}
	})
}

func (self *SidecarGoAppViewController) run(digest string, keptKeys []string) {
	self.act(SidecarGoAppDoRun, "", func(ctx context.Context, key string) error {
		return self.source.run(ctx, key, digest, keptKeys)
	}, (*sidecarGoAppState).closeReview)
}

func (self *sidecarGoAppState) closeReview() {
	self.reviewed, self.keptKeys, self.openPaths = nil, nil, nil
}

// Drops the read of the card. A run that waited for it does not begin.
func (self *SidecarGoAppViewController) dropReview() {
	if self.reviewing {
		self.reviewing = false
		self.reviews.drop()
		if self.reviewStarts {
			self.change(func(state *sidecarGoAppState) { state.makingId = "" })
		}
	}
}

// Ticks a permission of the file that ran before, to keep it, or takes the tick
// away.
func (self *SidecarGoAppViewController) KeepPermission(permissionKey string, kept bool) {
	self.do(func() {
		reviewed := self.current().shownReview()
		if reviewed == nil || self.current().makingId != "" || !slices.ContainsFunc(reviewed.review.permissions, func(permission *sidecarGoAppPermission) bool {
			return permission.key == permissionKey
		}) {
			return
		}
		self.change(func(state *sidecarGoAppState) {
			state.keptKeys = sidecarGoAppWith(state.keptKeys, permissionKey, kept)
		})
	})
}

// A new slice of the texts with text in it, or without it.
func sidecarGoAppWith(texts []string, text string, with bool) []string {
	next := slices.DeleteFunc(slices.Clone(texts), func(held string) bool { return held == text })
	if with {
		next = append(next, text)
	}
	return next
}

// Shows the lines of a file that changed, or folds them.
func (self *SidecarGoAppViewController) OpenChange(path string, open bool) {
	self.do(func() {
		if self.current().shownReview() != nil {
			self.change(func(state *sidecarGoAppState) { state.openPaths = sidecarGoAppWith(state.openPaths, path, open) })
		}
	})
}

// Runs what the card shows, with what the person ticked. digest is the card's.
func (self *SidecarGoAppViewController) ConfirmRun(digest string) {
	self.do(func() {
		state := self.current()
		switch {
		case state.reviewed == nil || state.makingId != "":
		case state.reviewed.review.digest != digest:
			self.moved(SidecarGoAppDoRun)
		default:
			// a card read before the run began would open again after it
			self.dropReview()
			self.run(digest, state.keptKeys)
		}
	})
}

// Closes the card, and runs nothing.
func (self *SidecarGoAppViewController) CancelRun() {
	self.do(func() {
		self.dropReview()
		if self.current().makingId == "" {
			self.change(func(state *sidecarGoAppState) {
				state.closeReview()
				state.dropError()
			})
		}
	})
}

func (self *sidecarGoAppState) question(questionKey string) *sidecarGoAppQuestion {
	if page := self.actable(); page != nil {
		for _, question := range page.app.questions {
			if question.key == questionKey {
				return question
			}
		}
	}
	return nil
}

// Whether the device that asks can hear the answer.
func (self *sidecarGoApp) hears(question *sidecarGoAppQuestion) bool {
	return question.thisDevice || slices.ContainsFunc(self.runs, func(run *sidecarGoAppRun) bool {
		return run.deviceId == question.deviceId && run.online
	})
}

// Who may open the name a question asks for, and for how long: as the person
// chose, else the network's members, and the time the core proposes.
func (self *sidecarGoAppState) choiceOf(question *sidecarGoAppQuestion) (audienceId string, durationMillis int64) {
	if self.choiceDigest == question.digest {
		return self.audienceId, self.durationMillis
	}
	if slices.Contains(question.audienceIds, SidecarBridgeAudienceMembers) {
		audienceId = SidecarBridgeAudienceMembers
	} else if 0 < len(question.audienceIds) {
		audienceId = question.audienceIds[0]
	}
	return audienceId, question.durationMillis
}

// How long a name may be published for, the shortest first.
func (self *sidecarGoAppSettings) durationsMillis(question *sidecarGoAppQuestion) []int64 {
	durations := []int64{question.durationMillis}
	if question.durationMillis < question.longestDurationMillis {
		durations = append(durations, question.longestDurationMillis)
	}
	for _, duration := range self.PublishDurations {
		if duration.Milliseconds() < question.longestDurationMillis {
			durations = append(durations, duration.Milliseconds())
		}
	}
	slices.Sort(durations)
	return slices.Compact(durations)
}

// Chooses who may open the name, and for how long, on the card of a publish.
// digest is the question's.
func (self *SidecarGoAppViewController) SetPublish(questionKey string, digest string, audienceId string, durationMillis int64) {
	self.do(func() {
		state := self.current()
		question := state.question(questionKey)
		if question == nil || question.kindId != SidecarGoAppAskPublish || question.digest != digest || state.makingId != "" || question.approvalId != "" ||
			!slices.Contains(question.audienceIds, audienceId) || !slices.Contains(self.settings.durationsMillis(question), durationMillis) {
			return
		}
		self.change(func(state *sidecarGoAppState) {
			state.choiceDigest, state.audienceId, state.durationMillis = digest, audienceId, durationMillis
		})
	})
}

// Answers a question with one of its AccessIds. digest is the question's. A
// publish is allowed with Publish.
func (self *SidecarGoAppViewController) Answer(questionKey string, digest string, accessId string) {
	self.do(func() {
		question := self.current().question(questionKey)
		if question != nil && question.kindId == SidecarGoAppAskPublish && accessId != SidecarGoAppAccessDeny {
			return
		}
		self.answer(questionKey, digest, &sidecarGoAppAnswer{accessId: accessId})
	})
}

// Publishes the name of a question for audienceId and durationMillis, which are
// those the card shows.
func (self *SidecarGoAppViewController) Publish(questionKey string, digest string, audienceId string, durationMillis int64) {
	self.do(func() {
		state := self.current()
		if question := state.question(questionKey); question != nil && question.digest == digest {
			if question.kindId != SidecarGoAppAskPublish {
				return
			}
			if shownAudienceId, shownMillis := state.choiceOf(question); shownAudienceId != audienceId || shownMillis != durationMillis {
				self.moved(SidecarGoAppDoAnswer)
				return
			}
		}
		self.answer(questionKey, digest, &sidecarGoAppAnswer{
			accessId: SidecarGoAppAccessAllow, audienceId: audienceId, durationMillis: durationMillis,
		})
	})
}

func (self *SidecarGoAppViewController) answer(questionKey string, digest string, answer *sidecarGoAppAnswer) {
	state := self.current()
	question := state.question(questionKey)
	switch {
	case state.makingId != "" || question != nil && question.approvalId != "":
	case question == nil:
		self.failed(SidecarGoAppDoAnswer, &sidecarGoAppRefusal{id: SidecarGoAppErrorGone})
	case question.digest != digest:
		self.moved(SidecarGoAppDoAnswer)
	case !slices.Contains(question.answers(), answer.accessId):
	case !state.page.app.hears(question):
		self.failed(SidecarGoAppDoAnswer, &sidecarGoAppRefusal{id: SidecarGoAppErrorDeviceOffline})
	default:
		self.act(SidecarGoAppDoAnswer, questionKey, func(ctx context.Context, key string) error {
			return self.source.answer(ctx, key, questionKey, digest, answer)
		}, nil)
	}
}

// What a question can be answered with, the refusal last.
func (self *sidecarGoAppQuestion) answers() []string {
	if self.kindId == SidecarGoAppAskPublish {
		return []string{SidecarGoAppAccessAllow, SidecarGoAppAccessDeny}
	}
	answers := slices.DeleteFunc(slices.Clone(self.accessIds), func(accessId string) bool { return accessId == SidecarGoAppAccessDeny })
	return append(answers, SidecarGoAppAccessDeny)
}

// Ends the Go app at once on one device, or on every one with "".
func (self *SidecarGoAppViewController) StopGoApp(deviceId string) {
	deviceId = idTextOf(deviceId)
	self.do(func() {
		state := self.current()
		page := state.actable()
		if page == nil || state.stopping || !slices.ContainsFunc(page.app.runs, func(run *sidecarGoAppRun) bool {
			return run.active() && (deviceId == "" || run.deviceId == deviceId)
		}) {
			return
		}
		self.stoppedMade = false
		self.change(func(state *sidecarGoAppState) {
			state.stopping = true
			state.dropError()
		})
		self.send(&self.stops, page.app.key, func(ctx context.Context, key string) error {
			return self.source.stop(ctx, key, deviceId)
		}, func(err error) {
			if err == nil {
				self.stoppedMade = true
				return
			}
			self.change(func(state *sidecarGoAppState) { state.stopping = false })
			self.failed(SidecarGoAppDoStop, err)
		})
	})
}

// It is still needed on the device that asked.
func (self *SidecarGoAppViewController) KeepRunning(deviceId string) {
	deviceId = idTextOf(deviceId)
	self.do(func() {
		if page := self.current().actable(); page != nil && slices.ContainsFunc(page.app.runs, func(run *sidecarGoAppRun) bool {
			return run.deviceId == deviceId && run.running() && run.idle
		}) {
			self.act(SidecarGoAppDoKeep, deviceId, func(ctx context.Context, key string) error {
				return self.source.keep(ctx, key, deviceId)
			}, nil)
		}
	})
}

// Takes a permission away, which ends the run (WithdrawStops).
func (self *SidecarGoAppViewController) Withdraw(permissionKey string) {
	self.do(func() {
		if page := self.current().actable(); page != nil && slices.ContainsFunc(page.permissions, func(permission *sidecarGoAppPermission) bool {
			return permission.key == permissionKey
		}) {
			self.act(SidecarGoAppDoWithdraw, permissionKey, func(ctx context.Context, key string) error {
				return self.source.withdraw(ctx, key, permissionKey)
			}, nil)
		}
	})
}

// Sets what it may spend in a day, as the person typed it; "" and 0 for nothing.
func (self *SidecarGoAppViewController) SetDayBudget(usd string) {
	self.do(func() {
		if self.current().actable() == nil {
			return
		}
		nanoUsd, ok := parseSidecarUsd(usd)
		if zeros := strings.Trim(strings.TrimSpace(usd), "0"); !ok && zeros != "" && zeros != "." {
			self.failed(SidecarGoAppDoBudget, &sidecarGoAppRefusal{id: SidecarGoAppErrorAmount})
			return
		}
		self.act(SidecarGoAppDoBudget, "", func(ctx context.Context, key string) error {
			return self.source.setDayBudget(ctx, key, nanoUsd)
		}, nil)
	})
}

// Opens the card Keep running on, or Run on, or closes it. The card before a run
// here closes with it.
func (self *SidecarGoAppViewController) OpenPlaces(open bool) {
	self.do(func() {
		if self.current().placesOpen == open || open && self.current().actable() == nil {
			return
		}
		self.placeReader.drop()
		self.dropReview()
		self.change(func(state *sidecarGoAppState) {
			state.closePlaces()
			state.closeReview()
			state.placesOpen = open
			state.dropError()
		})
		if open {
			self.placeReader.ask(true)
		}
	})
}

func (self *sidecarGoAppState) closePlaces() {
	if self.placesReviewed != nil {
		self.keptKeys, self.openPaths = nil, nil
	}
	self.placesOpen = false
	self.placesRead, self.places, self.placesReviewed, self.pickedDeviceId = sidecarRead{}, nil, nil, ""
}

// What the person sees of the file, on whichever card is open: one at a time has
// a review.
func (self *sidecarGoAppState) shownReview() *sidecarGoAppReviewed {
	if self.placesReviewed != nil {
		return self.placesReviewed
	}
	return self.reviewed
}

// Whether the card already shows the review of these places.
func (self *sidecarGoAppPlaces) shows(reviewed *sidecarGoAppReviewed) bool {
	if self.review == nil || reviewed == nil {
		return self.review == nil && reviewed == nil
	}
	return self.review.digest == reviewed.review.digest
}

// A review with the lines of what changed worked out, nil for none.
func newSidecarGoAppReviewed(review *sidecarGoAppReview) *sidecarGoAppReviewed {
	if review == nil {
		return nil
	}
	reviewed := &sidecarGoAppReviewed{review: review}
	for _, change := range review.changes {
		reviewed.lines = append(reviewed.lines, newSidecarLineDiff(sidecarShownText(change.before), sidecarShownText(change.after)))
	}
	return reviewed
}

// Picks the device to keep it running on, one that is on.
func (self *SidecarGoAppViewController) PickPlace(deviceId string) {
	deviceId = idTextOf(deviceId)
	self.do(func() {
		state := self.current()
		if state.places == nil || state.startingDeviceId != "" || !slices.ContainsFunc(state.places.places, func(place *sidecarGoAppPlace) bool {
			return place.deviceId == deviceId && place.canPick()
		}) {
			return
		}
		self.change(func(state *sidecarGoAppState) { state.pickedDeviceId = deviceId })
	})
}

// Runs the file on deviceId too, the device that is picked, and lets that device
// publish the names the card shows, and with a review what is ticked there. digest
// is the card's. In a browser it takes the person's passkey. The card can be
// closed meanwhile: StartingDeviceId stands until that device runs it, or says
// why it does not.
func (self *SidecarGoAppViewController) RunOn(deviceId string, digest string) {
	deviceId = idTextOf(deviceId)
	self.do(func() {
		state := self.current()
		page := state.actable()
		if page == nil || state.places == nil || state.startingDeviceId != "" {
			return
		}
		if state.places.digest != digest || state.pickedDeviceId != deviceId || deviceId == "" {
			self.moved(SidecarGoAppDoRunOn)
			return
		}
		keptKeys := []string(nil)
		if state.placesReviewed != nil {
			keptKeys = state.keptKeys
		}
		self.change(func(state *sidecarGoAppState) {
			state.startingDeviceId = deviceId
			state.dropError()
		})
		self.send(&self.starts, page.app.key, func(ctx context.Context, key string) error {
			return self.source.runOn(ctx, key, deviceId, digest, keptKeys)
		}, func(err error) {
			self.change(func(state *sidecarGoAppState) { state.startingDeviceId = "" })
			if err != nil {
				self.failed(SidecarGoAppDoRunOn, err)
				return
			}
			self.placeReader.drop()
			self.change((*sidecarGoAppState).closePlaces)
		})
	})
}

// Finds the faults with search in their file or message, and those of one file
// alone when filtered; "" is the file of the faults that have none.
func (self *SidecarGoAppViewController) FindFaults(search string, path string, filtered bool) {
	self.do(func() {
		state := self.current()
		if !filtered {
			path = ""
		}
		if state.faultSearch == search && state.faultPath == path && state.faultFiltered == filtered {
			return
		}
		self.faultShownCount = self.settings.FaultPageRowCount
		sidecarViewSet(self.sidecarView, func(state *sidecarGoAppState) {
			state.faultSearch, state.faultPath, state.faultFiltered = search, path, filtered
			self.showFaults(state)
		})
	})
}

// Further down the faults, near the end of the rows held.
func (self *SidecarGoAppViewController) LoadMoreFaults() {
	self.do(func() {
		if self.current().faults.hasOlder {
			self.faultShownCount += self.settings.FaultPageRowCount
			sidecarViewSet(self.sidecarView, self.showFaults)
		}
	})
}

// Works the faults' list out of the page in state: by file, in the order the
// build told of them.
func (self *SidecarGoAppViewController) showFaults(state *sidecarGoAppState) {
	var faults []*sidecarGoAppFault
	if state.page != nil && state.page.build != nil {
		faults = state.page.build.faults
	}
	if len(faults) == 0 {
		// the next build's are other ones
		state.faultSearch, state.faultPath, state.faultFiltered = "", "", false
	}
	words := sidecarGoAppWords(state.faultSearch)
	paths := []string{}
	pathRows := map[string][]*SidecarGoAppFault{}
	pathCounts := map[string]int{}
	keyCounts := map[string]int{}
	for _, fault := range faults {
		key := fault.path + ":" + strconv.FormatInt(fault.line, 10) + ":" + strconv.FormatInt(fault.column, 10)
		keyCounts[key] += 1
		row := &SidecarGoAppFault{
			// two faults can be at one place
			Key:           key + "#" + strconv.Itoa(keyCounts[key]),
			Path:          sidecarViewLine(fault.path),
			Address:       fault.address,
			Line:          fault.line,
			Column:        fault.column,
			Message:       sidecarShownText(fault.message),
			MissingImport: sidecarViewLine(fault.missingImport),
		}
		if !sidecarGoAppFinds(words, row.Path, row.Message) {
			continue
		}
		if pathCounts[row.Path] == 0 {
			paths = append(paths, row.Path)
		}
		pathCounts[row.Path] += 1
		if !state.faultFiltered || state.faultPath == row.Path {
			pathRows[row.Path] = append(pathRows[row.Path], row)
		}
	}
	rows := []*SidecarGoAppFault{}
	groups := NewSidecarGoAppFaultGroupList()
	for _, path := range paths {
		rows = append(rows, pathRows[path]...)
		if sidecarSizeOf(len(faults)) != SidecarSizeSmall {
			groups.Add(&SidecarGoAppFaultGroup{Path: path, Count: pathCounts[path]})
		}
	}
	state.faultGroups = groups
	state.faultFound = len(rows)
	shownCount := len(rows)
	if sidecarSizeMediumCount < shownCount {
		shownCount = min(shownCount, self.faultShownCount)
	}
	state.faults = self.faultKeeper.keep(&state.faults, rows[:shownCount], len(rows))
}
