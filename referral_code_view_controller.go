//go:build !ios_extension && !sidecar_page

package sdk

// The network's referral program as every app draws it: the Refer and earn
// screen, the usage bar's referral row, the account's referral figures and
// the update referral network sheet (owner 2026-12-08: "Fix now, through the
// SDK"; every app moves onto this controller).
//
// Each app used to poll GET /account/referral-code itself and keep its own
// load state, referral network lookup and set/unlink handling, and the copies
// had drifted apart:
//   - Apple's Refer and earn card drew "0" and "0/20" while loading and after
//     a failed read, where the others showed a spinner or a failure with Try
//     again.
//   - A failed referral network lookup read as "no referral network" (Add
//     referral code) on Android and Apple.
//   - A transport failure on set read as "Invalid referral code" on Windows
//     and Linux.
//   - The update sheet's code gate was exactly 6 untrimmed characters, 6 or
//     more untrimmed, or 6 or more trimmed, so "abc123 " could not be sent,
//     was refused, or linked, depending on the app.
//
// The controller owns:
//   - the code poll (every pollInterval while started) and its load state: a
//     failed poll keeps the values already shown, and only a failure with
//     nothing shown is a failure (ReferralLoad*);
//   - the program terms, with the display defaults while the server reports
//     none, and the counts derived from them;
//   - the referral network this network signed up with: none, linked, or a
//     failed lookup, which is never "none" (ReferralNetworkState*);
//   - linking and unlinking a referral network, with the code normalized
//     (NormalizeReferralCode) and the outcome as a kind
//     (ReferralNetworkUpdateOutcome*), which each app words in its own strings.
//
// The apps keep their own celebration baselines (a per-network count in their
// preferences) and draw the snapshot. Methods are safe for concurrent use.
// Answers arrive on api goroutines and every change is applied under one lock;
// snapshot listeners hear the changes in order, coalesced, from one goroutine.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/urnetwork/connect"
)

type ReferralCodeListener interface {
	ReferralCodeUpdated(string)
}

// A fetch ended without a code; the message is the api error. Start fetches
// again, so a client can show the error with a retry instead of loading forever.
type ReferralCodeFetchErrorListener interface {
	Message(string)
}

// The load states of the code and its counts (ReferralSnapshot.LoadState). Keep
// these untyped so gomobile exports them on every app platform.
const (
	// no read has answered since the controller opened, or since Retry
	ReferralLoadLoading = "loading"
	// a read answered with a code; a later failed poll keeps what is shown
	ReferralLoadLoaded = "loaded"
	// the reads failed with nothing shown: the failure, with Try again (Retry)
	ReferralLoadFailed = "failed"
)

// The referral network states (ReferralSnapshot.ReferralNetworkState).
const (
	// not looked up yet, or a lookup with nothing shown is out
	ReferralNetworkStateLoading = "loading"
	// the lookup answered: this network signed up with no referral network,
	// so the screen offers Add referral code
	ReferralNetworkStateNone = "none"
	// ReferralSnapshot.ReferralNetworkName is the network
	ReferralNetworkStateLinked = "linked"
	// the lookup did not answer. Not "none": nothing is known, so the screen
	// shows the failure with Try again (RefreshReferralNetwork), and offers
	// neither Add referral code nor Unlink.
	ReferralNetworkStateFailed = "failed"
)

// The outcomes of linking or unlinking a referral network
// (ReferralNetworkUpdateCallback).
const (
	ReferralNetworkUpdateOutcomeLinked   = "linked"
	ReferralNetworkUpdateOutcomeUnlinked = "unlinked"
	// the server refused the code: no network has it, or it is this network's own
	ReferralNetworkUpdateOutcomeInvalid = "invalid"
	// the code is valid but has reached its referral cap
	ReferralNetworkUpdateOutcomeCapped = "capped"
	// no verdict on the code: the request failed in transport, got no answer,
	// or failed on the server. Never worded as an invalid code.
	ReferralNetworkUpdateOutcomeFailed = "failed"
)

