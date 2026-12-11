//go:build !ios_extension

package sdk

// device_local_network_retry_test.go -- the device retries a failed connect by
// itself when the network changes (network_retry.go,
// device_local_network_retry.go): when the network comes back, moves to
// another network or changes quality; after the network has been quiet for the
// settle time; never while connecting, connected, disconnected, out of
// balance or with no network; never after the user's own disconnect, also
// after a restart; and with the gap between automatic retries doubling, which
// the user's own connect or a success starts over. The connect screen shows
// the retry and makes none of its own.
//
// A real device. The retry waits on a manual clock, so each test sets the
// times and fires the timers itself. The window's own give-up takes its
// outcome deadlines in real time, so the tests say which connection
// generation's window has failed instead.

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A manual clock for the retry: time moves only when the test moves it, and a
// timer runs only when the test moves past its due time.
type testingNetworkRetryClock struct {
	stateLock sync.Mutex
	now       time.Time
	timers    []*testingNetworkRetryTimer
	// the timeout of each timer armed, for a change that arrives on another
	// goroutine
	armed chan time.Duration
}

type testingNetworkRetryTimer struct {
	dueTime  time.Time
	callback func()
	done     bool
}

func newTestingNetworkRetryClock() *testingNetworkRetryClock {
	return &testingNetworkRetryClock{
		now:   time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
		armed: make(chan time.Duration, 256),
	}
}

func (self *testingNetworkRetryClock) clock() networkRetryClock {
	return networkRetryClock{
		now: func() time.Time {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.now
		},
		afterFunc: func(timeout time.Duration, callback func()) func() bool {
			timer := func() *testingNetworkRetryTimer {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				timer := &testingNetworkRetryTimer{
					dueTime:  self.now.Add(timeout),
					callback: callback,
				}
				self.timers = append(self.timers, timer)
				return timer
			}()
			select {
			case self.armed <- timeout:
			default:
			}
			return func() bool {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				stopped := !timer.done
				timer.done = true
				return stopped
			}
		},
	}
}

// Moves the time forward by duration and runs, in due order, each armed timer
// that comes due on the way.
func (self *testingNetworkRetryClock) advance(duration time.Duration) {
	endTime := func() time.Time {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.now.Add(duration)
	}()
	for {
		var next *testingNetworkRetryTimer
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			for _, timer := range self.timers {
				if timer.done || timer.dueTime.After(endTime) {
					continue
				}
				if next == nil || timer.dueTime.Before(next.dueTime) {
					next = timer
				}
			}
			if next == nil {
				self.now = endTime
				return
			}
			next.done = true
			if self.now.Before(next.dueTime) {
				self.now = next.dueTime
			}
		}()
		if next == nil {
			return
		}
		next.callback()
	}
}

// The timers armed that have neither run nor been stopped.
func (self *testingNetworkRetryClock) armedCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	count := 0
	for _, timer := range self.timers {
		if !timer.done {
			count += 1
		}
	}
	return count
}

// Forgets the timeouts of the timers armed so far.
func (self *testingNetworkRetryClock) drainArmed() {
	for {
		select {
		case <-self.armed:
		default:
			return
		}
	}
}

// Waits until a change that arrives on another goroutine arms a timer, and
// returns its timeout.
func (self *testingNetworkRetryClock) waitArmed(t *testing.T) time.Duration {
	t.Helper()
	select {
	case timeout := <-self.armed:
		return timeout
	case <-time.After(30 * time.Second):
		t.Fatal("the network change scheduled no retry")
		return 0
	}
}

func (self *networkRetry) testingSetClock(clock networkRetryClock) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.clock = clock
}

// A device whose host has told it there is a network, with its retry on a
// manual clock and its window's give-up set by the test.
type testingDeviceNetworkRetry struct {
	device   *DeviceLocal
	clock    *testingNetworkRetryClock
	location *ConnectLocation
	// the connection generation whose window gave up; 0 for none
	failedGeneration atomic.Int64
}

