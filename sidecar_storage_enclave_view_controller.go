//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_enclave_view_controller.go -- the network's storage in an enclave in the person's own cloud (owner
// decision 1620), as one line with its button for the first page, the storage page and wherever else the storage is
// missed. The cloud restarts such a computer by itself, and after that its disk is locked until a device of the Owner's
// says that it may open. Nothing is shown while StateId is SidecarStorageEnclaveNone.
//
// Unlock is the one button, whatever is left to do: it starts the computer where that is needed, and asks for this
// computer's unlock or the person's key right before the storage opens. While it goes on this page reads by itself.

import (
	"context"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarStorageEnclaveViewListener interface {
	StorageEnclaveViewChanged()
}

// What to say (SidecarStorageEnclaveSnapshot.StateId), each with the words' key in localizations.
const (
	// nothing: no enclave holds the storage, or it serves as it should
	SidecarStorageEnclaveNone = ""
	// enclave_reopen_locked: it restarted and is locked. Unlock
	SidecarStorageEnclaveLocked = "locked"
	// enclave_reopen_locked_elsewhere: it restarted and is locked, and only a device of the network's Owner opens it
	SidecarStorageEnclaveLockedElsewhere = "locked_elsewhere"
	// enclave_reopen_opening: it starts and proves what runs on it, which takes some minutes. Nothing to press
	SidecarStorageEnclaveOpening = "opening"
	// enclave_reopen_ready: it has proved what runs on it. Unlock is the last step
	SidecarStorageEnclaveReady = "ready"
	// enclave_reopen_silent: its computer doesn't answer, and this device can't tell why
	SidecarStorageEnclaveSilent = "silent"
	// enclave_reopen_ending: what runs on it is no longer allowed after EndsAtMillis. Unlock, as enclave_reopen_update,
	// brings it to the newest
	SidecarStorageEnclaveEnding = "ending"
	// enclave_reopen_move_out: the same where nothing can renew it, so the storage has to move to another computer by then,
	// or it is lost for good. From 30 days ahead until it is out
	SidecarStorageEnclaveMoveOut = "move_out"
	// enclave_reopen_ended: that day is over, and nothing opens the storage any more. Nothing to press
	SidecarStorageEnclaveEnded = "ended"
)

// Why the storage stayed closed (SidecarStorageEnclaveSnapshot.ErrorId), beside the SidecarCloudError* ones, of which
// SidecarCloudErrorEvidence is enclave_reopen_error_evidence here.
const (
	// enclave_reopen_error_older: the disk holds an older state than the person's devices have seen. Nothing was opened
	SidecarStorageEnclaveErrorOlder = "enclave_store_older"
	// enclave_reopen_error_other: it isn't the computer or the disk that held the storage
	SidecarStorageEnclaveErrorOther = "enclave_store_other"
	// enclave_reopen_error_signer: only a device of the network's Owner opens it
	SidecarStorageEnclaveErrorSigner = "enclave_store_signer"
	// enclave_reopen_error_moved: the storage is on another computer now
	SidecarStorageEnclaveErrorMoved = "enclave_store_moved"
	// URnetwork's servers know another device as the one with the storage. OtherHolder asks about it, and once the person said
	// that they still have it: storage_other_holder_kept
	SidecarStorageEnclaveErrorOtherHolder = "CLOUD_OTHER_HOLDER"
	// enclave_reopen_error_again, both: Unlock once more
	SidecarStorageEnclaveErrorDone = "enclave_store_done"
	SidecarStorageEnclaveErrorLate = "enclave_store_late"
)

// How long this page waits before it reads again, while something goes on and while nothing does.
const (
	sidecarStorageEnclaveOpeningWait = 3 * time.Second
	sidecarStorageEnclaveRestWait    = time.Minute
)

// The line as it is now.
type SidecarStorageEnclaveSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarStorageEnclave* state
	StateId string `json:"state_id"`
	// the cloud it is in (SidecarCloud*), "" where this device doesn't know
	CloudId string `json:"cloud_id"`
	// opens it on the machines' page (SidecarCloudMachinesViewController.Open), "" where this device doesn't know it
	MachineKey string `json:"machine_key"`
	// offer Unlock (enclave_reopen_unlock)
	CanUnlock bool `json:"can_unlock"`
	// Unlock runs, or waits for the person at this computer
	IsUnlocking bool `json:"is_unlocking"`
	// this device has to sign in to the cloud first: offer SignIn in Unlock's place (enclave_reopen_sign_in)
	NeedsSignIn bool `json:"needs_sign_in"`
	// the sign-in's page is open, in the person's own browser (a SidecarSignInPage* id)
	SignInPageId string `json:"sign_in_page_id"`
	// when what runs on it is no longer allowed, in unix milliseconds, 0 where nothing says
	EndsAtMillis int64 `json:"ends_at_millis"`
	// enclave_reopen_move_out stands under the state's own line too, with its link: the storage is locked, and has to be
	// moved out by EndsAtMillis. False in SidecarStorageEnclaveMoveOut, whose line it is
	AlsoMoveOut bool `json:"also_move_out"`
	// why the last try didn't open it, "" for none: a SidecarStorageEnclaveError* or SidecarCloudError* value, and what
	// was said with it
	ErrorId   string `json:"error_id"`
	ErrorText string `json:"error_text"`
	// open after an Unlock that URnetwork's servers refused, nil for none (sidecar_storage_other_holder.go)
	OtherHolder *SidecarStorageOtherHolder `json:"other_holder"`
}

