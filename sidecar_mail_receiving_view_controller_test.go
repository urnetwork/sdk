//go:build !ios_extension && !sdk_mobile_bind && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/urnetwork/connect"
)

type testMailReceivingSource struct {
	stateLock sync.Mutex
	changed   func()
	reading   sidecarMailReceivingReading
	err       error
	readCount int
	askCount  int
	askErr    error
	stopCount int
	stopErr   error
	// what a press leaves
	then func(reading *sidecarMailReceivingReading)
}

func (self *testMailReceivingSource) follow(ctx context.Context, changed func()) {
	self.stateLock.Lock()
	self.changed = changed
	self.stateLock.Unlock()
	changed()
	<-ctx.Done()
}

func (self *testMailReceivingSource) read(ctx context.Context) (*sidecarMailReceivingReading, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.readCount += 1
	if self.err != nil {
		return nil, self.err
	}
	reading := self.reading
	return &reading, nil
}

func (self *testMailReceivingSource) ask(ctx context.Context) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.askCount += 1
	if self.askErr == nil && self.then != nil {
		self.then(&self.reading)
	}
	return self.askErr
}

func (self *testMailReceivingSource) stop(ctx context.Context) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.stopCount += 1
	if self.stopErr == nil {
		self.reading.running, self.reading.serving = false, false
	}
	return self.stopErr
}

// What the receiver says next, which it tells of.
func (self *testMailReceivingSource) say(change func(reading *sidecarMailReceivingReading)) {
	self.stateLock.Lock()
	change(&self.reading)
	changed := self.changed
	self.stateLock.Unlock()
	changed()
}

type testMailReceivingPage struct {
	*SidecarMailReceivingViewController
	source *testMailReceivingSource
	member *testShownMember
	app    *sidecarTestApp[SidecarMailReceivingSnapshot]
}

func (self *testMailReceivingPage) MailReceivingChanged() {
	self.app.changed()
}

func (self *testMailReceivingPage) settled() *SidecarMailReceivingSnapshot {
	sidecarViewSettle()
	return self.app.read()
}

func testMailReceivingPageShown(t *testing.T, reading sidecarMailReceivingReading, test func(t *testing.T, page *testMailReceivingPage)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testMailReceivingPage{source: &testMailReceivingSource{reading: reading}, member: &testShownMember{}}
		page.SidecarMailReceivingViewController = newSidecarMailReceivingViewController(ownerCtx, page.member, page.source,
			defaultSidecarMailReceivingSettings(), defaultSidecarViewSettings())
		page.app = &sidecarTestApp[SidecarMailReceivingSnapshot]{
			t:         t,
			since:     page.GetSnapshotSince,
			versionOf: func(snapshot *SidecarMailReceivingSnapshot) int64 { return snapshot.Version },
		}
		page.AddListener(page)
		page.Start()
		test(t, page)
		page.app.checkGiven()
	})
}

// A person with one address whose network's mail is on, in a browser that may receive it.
func testMailReceivingOffer(change func(reading *sidecarMailReceivingReading)) sidecarMailReceivingReading {
	reading := sidecarMailReceivingReading{networkOn: true, address: "bo@acme.example", addressCount: 1, deviceId: "3f", canReceive: true}
	if change != nil {
		change(&reading)
	}
	return reading
}

