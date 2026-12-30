//go:build !ios_extension && !js

package sdk

// The Top 200 spot in one view controller: the app draws its snapshot and calls its
// actions, and everything else is decided here. What each state shows is in
// sn_fleet_claim_screen.go.
//
//   - It is opened once for a signed-in device and runs until it closes, not with a
//     screen: a claimed spot is renewed, and this device's own binding is signed,
//     while the app is open.
//   - It spends only after a tap. A look it makes by itself is SnFleetClaim's Advance,
//     which does the free steps and finishes a first claim that was tapped. A lost
//     spot, a new payout key and a sale of all the SN25α each take a tap on a screen
//     that says what it costs, and that tap allows no more than that.
//   - The actions return at once. Busy is set before they do, so a second tap finds
//     it and does nothing.
//   - With no spot key on this device and no screen showing, it asks nothing.
//
// Two goroutines work, each through a step a test calls itself with its own clock: the
// claim's, which can wait minutes for a transaction, and this device's, so that leaving
// a spot never waits for one. A third tells the listeners.

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect/v2026"
)

const (
	// this device's pins and signed bindings (SnFleetDeviceStore), in the app's local
	// state directory. Nothing in either file is secret
	snFleetDeviceFileName = ".sn_fleet_device"
	// what the controller keeps between runs (snFleetClaimViewNote)
	snFleetClaimViewFileName = ".sn_fleet_view"

	// the server's other processes learn of an authorization within a minute, and count
	// a device that asks after that
	snFleetClaimDeviceAfterTap = 2 * time.Minute
)

// Hears each change of the snapshot, with the snapshot.
type SnFleetClaimListener interface {
	SnFleetClaimChanged(snapshot *SnFleetClaimSnapshot)
}

// One text in the app's local state directory.
type snFleetFile struct {
	dir  string
	name string
}

// The text, "" when none was ever saved. A read that fails answers a text that isn't a
// state, so it isn't taken for a new device.
func (self *snFleetFile) load() string {
	if self.dir == "" {
		return "no directory"
	}
	content, err := os.ReadFile(filepath.Join(self.dir, self.name))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return ""
	case err != nil || len(content) == 0:
		return "unreadable"
	}
	return string(content)
}

func (self *snFleetFile) save(text string) bool {
	return self.dir != "" && writeCryptoInvoiceFile(self.dir, self.name, []byte(text)) == nil
}

func (self *snFleetFile) LoadSnFleetDeviceState() string {
	return self.load()
}

func (self *snFleetFile) SaveSnFleetDeviceState(stateJson string) bool {
	return self.save(stateJson)
}

// What the controller keeps between runs.
type snFleetClaimViewNote struct {
	NetworkId string `json:"network_id"`
	// the client the device's part is about
	ClientId string `json:"client_id,omitempty"`
	// the server took this device's leave, and the first epoch it is back in the pool, 0
	// when it was never in the spot
	LeaveAccepted bool  `json:"leave_accepted,omitempty"`
	LeaveEpoch    int64 `json:"leave_epoch,omitempty"`
	// a key this device trusted changed
	Stopped bool `json:"stopped,omitempty"`
	// a tap for a lost spot that waits to register stands until then, unix milliseconds
	ClaimAgainUntilMillis int64 `json:"claim_again_until_millis,omitempty"`
}

func (self *snFleetClaimViewNote) setClient(clientId string) {
	if self.ClientId != clientId {
		self.ClientId = clientId
		self.LeaveAccepted, self.LeaveEpoch, self.Stopped = false, 0, false
	}
}

// A tap, or a wallet's signature after one.
type snFleetClaimTap struct {
	signature string
	// the SN25α the screen said a sale of everything takes
	convertAllRao int64
}

// What the claim's goroutine has to do.
type snFleetClaimViewWork struct {
	visible bool
	// what was tapped and isn't started, nil for nothing
	tap *snFleetClaimTap
	// look now, not at nextLook
	look bool
	// the last tap, while it hasn't got anywhere, and until when it is tried again by
	// itself
	lastTap  *snFleetClaimTap
	tapUntil time.Time
	// when the button last came to cost something else
	tapChangedAt time.Time
	// a tap for a lost spot stands until then
	claimAgainUntil time.Time
	// a wallet has WalletMessage to sign
	walletSigns bool

	lastLook   time.Time
	lastFailed bool
	// zero for now, once there's something to look after
	nextLook time.Time
	// how many passes in a row reached nothing, and how many ended where the last did
	failures  int
	same      int
	stage     string
	tapReason string
	// when the claim on the screen was read, and whether the pass that runs changed it
	shownAt    time.Time
	progressed bool
}