// Every referral code is 6 characters: the server makes them with
// generateAlphanumericCode(6), and the older uuid codes were migrated to that
// form in 2025-04.
const ReferralCodeLength = 6

// The code as the server reads it: its surrounding whitespace trimmed, upper
// case (the server upper-cases a code before it looks it up, and never trims).
func NormalizeReferralCode(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

// Whether the update referral network sheet enables Update for the text in
// its field: a code of ReferralCodeLength characters once normalized.
func ReferralCodeComplete(code string) bool {
	return utf8.RuneCountInString(NormalizeReferralCode(code)) == ReferralCodeLength
}

// The referral program as the screens draw it.
type ReferralSnapshot struct {
	// ReferralLoad*: the code and the counts below
	LoadState string `json:"load_state"`
	// the network's own code; "" until a read lands
	ReferralCode string `json:"referral_code"`
	// the networks that signed up with the code
	TotalReferrals int64 `json:"total_referrals"`
	// how many of TotalReferrals the network is paid for: capped at MaxReferrals
	PaidReferrals int64 `json:"paid_referrals"`
	// PaidReferrals × BonusGibPerDay: the GiB per day the referrals earn
	EarnedGibPerDay int64 `json:"earned_gib_per_day"`
	// the program terms, from the server's pro.yml, with the display defaults
	// while the server reports none
	MaxReferrals           int64 `json:"max_referrals"`
	BonusGibPerDay         int64 `json:"bonus_gib_per_day"`
	ReferredBonusGibPerDay int64 `json:"referred_bonus_gib_per_day"`
	// the code reached the cap: more sign-ups earn this network nothing
	Capped bool `json:"capped"`
	// this network signed up with a referral network, so it receives the
	// referred bonus even with no referrals of its own
	HasReferralNetwork bool `json:"has_referral_network"`

	// ReferralNetworkState*
	ReferralNetworkState string `json:"referral_network_state"`
	// the referral network's name while linked, as its owner wrote it
	ReferralNetworkName string `json:"referral_network_name"`
	// a link or an unlink is in flight: the update sheet's actions are disabled
	ReferralNetworkUpdating bool `json:"referral_network_updating"`
}

// Hears each change of the referral snapshot, coalesced: the latest snapshot,
// on an sdk goroutine. A listener added later hears only later changes; read
// GetSnapshot after adding it.
type ReferralSnapshotListener interface {
	ReferralSnapshotChanged(snapshot *ReferralSnapshot)
}

// Gets the outcome of one link or unlink (ReferralNetworkUpdateOutcome*), once,
// on an sdk goroutine.
type ReferralNetworkUpdateCallback interface {
	ReferralNetworkUpdated(outcome string)
}

// Tunables of the referral controller (connect/CODESTYLE.md, tunables live in
// settings). Tests change them before Start.
type referralSettings struct {
	// Between reads of the code and its counts while started. 30 s, as Android,
	// Windows and Linux had it (Apple read every 60 s). Non-positive reads only
	// on Start, Retry and after a link or unlink.
	pollInterval time.Duration
	// The program terms shown while the server reports none (no pro.yml), the
	// numbers every app printed: a cap of 20 referrals, +3 GiB/day per
	// referral, +3 GiB/day for the referred network.
	defaultMaxReferrals           int64
	defaultBonusGibPerDay         int64
	defaultReferredBonusGibPerDay int64
	// Runs the action after the timeout on its own goroutine, and returns the
	// function that cancels it: time.AfterFunc, replaced only by tests.
	afterFunc func(timeout time.Duration, action func()) (cancel func())
}

func defaultReferralSettings() *referralSettings {
	return &referralSettings{
		pollInterval:                  30 * time.Second,
		defaultMaxReferrals:           20,
		defaultBonusGibPerDay:         3,
		defaultReferredBonusGibPerDay: 3,
		afterFunc: func(timeout time.Duration, action func()) func() {
			timer := time.AfterFunc(timeout, action)
			return func() {
				timer.Stop()
			}
		},
	}
}

type ReferralCodeViewController struct {
	ctx      context.Context
	cancel   context.CancelFunc
	settings *referralSettings

	stateLock sync.Mutex

	// Numbers what is known about the referral network. A link or an unlink
	// starts a new epoch, so a read asked before it does nothing when it lands
	// and the reads after it start at once.
	epoch uint64
	// the epoch of the code read out, 0 for none
	codeFetchEpoch uint64
	// the epoch of the referral network lookup out, 0 for none
	referralNetworkFetchEpoch uint64

	// the last successful fetch, for hosts that render the terms (total
	// referrals, the cap and the bonus) and not just the code
	result *GetNetworkReferralCodeResult
	// ReferralLoad*
	load string
	// the poll runs between Start and Stop
	polling    bool
	cancelPoll func()

	// ReferralNetworkState*
	referralNetworkState string
	referralNetworkName  string
	// a link or an unlink is in flight
	updating bool

	device Device
	// api-only (NewReferralCodeViewControllerWithApi): no device, the same
	// controller over the network space api. Exactly one of device / api.
	api *Api
	// each replaces its api call when set (tests drive the answers without a
	// network)
	referralCodeRequest          func(callback GetNetworkReferralCodeCallback)
	referralNetworkRequest       func(callback GetReferralNetworkCallback)
	setNetworkReferralRequest    func(args *SetNetworkReferralArgs, callback SetNetworkReferralCallback)
	unlinkReferralNetworkRequest func(callback UnlinkReferralNetworkCallback)

	referralCodeListeners           *connect.CallbackList[ReferralCodeListener]
	referralCodeFetchErrorListeners *connect.CallbackList[ReferralCodeFetchErrorListener]

	// the snapshot, set with each change inside stateLock; run emits it
	snapshot          *connect.MonitorValue[ReferralSnapshot]
	snapshotListeners *connect.CallbackList[ReferralSnapshotListener]
}

// NewReferralCodeViewControllerWithApi opens the referral code controller over
// an api with no device; the caller owns Close.
func NewReferralCodeViewControllerWithApi(ctx context.Context, api *Api) *ReferralCodeViewController {
	vc := newReferralCodeViewController(ctx, nil)
	vc.api = api
	return vc
}

// OpenReferralCodeViewController opens the referral controller on this api
// alone, for an app that holds no device while it is disconnected (the Linux
// app's device exists only while its daemon connects). An app opens one per
// sign-in and closes it at sign out; it ends with the api.
func (self *Api) OpenReferralCodeViewController() *ReferralCodeViewController {
	return NewReferralCodeViewControllerWithApi(self.ctx, self)
}

func newReferralCodeViewController(ctx context.Context, device Device) *ReferralCodeViewController {
	return newReferralCodeViewControllerWithSettings(ctx, device, defaultReferralSettings())
}

func newReferralCodeViewControllerWithSettings(
	ctx context.Context,
	device Device,
	settings *referralSettings,
) *ReferralCodeViewController {
	cancelCtx, cancel := context.WithCancel(ctx)

	vc := &ReferralCodeViewController{
		ctx:      cancelCtx,
		cancel:   cancel,
		settings: settings,
		device:   device,

		epoch:                1,
		load:                 ReferralLoadLoading,
		referralNetworkState: ReferralNetworkStateLoading,

		referralCodeListeners:           connect.NewCallbackList[ReferralCodeListener](),
		referralCodeFetchErrorListeners: connect.NewCallbackList[ReferralCodeFetchErrorListener](),
		snapshotListeners:               connect.NewCallbackList[ReferralSnapshotListener](),
	}
	initial := vc.snapshotWithLock()
	vc.snapshot = connect.NewMonitorValue(initial)
	go connect.HandleError(func() {
		vc.run(initial)
	})
	return vc
}

// Emits each change after `emitted` to the snapshot listeners, in order and
// coalesced, until closed.
func (self *ReferralCodeViewController) run(emitted ReferralSnapshot) {
	for {
		snapshot, update := self.snapshot.Get()
		if snapshot != emitted {
			emitted = snapshot
			for _, listener := range self.snapshotListeners.Get() {
				listenerSnapshot := snapshot
				connect.HandleError(func() {
					listener.ReferralSnapshotChanged(&listenerSnapshot)
				})
			}
		}
		select {
		case <-self.ctx.Done():
			return
		case <-update:
		}
	}
}

func (self *ReferralCodeViewController) getApi() *Api {
	if self.api != nil {
		return self.api
	}
	return self.device.GetApi()
}

// GetReferralCodeResult is the last fetched referral code result (code, total
// referrals and the referral terms), nil until the first fetch lands.
func (self *ReferralCodeViewController) GetReferralCodeResult() *GetNetworkReferralCodeResult {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.result
}

// The referral program as the screens draw it now.
func (self *ReferralCodeViewController) GetSnapshot() *ReferralSnapshot {
	snapshot := self.snapshot.Value()
	return &snapshot
}

func (self *ReferralCodeViewController) AddSnapshotListener(listener ReferralSnapshotListener) Sub {
	callbackId := self.snapshotListeners.Add(listener)
	return newSub(func() {
		self.snapshotListeners.Remove(callbackId)
	})
}

func (self *ReferralCodeViewController) AddReferralCodeListener(listener ReferralCodeListener) Sub {
	callbackId := self.referralCodeListeners.Add(listener)
	return newSub(func() {
		self.referralCodeListeners.Remove(callbackId)
	})
}

func (self *ReferralCodeViewController) AddReferralCodeFetchErrorListener(listener ReferralCodeFetchErrorListener) Sub {
	callbackId := self.referralCodeFetchErrorListeners.Add(listener)
	return newSub(func() {
		self.referralCodeFetchErrorListeners.Remove(callbackId)
	})
}

func (self *ReferralCodeViewController) referralCodeFetchFailed(message string) {
	for _, listener := range self.referralCodeFetchErrorListeners.Get() {
		connect.HandleError(func() {
			listener.Message(message)
		})
	}
}

func (self *ReferralCodeViewController) referralCodeChanged(code string) {
	for _, listener := range self.referralCodeListeners.Get() {
		connect.HandleError(func() {
			listener.ReferralCodeUpdated(code)
		})
	}
}

// The snapshot of the current state.
func (self *ReferralCodeViewController) snapshotWithLock() ReferralSnapshot {
	return referralSnapshotOf(
		self.settings,
		self.load,
		self.result,
		self.referralNetworkState,
		self.referralNetworkName,
		self.updating,
	)
}

// The referral program as a screen draws it with no controller: a signed-out
// or preview page. It is the snapshot a controller starts with, loading, with
// the display default terms, so such a page draws the defaults and not zeros.
func DefaultReferralSnapshot() *ReferralSnapshot {
	snapshot := referralSnapshotOf(
		defaultReferralSettings(),
		ReferralLoadLoading,
		nil,
		ReferralNetworkStateLoading,
		"",
		false,
	)
	return &snapshot
}

// The snapshot of a state. The terms keep the display defaults for any value
// the server reports as zero; a nil result is the state before any read.
func referralSnapshotOf(
	settings *referralSettings,
	load string,
	result *GetNetworkReferralCodeResult,
	referralNetworkState string,
	referralNetworkName string,
	updating bool,
) ReferralSnapshot {
	snapshot := ReferralSnapshot{
		LoadState:               load,
		MaxReferrals:            settings.defaultMaxReferrals,
		BonusGibPerDay:          settings.defaultBonusGibPerDay,
		ReferredBonusGibPerDay:  settings.defaultReferredBonusGibPerDay,
		ReferralNetworkState:    referralNetworkState,
		ReferralNetworkName:     referralNetworkName,
		ReferralNetworkUpdating: updating,
	}
	if result != nil {
		snapshot.ReferralCode = result.ReferralCode
		snapshot.TotalReferrals = max(0, int64(result.TotalReferrals))
		snapshot.HasReferralNetwork = result.HasReferralNetwork
		if 0 < result.MaxReferrals {
			snapshot.MaxReferrals = int64(result.MaxReferrals)
		}
		if bonus := result.BonusGibPerDay(); 0 < bonus {
			snapshot.BonusGibPerDay = bonus
		}
		if bonus := result.ReferredBonusGibPerDay(); 0 < bonus {
			snapshot.ReferredBonusGibPerDay = bonus
		}
	}
	snapshot.PaidReferrals = snapshot.TotalReferrals
	if 0 < snapshot.MaxReferrals && snapshot.MaxReferrals < snapshot.TotalReferrals {
		snapshot.PaidReferrals = snapshot.MaxReferrals
	}
	snapshot.EarnedGibPerDay = snapshot.PaidReferrals * snapshot.BonusGibPerDay
	snapshot.Capped = 0 < snapshot.MaxReferrals && snapshot.MaxReferrals <= snapshot.TotalReferrals
	return snapshot
}

func (self *ReferralCodeViewController) updateSnapshotWithLock() {
	self.snapshot.Set(self.snapshotWithLock())
}

func (self *ReferralCodeViewController) requestReferralCode(callback GetNetworkReferralCodeCallback) {
	if self.referralCodeRequest != nil {
		self.referralCodeRequest(callback)
		return
	}
	self.getApi().GetNetworkReferralCode(callback)
}

func (self *ReferralCodeViewController) requestReferralNetwork(callback GetReferralNetworkCallback) {
	if self.referralNetworkRequest != nil {
		self.referralNetworkRequest(callback)
		return
	}
	self.getApi().GetReferralNetwork(callback)
}

func (self *ReferralCodeViewController) requestSetNetworkReferral(args *SetNetworkReferralArgs, callback SetNetworkReferralCallback) {
	if self.setNetworkReferralRequest != nil {
		self.setNetworkReferralRequest(args, callback)
		return
	}
	self.getApi().SetNetworkReferral(args, callback)
}

func (self *ReferralCodeViewController) requestUnlinkReferralNetwork(callback UnlinkReferralNetworkCallback) {
	if self.unlinkReferralNetworkRequest != nil {
		self.unlinkReferralNetworkRequest(callback)
		return
	}
	self.getApi().UnlinkReferralNetwork(callback)
}

// Starts the poll: the code and its counts are read now and then every
// pollInterval until Stop. A Start while polling reads now (the web refreshes
// through Start).
func (self *ReferralCodeViewController) Start() {
	schedule := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil || self.polling {
			return
		}
		self.polling = true
		schedule = true
	}()
	if schedule {
		self.schedulePoll()
	}
	self.fetchNetworkReferralCode()
}