// Every state the page draws, what it offers there, and what becomes of mail once the page is closed.
func TestSidecarMailReceivingSaysWhereItStands(t *testing.T) {
	for _, c := range []struct {
		name    string
		change  func(reading *sidecarMailReceivingReading)
		stateId string
		canAsk  bool
		canStop bool
		awayId  string
		errorId string
	}{
		{name: "mail off", change: func(reading *sidecarMailReceivingReading) { reading.networkOn = false }},
		{name: "no address", change: func(reading *sidecarMailReceivingReading) { reading.address, reading.addressCount = "", 0 }},
		{name: "nobody receives", stateId: SidecarMailReceivingOff, canAsk: true, awayId: SidecarMailReceivingAwayRetry},
		{name: "nobody receives and this browser may not", change: func(reading *sidecarMailReceivingReading) { reading.canReceive = false },
			stateId: SidecarMailReceivingOff, awayId: SidecarMailReceivingAwayRetry},
		{name: "another device receives", change: func(reading *sidecarMailReceivingReading) { reading.elsewhere = true },
			stateId: SidecarMailReceivingElsewhere, canAsk: true, awayId: SidecarMailReceivingAwayDevice},
		{name: "a request waits", change: func(reading *sidecarMailReceivingReading) { reading.running, reading.approvalId = true, "a1" },
			stateId: SidecarMailReceivingAsked, awayId: SidecarMailReceivingAwayRetry},
		{name: "allowed, its key new", change: func(reading *sidecarMailReceivingReading) { reading.running = true },
			stateId: SidecarMailReceivingStarting, canStop: true, awayId: SidecarMailReceivingAwayRetry},
		{name: "allowed, and its listen fails", change: func(reading *sidecarMailReceivingReading) { reading.running, reading.problem = true, true },
			stateId: SidecarMailReceivingStarting, canStop: true, awayId: SidecarMailReceivingAwayRetry, errorId: SidecarMailReceivingErrorFailed},
		{name: "it receives", change: func(reading *sidecarMailReceivingReading) { reading.running, reading.serving = true, true },
			stateId: SidecarMailReceivingOn, canStop: true, awayId: SidecarMailReceivingAwayRetry},
		{name: "it receives beside another device", change: func(reading *sidecarMailReceivingReading) {
			reading.running, reading.serving, reading.elsewhere = true, true, true
		}, stateId: SidecarMailReceivingOn, canStop: true, awayId: SidecarMailReceivingAwayDevice},
		{name: "let, and another device receives", change: func(reading *sidecarMailReceivingReading) {
			reading.running, reading.problem, reading.elsewhere, reading.takesTurns = true, true, true, true
		}, stateId: SidecarMailReceivingElsewhere, canStop: true, awayId: SidecarMailReceivingAwayDevice},
		{name: "a no", change: func(reading *sidecarMailReceivingReading) { reading.running, reading.refused = true, true },
			stateId: SidecarMailReceivingDenied, canAsk: true, awayId: SidecarMailReceivingAwayRetry},
		{name: "a no, and another device receives", change: func(reading *sidecarMailReceivingReading) {
			reading.running, reading.refused, reading.elsewhere = true, true, true
		}, stateId: SidecarMailReceivingElsewhere, canAsk: true, awayId: SidecarMailReceivingAwayDevice},
		{name: "a request nobody answered", change: func(reading *sidecarMailReceivingReading) { reading.lapsed = true },
			stateId: SidecarMailReceivingExpired, canAsk: true, awayId: SidecarMailReceivingAwayRetry},
	} {
		t.Run(c.name, func(t *testing.T) {
			testMailReceivingPageShown(t, testMailReceivingOffer(c.change), func(t *testing.T, page *testMailReceivingPage) {
				snapshot := page.settled()
				connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
				connect.AssertEqual(t, snapshot.StateId, c.stateId)
				connect.AssertEqual(t, snapshot.CanAsk, c.canAsk)
				connect.AssertEqual(t, snapshot.CanStop, c.canStop)
				connect.AssertEqual(t, snapshot.AwayId, c.awayId)
				connect.AssertEqual(t, snapshot.ErrorId, c.errorId)
				// where there is nothing to say or nothing is offered, a press asks nothing
				page.Ask()
				page.settled()
				connect.AssertEqual(t, page.source.askCount == 1, c.canAsk)
			})
		})
	}
}

// A press, the request it leaves, a no, and the offer again: the page asks nothing by itself.
func TestSidecarMailReceivingAsksOnAPressAlone(t *testing.T) {
	testMailReceivingPageShown(t, testMailReceivingOffer(nil), func(t *testing.T, page *testMailReceivingPage) {
		page.source.then = func(reading *sidecarMailReceivingReading) {
			reading.running, reading.refused, reading.approvalId, reading.endsAtMillis = true, false, "a1", 86400000
		}
		connect.AssertEqual(t, page.settled().StateId, SidecarMailReceivingOff)
		connect.AssertEqual(t, page.source.askCount, 0)
		page.Ask()
		// pressed twice
		page.Ask()
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.StateId, SidecarMailReceivingAsked)
		connect.AssertEqual(t, snapshot.ApprovalId, "a1")
		connect.AssertEqual(t, snapshot.EndsAtMillis, int64(86400000))
		connect.AssertEqual(t, snapshot.DeviceId, "3f")
		connect.AssertEqual(t, page.source.askCount, 1)

		page.source.say(func(reading *sidecarMailReceivingReading) { reading.refused, reading.approvalId = true, "" })
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.StateId, SidecarMailReceivingDenied)
		connect.AssertEqual(t, snapshot.CanAsk, true)
		connect.AssertEqual(t, snapshot.ApprovalId, "")
		connect.AssertEqual(t, page.source.askCount, 1)
	})
}