// What a backend says of it.
type sidecarStorageEnclaveReading struct {
	// with SidecarStorageEnclaveErrorOtherHolder, the zero value where it isn't known
	otherHolder SidecarStorageOtherHolder

	held, locked, silent, opens, running, renews, endsSoon, ended bool
	pending, cloudId, key, errorId, errorText                     string
	endsAtMillis                                                  int64
}

// Safe for concurrent use.
type sidecarStorageEnclaveViewSource interface {
	storageEnclave(ctx context.Context) (*sidecarStorageEnclaveReading, error)
	// the person's yes that opens it, from the press on: it answers once the steps go on by themselves
	unlockStorageEnclave(ctx context.Context, key string) error
	// signs the device of key out that our servers refused the yes by
	holderLost(ctx context.Context, key string) error
	// see sidecarCloudMachinesViewSource
	signInTo(ctx context.Context, key string, paged func(open func() bool, opened bool)) error
}

type sidecarStorageEnclaveViewState struct {
	reading      sidecarStorageEnclaveReading
	unlocking    bool
	signingIn    bool
	signInPageId string
	// this device signed in since: what the reading still says of a sign-in is from before, until the next press
	signedIn bool
	// the device of the reading's otherHolder that the person still has, "" for none, until the next press
	kept string
	// the last press's refusal, over the reading's
	errorId, errorText string
}

type SidecarStorageEnclaveViewController struct {
	*sidecarView[sidecarStorageEnclaveViewState]
	source sidecarStorageEnclaveViewSource

	// the goroutine's own
	reads sidecarViewAsks
	acts  sidecarViewSends
	// ends the sign-in that runs, nil when none does
	cancelSignIn context.CancelFunc
}

func newSidecarStorageEnclaveViewController(ownerCtx context.Context, member sidecarViewMember, source sidecarStorageEnclaveViewSource, settings *sidecarViewSettings) *SidecarStorageEnclaveViewController {
	self := &SidecarStorageEnclaveViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarStorageEnclaveViewState{}, sidecarViewHooks[sidecarStorageEnclaveViewState]{
		member: member,
		left:   func(state *sidecarStorageEnclaveViewState) { *state = sidecarStorageEnclaveViewState{} },
		start:  func() { self.read(0) },
	})
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarStorageEnclaveViewController) AddListener(listener SidecarStorageEnclaveViewListener) Sub {
	return self.listen(listener.StorageEnclaveViewChanged)
}

// Reads it, after wait, and goes on for as long as the page is open. What can't be read leaves the line as it was.
func (self *SidecarStorageEnclaveViewController) read(wait time.Duration) {
	sidecarViewAsk(self.sidecarView, &self.reads, func(ctx context.Context) (*sidecarStorageEnclaveReading, error) {
		if err := sidecarViewWait(ctx, wait); err != nil {
			return nil, err
		}
		return self.source.storageEnclave(ctx)
	}, func(reading *sidecarStorageEnclaveReading, err error) {
		if err == nil {
			self.change(func(state *sidecarStorageEnclaveViewState) { state.reading = *reading })
		}
		next := sidecarStorageEnclaveRestWait
		if state := self.current(); state.reading.running || state.unlocking {
			next = sidecarStorageEnclaveOpeningWait
		}
		self.read(next)
	})
}

