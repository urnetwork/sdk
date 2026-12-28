//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_takeout_view_controller.go -- Account > Storage > Take everything out, and its row in Storage (sidecar_takeout.go
// has what is drawn).
//
//	standing  where the copy stands, from the member's core or the daemon that has it. It goes on while no screen shows it,
//	          and whatever opens this page later finds it
//	counted   once the page is there (Measure): the row in Storage alone counts nothing
//	place     its room is read as soon as it is picked, and again when the logins are turned on or off
//	yes       the person's own, once for each Begin and GoOn: this device's unlock, or a typed word where it can't ask for
//	          one, and then no logins (owner decision 1500). What they type isn't kept
//	logins    off in each new controller, and off again once a copy began. A hidden screen keeps the choice, since the
//	          system's folder picker hides it
//
// Nothing is chosen for the person, and nothing here opens by itself.

import (
	"context"
	"errors"
	"slices"

	"github.com/urnetwork/sidecar"
)

// The tunables of the page.
type sidecarTakeoutSettings struct {
	View *sidecarViewSettings
}

func defaultSidecarTakeoutSettings() *sidecarTakeoutSettings {
	return &sidecarTakeoutSettings{View: defaultSidecarViewSettings()}
}

// This computer has no unlock to ask for: the person types the standing's AsksWord.
var errSidecarTakeoutAsksWord = errors.New("takeout: this device has no unlock to ask for")

// Why nothing was done, by a SidecarTakeoutError* or SidecarUnlock* value.
type sidecarTakeoutRefusal struct {
	id string
	// the core's error it was made of, nil for none
	cause error
}

// The core's error, so that a storage that is moving is still found in it.
func (self *sidecarTakeoutRefusal) Unwrap() error {
	return self.cause
}

func (self *sidecarTakeoutRefusal) Error() string {
	return "takeout: " + self.id
}

// What the copies that are made here are.
type sidecarTakeoutHost struct {
	// ZIP files of at most this many bytes, 0 for a folder of files
	partByteCount int64
	// the app asks for the device's unlock before a call that says yes; else it is asked for behind the source
	appUnlocks bool
	// ur.io's page, which may not have a password
	noLogins bool
}

// One copy that begins or goes on.
type sidecarTakeoutAsk struct {
	// as ChoosePlace takes it. "" for a copy that goes on where it is
	place     string
	placeName string
	logins    bool
	// what the person typed
	word string
	// the app has no unlock to ask for (CannotUnlock)
	cannotUnlock bool
}

// The network's copy on this device. Safe for concurrent use. An error that says why is a *sidecarTakeoutRefusal, or
// errSidecarTakeoutAsksWord.
type sidecarTakeoutSource interface {
	host() sidecarTakeoutHost
	// calls changed when the standing may have changed, until ctx ends
	follow(ctx context.Context, changed func())
	standing(ctx context.Context) (*sidecar.TakeoutStanding, error)
	measure(ctx context.Context) error
	room(ctx context.Context, ask *sidecarTakeoutAsk) (*sidecar.TakeoutRoom, error)
	// each is the person's yes. It answers once the copy runs, or why not
	begin(ctx context.Context, ask *sidecarTakeoutAsk) error
	goOn(ctx context.Context, ask *sidecarTakeoutAsk) error
	cancel(ctx context.Context) error
	clearStopped(ctx context.Context) error
	clearDone(ctx context.Context) error
	// whether the stopped copy can go on from here
	canGoOn(copy *sidecar.TakeoutCopy) bool
	// the file that waits for ur.io's page, nil for none and in an app, and that it was saved
	waiting() *SidecarTakeoutFile
	saved(key string)
}

type sidecarTakeoutState struct {
	read sidecarRead
	host sidecarTakeoutHost
	// nil before the first answer. The source's, never changed
	standing *sidecar.TakeoutStanding
	goesOn   bool
	// ur.io's page saves it before the copy goes on, nil for none
	waiting *SidecarTakeoutFile

	logins       bool
	cannotUnlock bool

	place        string
	placeName    string
	readingPlace bool
	// the copy begins at that place by itself, nil for not (sidecar_takeout_begin.go)
	intent *sidecarTakeoutIntent
	// nil while it isn't known
	room *sidecar.TakeoutRoom

	actId string
	// why the last act did nothing. What stopped a copy is the standing's
	errorId string
}

