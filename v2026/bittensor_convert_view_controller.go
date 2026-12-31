//go:build !ios_extension && !js

package sdk

// The convert screen in one view controller: the app draws its snapshot and calls its
// actions, and everything else is decided here and in bittensor_convert.go. What each
// state shows is in bittensor_convert_screen.go.
//
//   - Confirm sends the estimate the screen shows, once. It takes the screen off the form
//     before it returns, so a second tap finds nothing to confirm.
//   - What was sent is written down before it's sent (the store's pending_convert note),
//     and nothing is sent that couldn't be. So a conversion is found again after the app
//     was closed in between, and none is sent while one is out.
//   - A conversion that has begun goes on when the screen closes, and the next screen
//     finds it, in this process by the key's lock and in another by the note.
//   - The phrase is read for the one signature and dropped.

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Hears each change of the snapshot, with the snapshot.
type BittensorConvertListener interface {
	BittensorConvertChanged(snapshot *BittensorConvertSnapshot)
}

type bittensorConvertViewSettings struct {
	// after an edit, before the amount is estimated
	TypingPause time.Duration
	// the numbers on the form are read again this often
	Refresh time.Duration
	// after a read that failed, and the least time between two when the app asks
	Retry time.Duration
	// numbers that couldn't be read again for this long are gone
	KeepFor time.Duration
	// after the rest of the stake came to be sold too, before a tap agrees to it
	ConfirmPause time.Duration
	// a sent conversion this old whose result the chain no longer has is unknown
	UnknownAfter time.Duration

	EstimateTimeout time.Duration
	SubmitTimeout   time.Duration
	WaitTimeout     time.Duration
	// for one older than UnknownAfter
	OldWaitTimeout time.Duration
}

func defaultBittensorConvertViewSettings() *bittensorConvertViewSettings {
	return &bittensorConvertViewSettings{
		TypingPause:     300 * time.Millisecond,
		Refresh:         time.Minute,
		Retry:           15 * time.Second,
		KeepFor:         5 * time.Minute,
		ConfirmPause:    time.Second,
		UnknownAfter:    time.Hour,
		EstimateTimeout: bittensorConvertEstimateTimeout,
		SubmitTimeout:   bittensorConvertSubmitTimeout,
		WaitTimeout:     bittensorChainLandTimeout,
		OldWaitTimeout:  time.Minute,
	}
}

// The convert engine, as the controller uses it.
type bittensorConvertChain interface {
	Estimate(ctx context.Context, coldkeySs58 string, amountRao int64) *BittensorConvertEstimateResult
	Submit(ctx context.Context, mnemonic string, estimate *BittensorConvertEstimateResult, beforeSend func(submission *BittensorConvertSubmission) bool) *BittensorConvertSubmission
	Wait(ctx context.Context, submission *BittensorConvertSubmission) *BittensorConvertReceipt
}

type bittensorConvertSettingsChain struct {
	settings *SnChainSettings
}

func (self *bittensorConvertSettingsChain) Estimate(ctx context.Context, coldkeySs58 string, amountRao int64) *BittensorConvertEstimateResult {
	return bittensorConvertEstimateFor(ctx, self.settings, coldkeySs58, func(engine *bittensorChainEngine, coldkey [32]byte) *BittensorConvertEstimateResult {
		return engine.convertEstimate(ctx, coldkey, amountRao)
	})
}

func (self *bittensorConvertSettingsChain) Submit(ctx context.Context, mnemonic string, estimate *BittensorConvertEstimateResult, beforeSend func(submission *BittensorConvertSubmission) bool) *BittensorConvertSubmission {
	return bittensorConvertSubmitWith(ctx, self.settings, mnemonic, estimate, beforeSend)
}

func (self *bittensorConvertSettingsChain) Wait(ctx context.Context, submission *BittensorConvertSubmission) *BittensorConvertReceipt {
	return bittensorConvertWaitFor(ctx, self.settings, submission)
}

// The pending_convert note: a conversion that was signed, and may have been sent. Nothing
// in it is secret.
type bittensorConvertNote struct {
	TxHash       string `json:"tx_hash"`
	ColdkeySs58  string `json:"coldkey_ss58"`
	FirstBlock   int64  `json:"first_block"`
	LastBlock    int64  `json:"last_block"`
	SentAtMillis int64  `json:"sent_at_millis"`
}

