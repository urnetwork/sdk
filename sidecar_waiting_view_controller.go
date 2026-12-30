//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_waiting_view_controller.go -- a device that is set up and isn't in its
// network yet: the number that another device compares before it lets this one in,
// who can do that, and the person's own way in by their recovery code
// (DESIGN.md 5.6, 7.9; the core's identity_waiting.go).
//
//   - "Waiting" is said only once the core read the network's whole log and this
//     device isn't in it. Until then the page reads, and a page that knew more
//     keeps it.
//   - While the page is shown it asks the log every few seconds, since nothing
//     tells a device that isn't in that it was let in.
//   - The recovery code goes in by EnterCode alone. No snapshot, log or error has
//     it, and it is cleared once the try is over or the page closes. Where the log
//     takes it at once, one entry is enough: the try goes on until this device has
//     its keys, for a minute at most.
//   - Otherwise it counts after the wait the log sets, in which the person's other
//     devices can stop it, and it is entered once more then. No device keeps it.
//   - A signed request whose post was lost goes out again by itself, which needs
//     no code.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/glog"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// Where the page is (SidecarWaitingSnapshot.StateId).
const (
	// not known yet, or no connection
	SidecarWaitingReading = "reading"
	// no device started the network: OpenSetUpViewController's page does
	SidecarWaitingNoFirstDevice = "no_first_device"
	SidecarWaitingToBeLetIn     = "waiting"
	// it was let in, and its keys are on their way. After a recovery it can need the code once more: CodeId
	SidecarWaitingLetIn = "let_in"
	// another device removed this one. The person signs in on it again, as a new device
	SidecarWaitingRemoved = "removed"
)

// Who can let the device in (SidecarWaitingSnapshot.ById), "" while that isn't known.
const (
	// another device of the same person
	SidecarWaitingByDevice = "device"
	// a Team's Owner, Admin or IT admin
	SidecarWaitingByAdmin = "admin"
	// the person's recovery code and nothing else
	SidecarWaitingByCode = "code"
	// nobody: no other device, no recovery code and no admin
	SidecarWaitingByNobody = "nobody"
)

// What the app host says of a restore from an export that has begun (SidecarAppHostSnapshot.ReasonId of
// SidecarAppHostWaiting). OpenStorageRestoreViewController's page is the one to open.
const (
	// it runs, or the wait after it does: nothing to do now
	SidecarWaitingRestore = "restore"
	// the person has something to do: it stopped, the recovery code's words go on from here, or a new code is what is left
	SidecarWaitingRestoreWords = "restore_words"
)

// Where the recovery code stands (SidecarWaitingSnapshot.CodeId), "" while none was entered.
const (
	SidecarWaitingCodeTrying = "trying"
	// signed, and not in the log yet
	SidecarWaitingCodeSent = "sent"
	// the server lets the device in at CodeAtMillis, unless another device stops it. The app can stay closed
	SidecarWaitingCodeCounts = "counts"
	// as counts, by the device that keeps the network's storage, while its app is open. It has to be by the day of CodeUntilMillis
	SidecarWaitingCodeCountsByHolder = "counts_by_holder"
	// it was taken, and one admin has to approve the device too
	SidecarWaitingCodeAdmin = "admin"
	// an Owner's or an Admin's, which isn't enough by itself, or no longer: an admin or another Owner has to sign before the
	// device gets in. Once one did, it counts. The page names no time until then
	SidecarWaitingCodeSignature = "signature"
	// the device is in: enter the code once more to finish
	SidecarWaitingCodeAgain = "again"
	// another device stopped it
	SidecarWaitingCodeStopped = "stopped"
	// the code, or who administers the network, changed meanwhile
	SidecarWaitingCodeEnded = "ended"
	// the code let the device in, and another device removed it since: the words count again once the person signed in on it
	// again
	SidecarWaitingCodeRemoved = "removed"
	// the network shows no answer to the request, and its time looks over: LookAgain, or a new one, which waits
	// CodeWaitHours again. A server that hides entries can make it look so, so the page doesn't say it as a fact
	SidecarWaitingCodeExpired = "expired"
	// what the server shows is not the network this code was made in, so the device does nothing more
	SidecarWaitingCodeOtherNetwork = "other_network"
)