// Stops the poll. A read in flight still lands.
func (self *ReferralCodeViewController) Stop() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.polling = false
	self.cancelPollWithLock()
}

func (self *ReferralCodeViewController) Close() {
	deviceLog(self.device).Info("[rcvc]close")

	self.Stop()
	self.cancel()
}

// Arms the next poll read, pollInterval from now, while polling.
func (self *ReferralCodeViewController) schedulePoll() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.polling || self.settings.pollInterval <= 0 {
		return
	}
	self.cancelPollWithLock()
	self.cancelPoll = self.settings.afterFunc(self.settings.pollInterval, func() {
		self.fetchNetworkReferralCode()
		self.schedulePoll()
	})
}

func (self *ReferralCodeViewController) cancelPollWithLock() {
	if self.cancelPoll != nil {
		self.cancelPoll()
		self.cancelPoll = nil
	}
}

// Reads the code again now: Try again after a failure, which shows loading
// again while the read is out. A read already out answers the retry.
func (self *ReferralCodeViewController) Retry() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.load == ReferralLoadFailed {
			self.load = ReferralLoadLoading
			self.updateSnapshotWithLock()
		}
	}()
	self.fetchNetworkReferralCode()
}

func (self *ReferralCodeViewController) fetchNetworkReferralCode() {
	// check-and-set under the lock so concurrent callers don't both proceed
	epoch := uint64(0)
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() == nil && self.codeFetchEpoch != self.epoch {
			self.codeFetchEpoch = self.epoch
			epoch = self.epoch
		}
	}()
	if epoch == 0 {
		return
	}
	self.requestReferralCode(
		GetNetworkReferralCodeCallback(
			connect.NewApiCallback[*GetNetworkReferralCodeResult](
				func(result *GetNetworkReferralCodeResult, err error) {
					if err == nil && (result == nil || result.Error != nil || result.ReferralCode == "") {
						message := "no referral code"
						if result != nil && result.Error != nil && result.Error.Message != "" {
							message = result.Error.Message
						}
						err = errors.New(message)
					}
					// fetching clears first, so an error listener may Start a retry
					current := func() bool {
						self.stateLock.Lock()
						defer self.stateLock.Unlock()
						if self.codeFetchEpoch == epoch {
							self.codeFetchEpoch = 0
						}
						if epoch != self.epoch {
							// asked before a link or an unlink; a read after it
							// is out
							return false
						}
						if err != nil {
							// a failed poll keeps what is shown; with nothing
							// shown, the read failed
							if self.load != ReferralLoadLoaded {
								self.load = ReferralLoadFailed
							}
						} else {
							self.result = result
							self.load = ReferralLoadLoaded
						}
						self.updateSnapshotWithLock()
						return true
					}()
					if !current {
						return
					}
					if err != nil {
						deviceLog(self.device).Infof("[rcvc]error fetching referral code: %s", err)
						self.referralCodeFetchFailed(err.Error())
						return
					}
					self.referralCodeChanged(result.ReferralCode)
				},
			),
		),
	)
}

