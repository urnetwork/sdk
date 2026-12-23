//go:build !ios_extension && !sidecar_page

package sdk

// The start gate: whether a connect gesture may start a connection while the
// account is out of balance (owner, 2026-12-08: "Fix now, through the SDK").
//
// Out of balance is a billing state, not a dropped tunnel. A connection that
// runs out of balance stays as it is, its traffic held in the tunnel until the
// user disconnects, and nothing here ever disconnects. A new connect is a
// different matter: started out of balance it can only hold traffic again, so
// it is blocked, and the app shows the upgrade prompt instead. The owner's two
// decisions (2026-12-08) make every connect gesture a new connect:
//   - After the user disconnects a held session, a new Connect is blocked. The
//     device clears the contract status with every destination change, the
//     user's Disconnect included, so read raw the next Connect saw a funded
//     account and started a tunnel that was held again (android and apple).
//     The gate latches out of balance instead, as windows and linux did, until
//     there is evidence it is over: providers attach to a connection while the
//     contract status is clear, or the account balance rises above the lowest
//     value read since it latched (a refill, a redeemed code or a purchase).
//   - While out of balance and connected, picking another location is a new
//     connect. It is blocked with the upgrade prompt, and the current
//     connection stays as it is (android, apple and linux switched the
//     location).
//
// Disconnect is always admitted.
//
// The account balance covers what the contract status cannot see, such as an
// account that is empty before any connection. Only a fresh balance decides (one
// read in the last BalanceMaxAge): a stale one is read again first, for at most
// BalanceFetchTimeout, and while it is read the gesture waits (the apps show
// connecting). A read that fails or times out does not block: the server
// refuses the contract anyway, and the held connection says so. A failed read
// never lifts a latch. A supporter (Pro) and a purchase being confirmed are
// never blocked.
//
// What the connect screen shows follows the gate too (owner, 2026-12-08: with
// nothing connected, out of balance replaces Connect with the upgrade, never a
// disabled Connect; ConnectMainControlFor). It shows the upgrade on the last
// balance read whatever its age, as android did: a balance with nothing left
// says so until a read shows otherwise. A surface showing it, or about to be
// tapped, has a stale balance read again (RefreshBalanceIfStale), so a stale
// zero does not hide a connect for long.
//
// One gate per network space (NetworkSpace.GetConnectStartGate), shared by
// every surface that connects: the connect screen's ConnectViewController,
// whose snapshot carries the gate's state, and the surfaces with no controller
// (a tray, a menu bar, a tile, a widget, a shortcut). The account state belongs
// to one sign-in of the space: a sign-out, or a sign-in to another network,
// starts it over. It is the space's rather than a device's because a remote
// device on windows and linux is made again with each session of the service,
// and the latch has to outlive the disconnect that ends one.
//
// The apps tell the gate what they read: the contract status, each balance,
// the plan and a purchase being confirmed. A connect view controller of the
// space tells it whether providers are attached to its connection, ahead of
// the device call that changes the destination.
//
// Safe for concurrent use. Listeners and answers are called with no lock held.

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// The values of a connect gesture, the first argument of AdmitConnect. Every
// one but Disconnect asks for a new connection and is gated the same way; the
// kind names the surface in the log.
const (
	// the connect screen's connect button
	ConnectGestureConnectButton string = "CONNECT_BUTTON"
	// the connect screen's round hero button
	ConnectGestureHero string = "HERO"
	// a surface outside the connect screen: a tray or menu bar, a tile, a
	// widget, a shortcut, an intent
	ConnectGestureTray string = "TRAY"
	// a location or peer row, also while connected: another location is a new
	// connect
	ConnectGestureLocation string = "LOCATION"
	// the Retry of a failed connection
	ConnectGestureRetry string = "RETRY"
	// always admitted; ends a gesture waiting on the balance
	ConnectGestureDisconnect string = "DISCONNECT"
)

// The answers of AdmitConnect.
const (
	// start the connection
	ConnectAdmissionAdmitted string = "ADMITTED"
	// start nothing and leave the current connection as it is: show the
	// upgrade prompt instead
	ConnectAdmissionBlocked string = "BLOCKED"
	// returned only: the balance is being read, and the callback answers
	// ADMITTED, BLOCKED or ENDED once it is. Show connecting meanwhile.
	ConnectAdmissionWaiting string = "WAITING"
	// to the callback only: the waiting gesture ended unanswered, through a
	// newer gesture, a Disconnect, CancelStartWait, a sign-out or the space
	// closing. Do nothing.
	ConnectAdmissionEnded string = "ENDED"
)