func (self *bittensorConvertNote) submission() *BittensorConvertSubmission {
	return &BittensorConvertSubmission{TxHash: self.TxHash, ColdkeySs58: self.ColdkeySs58, FirstBlock: self.FirstBlock, LastBlock: self.LastBlock}
}

// The networks whose key signs a conversion right now, in this process. A second screen
// waits for it, since the note isn't there until it's signed.
var bittensorConvertSending = struct {
	stateLock sync.Mutex
	networks  map[string]chan struct{}
	// one change of a note at a time
	noteLock sync.Mutex
}{networks: map[string]chan struct{}{}}

// Closes when the conversion that is being signed for the network is, nil for none.
func bittensorConvertRunning(networkId string) <-chan struct{} {
	bittensorConvertSending.stateLock.Lock()
	defer bittensorConvertSending.stateLock.Unlock()
	if done, ok := bittensorConvertSending.networks[networkId]; ok {
		return done
	}
	return nil
}

// Takes the network's turn, or answers a channel that closes when the one who has it is
// done.
func bittensorConvertBegin(networkId string) (end func(), running <-chan struct{}) {
	bittensorConvertSending.stateLock.Lock()
	defer bittensorConvertSending.stateLock.Unlock()
	if done, ok := bittensorConvertSending.networks[networkId]; ok {
		return nil, done
	}
	done := make(chan struct{})
	bittensorConvertSending.networks[networkId] = done
	return func() {
		bittensorConvertSending.stateLock.Lock()
		defer bittensorConvertSending.stateLock.Unlock()
		delete(bittensorConvertSending.networks, networkId)
		close(done)
	}, nil
}

// What the controller's goroutine has to do.
type bittensorConvertWork struct {
	// what was confirmed and isn't sent, nil for nothing
	confirmed *BittensorConvertEstimateResult
	// what was sent and has no result yet
	sent *bittensorConvertNote
	// the key the form converts from
	address string

	amountRao int64
	// the text in the field is an amount, or empty
	amountOk bool
	// the amount is the most there is, also when that gets less
	useMax bool
	// a refusal that stays on the form until the amount is edited or confirmed again
	refused string
	// when the numbers were read, and when they're read next
	readAt   time.Time
	nextRead time.Time
	// ends the read that runs, for an amount that isn't in the field any more
	cancelRead context.CancelFunc
	// a tap before then doesn't agree to what the screen just came to say
	confirmFrom time.Time
}

// BittensorConvertViewController is the convert screen of one network's key on this
// device. Safe for concurrent use.
type BittensorConvertViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	settings *bittensorConvertViewSettings
	chain    bittensorConvertChain
	store    BittensorLocalKeyStore
	// the signed-in network
	session func() (connect.Id, bool)
	// the wall clock, with no monotonic reading
	now func() time.Time

	// the only network this is for, "" when nobody was signed in
	networkId string

	listeners    *connect.CallbackList[BittensorConvertListener]
	workMonitor  *connect.Monitor
	stateMonitor *connect.Monitor

	stateLock    sync.Mutex
	closed       bool
	onClose      func()
	stateVersion uint64
	state        bittensorConvertViewState
	work         bittensorConvertWork
}

// NewBittensorConvertViewController is the convert screen of the device's network. The
// app closes it with the screen, and it closes with the device.
func NewBittensorConvertViewController(device Device, store BittensorLocalKeyStore) *BittensorConvertViewController {
	self := NewBittensorConvertViewControllerForNetworkSpace(device.GetNetworkSpace(), store)
	closeWithDevice(device, self, func(onClose func()) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.onClose = onClose
	})
	return self
}

// NewBittensorConvertViewControllerForNetworkSpace is for an app whose device comes and
// goes with the tunnel. Converting needs none.
func NewBittensorConvertViewControllerForNetworkSpace(networkSpace *NetworkSpace, store BittensorLocalKeyStore) *BittensorConvertViewController {
	api := networkSpace.GetApi()
	self := newBittensorConvertViewController(
		&bittensorConvertSettingsChain{settings: networkSpaceSnChainSettings(networkSpace)},
		func() (connect.Id, bool) { return credentialNetworkId(api.GetByJwt()) },
		store,
		defaultBittensorConvertViewSettings(),
	)
	self.run()
	return self
}

