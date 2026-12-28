//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_lost_keys_view_controller.go -- the page of a device that lost its keys
// (QD-1764): the pass they had, the person's recovery code, or starting new on this
// device, with what each costs and who then lets the device in. A phone's keys have no
// pass, so its page has no field for one.
//
//   - What is lost is read here, so the code field shows at once. Who can let a new
//     device in is the network's log at the server, which may take a while or not
//     come; the page says which.
//   - Starting new is not offered where nobody could let the new device in, nor while
//     the server can't be reached: it comes by itself once it can. Where the server
//     answers and the log can't be judged whole it is offered, and the page says who
//     must let this device in.
//   - The new device takes the code on a page of its own. An app that has no such page yet
//     says so as it opens this one, and nothing here sends a person to it: starting new is
//     not offered where only the code would let the new device in.
//   - What a code or a pass would open is kept until the network lets the new device in,
//     and SidecarTakeBackViewController's page brings the old device back until then
//     (owner decision 1175). CanComeBack says whether the question may say so.
//   - The server is asked again at the press, before anything is set aside. Without
//     its answer nothing is, and with another one than the page showed the person is
//     shown that first.
//   - The words and the pass are secrets, and stay the app's: Unlock and UnlockWithPass
//     copy what they are given and clear the copy, and no snapshot has any of it.
//   - A try is 12 words of the list whose checksum is right, tried on what is kept
//     here. Five wrong ones in ten minutes, counted with wrong passes on the disk
//     before each is tried, use the tries up: the page then says how long to wait, and
//     even the right code waits. A word that isn't on the list, or a wrong checksum, is
//     a typing mistake: it is said at once, by its place alone, and is no try.

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// Where the page is (SidecarLostKeysSnapshot.StateId).
const (
	SidecarLostKeysChoose  = "choose"
	SidecarLostKeysOpening = "opening"
	// the code opened what was kept here
	SidecarLostKeysOpened   = "opened"
	SidecarLostKeysStarting = "starting"
	// this device started new, and is set up as any new one
	SidecarLostKeysStarted = "started"
)

// Who lets this device in once it started new (SidecarLostKeysSnapshot.AdmitterId).
const (
	SidecarLostKeysAdmitterNobody = "nobody"
	// a store on this device alone, which it begins again
	SidecarLostKeysAdmitterItself = "itself"
	// another of the person's devices
	SidecarLostKeysAdmitterDevice = "device"
	// an admin's, or several
	SidecarLostKeysAdmitterAdmin = "admin"
	// the recovery code and nothing else
	SidecarLostKeysAdmitterCode = "code"
	// nobody without the recovery code, which this app has no page for: starting new is not
	// available here
	SidecarLostKeysAdmitterNoCodePage = "no_code_page"
	// the server answered, and the network's log can't be judged whole
	SidecarLostKeysAdmitterUnknown = "unknown"
)

// Why a press set nothing aside, beside SidecarCodeStartOver*
// (SidecarLostKeysSnapshot.StartErrorId).
const (
	// the server could not be asked who lets this device in
	SidecarCodeStartOverUnreachable = "START_OVER_UNREACHABLE"
	// it answers another one than the page showed: that is shown now, to be confirmed
	SidecarCodeStartOverChanged = "START_OVER_CHANGED"
)

// The pass isn't the one that the lost keys had, beside SidecarCodeRecovery*
// (SidecarLostKeysSnapshot.PassErrorId).
const SidecarCodeLostKeysWrongPass = "LOST_KEYS_WRONG_PASS"

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarLostKeysViewListener interface {
	LostKeysChanged()
}

