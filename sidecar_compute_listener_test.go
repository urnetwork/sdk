//go:build !ios_extension && !js

package sdk

// The listener sees the existing daemon balance and confirmed mutation routes. A manual clock advances each refresh
// and marks completion before the test checks for duplicate or missing calls.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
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
	if _, err := compute.Checkout(`{"credits":10}`); err != nil {
		t.Fatal(err)
	}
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
	if count := calls.Load(); count != 3 {
		t.Errorf("an unchanged refresh triggered %d total callbacks, want 3", count)
	}
}

func TestSidecarComputeListenerRefreshesWhileUnavailableAndAfterRecovery(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeBalance: &sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{Code: "unavailable"}},
	})
	compute := newTestComputeListenerSidecar(t, daemon).Compute()
	clock := &testComputeListenerClock{armed: make(chan chan time.Time, 4)}
	compute.clock = clock
	var calls atomic.Int64
	sub := compute.AddListener(testComputeListenerFunc(func() { calls.Add(1) }))
	defer sub.Close()
	tick := clock.timer(t)
	if count := calls.Load(); count != 0 {
		t.Fatalf("attaching the listener triggered %d callbacks, want 0", count)
	}
	tick <- clock.Now()
	tick = clock.timer(t)
	if count := calls.Load(); count != 1 {
		t.Fatalf("an unavailable refresh triggered %d callbacks, want 1", count)
	}
	testComputeListenerSetReply(daemon, sidecarControlMethodComputeBalance, testComputeBalance(true, true))
	tick <- clock.Now()
	tick = clock.timer(t)
	if count := calls.Load(); count != 2 {
		t.Fatalf("the first working refresh triggered %d total callbacks, want 2", count)
	}
	tick <- clock.Now()
	clock.timer(t)
	if count := calls.Load(); count != 3 {
		t.Errorf("an unchanged working refresh triggered %d total callbacks, want 3", count)
	}
}

func TestSidecarComputeListenerReportsSuccessfulMutationsOnce(t *testing.T) {
	baseline := testComputeBalance(true, true)
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeBalance: baseline,
		sidecarControlMethodComputeRedeem:  &sidecar.ComputeRedemption{CreditNanoUsd: 10_000_000_000},
		"compute.auto_renew.set":           &sidecar.ComputeAutoRenew{},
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
	notified := make(chan struct{}, 16)
	sub := compute.AddListener(testComputeListenerFunc(func() {
		calls.Add(1)
		notified <- struct{}{}
	}))
	defer sub.Close()
	tick := clock.timer(t)
	awaitNotification := func() {
		t.Helper()
		select {
		case <-notified:
		case <-time.After(testSidecarTimeout):
			t.Fatal("the compute change was not reported")
		}
	}
	var want int64
	checkRefresh := func(changed bool) {
		t.Helper()
		if changed {
			awaitNotification()
			want++
		}
		if count := calls.Load(); count != want {
			t.Fatalf("action triggered %d total callbacks, want %d", count, want)
		}
		tick <- clock.Now()
		awaitNotification()
		tick = clock.timer(t)
		want++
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
	checkRefresh(true)
	if err := compute.AutoRenew(`{"mode":"threshold","on":false}`); !errors.Is(err, errSidecarComputePlansUnavailable) {
		t.Fatalf("an unverified change did not fail closed: %v", err)
	}
	checkRefresh(false)
	const purchase = `{"signed_transaction":"test.jws.transaction"}`
	report := func(status string) {
		t.Helper()
		purchaseStatus.Store(status)
		if _, err := compute.StorePurchase(api, sidecarComputeMarketAppStore, purchase); err != nil {
			t.Fatal(err)
		}
	}
	report(PurchaseReportStatusPending)
	checkRefresh(false)
	report(PurchaseReportStatusCredited)
	checkRefresh(true)
	report(PurchaseReportStatusAlreadyCredited)
	checkRefresh(false)
	testComputeListenerSetReply(daemon, sidecarControlMethodComputeRedeem,
		&sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{Code: "code_unknown"}})
	if _, err := compute.Redeem("SYNTHETICWRONGCODE"); err != nil {
		t.Fatal(err)
	}
	checkRefresh(false)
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
	tick := clock.timer(t)
	if count := calls.Load(); count != 1 {
		t.Fatalf("a redemption crossing a refresh triggered %d callbacks, want 1", count)
	}
	tick <- clock.Now()
	clock.timer(t)
	if count := calls.Load(); count != 2 {
		t.Errorf("a subsequent scheduled refresh triggered %d callbacks, want 2", count)
	}
}

