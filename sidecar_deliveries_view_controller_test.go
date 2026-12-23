//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The deliveries that wait. Safe for concurrent use.
type testDeliveriesSource struct {
	stateLock sync.Mutex
	left      bool
	held      []*sidecarHeldDelivery
	readErr   error
	decideErr error
	delay     time.Duration
	heard     func()

	readCount int
	decided   []string
}

func testHeldDelivery(key string, age time.Duration) *sidecarHeldDelivery {
	return &sidecarHeldDelivery{
		key: key, runId: testProgramRunId, text: "The run " + key + " wants to send", raisedAt: time.Now().Add(-age), canSend: true, canRefuse: true,
		review: newSidecarDeliveryCard(newSidecarJsonObject([]byte(testReviewCard))),
	}
}

func (self *testDeliveriesSource) set(set func(source *testDeliveriesSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	set(self)
}

// Changes the deliveries, and says so as the core does.
func (self *testDeliveriesSource) change(set func(source *testDeliveriesSource)) {
	var heard func()
	self.set(func(source *testDeliveriesSource) {
		set(source)
		heard = source.heard
	})
	if heard != nil {
		heard()
	}
}

func (self *testDeliveriesSource) decidedNow() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.decided)
}

func (self *testDeliveriesSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testDeliveriesSource) deliveries(ctx context.Context) ([]*sidecarHeldDelivery, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.readCount += 1
	return slices.Clone(self.held), self.readErr
}

func (self *testDeliveriesSource) decide(ctx context.Context, delivery *sidecarHeldDelivery, send bool) error {
	delay, err := func() (time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.decided = append(self.decided, fmt.Sprintf("%s %t", delivery.key, send))
		if self.decideErr == nil {
			self.held = slices.DeleteFunc(slices.Clone(self.held), func(one *sidecarHeldDelivery) bool { return one.key == delivery.key })
		}
		return self.delay, self.decideErr
	}()
	return errors.Join(sidecarViewWait(ctx, delay), err)
}

func (self *testDeliveriesSource) follow(changed func()) Sub {
	self.set(func(source *testDeliveriesSource) { source.heard = changed })
	return newSub(func() {
		self.set(func(source *testDeliveriesSource) { source.heard = nil })
	})
}

type testDeliveriesApp struct {
	*sidecarTestApp[SidecarDeliveriesSnapshot]
	vc *SidecarDeliveriesViewController
}

func newTestDeliveriesApp(t *testing.T, ownerCtx context.Context, source *testDeliveriesSource) *testDeliveriesApp {
	t.Helper()
	vc := newSidecarDeliveriesViewController(ownerCtx, source, defaultSidecarViewSettings(), defaultSidecarDeliveriesSettings())
	self := &testDeliveriesApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarDeliveriesSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarDeliveriesSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarDeliveriesSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testDeliveriesApp) DeliveriesChanged() {
	self.changed()
}

func (self *testDeliveriesApp) settle() *SidecarDeliveriesSnapshot {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	return self.vc.GetSnapshot()
}

func TestDeliveriesAnswerOnlyWhatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testDeliveriesSource{held: []*sidecarHeldDelivery{testHeldDelivery("one", time.Hour), testHeldDelivery("two", time.Minute)}, delay: 5 * time.Second}
		app := newTestDeliveriesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		shown := app.settle()
		connect.AssertEqual(t, "two", shown.Deliveries.Get(0).Key)
		connect.AssertEqual(t, "mail_send", shown.Deliveries.Get(0).Review.Actions.Get(0).Kind)
		one := shown.Deliveries.Get(1)

		// it says something else by the time it is answered
		source.change(func(source *testDeliveriesSource) {
			changed := *source.held[0]
			changed.text += " to another"
			source.held = []*sidecarHeldDelivery{&changed, source.held[1]}
		})
		again := app.settle()
		app.vc.Send(one.Key, one.Revision)
		app.settle()
		connect.AssertEqual(t, 0, len(source.decidedNow()))
		connect.AssertEqual(t, SidecarDeliveryProblemChanged, again.Deliveries.Get(1).Problem)
		connect.AssertEqual(t, "", again.Deliveries.Get(0).Problem)

		now := again.Deliveries.Get(1)
		app.vc.Send(now.Key, now.Revision)
		app.vc.Refuse(now.Key, now.Revision)
		acting := app.settle()
		connect.AssertEqual(t, true, acting.Deliveries.Get(1).Acting)
		connect.AssertEqual(t, false, acting.Deliveries.Get(1).CanRefuse)
		time.Sleep(time.Minute)
		connect.AssertEqual(t, 1, app.settle().Deliveries.Len())
		connect.AssertEqual(t, []string{"one true"}, source.decidedNow())
	})
}