// Answers a gesture AdmitConnect returned WAITING for, once, on an sdk
// goroutine with no lock held.
type ConnectAdmissionCallback interface {
	ConnectAdmissionAnswered(admission string)
}

// Fires on each change of GetOutOfBalance or GetStartWaiting, on the goroutine
// that made it, with no lock held. Re-read the getters.
type ConnectStartGateListener interface {
	ConnectStartGateChanged()
}

// Tunables of the start gate.
type connectStartGateSettings struct {
	// An account balance read this recently decides a connect on its own; an
	// older one is read again first. A balance changes on the web at any time
	// (a purchase, a redeemed code, the daily refill), and the apps read it in
	// the background every 30 s at best, so a minute keeps a funded account
	// from the upgrade prompt on an old zero. Every app used 60 s. Also how
	// long a failed read lets connects go ahead without reading again.
	// Non-positive: no balance is fresh, and every connect reads it first.
	BalanceMaxAge time.Duration
	// How long a connect waits for that read before it decides without it. 5 s
	// is what every app waited. Non-positive: the read is given up at once.
	BalanceFetchTimeout time.Duration
}

func defaultConnectStartGateSettings() *connectStartGateSettings {
	return &connectStartGateSettings{
		BalanceMaxAge:       60 * time.Second,
		BalanceFetchTimeout: 5 * time.Second,
	}
}

var errConnectStartGateFetchTimeout = errors.New("balance read timed out")

// What the gate shows, compared to decide whether its listeners hear a change.
type connectStartGateState struct {
	outOfBalance bool
	startWaiting bool
	// the last balance read, of any age, has nothing left, and the network is
	// not a supporter, with no purchase being confirmed and no gesture waiting
	// on a read
	balanceExhausted bool
	// the app's word that a purchase is being confirmed, for the controller's
	// status row (ConnectStatusNoticeFor) and its main control
	confirmingPurchase bool
}

// A connect view controller of the space, told each change of the gate's state
// (unexported, so not bound into the apps).
type connectStartGateObserver interface {
	startGateChanged(state connectStartGateState, version uint64)
}

// Out of balance, latched past the contract status that reported it (the
// windows and linux OutOfBalanceLatch, which this replaces). The device clears
// the contract status with every destination change, the user's Disconnect
// included, so the status alone forgets the state exactly when the next
// Connect needs it. Not safe for concurrent use: the gate holds it under its
// stateLock.
type connectOutOfBalanceLatch struct {
	latched bool
	// the lowest available balance read since it latched
	lowKnown     bool
	lowByteCount int64
}

// Folds in one reading of the inputs. A refusal latches. While latched,
// providers attached with the status clear end it, and so does an available
// balance above the lowest read since it latched.
func (self *connectOutOfBalanceLatch) observe(
	insufficientBalance bool,
	providersConnected bool,
	balanceKnown bool,
	availableByteCount int64,
) {
	if insufficientBalance {
		self.latched = true
		self.noteBalance(balanceKnown, availableByteCount)
		return
	}
	if !self.latched {
		return
	}
	if providersConnected {
		self.reset()
		return
	}
	if balanceKnown && self.lowKnown && self.lowByteCount < availableByteCount {
		self.reset()
		return
	}
	self.noteBalance(balanceKnown, availableByteCount)
}

func (self *connectOutOfBalanceLatch) noteBalance(balanceKnown bool, availableByteCount int64) {
	if !balanceKnown {
		return
	}
	if !self.lowKnown || availableByteCount < self.lowByteCount {
		self.lowKnown = true
		self.lowByteCount = availableByteCount
	}
}

func (self *connectOutOfBalanceLatch) reset() {
	self.latched = false
	self.lowKnown = false
	self.lowByteCount = 0
}

// A connect gesture waiting on the balance read.
type connectStartWaiter struct {
	gesture  string
	callback ConnectAdmissionCallback
}

// A connect view controller's last report of providers attached, with its
// count, so a late report never overwrites a newer one.
type connectProvidersReport struct {
	providersConnected bool
	version            uint64
}

