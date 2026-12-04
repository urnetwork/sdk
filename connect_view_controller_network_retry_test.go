//go:build !ios_extension

package sdk

// connect_view_controller_network_retry_test.go -- the connect screen retries
// a failed connect by itself when the network changes
// (connect_view_controller_network_retry.go): when the network comes back,
// moves to another network or changes quality; after the network has been
// quiet for the settle time; never while connecting, connected, disconnected,
// out of balance or with no network; and with the gap between automatic
// retries doubling, which the user's own connect or a success starts over.
//
// A real controller over a real device. The grid listens to a test window
// monitor, and the retry waits on a manual clock, so each test sets the times
// and fires the timers itself.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A manual clock for the network retry: time moves only when the test moves
// it, and a timer runs only when the test moves past its due time.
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

func (self *testingNetworkRetryClock) clock() connectNetworkRetryClock {
	return connectNetworkRetryClock{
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
// that comes due on the way. Returns how many ran.
func (self *testingNetworkRetryClock) advance(duration time.Duration) int {
	endTime := func() time.Time {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.now.Add(duration)
	}()
	count := 0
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
			return count
		}
		next.callback()
		count += 1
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

func (self *connectNetworkRetry) testingSetClock(clock connectNetworkRetryClock) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.clock = clock
}

// A controller over a device that the host has told it has a network, with the
// retry on a manual clock.
type testingNetworkRetry struct {
	device     *DeviceLocal
	controller *ConnectViewController
	monitor    *testing_gridWindowMonitor
	clock      *testingNetworkRetryClock
	location   *ConnectLocation
}

func newTestingNetworkRetry(t *testing.T) *testingNetworkRetry {
	t.Helper()
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	// every app host reports the network
	device.SetOffline(false)
	controller := testingPreferenceController(t, device)
	clock := newTestingNetworkRetryClock()
	controller.networkRetry.testingSetClock(clock.clock())
	return &testingNetworkRetry{
		device:     device,
		controller: controller,
		monitor:    controller.testingWindowMonitor.(*testing_gridWindowMonitor),
		clock:      clock,
		location:   testingSpecificPreferenceLocation(),
	}
}

// Sets the window the grid listens to, and delivers it when emit.
func (self *testingNetworkRetry) setWindow(windowExpandEvent connect.WindowExpandEvent, emit bool) {
	func() {
		self.monitor.mu.Lock()
		defer self.monitor.mu.Unlock()
		self.monitor.windowExpandEvent = windowExpandEvent
	}()
	if emit {
		self.monitor.emit(map[connect.Id]*connect.ProviderEvent{})
	}
}

// The window fails: zero providers past both deadlines, so the apps show Retry.
func (self *testingNetworkRetry) fail(t *testing.T) {
	t.Helper()
	self.setWindow(connect.WindowExpandEvent{TargetSize: 2, Failed: true}, true)
	if status := self.controller.GetConnectionStatus(); status != ConnectFailed {
		t.Fatalf("the failed window shows %s, expected %s", status, ConnectFailed)
	}
}

// The user connects, and the connect fails.
func (self *testingNetworkRetry) connectAndFail(t *testing.T) {
	t.Helper()
	self.controller.Connect(self.location)
	self.fail(t)
}

// The connects the controller started: each starts a generation.
func (self *testingNetworkRetry) generation() uint64 {
	self.controller.stateLock.Lock()
	defer self.controller.stateLock.Unlock()
	return self.controller.generation
}

// Moves the clock forward by duration and reports how many times the
// controller connected again on the way. The window of a new connect has not
// failed (yet), as a new window would.
func (self *testingNetworkRetry) advance(duration time.Duration) int {
	generation := self.generation()
	self.setWindow(connect.WindowExpandEvent{TargetSize: 2}, false)
	self.clock.advance(duration)
	return int(self.generation() - generation)
}

// The retry ran: one connect, to the selected location, with a new consumer
// on the device, and the screen shows the connect in progress.
func (self *testingNetworkRetry) requireRetry(t *testing.T, duration time.Duration, message string) {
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
	if status := self.controller.GetConnectionStatus(); status != DestinationSet && status != Connecting {
		t.Fatalf("%s: the screen shows %s after the retry", message, status)
	}
}

// No retry ran.
func (self *testingNetworkRetry) requireNoRetry(t *testing.T, duration time.Duration, message string) {
	t.Helper()
	if connects := self.advance(duration); connects != 0 {
		t.Fatalf("%s: %d connects", message, connects)
	}
}

// The owner's example: the connect failed with no network (airplane mode),
// and the network comes back. One retry runs 2 s after the last change.
func TestConnectNetworkRetryWhenTheNetworkComesBack(t *testing.T) {
	retry := newTestingNetworkRetry(t)
	retry.device.SetOffline(true)
	retry.connectAndFail(t)

	retry.requireNoRetry(t, time.Minute, "a retry ran with no network")
	retry.device.SetOffline(false)
	retry.requireNoRetry(t, defaultConnectNetworkRetrySettleTimeout-time.Millisecond, "a retry ran before the network settled")
	retry.requireRetry(t, time.Millisecond, "the network came back")
	retry.requireNoRetry(t, time.Hour, "one change ran more than one retry")
}

// Moving to another network, type or interface, and a change of the network's
// quality, each retry a failed connect.
func TestConnectNetworkRetryWhenTheNetworkMovesOrItsQualityChanges(t *testing.T) {
	retry := newTestingNetworkRetry(t)
	retry.connectAndFail(t)

	retry.device.NetworkQualityChanged()
	retry.requireRetry(t, defaultConnectNetworkRetrySettleTimeout, "the network's quality changed")

	// the retry fails as well, and the device moves to another network. The
	// host reports a move on the device's own goroutine
	retry.fail(t)
	retry.clock.drainArmed()
	retry.device.NetworkChanged()
	// the second automatic retry waits for the gap after the first
	connect.AssertEqual(t, retry.clock.waitArmed(t), defaultConnectNetworkRetryMinInterval)
	retry.requireNoRetry(t, defaultConnectNetworkRetryMinInterval-time.Millisecond, "a retry ran inside the gap")
	retry.requireRetry(t, time.Millisecond, "the device moved to another network")
}

// A switch from Wi-Fi to cellular reports a burst of changes. The one retry
// runs once the network has been quiet for the settle time.
func TestConnectNetworkRetryWaitsForTheNetworkToSettle(t *testing.T) {
	retry := newTestingNetworkRetry(t)
	retry.connectAndFail(t)

	retry.device.NetworkQualityChanged()
	retry.requireNoRetry(t, 1500*time.Millisecond, "a retry ran inside the burst")
	retry.device.SetOffline(true)
	retry.device.SetOffline(false)
	retry.requireNoRetry(t, 1900*time.Millisecond, "a retry ran inside the burst")
	retry.device.NetworkQualityChanged()
	retry.requireNoRetry(t, defaultConnectNetworkRetrySettleTimeout-time.Millisecond, "a retry ran before the network was quiet")
	retry.requireRetry(t, time.Millisecond, "the burst ended")
	retry.requireNoRetry(t, time.Hour, "the burst ran more than one retry")
}

// Only the failed state retries: not while disconnected, connecting or
// connected, and not after the user's own disconnect.
func TestConnectNetworkRetryOnlyWhileTheConnectFailed(t *testing.T) {
	retry := newTestingNetworkRetry(t)

	retry.device.NetworkQualityChanged()
	if retry.clock.armedCount() != 0 {
		t.Fatal("a network change scheduled a retry while disconnected")
	}

	retry.controller.Connect(retry.location)
	retry.device.NetworkQualityChanged()
	if status := retry.controller.GetConnectionStatus(); status == ConnectFailed {
		t.Fatalf("the connect shows %s before its window failed", status)
	}
	if retry.clock.armedCount() != 0 {
		t.Fatal("a network change scheduled a retry while connecting")
	}

	retry.setWindow(connect.WindowExpandEvent{TargetSize: 2, MinSatisfied: true}, true)
	if status := retry.controller.GetConnectionStatus(); status != Connected {
		t.Fatalf("the satisfied window shows %s", status)
	}
	retry.device.NetworkQualityChanged()
	if retry.clock.armedCount() != 0 {
		t.Fatal("a network change scheduled a retry while connected")
	}

	// the connection fails, the network changes, and the user disconnects
	// before the retry runs
	retry.fail(t)
	retry.device.NetworkQualityChanged()
	if retry.clock.armedCount() != 1 {
		t.Fatal("the failed connect scheduled no retry")
	}
	retry.controller.Disconnect()
	retry.requireNoRetry(t, time.Hour, "a retry ran after the user's disconnect")
	if retry.controller.GetConnectionStatus() != Disconnected || retry.controller.GetConnected() ||
		retry.device.GetConnectLocation() != nil || testingPreferenceConsumer(retry.device) != nil {
		t.Fatal("the user's disconnect did not stand")
	}
	retry.device.NetworkQualityChanged()
	retry.requireNoRetry(t, time.Hour, "a retry ran after the user's disconnect")
}

// A retry already scheduled does not run once the user connected again, or
// once a late provider made the connect progress.
func TestConnectNetworkRetryDropsAScheduledRetryWhenTheStateMoves(t *testing.T) {
	retry := newTestingNetworkRetry(t)
	retry.connectAndFail(t)

	retry.device.NetworkQualityChanged()
	retry.controller.Connect(retry.location)
	retry.requireNoRetry(t, time.Hour, "a retry ran over the user's own connect")

	retry.fail(t)
	retry.device.NetworkQualityChanged()
	providerId := connect.NewId()
	retry.setWindow(connect.WindowExpandEvent{TargetSize: 2}, false)
	retry.monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerId: {ClientId: providerId, State: connect.ProviderStateAdded},
	})
	if status := retry.controller.GetConnectionStatus(); status != Connecting {
		t.Fatalf("a late provider shows %s, expected %s", status, Connecting)
	}
	retry.requireNoRetry(t, time.Hour, "a retry ran over a connect in progress")
}