// The page as it is now.
type SidecarLostKeysSnapshot struct {
	Version int64 `json:"version"`
	// of what is lost here. Empty: nothing is, and the page can go
	Read *SidecarReadState `json:"read"`
	// a SidecarLostKeys* value
	StateId string `json:"state_id"`

	// the pass that was set opens what is kept here: its field comes first
	HasPassField bool `json:"has_pass_field"`
	// a SidecarCode* value, "" for none
	PassErrorId string `json:"pass_error_id"`
	// a recovery code opens it
	HasCodeField bool `json:"has_code_field"`
	// a try is allowed now, with either
	CanUnlock bool `json:"can_unlock"`
	// grows with each try that went out: the page empties its fields then. A typing
	// mistake is none, and stays to be corrected
	TryCount int `json:"try_count"`
	// starting new can be taken back until the network lets the new device in
	CanComeBack bool `json:"can_come_back"`
	// a SidecarCodeRecovery* value, "" for none
	CodeErrorId string `json:"code_error_id"`
	// the place, from 1, of the first word that isn't on the list; 0 for none
	CodeWordPosition int64 `json:"code_word_position"`
	// the tries are used up: how long until the next one, 0 for none to wait for
	RetryAfterSeconds int64 `json:"retry_after_seconds"`

	// who lets this device in once it started new, "" while that is read and while the
	// server can't be reached
	AdmitterId string `json:"admitter_id"`
	// the phone has no network, or the server did not answer. Goes by itself
	Offline     bool `json:"offline"`
	CanStartNew bool `json:"can_start_new"`
	// starting new stands on the page: not where nobody could let the new device in. It is CanStartNew that allows it
	OffersStartNew bool `json:"offers_start_new"`
	// the recovery code lets the new device in by itself, and after how long
	CodeAdmits      bool  `json:"code_admits"`
	CodeWaitSeconds int64 `json:"code_wait_seconds"`
	// others let it in only together with the recovery code
	CodeNeeded bool `json:"code_needed"`
	// a SidecarCodeStartOver* value, "" for none
	StartErrorId string `json:"start_error_id"`
	// once started: the old device, which stays listed until it is revoked
	OldSidecarId string `json:"old_sidecar_id"`
}

type sidecarLostKeysAnswer struct {
	hasPassField bool
	hasCodeField bool
	nextTryIn    time.Duration
}

// The end of an act: ok with what it answered, or its refusal's code.
type sidecarLostKeysEnd struct {
	ok    bool
	value string
	code  string
}

// Where the page's calls go. Safe for concurrent use.
type sidecarLostKeysSource interface {
	// nil where nothing is lost
	lost(ctx context.Context) (*sidecarLostKeysAnswer, error)
	admission(ctx context.Context) (*sidecar.SidecarStartOverAdmission, error)
	unlock(ctx context.Context, words *sidecarTeamSecret) *sidecarLostKeysEnd
	unlockWithPass(ctx context.Context, pass *sidecarTeamSecret) *sidecarLostKeysEnd
	startNew(ctx context.Context) *sidecarLostKeysEnd
	// tells each change of the Sidecar's state
	watch(changed func()) Sub
}

type sidecarLostKeysState struct {
	// the app has a page where a new device takes the recovery code
	hasCodePage bool

	read sidecarRead
	lost *sidecarLostKeysAnswer
	step string

	tryCount         int
	passError        string
	codeError        string
	codeWordPosition int

	offline bool
	// the last ask got no answer
	unanswered   bool
	admission    *sidecar.SidecarStartOverAdmission
	startError   string
	oldSidecarId string
}

// The controller. Safe for concurrent use.
type SidecarLostKeysViewController struct {
	*sidecarView[sidecarLostKeysState]
	source sidecarLostKeysSource

	// the goroutine's own
	reader     *sidecarReader[sidecarLostKeysState, *sidecarLostKeysAnswer]
	admissions sidecarViewAsks
	waits      sidecarViewAsks
	askAgainIn time.Duration
	news       sidecarViewPace
	sends      sidecarViewSends
}

// How long after an ask that got no answer the next one is made: twice as long
// each time.
const (
	sidecarLostKeysAskAgainMin = 5 * time.Second
	sidecarLostKeysAskAgainMax = time.Minute
)