// The page's controller. Safe for concurrent use.
type SidecarTakeoutViewController struct {
	*sidecarView[sidecarTakeoutState]
	source sidecarTakeoutSource
	told   sidecarViewFold

	// the rest is the view's goroutine's
	standing sidecarReader[sidecarTakeoutState, *sidecar.TakeoutStanding]
	rooms    sidecarViewAsks
	counting sidecarViewAsks
	// Measure was called, and nothing has counted since
	counts bool
	// between Start and Stop
	shown bool
	sends sidecarViewSends
}

func newSidecarTakeoutViewController(
	ownerCtx context.Context,
	source sidecarTakeoutSource,
	member sidecarViewMember,
	settings *sidecarTakeoutSettings,
) *SidecarTakeoutViewController {
	self := &SidecarTakeoutViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarTakeoutState{host: source.host()}, sidecarViewHooks[sidecarTakeoutState]{
		member: member,
		left: func(state *sidecarTakeoutState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: self.start,
		stop: func() {
			self.shown = false
			self.standing.drop()
			self.rooms.drop()
			self.counting.drop()
			self.dropIntent()
		},
		forget: func(state *sidecarTakeoutState) {
			if state.read.hidden != "" {
				state.standing, state.place, state.placeName, state.room, state.logins = nil, "", "", nil, false
				state.intent = nil
			}
		},
	})
	self.standing = sidecarReader[sidecarTakeoutState, *sidecar.TakeoutStanding]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTakeoutState) *sidecarRead { return &state.read },
		read:   source.standing,
		set: func(state *sidecarTakeoutState, standing *sidecar.TakeoutStanding) bool {
			state.stands(standing)
			state.host = source.host()
			state.goesOn = standing.State == sidecar.TakeoutStopped && standing.Copy != nil && source.canGoOn(standing.Copy)
			return false
		},
		done: func(error) { self.goOnWithIntent() },
	}
	return self
}

func (self *SidecarTakeoutViewController) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	self.shown = true
	self.standing.ask(false)
	if self.counts {
		self.count()
	}
	if state := self.current(); state.place != "" && state.room == nil {
		// the picker had hidden the page
		self.readRoom()
	}
	go self.source.follow(ctx, func() {
		self.told.do(self.do, func() {
			self.change(func(state *sidecarTakeoutState) { state.waiting = self.source.waiting() })
			if !self.stopped {
				self.standing.ask(false)
			}
		})
	})
}

// Calls listener once for the changes of the snapshot that come together, until the answer closes.
func (self *SidecarTakeoutViewController) AddListener(listener SidecarTakeoutListener) Sub {
	return self.listen(listener.TakeoutChanged)
}

// Reads where it stands again: the person's Retry or pull.
func (self *SidecarTakeoutViewController) Refresh() {
	self.do(func() { self.standing.ask(true) })
}

// Counts what there is, each time the page comes into sight. While a copy runs it does nothing. An app may call it before
// Start, which then counts.
func (self *SidecarTakeoutViewController) Measure() {
	self.do(func() {
		self.counts = true
		if self.shown {
			self.count()
		}
	})
}

func (self *SidecarTakeoutViewController) count() {
	sidecarViewAsk(self.sidecarView, &self.counting, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, self.source.measure(ctx)
	}, func(_ struct{}, err error) {
		self.counts = false
		if errorId := sidecarTakeoutErrorOf(err); errorId != SidecarTakeoutErrorNone {
			self.change(func(state *sidecarTakeoutState) { state.errorId = errorId })
		}
		self.standing.ask(false)
	})
}

// Puts the saved logins into the next copy, or leaves them out. It changes nothing about one that has begun.
func (self *SidecarTakeoutViewController) SetLogins(include bool) {
	self.do(func() {
		state := self.current()
		if state.logins == include || include && !state.canLogins() || state.actId != SidecarTakeoutActNone {
			return
		}
		self.change(func(state *sidecarTakeoutState) { state.logins = include })
		if state.place != "" {
			self.readRoom()
		}
	})
}

// This phone or Mac has no unlock that the app could ask for: AsksDeviceUnlock is then false, and AsksWord has the word
// that the person types. The copy has no logins.
func (self *SidecarTakeoutViewController) CannotUnlock() {
	self.do(func() {
		if state := self.current(); state.host.appUnlocks && !state.cannotUnlock {
			self.change(func(state *sidecarTakeoutState) { state.cannotUnlock, state.logins = true, false })
			if state.place != "" {
				self.readRoom()
			}
		}
	})
}