// A device to sign with and to leave with. Asking a device whose engine is in the tunnel
// extension is a call to another process, listening included, so only the device's
// goroutine does either, and no action of the app waits for one.
type snFleetClaimViewDevice struct {
	fleet     *SnFleetDevice
	providing func() bool
	// tells the device's goroutine when providing starts or stops
	listen func() Sub
	sub    Sub
}

// What the device's goroutine has to do, and what it last read.
type snFleetDeviceViewWork struct {
	device *snFleetClaimViewDevice
	// asked for
	leave  bool
	rejoin bool

	// from the device's own state, once read
	read       bool
	left       bool
	signed     bool
	signedFrom int64
	signedTo   int64
	// the device's binding on chain, nil before it was read
	binding *snFleetDeviceBinding

	lastCheck   time.Time
	nextCheck   time.Time
	nextLeave   time.Time
	nextBinding time.Time

	// from the claim
	currentEpoch   int64
	nextEpochStart time.Time
}

// SnFleetClaimViewController is the Top 200 spot of one signed-in network on this
// device. Safe for concurrent use.
type SnFleetClaimViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	settings *snFleetClaimViewSettings
	claim    *SnFleetClaim
	// the session can act for the whole network
	owner       func() bool
	noteFile    *snFleetFile
	deviceStore SnFleetDeviceStore
	// the wall clock, with no monotonic reading
	now func() time.Time
	// [0, n)
	random func(n int64) int64

	listeners     *connect.CallbackList[SnFleetClaimListener]
	claimMonitor  *connect.Monitor
	deviceMonitor *connect.Monitor
	stateMonitor  *connect.Monitor

	// one save at a time, each of the newest note
	noteLock sync.Mutex
	// the last save failed, so the file holds an older one
	noteUnsaved atomic.Bool

	stateLock sync.Mutex
	closed    bool
	onClose   func()
	// the only network this is for, nil until there's a session
	networkId    *connect.Id
	stateVersion uint64
	state        snFleetClaimViewState
	work         snFleetClaimViewWork
	deviceWork   snFleetDeviceViewWork
	// what it no longer listens to, once the device's goroutine gets to it
	formerDevices []*snFleetClaimViewDevice
	note          snFleetClaimViewNote
}

// NewSnFleetClaimViewController is the spot of the device's network. The app keeps it
// while it has the device, and it closes with the device.
func NewSnFleetClaimViewController(device Device, store SnFleetClaimStore) *SnFleetClaimViewController {
	self := NewSnFleetClaimViewControllerForNetworkSpace(device.GetNetworkSpace(), store)
	self.SetDevice(device)
	closeWithDevice(device, self, func(onClose func()) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.onClose = onClose
	})
	return self
}

// NewSnFleetClaimViewControllerForNetworkSpace is for an app whose device comes and goes
// with the tunnel: SetDevice and ClearDevice say when, and the app closes it at sign-out.
func NewSnFleetClaimViewControllerForNetworkSpace(networkSpace *NetworkSpace, store SnFleetClaimStore) *SnFleetClaimViewController {
	api := networkSpace.GetApi()
	dir := networkSpaceLocalStorageDir(networkSpace)
	self := newSnFleetClaimViewController(
		NewSnFleetClaim(api, networkSpaceSnChainSettings(networkSpace), store),
		api.HasNetworkCredential,
		&snFleetFile{dir: dir, name: snFleetClaimViewFileName},
		&snFleetFile{dir: dir, name: snFleetDeviceFileName},
		defaultSnFleetClaimViewSettings(),
	)
	self.run()
	return self
}

// The controller without its goroutines.
func newSnFleetClaimViewController(
	claim *SnFleetClaim,
	owner func() bool,
	noteFile *snFleetFile,
	deviceStore SnFleetDeviceStore,
	settings *snFleetClaimViewSettings,
) *SnFleetClaimViewController {
	ctx, cancel := context.WithCancel(context.Background())
	self := &SnFleetClaimViewController{
		ctx:           ctx,
		cancel:        cancel,
		settings:      settings,
		claim:         claim,
		owner:         owner,
		noteFile:      noteFile,
		deviceStore:   deviceStore,
		now:           func() time.Time { return time.Now().Round(0) },
		random:        rand.Int64N,
		listeners:     connect.NewCallbackList[SnFleetClaimListener](),
		claimMonitor:  connect.NewMonitor(),
		deviceMonitor: connect.NewMonitor(),
		stateMonitor:  connect.NewMonitor(),
	}
	claim.progress = self.progressed
	self.pinNetwork()
	return self
}

