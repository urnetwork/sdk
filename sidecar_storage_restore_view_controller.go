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
// The words come as one text of Restore and GoOn: in ur.io from the field that its key
// origin draws, and never from the page. A code is made of them at once, and they are
// kept nowhere. Which word was wrong is never said.
//
// A restore belongs to the core and not to the page (sidecar's
// storage_recover_alone_run.go). In an app it goes on when the page closes, and a page
// that opens again shows how far it is. One that was cut goes on with the same export,
// or is given up, which removes what it wrote and nothing else.

import (
	"context"
	"errors"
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
	// the store wasn't open in the days the request stood: the words ask again, and the wait starts over
	SidecarStorageRestoreLapsed = "lapsed"
	// restored, and this device waits to be let in: AdmitsAtMillis
	SidecarStorageRestoreWaiting = "waiting"
	// this device is let in, and the words open what was restored
	SidecarStorageRestoreAdmitted = "admitted"
	// every other device is removed, and the export held an open request to let one in with the 12 words. They no longer
	// help: a new recovery code, made as on its own page (SidecarApprovals.CreateRecoveryCode), closes it and ends the
	// restore
	SidecarStorageRestoreNewCode = "new_code"
)

// What is being done (SidecarStorageRestoreSnapshot.ActId).
const (
	SidecarStorageRestoreActNone    = ""
	SidecarStorageRestoreActCheck   = "check"
	SidecarStorageRestoreActRestore = "restore"
	SidecarStorageRestoreActGoOn    = "go_on"
	SidecarStorageRestoreActGiveUp  = "give_up"
)

// Why the last act did nothing (SidecarStorageRestoreSnapshot.ErrorId): the core's own ids (sidecar's
// StorageRestoreAloneReasonOf).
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
	// the store of the export was held by an enclave, which may open it again
	SidecarStorageRestoreErrorIndexer = "indexer"
	// another device has the storage online, with all that came after the export: that one lets this one in, or the person
	// removes it at ur.io first
	SidecarStorageRestoreErrorElsewhere = "elsewhere"
	// nothing was removed, since our servers haven't said that the export's devices are signed out: again, or the person
	// removes them at ur.io first
	SidecarStorageRestoreErrorSignedIn = "signed_in"
	// another device than the export says has the storage at URnetwork's servers. OtherHolder asks about it, and
	// once the person said that they still have it: storage_other_holder_kept
	SidecarStorageRestoreErrorOtherHolder = "other_holder"
	// this device is in the export already
	SidecarStorageRestoreErrorKnown = "known"
	// the store holds something, or another tab or program has it open
	SidecarStorageRestoreErrorInUse = "in_use"
	// a restore of another export, or by other words, stopped here: that one goes on, or is given up
	SidecarStorageRestoreErrorOtherExport = "other_export"
	// no export of this network, or a damaged one
	SidecarStorageRestoreErrorFiles = "files"
	// the system doesn't let the folder be read, or not in the way a restore needs
	SidecarStorageRestoreErrorFolder = "folder"
	// the disk has no room for it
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
	// when it was made. The page says both before the person confirms: "This export was made on 3 May 2026. Everything
	// newer will be gone. What was erased since then comes back."
	TimeMillis int64                            `json:"time_millis"`
	Devices    *SidecarStorageRestoreDeviceList `json:"devices"`
	// a SidecarSignOutHint* value: ends where one of them is a person's own, whose app is signed out of URnetwork as it
	// loses its access. Under Devices then: "Their apps are also signed out of URnetwork. VPN and providing stop on them
	// until you sign in there again." (storage_restore_none_left_signs_out)
	SignOutHintId string `json:"sign_out_hint_id"`
	// how many members its network had. Above 1 it is not restored this way
	MemberCount int64 `json:"member_count"`
	HasCode     bool  `json:"has_code"`
	// how much it holds, what the restore still writes, and what the disk has free, -1 where nobody knows. Without room
	// it isn't restored
	ByteCount     int64 `json:"byte_count"`
	NeedByteCount int64 `json:"need_byte_count"`
	FreeByteCount int64 `json:"free_byte_count"`
	HasRoom       bool  `json:"has_room"`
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
	// draw "Restore from an export" on the first set-up page
	Offered bool `json:"offered"`
	// a restore has begun and isn't over, so this page stands in place of the set-up and of every other page of the
	// sidecar. The app host says it too: SidecarWaitingRestore
	Begun bool `json:"begun"`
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
	// open after a GoOn that URnetwork's servers refused, nil for none (sidecar_storage_other_holder.go)
	OtherHolder *SidecarStorageOtherHolder `json:"other_holder"`
	// how far the check or the restore is, a total of 0 for not known yet, and whether Cancel ends it
	DoneByteCount  int64 `json:"done_byte_count"`
	TotalByteCount int64 `json:"total_byte_count"`
	CanCancel      bool  `json:"can_cancel"`
	// a restore that stopped: when the export was made that goes on with it, 0 for not known, what lies here of it, and
	// whether GiveUp removes that. The page asks once more, with the size
	StoppedExportMillis int64 `json:"stopped_export_millis"`
	StoppedByteCount    int64 `json:"stopped_byte_count"`
	CanGiveUp           bool  `json:"can_give_up"`
	// the picked folder is still read: the app keeps its access to it. False too before the page's first answer, when a
	// restore from before it may run
	HoldsFolder bool `json:"holds_folder"`
}