type testComputeListenerBlockedRedeem struct {
	*testComputeDaemon
	entered chan struct{}
	release chan struct{}
}

func (self *testComputeListenerBlockedRedeem) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if method == sidecarControlMethodComputeRedeem {
		close(self.entered)
		select {
		case <-self.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return self.testComputeDaemon.call(ctx, method, params, confirmed, result)
}

func TestSidecarComputeListenerKeepsRefreshingDuringPendingActions(t *testing.T) {
	daemon := &testComputeListenerBlockedRedeem{
		testComputeDaemon: newTestComputeDaemon(map[string]any{
			sidecarControlMethodComputeBalance: testComputeBalance(true, true),
			sidecarControlMethodComputeRedeem:  &sidecar.ComputeRedemption{CreditNanoUsd: 10_000_000_000},
			"compute.auto_renew.set":           &sidecar.ComputeAutoRenew{},
		}),
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	compute := newTestComputeListenerSidecar(t, daemon).Compute()
	clock := &testComputeListenerClock{armed: make(chan chan time.Time, 4)}
	compute.clock = clock
	notified := make(chan int, 4)
	calls := 0
	sub := compute.AddListener(testComputeListenerFunc(func() {
		calls++
		notified <- calls
	}))
	defer sub.Close()
	tick := clock.timer(t)
	result := make(chan error, 1)
	go func() {
		_, err := compute.Redeem("SYNTHETICCODE1234")
		result <- err
	}()
	select {
	case <-daemon.entered:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the redemption did not reach the barrier")
	}
	if err := compute.AutoRenew(`{"mode":"threshold","on":false}`); !errors.Is(err, errSidecarComputePlansUnavailable) {
		t.Fatalf("an unverified change did not fail closed: %v", err)
	}
	awaitNotification := func(want int) {
		t.Helper()
		select {
		case count := <-notified:
			if count != want {
				t.Fatalf("received callback %d, want %d", count, want)
			}
		case <-time.After(testSidecarTimeout):
			t.Fatalf("missing callback %d", want)
		}
	}
	for want := 1; want <= 2; want++ {
		tick <- clock.Now()
		awaitNotification(want)
		tick = clock.timer(t)
	}
	for _, call := range daemon.taken()[1:] {
		if call.method == sidecarControlMethodComputeBalance {
			t.Fatal("a refresh read the balance while redemption was pending")
		}
	}
	close(daemon.release)
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(testSidecarTimeout):
		t.Fatal("the redemption did not finish")
	}
	awaitNotification(3)
}

func TestSidecarComputeListenerPinsTheStatusSelectedNetwork(t *testing.T) {
	for _, crossing := range []string{"a new generation", "a switch away and back"} {
		networkA := sidecarControlNetworkStatus{NetworkId: NewId(), SidecarId: NewId(), State: sidecarRemoteStateOnline, Generation: 1}
		networkB := sidecarControlNetworkStatus{NetworkId: NewId(), SidecarId: NewId(), State: sidecarRemoteStateOnline, Generation: 1}
		status := func(rows ...sidecarControlNetworkStatus) *sidecarControlStatus {
			return &sidecarControlStatus{State: sidecarRemoteStateOnline, Generation: 1, Networks: rows}
		}
		daemon := &testComputeListenerBlockedRefresh{
			testComputeDaemon: newTestComputeDaemon(map[string]any{
				sidecarControlMethodStatus:         status(networkA, networkB),
				sidecarControlMethodComputeBalance: testComputeBalance(true, true),
			}),
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		ctx := t.Context()
		remote := newSidecarRemoteBackend(ctx, func(context.Context) (sidecarControlChannel, error) { return daemon, nil }, defaultSidecarRemoteSettings(), nil, nil)
		compute := newTestComputeListenerSidecar(t, remote).Compute()
		if snapshot, ok := compute.refreshSnapshot(ctx); !ok || snapshot.network != networkA.NetworkId.String() || remote.network() != "" {
			t.Fatal("the first balance read did not use the unpaired handle's status-selected network")
		}
		oldAccepted := make(chan bool, 1)
		go func() {
			_, ok := compute.refreshSnapshot(ctx)
			oldAccepted <- ok
		}()
		select {
		case <-daemon.entered:
		case <-time.After(testSidecarTimeout):
			t.Fatal("the second balance read did not reach the barrier")
		}
		// Top-level status stays the same while the row the watcher follows changes.
		before := remote.revision()
		if crossing == "a new generation" {
			networkA.Generation++
		} else {
			remote.applyStatusAt(status(networkB, networkA), true, false, remote.revision())
		}
		remote.applyStatusAt(status(networkA, networkB), true, false, remote.revision())
		close(daemon.release)
		if remote.revision() != before {
			t.Errorf("%s changed the backend's existing control revision", crossing)
		}
		select {
		case accepted := <-oldAccepted:
			if accepted {
				t.Errorf("a balance from before %s was accepted", crossing)
			}
		case <-time.After(testSidecarTimeout):
			t.Fatal("the crossed balance read did not finish")
		}
		remote.applyStatusAt(status(networkB, networkA), true, false, remote.revision())
		if snapshot, ok := compute.refreshSnapshot(ctx); !ok || snapshot.network != networkB.NetworkId.String() || remote.network() != "" {
			t.Fatal("the next balance read did not follow the new unpaired selection")
		}
		calls := daemon.taken()
		if len(calls) != 4 || calls[0].method != sidecarControlMethodStatus {
			t.Fatalf("selection and balance produced %d daemon calls, want one status and three balance reads", len(calls))
		}
		for index, want := range []string{networkA.NetworkId.String(), networkA.NetworkId.String(), networkB.NetworkId.String()} {
			call := calls[index+1]
			var params sidecarControlComputeParams
			if err := json.Unmarshal(call.params, &params); err != nil || params.Network != want || call.method != sidecarControlMethodComputeBalance || call.confirmed {
				t.Errorf("read %d did not explicitly select the followed network", index)
			}
		}
	}
}

func TestSidecarComputeListenerUsesTheNewestAcceptedStatus(t *testing.T) {
	networkA := sidecarControlNetworkStatus{NetworkId: NewId(), SidecarId: NewId(), State: sidecarRemoteStateOnline, Generation: 5}
	networkB := sidecarControlNetworkStatus{NetworkId: NewId(), SidecarId: NewId(), State: sidecarRemoteStateOnline, Generation: 5}
	networkC := sidecarControlNetworkStatus{NetworkId: NewId(), SidecarId: NewId(), State: sidecarRemoteStateOnline, Generation: 2}
	status := func(rows ...sidecarControlNetworkStatus) *sidecarControlStatus {
		return &sidecarControlStatus{State: rows[0].State, Generation: rows[0].Generation, Networks: rows}
	}
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodStatus:         status(networkA, networkB, networkC),
		sidecarControlMethodComputeBalance: testComputeBalance(true, true),
	})
	ctx := t.Context()
	remote := newSidecarRemoteBackend(ctx, func(context.Context) (sidecarControlChannel, error) { return daemon, nil }, defaultSidecarRemoteSettings(), nil, nil)
	compute := newTestComputeListenerSidecar(t, remote).Compute()
	if err := remote.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	readStatus := func(answer *sidecarControlStatus) *sidecarControlStatus {
		t.Helper()
		testComputeListenerSetReply(daemon, sidecarControlMethodStatus, answer)
		reply := &sidecarControlStatus{}
		if err := remote.call(ctx, sidecarControlMethodStatus, nil, false, reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	assertSelection := func(want *Id) sidecarComputeSelection {
		t.Helper()
		snapshot, ok := compute.refreshSnapshot(ctx)
		if !ok || snapshot.network != want.String() {
			t.Fatal("the balance read did not use the newest status selection")
		}
		return snapshot.sidecarComputeSelection
	}
	revision := remote.revision()
	earlier := readStatus(status(networkA, networkB, networkC))
	later := readStatus(status(networkB, networkA, networkC))
	remote.applyStatusAt(later, true, false, revision)
	if remote.revision() != revision {
		t.Fatal("the aggregate status changed before the crossed replies could share the same revision")
	}
	remote.applyStatusAt(earlier, false, false, revision)
	assertSelection(networkB.NetworkId)

	// The new network has its own generation. A replay for its older generation cannot move the watch.
	remote.applyStatusAt(readStatus(status(networkC, networkB, networkA)), true, false, remote.revision())
	selected := assertSelection(networkC.NetworkId)
	stale := networkC
	stale.Generation--
	remote.applyStatusAt(readStatus(status(stale, networkB, networkA)), true, false, remote.revision())
	if actual := assertSelection(networkC.NetworkId); actual != selected {
		t.Fatal("a refused generation changed the watch's selected identity")
	}
}

func TestSidecarComputeListenerUsesTheNewestStatusForEventRefresh(t *testing.T) {
	network := sidecarControlNetworkStatus{NetworkId: NewId(), SidecarId: NewId(), State: sidecarRemoteStateOnline, Generation: 5}
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodStatus:         &sidecarControlStatus{Networks: []sidecarControlNetworkStatus{network}},
		sidecarControlMethodComputeBalance: testComputeBalance(true, true),
	})
	ctx := t.Context()
	var states []string
	remote := newSidecarRemoteBackend(ctx, func(context.Context) (sidecarControlChannel, error) { return daemon, nil }, defaultSidecarRemoteSettings(),
		func(_ int64, state string, _ string, _ bool) { states = append(states, state) }, nil)
	compute := newTestComputeListenerSidecar(t, remote).Compute()
	if err := remote.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	states = nil
	remote.setEventsCarry(true)
	clock := &testComputeListenerClock{armed: make(chan chan time.Time, 4)}
	compute.clock = clock
	var callbacks atomic.Int64
	sub := compute.AddListener(testComputeListenerFunc(func() { callbacks.Add(1) }))
	defer sub.Close()
	tick := clock.timer(t)
	readStatus := func(state string) *sidecarControlStatus {
		t.Helper()
		row := network
		row.State = state
		testComputeListenerSetReply(daemon, sidecarControlMethodStatus, &sidecarControlStatus{Networks: []sidecarControlNetworkStatus{row}})
		reply := &sidecarControlStatus{}
		if err := remote.call(ctx, sidecarControlMethodStatus, nil, false, reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	for _, scenario := range []struct {
		name         string
		state        string
		always       bool
		wantEmission bool
	}{
		{name: "initial subscription with changed state", state: sidecarRemoteStateOffline, wantEmission: true},
		{name: "initial subscription with unchanged state", state: sidecarRemoteStateOffline},
		{name: "gap with unchanged state", state: sidecarRemoteStateOffline, always: true, wantEmission: true},
		{name: "gap with changed state", state: sidecarRemoteStateOnline, always: true, wantEmission: true},
	} {
		states = nil
		prior, _ := remote.state()
		selection := remote.computeSelection()
		eventReply := readStatus(sidecarRemoteStateLocked)
		ordinary := readStatus(scenario.state)
		remote.applyStatusAt(ordinary, false, false, selection.identityRevision)
		if state, _ := remote.state(); state != prior || len(states) != 0 {
			t.Fatalf("%s: the ordinary status read replaced the state carried by events", scenario.name)
		}
		remote.applyStatusAt(eventReply, true, scenario.always, selection.identityRevision)
		var want []string
		if scenario.wantEmission {
			want = []string{scenario.state}
		}
		state, _ := remote.state()
		if state != scenario.state || !slices.Equal(states, want) {
			t.Fatalf("%s: the event refresh delivered %v and left state %s", scenario.name, states, state)
		}
		if actual := remote.computeSelection(); actual.network != selection.network || actual.statusFirstRevision != selection.statusFirstRevision {
			t.Fatalf("%s: the event refresh rewound the watch's selected row", scenario.name)
		}
	}
	tick <- clock.Now()
	clock.timer(t)
	if count := callbacks.Load(); count != 1 {
		t.Errorf("the next interval delivered %d compute callbacks, want 1", count)
	}
}

func TestSidecarComputeListenerCloseCancelsInFlightRefresh(t *testing.T) {
	daemon := &testComputeListenerBlockedRefresh{
		testComputeDaemon: newTestComputeDaemon(map[string]any{
			sidecarControlMethodComputeBalance: testComputeBalance(true, true),
		}),
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	held := newTestComputeListenerSidecar(t, daemon)
	compute := held.Compute()
	clock := &testComputeListenerClock{armed: make(chan chan time.Time, 4)}
	compute.clock = clock
	var calls atomic.Int64
	sub := compute.AddListener(testComputeListenerFunc(func() { calls.Add(1) }))
	defer sub.Close()
	clock.timer(t) <- clock.Now()
	select {
	case <-daemon.entered:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the scheduled balance read did not reach the barrier")
	}
	compute.stateLock.Lock()
	done := compute.watch.done
	compute.stateLock.Unlock()
	held.Close()
	select {
	case <-done:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the compute refresh survived closing the Sidecar")
	}
	if count := calls.Load(); count != 0 {
		t.Errorf("the canceled refresh triggered %d callbacks", count)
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

// The first public Close can still be removing the owner's callback after a second Close has returned.
func TestSidecarComputeListenerStopsAtConcurrentPublicClose(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeBalance: testComputeBalance(true, true)})
	held := newTestComputeListenerSidecar(t, daemon)
	compute := held.Compute()
	clock := &testComputeListenerClock{armed: make(chan chan time.Time, 4)}
	compute.clock = clock
	var calls atomic.Int64
	sub := compute.AddListener(testComputeListenerFunc(func() { calls.Add(1) }))
	defer sub.Close()
	tick := clock.timer(t)
	compute.stateLock.Lock()
	watchDone := compute.watch.done
	compute.stateLock.Unlock()

	removing, releaseRemoval := make(chan struct{}), make(chan struct{})
	held.stateLock.Lock()
	remove := held.removeEventCallback
	held.removeEventCallback = func() {
		close(removing)
		<-releaseRemoval
		if remove != nil {
			remove()
		}
	}
	held.stateLock.Unlock()
	firstClosed := make(chan struct{})
	go func() {
		defer close(firstClosed)
		held.Close()
	}()
	t.Cleanup(func() {
		close(releaseRemoval)
		select {
		case <-firstClosed:
		case <-time.After(testSidecarTimeout):
			t.Error("the first Close did not finish after event removal resumed")
		}
	})
	awaitTestSidecarCloseValue(t, removing)
	secondClosed := make(chan struct{})
	go func() {
		defer close(secondClosed)
		held.Close()
	}()
	awaitTestSidecarCloseValue(t, secondClosed)
	var lateCalls atomic.Int64
	lateSub := compute.AddListener(testComputeListenerFunc(func() { lateCalls.Add(1) }))
	defer lateSub.Close()
	compute.stateLock.Lock()
	listeners := len(compute.listeners)
	compute.stateLock.Unlock()
	if listeners != 1 {
		t.Errorf("the held wrapper has %d listeners after the second Close, want only the original", listeners)
	}

	tick <- clock.Now()
	select {
	case <-clock.armed:
	case <-watchDone:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the refresh did not finish after the second Close")
	}
	if existing, late := calls.Load(), lateCalls.Load(); existing != 0 || late != 0 {
		t.Errorf("a refresh after the second Close delivered %d existing and %d late notifications", existing, late)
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
