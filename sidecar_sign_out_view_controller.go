//go:build !ios_extension && !js

package sdk

// sidecar_sign_out_view_controller.go -- Sign out, on a device that is in its
// network (owner decisions 1177 and 1187, D-UI-142 and D-UI-151). The core's
// sign-out removes the device from the network and deletes the network's keys here,
// so the page first says what else goes with it: sessions whose work is saved
// nowhere else, shared inboxes that nobody else has the keys of, and the network's
// storage where this device holds it. That storage has a question of its own, and where
// others use it this device stays in its network.
//
// A device that was removed from its network may still have the storage it kept, which
// nobody else can use any more. The question about that says so, whose word the removal
// is, and who else the storage's log names, whose files go too if they are only here, with
// Export beside it. A page that has those sentences calls SetShowsRemoved(true) before Ask.
// Without it a storage with others is SidecarSignOutStepShared.
//
// Nobody is held in the app, though: where the device can't leave its network now, as
// offline, with its keys gone or while others use its storage, SignOutAndLeave signs
// the person out of the app alone. The device stays one of theirs, and everything here
// stays with it until they sign in again.
//
// Ask begins it, for a person who chose Sign out. AskIfAnythingIsLost begins it for one
// who chose something that signs this device out, as switching networks (owner decision
// 1250): where nothing would be deleted or left here it asks nothing. A device that is in
// no network has nothing to ask, and the answer is SidecarSignOutStepDone at once. At Done the app signs the person out of itself,
// once; until then nothing of the app's own sign-in changes. Each yes names the
// snapshot it was given to, and has a call of its own, so that a second tap on Sign
// out can never delete a storage.

import (
	"context"
	"errors"
	"sync"
	"time"
)

// What the page shows (SidecarSignOutSnapshot.StepId).
const (
	// Keep these untyped so gomobile exports them on every app platform.

	// nothing asked: the page doesn't show
	SidecarSignOutStepNone = ""
	// it finds out what a sign-out would take
	SidecarSignOutStepReading = "reading"
	// "Sign out?", with what goes and where the network's storage is: SignOut
	SidecarSignOutStepAsk = "ask"
	// "Delete this network's storage?", after it: DeleteStorageAndSignOut. Where Removed,
	// sign_out_storage_removed or sign_out_storage_removed_servers in place of
	// sign_out_storage_own
	SidecarSignOutStepStorage = "storage"
	// others use the storage on this device, so it stays in the network: SignOutAndLeave
	SidecarSignOutStepShared = "shared"
	// the storage is being moved, and the same until that is finished
	SidecarSignOutStepMoving = "moving"
	// the storage can't be read, so nobody can tell who uses it: TryAgain, or
	// LeaveStorageAndSignOut
	SidecarSignOutStepUnreadable = "unreadable"
	SidecarSignOutStepSigningOut = "signing_out"
	// it didn't go through, by ErrorId, and nothing changed here: TryAgain, or
	// SignOutAndLeave
	SidecarSignOutStepFailed = "failed"
	// this device is out of its network, or stays in it with everything here. The app
	// signs the person out now, and asks for no second sign-out where something waits for
	// the next start
	SidecarSignOutStepDone = "done"
)

// What is known of the sessions with unsaved work (SidecarSignOutSnapshot.UnsavedId).
const (
	SidecarSignOutUnsavedNone  = ""
	SidecarSignOutUnsavedKnown = "known"
	// the sessions here couldn't be checked: the page says so, never that nothing is
	// unsaved
	SidecarSignOutUnsavedUnknown = "unknown"
)

const (
	// How long the question about the storage takes no yes after it came up. Its
	// button lies where Sign out was.
	sidecarSignOutStorageGuard = time.Second
	// How long AskIfAnythingIsLost works without a word: mostly nothing is lost, and a
	// question that shows and goes again would only startle.
	sidecarSignOutQuiet = time.Second
	// How many of those who use the storage are named. The others are counted.
	sidecarSignOutNameCount = 3
)

// What a sign-out would take.
type sidecarSignOutRead struct {
	// nil where it couldn't be told
	unsaved *sidecarUnsavedSessions
	storage *SidecarSignOutStorage
	// where the network's storage is, nil where this isn't known
	where *SidecarStorageWhere
	// no other device of the person could open a hosted storage afterwards, and no
	// recovery code could
	lastDevice bool
	// what goes along beside the storage
	losses *sidecarSignOutLosses
}