// Why an entered code changed nothing (SidecarWaitingSnapshot.ErrorId).
const (
	// not 12 words of the list
	SidecarWaitingErrorWords = "words"
	// 12 words of the list that are no code: one is wrong, or two are swapped
	SidecarWaitingErrorChecksum = "checksum"
	// a code that isn't this person's active one
	SidecarWaitingErrorNotActive = "not_active"
	// the code that was entered first is the one to finish with
	SidecarWaitingErrorOtherCode = "other_code"
	SidecarWaitingErrorRefused   = "refused"
	SidecarWaitingErrorOffline   = "offline"
	SidecarWaitingErrorFailed    = "failed"
	// LookAgain couldn't read the log
	SidecarWaitingErrorUnread = "unread"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarWaitingViewListener interface {
	WaitingChanged()
}

// The page as it is now.
type SidecarWaitingSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarWaiting* state, who, code and error, each "" where none applies
	StateId string `json:"state_id"`
	ById    string `json:"by_id"`
	CodeId  string `json:"code_id"`
	ErrorId string `json:"error_id"`
	// the place, from 1, of the first word that isn't on the list; 0 for none
	CodeWordPosition int `json:"code_word_position"`
	// the phone has no network: it goes on by itself
	Offline bool `json:"offline"`
	// the key it was given lets no devices in any more, so somebody has to
	KeyRefused bool `json:"key_refused"`
	// 60 digits in three lines, the same as the other device shows; "" while there is none to compare
	SafetyNumber string `json:"safety_number"`
	// what a person types on a computer with ur to let this device in, "" while there is no number
	UrCommand string `json:"ur_command"`
	// this device started new after it lost its keys, and the old one can still come back:
	// a row leads to SidecarTakeBackViewController's page
	HasOldDevice bool `json:"has_old_device"`
	// the person's recovery code can be entered now
	CanEnterCode bool `json:"can_enter_code"`
	// LookAgain asks the network anew, and it is asking
	CanLookAgain bool `json:"can_look_again"`
	Looking      bool `json:"looking"`
	// how long after the entry it counts, 0 for at once
	CodeWaitHours int `json:"code_wait_hours"`
	// the code alone isn't enough: an admin has to approve the device too
	CodeNeedsAdmin bool `json:"code_needs_admin"`
	// grows when an entry was used up: the page empties its field then. A typing mistake uses none, and stays to be corrected
	CodesUsed int `json:"codes_used"`
	// when a code that was taken counts, 0 while that isn't known
	CodeAtMillis int64 `json:"code_at_millis"`
	// a time in the last whole day on which counts_by_holder's device can still let this one in: show its date alone
	CodeUntilMillis int64 `json:"code_until_millis"`
}

// What the core says now.
type sidecarWaitingRead struct {
	waiting      sidecar.SidecarWaiting
	safetyNumber string
	sidecarId    string
	hasOldDevice bool
}

// Where the page's calls go. Safe for concurrent use.
type sidecarWaitingSource interface {
	// from memory and the keychain
	read() (*sidecarWaitingRead, error)
	follow(ctx context.Context, changed func())
	askLog()
	// reads the log to its end once, whatever the follow does
	readLog(ctx context.Context) error
	// posts what this device signed and api hasn't answered for
	postAgain(ctx context.Context)
	// one try with the 12 words, which it doesn't keep
	enterCode(ctx context.Context, words *sidecarTeamSecret) (*sidecar.SidecarRecovery, error)
}

type sidecarWaitingState struct {
	offline bool
	// nil before the first answer that says anything
	read *sidecarWaitingRead

	trying  bool
	looking bool
	failure string
	// see SidecarWaitingSnapshot
	wordPosition int
	codesUsed    int
}

