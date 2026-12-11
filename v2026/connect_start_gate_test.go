//go:build !ios_extension

// The start gate (owner, 2026-12-08: "Fix now, through the SDK"). Before it,
// each app kept its own start-connect gate, and they disagreed:
//   - after the user disconnected a held, out-of-balance session, android and
//     apple read the contract status, which the device clears with the
//     disconnect, and started a tunnel that was held again (windows and linux
//     latched out of balance);
//   - while held and connected, picking another location switched it on
//     android, apple and linux (windows showed the upgrade prompt).
//
// The gate runs on a manual clock, a balance read the test answers and a
// timeout the test fires, never on real time.
package sdk

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

const testingStartGateMib = int64(1024 * 1024)

// The balance reads the gate asked for, answered by the test.
type testingStartGateFetches struct {
	stateLock sync.Mutex
	callbacks []func(result *SubscriptionBalanceResult, err error)
}

func (self *testingStartGateFetches) fetch(callback func(result *SubscriptionBalanceResult, err error)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.callbacks = append(self.callbacks, callback)
}

func (self *testingStartGateFetches) count() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.callbacks)
}

func (self *testingStartGateFetches) answer(i int, result *SubscriptionBalanceResult, err error) {
	self.stateLock.Lock()
	callback := self.callbacks[i]
	self.stateLock.Unlock()
	callback(result, err)
}

// The read timeouts the gate set, fired by the test.
type testingStartGateTimers struct {
	stateLock sync.Mutex
	fs        []func()
}

func (self *testingStartGateTimers) after(timeout time.Duration, f func()) func() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.fs = append(self.fs, f)
	return func() bool { return true }
}

func (self *testingStartGateTimers) fire(i int) {
	self.stateLock.Lock()
	f := self.fs[i]
	self.stateLock.Unlock()
	f()
}

// The answers a waiting gesture's callback heard.
type testingAdmissionAnswers struct {
	stateLock  sync.Mutex
	admissions []string
}

func (self *testingAdmissionAnswers) ConnectAdmissionAnswered(admission string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.admissions = append(self.admissions, admission)
}

func (self *testingAdmissionAnswers) get() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.admissions...)
}

func testingAssertAnswers(t *testing.T, answers *testingAdmissionAnswers, expected ...string) {
	t.Helper()
	got := answers.get()
	if len(got) != len(expected) {
		t.Fatalf("answers %v, expected %v", got, expected)
	}
	for i := range got {
		if got[i] != expected[i] {
			t.Fatalf("answers %v, expected %v", got, expected)
		}
	}
}

func testingAssertAdmission(t *testing.T, admission string, expected string) {
	t.Helper()
	if admission != expected {
		t.Fatalf("admission %s, expected %s", admission, expected)
	}
}

// The sign-ins of a space, moved on by the test.
type testingStartGateSignIn struct {
	generation atomic.Uint64
}

func (self *testingStartGateSignIn) get() uint64 {
	return self.generation.Load()
}

func testingNewConnectStartGate(
	clock *testingConnectClock,
) (*ConnectStartGate, *testingStartGateFetches, *testingStartGateTimers, *testingStartGateSignIn) {
	fetches := &testingStartGateFetches{}
	timers := &testingStartGateTimers{}
	signIn := &testingStartGateSignIn{}
	gate := newConnectStartGateWithSettings(
		context.Background(),
		defaultConnectStartGateSettings(),
		connect.DefaultLogger(),
		clock.Now,
		signIn.get,
		fetches.fetch,
		timers.after,
	)
	return gate, fetches, timers, signIn
}

// A controller key for the gate's providers reports, with no device behind it.
func testingStartGateReporter() *ConnectViewController {
	return &ConnectViewController{}
}