// The start gate of one network space. See the file comment.
type ConnectStartGate struct {
	ctx      context.Context
	cancel   context.CancelFunc
	settings *connectStartGateSettings
	log      connect.Logger
	// the clock balances are stamped and aged with (time.Now; a manual clock
	// in tests)
	nowFunc func() time.Time
	// the space's current sign-in, counted: a new count is a new account state
	signInFunc func() uint64
	// reads the account balance (the space's Api.SubscriptionBalance)
	fetchFunc func(callback func(result *SubscriptionBalanceResult, err error))
	// runs a func after a timeout and returns its stop (time.AfterFunc; the
	// test calls it)
	afterFunc func(timeout time.Duration, f func()) func() bool

	stateLock sync.Mutex
	closed    bool

	// the sign-in the state below belongs to
	signInGeneration uint64

	latch connectOutOfBalanceLatch
	// the contract status's insufficient balance, as the app last read it
	insufficientBalance bool
	// providers attached, as each connect view controller of the space last
	// reported for its connection
	providersReports map[*ConnectViewController]connectProvidersReport

	// the account balance as last read, when, and the app's own word on the
	// plan and on a purchase being confirmed
	balanceKnown          bool
	availableByteCount    int64
	openTransferByteCount int64
	balancePro            bool
	balanceTime           time.Time
	pro                   bool
	confirmingPurchase    bool

	// the gate's own read of the balance: its count, whether it runs, the stop
	// of its timeout, and when the last one failed or timed out (zero: none)
	fetchGeneration  uint64
	fetchInFlight    bool
	stopFetchTimeout func() bool
	fetchFailTime    time.Time

	// the one gesture waiting on the read
	waiter *connectStartWaiter

	// the state the listeners last heard, and the count of its changes
	notifiedState connectStartGateState
	version       uint64

	observers *connect.CallbackList[connectStartGateObserver]
	listeners *connect.CallbackList[ConnectStartGateListener]
}

// The space's gate: it reads the balance with the space's api, and its account
// state follows the sign-ins of the space's local state.
func newConnectStartGateForNetworkSpace(networkSpace *NetworkSpace) *ConnectStartGate {
	return newConnectStartGateWithSettings(
		networkSpace.ctx,
		defaultConnectStartGateSettings(),
		networkSpace.logger(),
		time.Now,
		func() uint64 {
			asyncLocalState := networkSpace.GetAsyncLocalState()
			if asyncLocalState == nil {
				return 0
			}
			return asyncLocalState.GetLocalState().currentSignIn().generation
		},
		func(callback func(result *SubscriptionBalanceResult, err error)) {
			api := networkSpace.GetApi()
			if api == nil {
				callback(nil, errors.New("no api"))
				return
			}
			api.SubscriptionBalance(connect.NewApiCallback[*SubscriptionBalanceResult](callback))
		},
		func(timeout time.Duration, f func()) func() bool {
			return time.AfterFunc(timeout, f).Stop
		},
	)
}

func newConnectStartGateWithSettings(
	ctx context.Context,
	settings *connectStartGateSettings,
	log connect.Logger,
	nowFunc func() time.Time,
	signInFunc func() uint64,
	fetchFunc func(callback func(result *SubscriptionBalanceResult, err error)),
	afterFunc func(timeout time.Duration, f func()) func() bool,
) *ConnectStartGate {
	cancelCtx, cancel := context.WithCancel(ctx)
	return &ConnectStartGate{
		ctx:              cancelCtx,
		cancel:           cancel,
		settings:         settings,
		log:              log,
		nowFunc:          nowFunc,
		signInFunc:       signInFunc,
		fetchFunc:        fetchFunc,
		afterFunc:        afterFunc,
		signInGeneration: signInFunc(),
		providersReports: map[*ConnectViewController]connectProvidersReport{},
		observers:        connect.NewCallbackList[connectStartGateObserver](),
		listeners:        connect.NewCallbackList[ConnectStartGateListener](),
	}
}