// The controller. Safe for concurrent use.
type SidecarWaitingViewController struct {
	*sidecarView[sidecarWaitingState]
	source   sidecarWaitingSource
	settings *sidecarWaitingSettings

	// the goroutine's own
	turns sidecarViewAsks
	looks sidecarViewAsks
	sends sidecarViewSends
}

type sidecarWaitingSettings struct {
	// How often a page that is shown asks the log.
	AskInterval time.Duration
	// How long one entry of the code goes on until the device has its keys, and how often it looks.
	TryTimeout  time.Duration
	TryInterval time.Duration
}

func defaultSidecarWaitingSettings() *sidecarWaitingSettings {
	return &sidecarWaitingSettings{AskInterval: 10 * time.Second, TryTimeout: time.Minute, TryInterval: 2 * time.Second}
}

func newSidecarWaitingViewController(ctx context.Context, source sidecarWaitingSource, member sidecarViewMember, settings *sidecarWaitingSettings) *SidecarWaitingViewController {
	self := &SidecarWaitingViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarWaitingState{}, sidecarViewHooks[sidecarWaitingState]{
		member: member,
		start: func() {
			followCtx, cancel := context.WithCancel(self.ctx)
			self.keep(newSub(cancel))
			self.source.follow(followCtx, func() { self.do(self.read) })
			self.read()
			self.ask()
		},
		stop: func() {
			// the look ended with the page
			self.change(func(state *sidecarWaitingState) { state.looking = false })
		},
	})
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarWaitingViewController) AddListener(listener SidecarWaitingViewListener) Sub {
	return self.listen(listener.WaitingChanged)
}

// Whether the phone has no network at all, as the OS says it.
func (self *SidecarWaitingViewController) SetOffline(offline bool) {
	self.do(func() {
		returned := self.current().offline && !offline
		self.change(func(state *sidecarWaitingState) { state.offline = offline })
		if returned {
			self.ask()
		}
	})
}

// Takes over what the core says. An answer that says nothing leaves what the page knew.
func (self *SidecarWaitingViewController) read() {
	if !self.checkMember() {
		return
	}
	read, err := self.source.read()
	if err != nil || read.waiting.State == sidecar.SidecarWaitUnknown {
		return
	}
	self.change(func(state *sidecarWaitingState) { state.read = read })
}

// Asks the log now, and again while the page is shown.
func (self *SidecarWaitingViewController) ask() {
	sent := self.current().codeId() == SidecarWaitingCodeSent
	self.source.askLog()
	sidecarViewAsk(self.sidecarView, &self.turns, func(ctx context.Context) (bool, error) {
		if sent {
			self.source.postAgain(ctx)
		}
		return true, sidecarViewWait(ctx, self.settings.AskInterval)
	}, func(bool, error) {
		self.read()
		self.ask()
	})
}

// Reads the network's log once and shows what it says, for a request that looks unanswered (SidecarWaitingCodeExpired).
func (self *SidecarWaitingViewController) LookAgain() {
	self.do(func() {
		if self.stopped || self.looks.asking() || !self.current().canLookAgain() {
			return
		}
		self.change(func(state *sidecarWaitingState) { state.looking, state.failure = true, "" })
		sidecarViewAsk(self.sidecarView, &self.looks, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.readLog(ctx)
		}, func(_ struct{}, err error) {
			self.read()
			self.change(func(state *sidecarWaitingState) {
				state.looking = false
				if err != nil {
					state.failure = SidecarWaitingErrorUnread
				}
			})
		})
	})
}