// Held out of balance, then the user's Disconnect: the device clears the
// contract status with the destination, and a new Connect is still blocked,
// with only reserved bytes left (an empty-account check alone admits that).
func TestConnectStartGateLatchHoldsAcrossDisconnect(t *testing.T) {
	clock := newTestingConnectClock()
	gate, fetches, _, _ := testingNewConnectStartGate(clock)
	defer gate.close()
	reporter := testingStartGateReporter()

	// connected, and the balance runs out: available gone, some still reserved
	gate.SetAccountBalance(0, 200*testingStartGateMib, false, 0)
	gate.reportProvidersConnected(reporter, true, 1)
	gate.SetContractInsufficientBalance(true)
	if !gate.GetOutOfBalance() {
		t.Fatalf("held: not out of balance")
	}

	// the user's Disconnect is admitted; the connection's report and the
	// device's contract status follow it
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureDisconnect, nil), ConnectAdmissionAdmitted)
	gate.reportProvidersConnected(reporter, false, 2)
	gate.SetContractInsufficientBalance(false)

	if !gate.GetOutOfBalance() {
		t.Fatalf("the cleared contract status lifted out of balance")
	}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, nil), ConnectAdmissionBlocked)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureTray, nil), ConnectAdmissionBlocked)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureLocation, nil), ConnectAdmissionBlocked)
	if fetches.count() != 0 {
		t.Fatalf("a fresh balance read again: %d reads", fetches.count())
	}
}

// A latch outlives a stale balance too: the read first, and a read with no
// rise keeps it. Only a balance above the lowest read since lifts it.
func TestConnectStartGateLatchEndsOnBalanceRise(t *testing.T) {
	clock := newTestingConnectClock()
	gate, fetches, _, _ := testingNewConnectStartGate(clock)
	defer gate.close()

	gate.SetAccountBalance(5*testingStartGateMib, 0, false, 0)
	gate.SetContractInsufficientBalance(true)
	gate.SetContractInsufficientBalance(false)

	// a minute on, the balance is read before the gesture is answered
	clock.advance(61 * time.Second)
	answers := &testingAdmissionAnswers{}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, answers), ConnectAdmissionWaiting)
	if !gate.GetStartWaiting() || fetches.count() != 1 {
		t.Fatalf("waiting %t, reads %d", gate.GetStartWaiting(), fetches.count())
	}
	fetches.answer(0, &SubscriptionBalanceResult{BalanceByteCount: 5 * testingStartGateMib}, nil)
	testingAssertAnswers(t, answers, ConnectAdmissionBlocked)
	if gate.GetStartWaiting() || !gate.GetOutOfBalance() {
		t.Fatalf("waiting %t, out of balance %t", gate.GetStartWaiting(), gate.GetOutOfBalance())
	}

	// the daily refill, a redeemed code or a purchase
	gate.SetAccountBalance(500*testingStartGateMib, 0, false, 0)
	if gate.GetOutOfBalance() {
		t.Fatalf("a rise kept the latch")
	}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, nil), ConnectAdmissionAdmitted)
}

// A connection whose providers attach with the contract status clear ends the
// latch; one whose providers stay attached while refused does not.
func TestConnectStartGateLatchEndsOnProvidersAttached(t *testing.T) {
	clock := newTestingConnectClock()
	gate, _, _, _ := testingNewConnectStartGate(clock)
	defer gate.close()
	reporter := testingStartGateReporter()

	gate.SetAccountBalance(0, 100*testingStartGateMib, false, 0)
	gate.reportProvidersConnected(reporter, true, 1)
	gate.SetContractInsufficientBalance(true)
	if !gate.GetOutOfBalance() {
		t.Fatalf("attached providers kept a refusal from latching")
	}
	gate.reportProvidersConnected(reporter, false, 2)
	gate.SetContractInsufficientBalance(false)
	if !gate.GetOutOfBalance() {
		t.Fatalf("latch lost")
	}
	// a late report of the connection before is dropped
	gate.reportProvidersConnected(reporter, true, 1)
	if !gate.GetOutOfBalance() {
		t.Fatalf("a stale report ended the latch")
	}

	gate.reportProvidersConnected(reporter, true, 3)
	if gate.GetOutOfBalance() {
		t.Fatalf("providers attached with the status clear kept the latch")
	}
}

// Held and connected, another location is a new connect: blocked at once,
// whatever the age of the balance, with no read.
func TestConnectStartGateLocationSwitchWhileHeld(t *testing.T) {
	clock := newTestingConnectClock()
	gate, fetches, _, _ := testingNewConnectStartGate(clock)
	defer gate.close()
	reporter := testingStartGateReporter()

	gate.SetAccountBalance(0, 300*testingStartGateMib, false, 0)
	gate.reportProvidersConnected(reporter, true, 1)
	gate.SetContractInsufficientBalance(true)
	clock.advance(10 * time.Minute)

	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureLocation, nil), ConnectAdmissionBlocked)
	if fetches.count() != 0 || gate.GetStartWaiting() {
		t.Fatalf("reads %d, waiting %t", fetches.count(), gate.GetStartWaiting())
	}
}