// Where a restore stands, as this device's store and the core's run say.
type sidecarStorageRestoreReading struct {
	stateId  string
	admitsAt time.Time
	lapsesAt time.Time
	// with SidecarStorageRestoreStopped
	stoppedExportAt  time.Time
	stoppedByteCount int64
	// what runs, for this page or a page before it, and what it found
	actId          string
	doneByteCount  int64
	totalByteCount int64
	export         *SidecarStorageRestoreExport
	// why the last act that ran did nothing
	err      error
	errActId string
}

// Whether a restore has begun here and isn't over.
func (self *sidecarStorageRestoreReading) begun() bool {
	switch self.stateId {
	case SidecarStorageRestoreStopped, SidecarStorageRestoreUnfiled, SidecarStorageRestoreLapsed, SidecarStorageRestoreWaiting,
		SidecarStorageRestoreAdmitted, SidecarStorageRestoreNewCode:
		return true
	}
	return self.actId == SidecarStorageRestoreActRestore
}

// How long to wait for the next look at a restore that waits for its days, false where nothing changes by itself. The dates
// pass without a word from the core, and a timer counts no time that the device slept, so the looks are never far apart.
func (self *sidecarStorageRestoreReading) nextLook(now time.Time) (time.Duration, bool) {
	switch {
	case self.stateId != SidecarStorageRestoreWaiting:
		return 0, false
	case now.Before(self.admitsAt):
		return min(self.admitsAt.Sub(now)+time.Second, 10*time.Minute), true
	}
	return time.Minute, true
}

// Whether an export may be picked now.
func (self *sidecarStorageRestoreReading) takesExport() bool {
	return self.stateId == SidecarStorageRestoreReady || self.stateId == SidecarStorageRestoreStopped
}

// Where the controller reads and acts. Safe for concurrent use.
type sidecarStorageRestoreSource interface {
	sidecarStorageOtherHolderSource
	// calls changed when the store may have changed, until ctx ends
	follow(ctx context.Context, changed func())
	reading(ctx context.Context) (*sidecarStorageRestoreReading, error)
	// checks the export in the files the person picked, whole, and writes nothing. The
	// source keeps it for restore, in place of any before it
	check(ctx context.Context, file string) (*SidecarStorageRestoreExport, error)
	// restores the export that was checked last. Both erase code
	restore(ctx context.Context, code *sidecar.RecoveryCode) error
	goOn(ctx context.Context, code *sidecar.RecoveryCode) error
	// waits for the end of what runs already, and answers as it does
	await(ctx context.Context) error
	// ends what runs
	cancel()
	// removes what a stopped restore wrote
	giveUp(ctx context.Context) error
	// the page is hidden, or closed. An app's checked export stays while its page is hidden, and that is what kept says: a
	// person looks up their words in another app. It goes with the page that holds it, and in ur.io, where the files go
	// too, a restore that reads them stops. Without holds the export is another page's
	leave(closed bool, holds bool) (kept bool)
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
	// what the end was refused by, the zero value for none
	otherHolder SidecarStorageOtherHolder
}