// With no network the retry waits, whatever else changes, and runs when the
// network comes back.
func TestConnectNetworkRetryWaitsForTheNetwork(t *testing.T) {
	retry := newTestingNetworkRetry(t)
	retry.connectAndFail(t)

	retry.device.SetOffline(true)
	retry.requireNoRetry(t, time.Minute, "a retry ran as the network went away")
	// the cell signal changes in a dead zone
	retry.device.NetworkQualityChanged()
	retry.requireNoRetry(t, time.Minute, "a retry ran with no network")
	retry.device.SetOffline(false)
	retry.requireRetry(t, defaultConnectNetworkRetrySettleTimeout, "the network came back")
}

// A network that keeps changing while the connect keeps failing: the gap
// between automatic retries starts at 10 s and doubles up to 5 minutes. The
// user's own connect starts the count over, and so does a connect that
// succeeds.
func TestConnectNetworkRetryBacksOff(t *testing.T) {
	retry := newTestingNetworkRetry(t)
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
			retry.fail(t)
		}
		// the change comes as the last retry runs, so the gap decides
		retry.device.NetworkQualityChanged()
		timeout := max(defaultConnectNetworkRetrySettleTimeout, gap)
		retry.requireNoRetry(t, timeout-time.Millisecond, "a retry ran inside the gap")
		retry.requireRetry(t, time.Millisecond, "the gap passed")
	}

	// the user's own Retry starts the count over
	retry.controller.Connect(retry.location)
	retry.fail(t)
	retry.device.NetworkQualityChanged()
	retry.requireRetry(t, defaultConnectNetworkRetrySettleTimeout, "the count after the user's connect")

	// a success starts it over too
	retry.fail(t)
	retry.device.NetworkQualityChanged()
	retry.requireRetry(t, defaultConnectNetworkRetryMinInterval, "the second retry")
	retry.setWindow(connect.WindowExpandEvent{TargetSize: 2, MinSatisfied: true}, true)
	if status := retry.controller.GetConnectionStatus(); status != Connected {
		t.Fatalf("the satisfied window shows %s", status)
	}
	retry.fail(t)
	retry.device.NetworkQualityChanged()
	retry.requireRetry(t, defaultConnectNetworkRetrySettleTimeout, "the count after a success")
}