// Disconnect is admitted whatever the gate holds: held, latched, waiting on a
// read, closed. It ends a waiting gesture, which starts nothing.
func TestConnectStartGateDisconnectAlwaysAdmitted(t *testing.T) {
	clock := newTestingConnectClock()
	gate, fetches, _, _ := testingNewConnectStartGate(clock)

	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureDisconnect, nil), ConnectAdmissionAdmitted)

	gate.SetContractInsufficientBalance(true)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureDisconnect, nil), ConnectAdmissionAdmitted)

	gate.SetContractInsufficientBalance(false)
	if !gate.GetOutOfBalance() {
		t.Fatalf("not latched")
	}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureDisconnect, nil), ConnectAdmissionAdmitted)

	// a stale balance: the connect waits on its read, and the Disconnect ends it
	clock.advance(time.Hour)
	answers := &testingAdmissionAnswers{}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureHero, answers), ConnectAdmissionWaiting)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureDisconnect, nil), ConnectAdmissionAdmitted)
	testingAssertAnswers(t, answers, ConnectAdmissionEnded)
	if gate.GetStartWaiting() {
		t.Fatalf("still waiting")
	}
	// the read the ended gesture began answers nobody
	fetches.answer(0, &SubscriptionBalanceResult{BalanceByteCount: 500 * testingStartGateMib}, nil)
	testingAssertAnswers(t, answers, ConnectAdmissionEnded)

	gate.close()
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureDisconnect, nil), ConnectAdmissionAdmitted)
}

// A fresh balance decides a start at once, with no read: nothing available and
// nothing reserved blocks, anything left admits.
func TestConnectStartGateFreshBalanceStart(t *testing.T) {
	clock := newTestingConnectClock()
	gate, fetches, _, _ := testingNewConnectStartGate(clock)
	defer gate.close()

	gate.SetAccountBalance(0, 0, false, 0)
	clock.advance(59 * time.Second)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, nil), ConnectAdmissionBlocked)
	if gate.GetOutOfBalance() {
		t.Fatalf("an empty balance read latched out of balance")
	}

	gate.SetAccountBalance(0, 50*testingStartGateMib, false, 0)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, nil), ConnectAdmissionAdmitted)

	gate.SetAccountBalance(1, 0, false, 0)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureLocation, nil), ConnectAdmissionAdmitted)

	if fetches.count() != 0 {
		t.Fatalf("a fresh balance read again: %d reads", fetches.count())
	}
}

// The app tells a balance with its age: one read over a minute ago is stale
// and read again first, and an older read never replaces a newer one.
func TestConnectStartGateBalanceReadAge(t *testing.T) {
	clock := newTestingConnectClock()
	gate, fetches, _, _ := testingNewConnectStartGate(clock)
	defer gate.close()

	gate.SetAccountBalance(0, 0, false, 61_000)
	answers := &testingAdmissionAnswers{}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, answers), ConnectAdmissionWaiting)
	gate.SetAccountBalance(5*testingStartGateMib, 0, false, 0)
	testingAssertAnswers(t, answers, ConnectAdmissionAdmitted)

	// a cached empty read from before it is not news
	gate.SetAccountBalance(0, 0, false, 30_000)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, nil), ConnectAdmissionAdmitted)
	if fetches.count() != 1 {
		t.Fatalf("reads %d", fetches.count())
	}
}