func newTestingDeviceNetworkRetry(t *testing.T, device *DeviceLocal) *testingDeviceNetworkRetry {
	t.Helper()
	retry := &testingDeviceNetworkRetry{
		device:   device,
		clock:    newTestingNetworkRetryClock(),
		location: testingSpecificPreferenceLocation(),
	}
	device.networkRetry.testingSetClock(retry.clock.clock())
	windowFailed := func() bool {
		return retry.failedGeneration.Load() == retry.generation()
	}
	device.testingNetworkRetryWindowFailed.Store(&windowFailed)
	// every app host reports the network
	retry.setOffline(t, false)
	return retry
}

func newTestingDeviceNetworkRetryFixture(t *testing.T) *testingDeviceNetworkRetry {
	t.Helper()
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	return newTestingDeviceNetworkRetry(t, testingPreferenceDevice(t, fixture))
}

// Waits until the device's retry has decided on every change noted so far:
// the host's report only notes a change, and the retry decides on its own
// goroutine (networkRetry.Run).
func (self *testingDeviceNetworkRetry) decided(t *testing.T) {
	t.Helper()
	retry := self.device.networkRetry
	timeout := time.After(30 * time.Second)
	for {
		notify, done := func() (<-chan struct{}, bool) {
			retry.stateLock.Lock()
			defer retry.stateLock.Unlock()
			return retry.decidedMonitor.NotifyChannel(), retry.noteSequence <= retry.decidedSequence
		}()
		if done {
			return
		}
		select {
		case <-notify:
		case <-timeout:
			t.Fatal("the retry never decided on the network change")
		}
	}
}

// The host reports a change of the network's quality, and the retry decides
// on it.
func (self *testingDeviceNetworkRetry) qualityChanged(t *testing.T) {
	t.Helper()
	self.device.NetworkQualityChanged()
	self.decided(t)
}

// The host reports whether there is a network, and the retry decides on it.
func (self *testingDeviceNetworkRetry) setOffline(t *testing.T, offline bool) {
	t.Helper()
	self.device.SetOffline(offline)
	self.decided(t)
}

// The device's connection generation: each connect starts one.
func (self *testingDeviceNetworkRetry) generation() int64 {
	self.device.stateLock.Lock()
	defer self.device.stateLock.Unlock()
	return self.device.connectionGeneration
}

// The current connection's window gives up: zero providers past both of its
// outcome deadlines, so the apps show Retry.
func (self *testingDeviceNetworkRetry) fail() {
	self.failedGeneration.Store(self.generation())
}

// The user connects, and the connect fails.
func (self *testingDeviceNetworkRetry) connectAndFail(t *testing.T) {
	t.Helper()
	self.device.Reconnect(self.location)
	if testingPreferenceConsumer(self.device) == nil {
		t.Fatal("the user's connect built no connection")
	}
	self.fail()
}

// Moves the clock forward and reports how many times the device connected
// again on the way.
func (self *testingDeviceNetworkRetry) advance(duration time.Duration) int {
	generation := self.generation()
	self.clock.advance(duration)
	return int(self.generation() - generation)
}

// The retry ran: one connect, to the same location, with a new connection.
func (self *testingDeviceNetworkRetry) requireRetry(t *testing.T, duration time.Duration, message string) {
	t.Helper()
	consumer := testingPreferenceConsumer(self.device)
	if connects := self.advance(duration); connects != 1 {
		t.Fatalf("%s: %d connects, expected 1", message, connects)
	}
	if next := testingPreferenceConsumer(self.device); next == nil || next == consumer {
		t.Fatalf("%s: the device did not connect again", message)
	}
	if !connectLocationValuesEqual(self.device.GetConnectLocation(), self.location) {
		t.Fatalf("%s: the retry connected somewhere else", message)
	}
}

// No retry ran.
func (self *testingDeviceNetworkRetry) requireNoRetry(t *testing.T, duration time.Duration, message string) {
	t.Helper()
	if connects := self.advance(duration); connects != 0 {
		t.Fatalf("%s: %d connects", message, connects)
	}
}