// The controller without its goroutines.
func newBittensorConvertViewController(
	chain bittensorConvertChain,
	session func() (connect.Id, bool),
	store BittensorLocalKeyStore,
	settings *bittensorConvertViewSettings,
) *BittensorConvertViewController {
	if store == nil {
		store = bittensorLocalKeyNoStore{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	self := &BittensorConvertViewController{
		ctx:          ctx,
		cancel:       cancel,
		settings:     settings,
		chain:        chain,
		store:        store,
		session:      session,
		now:          func() time.Time { return time.Now().Round(0) },
		listeners:    connect.NewCallbackList[BittensorConvertListener](),
		workMonitor:  connect.NewMonitor(),
		stateMonitor: connect.NewMonitor(),
		state:        bittensorConvertViewState{screen: BittensorConvertScreenLoading},
		work:         bittensorConvertWork{amountOk: true},
	}
	if networkId, ok := session(); ok {
		self.networkId = networkId.String()
	}
	return self
}

func (self *BittensorConvertViewController) run() {
	go connect.HandleError(func() {
		runViewSteps(self.ctx, self.workMonitor, self.now, self.step)
		// it was confirmed, and the screen closed before the next step
		if confirmed := self.takeConfirmed(); confirmed != nil {
			self.submit(confirmed)
		}
	})
	go connect.HandleError(func() {
		runViewPublish(self.ctx, self.stateMonitor, self.versionedSnapshot, func(snapshot *BittensorConvertSnapshot) {
			for _, listener := range self.listeners.Get() {
				connect.HandleError(func() {
					listener.BittensorConvertChanged(snapshot)
				})
			}
		})
	})
}

// Start and Stop do nothing: it runs from when it opens until it closes.
func (self *BittensorConvertViewController) Start() {}

func (self *BittensorConvertViewController) Stop() {}

// Close ends it. A conversion that was confirmed is still sent, and the next controller
// finds what it did.
func (self *BittensorConvertViewController) Close() {
	var onClose func()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		onClose, self.onClose = self.onClose, nil
	}()
	self.cancel()
	if onClose != nil {
		onClose()
	}
}

func (self *BittensorConvertViewController) AddListener(listener BittensorConvertListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// GetSnapshot is the screen as it stands. Never nil, and it waits for nothing.
func (self *BittensorConvertViewController) GetSnapshot() *BittensorConvertSnapshot {
	snapshot, _ := self.versionedSnapshot()
	return snapshot
}

func (self *BittensorConvertViewController) versionedSnapshot() (*BittensorConvertSnapshot, uint64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return bittensorConvertSnapshotOf(&self.state, self.stateVersion), self.stateVersion
}

func (self *BittensorConvertViewController) changeWithLock(change func(state *bittensorConvertViewState)) {
	next := self.state
	change(&next)
	if reflect.DeepEqual(next, self.state) {
		return
	}
	self.state = next
	self.stateVersion += 1
	self.stateMonitor.NotifyAll()
}

// ---- the actions -------------------------------------------------------------

// SetAmount takes the field's text after each edit, as typed. The amount is estimated
// once the typing pauses. The text it was last given, or set itself, changes nothing.
func (self *BittensorConvertViewController) SetAmount(text string) {
	self.act(func() {
		if self.state.amountText == text {
			return
		}
		self.setAmountWithLock(text, false, self.settings.TypingPause)
	})
}

// UseMax sets the field to the most this key can convert.
func (self *BittensorConvertViewController) UseMax() {
	self.act(func() {
		if limits := self.state.limits; limits != nil && 0 < limits.MaxAmountRao {
			self.setAmountWithLock(bittensorConvertAmountText(limits.MaxAmountRao), true, 0)
		}
	})
}

// Confirm sends the conversion the form shows, while its Action is enabled. It does
// nothing on any other screen, so a second tap sends nothing.
func (self *BittensorConvertViewController) Confirm() {
	self.act(func() {
		estimate := self.state.estimate
		if estimate == nil || !estimate.CanConvert || self.now().Before(self.work.confirmFrom) {
			return
		}
		self.work.confirmed = estimate
		self.work.refused = ""
		self.cancelReadWithLock()
		self.changeWithLock(func(state *bittensorConvertViewState) {
			state.screen = BittensorConvertScreenSending
			state.errorCode, state.errorText = "", ""
		})
	})
}

// StartOver goes from a finished conversion, one that failed or one with an unknown
// result to an empty form.
func (self *BittensorConvertViewController) StartOver() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		switch self.state.screen {
		case BittensorConvertScreenDone, BittensorConvertScreenFailed, BittensorConvertScreenUnknown:
		default:
			return
		}
		self.work = bittensorConvertWork{amountOk: true}
		self.changeWithLock(func(state *bittensorConvertViewState) {
			*state = bittensorConvertViewState{
				screen:           BittensorConvertScreenLoading,
				hasKey:           state.hasKey,
				amountGeneration: state.amountGeneration + 1,
			}
		})
	}()
	self.workMonitor.NotifyAll()
}