func (self *SnFleetClaimViewController) run() {
	go connect.HandleError(func() {
		runViewSteps(self.ctx, self.claimMonitor, self.now, self.claimStep)
	})
	go connect.HandleError(func() {
		runViewSteps(self.ctx, self.deviceMonitor, self.now, self.deviceStep)
		self.releaseDevices()
	})
	go connect.HandleError(func() {
		runViewPublish(self.ctx, self.stateMonitor, self.versionedSnapshot, func(snapshot *SnFleetClaimSnapshot) {
			for _, listener := range self.listeners.Get() {
				connect.HandleError(func() {
					listener.SnFleetClaimChanged(snapshot)
				})
			}
		})
	})
}

func (self *SnFleetClaimViewController) versionedSnapshot() (*SnFleetClaimSnapshot, uint64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return snFleetClaimSnapshotOf(&self.state, self.stateVersion), self.stateVersion
}

// Start and Stop do nothing: it runs from when it opens until it closes.
func (self *SnFleetClaimViewController) Start() {}

func (self *SnFleetClaimViewController) Stop() {}

// Close ends it. A transaction that was sent lands or not by itself, and the next
// controller finds what it did.
func (self *SnFleetClaimViewController) Close() {
	var onClose func()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		onClose, self.onClose = self.onClose, nil
		self.formerDeviceWithLock()
	}()
	self.cancel()
	if onClose != nil {
		onClose()
	}
}

func (self *SnFleetClaimViewController) AddListener(listener SnFleetClaimListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// GetSnapshot is the spot as it stands. Never nil, and it waits for nothing.
func (self *SnFleetClaimViewController) GetSnapshot() *SnFleetClaimSnapshot {
	snapshot, _ := self.versionedSnapshot()
	return snapshot
}

// SetDevice gives the controller the device to sign and leave with, as when the tunnel
// comes up. It replaces an earlier one.
func (self *SnFleetClaimViewController) SetDevice(device Device) {
	var fleet *SnFleetDevice
	switch v := device.(type) {
	case *DeviceLocal:
		fleet = NewSnFleetDeviceForLocal(v.GetApi(), v, self.deviceStore)
	case *DeviceRemote:
		fleet = NewSnFleetDeviceForRemote(v.GetApi(), v, self.deviceStore)
	default:
		return
	}
	self.setDevice(&snFleetClaimViewDevice{
		fleet:     fleet,
		providing: device.GetProvideEnabled,
		listen: func() Sub {
			return device.AddProvideChangeListener(&snFleetClaimProvideListener{monitor: self.deviceMonitor})
		},
	})
}

// ClearDevice takes the device away, as when the tunnel goes down. The claim goes on,
// also a step that is running.
func (self *SnFleetClaimViewController) ClearDevice() {
	self.setDevice(nil)
}

func (self *SnFleetClaimViewController) setDevice(device *snFleetClaimViewDevice) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return
		}
		// with no device, what was last read stays on the screen
		self.formerDeviceWithLock()
		if device != nil {
			self.deviceWork = snFleetDeviceViewWork{
				device:         device,
				currentEpoch:   self.deviceWork.currentEpoch,
				nextEpochStart: self.deviceWork.nextEpochStart,
			}
			self.note.setClient(device.fleet.clientId.String())
		}
		self.changeWithLock(func(state *snFleetClaimViewState) {
			state.device.attached = device != nil
			state.device.busy = false
		})
	}()
	self.deviceMonitor.NotifyAll()
}

func (self *SnFleetClaimViewController) formerDeviceWithLock() {
	if self.deviceWork.device != nil {
		self.formerDevices = append(self.formerDevices, self.deviceWork.device)
		self.deviceWork.device = nil
	}
}

// Stops listening to the devices that were taken away. On the device's goroutine.
func (self *SnFleetClaimViewController) releaseDevices() {
	former := func() []*snFleetClaimViewDevice {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		former := self.formerDevices
		self.formerDevices = nil
		return former
	}()
	for _, device := range former {
		if device.sub != nil {
			device.sub.Close()
			device.sub = nil
		}
	}
}

type snFleetClaimProvideListener struct {
	monitor *connect.Monitor
}

func (self *snFleetClaimProvideListener) ProvideChanged(bool) {
	self.monitor.NotifyAll()
}

// SetScreenVisible says whether anything that draws the snapshot is on screen. What is
// watched is looked at more often, and what isn't, on a device with no spot key, not at
// all.
func (self *SnFleetClaimViewController) SetScreenVisible(visible bool) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.work.visible == visible {
			return
		}
		self.work.visible = visible
		if !visible {
			return
		}
		self.askLookWithLock(false)
		if soon := self.work.lastLook.Add(self.settings.VisibleLook); !self.holdsForWalletWithLock() && soon.Before(self.work.nextLook) {
			self.work.nextLook = soon
		}
	}()
	self.claimMonitor.NotifyAll()
	self.deviceMonitor.NotifyAll()
}