// While its key is new the page says when mail comes in, and no more once it does.
func TestSidecarMailReceivingSaysWhenMailComesIn(t *testing.T) {
	testMailReceivingPageShown(t, testMailReceivingOffer(func(reading *sidecarMailReceivingReading) {
		reading.running, reading.startsAtMillis = true, 7000
	}), func(t *testing.T, page *testMailReceivingPage) {
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.StateId, SidecarMailReceivingStarting)
		connect.AssertEqual(t, snapshot.StartsAtMillis, int64(7000))
		page.source.say(func(reading *sidecarMailReceivingReading) { reading.serving, reading.startsAtMillis = true, 0 })
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.StateId, SidecarMailReceivingOn)
		connect.AssertEqual(t, snapshot.StartsAtMillis, int64(0))
	})
}

// Why a press went no further, until the next one.
func TestSidecarMailReceivingSaysWhyAPressFailed(t *testing.T) {
	testMailReceivingPageShown(t, testMailReceivingOffer(nil), func(t *testing.T, page *testMailReceivingPage) {
		page.settled()
		for err, errorId := range map[error]string{
			errSidecarMailReceivingRefused:    SidecarMailReceivingErrorRefused,
			&sidecarReadError{offline: true}:  SidecarMailReceivingErrorOffline,
			errors.New("the store took none"): SidecarMailReceivingErrorFailed,
		} {
			page.source.askErr = err
			page.Ask()
			snapshot := page.settled()
			connect.AssertEqual(t, snapshot.StateId, SidecarMailReceivingOff)
			connect.AssertEqual(t, snapshot.ErrorId, errorId)
		}
		page.source.askErr = nil
		page.Ask()
		connect.AssertEqual(t, page.settled().ErrorId, SidecarMailReceivingErrorNone)
	})
}

// A read that failed keeps what is shown; another device that starts to receive is found within a minute; and once the
// person left, nothing is shown and nothing asked.
func TestSidecarMailReceivingReadsAgainAndLeaves(t *testing.T) {
	testMailReceivingPageShown(t, testMailReceivingOffer(nil), func(t *testing.T, page *testMailReceivingPage) {
		page.settled()
		page.source.err = &sidecarReadError{offline: true}
		page.Refresh()
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.StateId, SidecarMailReceivingOff)
		connect.AssertEqual(t, snapshot.Read.Stale, SidecarStaleOffline)

		// no word of it
		page.source.stateLock.Lock()
		page.source.err, page.source.reading.elsewhere, page.source.reading.receiverName = nil, true, "lap\ntop"
		page.source.stateLock.Unlock()
		page.settled()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.StateId, SidecarMailReceivingElsewhere)
		connect.AssertEqual(t, snapshot.ReceiverName, "lap top")

		page.member.left.Store(true)
		page.Ask()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.StateId, SidecarMailReceivingNone)
		connect.AssertEqual(t, page.source.askCount, 0)
	})
}

// The permission has no end, so the page offers its end wherever this browser has it, once a press, and offers to
// receive again after it. A stop that failed says so and leaves the browser receiving.
func TestSidecarMailReceivingStops(t *testing.T) {
	receiving := testMailReceivingOffer(func(reading *sidecarMailReceivingReading) { reading.running, reading.serving = true, true })
	testMailReceivingPageShown(t, receiving, func(t *testing.T, page *testMailReceivingPage) {
		if snapshot := page.settled(); !snapshot.CanStop || snapshot.CanAsk {
			t.Fatalf("while it receives: %+v", snapshot)
		}
		page.source.stopErr = errors.New("the store is away")
		page.StopReceiving()
		if snapshot := page.settled(); snapshot.StateId != SidecarMailReceivingOn || snapshot.ErrorId != SidecarMailReceivingErrorFailed || !snapshot.CanStop {
			t.Fatalf("after a stop that failed: %+v", snapshot)
		}
		page.source.stopErr = nil
		page.StopReceiving()
		page.StopReceiving()
		if snapshot := page.settled(); snapshot.StateId != SidecarMailReceivingOff || snapshot.ErrorId != "" || snapshot.CanStop || !snapshot.CanAsk {
			t.Fatalf("after the stop: %+v", snapshot)
		}
		if page.source.stopCount != 2 {
			t.Errorf("stopped %d times for three presses, one of them while another ran", page.source.stopCount)
		}
	})
	testMailReceivingPageShown(t, testMailReceivingOffer(nil), func(t *testing.T, page *testMailReceivingPage) {
		page.StopReceiving()
		if snapshot := page.settled(); snapshot.CanStop || page.source.stopCount != 0 {
			t.Errorf("nothing receives here, and it stopped %d times: %+v", page.source.stopCount, snapshot)
		}
	})
}
