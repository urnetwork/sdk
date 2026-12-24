//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_restore_view_controller.go -- "Restore from an export", which a
// person with no other device left is offered beside "Set up" (DESIGN.md §18.8's
// Islands row, D-EVS-81): the export is looked at first, then restored with the 12
// words, and once Recovery's wait is over the words are entered again.
//
// What the page may say is what is known. The export's date and its devices are read
// from its own log, and nothing here can say what came after it, an objection to a
// recovery among them. Its devices have no names: those are sealed until this device
// is let in.
//
// The words come as one text of Restore and GoOn, from the field that ur.io's key
// origin draws, and never from the page. A code is made of them at once, and they
// are kept nowhere. Which word was wrong is never said.

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarStorageRestoreViewListener interface {
	StorageRestoreViewChanged()
}

// Where a restore stands (SidecarStorageRestoreSnapshot.StateId).
const (
	// not read yet
	SidecarStorageRestoreUnknown = ""
	// this device holds no empty store of its own, so there is nothing to restore into
	SidecarStorageRestoreNone = "none"
	// an export may be picked
	SidecarStorageRestoreReady = "ready"
	// a restore stopped on the way: the same export is picked again, and goes on
	SidecarStorageRestoreStopped = "stopped"
	// restored, and the words are entered again to begin the wait
	SidecarStorageRestoreUnfiled = "unfiled"
	// the page wasn't open in the days the request stood: the words ask again, and the wait starts over
	SidecarStorageRestoreLapsed = "lapsed"
	// restored, and this device waits to be let in: AdmitsAtMillis
	SidecarStorageRestoreWaiting = "waiting"
	// this device is let in, and the words open what was restored
	SidecarStorageRestoreAdmitted = "admitted"
)

// What is being done (SidecarStorageRestoreSnapshot.ActId).
const (
	SidecarStorageRestoreActNone    = ""
	SidecarStorageRestoreActCheck   = "check"
	SidecarStorageRestoreActRestore = "restore"
	SidecarStorageRestoreActGoOn    = "go_on"
)

// Why the last act did nothing (SidecarStorageRestoreSnapshot.ErrorId).
const (
	SidecarStorageRestoreErrorNone = ""
	// words the export does not know: another person's, or got after it was made
	SidecarStorageRestoreErrorWordsOther = "words_other"
	// words that were replaced before the export was made
	SidecarStorageRestoreErrorWordsReplaced = "words_replaced"
	// the export binds no recovery code
	SidecarStorageRestoreErrorNoWords = "no_words"
	// other members are in the network: one of their devices lets this one in
	SidecarStorageRestoreErrorMembers = "members"
	// the store of the export was held by an indexer
	SidecarStorageRestoreErrorIndexer = "indexer"
	// this device is in the export already
	SidecarStorageRestoreErrorKnown = "known"
	// the store holds something, or another tab or program has it open
	SidecarStorageRestoreErrorInUse = "in_use"
	// no export of this network, or a damaged one
	SidecarStorageRestoreErrorFiles = "files"
	// the store has no room for it
	SidecarStorageRestoreErrorNoRoom = "no_room"
	// anything else: it may be tried again
	SidecarStorageRestoreErrorRetry = "retry"
)

// One device that the export knows. It is a member again until the restore ends.
type SidecarStorageRestoreDevice struct {
	SidecarId      string `json:"sidecar_id"`
	AdmittedMillis int64  `json:"admitted_millis"`
	// admitted for a while only, or an agent's or a server's
	Ephemeral bool `json:"ephemeral"`
	Tagged    bool `json:"tagged"`
}

// gomobile list of the export's devices.
type SidecarStorageRestoreDeviceList struct {
	exportedList[*SidecarStorageRestoreDevice]
}

func NewSidecarStorageRestoreDeviceList() *SidecarStorageRestoreDeviceList {
	return &SidecarStorageRestoreDeviceList{exportedList: *newExportedList[*SidecarStorageRestoreDevice]()}
}

// What the picked export says of itself.
type SidecarStorageRestoreExport struct {
	// when it was made: everything newer is not in it
	TimeMillis int64                            `json:"time_millis"`
	Devices    *SidecarStorageRestoreDeviceList `json:"devices"`
	// how many members its network had. Above 1 it is not restored this way
	MemberCount int64 `json:"member_count"`
	HasCode     bool  `json:"has_code"`
	// if it is restored now: from when this device may be let in, and the time by
	// which the app has to have been opened once after that
	AdmitsAtMillis int64 `json:"admits_at_millis"`
	LapsesAtMillis int64 `json:"lapses_at_millis"`
}