// The page of this device's lost keys, for the person signed in to api. hasCodePage:
// the app has the page where a device that waits to be let in takes the recovery
// code. Close it with the page.
func (self *Sidecar) OpenLostKeysViewController(api *Api, hasCodePage bool) *SidecarLostKeysViewController {
	return newSidecarLostKeysViewController(self.ctx, &sidecarLostKeysCoreSource{owner: self}, newSidecarAccountRowsMember(api), hasCodePage)
}

func newSidecarLostKeysViewController(ctx context.Context, source sidecarLostKeysSource, member sidecarViewMember, hasCodePage bool) *SidecarLostKeysViewController {
	self := &SidecarLostKeysViewController{source: source}
	state := sidecarLostKeysState{hasCodePage: hasCodePage, step: SidecarLostKeysChoose}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), state, sidecarViewHooks[sidecarLostKeysState]{
		member: member,
		left: func(state *sidecarLostKeysState) {
			state.read.fail(&sidecarReadError{state: SidecarReadUnavailable}, time.Time{})
		},
		start: func() {
			sidecarViewFollow(self.sidecarView, &self.news, source.watch, func() { self.reader.ask(false) })
			self.reader.ask(false)
			self.askAdmission(false)
		},
	})
	self.reader = &sidecarReader[sidecarLostKeysState, *sidecarLostKeysAnswer]{
		view:   self.sidecarView,
		readOf: func(state *sidecarLostKeysState) *sidecarRead { return &state.read },
		read:   source.lost,
		set: func(state *sidecarLostKeysState, lost *sidecarLostKeysAnswer) bool {
			state.lost = lost
			return lost == nil
		},
		done: func(err error) {
			self.waitForNextTry()
		},
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarLostKeysViewController) AddListener(listener SidecarLostKeysViewListener) Sub {
	return self.listen(listener.LostKeysChanged)
}

// Reads all of the page again, as the person asked.
func (self *SidecarLostKeysViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
		self.askAdmission(true)
	})
}

// Whether the phone has no network at all, as the OS says it. Who can let a new
// device in is read once it has one.
func (self *SidecarLostKeysViewController) SetOffline(offline bool) {
	self.do(func() {
		returned := self.current().offline && !offline
		self.change(func(state *sidecarLostKeysState) {
			state.offline = offline
		})
		if returned {
			self.askAdmission(false)
		}
	})
}

// Asks who lets a new device in, unless the phone can't ask or, for one that isn't again, it is known. An ask without
// an answer is made again by itself.
func (self *SidecarLostKeysViewController) askAdmission(again bool) {
	state := self.current()
	if state.offline || state.step != SidecarLostKeysChoose || state.admission != nil && !again {
		return
	}
	self.askAgainIn = 0
	self.askAdmissionIn(0)
}

func (self *SidecarLostKeysViewController) askAdmissionIn(wait time.Duration) {
	sidecarViewAsk(self.sidecarView, &self.admissions, func(ctx context.Context) (*sidecar.SidecarStartOverAdmission, error) {
		if err := sidecarViewWait(ctx, wait); err != nil {
			return nil, err
		}
		return self.source.admission(ctx)
	}, func(admission *sidecar.SidecarStartOverAdmission, err error) {
		self.setAdmission(admission, err)
		if state := self.current(); state.unanswered && !state.offline {
			self.askAgainIn = min(max(2*self.askAgainIn, sidecarLostKeysAskAgainMin), sidecarLostKeysAskAgainMax)
			self.askAdmissionIn(self.askAgainIn)
		}
	})
}

func (self *SidecarLostKeysViewController) setAdmission(admission *sidecar.SidecarStartOverAdmission, err error) {
	self.change(func(state *sidecarLostKeysState) {
		state.admission, state.unanswered = admission, false
		if err != nil || admission == nil {
			state.admission, state.unanswered = nil, true
		}
	})
}