type SidecarStorageRestoreViewController struct {
	*sidecarView[sidecarStorageRestoreViewState]
	source sidecarStorageRestoreSource
	told   sidecarViewFold

	// the goroutine's own
	// a reading was answered since the page opened
	hasRead bool
	// the core's export is this page's, which checked it or found it as it opened. The first set-up page opens this
	// controller too, to offer the way in, and holds none
	holds bool
	// the check that the page began goes on in the core while the page is hidden, and the first reading after says how it is
	checkGoesOn bool
	// what was picked while the page was hidden, as by a phone's picker over it, or had read nothing yet, "" for none:
	// checked after the next reading
	picked   string
	readings sidecarViewAsks
	// asked again quietly while a reading was out
	askNext bool
	looks   sidecarViewAsks
	checks  sidecarViewAsks
	acts    sidecarViewSends
	others  sidecarViewAsks
	// the words of the last GoOn, kept only until OtherHolder is answered, nil for none
	goOnCode *sidecar.RecoveryCode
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
	self.hasRead = false
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go self.source.follow(ctx, func() {
		self.told.do(self.do, func() { self.ask(false) })
	})
	self.ask(false)
}

// Hidden, or closed. In ur.io the picked files go with either, and the same export picked again goes on. In an app a check
// reads on, so the page holds its folder until that ended.
func (self *SidecarStorageRestoreViewController) stop() {
	isKept := self.source.leave(self.ctx.Err() != nil, self.holds)
	self.holds = self.holds && isKept
	self.checkGoesOn = isKept && self.current().actId == SidecarStorageRestoreActCheck
	self.forgetCode()
	self.change(func(state *sidecarStorageRestoreViewState) {
		state.otherHolder = SidecarStorageOtherHolder{}
		if !isKept {
			state.export = nil
		}
		if state.actId == SidecarStorageRestoreActCheck && !isKept {
			state.actId = SidecarStorageRestoreActNone
		}
	})
}

// Reads where the restore stands again: the person's Retry.
func (self *SidecarStorageRestoreViewController) Refresh() {
	self.do(func() { self.ask(true) })
}

// Reads again. A change that the core told of is read once the reading that is out answered: it tells how far it is more
// often than a slow device answers, which would show nothing till the end.
func (self *SidecarStorageRestoreViewController) ask(asked bool) {
	if !asked && self.readings.asking() {
		self.askNext = true
		return
	}
	self.askNext = false
	self.change(func(state *sidecarStorageRestoreViewState) { state.read.begin(asked) })
	sidecarViewAsk(self.sidecarView, &self.readings, self.source.reading, func(reading *sidecarStorageRestoreReading, err error) {
		self.change(func(state *sidecarStorageRestoreViewState) {
			if err != nil {
				state.read.fail(err, time.Time{})
				return
			}
			sidecarReadAnswered(state, sidecarStorageRestoreReadOf, time.Now(), func() bool {
				state.reading = *reading
				if self.holds && state.actId == "" && reading.actId == "" {
					// what the core has: after a check that went on while the page was hidden, with its room anew after a
					// give-up, and none once it is restored or its files went
					state.export = reading.export
				}
				return false
			})
		})
		if err == nil {
			self.pickUp(reading)
			self.lookLater(reading)
			if self.picked != "" {
				self.check(self.picked)
			}
		}
		if self.askNext {
			self.ask(false)
		}
	})
}

func (self *SidecarStorageRestoreViewController) lookLater(reading *sidecarStorageRestoreReading) {
	wait, isSet := reading.nextLook(time.Now())
	if !isSet {
		self.looks.drop()
		return
	}
	sidecarViewAsk(self.sidecarView, &self.looks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, wait)
	}, func(_ bool, err error) {
		if err == nil {
			self.ask(false)
		}
	})
}

// Goes on with what runs already as the page opens, and says why the last act without a page did nothing.
func (self *SidecarStorageRestoreViewController) pickUp(reading *sidecarStorageRestoreReading) {
	isFirst, checkGoesOn := !self.hasRead, self.checkGoesOn
	self.hasRead, self.checkGoesOn = true, false
	if !isFirst || self.current().actId != "" && !checkGoesOn {
		return
	}
	if reading.actId == "" {
		if reading.export != nil {
			// a page before this one is hidden, or was closed as it was checked
			self.holds = true
			self.change(func(state *sidecarStorageRestoreViewState) { state.export = reading.export })
		}
		if checkGoesOn {
			// it ended meanwhile
			self.end(SidecarStorageRestoreActCheck, nil)
		}
		if reading.err != nil {
			self.end(reading.errActId, reading.err)
		}
		return
	}
	self.holds = true
	self.begin(reading.actId)
	self.change(func(state *sidecarStorageRestoreViewState) { state.export = reading.export })
	self.send(reading.actId, self.source.await)
}