// The page as it is now.
type SidecarStorageRestoreSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// a SidecarStorageRestore* value
	StateId string `json:"state_id"`
	// the export that was picked and checked whole, nil for none
	Export *SidecarStorageRestoreExport `json:"export"`
	// while waiting: from when this device may be let in, and the time by which the
	// app has to have been opened once after that, 0 when the store does not say
	AdmitsAtMillis int64 `json:"admits_at_millis"`
	LapsesAtMillis int64 `json:"lapses_at_millis"`
	// what is being done, and why the last act did nothing
	ActId      string `json:"act_id"`
	ErrorId    string `json:"error_id"`
	ErrorActId string `json:"error_act_id"`
}

// Where a restore stands, as this device's store says.
type sidecarStorageRestoreReading struct {
	stateId  string
	admitsAt time.Time
	lapsesAt time.Time
}

// Whether an export may be picked now.
func (self *sidecarStorageRestoreReading) takesExport() bool {
	return self.stateId == SidecarStorageRestoreReady || self.stateId == SidecarStorageRestoreStopped
}

// Where the controller reads and acts. Safe for concurrent use.
type sidecarStorageRestoreSource interface {
	// calls changed when the store may have changed, until ctx ends
	follow(ctx context.Context, changed func())
	reading(ctx context.Context) (*sidecarStorageRestoreReading, error)
	// checks the export in the files the person picked, whole, and writes nothing. The
	// source keeps it for restore, in place of any before it
	check(ctx context.Context, file string) (*SidecarStorageRestoreExport, error)
	// restores the export that was checked last. Both erase code
	restore(ctx context.Context, code *sidecar.RecoveryCode) error
	goOn(ctx context.Context, code *sidecar.RecoveryCode) error
	// lets go of the checked export and its files, and stops a restore that reads them
	close()
	// a SidecarStorageRestoreError* value
	errorId(err error) string
}

type sidecarStorageRestoreViewState struct {
	read     sidecarRead
	reading  sidecarStorageRestoreReading
	export   *SidecarStorageRestoreExport
	actId    string
	errorId  string
	errorAct string
}

type SidecarStorageRestoreViewController struct {
	*sidecarView[sidecarStorageRestoreViewState]
	source sidecarStorageRestoreSource
	told   sidecarViewFold

	// the goroutine's own
	readings sidecarViewAsks
	checks   sidecarViewAsks
	acts     sidecarViewSends
}

func newSidecarStorageRestoreViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarStorageRestoreSource,
	settings *sidecarViewSettings,
) *SidecarStorageRestoreViewController {
	self := &SidecarStorageRestoreViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarStorageRestoreViewState{}, sidecarViewHooks[sidecarStorageRestoreViewState]{
		member: member,
		left: func(state *sidecarStorageRestoreViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
		stop:  self.stop,
	})
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarStorageRestoreViewController) AddListener(listener SidecarStorageRestoreViewListener) Sub {
	return self.listen(listener.StorageRestoreViewChanged)
}

func (self *SidecarStorageRestoreViewController) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go self.source.follow(ctx, func() {
		self.told.do(self.do, func() { self.ask(false) })
	})
	self.ask(false)
}

// The picked files go with the page, and a restore that still reads them stops: the
// same export picked again goes on with it.
func (self *SidecarStorageRestoreViewController) stop() {
	self.source.close()
	self.change(func(state *sidecarStorageRestoreViewState) {
		state.export = nil
		if state.actId == SidecarStorageRestoreActCheck {
			state.actId = SidecarStorageRestoreActNone
		}
	})
}

// Reads where the restore stands again: the person's Retry.
func (self *SidecarStorageRestoreViewController) Refresh() {
	self.do(func() { self.ask(true) })
}

func (self *SidecarStorageRestoreViewController) ask(asked bool) {
	self.change(func(state *sidecarStorageRestoreViewState) { state.read.begin(asked) })
	sidecarViewAsk(self.sidecarView, &self.readings, self.source.reading, func(reading *sidecarStorageRestoreReading, err error) {
		self.change(func(state *sidecarStorageRestoreViewState) {
			if err != nil {
				state.read.fail(err, time.Time{})
				return
			}
			sidecarReadAnswered(state, sidecarStorageRestoreReadOf, time.Now(), func() bool {
				state.reading = *reading
				return false
			})
		})
	})
}