func TestDeliveriesAnswerThatFailedIsNotSentAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testDeliveriesSource{held: []*sidecarHeldDelivery{testHeldDelivery("one", time.Hour)}}
		app := newTestDeliveriesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		for _, one := range []struct {
			err     error
			problem string
		}{
			{errors.New("no word"), SidecarDeliveryProblemFailed}, {&sidecarReadError{offline: true}, SidecarDeliveryProblemOffline}, {errSidecarDeliveryGone, SidecarDeliveryProblemChanged},
		} {
			source.set(func(source *testDeliveriesSource) { source.decideErr = one.err })
			shown := app.settle().Deliveries.Get(0)
			count := len(source.decidedNow())
			app.vc.Refuse(shown.Key, shown.Revision)
			time.Sleep(time.Minute)
			failed := app.settle().Deliveries.Get(0)
			connect.AssertEqual(t, one.problem, failed.Problem)
			connect.AssertEqual(t, true, failed.CanRefuse)
			connect.AssertEqual(t, count+1, len(source.decidedNow()))
		}
		shown := app.vc.GetSnapshot().Deliveries.Get(0)
		source.set(func(source *testDeliveriesSource) { source.left = true })
		app.vc.Send(shown.Key, shown.Revision)
		left := app.settle()
		connect.AssertEqual(t, 3, len(source.decidedNow()))
		connect.AssertEqual(t, 0, left.Deliveries.Len())
		connect.AssertEqual(t, false, left.HasNotice)
	})
}

// A notice sounds once for each delivery, says nothing of it, and is over with the
// last of them, also when the core is not heard.
func TestDeliveryNoticeEndsWithTheLastOne(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		week := 7 * 24 * time.Hour
		source := &testDeliveriesSource{}
		app := newTestDeliveriesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, false, app.settle().HasNotice)

		old := testHeldDelivery("old", week-time.Hour)
		source.change(func(source *testDeliveriesSource) {
			source.held = []*sidecarHeldDelivery{old, testHeldDelivery("later", -time.Hour), testHeldDelivery("over", week), {key: "never", raisedAt: time.UnixMilli(0)}}
		})
		first := app.settle()
		connect.AssertEqual(t, 1, first.Deliveries.Len())
		connect.AssertEqual(t, old.raisedAt.Add(week).UnixMilli(), first.NoticeUntilMillis)
		// told again, and nothing new: no sound
		source.change(func(source *testDeliveriesSource) {})
		connect.AssertEqual(t, first.NoticeId, app.settle().NoticeId)
		source.change(func(source *testDeliveriesSource) {
			source.held = []*sidecarHeldDelivery{old, testHeldDelivery("new", 0)}
		})
		both := app.settle()
		connect.AssertEqual(t, first.NoticeId+1, both.NoticeId)
		connect.AssertEqual(t, true, first.NoticeUntilMillis < both.NoticeUntilMillis)

		// one is dropped at its time, with no word of the core
		count := source.readCount
		time.Sleep(time.Hour)
		after := app.settle()
		connect.AssertEqual(t, "new", after.Deliveries.Get(0).Key)
		connect.AssertEqual(t, both.NoticeId, after.NoticeId)
		connect.AssertEqual(t, count, source.readCount)
		time.Sleep(week)
		last := app.settle()
		connect.AssertEqual(t, false, last.HasNotice)
		connect.AssertEqual(t, SidecarReadEmpty, last.Read.State)
	})
}

// A withdrawal that comes as the list is read is what is shown.
func TestDeliveriesAreReadAgainWhenTold(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testDeliveriesSource{held: []*sidecarHeldDelivery{testHeldDelivery("one", time.Hour)}}
		app := newTestDeliveriesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		source.change(func(source *testDeliveriesSource) { source.held = nil })
		connect.AssertEqual(t, false, app.settle().HasNotice)

		source.change(func(source *testDeliveriesSource) {
			source.held = []*sidecarHeldDelivery{testHeldDelivery("two", time.Hour)}
		})
		app.settle()
		source.change(func(source *testDeliveriesSource) { source.readErr = errors.New("no word") })
		// what is held stays, as an old answer
		stale := app.settle()
		connect.AssertEqual(t, SidecarStaleRefreshFailed, stale.Read.Stale)
		connect.AssertEqual(t, true, stale.HasNotice)

		app.vc.Stop()
		app.settle()
		connect.AssertEqual(t, true, source.heard == nil)
	})
}

// A burst of a thousand words from the core is few reads and few calls to an app.
func TestDeliveriesBurstIsFewUpdates(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testDeliveriesSource{}
		app := newTestDeliveriesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		calls, count := app.calls(), source.readCount
		for i := range 1000 {
			source.change(func(source *testDeliveriesSource) {
				source.held = append(slices.Clone(source.held), testHeldDelivery(fmt.Sprintf("d%d", i), time.Hour))
			})
		}
		connect.AssertEqual(t, 1000, app.settle().Deliveries.Len())
		t.Logf("1000 words of the core: %d reads, %d calls", source.readCount-count, app.calls()-calls)
		if 100 < app.calls()-calls {
			t.Errorf("%d calls to the app", app.calls()-calls)
		}
	})
}