// Tries the 12 words the person typed, in any case and apart by any space. words is copied: clear it after the call.
func (self *SidecarWaitingViewController) EnterCode(words []byte) {
	secret := newSidecarTeamSecret(append([]byte{}, words...))
	self.do(func() {
		if self.stopped || !self.current().canEnterCode() {
			secret.clear()
			return
		}
		self.change(func(state *sidecarWaitingState) { state.trying, state.failure, state.wordPosition = true, "", 0 })
		// the page's end, which a send outlives
		context.AfterFunc(self.ctx, secret.clear)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
			defer secret.clear()
			return struct{}{}, self.try(ctx, secret)
		}, func(_ struct{}, err error) {
			secret.clear()
			self.change(func(state *sidecarWaitingState) {
				state.trying, state.failure = false, sidecarWaitingFailureOf(err)
				if wordError := (*sidecar.RecoveryCodeWordError)(nil); errors.As(err, &wordError) {
					state.wordPosition = wordError.Position
				}
				if state.failure != SidecarWaitingErrorWords && state.failure != SidecarWaitingErrorChecksum {
					state.codesUsed += 1
				}
			})
			self.read()
		})
	})
}

// EnterCode with the words as text, for ur.io's key origin, whose frame takes them: false at once where they are no
// recovery code, and nothing is tried then. What came of them is in the snapshot.
func (self *SidecarWaitingViewController) enterWords(words string) bool {
	code, err := sidecar.ParseRecoveryCode(words)
	if err != nil {
		return false
	}
	code.Erase()
	typed := []byte(words)
	defer clear(typed)
	self.EnterCode(typed)
	return true
}

// One entry of the code, until it waits for something else than the log or this device's keys, or the page closes. A call
// that is cut leaves nothing half done: the core keeps what it signed before it posts it.
func (self *SidecarWaitingViewController) try(ctx context.Context, secret *sidecarTeamSecret) error {
	ctx, cancel := context.WithTimeout(ctx, self.settings.TryTimeout)
	defer cancel()
	defer context.AfterFunc(self.ctx, cancel)()
	taken := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		recovery, err := self.source.enterCode(ctx, secret)
		switch {
		case taken && err != nil:
			// the page reads where the taken code stands
			return nil
		case err != nil:
			return err
		case recovery.Phase == sidecar.SidecarRecoveryPending && recovery.Proposal, recovery.Phase == sidecar.SidecarRecoveryAnchored:
			return nil
		}
		taken = true
		if err := sidecarViewWait(ctx, self.settings.TryInterval); err != nil {
			return nil
		}
	}
}

// The error's id, "" for none.
func sidecarWaitingFailureOf(err error) string {
	switch {
	case err == nil, errors.Is(err, sidecar.ErrSidecarRecoveryAdmitted), errors.Is(err, sidecar.ErrSidecarRecoveryStopped):
		// the page reads where the device stands
		return ""
	case errors.Is(err, sidecar.ErrSidecarRevoked):
		// as above
		return ""
	case errors.Is(err, sidecar.ErrRecoveryCodeWords):
		return SidecarWaitingErrorWords
	case errors.Is(err, sidecar.ErrRecoveryCodeChecksum):
		return SidecarWaitingErrorChecksum
	case errors.Is(err, sidecar.ErrSidecarRecoveryUnbound):
		return SidecarWaitingErrorNotActive
	case errors.Is(err, sidecar.ErrSidecarRecoveryOtherCode):
		return SidecarWaitingErrorOtherCode
	case errors.Is(err, sidecar.ErrSidecarRecoveryRefused), errors.Is(err, sidecar.ErrSidecarActRefused):
		return SidecarWaitingErrorRefused
	case errors.Is(err, sidecar.ErrSidecarRecoveryUnavailable), errors.Is(err, sidecar.ErrSidecarActNoAuthority),
		errors.Is(err, sidecar.ErrSidecarNoIdentity), errors.Is(err, sidecar.ErrSidecarClosed), errors.Is(err, errSidecarViewLeft):
		return SidecarWaitingErrorFailed
	}
	// the page can't say more, so the app's log does
	glog.Infof("[waiting]the code isn't through: %s", err)
	return SidecarWaitingErrorOffline
}

// Who lets the device in, "" while that isn't known.
func sidecarWaitingById(admission *sidecar.SidecarStartOverAdmission) string {
	if admission == nil {
		return ""
	}
	switch admission.By {
	case sidecar.SidecarAdmitterDevice:
		return SidecarWaitingByDevice
	case sidecar.SidecarAdmitterAdmin:
		return SidecarWaitingByAdmin
	case sidecar.SidecarAdmitterCode:
		return SidecarWaitingByCode
	case sidecar.SidecarAdmitterNobody:
		return SidecarWaitingByNobody
	}
	return ""
}