func sidecarStorageRestoreReadOf(state *sidecarStorageRestoreViewState) *sidecarRead {
	return &state.read
}

// Checks the export in the files the person picked, by the name the page's Worker gave
// them, and shows what it says of itself. Another check replaces it. Nothing is
// written.
func (self *SidecarStorageRestoreViewController) Check(file string) {
	self.do(func() {
		state := self.current()
		if !state.reading.takesExport() || state.actId != "" && state.actId != SidecarStorageRestoreActCheck {
			return
		}
		self.begin(SidecarStorageRestoreActCheck)
		self.change(func(state *sidecarStorageRestoreViewState) { state.export = nil })
		sidecarViewAsk(self.sidecarView, &self.checks, func(ctx context.Context) (*SidecarStorageRestoreExport, error) {
			return self.source.check(ctx, file)
		}, func(export *SidecarStorageRestoreExport, err error) {
			self.change(func(state *sidecarStorageRestoreViewState) { state.export = export })
			self.end(SidecarStorageRestoreActCheck, err)
		})
	})
}

// Restores the export that is shown, with the person's 12 words. The page asks for it
// only once the person said that no other device is left. False at once where words
// is no recovery code, and nothing begins. Whether they are the export's own words is
// known only later, and the snapshot says it.
func (self *SidecarStorageRestoreViewController) Restore(words string) bool {
	return self.act(SidecarStorageRestoreActRestore, words, self.source.restore, func(state sidecarStorageRestoreViewState) bool {
		return state.reading.takesExport() && state.export != nil
	})
}

// Goes on with a restore by the 12 words, entered again: files what a stop left
// unfiled, or, once this device is let in, opens the restored storage and ends every
// other device's access. False as Restore's.
func (self *SidecarStorageRestoreViewController) GoOn(words string) bool {
	return self.act(SidecarStorageRestoreActGoOn, words, self.source.goOn, func(state sidecarStorageRestoreViewState) bool {
		switch state.reading.stateId {
		case SidecarStorageRestoreUnfiled, SidecarStorageRestoreLapsed, SidecarStorageRestoreAdmitted:
			return true
		}
		return false
	})
}

// Begins act where may allows it, with nothing else going on, and answers whether
// words is a recovery code.
func (self *SidecarStorageRestoreViewController) act(
	actId string,
	words string,
	act func(ctx context.Context, code *sidecar.RecoveryCode) error,
	may func(state sidecarStorageRestoreViewState) bool,
) bool {
	code, err := sidecar.ParseRecoveryCode(words)
	if err != nil {
		return false
	}
	self.do(func() {
		if state := self.current(); state.actId != "" || !may(*state) {
			code.Erase()
			return
		}
		self.begin(actId)
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
			return true, act(ctx, code)
		}, func(done bool, err error) {
			self.end(actId, err)
			if !self.stopped {
				self.ask(false)
			}
		})
	})
	return true
}

func (self *SidecarStorageRestoreViewController) begin(actId string) {
	self.change(func(state *sidecarStorageRestoreViewState) {
		state.actId = actId
		state.errorId, state.errorAct = SidecarStorageRestoreErrorNone, SidecarStorageRestoreActNone
	})
}

func (self *SidecarStorageRestoreViewController) end(actId string, err error) {
	self.change(func(state *sidecarStorageRestoreViewState) {
		if state.actId == actId {
			state.actId = SidecarStorageRestoreActNone
		}
		if err != nil {
			state.errorId, state.errorAct = self.source.errorId(err), actId
		}
	})
}

// The page as it is now.
func (self *SidecarStorageRestoreViewController) GetSnapshot() *SidecarStorageRestoreSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot since version, which is whole: it has no list that grows.
func (self *SidecarStorageRestoreViewController) GetSnapshotSince(version int64) *SidecarStorageRestoreSnapshot {
	state, nowVersion, _ := self.since(version)
	return &SidecarStorageRestoreSnapshot{
		Version:        nowVersion,
		Read:           state.read.snapshot(),
		StateId:        state.reading.stateId,
		Export:         state.export,
		AdmitsAtMillis: sidecarStorageRestoreMillis(state.reading.admitsAt),
		LapsesAtMillis: sidecarStorageRestoreMillis(state.reading.lapsesAt),
		ActId:          state.actId,
		ErrorId:        state.errorId,
		ErrorActId:     state.errorAct,
	}
}

func sidecarStorageRestoreMillis(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.UnixMilli()
}