// Takes the folder that the person picked: its path, or what names it as SetStorageFolders' seam takes it, and its name as
// the system shows it, "" for a path. An empty dir takes the choice back. Its room is read next.
func (self *SidecarTakeoutViewController) ChoosePlace(dir string, name string) {
	self.do(func() {
		if self.current().actId != SidecarTakeoutActNone {
			return
		}
		if name == "" && self.current().host.partByteCount == 0 {
			name = dir
		}
		self.change(func(state *sidecarTakeoutState) {
			state.place, state.placeName, state.room, state.readingPlace = dir, name, nil, false
			state.errorId, state.intent = SidecarTakeoutErrorNone, nil
		})
		if dir == "" {
			self.rooms.drop()
			return
		}
		self.readRoom()
	})
}

func (self *SidecarTakeoutViewController) readRoom() {
	ask := self.current().asked("")
	self.change(func(state *sidecarTakeoutState) {
		state.room, state.readingPlace, state.errorId = nil, true, SidecarTakeoutErrorNone
	})
	sidecarViewAsk(self.sidecarView, &self.rooms, func(ctx context.Context) (*sidecar.TakeoutRoom, error) {
		return self.source.room(ctx, ask)
	}, func(room *sidecar.TakeoutRoom, err error) {
		self.change(func(state *sidecarTakeoutState) {
			state.room, state.readingPlace, state.errorId = room, false, sidecarTakeoutErrorOf(err)
		})
		self.goOnWithIntent()
	})
}

// Begins the copy at the place that was chosen: the person's press on Take everything out. word is what they typed for
// AsksWord, "" without one. Where AsksDeviceUnlock, the app calls it right after the unlock, and not without.
func (self *SidecarTakeoutViewController) Begin(word string) {
	self.do(func() {
		state := self.current()
		if !state.canBegin() {
			return
		}
		ask := state.asked(word)
		self.act(SidecarTakeoutActBegin, func(ctx context.Context) error { return self.source.begin(ctx, ask) }, func(state *sidecarTakeoutState) {
			state.place, state.placeName, state.room, state.logins = "", "", nil, false
		})
	})
}

// Goes on with the stopped copy: the person's press, with word as Begin has it. dir and name are "" for the place that it is
// at, else the folder that the person picked, which is the same one in another place: a disk that came back elsewhere.
func (self *SidecarTakeoutViewController) GoOn(dir string, name string, word string) {
	self.do(func() {
		state := self.current()
		if !state.canGoOn() {
			return
		}
		ask := &sidecarTakeoutAsk{place: dir, placeName: name, word: word, cannotUnlock: state.cannotUnlock}
		self.act(SidecarTakeoutActGoOn, func(ctx context.Context) error { return self.source.goOn(ctx, ask) }, nil)
	})
}

// Stops the copy. What is there stays, and it can go on.
func (self *SidecarTakeoutViewController) Cancel() {
	self.do(func() {
		if self.current().canCancel() {
			self.act(SidecarTakeoutActCancel, self.source.cancel, nil)
		}
	})
}

// ur.io's page alone: it saved the file of WaitingFile, by its Key, and the copy goes on. An app does nothing with it.
func (self *SidecarTakeoutViewController) FileSaved(key string) {
	self.do(func() {
		self.source.saved(key)
		self.change(func(state *sidecarTakeoutState) { state.waiting = self.source.waiting() })
	})
}

// Forgets the stopped copy, for a new one. Its files stay where they are.
func (self *SidecarTakeoutViewController) ClearStopped() {
	self.clear(sidecar.TakeoutStopped, self.source.clearStopped)
}

// Forgets the finished copy: the person closed its result. Its files stay.
func (self *SidecarTakeoutViewController) ClearDone() {
	self.clear(sidecar.TakeoutDone, self.source.clearDone)
}

func (self *SidecarTakeoutViewController) clear(from sidecar.TakeoutState, clear func(ctx context.Context) error) {
	self.do(func() {
		state := self.current()
		if state.actId != SidecarTakeoutActNone || state.standing == nil || state.standing.State != from {
			return
		}
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, clear(ctx)
		}, func(_ struct{}, err error) {
			self.change(func(state *sidecarTakeoutState) { state.errorId = sidecarTakeoutErrorOf(err) })
			if !self.stopped {
				self.standing.ask(false)
			}
		})
	})
}