// CheckNow looks at the claim again, unless that just happened. The app calls it when it
// comes to the foreground.
func (self *SnFleetClaimViewController) CheckNow() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.askLookWithLock(false)
	}()
	self.claimMonitor.NotifyAll()
	self.deviceMonitor.NotifyAll()
}

// While a wallet has the message to sign, a look by itself would take the message off the
// screen the person comes back to.
func (self *SnFleetClaimViewController) holdsForWalletWithLock() bool {
	return self.state.claim.Stage == SnFleetClaimStageNeedsWalletAuthorization && self.now().Before(self.work.nextLook)
}

// Asks for a look. Unless something changed that it is about, not when the last one was a
// moment ago.
func (self *SnFleetClaimViewController) askLookWithLock(changed bool) {
	gap := self.settings.LookGap
	if self.work.lastFailed {
		gap = self.settings.FailedLookGap
	}
	recent := !self.work.lastLook.IsZero() && self.now().Sub(self.work.lastLook) < gap
	if self.holdsForWalletWithLock() || recent && !changed {
		return
	}
	self.work.look = true
}

// Tap is the one tap: the screen's button while its Action is SnFleetClaimActionTap. It
// allows what that screen says and nothing more, and does nothing on any other screen,
// while a tap is worked on, or in the moment after the button came to cost something else.
func (self *SnFleetClaimViewController) Tap() {
	saveNote := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || self.state.busy || snFleetClaimScreenRowOf(&self.state).action != SnFleetClaimActionTap {
			return
		}
		now := self.now()
		claim := &self.state.claim
		switch {
		case claim.Stage == SnFleetClaimStageNeedsTap:
			if now.Sub(self.work.tapChangedAt) < self.settings.TapPause {
				return
			}
			tap := &snFleetClaimTap{}
			switch claim.TapReason {
			case SnFleetClaimTapReasonAgain:
				self.work.claimAgainUntil = now.Add(self.settings.ClaimAgainFor)
				self.note.ClaimAgainUntilMillis = self.work.claimAgainUntil.UnixMilli()
				saveNote = true
			case SnFleetClaimTapReasonConvertAll:
				tap.convertAllRao = claim.ConvertAllAlphaRao
			}
			self.work.tap = tap
		case self.work.lastTap != nil:
			// trying again is what was tapped before
			self.work.tap = self.work.lastTap
		default:
			// nothing was tapped, so trying again looks again
			self.work.look = true
		}
		self.changeWithLock(func(state *snFleetClaimViewState) {
			state.busy = true
		})
	}()
	if saveNote {
		self.saveNote()
	}
	self.claimMonitor.NotifyAll()
}

// SubmitWalletSignature takes the wallet's signature over WalletMessage and goes on. It
// does nothing when no message was given to sign, or while a tap is worked on.
func (self *SnFleetClaimViewController) SubmitWalletSignature(signature string) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		signature = strings.TrimSpace(signature)
		if self.closed || self.state.busy || !self.work.walletSigns || signature == "" {
			return
		}
		self.work.tap = &snFleetClaimTap{signature: signature}
		self.changeWithLock(func(state *snFleetClaimViewState) {
			state.busy = true
		})
	}()
	self.claimMonitor.NotifyAll()
}

// Leave takes this device out of the spot, after the app's confirmation. It stops
// signing at once, whether or not the rest can be done now.
func (self *SnFleetClaimViewController) Leave() {
	self.askDevice(SnFleetClaimDeviceActionLeave, func(work *snFleetDeviceViewWork) { work.leave = true })
}

// Rejoin lets this device sign again, after it left or a key it trusted changed.
func (self *SnFleetClaimViewController) Rejoin() {
	self.askDevice(SnFleetClaimDeviceActionRejoin, func(work *snFleetDeviceViewWork) { work.rejoin = true })
}

func (self *SnFleetClaimViewController) askDevice(action string, ask func(work *snFleetDeviceViewWork)) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || self.state.device.busy || snFleetClaimSnapshotOf(&self.state, 0).DeviceAction != action {
			return
		}
		ask(&self.deviceWork)
		self.changeWithLock(func(state *snFleetClaimViewState) {
			state.device.busy = true
		})
	}()
	self.deviceMonitor.NotifyAll()
}

// ---- the goroutines ----------------------------------------------------------

func (self *SnFleetClaimViewController) changeWithLock(change func(state *snFleetClaimViewState)) {
	next := self.state
	change(&next)
	if reflect.DeepEqual(next, self.state) {
		return
	}
	self.state = next
	self.stateVersion += 1
	self.stateMonitor.NotifyAll()
}