// Looks up the referral network this network signed up with: when the screen
// that shows it opens, and as its Try again. A lookup already out answers it.
// A failed lookup keeps an answer already shown; with none, it is failed.
func (self *ReferralCodeViewController) RefreshReferralNetwork() {
	epoch := uint64(0)
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil || self.referralNetworkFetchEpoch == self.epoch {
			return
		}
		self.referralNetworkFetchEpoch = self.epoch
		epoch = self.epoch
		if self.referralNetworkState == ReferralNetworkStateFailed {
			self.referralNetworkState = ReferralNetworkStateLoading
			self.updateSnapshotWithLock()
		}
	}()
	if epoch == 0 {
		return
	}
	self.requestReferralNetwork(
		GetReferralNetworkCallback(
			connect.NewApiCallback[*GetReferralNetworkResult](
				func(result *GetReferralNetworkResult, err error) {
					if err != nil {
						deviceLog(self.device).Infof("[rcvc]error fetching referral network: %s", err)
					}
					self.stateLock.Lock()
					defer self.stateLock.Unlock()
					if self.referralNetworkFetchEpoch == epoch {
						self.referralNetworkFetchEpoch = 0
					}
					if epoch != self.epoch {
						// asked before a link or an unlink
						return
					}
					switch {
					case err != nil || result == nil:
						// the lookup did not answer: nothing is known about the
						// referral network, so this is not "none"
						if self.referralNetworkState == ReferralNetworkStateLoading {
							self.referralNetworkState = ReferralNetworkStateFailed
						}
					case result.Network != nil:
						self.referralNetworkState = ReferralNetworkStateLinked
						self.referralNetworkName = result.Network.Name
					default:
						// the server answers "No referral network found" on the
						// error of a lookup that succeeded: none
						self.referralNetworkState = ReferralNetworkStateNone
					}
					if self.referralNetworkState != ReferralNetworkStateLinked {
						self.referralNetworkName = ""
					}
					self.updateSnapshotWithLock()
				},
			),
		),
	)
}