// Reads it again now.
func (self *SidecarStorageEnclaveViewController) Refresh() {
	self.do(func() { self.read(0) })
}

// The person's yes: starts what is left to do until the storage is open. On a computer it asks for the unlock, and with a
// key in the network for the key.
func (self *SidecarStorageEnclaveViewController) Unlock() {
	self.do(func() {
		state := self.current()
		if !sidecarStorageEnclaveCanUnlock(state) {
			return
		}
		self.unlock(func(ctx context.Context) error { return nil })
	})
}

// The person's word that OtherHolder's device is lost too: it is signed out for good, and the storage opens as with Unlock.
// Nothing happens where the page asks about another device by now.
func (self *SidecarStorageEnclaveViewController) ConfirmHolderLost(key string) {
	self.do(func() {
		if state := self.current(); key == "" || state.reading.otherHolder.Key != key || state.kept == key || !sidecarStorageEnclaveCanUnlock(state) {
			return
		}
		self.unlock(func(ctx context.Context) error { return self.source.holderLost(ctx, key) })
	})
}

// The person still has OtherHolder's device: nothing changes.
func (self *SidecarStorageEnclaveViewController) CancelHolderLost() {
	self.do(func() {
		self.change(func(state *sidecarStorageEnclaveViewState) { state.kept = state.reading.otherHolder.Key })
	})
}

// Opens the storage, after before did what it does.
func (self *SidecarStorageEnclaveViewController) unlock(before func(ctx context.Context) error) {
	key := self.current().reading.key
	self.change(func(state *sidecarStorageEnclaveViewState) {
		state.unlocking, state.signedIn, state.kept, state.errorId, state.errorText = true, false, "", "", ""
	})
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
		if err := before(ctx); err != nil {
			return true, err
		}
		return true, self.source.unlockStorageEnclave(ctx, key)
	}, func(_ bool, err error) {
		self.change(func(state *sidecarStorageEnclaveViewState) {
			state.unlocking = false
			state.refuse(err)
		})
		self.read(0)
	})
}

// Signs in to the cloud that it is in, so that this device can start it.
func (self *SidecarStorageEnclaveViewController) SignIn() {
	self.do(func() {
		state := self.current()
		if state.reading.key == "" || self.cancelSignIn != nil {
			return
		}
		key := state.reading.key
		// ends when the page closes, not when it is hidden: the browser hides it
		left, cancel := context.WithCancel(self.ctx)
		self.cancelSignIn = cancel
		self.change(func(state *sidecarStorageEnclaveViewState) {
			state.signingIn, state.errorId, state.errorText = true, "", ""
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
			ctx, end := context.WithCancel(ctx)
			defer end()
			defer context.AfterFunc(left, end)()
			err := self.source.signInTo(ctx, key, func(open func() bool, opened bool) {
				self.do(func() {
					if left.Err() == nil {
						self.change(func(state *sidecarStorageEnclaveViewState) { state.signInPageId = sidecarSignInPageOf(opened) })
					}
				})
			})
			if err != nil && left.Err() != nil {
				err = errSidecarCloudLeft
			}
			return true, err
		}, func(_ bool, err error) {
			cancel()
			self.cancelSignIn = nil
			self.change(func(state *sidecarStorageEnclaveViewState) {
				state.signingIn, state.signInPageId = false, SidecarSignInPageNone
				state.refuse(err)
				state.signedIn = err == nil
			})
			self.read(0)
		})
	})
}

// Leaves the sign-in that runs.
func (self *SidecarStorageEnclaveViewController) CancelSignIn() {
	self.do(func() {
		if self.cancelSignIn != nil {
			self.cancelSignIn()
		}
	})
}

// Keeps what a press ended with.
func (self *sidecarStorageEnclaveViewState) refuse(err error) {
	if err == nil || err == errSidecarCloudLeft {
		return
	}
	self.errorId, self.errorText = SidecarCloudErrorUnavailable, ""
	if refusal, ok := err.(*sidecarCloudRefusal); ok {
		self.errorId, self.errorText = refusal.id, sidecarShownText(refusal.text)
	}
}