// A stale balance is read first, and the gesture waits; an old zero never
// blocks on its own.
func TestConnectStartGateStaleBalanceReadsFirst(t *testing.T) {
	clock := newTestingConnectClock()
	gate, fetches, _, _ := testingNewConnectStartGate(clock)
	defer gate.close()
	listener := &testingStartGateListener{}
	defer gate.AddChangeListener(listener).Close()

	gate.SetAccountBalance(0, 0, false, 0)
	clock.advance(61 * time.Second)
	// the empty balance itself is a change (GetBalanceExhausted)
	changes := listener.count()
	answers := &testingAdmissionAnswers{}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, answers), ConnectAdmissionWaiting)
	if !gate.GetStartWaiting() || listener.count() != changes+1 {
		t.Fatalf("waiting %t, changes %d", gate.GetStartWaiting(), listener.count()-changes)
	}
	// the account was funded on the web since
	fetches.answer(0, &SubscriptionBalanceResult{BalanceByteCount: 2 * testingStartGateMib}, nil)
	testingAssertAnswers(t, answers, ConnectAdmissionAdmitted)
	if gate.GetStartWaiting() || listener.count() != changes+2 {
		t.Fatalf("waiting %t, changes %d", gate.GetStartWaiting(), listener.count()-changes)
	}

	// and an empty one read now blocks
	clock.advance(61 * time.Second)
	answers = &testingAdmissionAnswers{}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, answers), ConnectAdmissionWaiting)
	fetches.answer(1, &SubscriptionBalanceResult{}, nil)
	testingAssertAnswers(t, answers, ConnectAdmissionBlocked)
}

// A read that fails or times out does not block, and for a minute after it a
// gesture is answered without reading again. It never lifts a latch.
func TestConnectStartGateFailedReadAdmits(t *testing.T) {
	clock := newTestingConnectClock()
	gate, fetches, timers, _ := testingNewConnectStartGate(clock)
	defer gate.close()

	answers := &testingAdmissionAnswers{}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, answers), ConnectAdmissionWaiting)
	fetches.answer(0, nil, errors.New("unreachable"))
	testingAssertAnswers(t, answers, ConnectAdmissionAdmitted)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, nil), ConnectAdmissionAdmitted)
	if fetches.count() != 1 {
		t.Fatalf("reads %d", fetches.count())
	}

	// a read that never answers is given up at its timeout
	clock.advance(61 * time.Second)
	answers = &testingAdmissionAnswers{}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, answers), ConnectAdmissionWaiting)
	timers.fire(1)
	testingAssertAnswers(t, answers, ConnectAdmissionAdmitted)
	// its late answer still counts as a balance
	fetches.answer(1, &SubscriptionBalanceResult{}, nil)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, nil), ConnectAdmissionBlocked)

	// latched, a failed read keeps the latch
	gate.SetContractInsufficientBalance(true)
	gate.SetContractInsufficientBalance(false)
	clock.advance(61 * time.Second)
	answers = &testingAdmissionAnswers{}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, answers), ConnectAdmissionWaiting)
	fetches.answer(2, nil, errors.New("unreachable"))
	testingAssertAnswers(t, answers, ConnectAdmissionBlocked)
}

// A supporter and a purchase being confirmed are never blocked, and never
// wait on a read.
func TestConnectStartGateSupporterAndConfirmingAdmitted(t *testing.T) {
	clock := newTestingConnectClock()
	gate, fetches, _, _ := testingNewConnectStartGate(clock)
	defer gate.close()

	gate.SetContractInsufficientBalance(true)
	gate.SetAccountPro(true)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, nil), ConnectAdmissionAdmitted)
	if gate.GetOutOfBalance() {
		t.Fatalf("a supporter is out of balance")
	}
	// a supporter's refusal is a data limit, which its notice still follows
	if !gate.GetInsufficientBalance() {
		t.Fatalf("the refusal was lost")
	}
	gate.SetAccountPro(false)

	gate.SetConfirmingPurchase(true)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureLocation, nil), ConnectAdmissionAdmitted)
	gate.SetConfirmingPurchase(false)

	// a balance read that says Pro
	gate.SetAccountBalance(0, 0, true, 0)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureTray, nil), ConnectAdmissionAdmitted)
	if fetches.count() != 0 {
		t.Fatalf("reads %d", fetches.count())
	}
}

