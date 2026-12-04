//go:build !ios_extension && !js

package sdk

// The listener sees the existing daemon balance and confirmed mutation routes. A manual clock advances each refresh
// and marks completion before the test checks for duplicate or missing calls.

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

type testComputeListenerFunc func()

func (self testComputeListenerFunc) OnComputeChanged() {
	self()
}

type testComputeListenerClock struct {
	sidecar.RealClock
	armed chan chan time.Time
}

func (self *testComputeListenerClock) Now() time.Time {
	return time.Date(2026, time.November, 25, 13, 0, 0, 0, time.UTC)
}

func (self *testComputeListenerClock) After(time.Duration) <-chan time.Time {
	tick := make(chan time.Time, 1)
	self.armed <- tick
	return tick
}

// Observes the completed iteration and returns the next refresh tick.
func (self *testComputeListenerClock) timer(t *testing.T) chan<- time.Time {
	t.Helper()
	select {
	case tick := <-self.armed:
		return tick
	case <-time.After(testSidecarTimeout):
		t.Fatal("the next compute refresh did not start waiting")
		return nil
	}
}

func newTestComputeListenerSidecar(t *testing.T, daemon sidecarBackend) *Sidecar {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	held := &Sidecar{ctx: ctx, cancel: cancel, closeDone: make(chan struct{}), remote: daemon,
		events: newSidecarEventDispatch(ctx, defaultSidecarEventSettings())}
	t.Cleanup(held.Close)
	return held
}

func testComputeListenerSetReply(daemon *testComputeDaemon, method string, answer any) {
	daemon.stateLock.Lock()
	defer daemon.stateLock.Unlock()
	daemon.replies[method] = answer
}

func TestSidecarComputeListenerSeesCheckoutSettlementAndBookedRunCharge(t *testing.T) {
	baseline := testComputeBalance(true, true)
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeBalance:  baseline,
		sidecarControlMethodComputeCheckout: &sidecar.ComputeCheckout{Url: "https://checkout.example/session"},
	})
	compute := newTestComputeListenerSidecar(t, daemon).Compute()
	clock := &testComputeListenerClock{armed: make(chan chan time.Time, 4)}
	compute.clock = clock
	var calls atomic.Int64
	sub := compute.AddListener(testComputeListenerFunc(func() { calls.Add(1) }))
	defer sub.Close()
	tick := clock.timer(t)
	if _, err := compute.Checkout(`{"pack_credits":10}`); err != nil {
		t.Fatal(err)
	}
	tick <- clock.Now()
	tick = clock.timer(t)
	if count := calls.Load(); count != 0 {
		t.Fatalf("creating the Checkout URL triggered %d callbacks before payment", count)
	}
	settled := *baseline
	settled.Version++
	settled.AvailableNanoUsd += 10_000_000_000
	settled.BalanceNanoUsd += 10_000_000_000
	testComputeListenerSetReply(daemon, sidecarControlMethodComputeBalance, &settled)
	tick <- clock.Now()
	tick = clock.timer(t)
	if count := calls.Load(); count != 1 {
		t.Fatalf("settlement triggered %d callbacks, want 1", count)
	}
	booked := settled
	// A booking still advances the version when its charge is already part of the available balance.
	booked.Version++
	testComputeListenerSetReply(daemon, sidecarControlMethodComputeBalance, &booked)
	tick <- clock.Now()
	tick = clock.timer(t)
	if count := calls.Load(); count != 2 {
		t.Fatalf("booking triggered %d total callbacks, want 2", count)
	}
	tick <- clock.Now()
	clock.timer(t)
	if count := calls.Load(); count != 2 {
		t.Errorf("an unchanged refresh triggered %d total callbacks, want 2", count)
	}
}

func TestSidecarComputeListenerReportsSuccessfulMutationsOnce(t *testing.T) {
	baseline := testComputeBalance(true, true)
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeBalance:      baseline,
		sidecarControlMethodComputeRedeem:       &sidecar.ComputeRedemption{CreditNanoUsd: 10_000_000_000},
		sidecarControlMethodComputeAutoRenewSet: &sidecar.ComputeAutoRenew{},
	})
	var purchaseStatus atomic.Value
	purchaseStatus.Store(PurchaseReportStatusPending)
	api := newTestPaymentApi(t, func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": purchaseStatus.Load().(string)})
	})
	compute := newTestComputeListenerSidecar(t, daemon).Compute()
	clock := &testComputeListenerClock{armed: make(chan chan time.Time, 4)}
	compute.clock = clock
	var calls atomic.Int64
	sub := compute.AddListener(testComputeListenerFunc(func() { calls.Add(1) }))
	defer sub.Close()
	clock.timer(t)
	checkRefresh := func(want int64) {
		t.Helper()
		tick := clock.timer(t)
		if count := calls.Load(); count != want {
			t.Fatalf("action triggered %d total callbacks, want %d", count, want)
		}
		tick <- clock.Now()
		clock.timer(t)
		if count := calls.Load(); count != want {
			t.Fatalf("refresh triggered %d total callbacks, want %d", count, want)
		}
	}
	newBalance := *baseline
	newBalance.Version++
	testComputeListenerSetReply(daemon, sidecarControlMethodComputeBalance, &newBalance)
	if _, err := compute.Redeem("SYNTHETICCODE1234"); err != nil {
		t.Fatal(err)
	}
	checkRefresh(1)
	if err := compute.AutoRenew(`{"mode":"threshold","on":false}`); err != nil {
		t.Fatal(err)
	}
	checkRefresh(2)
	const purchase = `{"signed_transaction":"test.jws.transaction"}`
	report := func(status string) {
		t.Helper()
		purchaseStatus.Store(status)
		if _, err := compute.StorePurchase(api, sidecarComputeMarketAppStore, purchase); err != nil {
			t.Fatal(err)
		}
	}
	report(PurchaseReportStatusPending)
	checkRefresh(2)
	report(PurchaseReportStatusCredited)
	checkRefresh(3)
	report(PurchaseReportStatusAlreadyCredited)
	checkRefresh(3)
	testComputeListenerSetReply(daemon, sidecarControlMethodComputeRedeem,
		&sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{Code: "code_unknown"}})
	if _, err := compute.Redeem("SYNTHETICWRONGCODE"); err != nil {
		t.Fatal(err)
	}
	checkRefresh(3)
}