// The owner's example: the connect failed with no network (airplane mode),
// and the network comes back. One retry runs 2 s after the last change.
func TestDeviceNetworkRetryWhenTheNetworkComesBack(t *testing.T) {
	retry := newTestingDeviceNetworkRetryFixture(t)
	retry.setOffline(t, true)
	retry.connectAndFail(t)

	retry.requireNoRetry(t, time.Minute, "a retry ran with no network")
	retry.setOffline(t, false)
	retry.requireNoRetry(t, defaultNetworkRetrySettleTimeout-time.Millisecond, "a retry ran before the network settled")
	retry.requireRetry(t, time.Millisecond, "the network came back")
	retry.requireNoRetry(t, time.Hour, "one change ran more than one retry")
}

// A move to another network, type or interface, and a change of the network's
// quality, each retry a failed connect.
func TestDeviceNetworkRetryWhenTheNetworkMovesOrItsQualityChanges(t *testing.T) {
	retry := newTestingDeviceNetworkRetryFixture(t)
	retry.connectAndFail(t)

	retry.qualityChanged(t)
	retry.requireRetry(t, defaultNetworkRetrySettleTimeout, "the network's quality changed")

	// the retry fails as well, and the device moves to another network, which
	// the device takes on its own goroutine
	retry.fail()
	retry.clock.drainArmed()
	retry.device.NetworkChanged()
	// the second automatic retry waits for the gap after the first
	connect.AssertEqual(t, retry.clock.waitArmed(t), defaultNetworkRetryMinInterval)
	retry.requireNoRetry(t, defaultNetworkRetryMinInterval-time.Millisecond, "a retry ran inside the gap")
	retry.requireRetry(t, time.Millisecond, "the device moved to another network")
}

// A switch from Wi-Fi to cellular reports a burst of changes: the one retry
// runs once the network has been quiet for the settle time. A network that
// never goes quiet still gets its retry 10 s after the first change.
func TestDeviceNetworkRetryWaitsForTheNetworkToSettle(t *testing.T) {
	retry := newTestingDeviceNetworkRetryFixture(t)
	retry.connectAndFail(t)

	retry.qualityChanged(t)
	retry.requireNoRetry(t, 1500*time.Millisecond, "a retry ran inside the burst")
	retry.setOffline(t, true)
	retry.setOffline(t, false)
	retry.requireNoRetry(t, defaultNetworkRetrySettleTimeout-time.Millisecond, "a retry ran before the network was quiet")
	retry.requireRetry(t, time.Millisecond, "the burst ended")
	retry.requireNoRetry(t, time.Hour, "the burst ran more than one retry")

	// a change every second; the user's own connect first, so the gap does not
	// decide
	retry.connectAndFail(t)
	for range 9 {
		retry.qualityChanged(t)
		retry.requireNoRetry(t, time.Second, "a retry ran while the network kept changing")
	}
	retry.qualityChanged(t)
	retry.requireNoRetry(t, time.Second-time.Millisecond, "a retry ran before the longest wait")
	retry.requireRetry(t, time.Millisecond, "the network never went quiet")
}

// Only a failed connect retries: not while disconnected, connecting or
// connected, and never after the user's own disconnect.
func TestDeviceNetworkRetryOnlyWhileTheConnectFailed(t *testing.T) {
	retry := newTestingDeviceNetworkRetryFixture(t)

	retry.qualityChanged(t)
	if retry.clock.armedCount() != 0 {
		t.Fatal("a network change scheduled a retry while disconnected")
	}

	retry.device.Reconnect(retry.location)
	retry.qualityChanged(t)
	if retry.clock.armedCount() != 0 {
		t.Fatal("a network change scheduled a retry while connecting or connected")
	}

	// the connect fails, the network changes, and the user disconnects before
	// the retry runs
	retry.fail()
	retry.qualityChanged(t)
	if retry.clock.armedCount() != 1 {
		t.Fatal("the failed connect scheduled no retry")
	}
	retry.device.SetConnectLocation(nil)
	retry.requireNoRetry(t, time.Hour, "a retry ran after the user's disconnect")
	retry.setOffline(t, true)
	retry.setOffline(t, false)
	retry.qualityChanged(t)
	retry.requireNoRetry(t, time.Hour, "a retry ran after the user's disconnect")
	if retry.device.GetConnectLocation() != nil || testingPreferenceConsumer(retry.device) != nil {
		t.Fatal("the user's disconnect did not stand")
	}
}