// One gesture waits at a time: a newer one ends the one before (it hears
// ENDED and starts nothing), and both share one read. A balance the app reads
// meanwhile answers the waiting one at once.
func TestConnectStartGateNewerGestureEndsWaiting(t *testing.T) {
	clock := newTestingConnectClock()
	gate, fetches, _, _ := testingNewConnectStartGate(clock)
	defer gate.close()

	first := &testingAdmissionAnswers{}
	second := &testingAdmissionAnswers{}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureLocation, first), ConnectAdmissionWaiting)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureLocation, second), ConnectAdmissionWaiting)
	testingAssertAnswers(t, first, ConnectAdmissionEnded)
	if fetches.count() != 1 {
		t.Fatalf("reads %d", fetches.count())
	}
	gate.SetAccountBalance(10*testingStartGateMib, 0, false, 0)
	testingAssertAnswers(t, second, ConnectAdmissionAdmitted)
	testingAssertAnswers(t, first, ConnectAdmissionEnded)
	fetches.answer(0, &SubscriptionBalanceResult{BalanceByteCount: 10 * testingStartGateMib}, nil)
	testingAssertAnswers(t, second, ConnectAdmissionAdmitted)

	// CancelStartWait ends one the same way
	clock.advance(61 * time.Second)
	third := &testingAdmissionAnswers{}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureTray, third), ConnectAdmissionWaiting)
	gate.CancelStartWait()
	testingAssertAnswers(t, third, ConnectAdmissionEnded)

	// and so does the space closing
	fourth := &testingAdmissionAnswers{}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureTray, fourth), ConnectAdmissionWaiting)
	gate.close()
	testingAssertAnswers(t, fourth, ConnectAdmissionEnded)
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureTray, nil), ConnectAdmissionAdmitted)
}

// A sign-out, or a sign-in to another network, starts the account state over:
// the last account's latch and balance say nothing of the next, a gesture
// waiting on the last account's balance ends, and that read counts for nothing.
func TestConnectStartGateSignInStartsOver(t *testing.T) {
	clock := newTestingConnectClock()
	gate, fetches, _, signIn := testingNewConnectStartGate(clock)
	defer gate.close()

	gate.SetContractInsufficientBalance(true)
	gate.SetContractInsufficientBalance(false)
	clock.advance(61 * time.Second)
	answers := &testingAdmissionAnswers{}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, answers), ConnectAdmissionWaiting)

	signIn.generation.Add(1)
	if gate.GetOutOfBalance() || gate.GetStartWaiting() {
		t.Fatalf("after a sign-in: out of balance %t, waiting %t", gate.GetOutOfBalance(), gate.GetStartWaiting())
	}
	testingAssertAnswers(t, answers, ConnectAdmissionEnded)
	fetches.answer(0, &SubscriptionBalanceResult{}, nil)
	if admission := gate.AdmitConnect(ConnectGestureConnectButton, nil); admission != ConnectAdmissionWaiting {
		t.Fatalf("the last account's balance decided: %s", admission)
	}
}

// Counts the gate's changes.
type testingStartGateListener struct {
	stateLock sync.Mutex
	changes   int
}

func (self *testingStartGateListener) ConnectStartGateChanged() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changes += 1
}

func (self *testingStartGateListener) count() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.changes
}

// The space's gate on the test's clock and reads, installed before any
// controller asks for it, and told the device's contract status the way every
// app tells it: from the device's listener.
func testingInstallConnectStartGate(
	t *testing.T,
	device *DeviceLocal,
	clock *testingConnectClock,
) (*ConnectStartGate, *testingStartGateFetches) {
	t.Helper()
	fetches := &testingStartGateFetches{}
	timers := &testingStartGateTimers{}
	signIn := &testingStartGateSignIn{}
	gate := newConnectStartGateWithSettings(
		device.Ctx(),
		defaultConnectStartGateSettings(),
		connect.DefaultLogger(),
		clock.Now,
		signIn.get,
		fetches.fetch,
		timers.after,
	)
	holder := &device.GetNetworkSpace().connectStartGate
	if installed, _ := holder.getOrMake(func() *ConnectStartGate { return gate }); installed != gate {
		t.Fatalf("the space made its gate already")
	}
	sub := device.AddContractStatusChangeListener(&testingStartGateContractFeed{gate: gate})
	t.Cleanup(sub.Close)
	return gate, fetches
}

// An app's contract status listener, which tells the gate.
type testingStartGateContractFeed struct {
	gate *ConnectStartGate
}

func (self *testingStartGateContractFeed) ContractStatusChanged(contractStatus *ContractStatus) {
	self.gate.SetContractInsufficientBalance(contractStatus != nil && contractStatus.InsufficientBalance)
}