// Reads what is lost once more as the next try is allowed.
func (self *SidecarLostKeysViewController) waitForNextTry() {
	lost := self.current().lost
	if lost == nil || lost.nextTryIn <= 0 {
		self.waits.drop()
		return
	}
	sidecarViewAsk(self.sidecarView, &self.waits, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, lost.nextTryIn)
	}, func(waited bool, err error) {
		self.reader.ask(false)
	})
}

// Who lets the new device in, "" while that isn't known.
func (self *sidecarLostKeysState) admitterId() string {
	if self.admission == nil {
		return ""
	}
	if !self.hasCodePage && (self.admission.CodeNeeded || self.admission.By == sidecar.SidecarAdmitterCode) {
		return SidecarLostKeysAdmitterNoCodePage
	}
	switch self.admission.By {
	case sidecar.SidecarAdmitterNobody:
		return SidecarLostKeysAdmitterNobody
	case sidecar.SidecarAdmitterItself:
		return SidecarLostKeysAdmitterItself
	case sidecar.SidecarAdmitterDevice:
		return SidecarLostKeysAdmitterDevice
	case sidecar.SidecarAdmitterAdmin:
		return SidecarLostKeysAdmitterAdmin
	case sidecar.SidecarAdmitterCode:
		return SidecarLostKeysAdmitterCode
	}
	return SidecarLostKeysAdmitterUnknown
}

func (self *sidecarLostKeysState) choosing() bool {
	return self.step == SidecarLostKeysChoose && self.lost != nil && self.read.hidden == ""
}

func (self *sidecarLostKeysState) canUnlock() bool {
	return self.choosing() && (self.lost.hasCodeField || self.lost.hasPassField) && self.lost.nextTryIn <= 0
}

// Not offline: the new device could not be set up, and what is kept here would
// be given up for nothing yet.
func (self *sidecarLostKeysState) canStartNew() bool {
	if !self.choosing() || self.offline {
		return false
	}
	switch self.admitterId() {
	case "", SidecarLostKeysAdmitterNobody, SidecarLostKeysAdmitterNoCodePage:
		return false
	}
	return true
}

// Opens what is kept here with the 12 words the person typed, in any case and apart
// by any space. words is copied: clear it after the call.
func (self *SidecarLostKeysViewController) Unlock(words []byte) {
	secret := newSidecarTeamSecret(bytes.Clone(words))
	self.do(func() {
		if state := self.current(); !state.canUnlock() || !state.lost.hasCodeField {
			secret.clear()
			return
		}
		if typed := sidecarTypingErrorOf(secret); typed != nil {
			secret.clear()
			self.change(func(state *sidecarLostKeysState) {
				state.codeError, state.codeWordPosition, state.passError = typed.code, typed.wordPosition, ""
			})
			return
		}
		self.open(secret, self.source.unlock, func(state *sidecarLostKeysState, code string) { state.codeError = code })
	})
}

// Opens what is kept here with the pass it had. pass is copied: clear it after the call.
func (self *SidecarLostKeysViewController) UnlockWithPass(pass []byte) {
	if len(pass) == 0 {
		return
	}
	secret := newSidecarTeamSecret(bytes.Clone(pass))
	self.do(func() {
		if state := self.current(); !state.canUnlock() || !state.lost.hasPassField {
			secret.clear()
			return
		}
		self.open(secret, self.source.unlockWithPass, func(state *sidecarLostKeysState, code string) { state.passError = code })
	})
}