// With no network the retry waits, whatever else changes, and runs when the
// network comes back.
func TestDeviceNetworkRetryWaitsForTheNetwork(t *testing.T) {
	retry := newTestingDeviceNetworkRetryFixture(t)
	retry.connectAndFail(t)

	retry.setOffline(t, true)
	retry.requireNoRetry(t, time.Minute, "a retry ran as the network went away")
	// the cell signal changes in a dead zone
	retry.qualityChanged(t)
	retry.requireNoRetry(t, time.Minute, "a retry ran with no network")
	retry.setOffline(t, false)
	retry.requireRetry(t, defaultNetworkRetrySettleTimeout, "the network came back")
}

// A network that keeps changing while the connect keeps failing: the gap
// between automatic retries starts at 10 s and doubles up to 5 minutes. The
// user's own connect starts the count over, and so does a connect that works.
func TestDeviceNetworkRetryBacksOff(t *testing.T) {
	retry := newTestingDeviceNetworkRetryFixture(t)
	retry.connectAndFail(t)

	for i, gap := range []time.Duration{
		0,
		10 * time.Second,
		20 * time.Second,
		40 * time.Second,
		80 * time.Second,
		160 * time.Second,
		5 * time.Minute,
		5 * time.Minute,
	} {
		if 0 < i {
			retry.fail()
		}
		// the change comes as the last retry runs, so the gap decides
		retry.qualityChanged(t)
		timeout := max(defaultNetworkRetrySettleTimeout, gap)
		retry.requireNoRetry(t, timeout-time.Millisecond, "a retry ran inside the gap")
		retry.requireRetry(t, time.Millisecond, "the gap passed")
	}

	// the user's own Retry starts the count over
	retry.connectAndFail(t)
	retry.qualityChanged(t)
	retry.requireRetry(t, defaultNetworkRetrySettleTimeout, "the count after the user's connect")

	// a connect that works starts it over too: what the window callback does
	// when a provider of the current window is added
	retry.fail()
	retry.qualityChanged(t)
	retry.requireRetry(t, defaultNetworkRetryMinInterval, "the second retry")
	retry.device.networkRetryConnected()
	retry.fail()
	retry.qualityChanged(t)
	retry.requireRetry(t, defaultNetworkRetrySettleTimeout, "the count after a connect that worked")
}

// Out of balance the apps show Upgrade, not Retry, and a connect cannot
// succeed: a network change retries nothing.
func TestDeviceNetworkRetrySkipsOutOfBalance(t *testing.T) {
	retry := newTestingDeviceNetworkRetryFixture(t)
	retry.connectAndFail(t)

	retry.device.netContractStatus.Store(&ContractStatus{InsufficientBalance: true})
	retry.qualityChanged(t)
	retry.requireNoRetry(t, time.Hour, "a retry ran out of balance")

	retry.device.netContractStatus.Store(&ContractStatus{})
	retry.qualityChanged(t)
	retry.requireRetry(t, defaultNetworkRetrySettleTimeout, "the balance is back")
}