// The outcome kind of a set referral answer. The server words its refusals
// (controller.SetNetworkReferral); a refusal it does not word as an invalid or
// capped code, and a request with no answer, is failed: no verdict on the code.
func referralNetworkUpdateOutcomeFor(result *SetNetworkReferralResult, err error) string {
	if err != nil || result == nil {
		return ReferralNetworkUpdateOutcomeFailed
	}
	if result.Error == nil {
		return ReferralNetworkUpdateOutcomeLinked
	}
	message := strings.ToLower(result.Error.Message)
	switch {
	case strings.Contains(message, "maximum number of referrals"):
		return ReferralNetworkUpdateOutcomeCapped
	case strings.Contains(message, "invalid referral code"),
		strings.Contains(message, "same referral code"):
		return ReferralNetworkUpdateOutcomeInvalid
	default:
		return ReferralNetworkUpdateOutcomeFailed
	}
}

// Links the referral network whose code the update sheet's field holds. The
// code is normalized (NormalizeReferralCode) before it is sent. Returns false,
// and does not call back, when the code is not complete (ReferralCodeComplete)
// or a link or unlink is already in flight. After a link, the referral network
// and the code's counts are read again.
func (self *ReferralCodeViewController) UpdateReferralNetwork(code string, callback ReferralNetworkUpdateCallback) bool {
	code = NormalizeReferralCode(code)
	if utf8.RuneCountInString(code) != ReferralCodeLength || !self.beginUpdate() {
		return false
	}
	self.requestSetNetworkReferral(
		&SetNetworkReferralArgs{
			ReferralCode: code,
		},
		SetNetworkReferralCallback(
			connect.NewApiCallback[*SetNetworkReferralResult](
				func(result *SetNetworkReferralResult, err error) {
					if err != nil {
						deviceLog(self.device).Infof("[rcvc]error setting referral network: %s", err)
					}
					outcome := referralNetworkUpdateOutcomeFor(result, err)
					linked := outcome == ReferralNetworkUpdateOutcomeLinked
					self.endUpdate(func() {
						if linked {
							// the name comes with the next lookup
							self.epoch += 1
							self.referralNetworkState = ReferralNetworkStateLoading
							self.referralNetworkName = ""
						}
					})
					if linked {
						self.RefreshReferralNetwork()
						self.fetchNetworkReferralCode()
					}
					self.callBack(callback, outcome)
				},
			),
		),
	)
	return true
}