// One try with secret, which it clears; refused hears why it opened nothing.
func (self *SidecarLostKeysViewController) open(
	secret *sidecarTeamSecret,
	unlock func(ctx context.Context, secret *sidecarTeamSecret) *sidecarLostKeysEnd,
	refused func(state *sidecarLostKeysState, code string),
) {
	self.change(func(state *sidecarLostKeysState) {
		state.tryCount += 1
		state.step, state.passError, state.codeError, state.codeWordPosition, state.startError = SidecarLostKeysOpening, "", "", 0, ""
	})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarLostKeysEnd, error) {
		defer secret.clear()
		return unlock(ctx, secret), nil
	}, func(end *sidecarLostKeysEnd, err error) {
		secret.clear()
		self.change(func(state *sidecarLostKeysState) {
			state.step = SidecarLostKeysOpened
			if err != nil || end == nil || !end.ok {
				state.step = SidecarLostKeysChoose
				code := SidecarCodeRecoveryUnlockFailed
				if end != nil && end.code != "" {
					code = end.code
				}
				refused(state, code)
			}
		})
		// a wrong one may have been the last try for now
		self.reader.ask(false)
	})
}

// Starts new on this device, once the person confirmed the page's question. The server is asked once more first.
func (self *SidecarLostKeysViewController) StartNew() {
	self.do(func() {
		if !self.current().canStartNew() {
			return
		}
		confirmed := *self.current().admission
		self.admissions.drop()
		self.change(func(state *sidecarLostKeysState) {
			state.step, state.startError, state.passError, state.codeError, state.codeWordPosition = SidecarLostKeysStarting, "", "", "", 0
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarLostKeysStart, error) {
			start := &sidecarLostKeysStart{}
			start.admission, start.admissionErr = self.source.admission(ctx)
			switch {
			case start.admissionErr != nil || start.admission == nil:
				start.end = &sidecarLostKeysEnd{code: SidecarCodeStartOverUnreachable}
			case *start.admission != confirmed:
				start.end = &sidecarLostKeysEnd{code: SidecarCodeStartOverChanged}
			default:
				start.end = self.source.startNew(ctx)
			}
			return start, nil
		}, func(start *sidecarLostKeysStart, err error) {
			if start == nil {
				start = &sidecarLostKeysStart{admission: &confirmed, end: &sidecarLostKeysEnd{code: SidecarCodeStartOverRetry}}
			}
			self.setAdmission(start.admission, start.admissionErr)
			self.change(func(state *sidecarLostKeysState) {
				if start.end.ok {
					state.step, state.oldSidecarId = SidecarLostKeysStarted, start.end.value
					return
				}
				state.step, state.startError = SidecarLostKeysChoose, SidecarCodeStartOverRetry
				if start.end.code != "" {
					state.startError = start.end.code
				}
			})
			self.askAdmission(false)
		})
	})
}

// What a press came to: the answer it was judged by, and its end.
type sidecarLostKeysStart struct {
	admission    *sidecar.SidecarStartOverAdmission
	admissionErr error
	end          *sidecarLostKeysEnd
}

// The snapshot now. The page has no list, so it is always whole.
func (self *SidecarLostKeysViewController) GetSnapshot() *SidecarLostKeysSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarLostKeysSnapshot{
		Version:          version,
		Read:             state.read.snapshot(),
		StateId:          state.step,
		HasPassField:     state.lost != nil && state.lost.hasPassField,
		PassErrorId:      state.passError,
		HasCodeField:     state.lost != nil && state.lost.hasCodeField,
		CanComeBack:      state.lost != nil && (state.lost.hasPassField || state.lost.hasCodeField),
		CanUnlock:        state.canUnlock(),
		TryCount:         state.tryCount,
		CodeErrorId:      state.codeError,
		CodeWordPosition: int64(state.codeWordPosition),
		Offline:          state.offline || state.unanswered,
		CanStartNew:      state.canStartNew(),
		StartErrorId:     state.startError,
		OldSidecarId:     state.oldSidecarId,
	}
	if state.lost != nil && 0 < state.lost.nextTryIn {
		snapshot.RetryAfterSeconds = int64((state.lost.nextTryIn + time.Second - 1) / time.Second)
	}
	snapshot.AdmitterId = state.admitterId()
	snapshot.OffersStartNew = snapshot.AdmitterId != SidecarLostKeysAdmitterNobody
	if admission := state.admission; admission != nil && state.hasCodePage {
		snapshot.CodeAdmits = admission.Code
		snapshot.CodeNeeded = admission.CodeNeeded
		if admission.Code || admission.CodeNeeded {
			snapshot.CodeWaitSeconds = int64(admission.CodeWait / time.Second)
		}
	}
	return snapshot
}