// Asks whether `gesture` (a ConnectGesture* value) may start a connection. The
// answer is ADMITTED or BLOCKED at once, or WAITING while a stale balance is
// read: then `callback` answers once, later. A blocked or waiting gesture
// changes nothing. Every gesture ends the one waiting before it, whose callback
// hears ENDED, and Disconnect is always admitted.
func (self *ConnectStartGate) AdmitConnect(gesture string, callback ConnectAdmissionCallback) string {
	admission := ConnectAdmissionAdmitted
	var fetchGeneration uint64
	var fetchSignInGeneration uint64
	startFetch := false
	self.update(func(now time.Time) (*connectStartWaiter, bool) {
		ended := self.waiter
		self.waiter = nil
		if gesture == ConnectGestureDisconnect {
			return ended, false
		}
		decision, fetch := self.decideWithLock(now, false)
		if !fetch {
			admission = decision
			return ended, false
		}
		admission = ConnectAdmissionWaiting
		self.waiter = &connectStartWaiter{
			gesture:  gesture,
			callback: callback,
		}
		if !self.fetchInFlight {
			self.fetchInFlight = true
			self.fetchGeneration += 1
			fetchGeneration = self.fetchGeneration
			fetchSignInGeneration = self.signInGeneration
			startFetch = true
		}
		return ended, false
	})
	if admission == ConnectAdmissionBlocked {
		self.log.Infof("[gate]%s blocked: out of balance\n", gesture)
	}
	if startFetch {
		self.fetch(fetchGeneration, fetchSignInGeneration)
	}
	return admission
}

// Ends the gesture waiting on the balance, if any: it starts nothing, and its
// callback hears ENDED (a surface going away).
func (self *ConnectStartGate) CancelStartWait() {
	self.update(func(now time.Time) (*connectStartWaiter, bool) {
		ended := self.waiter
		self.waiter = nil
		return ended, false
	})
}

// The contract status's insufficient balance, as the app read it last
// (Device.GetContractStatus and its listener). The device clears it with every
// destination change, which the latch outlives.
func (self *ConnectStartGate) SetContractInsufficientBalance(insufficientBalance bool) {
	self.update(func(now time.Time) (*connectStartWaiter, bool) {
		self.insufficientBalance = insufficientBalance
		return nil, false
	})
}

// A balance the app read: the available bytes, the bytes held in open
// transfers (returned when they close), whether the network has a
// subscription, and how long ago it was read, in milliseconds on the app's own
// clock (0 for a read that just came back; a negative age counts as 0). The
// app may tell the same read again: every read it makes should come here, so
// the latch sees a balance that comes back.
func (self *ConnectStartGate) SetAccountBalance(
	availableByteCount int64,
	openTransferByteCount int64,
	pro bool,
	readAgeMillis int64,
) {
	self.update(func(now time.Time) (*connectStartWaiter, bool) {
		readTime := now
		if 0 < readAgeMillis {
			readTime = now.Add(-time.Duration(readAgeMillis) * time.Millisecond)
		}
		self.setBalanceWithLock(availableByteCount, openTransferByteCount, pro, readTime)
		return nil, false
	})
}

// The app's own word that the network is Pro (a supporter), before or beside a
// balance read: a supporter is never blocked.
func (self *ConnectStartGate) SetAccountPro(pro bool) {
	self.update(func(now time.Time) (*connectStartWaiter, bool) {
		self.pro = pro
		return nil, false
	})
}

// A purchase is being confirmed (the poll after a checkout): the balance is
// about to change, and nothing is blocked meanwhile.
func (self *ConnectStartGate) SetConfirmingPurchase(confirmingPurchase bool) {
	self.update(func(now time.Time) (*connectStartWaiter, bool) {
		self.confirmingPurchase = confirmingPurchase
		return nil, false
	})
}

// The account is out of balance as the gate knows it: the contract status
// refuses, or refused and nothing has shown it over since (the latch), and the
// network is not a supporter, with no purchase being confirmed. A connect
// gesture is blocked while it holds, unless a stale balance read first shows it
// is over.
func (self *ConnectStartGate) GetOutOfBalance() bool {
	state, _ := self.stateAndVersion()
	return state.outOfBalance
}

// A connect gesture waits on the balance read: show connecting.
func (self *ConnectStartGate) GetStartWaiting() bool {
	state, _ := self.stateAndVersion()
	return state.startWaiting
}

// The last balance read has nothing left, none available and none held in open
// transfers, whatever its age, and the network is not a supporter, with no
// purchase being confirmed and no gesture waiting on a read of it. With
// GetOutOfBalance, what a connect control shows the upgrade for
// (ConnectMainControlFor); a gesture is blocked on it only while it is fresh.
func (self *ConnectStartGate) GetBalanceExhausted() bool {
	state, _ := self.stateAndVersion()
	return state.balanceExhausted
}