// Unlinks the referral network. Returns false, and does not call back, unless
// a referral network is linked (a lookup that failed is never unlinked: that
// would be a destructive act on a guess) and no link or unlink is in flight.
func (self *ReferralCodeViewController) UnlinkReferralNetwork(callback ReferralNetworkUpdateCallback) bool {
	if !self.beginUpdateWhileLinked() {
		return false
	}
	self.requestUnlinkReferralNetwork(
		UnlinkReferralNetworkCallback(
			connect.NewApiCallback[*UnlinkReferralNetworkResult](
				func(result *UnlinkReferralNetworkResult, err error) {
					if err != nil {
						deviceLog(self.device).Infof("[rcvc]error unlinking referral network: %s", err)
					}
					// the answer has no error field: a result with no transport
					// error is the whole success test
					unlinked := err == nil && result != nil
					outcome := ReferralNetworkUpdateOutcomeFailed
					if unlinked {
						outcome = ReferralNetworkUpdateOutcomeUnlinked
					}
					self.endUpdate(func() {
						if unlinked {
							self.epoch += 1
							self.referralNetworkState = ReferralNetworkStateNone
							self.referralNetworkName = ""
						}
					})
					if unlinked {
						self.fetchNetworkReferralCode()
					}
					self.callBack(callback, outcome)
				},
			),
		),
	)
	return true
}

func (self *ReferralCodeViewController) beginUpdate() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ctx.Err() != nil || self.updating {
		return false
	}
	self.updating = true
	self.updateSnapshotWithLock()
	return true
}

func (self *ReferralCodeViewController) beginUpdateWhileLinked() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ctx.Err() != nil || self.updating || self.referralNetworkState != ReferralNetworkStateLinked {
		return false
	}
	self.updating = true
	self.updateSnapshotWithLock()
	return true
}

// Ends the link or unlink in flight, applying its change in the same step.
func (self *ReferralCodeViewController) endUpdate(apply func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.updating = false
	apply()
	self.updateSnapshotWithLock()
}

func (self *ReferralCodeViewController) callBack(callback ReferralNetworkUpdateCallback, outcome string) {
	if callback == nil {
		return
	}
	connect.HandleError(func() {
		callback.ReferralNetworkUpdated(outcome)
	})
}