// CheckNow reads again, unless that just happened. The app calls it when it comes to the
// foreground, and for the button of a screen that couldn't be read.
func (self *BittensorConvertViewController) CheckNow() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		now := self.now()
		switch self.state.screen {
		case BittensorConvertScreenUnavailable, BittensorConvertScreenNoKey:
			self.work.nextRead = time.Time{}
		case BittensorConvertScreenForm:
			if soon := self.work.readAt.Add(self.settings.Retry); now.Before(self.work.nextRead) && !now.Before(soon) {
				self.work.nextRead = now
			}
		}
	}()
	self.workMonitor.NotifyAll()
}

// An action of the form.
func (self *BittensorConvertViewController) act(action func()) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.closed && self.state.screen == BittensorConvertScreenForm {
			action()
		}
	}()
	self.workMonitor.NotifyAll()
}

func (self *BittensorConvertViewController) cancelReadWithLock() {
	if self.work.cancelRead != nil {
		self.work.cancelRead()
		self.work.cancelRead = nil
	}
}

// Puts the text in the field. One the controller set itself counts a generation, so the
// app shows it.
func (self *BittensorConvertViewController) setAmountWithLock(text string, useMax bool, pause time.Duration) {
	work := &self.work
	work.amountRao, work.amountOk = bittensorConvertParseAmount(text)
	work.useMax = useMax
	work.refused = ""
	work.confirmFrom = time.Time{}
	self.cancelReadWithLock()
	work.nextRead = self.now().Add(pause)
	self.changeWithLock(func(state *bittensorConvertViewState) {
		state.amountText = text
		if useMax {
			state.amountGeneration += 1
		}
		state.estimate = nil
		// a key that can convert nothing says so whatever the amount
		canConvert := state.limits != nil && 0 < state.limits.MaxAmountRao
		state.estimating = work.amountOk && 0 < work.amountRao && canConvert
		if canConvert {
			state.errorCode, state.errorText = self.formErrorWithLock(nil)
		}
	})
}

// ---- the one goroutine -------------------------------------------------------

// The one thing to do now. It answers when the next one is due.
func (self *BittensorConvertViewController) step() time.Time {
	if confirmed := self.takeConfirmed(); confirmed != nil {
		return self.submit(confirmed)
	}
	var sent *bittensorConvertNote
	var screen string
	var nextRead time.Time
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		sent = self.work.sent
		screen, nextRead = self.state.screen, self.work.nextRead
	}()
	if sent != nil {
		return self.wait(sent)
	}
	switch screen {
	case BittensorConvertScreenDone, BittensorConvertScreenFailed, BittensorConvertScreenUnknown:
		return time.Time{}
	}
	if self.now().Before(nextRead) {
		return nextRead
	}
	if !self.sessionHolds() {
		self.show(BittensorConvertScreenNoKey, "")
		return time.Time{}
	}
	if screen != BittensorConvertScreenForm {
		if next, ok := self.open(); !ok {
			return next
		}
	}
	return self.read()
}

func (self *BittensorConvertViewController) takeConfirmed() *BittensorConvertEstimateResult {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	confirmed := self.work.confirmed
	self.work.confirmed = nil
	return confirmed
}

// Whether the session is still the network's this was opened for.
func (self *BittensorConvertViewController) sessionHolds() bool {
	networkId, ok := self.session()
	return ok && self.networkId == networkId.String()
}

