//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_take_back_view_controller.go -- "Use this storage": this computer or phone goes
// back to a device of the person's that is kept here beside the one in place, as after a
// start over with lost keys (DESIGN.md §5.9, owner decisions 1175 and 1245; D-UI-92). The
// page of a device that waits leads here, and the row of each kept storage (Choose).
//
//   - Nothing is lost and nothing is put together: a device in place that has a storage of
//     its own is kept in its turn (StaysSince), and the person can go back to it the same
//     way. What stands in the way stands in place of the fields (RefusalId).
//   - The pass that the old keys had, or the recovery code, is the person's yes. Both stay
//     the app's: they are copied for the one try and cleared, and no snapshot has them. A
//     device whose keys were never lost asks for neither (NeedsNothing).
//   - Once it is done this Sidecar is closed and the app's next session is the old device,
//     so the page ends with its session.

import (
	"context"
	"slices"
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
	// since when the device in place is used here, in ms since the epoch
	StartedAtMillis int64 `json:"started_at_millis"`
	// what it has stored since then stays here too, as a storage that the person can go back
	// to: the page says so above its button
	StaysSince bool `json:"stays_since"`
	// what stands in the way, whatever opens the old device, "" for nothing:
	// SidecarCodeTakeBackShared, -Machines, -Admitted or -Unchecked, which stands in place of
	// the fields. Refresh reads it again
	RefusalId string `json:"refusal_id"`

	// what brings the old device back: the pass it had, whose field comes first, and the
	// recovery code
	HasPassField bool `json:"has_pass_field"`
	HasCodeField bool `json:"has_code_field"`
	// neither: the button alone is the person's yes (TakeBack)
	NeedsNothing bool `json:"needs_nothing"`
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

// A kept device, as either core lists it.
type sidecarTakeBackDevice struct {
	id        sidecar.Id
	atMillis  int64
	codeOpens bool
	passOpens bool
	opens     bool
}

// What is kept here. Immutable.
type sidecarTakeBackRead struct {
	// the newest first
	devices    []sidecarTakeBackDevice
	staysSince bool
	refusalId  string
	nextTryIn  time.Duration
}

// Those the page is for: the one that was chosen, or every one, and nothing once that one is gone.
func (self *sidecarTakeBackRead) of(chosenId sidecar.Id) []sidecarTakeBackDevice {
	if self == nil || chosenId == (sidecar.Id{}) {
		if self == nil {
			return nil
		}
		return self.devices
	}
	return slices.DeleteFunc(slices.Clone(self.devices), func(device sidecarTakeBackDevice) bool { return device.id != chosenId })
}

// Where the page's calls go. Safe for concurrent use.
type sidecarTakeBackSource interface {
	// nil where nothing is kept that can come back
	kept(ctx context.Context) (*sidecarTakeBackRead, error)
	// goes back to the device that secret names or opens
	takeBack(ctx context.Context, secret *sidecarTakeBackSecret) *SidecarResult
	// tells each change of the Sidecar's state
	watch(changed func()) Sub
}

type sidecarTakeBackState struct {
	read         sidecarRead
	kept         *sidecarTakeBackRead
	chosenId     sidecar.Id
	step         string
	tryCount     int
	errorId      string
	wordPosition int
}

func (self *sidecarTakeBackState) canTakeBack() bool {
	return self.step == SidecarTakeBackChoose && self.kept != nil && self.read.hidden == "" && self.kept.nextTryIn <= 0 &&
		self.kept.refusalId == "" && len(self.kept.of(self.chosenId)) != 0
}

// What opens the devices of the page. One that opens by itself, which only the newest or the chosen one can be here, asks
// for nothing.
func (self *sidecarTakeBackState) fields() (pass bool, code bool, nothing sidecar.Id) {
	devices := self.kept.of(self.chosenId)
	if len(devices) != 0 && devices[0].opens {
		return false, false, devices[0].id
	}
	for _, device := range devices {
		pass, code = pass || device.passOpens, code || device.codeOpens
	}
	return pass, code, sidecar.Id{}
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

// The way back to a device that is kept here, for the person signed in to api. Close it with the page. A desktop app
// opens it from its SidecarDaemon.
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
			return len(kept.of(state.chosenId)) == 0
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

// The page is for one kept device, as its row in Storage names it (SidecarKeptStorage.OldSidecarId), "" for whichever the
// code or the pass opens. Before Start, or while nothing runs.
func (self *SidecarTakeBackViewController) Choose(sidecarId string) {
	chosenId, _ := sidecar.ParseId(sidecarId)
	self.do(func() {
		if state := self.current(); state.step != SidecarTakeBackChoose || state.chosenId == chosenId {
			return
		}
		self.change(func(state *sidecarTakeBackState) { state.chosenId, state.errorId, state.wordPosition = chosenId, "", 0 })
		self.reader.ask(false)
	})
}

// Goes back to a device that needs neither, NeedsNothing, by the person's press on the button.
func (self *SidecarTakeBackViewController) TakeBack() {
	self.takeBack(&sidecarTakeBackSecret{emptyCode: SidecarCodeTakeBackNothingKept})
}

// Goes back to the old device with the 12 words the person typed, in any case and apart by
// any space. words is copied: clear it after the call.
func (self *SidecarTakeBackViewController) TakeBackWithCode(words []byte) {
	self.takeBack(newSidecarTakeBackCode(words))
}

// The same with the pass that the old device had. pass is copied: clear it after the call.
func (self *SidecarTakeBackViewController) TakeBackWithPass(pass []byte) {
	if len(pass) != 0 {
		self.takeBack(newSidecarTakeBackPass(pass))
	}
}

func (self *SidecarTakeBackViewController) takeBack(secret *sidecarTakeBackSecret) {
	self.do(func() {
		state := self.current()
		hasPass, hasCode, nothingId := state.fields()
		allowed := state.canTakeBack()
		switch {
		case secret.pass != nil:
			allowed = allowed && hasPass
		case secret.words != nil:
			allowed = allowed && hasCode
		default:
			allowed = allowed && nothingId != sidecar.Id{}
		}
		if !allowed {
			secret.clear()
			return
		}
		secret.oldSidecarId = state.chosenId
		if nothingId != (sidecar.Id{}) {
			secret.oldSidecarId = nothingId
		}
		if secret.words != nil {
			if typed := sidecarTypingErrorOf(newSidecarTeamSecret(secret.words)); typed != nil {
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
			return self.source.takeBack(ctx, secret), nil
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
				if state.kept != nil && sidecarTakeBackStands(state.errorId) {
					// it came in between the look and the act: the page says that in place of its fields
					kept := *state.kept
					kept.refusalId = state.errorId
					state.kept = &kept
				}
			})
			// a wrong one may have been the last try for now, and what is kept may be gone
			self.reader.ask(false)
		})
	})
}