func sidecarStorageRestoreReadOf(state *sidecarStorageRestoreViewState) *sidecarRead {
	return &state.read
}

// Checks the export in the files the person picked, by the name the page's Worker gave
// them, and shows what it says of itself. Another check replaces it. Nothing is
// written.
func (self *SidecarStorageRestoreViewController) Check(file string) {
	self.do(func() {
		if self.stopped || !self.hasRead {
			self.picked = file
			return
		}
		self.check(file)
	})
}

func (self *SidecarStorageRestoreViewController) check(file string) {
	self.picked = ""
	state := self.current()
	if !state.reading.takesExport() || state.actId != "" && state.actId != SidecarStorageRestoreActCheck {
		return
	}
	self.holds, self.checkGoesOn = true, false
	self.begin(SidecarStorageRestoreActCheck)
	self.change(func(state *sidecarStorageRestoreViewState) { state.export = nil })
	sidecarViewAsk(self.sidecarView, &self.checks, func(ctx context.Context) (*SidecarStorageRestoreExport, error) {
		return self.source.check(ctx, file)
	}, func(export *SidecarStorageRestoreExport, err error) {
		self.change(func(state *sidecarStorageRestoreViewState) { state.export = export })
		self.end(SidecarStorageRestoreActCheck, err)
	})
}

// Restores the export that is shown, with the person's 12 words. The page asks for it
// only once the person said that no other device is left. False at once where words
// is no recovery code, and nothing begins. Whether they are the export's own words is
// known only later, and the snapshot says it.
func (self *SidecarStorageRestoreViewController) Restore(words string) bool {
	return self.act(SidecarStorageRestoreActRestore, words, self.source.restore, func(state sidecarStorageRestoreViewState) bool {
		return state.reading.takesExport() && state.export != nil && state.export.HasRoom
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
		self.forgetCode()
		if actId == SidecarStorageRestoreActGoOn {
			self.goOnCode = code.Clone()
		}
		self.begin(actId)
		self.send(actId, func(ctx context.Context) error { return act(ctx, code) })
	})
	return true
}

// The person's word that OtherHolder's device is lost too: it is signed out for good, and the restore goes on with the words
// that were entered. Nothing happens where the page asks about another device by now.
func (self *SidecarStorageRestoreViewController) ConfirmHolderLost(key string) {
	self.do(func() {
		if state := self.current(); state.actId != "" || key == "" || state.otherHolder.Key != key || self.goOnCode == nil {
			return
		}
		code := self.goOnCode.Clone()
		self.begin(SidecarStorageRestoreActGoOn)
		self.send(SidecarStorageRestoreActGoOn, func(ctx context.Context) error {
			if err := self.source.holderLost(ctx, key); err != nil {
				code.Erase()
				return &sidecarStorageHolderStaysError{err: err}
			}
			return self.source.goOn(ctx, code)
		})
	})
}

// The person still has OtherHolder's device: nothing changes.
func (self *SidecarStorageRestoreViewController) CancelHolderLost() {
	self.do(func() {
		if self.current().actId != "" {
			return
		}
		self.forgetCode()
		self.change(func(state *sidecarStorageRestoreViewState) { state.otherHolder = SidecarStorageOtherHolder{} })
	})
}

// The device wasn't signed out, so its question stays open.
type sidecarStorageHolderStaysError struct {
	err error
}

func (self *sidecarStorageHolderStaysError) Error() string { return self.err.Error() }

func (self *sidecarStorageHolderStaysError) Unwrap() error { return self.err }

func (self *SidecarStorageRestoreViewController) forgetCode() {
	if self.goOnCode != nil {
		self.goOnCode.Erase()
		self.goOnCode = nil
	}
}

