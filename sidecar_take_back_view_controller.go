//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_take_back_view_controller.go -- "Go back to the old device": a start over after
// lost keys is taken back (DESIGN.md §5.9, owner decision 1175; D-UI-92). It is there from
// the start over until the network lets the new device in, on the page of a device that
// waits and in Storage.
//
//   - It brings the old device back, and the new one goes with its keys. Where this device
//     started a storage of its own and that holds anything, going back is refused (Stored):
//     nothing is deleted to go back (owner decision 1245). Where the network's storage is
//     elsewhere, what goes is what this device kept for itself since then, and the snapshot
//     says so from the first look (LosesSince), above the only button.
//   - The pass that the old keys had, or the recovery code, is the person's yes. Both stay
//     the app's: they are copied for the one try and cleared, and no snapshot has them.
//   - Once it is done this Sidecar is closed and the app's next session is the old device,
//     so the page ends with its session.

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// Where the page is (SidecarTakeBackSnapshot.StateId).
const (
	SidecarTakeBackChoose    = "choose"
	SidecarTakeBackReturning = "returning"
	// the old device is back
	SidecarTakeBackReturned = "returned"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTakeBackViewListener interface {
	TakeBackChanged()
}

// The page as it is now. Immutable.
type SidecarTakeBackSnapshot struct {
	Version int64 `json:"version"`
	// of what is kept here. Empty: nothing is, and no row leads here
	Read *SidecarReadState `json:"read"`
	// a SidecarTakeBack* value
	StateId string `json:"state_id"`
	// when this device started new, in ms since the epoch
	StartedAtMillis int64 `json:"started_at_millis"`
	// this device's new storage holds something since then, which going back would delete:
	// the page says so in place of its fields
	Stored bool `json:"stored"`
	// whether it does can't be told, and the page says that instead: Refresh reads it again
	Unread bool `json:"unread"`
	// the network's storage is elsewhere, and what this device kept for itself since then goes
	LosesSince bool `json:"loses_since"`

	// what brings the old device back: the pass it had, whose field comes first, and the
	// recovery code
	HasPassField bool `json:"has_pass_field"`
	HasCodeField bool `json:"has_code_field"`
	// a try is allowed now, with either
	CanTakeBack bool `json:"can_take_back"`
	// grows with each try that went out: the page empties its fields then. A typing
	// mistake is none, and stays to be corrected
	TryCount int `json:"try_count"`
	// how long until the next try, once they are used up; 0 for none to wait for
	RetryAfterSeconds int64 `json:"retry_after_seconds"`
	// Why the last try changed nothing, "" for none: a SidecarCodeTakeBack*, SidecarCodeRecovery*
	// or SidecarCodeStartOver* value. It stays where nothing is kept any more.
	ErrorId string `json:"error_id"`
	// the place, from 1, of the first word that isn't on the list; 0 for none
	CodeWordPosition int64 `json:"code_word_position"`
}

// What a start over kept here. Immutable.
type sidecarTakeBackRead struct {
	startedAtMillis int64
	stored          bool
	// whether it holds anything can't be told now
	unread       bool
	losesSince   bool
	hasPassField bool
	hasCodeField bool
	nextTryIn    time.Duration
}

// Where the page's calls go. Safe for concurrent use.
type sidecarTakeBackSource interface {
	// nil where nothing is kept that can come back
	kept(ctx context.Context) (*sidecarTakeBackRead, error)
	// takes the start over back with secret, a pass or the 12 words
	takeBack(ctx context.Context, secret *sidecarTeamSecret, isPass bool) *SidecarResult
	// tells each change of the Sidecar's state
	watch(changed func()) Sub
}

type sidecarTakeBackState struct {
	read         sidecarRead
	kept         *sidecarTakeBackRead
	step         string
	tryCount     int
	errorId      string
	wordPosition int
}

func (self *sidecarTakeBackState) canTakeBack() bool {
	return self.step == SidecarTakeBackChoose && self.kept != nil && self.read.hidden == "" && self.kept.nextTryIn <= 0 &&
		!self.kept.stored && !self.kept.unread
}

// The controller. Safe for concurrent use.
type SidecarTakeBackViewController struct {
	*sidecarView[sidecarTakeBackState]
	source sidecarTakeBackSource

	// the goroutine's own
	reader *sidecarReader[sidecarTakeBackState, *sidecarTakeBackRead]
	waits  sidecarViewAsks
	news   sidecarViewPace
	sends  sidecarViewSends
}

// The way back from a start over of this device, for the person signed in to api. Close it with the page. An app that is
// paired with ur daemon has it from SidecarDaemon's snapshot and calls.
func (self *Sidecar) OpenTakeBackViewController(api *Api) *SidecarTakeBackViewController {
	return newSidecarTakeBackViewController(self.ctx, &sidecarTakeBackCoreSource{owner: self}, newSidecarAccountRowsMember(api))
}

func newSidecarTakeBackViewController(ctx context.Context, source sidecarTakeBackSource, member sidecarViewMember) *SidecarTakeBackViewController {
	self := &SidecarTakeBackViewController{source: source}
	state := sidecarTakeBackState{step: SidecarTakeBackChoose}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), state, sidecarViewHooks[sidecarTakeBackState]{
		member: member,
		left: func(state *sidecarTakeBackState) {
			state.read.fail(&sidecarReadError{state: SidecarReadUnavailable}, time.Time{})
		},
		start: func() {
			sidecarViewFollow(self.sidecarView, &self.news, source.watch, func() { self.reader.ask(false) })
			self.reader.ask(false)
		},
	})
	self.reader = &sidecarReader[sidecarTakeBackState, *sidecarTakeBackRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTakeBackState) *sidecarRead { return &state.read },
		read:   source.kept,
		set: func(state *sidecarTakeBackState, kept *sidecarTakeBackRead) bool {
			state.kept = kept
			return kept == nil
		},
		done: func(err error) { self.waitForNextTry() },
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTakeBackViewController) AddListener(listener SidecarTakeBackViewListener) Sub {
	return self.listen(listener.TakeBackChanged)
}