// Finds the key, and first what was sent before. True when there's a form to fill.
func (self *BittensorConvertViewController) open() (time.Time, bool) {
	if running := bittensorConvertRunning(self.networkId); running != nil {
		return self.waitForTurn(running), false
	}
	address := self.store.KeyAddress(self.networkId)
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		hasKey := address != "" && !bittensorLocalKeyStoreCannotSay(address)
		self.work.address = ""
		if hasKey {
			self.work.address = address
		}
		self.changeWithLock(func(state *bittensorConvertViewState) {
			state.hasKey = hasKey
		})
	}()
	note, known := self.readNote()
	switch {
	case !known && address == BittensorLocalKeyStoreAbsent:
		// no key was ever here to send with
		self.show(BittensorConvertScreenNoKey, "")
		return time.Time{}, false
	case !known || address == BittensorLocalKeyStoreUnavailable:
		return self.unavailable(bittensorConvertErrorStore), false
	case note != nil && note.TxHash == "":
		// something was sent, and what is lost
		self.clearNote(note)
		self.show(BittensorConvertScreenUnknown, BittensorConvertErrorOutcomeUnknown)
		return time.Time{}, false
	case note != nil:
		self.waitFor(note)
		return self.now(), false
	case address == "" || address == BittensorLocalKeyStoreAbsent:
		self.show(BittensorConvertScreenNoKey, "")
		return time.Time{}, false
	}
	return time.Time{}, true
}

// Another screen of this process is sending. Shows that until it's done, and looks
// again.
func (self *BittensorConvertViewController) waitForTurn(running <-chan struct{}) time.Time {
	self.show(BittensorConvertScreenSending, "")
	select {
	case <-running:
	case <-self.ctx.Done():
		return time.Time{}
	}
	return self.openAgain()
}

func (self *BittensorConvertViewController) openAgain() time.Time {
	self.show(BittensorConvertScreenLoading, "")
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.work.nextRead = time.Time{}
	return self.now()
}

func (self *BittensorConvertViewController) show(screen string, errorCode string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changeWithLock(func(state *bittensorConvertViewState) {
		state.screen = screen
		state.estimating = false
		state.errorCode, state.errorText = errorCode, ""
	})
}

func (self *BittensorConvertViewController) unavailable(errorCode string) time.Time {
	self.show(BittensorConvertScreenUnavailable, errorCode)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.work.nextRead = self.now().Add(self.settings.Retry)
	return self.work.nextRead
}

// Reads the numbers for the amount in the field.
func (self *BittensorConvertViewController) read() time.Time {
	ctx, cancel := context.WithTimeout(self.ctx, self.settings.EstimateTimeout)
	defer cancel()
	var address string
	var amountRao int64
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.work.cancelRead = cancel
		address = self.work.address
		if self.work.amountOk {
			amountRao = self.work.amountRao
		}
	}()
	result := self.chain.Estimate(ctx, address, amountRao)

	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	work := &self.work
	if work.cancelRead == nil || self.ctx.Err() != nil {
		// not the amount in the field any more
		return work.nextRead
	}
	work.cancelRead = nil
	now := self.now()
	if result.HotkeySs58 == "" {
		// nothing was read
		work.nextRead = now.Add(self.settings.Retry)
		screen := self.state.screen
		if screen != BittensorConvertScreenForm {
			screen = BittensorConvertScreenUnavailable
		}
		self.changeWithLock(func(state *bittensorConvertViewState) {
			state.screen = screen
			state.estimating = false
			if state.estimate == nil || self.settings.KeepFor <= now.Sub(work.readAt) {
				state.estimate = nil
				state.errorCode, state.errorText = self.formErrorWithLock(result)
			}
		})
		return work.nextRead
	}

	work.readAt = now
	work.nextRead = now.Add(self.settings.Refresh)
	if work.useMax && 0 < result.MaxAmountRao && result.MaxAmountRao < amountRao {
		// the most there is got less
		self.setAmountWithLock(bittensorConvertAmountText(result.MaxAmountRao), true, 0)
		result.AmountRao, result.CanConvert, result.Error = 0, false, nil
	}
	if shown := self.state.estimate; shown != nil && shown.RemainderSweptAlphaRao == 0 && 0 < result.RemainderSweptAlphaRao {
		work.confirmFrom = now.Add(self.settings.ConfirmPause)
	}
	self.changeWithLock(func(state *bittensorConvertViewState) {
		state.screen = BittensorConvertScreenForm
		state.limits = result
		if work.useMax && result.AmountRao == 0 {
			// the smaller amount is estimated next
			return
		}
		state.estimating = false
		state.estimate = nil
		if result.CanConvert {
			state.estimate = result
		}
		state.errorCode, state.errorText = self.formErrorWithLock(result)
	})
	return work.nextRead
}