type testComputeListenerBlockedRefresh struct {
	*testComputeDaemon
	reads   atomic.Int64
	entered chan struct{}
	release chan struct{}
}

func (self *testComputeListenerBlockedRefresh) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if method == sidecarControlMethodComputeBalance && self.reads.Add(1) == 2 {
		close(self.entered)
		select {
		case <-self.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return self.testComputeDaemon.call(ctx, method, params, confirmed, result)
}

func TestSidecarComputeListenerDeduplicatesARefreshCrossingRedeem(t *testing.T) {
	baseline := testComputeBalance(true, true)
	daemon := &testComputeListenerBlockedRefresh{
		testComputeDaemon: newTestComputeDaemon(map[string]any{
			sidecarControlMethodComputeBalance: baseline,
			sidecarControlMethodComputeRedeem:  &sidecar.ComputeRedemption{CreditNanoUsd: 10_000_000_000},
		}),
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	compute := newTestComputeListenerSidecar(t, daemon).Compute()
	clock := &testComputeListenerClock{armed: make(chan chan time.Time, 4)}
	compute.clock = clock
	var calls atomic.Int64
	sub := compute.AddListener(testComputeListenerFunc(func() { calls.Add(1) }))
	defer sub.Close()
	clock.timer(t) <- clock.Now()
	select {
	case <-daemon.entered:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the balance read did not reach the barrier")
	}
	if _, err := compute.Redeem("SYNTHETICCODE1234"); err != nil {
		t.Fatal(err)
	}
	redeemed := *baseline
	redeemed.Version++
	testComputeListenerSetReply(daemon.testComputeDaemon, sidecarControlMethodComputeBalance, &redeemed)
	close(daemon.release)
	clock.timer(t)
	tick := clock.timer(t)
	if count := calls.Load(); count != 1 {
		t.Fatalf("a redemption crossing a refresh triggered %d callbacks, want 1", count)
	}
	tick <- clock.Now()
	clock.timer(t)
	if count := calls.Load(); count != 1 {
		t.Errorf("a subsequent refresh triggered %d callbacks, want 1", count)
	}
}

func TestSidecarComputeListenerEndsOnCloseFromCallback(t *testing.T) {
	baseline := testComputeBalance(true, true)
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeBalance: baseline})
	held := newTestComputeListenerSidecar(t, daemon)
	compute := held.Compute()
	clock := &testComputeListenerClock{armed: make(chan chan time.Time, 4)}
	compute.clock = clock
	var calls atomic.Int64
	sub := compute.AddListener(testComputeListenerFunc(func() {
		calls.Add(1)
		held.Close()
	}))
	defer sub.Close()
	tick := clock.timer(t)
	compute.stateLock.Lock()
	done := compute.watch.done
	compute.stateLock.Unlock()
	changed := *baseline
	changed.Version++
	testComputeListenerSetReply(daemon, sidecarControlMethodComputeBalance, &changed)
	tick <- clock.Now()
	select {
	case <-done:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the compute refresh survived closing the Sidecar from its callback")
	}
	lateSub := held.Compute().AddListener(testComputeListenerFunc(func() { calls.Add(1) }))
	defer lateSub.Close()
	compute.stateLock.Lock()
	delivering := compute.watch != nil || len(compute.listeners) != 0
	compute.stateLock.Unlock()
	if delivering || calls.Load() != 1 {
		t.Fatal("the closed Sidecar accepted another listener")
	}
}

type testComputeListenerClosingDaemon struct {
	*testComputeDaemon
	closing chan struct{}
	closed  chan struct{}
}

func (self *testComputeListenerClosingDaemon) close() {
	close(self.closing)
	<-self.closed
}

func TestSidecarComputeListenerFirstAccessDuringCloseIsInert(t *testing.T) {
	daemon := &testComputeListenerClosingDaemon{
		testComputeDaemon: newTestComputeDaemon(map[string]any{sidecarControlMethodComputeBalance: testComputeBalance(true, true)}),
		closing:           make(chan struct{}),
		closed:            make(chan struct{}),
	}
	held := newTestComputeListenerSidecar(t, daemon)
	go held.Close()
	defer close(daemon.closed)
	select {
	case <-daemon.closing:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the Sidecar did not start closing the daemon")
	}
	compute := held.Compute()
	sub := compute.AddListener(testComputeListenerFunc(func() { t.Error("a closing Sidecar delivered a compute change") }))
	defer sub.Close()
	compute.stateLock.Lock()
	delivering := compute.watch != nil
	compute.stateLock.Unlock()
	if delivering {
		t.Fatal("first access to Compute started a refresh during Sidecar.Close")
	}
}