// The retry connects only while the generation it saw fail is the current
// one. A connect or disconnect the user makes between the retry's check and
// its connect wins.
func TestDeviceNetworkRetryLosesToTheUserInBetween(t *testing.T) {
	retry := newTestingDeviceNetworkRetryFixture(t)
	retry.connectAndFail(t)
	failedGeneration := retry.generation()
	retry.device.SetConnectLocation(nil)
	if retry.device.networkRetryConnect(failedGeneration) {
		t.Fatal("the retry connected over the user's disconnect")
	}
	if retry.device.GetConnectLocation() != nil || testingPreferenceConsumer(retry.device) != nil {
		t.Fatal("the user's disconnect did not stand")
	}

	retry.connectAndFail(t)
	failedGeneration = retry.generation()
	other := testingSpecificPreferenceLocation()
	retry.device.Reconnect(other)
	if retry.device.networkRetryConnect(failedGeneration) {
		t.Fatal("the retry connected over the user's newer connect")
	}
	if !connectLocationValuesEqual(retry.device.GetConnectLocation(), other) {
		t.Fatal("the user's newer connect did not stand")
	}
}

// The user's disconnect is saved. Nothing retries after it, and after a
// restart of the app (a new device from the same saved state) nothing retries
// either: there is no connect to retry.
func TestDeviceNetworkRetryNothingAfterTheUsersDisconnectAcrossARestart(t *testing.T) {
	directory := t.TempDir()
	manager, fixture := testingPreferenceSpaceAt(t, directory)
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	if err := device.SetAutoSave(true); err != nil {
		t.Fatal(err)
	}
	retry := newTestingDeviceNetworkRetry(t, device)
	retry.connectAndFail(t)
	retry.qualityChanged(t)
	retry.device.SetConnectLocation(nil)
	retry.requireNoRetry(t, time.Hour, "a retry ran after the user's disconnect")
	if stored, err := fixture.localState.LoadConnectLocation(); err != nil || stored != nil {
		t.Fatal("the user's disconnect was not saved")
	}

	// the app restarts
	testingJoinPreferenceDevice(t, device)
	manager.Close()
	_, fresh := testingPreferenceSpaceAt(t, directory)
	restarted := newTestingDeviceNetworkRetry(t, testingPreferenceDevice(t, fresh))
	if _, err := restarted.device.Load(); err != nil {
		t.Fatal(err)
	}
	restarted.fail()
	restarted.setOffline(t, true)
	restarted.setOffline(t, false)
	restarted.qualityChanged(t)
	restarted.clock.drainArmed()
	restarted.device.NetworkChanged()
	restarted.requireNoRetry(t, time.Hour, "a retry ran after a restart that followed the user's disconnect")
	if restarted.clock.armedCount() != 0 || restarted.device.GetConnectLocation() != nil ||
		testingPreferenceConsumer(restarted.device) != nil {
		t.Fatal("the restarted device retried a connect the user had ended")
	}
}

// A device that saves its own preferences retries the same way, and saves
// nothing for it: the location is the one already saved.
func TestDeviceNetworkRetryWithAutoSave(t *testing.T) {
	retry := newTestingDeviceNetworkRetryFixture(t)
	if err := retry.device.SetAutoSave(true); err != nil {
		t.Fatal(err)
	}
	retry.connectAndFail(t)
	saved := retry.device.GetLastLocalStateSaveResult()
	retry.qualityChanged(t)
	retry.requireRetry(t, defaultNetworkRetrySettleTimeout, "the network's quality changed")
	if retry.device.GetLastLocalStateSaveResult() != saved {
		t.Fatal("the retry wrote the saved connect again")
	}
}