func (self *sidecarWaitingState) stateId() string {
	if self.read == nil {
		return SidecarWaitingReading
	}
	switch self.read.waiting.State {
	case sidecar.SidecarWaitNoFirstDevice:
		return SidecarWaitingNoFirstDevice
	case sidecar.SidecarWaitWaiting:
		return SidecarWaitingToBeLetIn
	case sidecar.SidecarWaitAdmitted:
		return SidecarWaitingLetIn
	case sidecar.SidecarWaitRevoked:
		return SidecarWaitingRemoved
	}
	return SidecarWaitingReading
}

func (self *sidecarWaitingState) codeId() string {
	if self.trying {
		return SidecarWaitingCodeTrying
	}
	if self.read == nil || self.read.waiting.Recovery == nil {
		return ""
	}
	recovery, admission := self.read.waiting.Recovery, self.read.waiting.Admission
	switch {
	case recovery.Phase == sidecar.SidecarRecoveryStopped:
		return SidecarWaitingCodeOtherNetwork
	case recovery.Ended == sidecar.SidecarRecoveryRemoved:
		return SidecarWaitingCodeRemoved
	case recovery.Phase == sidecar.SidecarRecoveryAdmitted, self.read.waiting.State == sidecar.SidecarWaitAdmitted:
		return SidecarWaitingCodeAgain
	case recovery.Ended == sidecar.SidecarRecoveryVetoed:
		return SidecarWaitingCodeStopped
	case recovery.Ended == sidecar.SidecarRecoveryExpired && admission != nil && 0 < admission.CodeWait:
		return SidecarWaitingCodeExpired
	case recovery.Ended != sidecar.SidecarRecoveryEndNone:
		return SidecarWaitingCodeEnded
	case recovery.NeedsSignature:
		return SidecarWaitingCodeSignature
	case recovery.ProposalKind == bridge.ProposalKind_PROPOSAL_KIND_RECOVERY_SCOPED:
		return SidecarWaitingCodeAdmin
	case recovery.ActivatesAfter.IsZero():
		return SidecarWaitingCodeSent
	}
	switch self.read.waiting.Activator {
	case sidecar.SidecarWaitActivatorServer:
		return SidecarWaitingCodeCounts
	case sidecar.SidecarWaitActivatorHolder:
		return SidecarWaitingCodeCountsByHolder
	}
	// who lets it in isn't known until the network's plan is
	return SidecarWaitingCodeSent
}

func (self *sidecarWaitingState) canLookAgain() bool {
	return self.codeId() == SidecarWaitingCodeExpired
}

func (self *sidecarWaitingState) canEnterCode() bool {
	switch self.codeId() {
	case SidecarWaitingCodeAgain:
		return true
	case "", SidecarWaitingCodeStopped, SidecarWaitingCodeEnded, SidecarWaitingCodeExpired:
		admission := (*sidecar.SidecarStartOverAdmission)(nil)
		if self.read != nil {
			admission = self.read.waiting.Admission
		}
		return admission != nil && (admission.Code || admission.CodeNeeded)
	}
	return false
}