// Reads what is kept again, as the person asked.
func (self *SidecarTakeBackViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// Reads what is kept once more as the next try is allowed.
func (self *SidecarTakeBackViewController) waitForNextTry() {
	kept := self.current().kept
	if kept == nil || kept.nextTryIn <= 0 {
		self.waits.drop()
		return
	}
	sidecarViewAsk(self.sidecarView, &self.waits, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, kept.nextTryIn)
	}, func(waited bool, err error) {
		self.reader.ask(false)
	})
}

// Goes back to the old device with the 12 words the person typed, in any case and apart by
// any space. The page said what goes. words is copied: clear it after the call.
func (self *SidecarTakeBackViewController) TakeBackWithCode(words []byte) {
	self.takeBack(newSidecarTeamSecret(bytes.Clone(words)), false)
}

// The same with the pass that the old device had. pass is copied: clear it after the call.
func (self *SidecarTakeBackViewController) TakeBackWithPass(pass []byte) {
	if len(pass) != 0 {
		self.takeBack(newSidecarTeamSecret(bytes.Clone(pass)), true)
	}
}

func (self *SidecarTakeBackViewController) takeBack(secret *sidecarTeamSecret, isPass bool) {
	self.do(func() {
		state := self.current()
		if !state.canTakeBack() || isPass && !state.kept.hasPassField || !isPass && !state.kept.hasCodeField {
			secret.clear()
			return
		}
		if !isPass {
			if typed := sidecarTypingErrorOf(secret); typed != nil {
				secret.clear()
				self.change(func(state *sidecarTakeBackState) { state.errorId, state.wordPosition = typed.code, typed.wordPosition })
				return
			}
		}
		self.change(func(state *sidecarTakeBackState) {
			state.tryCount += 1
			state.step, state.errorId, state.wordPosition = SidecarTakeBackReturning, "", 0
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*SidecarResult, error) {
			defer secret.clear()
			return self.source.takeBack(ctx, secret, isPass), nil
		}, func(result *SidecarResult, err error) {
			secret.clear()
			self.change(func(state *sidecarTakeBackState) {
				if result != nil && result.Ok {
					state.step = SidecarTakeBackReturned
					return
				}
				state.step, state.errorId = SidecarTakeBackChoose, SidecarCodeStartOverRetry
				if result != nil && result.Code != "" {
					state.errorId = result.Code
				}
				if state.errorId == SidecarCodeTakeBackStored && state.kept != nil {
					// something came in between the look and the act: the page says that instead
					kept := *state.kept
					kept.stored = true
					state.kept, state.errorId = &kept, ""
				}
			})
			// a wrong one may have been the last try for now, and what is kept may be gone
			self.reader.ask(false)
		})
	})
}