// Takes the session's network as the one this is for, once there is a session, and says
// whether the session is still that network's.
func (self *SnFleetClaimViewController) pinNetwork() bool {
	current, ok := self.claim.sessionNetworkId()
	if !ok {
		return false
	}
	pinned := func() *connect.Id {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.networkId
	}()
	if pinned != nil {
		return *pinned == current
	}
	note := self.loadNote(current)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.networkId != nil {
		return *self.networkId == current
	}
	self.networkId = &current
	self.note = note
	if device := self.deviceWork.device; device != nil {
		self.note.setClient(device.fleet.clientId.String())
	}
	if 0 < note.ClaimAgainUntilMillis {
		self.work.claimAgainUntil = time.UnixMilli(note.ClaimAgainUntilMillis)
	}
	return true
}

// ---- the claim ---------------------------------------------------------------

// Whether this device holds the network's spot key. A store that can't say might.
func (self *SnFleetClaimViewController) hasSpotKey() bool {
	networkId, ok := self.claim.sessionNetworkId()
	if !ok {
		return false
	}
	switch self.claim.store.LoadSnFleetHotkeySeed(networkId.String()) {
	case "", BittensorLocalKeyStoreAbsent:
		return false
	}
	return true
}

// The claim's one pass, when one is due. It answers when the next one is.
func (self *SnFleetClaimViewController) claimStep() time.Time {
	self.pinNetwork()
	if self.noteUnsaved.Load() {
		self.saveNote()
	}
	hasSpotKey := self.hasSpotKey()
	owner := self.owner()
	now := self.now()

	var pass *snFleetClaimPass
	next := func() time.Time {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		work := &self.work
		switch {
		case self.closed:
			return time.Time{}
		case work.tap == nil && !work.look && now.Before(work.nextLook):
			return work.nextLook
		case !self.state.busy && !hasSpotKey && !work.visible:
			// nothing here to look after, and nobody watching. The next screen looks at once
			work.look = false
			work.nextLook = time.Time{}
			self.changeWithLock(func(state *snFleetClaimViewState) {
				state.nextLookAtMillis = 0
			})
			return time.Time{}
		}
		claimsAgain := now.Before(work.claimAgainUntil)
		tap := work.tap
		work.tap, work.look = nil, false
		if tap != nil {
			work.tapUntil = now.Add(self.settings.TapFor)
		} else if work.lastFailed && now.Before(work.tapUntil) {
			// what stopped the tap was a failure to reach something
			tap = work.lastTap
		}
		switch {
		case tap != nil:
			pass = &snFleetClaimPass{mode: snFleetClaimModeTap, walletSignature: tap.signature, convertAllRao: tap.convertAllRao, firstOnly: !claimsAgain}
		case !owner:
			pass = &snFleetClaimPass{mode: snFleetClaimModeRefresh}
		case claimsAgain:
			pass = &snFleetClaimPass{mode: snFleetClaimModeAdvanceTapped}
		default:
			pass = &snFleetClaimPass{mode: snFleetClaimModeAdvance}
		}
		work.lastTap = tap
		work.progressed = false
		self.claim.networkId = self.networkId
		return time.Time{}
	}()
	if pass == nil {
		return next
	}
	ctx, cancel := context.WithTimeout(self.ctx, self.settings.StepTimeout)
	defer cancel()
	return self.claimPassed(*pass, self.claim.passSync(ctx, *pass), owner)
}