// The snapshot now. The page has no list, so it is always whole.
func (self *SidecarWaitingViewController) GetSnapshot() *SidecarWaitingSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarWaitingSnapshot{
		Version:          version,
		StateId:          state.stateId(),
		CodeId:           state.codeId(),
		ErrorId:          state.failure,
		CodeWordPosition: state.wordPosition,
		Offline:          state.offline,
		CanEnterCode:     state.canEnterCode(),
		CanLookAgain:     state.canLookAgain(),
		Looking:          state.looking,
		CodesUsed:        state.codesUsed,
	}
	if snapshot.StateId != SidecarWaitingToBeLetIn {
		return snapshot
	}
	if snapshot.SafetyNumber = sidecarSafetyNumberLines(state.read.safetyNumber); snapshot.SafetyNumber != "" {
		snapshot.UrCommand = "ur approve device " + state.read.sidecarId
	}
	snapshot.HasOldDevice, snapshot.KeyRefused = state.read.hasOldDevice, state.read.waiting.KeyRefused
	snapshot.ById = sidecarWaitingById(state.read.waiting.Admission)
	if admission := state.read.waiting.Admission; admission != nil {
		snapshot.CodeWaitHours, snapshot.CodeNeedsAdmin = int(admission.CodeWait/time.Hour), admission.CodeNeeded
	}
	switch snapshot.CodeId {
	case SidecarWaitingCodeCountsByHolder:
		if ends := state.read.waiting.RequestEnds; !ends.IsZero() {
			// the day before the one it ends in is the last that is whole, in any time zone
			snapshot.CodeUntilMillis = ends.Add(-24 * time.Hour).UnixMilli()
		}
		fallthrough
	case SidecarWaitingCodeCounts:
		snapshot.CodeAtMillis = state.read.waiting.Recovery.ActivatesAfter.UnixMilli()
	}
	return snapshot
}

// The page's calls on this device's own core.
type sidecarWaitingCoreSource struct {
	owner *Sidecar
}

func (self *sidecarWaitingCoreSource) core() (*sidecar.Sidecar, error) {
	local, _ := self.owner.backends()
	if local == nil {
		return nil, sidecar.ErrSidecarClosed
	}
	return local, nil
}

func (self *sidecarWaitingCoreSource) read() (*sidecarWaitingRead, error) {
	local, err := self.core()
	if err != nil {
		return nil, err
	}
	read := &sidecarWaitingRead{waiting: local.Waiting()}
	if read.waiting.State == sidecar.SidecarWaitWaiting {
		// without a number there is nothing to compare, and the page says so
		read.safetyNumber, _ = local.SafetyNumber()
		read.hasOldDevice = sidecarKeepsOldDevice(local)
		if sidecarId := self.owner.GetSidecarId(); sidecarId != nil {
			read.sidecarId = sidecarId.String()
		}
	}
	return read, nil
}

func (self *sidecarWaitingCoreSource) follow(ctx context.Context, changed func()) {
	local, err := self.core()
	if err != nil {
		return
	}
	context.AfterFunc(ctx, local.AddEventCallback(func(event sidecar.SidecarEvent) {
		switch event.Kind {
		case sidecar.SidecarEventWaiting, sidecar.SidecarEventState, sidecar.SidecarEventNetworkStart:
			changed()
		}
	}))
}

func (self *sidecarWaitingCoreSource) askLog() {
	if local, err := self.core(); err == nil {
		local.AskNetworkLog()
	}
}

func (self *sidecarWaitingCoreSource) readLog(ctx context.Context) error {
	local, err := self.core()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarWaitingTryTimeout)
	defer cancel()
	return local.ReadNetworkLog(ctx)
}

func (self *sidecarWaitingCoreSource) postAgain(ctx context.Context) {
	local, err := self.core()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarWaitingTryTimeout)
	defer cancel()
	// the page reads what came of it, and its next ask tries again
	_ = local.PostPendingStatements(ctx)
}

func (self *sidecarWaitingCoreSource) enterCode(ctx context.Context, words *sidecarTeamSecret) (*sidecar.SidecarRecovery, error) {
	local, err := self.core()
	if err != nil {
		return nil, err
	}
	var code *sidecar.RecoveryCode
	words.use(func(value []byte) { code, err = sidecar.ParseRecoveryCodeBytes(value) })
	if err != nil {
		return nil, err
	}
	defer code.Erase()
	ctx, cancel := context.WithTimeout(ctx, sidecarWaitingTryTimeout)
	defer cancel()
	return local.RecoverWithCode(ctx, code, sidecar.SidecarActConfirmed)
}

// One call to the core, whose requests can hang.
const sidecarWaitingTryTimeout = 30 * time.Second