// The device that is to be signed out. Safe for concurrent use.
type sidecarSignOutSource interface {
	// whether it is in a network, or keeps what the person stored in one
	enrolled() bool
	// reads what a sign-out would take. An error is one of the storage or the losses:
	// without their answer nobody signs out
	read(ctx context.Context) (*sidecarSignOutRead, error)
	// signs out where it takes along no more than shown, nil where nothing was read;
	// SidecarSignOutChanged where it would
	signOut(ctx context.Context, shown *sidecarSignOutLosses, deleteStorage bool, keepUnreadableStorage bool) (*SidecarResult, error)
	// the question is answered: the app may sign the person out of itself from now on
	answered()
}

type SidecarSignOutListener interface {
	SignOutChanged()
}

// What the page draws. Immutable.
type SidecarSignOutSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarSignOutStep* value
	StepId string `json:"step_id"`
	// a SidecarSignOutUnsaved* value. Where it is known: the sessions with work that
	// is saved nowhere else, and those whose folder couldn't be read to its end
	UnsavedId           string `json:"unsaved_id"`
	UnsavedSessionCount int    `json:"unsaved_session_count"`
	UnreadSessionCount  int    `json:"unread_session_count"`
	// the changes made on this device that the storage doesn't have: those that still
	// wait for it and those it didn't take. They go with the sign-out. ChangesUnread:
	// there may be more, since they couldn't be read, or not all, so the page never
	// says that there are none
	UnsavedChangeCount int  `json:"unsaved_change_count"`
	ChangesUnread      bool `json:"changes_unread"`
	// where the network's storage is and stays, nil where this device holds it or
	// it isn't known
	Where *SidecarStorageWhere `json:"where"`
	// signing out leaves nobody who could open the hosted storage again. The page
	// says so and offers a recovery code first
	LastDevice bool `json:"last_device"`
	// the shared inboxes, the Team's record and the projects that may be lost with this
	// device for everyone, none in most sign-outs. The page names each one before the
	// yes, which stands for them all
	LostInboxes *SidecarInboxKeysLossList `json:"lost_inboxes"`
	// this device can't tell what it takes along, as before it has been online: the page
	// says so, never that nothing is lost
	LossesUnread bool `json:"losses_unread"`
	// what the storage's deletion takes, for SidecarSignOutStepStorage
	FolderCount  int   `json:"folder_count"`
	MailboxCount int   `json:"mailbox_count"`
	VaultCount   int   `json:"vault_count"`
	ByteCount    int64 `json:"byte_count"`
	// this device was removed from its network and still has the storage it kept, and
	// RemovedByServers where only URnetwork's servers say so and its own records don't
	Removed          bool `json:"removed"`
	RemovedByServers bool `json:"removed_by_servers"`
	// who uses it, for SidecarSignOutStepShared, and who else its log names, for
	// SidecarSignOutStepStorage where Removed (sign_out_storage_removed_others): up to
	// three names, and how many devices and people there are beside them
	OtherNames      *StringList `json:"other_names"`
	MoreDeviceCount int         `json:"more_device_count"`
	MorePersonCount int         `json:"more_person_count"`
	// a SidecarSignOut* refusal code, for SidecarSignOutStepFailed
	ErrorId string `json:"error_id"`
}

// The snapshot's state. Immutable.
type sidecarSignOutState struct {
	stepId string
	// the step isn't shown yet: nobody was asked anything
	quiet   bool
	read    sidecarSignOutRead
	errorId string
}

type SidecarSignOutViewController struct {
	*sidecarView[sidecarSignOutState]
	source sidecarSignOutSource
	reads  sidecarViewAsks
	waits  sidecarViewAsks
	sends  sidecarViewSends
	// when the question about the storage came up
	storageAskedAt time.Time
	// it signs out unasked where that loses nothing, until a question came up
	onlyIfLost bool
	// the page has the sentences for a device that was removed
	showsRemoved bool
}