// Waits for a delivered snapshot with the out-of-balance state. The wait is on
// the delivery, an event, with a bound only so a broken goroutine fails the
// test.
func (self *testingConnectSnapshotListener) awaitOutOfBalance(t *testing.T, outOfBalance bool) *ConnectSnapshot {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case snapshot := <-self.snapshots:
			if snapshot.OutOfBalance == outOfBalance {
				return snapshot
			}
		case <-timeout:
			t.Fatalf("no snapshot with out of balance %t was delivered", outOfBalance)
			return nil
		}
	}
}

// The composed path on a real device: a held connection, the user's
// Disconnect through the controller (the device clears the contract status,
// which is what android and apple read), and the next Connect is blocked.
func TestConnectViewControllerStartGateLatchAcrossDisconnect(t *testing.T) {
	clock := newTestingConnectClock()
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	gate, _ := testingInstallConnectStartGate(t, device, clock)
	gate.SetAccountBalance(0, 200*testingStartGateMib, false, 0)

	controller := newConnectViewControllerWithSettings(device.Ctx(), device, defaultConnectViewControllerSettings(), clock.Now)
	monitor := newTestingGridWindowMonitor()
	controller.testingWindowMonitor = monitor
	defer controller.Close()
	listener := newTestingConnectSnapshotListener()
	defer controller.AddSnapshotListener(listener).Close()

	testingAssertAdmission(t, controller.AdmitConnect(ConnectGestureConnectButton, nil), ConnectAdmissionAdmitted)
	controller.Connect(testingSpecificPreferenceLocation())
	device.updateContractStatus(testingContractErrorStatus(protocol.ContractError_InsufficientBalance))
	listener.awaitOutOfBalance(t, true)

	testingAssertAdmission(t, controller.AdmitConnect(ConnectGestureDisconnect, nil), ConnectAdmissionAdmitted)
	controller.Disconnect()
	if device.GetContractStatus().InsufficientBalance {
		t.Fatalf("the device kept the contract status past the disconnect")
	}
	if snapshot := controller.GetSnapshot(); !snapshot.OutOfBalance || snapshot.DisplayState != ConnectDisplayDisconnected {
		t.Fatalf("after the disconnect: %+v", *snapshot)
	}
	testingAssertAdmission(t, controller.AdmitConnect(ConnectGestureConnectButton, nil), ConnectAdmissionBlocked)

	// the latch is the space's: a controller opened later, the tray's or the
	// tile's, and a surface with none block the same
	other := newConnectViewControllerWithSettings(device.Ctx(), device, defaultConnectViewControllerSettings(), clock.Now)
	defer other.Close()
	if !other.GetSnapshot().OutOfBalance {
		t.Fatalf("a new controller lost the latch")
	}
	testingAssertAdmission(t, other.AdmitConnect(ConnectGestureTray, nil), ConnectAdmissionBlocked)
	testingAssertAdmission(t, device.GetNetworkSpace().GetConnectStartGate().AdmitConnect(ConnectGestureTray, nil), ConnectAdmissionBlocked)
}

// The composed path on a real device: connected with providers, then held.
// Another location is blocked, and the connection stays as it was.
func TestConnectViewControllerStartGateLocationSwitchWhileHeld(t *testing.T) {
	clock := newTestingConnectClock()
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	gate, fetches := testingInstallConnectStartGate(t, device, clock)
	gate.SetAccountBalance(0, 300*testingStartGateMib, false, 0)

	controller := newConnectViewControllerWithSettings(device.Ctx(), device, defaultConnectViewControllerSettings(), clock.Now)
	monitor := newTestingGridWindowMonitor()
	controller.testingWindowMonitor = monitor
	defer controller.Close()
	listener := newTestingConnectSnapshotListener()
	defer controller.AddSnapshotListener(listener).Close()

	location := testingSpecificPreferenceLocation()
	controller.Connect(location)
	testingSetMinSatisfied(monitor, true)
	providerIdA := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateAdded},
	})
	listener.awaitDisplayState(t, ConnectDisplayConnected)
	device.updateContractStatus(testingContractErrorStatus(protocol.ContractError_InsufficientBalance))
	listener.awaitOutOfBalance(t, true)

	testingAssertAdmission(t, controller.AdmitConnect(ConnectGestureLocation, nil), ConnectAdmissionBlocked)
	if fetches.count() != 0 {
		t.Fatalf("reads %d", fetches.count())
	}
	connectLocation := device.GetConnectLocation()
	if connectLocation == nil || !connectLocationTransportEqual(connectLocation, location) {
		t.Fatalf("the connection moved: %+v", connectLocation)
	}
	if status := controller.GetConnectionStatus(); status != Connected {
		t.Fatalf("status %s", status)
	}
	// the held connection's Disconnect stays
	testingAssertAdmission(t, controller.AdmitConnect(ConnectGestureDisconnect, nil), ConnectAdmissionAdmitted)
}