// Sends one act of the person's, one at a time. done changes the state once it was taken, nil for nothing.
func (self *SidecarTakeoutViewController) act(actId string, act func(ctx context.Context) error, done func(state *sidecarTakeoutState)) {
	self.change(func(state *sidecarTakeoutState) { state.actId, state.errorId = actId, SidecarTakeoutErrorNone })
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecar.TakeoutStanding, error) {
		err := act(ctx)
		if err != nil && !errors.Is(err, errSidecarTakeoutAsksWord) {
			return nil, err
		}
		// read before the buttons are back, so that none stands for a moment that no longer fits
		standing, readErr := self.source.standing(ctx)
		if readErr != nil {
			standing = nil
		}
		return standing, err
	}, func(standing *sidecar.TakeoutStanding, err error) {
		self.change(func(state *sidecarTakeoutState) {
			state.actId, state.errorId = SidecarTakeoutActNone, sidecarTakeoutErrorOf(err)
			if standing != nil {
				state.stands(standing)
			}
			if err == nil && done != nil {
				done(state)
			}
		})
		if !self.stopped {
			self.standing.ask(false)
		}
	})
}

// What err says to the person.
func sidecarTakeoutErrorOf(err error) string {
	var refusal *sidecarTakeoutRefusal
	var unread *sidecarReadError
	switch {
	case err == nil, errors.Is(err, errSidecarTakeoutAsksWord):
		// the page asks for the word, which is no failure
		return SidecarTakeoutErrorNone
	case errors.As(err, &refusal):
		return refusal.id
	case errors.As(err, &unread) && unread.state == SidecarReadUnavailable:
		return SidecarTakeoutErrorUnavailable
	case sidecarIsOffline(err):
		return SidecarTakeoutErrorNetwork
	}
	return SidecarTakeoutErrorFailed
}

// The core's reason as the page knows it. A later core may have others.
func sidecarTakeoutErrorOfProblem(problem sidecar.TakeoutProblem) string {
	switch problem {
	case sidecar.TakeoutProblemNone, sidecar.TakeoutProblemWord:
		return SidecarTakeoutErrorNone
	case sidecar.TakeoutProblemFolder, sidecar.TakeoutProblemFolderGone, sidecar.TakeoutProblemFolderOther, sidecar.TakeoutProblemNoRoom,
		sidecar.TakeoutProblemNetwork, sidecar.TakeoutProblemLocked, sidecar.TakeoutProblemBusy, sidecar.TakeoutProblemTyped,
		sidecar.TakeoutProblemUnlock, sidecar.TakeoutProblemPersonOnly, sidecar.TakeoutProblemUnavailable:
		return string(problem)
	}
	return SidecarTakeoutErrorFailed
}

// Sets where it stands. A choice that no longer holds goes.
func (self *sidecarTakeoutState) stands(standing *sidecar.TakeoutStanding) {
	self.standing = standing
	if !self.canLogins() {
		self.logins = false
	}
}

func (self *sidecarTakeoutState) asked(word string) *sidecarTakeoutAsk {
	return &sidecarTakeoutAsk{place: self.place, placeName: self.placeName, logins: self.logins, word: word, cannotUnlock: self.cannotUnlock}
}

func (self *sidecarTakeoutState) canLogins() bool {
	return self.standing != nil && !self.host.noLogins && self.standing.CanLogins && self.standing.AsksWord == "" && !self.cannotUnlock
}

func (self *sidecarTakeoutState) stateId() string {
	if self.standing == nil {
		return ""
	}
	switch self.standing.State {
	case sidecar.TakeoutIdle, sidecar.TakeoutCounting, sidecar.TakeoutReady, sidecar.TakeoutRunning, sidecar.TakeoutWaiting,
		sidecar.TakeoutStopped, sidecar.TakeoutDone:
		return string(self.standing.State)
	}
	return ""
}

func (self *sidecarTakeoutState) canBegin() bool {
	return self.actId == SidecarTakeoutActNone && self.stateId() == SidecarTakeoutStateReady && self.place != "" && !self.readingPlace &&
		self.room != nil && self.room.Fits()
}

func (self *sidecarTakeoutState) canGoOn() bool {
	return self.actId == SidecarTakeoutActNone && self.stateId() == SidecarTakeoutStateStopped && self.goesOn
}

func (self *sidecarTakeoutState) canCancel() bool {
	stateId := self.stateId()
	return self.actId == SidecarTakeoutActNone && (stateId == SidecarTakeoutStateRunning || stateId == SidecarTakeoutStateWaiting)
}

// Whether the copy on the page has the logins: the one that runs or stopped, else the next one.
func (self *sidecarTakeoutState) hasLogins() bool {
	if copy := self.standing.Copy; copy != nil {
		return copy.Logins
	}
	return self.logins
}