// The snapshot now. The page has no list, so it is always whole.
func (self *SidecarTakeBackViewController) GetSnapshot() *SidecarTakeBackSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarTakeBackSnapshot{
		Version:          version,
		Read:             state.read.snapshot(),
		StateId:          state.step,
		CanTakeBack:      state.canTakeBack(),
		TryCount:         state.tryCount,
		ErrorId:          state.errorId,
		CodeWordPosition: int64(state.wordPosition),
	}
	if kept := state.kept; kept != nil {
		snapshot.StartedAtMillis, snapshot.Stored, snapshot.LosesSince = kept.startedAtMillis, kept.stored, kept.losesSince
		snapshot.Unread = kept.unread && !kept.stored
		snapshot.HasPassField, snapshot.HasCodeField = kept.hasPassField, kept.hasCodeField
		if 0 < kept.nextTryIn {
			snapshot.RetryAfterSeconds = int64((kept.nextTryIn + time.Second - 1) / time.Second)
		}
	}
	return snapshot
}

// The page's calls on this device's own core.
type sidecarTakeBackCoreSource struct {
	owner *Sidecar
}

func (self *sidecarTakeBackCoreSource) kept(ctx context.Context) (*sidecarTakeBackRead, error) {
	local, remote := self.owner.backends()
	switch {
	case remote != nil:
		return nil, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarErrorUnsupported}
	case local == nil:
		return nil, sidecar.ErrSidecarClosed
	}
	devices := local.KeptDevices()
	if len(devices) == 0 {
		return nil, nil
	}
	stored, err := local.StartOverStored(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(err, sidecar.ErrSidecarStartOverNothingKept) {
		// it ended since the list above
		return nil, nil
	}
	where := sidecarStorageWhereOf(sidecarStorageStatusOf(local.StorageStatus()))
	read := &sidecarTakeBackRead{
		// the newest comes first
		startedAtMillis: devices[0].RetainedAtMillis,
		stored:          stored,
		unread:          err != nil,
		// nothing goes with a storage of its own, which is empty here or stands in the way
		losesSince: where == nil || !where.HolderThis && where.Id != SidecarStorageWhereIsland,
		nextTryIn:  local.KeyTryWait(),
	}
	for _, device := range devices {
		read.hasPassField = read.hasPassField || device.PassOpens
		read.hasCodeField = read.hasCodeField || device.CodeOpens
	}
	return read, nil
}

func (self *sidecarTakeBackCoreSource) takeBack(ctx context.Context, secret *sidecarTeamSecret, isPass bool) *SidecarResult {
	var typed *sidecarTakeBackSecret
	secret.use(func(value []byte) {
		if isPass {
			typed = newSidecarTakeBackPass(value)
		} else {
			typed = newSidecarTakeBackCode(value)
		}
	})
	defer typed.clear()
	return self.owner.takeBackStartOverNow(typed)
}

func (self *sidecarTakeBackCoreSource) watch(changed func()) Sub {
	return self.owner.AddEventListener(sidecarLostKeysEvents(changed))
}