// Out of balance the apps show Upgrade, not Retry, and a connect cannot
// succeed: the network change retries nothing.
func TestConnectNetworkRetrySkipsOutOfBalance(t *testing.T) {
	retry := newTestingNetworkRetry(t)
	retry.connectAndFail(t)

	retry.device.netContractStatus.Store(&ContractStatus{InsufficientBalance: true})
	retry.device.NetworkQualityChanged()
	retry.requireNoRetry(t, time.Hour, "a retry ran out of balance")

	retry.device.netContractStatus.Store(&ContractStatus{})
	retry.device.NetworkQualityChanged()
	retry.requireRetry(t, defaultConnectNetworkRetrySettleTimeout, "the balance is back")
}

// The gap after the n-th automatic retry, as the settings say it.
func TestConnectNetworkRetryInterval(t *testing.T) {
	settings := defaultConnectNetworkRetrySettings()
	retry := newConnectNetworkRetry(settings, newTestingNetworkRetryClock().clock())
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

// The app's path on iphone, mac, windows and linux: the connect screen runs
// over a device remote, and the tunnel's process watches the network. Its
// changes cross the device rpc, the retry reads there whether there is a
// network, and connects the tunnel's device again.
func TestConnectNetworkRetryOverTheDeviceRpc(t *testing.T) {
	_, networkSpace := testExtenderStatusSpace(t)
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(
		t,
		networkSpace,
		testTransportDelayDeviceSettings,
	)
	deviceLocal.SetOffline(false)
	controller := newConnectViewController(context.Background(), deviceRemote)
	t.Cleanup(controller.Close)
	monitor := newTestingGridWindowMonitor()
	controller.testingWindowMonitor = monitor
	clock := newTestingNetworkRetryClock()
	controller.networkRetry.testingSetClock(clock.clock())

	location := &ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}}
	controller.Connect(location)
	consumer := testingPreferenceConsumer(deviceLocal)
	if consumer == nil {
		t.Fatal("the connect reached no device")
	}
	func() {
		monitor.mu.Lock()
		defer monitor.mu.Unlock()
		monitor.windowExpandEvent = connect.WindowExpandEvent{TargetSize: 2, Failed: true}
	}()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{})
	if status := controller.GetConnectionStatus(); status != ConnectFailed {
		t.Fatalf("the failed window shows %s", status)
	}

	// airplane mode on and off, one report at a time
	clock.drainArmed()
	deviceLocal.SetOffline(true)
	clock.waitArmed(t)
	deviceLocal.SetOffline(false)
	clock.waitArmed(t)

	func() {
		monitor.mu.Lock()
		defer monitor.mu.Unlock()
		monitor.windowExpandEvent = connect.WindowExpandEvent{TargetSize: 2}
	}()
	if ran := clock.advance(defaultConnectNetworkRetrySettleTimeout); ran != 1 {
		t.Fatalf("%d retries ran, expected 1", ran)
	}
	if next := testingPreferenceConsumer(deviceLocal); next == nil || next == consumer {
		t.Fatal("the retry did not connect the tunnel's device again")
	}
	if status := controller.GetConnectionStatus(); status == ConnectFailed || status == Disconnected {
		t.Fatalf("the screen shows %s after the retry", status)
	}
}