// The page as it is now.
func (self *SidecarTakeoutViewController) GetSnapshot() *SidecarTakeoutSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarTakeoutSnapshot{
		Version: version, Read: state.read.snapshot(), StateId: state.stateId(), Parts: NewSidecarTakeoutPartList(), Left: NewSidecarTakeoutLeftList(),
		Missing:   NewSidecarTakeoutMissingList(),
		CanLogins: state.canLogins(), Logins: state.logins, Place: state.place, PlaceName: sidecarShownName(state.placeName), ReadingPlace: state.readingPlace,
		FreeByteCount: -1, HasRoom: true, PartByteCount: state.host.partByteCount, AsksDeviceUnlock: state.host.appUnlocks && !state.cannotUnlock,
		CanBegin: state.canBegin(), CanGoOn: state.canGoOn(), CanCancel: state.canCancel(), ActId: state.actId, ErrorId: state.errorId, WillBegin: state.intent != nil,
	}
	if state.cannotUnlock {
		snapshot.AsksWord = sidecar.TakeoutWord
	}
	if state.waiting != nil {
		waiting := *state.waiting
		snapshot.WaitingFile = &waiting
	}
	if state.room != nil {
		snapshot.NeedByteCount, snapshot.FreeByteCount, snapshot.HasRoom = state.room.NeedByteCount, state.room.FreeByteCount, state.room.Fits()
	}
	if state.standing != nil {
		state.show(snapshot)
	}
	return snapshot
}

func (self *SidecarTakeoutSnapshot) miss(missing *sidecar.TakeoutMissing) {
	self.Missing.Add(&SidecarTakeoutMissing{
		PartId: string(missing.PartKind), Name: sidecarShownName(missing.Name), Count: missing.Count, ByteCount: missing.ByteCount,
	})
}

// Adds what the standing says.
func (self *sidecarTakeoutState) show(snapshot *SidecarTakeoutSnapshot) {
	standing, hasLogins := self.standing, self.hasLogins()
	snapshot.ReadOnly, snapshot.LoginCount = standing.ReadOnly, standing.LoginCount
	if snapshot.AsksWord == "" {
		snapshot.AsksWord = standing.AsksWord
	}
	for _, part := range standing.Parts {
		if part.Count == 0 && part.ByteCount == 0 || part.Kind == sidecar.TakeoutPartLogins && !hasLogins {
			continue
		}
		snapshot.Parts.Add(&SidecarTakeoutPart{PartId: string(part.Kind), Count: part.Count, ByteCount: part.ByteCount, About: part.About, Done: part.Done, Unread: part.Unread})
		snapshot.ByteCount += part.ByteCount
		snapshot.About = snapshot.About || part.About
	}
	for _, left := range standing.Left {
		if left.Kind != sidecar.TakeoutLeftLogins || !hasLogins {
			snapshot.Left.Add(&SidecarTakeoutLeft{LeftId: string(left.Kind), Count: left.Count})
		}
	}
	if standing.Finished == nil {
		for _, missing := range standing.Missing {
			// they are counted for a copy without them too
			if missing.PartKind != sidecar.TakeoutPartLogins || hasLogins {
				snapshot.miss(missing)
			}
		}
		snapshot.MissingCount = int64(snapshot.Missing.Len())
	}
	if copy := standing.Copy; copy != nil {
		snapshot.RunningPartId, snapshot.DoneByteCount, snapshot.TotalByteCount = string(copy.PartKind), copy.DoneByteCount, copy.TotalByteCount
		if snapshot.Place == "" {
			snapshot.PlaceName = sidecarShownName(copy.PlaceName)
			if !self.host.noLogins {
				// a page's copy is at no place that it could name
				snapshot.Place = copy.PlaceId
				if snapshot.Place == "" && self.host.partByteCount == 0 {
					// a computer's daemon gives the path alone
					snapshot.Place = copy.PlaceName
				}
			}
		}
	}
	if finished := standing.Finished; finished != nil {
		snapshot.Done = &SidecarTakeoutDone{
			PlaceName: sidecarShownName(finished.PlaceName), Folder: finished.Path, ByteCount: finished.ByteCount, FileCount: finished.FileCount,
			UnreadCount: finished.UnreadCount, AtMillis: finished.EndedMillis,
		}
		for _, missing := range finished.Missing {
			snapshot.miss(missing)
		}
		snapshot.MissingCount = max(finished.MissingCount, int64(len(finished.Missing)))
	}
	if snapshot.ErrorId == SidecarTakeoutErrorNone && slices.Contains([]string{SidecarTakeoutStateIdle, SidecarTakeoutStateStopped}, snapshot.StateId) {
		snapshot.ErrorId = sidecarTakeoutErrorOfProblem(standing.Problem)
	}
}