func newSidecarSignOutViewController(ownerCtx context.Context, source sidecarSignOutSource) *SidecarSignOutViewController {
	self := &SidecarSignOutViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, defaultSidecarViewSettings(), sidecarSignOutState{}, sidecarViewHooks[sidecarSignOutState]{
		start: func() {
			// what was read before the page went away may have changed, and a yes counts for what the person sees
			switch self.current().stepId {
			case SidecarSignOutStepReading, SidecarSignOutStepAsk, SidecarSignOutStepStorage, SidecarSignOutStepShared,
				SidecarSignOutStepMoving, SidecarSignOutStepUnreadable:
				self.read()
			}
		},
	})
	return self
}

func (self *SidecarSignOutViewController) AddListener(listener SidecarSignOutListener) Sub {
	return self.listen(listener.SignOutChanged)
}

// Says whether the page has the sentences for a removed device, with the export beside
// them. It counts from the next Ask or TryAgain.
func (self *SidecarSignOutViewController) SetShowsRemoved(showsRemoved bool) {
	self.do(func() { self.showsRemoved = showsRemoved })
}

// Begins a sign-out. Nothing changes before the person's yes, but for a device that
// is in no network, whose app signs out at once.
func (self *SidecarSignOutViewController) Ask() {
	self.do(func() {
		switch self.current().stepId {
		case SidecarSignOutStepNone, SidecarSignOutStepFailed:
			self.onlyIfLost = false
			self.read()
		case SidecarSignOutStepReading:
			// the person wants to be asked after all
			self.onlyIfLost = false
			self.speakUp()
		}
	})
}

// Begins the sign-out that something else takes, as switching networks or ending this
// device's session. The person is asked as by Ask where a storage or unsaved work here
// would be deleted or left, or can't be read, and where nothing could let them in again.
// Otherwise it signs out without a question, and shows a step only if that takes long. What can't be found out, as offline, is
// SidecarSignOutStepFailed: nobody says that nothing would be lost.
func (self *SidecarSignOutViewController) AskIfAnythingIsLost() {
	self.do(func() {
		switch self.current().stepId {
		case SidecarSignOutStepNone, SidecarSignOutStepFailed:
			self.onlyIfLost = true
			self.read()
		}
	})
}

// Finds out again what a sign-out would take.
func (self *SidecarSignOutViewController) TryAgain() {
	self.do(func() {
		switch self.current().stepId {
		case SidecarSignOutStepShared, SidecarSignOutStepMoving, SidecarSignOutStepUnreadable, SidecarSignOutStepFailed:
			self.read()
		}
	})
}

// Leaves everything as it is. Nothing where the sign-out has begun already.
func (self *SidecarSignOutViewController) Cancel() {
	self.do(func() {
		switch self.current().stepId {
		case SidecarSignOutStepSigningOut, SidecarSignOutStepDone:
			return
		}
		self.reads.drop()
		self.waits.drop()
		self.change(func(state *sidecarSignOutState) { *state = sidecarSignOutState{} })
	})
}

func (self *SidecarSignOutViewController) read() {
	if !self.source.enrolled() {
		self.reads.drop()
		self.done()
		return
	}
	now := self.current()
	// what shows already doesn't go and come back
	quiet := self.onlyIfLost && (now.stepId == SidecarSignOutStepNone || now.quiet)
	self.show(sidecarSignOutState{stepId: SidecarSignOutStepReading, quiet: quiet})
	if quiet {
		sidecarViewAsk(self.sidecarView, &self.waits, func(ctx context.Context) (bool, error) {
			return true, sidecarViewWait(ctx, sidecarSignOutQuiet)
		}, func(waited bool, err error) { self.speakUp() })
	}
	sidecarViewAsk(self.sidecarView, &self.reads, self.source.read, func(read *sidecarSignOutRead, err error) {
		if err != nil || read == nil || read.storage == nil {
			errorId := newSidecarSignOutResult(sidecarSignOutError(err)).Code
			if errors.Is(err, errSidecarSignOutNotOpen) {
				errorId = SidecarSignOutNotOpen
			}
			if errorId == SidecarSignOutNotEnrolled {
				// nothing here can be lost, so nothing is asked. The device still hears of it: an enrollment under way ends
				self.signOut(&sidecarSignOutState{quiet: self.current().quiet}, false, false)
				return
			}
			self.show(sidecarSignOutState{stepId: SidecarSignOutStepFailed, errorId: errorId})
			return
		}
		if self.showsRemoved && read.storage.Removed {
			storage := *read.storage
			storage.StateId = SidecarSignOutStorageOwn
			read.storage = &storage
		}
		if self.onlyIfLost && read.losesNothing() {
			// by the review that said so: what is written since stops it
			self.signOut(&sidecarSignOutState{quiet: self.current().quiet, read: sidecarSignOutRead{losses: read.losses}}, false, false)
			return
		}
		self.onlyIfLost = false
		self.show(sidecarSignOutState{stepId: read.stepId(), read: *read})
	})
}