// What the form says is wrong, from the newest read, nil for none of this amount.
func (self *BittensorConvertViewController) formErrorWithLock(result *BittensorConvertEstimateResult) (string, string) {
	switch {
	case result != nil && result.Error != nil && result.HotkeySs58 != "" && result.MaxAmountRao == 0:
		// whatever the amount
		return result.Error.Code, ""
	case !self.work.amountOk:
		return bittensorConvertErrorNotAnAmount, ""
	case result != nil && result.Error != nil:
		return result.Error.Code, bittensorConvertErrorAmount(result)
	}
	return self.work.refused, ""
}

// The amount the refusal names, "" when it names none.
func bittensorConvertErrorAmount(result *BittensorConvertEstimateResult) string {
	// what FormatAlpha shows, so that typing the amount it says is enough, or fits
	const step = SnRaoPerAlpha / 10_000
	switch result.Error.Code {
	case BittensorConvertErrorAmountTooLow:
		least := max(result.MinAmountRao, result.AmountRao+1)
		if step <= least {
			least = (least + step - 1) / step * step
		}
		return FormatAlpha(least)
	case BittensorConvertErrorAmountTooHigh:
		most := result.MaxAmountRao
		if step <= most {
			most = most / step * step
		}
		return FormatAlpha(most)
	}
	return ""
}

// The refusals the form explains, with numbers that have changed.
func bittensorConvertStaysOnForm(code string) bool {
	switch code {
	case BittensorConvertErrorPriceMoved, BittensorConvertErrorPriceImpact,
		BittensorConvertErrorAmountTooLow, BittensorConvertErrorAmountTooHigh,
		BittensorConvertErrorBalanceTooLow, BittensorConvertErrorNothingToConvert:
		return true
	}
	return false
}

// Sends what was confirmed, unless something is out already. It isn't ended by Close.
func (self *BittensorConvertViewController) submit(estimate *BittensorConvertEstimateResult) time.Time {
	end, running := bittensorConvertBegin(self.networkId)
	if running != nil {
		return self.waitForTurn(running)
	}
	defer end()
	if !self.sessionHolds() {
		self.show(BittensorConvertScreenNoKey, "")
		return time.Time{}
	}
	note, known := self.readNote()
	switch {
	case !known:
		self.show(BittensorConvertScreenFailed, bittensorConvertErrorStore)
		return time.Time{}
	case note != nil:
		// another screen sent one, and waits for it
		return self.openAgain()
	}
	phrase := self.store.KeyPhrase(self.networkId)
	switch phrase {
	case "", BittensorLocalKeyStoreAbsent:
		self.show(BittensorConvertScreenNoKey, "")
		return time.Time{}
	case BittensorLocalKeyStoreUnavailable:
		self.show(BittensorConvertScreenFailed, bittensorConvertErrorStore)
		return time.Time{}
	}

	ctx, cancel := context.WithTimeout(context.Background(), self.settings.SubmitTimeout)
	defer cancel()
	var kept *bittensorConvertNote
	submission := self.chain.Submit(ctx, phrase, estimate, func(submission *BittensorConvertSubmission) bool {
		if !self.sessionHolds() {
			return false
		}
		kept = &bittensorConvertNote{
			TxHash:       submission.TxHash,
			ColdkeySs58:  submission.ColdkeySs58,
			FirstBlock:   submission.FirstBlock,
			LastBlock:    submission.LastBlock,
			SentAtMillis: self.now().UnixMilli(),
		}
		return self.writeNote(kept)
	})
	if submission.TxHash != "" && kept != nil {
		// sent, or it may have been, and waiting tells
		self.waitFor(kept)
		return self.now()
	}
	if kept != nil {
		// nothing was sent, and only this one had the turn to write a note. A write that
		// failed is written over too
		self.dropNote()
	}
	code := BittensorConvertErrorRefused
	if submission.Error != nil {
		code = submission.Error.Code
	}
	if !bittensorConvertStaysOnForm(code) {
		self.show(BittensorConvertScreenFailed, code)
		return time.Time{}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.work.refused = code
	self.work.nextRead = time.Time{}
	self.changeWithLock(func(state *bittensorConvertViewState) {
		state.screen = BittensorConvertScreenForm
		state.estimate = nil
		state.estimating = true
		state.errorCode, state.errorText = self.formErrorWithLock(nil)
	})
	return self.now()
}

func (self *BittensorConvertViewController) waitFor(note *bittensorConvertNote) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.work.sent = note
	self.changeWithLock(func(state *bittensorConvertViewState) {
		state.screen = BittensorConvertScreenWaiting
		state.estimate, state.estimating = nil, false
		state.errorCode, state.errorText = "", ""
		state.transactionHash = note.TxHash
	})
}