// The page's calls on this device's own core.
type sidecarLostKeysCoreSource struct {
	owner *Sidecar
}

func (self *sidecarLostKeysCoreSource) core() (*sidecar.Sidecar, error) {
	local, remote := self.owner.backends()
	switch {
	case remote != nil:
		// the keys are the daemon's, and its own terminal brings them back
		return nil, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarCodeStartOverLocalOnly}
	case local == nil:
		return nil, sidecar.ErrSidecarClosed
	}
	return local, nil
}

func (self *sidecarLostKeysCoreSource) lost(ctx context.Context) (*sidecarLostKeysAnswer, error) {
	local, err := self.core()
	if err != nil {
		return nil, err
	}
	lost, ok := local.LostKeys()
	if !ok {
		return nil, nil
	}
	return &sidecarLostKeysAnswer{hasPassField: lost.PassOpens, hasCodeField: lost.RecoveryCopy, nextTryIn: lost.NextTryIn}, nil
}

func (self *sidecarLostKeysCoreSource) admission(ctx context.Context) (*sidecar.SidecarStartOverAdmission, error) {
	local, err := self.core()
	if err != nil {
		return nil, err
	}
	networkSpace := self.owner.networkSpace
	networkId, signIn := sidecarSignedInPerson(networkSpace)
	if signIn.ClientId == (sidecar.Id{}) {
		return nil, errors.New("the app holds no device client token to read the network's log with")
	}
	byClientJwt := networkSpace.GetAsyncLocalState().GetLocalState().GetByClientJwt()
	return local.StartOverAdmission(ctx, networkId, byClientJwt, signIn.MemberId)
}

func (self *sidecarLostKeysCoreSource) unlock(ctx context.Context, words *sidecarTeamSecret) *sidecarLostKeysEnd {
	local, err := self.core()
	if err != nil {
		return &sidecarLostKeysEnd{code: SidecarCodeRecoveryNotReady}
	}
	return sidecarLostKeysEndOf(self.owner.unlockWithRecoveryCode(local, words.text()))
}

func (self *sidecarLostKeysCoreSource) unlockWithPass(ctx context.Context, pass *sidecarTeamSecret) *sidecarLostKeysEnd {
	local, err := self.core()
	if err != nil || !self.owner.beginLocalWork() {
		return &sidecarLostKeysEnd{code: SidecarCodeRecoveryNotReady}
	}
	defer self.owner.localWork.Done()
	pass.use(func(value []byte) { err = local.UnlockLostKeysWithPass(value) })
	if errors.Is(err, sidecar.ErrSidecarPassRefused) {
		return &sidecarLostKeysEnd{code: SidecarCodeLostKeysWrongPass}
	}
	return sidecarLostKeysEndOf(sidecarRecoveryUnlockResult(err, local.Status().State))
}

func (self *sidecarLostKeysCoreSource) startNew(ctx context.Context) *sidecarLostKeysEnd {
	local, remote := self.owner.backends()
	return sidecarLostKeysEndOf(self.owner.startOverAsNewDevice(local, remote))
}

func sidecarLostKeysEndOf(result *SidecarResult) *sidecarLostKeysEnd {
	return &sidecarLostKeysEnd{ok: result.Ok, value: result.Value, code: result.Code}
}

func (self *sidecarLostKeysCoreSource) watch(changed func()) Sub {
	return self.owner.AddEventListener(sidecarLostKeysEvents(changed))
}

type sidecarLostKeysEvents func()

// The core's state is all that this page follows.
func (self sidecarLostKeysEvents) SidecarEventReceived(event *SidecarEvent) {
	if event.Kind == string(sidecar.SidecarEventState) {
		self()
	}
}