// Whether code says what stands in the way whatever opens the old device (SidecarTakeBackSnapshot.RefusalId).
func sidecarTakeBackStands(code string) bool {
	switch code {
	case SidecarCodeTakeBackShared, SidecarCodeTakeBackMachines, SidecarCodeTakeBackAdmitted, SidecarCodeTakeBackUnchecked:
		return true
	}
	return false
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
	if kept := state.kept; len(kept.of(state.chosenId)) != 0 {
		// the last one that left its place did so for the one in place
		snapshot.StartedAtMillis, snapshot.StaysSince, snapshot.RefusalId = kept.devices[0].atMillis, kept.staysSince, kept.refusalId
		if snapshot.RefusalId != "" && sidecarTakeBackStands(snapshot.ErrorId) {
			// said once, by what stands there now. Where the look sees nothing in the way, the press still says why
			snapshot.ErrorId = ""
		}
		nothingId := sidecar.Id{}
		snapshot.HasPassField, snapshot.HasCodeField, nothingId = state.fields()
		snapshot.NeedsNothing = nothingId != sidecar.Id{}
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
	read := &sidecarTakeBackRead{
		staysSince: sidecarStorageIsHere(sidecarStorageStatusOf(local.StorageStatus())),
		refusalId:  sidecarDaemonTakeBackRefusal(sidecar.SidecarTakeBackRefusalReason(local.TakeBackRefusal())),
		nextTryIn:  local.KeyTryWait(),
	}
	for _, device := range local.KeptDevices() {
		read.devices = append(read.devices, sidecarTakeBackDevice{
			id: device.OldSidecarId, atMillis: device.RetainedAtMillis, codeOpens: device.CodeOpens, passOpens: device.PassOpens, opens: device.Opens,
		})
	}
	if len(read.devices) == 0 {
		return nil, nil
	}
	return read, nil
}

// Whether the network's storage is on this device, which keeps it where it goes back to another one.
func sidecarStorageIsHere(status *SidecarStorageStatus) bool {
	where := sidecarStorageWhereOf(status)
	return where != nil && where.HolderThis
}

func (self *sidecarTakeBackCoreSource) takeBack(ctx context.Context, secret *sidecarTakeBackSecret) *SidecarResult {
	return self.owner.takeBackStartOverNow(secret)
}

func (self *sidecarTakeBackCoreSource) watch(changed func()) Sub {
	return self.owner.AddEventListener(sidecarLostKeysEvents(changed))
}