// What a pass left: the screen, the notification, and when to look again.
func (self *SnFleetClaimViewController) claimPassed(pass snFleetClaimPass, claim *SnFleetClaimState, owner bool) time.Time {
	now := self.now()
	unreachable := snFleetClaimUnreachable(claim)
	failed := claim.Stage == SnFleetClaimStageFailed
	saveNote := false
	defer func() {
		if saveNote {
			self.saveNote()
		}
		self.deviceMonitor.NotifyAll()
	}()

	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	work := &self.work
	work.lastLook, work.lastFailed = now, unreachable
	switch {
	case unreachable:
		work.failures += 1
	case work.stage == claim.Stage && work.tapReason == claim.TapReason:
		work.failures = 0
		work.same += 1
	default:
		work.failures, work.same = 0, 0
		work.stage, work.tapReason = claim.Stage, claim.TapReason
	}

	switch {
	case !failed:
		// the tap got somewhere, and looks go on from there
		work.lastTap = nil
		work.walletSigns = claim.Stage == SnFleetClaimStageNeedsWalletAuthorization
	case !unreachable && work.lastTap != nil:
		// trying again asks for a signature again
		work.lastTap = &snFleetClaimTap{convertAllRao: work.lastTap.convertAllRao}
		work.walletSigns = false
	}
	if claim.Registered || claim.registeredNow {
		// the spot is this device's again, and losing it once more takes another tap
		saveNote = self.forgetClaimAgainWithLock()
		work.claimAgainUntil = time.Time{}
	}
	if shown := &self.state.claim; claim.Stage == SnFleetClaimStageNeedsTap && claim.TapReason != SnFleetClaimTapReasonFirst &&
		(shown.Stage != claim.Stage || shown.TapReason != claim.TapReason || shown.ConvertAllAlphaRao != claim.ConvertAllAlphaRao) {
		work.tapChangedAt = now
	}

	if 0 < claim.CurrentEpoch {
		self.deviceWork.currentEpoch = claim.CurrentEpoch
	}
	if starts := claim.schedule.blockMillis(claim.schedule.NextEpochStartBlock, now.UnixMilli()); 0 < starts &&
		(self.deviceWork.nextEpochStart.IsZero() || !snFleetClaimSameMoment(self.deviceWork.nextEpochStart.UnixMilli(), starts)) {
		self.deviceWork.nextEpochStart = time.UnixMilli(starts)
	}
	registerMillis := claim.schedule.blockMillis(claim.schedule.RegisterAfterBlock, now.UnixMilli())

	delay := self.settings.nextLook(claim, work.visible, work.failures, work.same, time.UnixMilli(registerMillis).Sub(now))
	if delay == self.settings.HiddenLook {
		// devices don't all look together
		delay += time.Duration(self.random(int64(delay / 8)))
	}
	work.nextLook = now.Add(delay)

	// a look nobody asked for that reached nothing says nothing new
	keep := unreachable && pass.mode != snFleetClaimModeTap && !self.state.busy && !work.progressed &&
		self.state.loaded && self.state.claim.Stage != SnFleetClaimStageFailed && now.Sub(work.shownAt) < self.settings.StaleFor
	if !keep {
		work.shownAt = now
	}
	self.changeWithLock(func(state *snFleetClaimViewState) {
		state.loaded = true
		state.owner = owner
		state.busy = work.tap != nil
		if !keep {
			state.claim = *claim
		}
		if !unreachable && 0 < registerMillis && !snFleetClaimSameMoment(state.registerMillis, registerMillis) {
			state.registerMillis = registerMillis
		}
		state.nextLookAtMillis = work.nextLook.UnixMilli()
		if !unreachable && pass.mode != snFleetClaimModeRefresh {
			state.remind(claim.RemindAtMillis)
		}
	})

	switch {
	case failed || claim.Stage == SnFleetClaimStageNeedsTap || claim.Stage == SnFleetClaimStageNeedsWalletAuthorization:
	case claim.Stage == SnFleetClaimStageNeedsDevice && !self.deviceWork.lastCheck.IsZero():
		// this device's answer could be the one that's missing
		self.checkDeviceByWithLock(self.deviceWork.lastCheck.Add(snFleetDeviceCheckMin))
	case claim.Stage == SnFleetClaimStageNeedsDevice || pass.mode == snFleetClaimModeTap:
		self.checkDeviceByWithLock(now.Add(snFleetClaimDeviceAfterTap))
	}
	self.showDeviceWithLock()
	return work.nextLook
}

// A pass has begun something that takes a while.
func (self *SnFleetClaimViewController) progressed(claim *SnFleetClaimState) {
	// this can be the first state a run shows
	owner := self.owner()
	saveNote := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.work.progressed = true
		self.changeWithLock(func(state *snFleetClaimViewState) {
			state.loaded = true
			state.owner = owner
			state.claim = *claim
			state.remind(claim.RemindAtMillis)
		})
		// the tap for a lost spot is used up once its registration is sent, so a run
		// after this one can't send another
		return claim.Stage == SnFleetClaimStageRegistering && self.forgetClaimAgainWithLock()
	}()
	if saveNote {
		self.saveNote()
	}
}

// Whether there was one to forget.
func (self *SnFleetClaimViewController) forgetClaimAgainWithLock() bool {
	had := self.note.ClaimAgainUntilMillis != 0
	self.note.ClaimAgainUntilMillis = 0
	return had
}

// Whether two reads of a moment are of the same one. The chain's head moves in blocks and
// the clock doesn't, so each read says it a few seconds apart, and a date near its rounding
// would go back and forth.
func snFleetClaimSameMoment(aMillis int64, bMillis int64) bool {
	return aMillis != 0 && bMillis != 0 && (time.Duration(aMillis-bMillis)*time.Millisecond).Abs() < time.Minute
}

// The notification's moment, from a pass that can say.
func (self *snFleetClaimViewState) remind(atMillis int64) {
	if self.remindKnown && snFleetClaimSameMoment(self.remindAtMillis, atMillis) {
		return
	}
	self.remindKnown = true
	self.remindAtMillis = atMillis
}

// ---- this device -------------------------------------------------------------

// Has this device ask for work no later than then.
func (self *SnFleetClaimViewController) checkDeviceByWithLock(at time.Time) {
	if self.deviceWork.nextCheck.IsZero() || at.Before(self.deviceWork.nextCheck) {
		self.deviceWork.nextCheck = at
	}
}