// Reads the account balance again when the last read is older than
// BalanceMaxAge, or there is none: for a surface that shows the upgrade on it,
// or is about to be tapped (a tray or tile opening). Nothing while a read runs,
// or for BalanceMaxAge after one failed. No gesture waits on it; the balance
// reaches the state and the listeners.
func (self *ConnectStartGate) RefreshBalanceIfStale() {
	var fetchGeneration uint64
	var fetchSignInGeneration uint64
	startFetch := false
	self.update(func(now time.Time) (*connectStartWaiter, bool) {
		if self.fetchInFlight || self.balanceFreshWithLock(now) || self.readFailedRecentlyWithLock(now) {
			return nil, false
		}
		self.fetchInFlight = true
		self.fetchGeneration += 1
		fetchGeneration = self.fetchGeneration
		fetchSignInGeneration = self.signInGeneration
		startFetch = true
		return nil, false
	})
	if startFetch {
		self.fetch(fetchGeneration, fetchSignInGeneration)
	}
}

// The contract status refuses, or refused and nothing has shown it over since
// (the latch), whatever the plan: what a notice of the refusal follows, where
// GetOutOfBalance is what a gesture meets.
func (self *ConnectStartGate) GetInsufficientBalance() bool {
	self.stateAndVersion()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.insufficientBalance || self.latch.latched
}

func (self *ConnectStartGate) AddChangeListener(listener ConnectStartGateListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// The state and its count, after a change of sign-in is applied.
func (self *ConnectStartGate) stateAndVersion() (connectStartGateState, uint64) {
	self.update(func(now time.Time) (*connectStartWaiter, bool) {
		return nil, false
	})
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.notifiedState, self.version
}

func (self *ConnectStartGate) addObserver(observer connectStartGateObserver) Sub {
	callbackId := self.observers.Add(observer)
	return newSub(func() {
		self.observers.Remove(callbackId)
	})
}

// A connect view controller's report of providers attached to its connection.
// The report of a controller that closed is dropped.
func (self *ConnectStartGate) reportProvidersConnected(
	reporter *ConnectViewController,
	providersConnected bool,
	version uint64,
) {
	self.update(func(now time.Time) (*connectStartWaiter, bool) {
		if reporter.startGateDetached.Load() {
			return nil, false
		}
		if report, ok := self.providersReports[reporter]; ok && version <= report.version {
			return nil, false
		}
		self.providersReports[reporter] = connectProvidersReport{
			providersConnected: providersConnected,
			version:            version,
		}
		return nil, false
	})
}

func (self *ConnectStartGate) removeReporter(reporter *ConnectViewController) {
	self.update(func(now time.Time) (*connectStartWaiter, bool) {
		delete(self.providersReports, reporter)
		return nil, false
	})
}

// Reads the balance, for the waiting gesture or a refresh, bounded by the
// timeout. A read that ends after its timeout still counts as a balance of its
// sign-in.
func (self *ConnectStartGate) fetch(generation uint64, signInGeneration uint64) {
	stopTimeout := self.afterFunc(self.settings.BalanceFetchTimeout, func() {
		self.fetchSettled(generation, signInGeneration, nil, errConnectStartGateFetchTimeout)
	})
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.fetchInFlight && self.fetchGeneration == generation {
			self.stopFetchTimeout = stopTimeout
		}
	}()
	self.fetchFunc(func(result *SubscriptionBalanceResult, err error) {
		self.fetchSettled(generation, signInGeneration, result, err)
	})
}

func (self *ConnectStartGate) fetchSettled(
	generation uint64,
	signInGeneration uint64,
	result *SubscriptionBalanceResult,
	err error,
) {
	var stopTimeout func() bool
	self.update(func(now time.Time) (*connectStartWaiter, bool) {
		if signInGeneration != self.signInGeneration {
			// the last account's balance
			return nil, false
		}
		read := err == nil && result != nil
		if read {
			self.setBalanceWithLock(
				result.BalanceByteCount,
				result.OpenTransferByteCount,
				result.CurrentSubscription != nil,
				now,
			)
		}
		if !self.fetchInFlight || self.fetchGeneration != generation {
			// the timeout gave up on this read already
			return nil, false
		}
		self.fetchInFlight = false
		stopTimeout = self.stopFetchTimeout
		self.stopFetchTimeout = nil
		if read {
			self.fetchFailTime = time.Time{}
		} else {
			self.log.Infof("[gate]balance read failed: %s\n", err)
			self.fetchFailTime = now
		}
		return nil, true
	})
	if stopTimeout != nil {
		stopTimeout()
	}
}