// The connect screen shows the device's retry as it shows Retry: the screen
// that showed the failure shows the new connect in progress. The screen does
// not retry on its own, so there is one retrier: with the device's window not
// failed, a screen that shows the failure retries nothing.
func TestDeviceNetworkRetryTheScreenFollows(t *testing.T) {
	retry := newTestingDeviceNetworkRetryFixture(t)
	controller := testingPreferenceController(t, retry.device)
	monitor := controller.testingWindowMonitor.(*testing_gridWindowMonitor)
	setWindow := func(windowExpandEvent connect.WindowExpandEvent, emit bool) {
		func() {
			monitor.mu.Lock()
			defer monitor.mu.Unlock()
			monitor.windowExpandEvent = windowExpandEvent
		}()
		if emit {
			monitor.emit(map[connect.Id]*connect.ProviderEvent{})
		}
	}

	controller.Connect(retry.location)
	setWindow(connect.WindowExpandEvent{TargetSize: 2, Failed: true}, true)
	if status := controller.GetConnectionStatus(); status != ConnectFailed {
		t.Fatalf("the failed window shows %s", status)
	}
	// only the screen saw the failure: nothing retries
	retry.qualityChanged(t)
	retry.requireNoRetry(t, time.Hour, "the screen retried on its own")
	if status := controller.GetConnectionStatus(); status != ConnectFailed {
		t.Fatalf("the screen shows %s, not the failure", status)
	}

	// the device's window gave up too: the device retries, and the screen
	// shows the new connect, whose window has not failed
	retry.fail()
	retry.qualityChanged(t)
	setWindow(connect.WindowExpandEvent{TargetSize: 2}, false)
	retry.requireRetry(t, defaultNetworkRetrySettleTimeout, "the network's quality changed")
	if status := controller.GetConnectionStatus(); status != DestinationSet && status != Connecting {
		t.Fatalf("the screen shows %s after the device's retry", status)
	}
}

// The gap after the n-th automatic retry, as the settings say it.
func TestNetworkRetryInterval(t *testing.T) {
	settings := defaultNetworkRetrySettings()
	retry := newNetworkRetry(settings, newTestingNetworkRetryClock().clock(), networkRetryOwner{})
	for _, c := range []struct {
		retryCount int
		interval   time.Duration
	}{
		{1, 10 * time.Second},
		{2, 20 * time.Second},
		{3, 40 * time.Second},
		{4, 80 * time.Second},
		{5, 160 * time.Second},
		{6, 5 * time.Minute},
		{100, 5 * time.Minute},
	} {
		retry.retryCount = c.retryCount
		if interval := retry.intervalWithLock(); interval != c.interval {
			t.Errorf("after %d retries the gap is %s, expected %s", c.retryCount, interval, c.interval)
		}
	}

	// no cap: the gap keeps doubling, and stops growing past a day
	settings.MaxInterval = 0
	retry.retryCount = 1000
	if interval := retry.intervalWithLock(); interval < 24*time.Hour || 48*time.Hour < interval {
		t.Errorf("an uncapped gap reads %s", interval)
	}
	// no gap
	settings.MinInterval = 0
	if interval := retry.intervalWithLock(); interval != 0 {
		t.Errorf("a zero gap reads %s", interval)
	}
}

// A host's network report never waits on the device's state, which a
// destination change holds while it builds its window (DeviceLocal.SetOffline,
// DeviceLocal.NetworkQualityChanged). The retry only notes the change, and its
// own goroutine asks the device. The quality report also reaches connect's
// clients, and a client joins that list only once it is built, so the report
// never reads a client that the rebuild is still making.
func TestDeviceNetworkRetryReportsReturnWhileADestinationChangeHoldsStateLock(t *testing.T) {
	held := newHeldDestinationDeviceWithProvider(t, true)
	device := held.device
	device.SetOffline(false)

	release, reconnectDone := held.holdReconnect(t)
	for _, c := range []struct {
		name   string
		report func()
	}{
		{"SetOffline(true)", func() { device.SetOffline(true) }},
		{"SetOffline(false)", func() { device.SetOffline(false) }},
		{"NetworkQualityChanged()", func() { device.NetworkQualityChanged() }},
	} {
		returned := make(chan struct{})
		go func() {
			c.report()
			close(returned)
		}()
		select {
		case <-returned:
		case <-time.After(hotGetterTestGuardTimeout):
			t.Fatalf("%s waited on stateLock while a destination change held it", c.name)
		}
	}
	release()
	<-reconnectDone
}