// The retry connects only while the generation it saw fail is current and
// still failed. A gesture made between the retry's check and its connect wins:
// the user's disconnect, and the user's connect to another place.
func TestConnectNetworkRetryLosesToAGestureInBetween(t *testing.T) {
	retry := newTestingNetworkRetry(t)
	retry.connectAndFail(t)
	failedGeneration := retry.generation()
	retry.controller.Disconnect()
	if retry.controller.connect(retry.location, &failedGeneration) {
		t.Fatal("the retry connected over the user's disconnect")
	}
	if retry.controller.GetConnectionStatus() != Disconnected || testingPreferenceConsumer(retry.device) != nil ||
		retry.device.GetConnectLocation() != nil {
		t.Fatal("the user's disconnect did not stand")
	}

	retry.connectAndFail(t)
	failedGeneration = retry.generation()
	other := testingSpecificPreferenceLocation()
	retry.controller.Connect(other)
	retry.fail(t)
	if retry.controller.connect(retry.location, &failedGeneration) {
		t.Fatal("the retry connected over the user's newer connect")
	}
	if !connectLocationValuesEqual(retry.device.GetConnectLocation(), other) {
		t.Fatal("the user's newer connect did not stand")
	}
}

// A device that saves its own preferences connects through its checked path.
// The retry takes it too, and loses to a gesture in between the same way.
func TestConnectNetworkRetryWithAutoSave(t *testing.T) {
	retry := newTestingNetworkRetry(t)
	if err := retry.device.SetAutoSave(true); err != nil {
		t.Fatal(err)
	}
	retry.connectAndFail(t)
	retry.device.NetworkQualityChanged()
	retry.requireRetry(t, defaultConnectNetworkRetrySettleTimeout, "the network's quality changed")

	retry.fail(t)
	failedGeneration := retry.generation()
	retry.controller.Disconnect()
	if retry.controller.connect(retry.location, &failedGeneration) {
		t.Fatal("the retry connected over the user's disconnect")
	}
	if testingPreferenceConsumer(retry.device) != nil || retry.device.GetConnectLocation() != nil {
		t.Fatal("the user's disconnect did not stand")
	}
}

// A network that never goes quiet, such as a link estimate that moves every
// second, still gets its retry 10 s after the first change.
func TestConnectNetworkRetryDoesNotWaitForeverForQuiet(t *testing.T) {
	retry := newTestingNetworkRetry(t)
	retry.connectAndFail(t)
	for range 9 {
		retry.device.NetworkQualityChanged()
		retry.requireNoRetry(t, time.Second, "a retry ran while the network kept changing")
	}
	retry.device.NetworkQualityChanged()
	retry.requireNoRetry(t, time.Second-time.Millisecond, "a retry ran before the longest wait")
	retry.requireRetry(t, time.Millisecond, "the network never went quiet")
	retry.requireNoRetry(t, time.Hour, "the changes ran more than one retry")
}