// The upgrade a connect control shows on the balance alone (owner, 2026-12-08:
// android's "Insufficient balance" in place of Connect, on every app): the last
// balance read with nothing left, whatever its age, never for a supporter or
// while a purchase is confirmed. A gesture still reads a stale one first.
func TestConnectStartGateBalanceExhausted(t *testing.T) {
	clock := newTestingConnectClock()
	gate, fetches, _, _ := testingNewConnectStartGate(clock)
	defer gate.close()

	if gate.GetBalanceExhausted() {
		t.Fatalf("exhausted with no balance read")
	}
	gate.SetAccountBalance(0, 0, false, 0)
	if !gate.GetBalanceExhausted() || gate.GetOutOfBalance() {
		t.Fatalf("an empty account: exhausted %t, out of balance %t", gate.GetBalanceExhausted(), gate.GetOutOfBalance())
	}
	clock.advance(10 * time.Minute)
	if !gate.GetBalanceExhausted() {
		t.Fatalf("a stale zero no longer shows")
	}
	// the gesture reads the stale zero first, as before, and the read decides
	// it: connecting meanwhile, not the upgrade
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, nil), ConnectAdmissionWaiting)
	if gate.GetBalanceExhausted() {
		t.Fatalf("exhausted while a gesture waits on the read")
	}
	fetches.answer(0, &SubscriptionBalanceResult{}, nil)
	if !gate.GetBalanceExhausted() {
		t.Fatalf("the read's zero does not show")
	}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureConnectButton, nil), ConnectAdmissionBlocked)

	gate.SetConfirmingPurchase(true)
	if gate.GetBalanceExhausted() {
		t.Fatalf("exhausted while a purchase is confirmed")
	}
	gate.SetConfirmingPurchase(false)
	gate.SetAccountPro(true)
	if gate.GetBalanceExhausted() {
		t.Fatalf("exhausted for a supporter")
	}
	gate.SetAccountPro(false)
	gate.SetAccountBalance(0, 1, false, 0)
	if gate.GetBalanceExhausted() {
		t.Fatalf("exhausted with bytes held in open transfers")
	}
	gate.SetAccountBalance(1, 0, false, 0)
	if gate.GetBalanceExhausted() {
		t.Fatalf("exhausted with bytes available")
	}
}

// A stale balance is read again for a surface that shows the upgrade on it or
// is about to be tapped (android's 60 s re-read, now the gate's): once, not
// while a read runs, and not for BalanceMaxAge after one failed. The read's
// balance reaches the state, and a gesture asked meanwhile waits on that read.
func TestConnectStartGateRefreshBalanceIfStale(t *testing.T) {
	clock := newTestingConnectClock()
	gate, fetches, timers, _ := testingNewConnectStartGate(clock)
	defer gate.close()
	listener := &testingStartGateListener{}
	defer gate.AddChangeListener(listener).Close()

	gate.SetAccountBalance(0, 0, false, 0)
	gate.RefreshBalanceIfStale()
	if fetches.count() != 0 {
		t.Fatalf("a fresh balance read again")
	}
	clock.advance(61 * time.Second)
	gate.RefreshBalanceIfStale()
	gate.RefreshBalanceIfStale()
	if fetches.count() != 1 || gate.GetStartWaiting() {
		t.Fatalf("reads %d, waiting %t", fetches.count(), gate.GetStartWaiting())
	}
	// a gesture meanwhile waits on the same read
	answers := &testingAdmissionAnswers{}
	testingAssertAdmission(t, gate.AdmitConnect(ConnectGestureTray, answers), ConnectAdmissionWaiting)
	if fetches.count() != 1 {
		t.Fatalf("a second read for the gesture: %d", fetches.count())
	}
	changes := listener.count()
	fetches.answer(0, &SubscriptionBalanceResult{BalanceByteCount: 5 * testingStartGateMib}, nil)
	testingAssertAnswers(t, answers, ConnectAdmissionAdmitted)
	if gate.GetBalanceExhausted() || listener.count() == changes {
		t.Fatalf("the read's balance did not reach the state: exhausted %t", gate.GetBalanceExhausted())
	}

	// a failed read holds the next one off for BalanceMaxAge
	clock.advance(61 * time.Second)
	gate.RefreshBalanceIfStale()
	if fetches.count() != 2 {
		t.Fatalf("reads %d", fetches.count())
	}
	timers.fire(1)
	gate.RefreshBalanceIfStale()
	if fetches.count() != 2 {
		t.Fatalf("read again right after a timeout: %d", fetches.count())
	}
	clock.advance(61 * time.Second)
	gate.RefreshBalanceIfStale()
	if fetches.count() != 3 {
		t.Fatalf("no read a minute after the failure: %d", fetches.count())
	}
}