// Applies one change, and what follows from it: a new sign-in's fresh start,
// the latch, the waiting gesture's answer once no read is needed (or the read
// for it `settled`), and the listeners. `mutate` returns a waiter it ended,
// which hears ENDED.
func (self *ConnectStartGate) update(mutate func(now time.Time) (ended *connectStartWaiter, settled bool)) {
	signInGeneration := self.signInFunc()
	var signedOut *connectStartWaiter
	var ended *connectStartWaiter
	var stopTimeout func() bool
	var answered *connectStartWaiter
	var admission string
	var state connectStartGateState
	var version uint64
	notify := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return
		}
		if signInGeneration != self.signInGeneration {
			signedOut, stopTimeout = self.signInWithLock(signInGeneration)
		}
		now := self.nowFunc()
		var settled bool
		ended, settled = mutate(now)
		self.latch.observe(
			self.insufficientBalance,
			self.providersConnectedWithLock(),
			self.balanceKnown,
			self.availableByteCount,
		)
		if self.waiter != nil {
			decision, fetch := self.decideWithLock(now, settled)
			if !fetch {
				answered = self.waiter
				admission = decision
				self.waiter = nil
			}
		}
		state, version, notify = self.stateChangedWithLock()
	}()
	if stopTimeout != nil {
		stopTimeout()
	}
	for _, waiter := range []*connectStartWaiter{signedOut, ended} {
		if waiter != nil && waiter.callback != nil {
			waiter.callback.ConnectAdmissionAnswered(ConnectAdmissionEnded)
		}
	}
	if answered != nil {
		if admission == ConnectAdmissionBlocked {
			self.log.Infof("[gate]%s blocked: out of balance\n", answered.gesture)
		}
		if answered.callback != nil {
			answered.callback.ConnectAdmissionAnswered(admission)
		}
	}
	if notify {
		self.notify(state, version)
	}
}

// A sign-out or another sign-in of the space: the account state was the last
// account's, and starts over. A gesture waiting on its balance ends, and a read
// still running for it counts for nothing.
func (self *ConnectStartGate) signInWithLock(signInGeneration uint64) (*connectStartWaiter, func() bool) {
	self.signInGeneration = signInGeneration
	ended := self.waiter
	self.waiter = nil
	stopTimeout := self.stopFetchTimeout
	self.stopFetchTimeout = nil
	self.fetchInFlight = false
	self.fetchGeneration += 1
	self.fetchFailTime = time.Time{}
	self.latch.reset()
	self.insufficientBalance = false
	clear(self.providersReports)
	self.balanceKnown = false
	self.availableByteCount = 0
	self.openTransferByteCount = 0
	self.balancePro = false
	self.balanceTime = time.Time{}
	self.pro = false
	self.confirmingPurchase = false
	return ended, stopTimeout
}

// The answer for a connect gesture at `now`, or fetch when the balance must be
// read first. `settled`: the read for the waiting gesture just ended, so it
// decides on what there is.
func (self *ConnectStartGate) decideWithLock(now time.Time, settled bool) (admission string, fetch bool) {
	if self.supporterWithLock() || self.confirmingPurchase {
		return ConnectAdmissionAdmitted, false
	}
	// a refusal on the live connection is the freshest word on the balance
	if self.insufficientBalance {
		return ConnectAdmissionBlocked, false
	}
	balanceFresh := self.balanceFreshWithLock(now)
	if !settled && !balanceFresh && !self.readFailedRecentlyWithLock(now) {
		return "", true
	}
	if self.latch.latched {
		return ConnectAdmissionBlocked, false
	}
	// nothing left, read lately: an old zero never blocks
	if balanceFresh && self.balanceEmptyWithLock() {
		return ConnectAdmissionBlocked, false
	}
	return ConnectAdmissionAdmitted, false
}