// Shows the step that was kept quiet.
func (self *SidecarSignOutViewController) speakUp() {
	if self.current().quiet {
		self.change(func(state *sidecarSignOutState) { state.quiet = false })
	}
}

// The one way to Done. The app hears it after its host does, or it would be sent back to the question.
func (self *SidecarSignOutViewController) done() {
	self.source.answered()
	self.show(sidecarSignOutState{stepId: SidecarSignOutStepDone})
}

func (self *SidecarSignOutViewController) show(state sidecarSignOutState) {
	self.change(func(now *sidecarSignOutState) { *now = state })
}

// Where the page stands once it knows what a sign-out would take.
func (self *sidecarSignOutRead) stepId() string {
	switch {
	case self.storage.Moving:
		return SidecarSignOutStepMoving
	case self.storage.StateId == SidecarSignOutStorageShared:
		return SidecarSignOutStepShared
	case self.storage.StateId == SidecarSignOutStorageNone, self.storage.StateId == SidecarSignOutStorageOwn:
		return SidecarSignOutStepAsk
	}
	return SidecarSignOutStepUnreadable
}

// Whether a sign-out deletes and leaves nothing of the person's here, and they can get in
// again. The storage of another device or of the servers isn't lost.
func (self *sidecarSignOutRead) losesNothing() bool {
	return self.stepId() == SidecarSignOutStepAsk && self.storage.StateId == SidecarSignOutStorageNone && !self.lastDevice && self.losses.none() &&
		self.unsaved != nil && self.unsaved.sessionCount <= 0 && self.unsaved.unreadCount <= 0 &&
		self.unsaved.changeCount <= 0 && !self.unsaved.changesUnread
}

// The person's yes to signing out, as version showed it. Where this device alone
// uses the storage it holds, the question about that comes next.
func (self *SidecarSignOutViewController) SignOut(version int64) {
	self.answer(version, SidecarSignOutStepAsk, func(state *sidecarSignOutState) {
		if state.read.storage.StateId == SidecarSignOutStorageOwn {
			self.storageAskedAt = time.Now()
			next := *state
			next.stepId = SidecarSignOutStepStorage
			self.show(next)
			return
		}
		self.signOut(state, false, false)
	})
}

// The person's yes to losing the network's storage with it, for good.
func (self *SidecarSignOutViewController) DeleteStorageAndSignOut(version int64) {
	self.answer(version, SidecarSignOutStepStorage, func(state *sidecarSignOutState) {
		if sidecarSignOutStorageGuard <= time.Since(self.storageAskedAt) {
			self.signOut(state, true, false)
		}
	})
}

// The person's yes to leaving a storage here that can't be read.
func (self *SidecarSignOutViewController) LeaveStorageAndSignOut(version int64) {
	self.answer(version, SidecarSignOutStepUnreadable, func(state *sidecarSignOutState) { self.signOut(state, false, true) })
}

// The person's yes to signing out of the app alone. The device stays in the network, and
// everything stays here.
func (self *SidecarSignOutViewController) SignOutAndLeave(version int64) {
	for _, stepId := range []string{SidecarSignOutStepShared, SidecarSignOutStepMoving, SidecarSignOutStepFailed} {
		self.answer(version, stepId, func(state *sidecarSignOutState) {
			self.done()
		})
	}
}

// Runs act for a yes that was given to what the page still shows.
func (self *SidecarSignOutViewController) answer(version int64, stepId string, act func(state *sidecarSignOutState)) {
	self.do(func() {
		now := func() int64 {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.version
		}()
		if state := self.current(); version == now && state.stepId == stepId && !self.stopped {
			act(state)
		}
	})
}