// Waits for a delivered snapshot whose main control has `action`. The wait is
// on the delivery, an event, with a bound only so a broken goroutine fails the
// test.
func (self *testingConnectSnapshotListener) awaitMainControl(t *testing.T, action string) *ConnectSnapshot {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case snapshot := <-self.snapshots:
			if snapshot.MainControl.Action == action {
				return snapshot
			}
		case <-timeout:
			t.Fatalf("no snapshot with the main control %s was delivered", action)
			return nil
		}
	}
}

// The main control on a real device (owner, 2026-12-08: with nothing connected,
// out of balance shows the upgrade, never a disabled Connect): an empty
// account's balance, the latch after the user's Disconnect of a held
// connection, and a purchase being confirmed. A connection keeps its
// Disconnect.
func TestConnectViewControllerSnapshotUpgrade(t *testing.T) {
	clock := newTestingConnectClock()
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	gate, _ := testingInstallConnectStartGate(t, device, clock)

	controller := newConnectViewControllerWithSettings(device.Ctx(), device, defaultConnectViewControllerSettings(), clock.Now)
	monitor := newTestingGridWindowMonitor()
	controller.testingWindowMonitor = monitor
	defer controller.Close()
	listener := newTestingConnectSnapshotListener()
	defer controller.AddSnapshotListener(listener).Close()

	if control := controller.GetSnapshot().MainControl; control.Action != ConnectMainActionConnect || !control.Enabled {
		t.Fatalf("no balance read: %+v", *control)
	}
	// an empty account, before any connection
	gate.SetAccountBalance(0, 0, false, 0)
	if control := listener.awaitMainControl(t, ConnectMainActionUpgrade).MainControl; !control.Enabled {
		t.Fatalf("the upgrade is not taken: %+v", *control)
	}
	gate.SetAccountBalance(5*testingStartGateMib, 0, false, 0)
	listener.awaitMainControl(t, ConnectMainActionConnect)

	// held out of balance: the connection keeps its Disconnect
	gate.SetAccountBalance(0, 200*testingStartGateMib, false, 0)
	controller.Connect(testingSpecificPreferenceLocation())
	device.updateContractStatus(testingContractErrorStatus(protocol.ContractError_InsufficientBalance))
	if control := listener.awaitMainControl(t, ConnectMainActionDisconnect).MainControl; !control.Enabled {
		t.Fatalf("a held connection's Disconnect is not taken: %+v", *control)
	}
	// the user's Disconnect: the latch shows the upgrade
	controller.Disconnect()
	snapshot := listener.awaitMainControl(t, ConnectMainActionUpgrade)
	if !snapshot.OutOfBalance || !snapshot.MainControl.Enabled {
		t.Fatalf("after the disconnect: %+v %+v", *snapshot, *snapshot.MainControl)
	}

	// a purchase being confirmed: processing, no upgrade
	gate.SetConfirmingPurchase(true)
	if control := listener.awaitMainControl(t, ConnectMainActionConnect).MainControl; control.Enabled {
		t.Fatalf("a connect while a purchase is confirmed: %+v", *control)
	}
}