// This device's one thing to do, when one is due. It answers when the next one is.
func (self *SnFleetClaimViewController) deviceStep() time.Time {
	self.releaseDevices()
	var device *snFleetClaimViewDevice
	var read bool
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		device, read = self.deviceWork.device, self.deviceWork.read
	}()
	if device == nil {
		return time.Time{}
	}
	if device.sub == nil {
		device.sub = device.listen()
	}
	if !self.pinNetwork() {
		// signed out, or another network's session
		self.deviceDone(device, func(work *snFleetDeviceViewWork) { work.leave, work.rejoin = false, false })
		return time.Time{}
	}
	if !read {
		self.readDevice(device)
	}
	providing := device.providing()
	now := self.now()

	var do func(ctx context.Context, device *snFleetClaimViewDevice)
	var next time.Time
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		work := &self.deviceWork
		if work.device != device {
			return
		}
		at := func(due time.Time, what func(ctx context.Context, device *snFleetClaimViewDevice)) {
			switch {
			case do != nil:
			case !now.Before(due):
				do = what
			case next.IsZero() || due.Before(next):
				next = due
			}
		}
		if work.leave {
			at(time.Time{}, self.leaveDevice)
		}
		if work.rejoin {
			at(time.Time{}, self.rejoinDevice)
		}
		work.leave, work.rejoin = false, false
		if work.left && !self.note.LeaveAccepted {
			// it was asked to, and the server hasn't taken it yet
			at(work.nextLeave, self.leaveDevice)
		}
		if providing {
			at(work.nextCheck, self.checkDevice)
		}
		if self.work.visible && (work.signed || work.left) {
			at(work.nextBinding, self.readBinding)
		}
	}()
	if do == nil {
		return next
	}
	ctx, cancel := context.WithTimeout(self.ctx, self.settings.DeviceTimeout)
	defer cancel()
	do(ctx, device)
	// and what else is due
	return self.now()
}

// Applies what was done with the device, unless it was replaced since.
func (self *SnFleetClaimViewController) deviceDone(device *snFleetClaimViewDevice, apply func(work *snFleetDeviceViewWork)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.deviceWork.device != device {
		return
	}
	apply(&self.deviceWork)
	busy := self.deviceWork.leave || self.deviceWork.rejoin
	self.changeWithLock(func(state *snFleetClaimViewState) {
		state.device.busy = busy
	})
	self.showDeviceWithLock()
}

// Reads what the device has saved.
func (self *SnFleetClaimViewController) readDevice(device *snFleetClaimViewDevice) {
	saved, err := device.fleet.savedState()
	if err != nil {
		saved = &snFleetDeviceState{}
	}
	now := self.now()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	work := &self.deviceWork
	if work.device != device {
		return
	}
	work.left = saved.Left
	work.signed = false
	if 0 < len(saved.Signed) {
		if binding, err := snParseFleetBinding(saved.Signed[len(saved.Signed)-1].BindingJson); err == nil {
			work.signed, work.signedFrom, work.signedTo = true, int64(binding.ValidFromEpoch), int64(binding.ValidToEpoch)
		}
	}
	if !work.read {
		work.read = true
		// when the server last said, so opening the app doesn't ask sooner. A check that
		// is overdue, was never set, or is further off than any answer comes soon
		at := time.UnixMilli(saved.NextCheckMillis)
		if !now.Before(at) || snFleetDeviceCheckMax+snFleetDeviceCheckMax/4 < at.Sub(now) {
			at = now.Add(time.Duration(self.random(int64(self.settings.DeviceCheckSpread))))
		}
		self.checkDeviceByWithLock(at)
	}
	self.showDeviceWithLock()
}

func (self *SnFleetClaimViewController) checkDevice(ctx context.Context, device *snFleetClaimViewDevice) {
	result, err := device.fleet.CheckSync(ctx)
	var status *connect.HttpStatusError
	delay := self.settings.DeviceCheckRetry
	switch {
	case errors.As(err, &status) && status.StatusCode == http.StatusNotFound:
		delay = snFleetDeviceCheckNoRoute
	case err == nil:
		delay = time.Duration(result.NextCheckSeconds) * time.Second
	}
	if self.ctx.Err() == nil {
		device.fleet.saveNextCheck(delay)
	}
	self.readDevice(device)

	saveNote := false
	now := self.now()
	self.deviceDone(device, func(work *snFleetDeviceViewWork) {
		work.lastCheck, work.nextCheck = now, now.Add(delay)
		if err != nil {
			return
		}
		before := self.note
		// the server says it in every answer while it's so
		self.note.Stopped = result.RefusalCode == SnFleetRefusalColdkeyChanged || result.RefusalCode == SnFleetRefusalHotkeyChanged
		if result.leftAgain != nil {
			self.note.LeaveAccepted, self.note.LeaveEpoch = true, result.leftAgain.EffectiveEpoch
		}
		saveNote = self.note != before
		if result.Action == SnFleetDeviceActionSigned {
			work.nextBinding = time.Time{}
		}
		switch self.state.claim.Stage {
		case SnFleetClaimStageNeedsDevice, SnFleetClaimStageChoosingDevices, SnFleetClaimStageWaitingDevices:
			// the claim may go on with what this device just said
			self.askLookWithLock(true)
		}
	})
	if saveNote {
		self.saveNote()
	}
	self.claimMonitor.NotifyAll()
}