func (self *SidecarSignOutViewController) signOut(state *sidecarSignOutState, deleteStorage bool, keepUnreadableStorage bool) {
	next := *state
	next.stepId = SidecarSignOutStepSigningOut
	self.show(next)
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*SidecarResult, error) {
		return self.source.signOut(ctx, state.read.losses, deleteStorage, keepUnreadableStorage)
	}, func(result *SidecarResult, err error) {
		if result == nil {
			result = newSidecarSignOutResult(sidecarSignOutError(err))
		}
		switch {
		case result.Ok, result.Code == SidecarSignOutNotEnrolled:
			self.done()
		case result.Code == SidecarSignOutAsksOwn, result.Code == SidecarSignOutAsksShared, result.Code == SidecarSignOutAsksUnknown,
			result.Code == SidecarSignOutChanged:
			// what goes isn't what the person was asked about any more, or what let this go unasked
			self.onlyIfLost = false
			self.read()
		default:
			self.show(sidecarSignOutState{stepId: SidecarSignOutStepFailed, errorId: result.Code})
		}
	})
}

// GetSnapshot is what the page draws now.
func (self *SidecarSignOutViewController) GetSnapshot() *SidecarSignOutSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarSignOutSnapshot{Version: version, StepId: state.stepId, OtherNames: NewStringList(), LostInboxes: NewSidecarInboxKeysLossList(), ErrorId: state.errorId}
	if state.quiet {
		snapshot.StepId = SidecarSignOutStepNone
	}
	storage := state.read.storage
	if storage == nil {
		return snapshot
	}
	snapshot.UnsavedId, snapshot.ChangesUnread = SidecarSignOutUnsavedUnknown, true
	if unsaved := state.read.unsaved; unsaved != nil {
		snapshot.UnsavedId, snapshot.UnsavedSessionCount, snapshot.UnreadSessionCount = SidecarSignOutUnsavedKnown, unsaved.sessionCount, unsaved.unreadCount
		snapshot.UnsavedChangeCount, snapshot.ChangesUnread = unsaved.changeCount, unsaved.changesUnread
	}
	if where := state.read.where; where != nil && !where.HolderThis && storage.StateId == SidecarSignOutStorageNone {
		snapshot.Where = where
	}
	snapshot.LastDevice = state.read.lastDevice
	snapshot.LossesUnread = true
	if losses := state.read.losses; losses != nil {
		snapshot.LostInboxes, snapshot.LossesUnread = losses.inboxes.list(), losses.review == ""
	}
	snapshot.FolderCount, snapshot.MailboxCount, snapshot.VaultCount = storage.FolderCount, storage.MailboxCount, storage.VaultCount
	snapshot.ByteCount = storage.ByteCount
	snapshot.Removed, snapshot.RemovedByServers = storage.Removed, storage.RemovedByServers
	if storage.Others == nil {
		return snapshot
	}
	for _, other := range storage.Others.getAll() {
		name := sidecarShownName(other.Name)
		switch {
		case name != "" && snapshot.OtherNames.Len() < sidecarSignOutNameCount:
			snapshot.OtherNames.Add(name)
		case other.SidecarId != nil:
			snapshot.MoreDeviceCount += 1
		default:
			snapshot.MorePersonCount += 1
		}
	}
	return snapshot
}

// The error of a call that answered neither a result nor an error.
func sidecarSignOutError(err error) error {
	if err == nil {
		return errSidecarSignOutUnread
	}
	return err
}

// Reads the three parts of a sign-out at once: the sessions' folders can take their
// fifteen seconds, and handing an inbox's keys on its own.
func readSidecarSignOut(
	ctx context.Context,
	readUnsaved func(ctx context.Context) (*sidecarUnsavedSessions, error),
	readStorage func(ctx context.Context) (*SidecarSignOutStorage, error),
	readLosses func(ctx context.Context) (*sidecarSignOutLosses, error),
) (*sidecarSignOutRead, error) {
	read := &sidecarSignOutRead{}
	done := sync.WaitGroup{}
	done.Go(func() {
		if unsaved, err := traceWithReturnError(func() (*sidecarUnsavedSessions, error) { return readUnsaved(ctx) }); err == nil {
			read.unsaved = unsaved
		}
	})
	var lossesErr error
	done.Go(func() {
		read.losses, lossesErr = traceWithReturnError(func() (*sidecarSignOutLosses, error) { return readLosses(ctx) })
	})
	storage, err := traceWithReturnError(func() (*SidecarSignOutStorage, error) { return readStorage(ctx) })
	done.Wait()
	if err != nil {
		return nil, err
	}
	if lossesErr != nil {
		return nil, lossesErr
	}
	read.storage = storage
	return read, nil
}