// Whether the person has to move the storage out by its end. Only on a device that can: anybody else reads at most who has
// to act.
func (self *sidecarStorageEnclaveReading) movesOut() bool {
	return self.held && self.opens && self.endsSoon && !self.renews && !self.ended
}

// What the line says.
func sidecarStorageEnclaveStateOf(reading *sidecarStorageEnclaveReading) string {
	switch {
	case !reading.held:
		return SidecarStorageEnclaveNone
	case reading.ended:
		return SidecarStorageEnclaveEnded
	case reading.running && reading.locked:
		return SidecarStorageEnclaveOpening
	case reading.locked && !reading.opens:
		return SidecarStorageEnclaveLockedElsewhere
	case reading.locked && reading.pending == sidecarStorageEnclavePendingUnlock:
		return SidecarStorageEnclaveReady
	case reading.locked:
		return SidecarStorageEnclaveLocked
	case reading.silent && !reading.opens:
		return SidecarStorageEnclaveLockedElsewhere
	case reading.silent:
		return SidecarStorageEnclaveSilent
	case reading.movesOut():
		return SidecarStorageEnclaveMoveOut
	case reading.opens && reading.endsSoon && reading.renews:
		return SidecarStorageEnclaveEnding
	}
	return SidecarStorageEnclaveNone
}

// The core's CloudPendingUnlock: everything else is done, and the storage opens with the person's unlock.
const sidecarStorageEnclavePendingUnlock = "unlock"

func (self *sidecarStorageEnclaveViewState) errorOf() (string, string) {
	if self.errorId != "" {
		return self.errorId, self.errorText
	}
	if self.signedIn && sidecarCloudAsksSignIn(self.reading.errorId) {
		return "", ""
	}
	return self.reading.errorId, self.reading.errorText
}

func sidecarStorageEnclaveCanUnlock(state *sidecarStorageEnclaveViewState) bool {
	if state.unlocking || state.signingIn || state.reading.key == "" || !state.reading.opens {
		return false
	}
	if errorId, _ := state.errorOf(); sidecarCloudAsksSignIn(errorId) {
		return false
	}
	switch sidecarStorageEnclaveStateOf(&state.reading) {
	case SidecarStorageEnclaveLocked, SidecarStorageEnclaveReady, SidecarStorageEnclaveSilent, SidecarStorageEnclaveEnding:
		return true
	}
	return false
}

// Whether code is why a storage stayed closed.
func sidecarStorageEnclaveRefuses(code string) bool {
	switch code {
	case SidecarStorageEnclaveErrorOlder, SidecarStorageEnclaveErrorOther, SidecarStorageEnclaveErrorSigner,
		SidecarStorageEnclaveErrorMoved, SidecarStorageEnclaveErrorDone, SidecarStorageEnclaveErrorLate:
		return true
	}
	return false
}

func (self *SidecarStorageEnclaveViewController) GetSnapshot() *SidecarStorageEnclaveSnapshot {
	state, version, _ := self.since(0)
	return sidecarStorageEnclaveSnapshotOf(state, version)
}

func sidecarStorageEnclaveSnapshotOf(state *sidecarStorageEnclaveViewState, version int64) *SidecarStorageEnclaveSnapshot {
	snapshot := &SidecarStorageEnclaveSnapshot{Version: version, StateId: sidecarStorageEnclaveStateOf(&state.reading)}
	if snapshot.StateId == SidecarStorageEnclaveNone {
		return snapshot
	}
	snapshot.CloudId, snapshot.MachineKey, snapshot.EndsAtMillis = state.reading.cloudId, state.reading.key, state.reading.endsAtMillis
	snapshot.AlsoMoveOut = state.reading.movesOut() && snapshot.StateId != SidecarStorageEnclaveMoveOut
	snapshot.CanUnlock, snapshot.IsUnlocking = sidecarStorageEnclaveCanUnlock(state), state.unlocking
	snapshot.SignInPageId = state.signInPageId
	if snapshot.StateId != SidecarStorageEnclaveOpening && snapshot.StateId != SidecarStorageEnclaveEnded {
		snapshot.ErrorId, snapshot.ErrorText = state.errorOf()
		snapshot.NeedsSignIn = state.reading.opens && state.reading.key != "" && sidecarCloudAsksSignIn(snapshot.ErrorId)
		if snapshot.CanUnlock {
			snapshot.OtherHolder = state.reading.otherHolder.shown(state.kept)
		}
	}
	return snapshot
}