// Waits for what was sent. The note stays until there's a result.
func (self *BittensorConvertViewController) wait(note *bittensorConvertNote) time.Time {
	old := self.settings.UnknownAfter <= self.now().Sub(time.UnixMilli(note.SentAtMillis))
	timeout := self.settings.WaitTimeout
	if old {
		timeout = self.settings.OldWaitTimeout
	}
	ctx, cancel := context.WithTimeout(self.ctx, timeout)
	defer cancel()
	receipt := self.chain.Wait(ctx, note.submission())
	if self.ctx.Err() != nil {
		return time.Time{}
	}
	screen, code := BittensorConvertScreenDone, ""
	if receipt.Error != nil {
		code = receipt.Error.Code
		switch {
		case 0 < receipt.BlockNumber || code == BittensorConvertErrorExpired:
			screen = BittensorConvertScreenFailed
		case code == BittensorConvertErrorRefused || code == BittensorConvertErrorOutcomeUnknown && ctx.Err() == nil:
			// the note can't be waited for, or the chain says it landed and not what it did
			screen = BittensorConvertScreenUnknown
		case old && self.chainAnswers(note.ColdkeySs58):
			// the chain keeps what a block did for about an hour
			screen = BittensorConvertScreenUnknown
		default:
			return self.now().Add(self.settings.Retry)
		}
		if screen == BittensorConvertScreenUnknown {
			code = BittensorConvertErrorOutcomeUnknown
		}
	}
	self.clearNote(note)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.work.sent = nil
	self.changeWithLock(func(state *bittensorConvertViewState) {
		state.screen = screen
		state.receipt = receipt
		state.errorCode, state.errorText = code, ""
	})
	return time.Time{}
}

func (self *BittensorConvertViewController) chainAnswers(address string) bool {
	ctx, cancel := context.WithTimeout(self.ctx, self.settings.EstimateTimeout)
	defer cancel()
	return self.chain.Estimate(ctx, address, 0).HotkeySs58 != ""
}

// ---- the note ----------------------------------------------------------------

// The note, nil for none, and false when the store can't say. One that can't be read as a
// note has no TxHash.
func (self *BittensorConvertViewController) readNote() (*bittensorConvertNote, bool) {
	text := self.store.ReadNote(self.networkId, bittensorLocalKeyNotePendingConvert)
	if text == "" {
		return nil, true
	}
	if bittensorLocalKeyStoreCannotSay(text) {
		return nil, false
	}
	note := &bittensorConvertNote{}
	if err := json.Unmarshal([]byte(text), note); err != nil {
		return &bittensorConvertNote{}, true
	}
	return note, true
}

// Writes the note, and says whether it's really there.
func (self *BittensorConvertViewController) writeNote(note *bittensorConvertNote) bool {
	encoded, err := json.Marshal(note)
	if err != nil {
		return false
	}
	bittensorConvertSending.noteLock.Lock()
	defer bittensorConvertSending.noteLock.Unlock()
	self.store.WriteNote(self.networkId, bittensorLocalKeyNotePendingConvert, string(encoded))
	return self.store.ReadNote(self.networkId, bittensorLocalKeyNotePendingConvert) == string(encoded)
}

func (self *BittensorConvertViewController) dropNote() {
	bittensorConvertSending.noteLock.Lock()
	defer bittensorConvertSending.noteLock.Unlock()
	self.store.WriteNote(self.networkId, bittensorLocalKeyNotePendingConvert, "")
}

// Removes the note, unless another conversion's is there by now.
func (self *BittensorConvertViewController) clearNote(note *bittensorConvertNote) {
	bittensorConvertSending.noteLock.Lock()
	defer bittensorConvertSending.noteLock.Unlock()
	if current, known := self.readNote(); !known || current != nil && current.TxHash != note.TxHash {
		return
	}
	self.store.WriteNote(self.networkId, bittensorLocalKeyNotePendingConvert, "")
}