func (self *SnFleetClaimViewController) leaveDevice(ctx context.Context, device *snFleetClaimViewDevice) {
	outcome, err := self.claim.LeaveSync(ctx, device.fleet)
	self.readDevice(device)
	now := self.now()
	self.deviceDone(device, func(work *snFleetDeviceViewWork) {
		work.nextLeave = now.Add(self.settings.DeviceCheckRetry)
		work.nextBinding = time.Time{}
		if err == nil && outcome.Left {
			self.note.LeaveAccepted, self.note.LeaveEpoch = true, outcome.EffectiveEpoch
		}
	})
	self.saveNote()
}

func (self *SnFleetClaimViewController) rejoinDevice(_ context.Context, device *snFleetClaimViewDevice) {
	err := device.fleet.Reset()
	self.readDevice(device)
	now := self.now()
	self.deviceDone(device, func(work *snFleetDeviceViewWork) {
		if err != nil {
			return
		}
		self.note.LeaveAccepted, self.note.LeaveEpoch, self.note.Stopped = false, 0, false
		work.binding = nil
		work.nextBinding = time.Time{}
		work.nextCheck = now
	})
	self.saveNote()
}

func (self *SnFleetClaimViewController) readBinding(ctx context.Context, device *snFleetClaimViewDevice) {
	binding, err := self.claim.server.snFleetDeviceBinding(ctx)
	now := self.now()
	self.deviceDone(device, func(work *snFleetDeviceViewWork) {
		work.nextBinding = now.Add(self.settings.DeviceBindingLook)
		if err != nil || binding == nil {
			return
		}
		work.binding = binding
	})
}

// The device's row from what was last read.
func (self *SnFleetClaimViewController) showDeviceWithLock() {
	if !self.deviceWork.read {
		return
	}
	in := self.deviceWork.inputs(&self.note, self.now())
	self.changeWithLock(func(state *snFleetClaimViewState) {
		state.device.state, state.device.textId, state.device.date = snFleetClaimDeviceRowOf(in)
	})
}

func (self *snFleetDeviceViewWork) inputs(note *snFleetClaimViewNote, now time.Time) *snFleetClaimDeviceInputs {
	in := &snFleetClaimDeviceInputs{
		left:          self.left,
		leaveAccepted: note.LeaveAccepted,
		leaveEpoch:    note.LeaveEpoch,
		stopped:       note.Stopped,
		currentEpoch:  self.currentEpoch,
	}
	if !self.nextEpochStart.IsZero() {
		starts := self.nextEpochStart
		for !now.Before(starts) {
			// the epoch turned since the claim was read
			starts = starts.Add(snFleetClaimEpoch)
			in.currentEpoch += 1
		}
		in.nextEpochMillis = starts.UnixMilli()
	}
	switch binding := self.binding; {
	case binding != nil && binding.Bound && in.currentEpoch <= binding.ValidToEpoch:
		in.bound, in.validFromEpoch, in.validToEpoch = true, binding.ValidFromEpoch, binding.ValidToEpoch
	case self.signed && (binding == nil || in.currentEpoch < self.signedFrom):
		// signed, and on its way to the chain as far as this device knows
		in.bound, in.validFromEpoch, in.validToEpoch = true, self.signedFrom, self.signedTo
	}
	return in
}

// ---- the note ----------------------------------------------------------------

func (self *SnFleetClaimViewController) loadNote(networkId connect.Id) snFleetClaimViewNote {
	note := snFleetClaimViewNote{}
	if err := json.Unmarshal([]byte(self.noteFile.load()), &note); err != nil || note.NetworkId != networkId.String() {
		return snFleetClaimViewNote{NetworkId: networkId.String()}
	}
	return note
}

// Saves the note as it is now. One that can't be saved is tried again with the next look:
// the old one could still hold a tap that was used up.
func (self *SnFleetClaimViewController) saveNote() {
	self.noteLock.Lock()
	defer self.noteLock.Unlock()
	encoded, err := func() ([]byte, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return json.Marshal(&self.note)
	}()
	self.noteUnsaved.Store(err != nil || !self.noteFile.save(string(encoded)))
}