// A balance read in the last BalanceMaxAge.
func (self *ConnectStartGate) balanceFreshWithLock(now time.Time) bool {
	return self.balanceKnown && connectStartGateWithin(self.balanceTime, now, self.settings.BalanceMaxAge)
}

// The gate's own read failed or timed out in the last BalanceMaxAge.
func (self *ConnectStartGate) readFailedRecentlyWithLock(now time.Time) bool {
	return !self.fetchFailTime.IsZero() && connectStartGateWithin(self.fetchFailTime, now, self.settings.BalanceMaxAge)
}

// The last balance read has nothing available and nothing held in open
// transfers, whatever its age.
func (self *ConnectStartGate) balanceEmptyWithLock() bool {
	return self.balanceKnown && self.availableByteCount <= 0 && self.openTransferByteCount <= 0
}

// A balance read at `readTime`. One older than the balance the gate has is
// not news, and is dropped.
func (self *ConnectStartGate) setBalanceWithLock(
	availableByteCount int64,
	openTransferByteCount int64,
	pro bool,
	readTime time.Time,
) {
	if self.balanceKnown && readTime.Before(self.balanceTime) {
		return
	}
	self.balanceKnown = true
	self.availableByteCount = availableByteCount
	self.openTransferByteCount = openTransferByteCount
	self.balancePro = pro
	self.balanceTime = readTime
}

func (self *ConnectStartGate) supporterWithLock() bool {
	return self.pro || (self.balanceKnown && self.balancePro)
}

func (self *ConnectStartGate) outOfBalanceWithLock() bool {
	if self.supporterWithLock() || self.confirmingPurchase {
		return false
	}
	return self.insufficientBalance || self.latch.latched
}

func (self *ConnectStartGate) balanceExhaustedWithLock() bool {
	// a gesture waiting on the read is decided by it, and shows connecting
	if self.supporterWithLock() || self.confirmingPurchase || self.waiter != nil {
		return false
	}
	return self.balanceEmptyWithLock()
}

func (self *ConnectStartGate) providersConnectedWithLock() bool {
	for _, report := range self.providersReports {
		if report.providersConnected {
			return true
		}
	}
	return false
}

// The state now, and whether it changed since the listeners last heard it.
func (self *ConnectStartGate) stateChangedWithLock() (connectStartGateState, uint64, bool) {
	state := connectStartGateState{
		outOfBalance:       self.outOfBalanceWithLock(),
		startWaiting:       self.waiter != nil,
		balanceExhausted:   self.balanceExhaustedWithLock(),
		confirmingPurchase: self.confirmingPurchase,
	}
	if state == self.notifiedState {
		return state, self.version, false
	}
	self.notifiedState = state
	self.version += 1
	return state, self.version, true
}

func (self *ConnectStartGate) notify(state connectStartGateState, version uint64) {
	for _, observer := range self.observers.Get() {
		connect.HandleError(func() {
			observer.startGateChanged(state, version)
		})
	}
	for _, listener := range self.listeners.Get() {
		connect.HandleError(func() {
			listener.ConnectStartGateChanged()
		})
	}
}

// Ends the gate with its space: the waiting gesture hears ENDED, and from here
// on every gesture is admitted, since there is no space left to connect in.
func (self *ConnectStartGate) close() {
	var ended *connectStartWaiter
	var stopTimeout func() bool
	var state connectStartGateState
	var version uint64
	notify := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return
		}
		ended = self.waiter
		self.waiter = nil
		state, version, notify = self.stateChangedWithLock()
		self.closed = true
		stopTimeout = self.stopFetchTimeout
		self.stopFetchTimeout = nil
	}()
	self.cancel()
	if stopTimeout != nil {
		stopTimeout()
	}
	if ended != nil && ended.callback != nil {
		ended.callback.ConnectAdmissionAnswered(ConnectAdmissionEnded)
	}
	if notify {
		self.notify(state, version)
	}
}

// Whether `at` is at most `maxAge` before `now`, by both clocks: the monotonic
// one stops in sleep on some platforms, and the wall clock can be set back, so
// a time either clock puts in the future or too far back is not within.
func connectStartGateWithin(at time.Time, now time.Time, maxAge time.Duration) bool {
	age := now.Sub(at)
	wallAge := now.Round(0).Sub(at.Round(0))
	return 0 <= age && age <= maxAge && 0 <= wallAge && wallAge <= maxAge
}