// After an act that ended with err: asks about the device that our servers refused by, or lets the question and the words go. A
// yes that got no answer leaves the question open. One that our servers refused closes it, so that the page's line is seen, which
// sends the person to ur.io.
func (self *SidecarStorageRestoreViewController) askOtherHolder(actId string, err error) {
	if actId != SidecarStorageRestoreActGoOn {
		return
	}
	if stays := (*sidecarStorageHolderStaysError)(nil); errors.As(err, &stays) && self.goOnCode != nil && self.source.errorId(err) != SidecarStorageRestoreErrorSignedIn {
		return
	}
	self.change(func(state *sidecarStorageRestoreViewState) { state.otherHolder = SidecarStorageOtherHolder{} })
	if self.stopped || self.source.errorId(err) != SidecarStorageRestoreErrorOtherHolder {
		self.forgetCode()
		return
	}
	sidecarViewAsk(self.sidecarView, &self.others, self.source.otherHolder, func(other SidecarStorageOtherHolder, err error) {
		if err == nil && self.goOnCode != nil && self.current().actId == "" {
			self.change(func(state *sidecarStorageRestoreViewState) { state.otherHolder = other })
		}
	})
}

// Runs act, which has begun as actId, past the page's end, and reads again after it.
func (self *SidecarStorageRestoreViewController) send(actId string, act func(ctx context.Context) error) {
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
		return true, act(ctx)
	}, func(done bool, err error) {
		self.end(actId, err)
		self.askOtherHolder(actId, err)
		if !self.stopped {
			self.ask(false)
		}
	})
}

// Ends the check or the restore that runs. A restore stops, and the same export goes on with it.
func (self *SidecarStorageRestoreViewController) Cancel() {
	self.do(func() {
		if state := self.current(); state.canCancel() {
			self.source.cancel()
		}
	})
}

// Gives up a restore that stopped: what it wrote is removed from this device, and nothing else. An export that is shown stays
// and can be restored then, or another is picked, or the device is set up anew. The page asks for it only once the person said
// yes to the size.
func (self *SidecarStorageRestoreViewController) GiveUp() {
	self.do(func() {
		if state := self.current(); !state.canGiveUp() {
			return
		}
		self.begin(SidecarStorageRestoreActGiveUp)
		self.send(SidecarStorageRestoreActGiveUp, self.source.giveUp)
	})
}

func (self *sidecarStorageRestoreViewState) canCancel() bool {
	return self.actId == SidecarStorageRestoreActCheck || self.actId == SidecarStorageRestoreActRestore
}

func (self *sidecarStorageRestoreViewState) canGiveUp() bool {
	return self.actId == "" && self.reading.stateId == SidecarStorageRestoreStopped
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
		if errorId := self.source.errorId(err); errorId != SidecarStorageRestoreErrorNone {
			state.errorId, state.errorAct = errorId, actId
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
	snapshot := &SidecarStorageRestoreSnapshot{
		Version:        nowVersion,
		Read:           state.read.snapshot(),
		StateId:        state.reading.stateId,
		Export:         state.export,
		AdmitsAtMillis: sidecarStorageRestoreMillis(state.reading.admitsAt),
		LapsesAtMillis: sidecarStorageRestoreMillis(state.reading.lapsesAt),
		ActId:          state.actId,
		ErrorId:        state.errorId,
		ErrorActId:     state.errorAct,
		OtherHolder:    state.otherHolder.shown(""),

		Offered:   state.reading.stateId == SidecarStorageRestoreReady,
		Begun:     state.reading.begun() || state.actId == SidecarStorageRestoreActRestore,
		CanCancel: state.canCancel(),
		CanGiveUp: state.canGiveUp(),
		// a restore reads on without the page's own export, and nothing reads it once it is restored
		HoldsFolder: state.export != nil && state.reading.takesExport() || state.canCancel(),
	}
	if state.canCancel() && state.reading.actId == state.actId {
		snapshot.DoneByteCount, snapshot.TotalByteCount = state.reading.doneByteCount, state.reading.totalByteCount
	}
	if state.reading.stateId == SidecarStorageRestoreStopped {
		snapshot.StoppedExportMillis = sidecarStorageRestoreMillis(state.reading.stoppedExportAt)
		snapshot.StoppedByteCount = state.reading.stoppedByteCount
	}
	return snapshot
}

func sidecarStorageRestoreMillis(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.UnixMilli()
}
