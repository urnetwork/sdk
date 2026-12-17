//go:build !ios_extension

package sdk

import (
	"context"
	"errors"
	"testing"
	"time"
)

func testingAccountPoints(points ...*AccountPoint) *AccountPointsList {
	list := &AccountPointsList{}
	for _, point := range points {
		list.Add(point)
	}
	return list
}

func testingAccountPoint(event string, nanoPoints int64, accountPaymentId *Id) *AccountPoint {
	return &AccountPoint{Event: event, PointValue: nanoPoints, AccountPaymentId: accountPaymentId}
}

// Each event to its sum, every point to the net, an event this sdk does not
// know included; each point counts its whole points, as every app added them.
func TestAccountPointsSumsOf(t *testing.T) {
	cases := []struct {
		name   string
		points *AccountPointsList
		want   AccountPointsSums
	}{
		{name: "no answer", points: nil, want: AccountPointsSums{}},
		{name: "no points yet", points: testingAccountPoints(), want: AccountPointsSums{}},
		{name: "each event to its sum", points: testingAccountPoints(
			testingAccountPoint(AccountPointEventPayout, 2_000_000, nil),
			testingAccountPoint(AccountPointEventPayout, 3_000_000, nil),
			testingAccountPoint(AccountPointEventPayoutLinkedAccount, 1_000_000, nil),
			testingAccountPoint(AccountPointEventPayoutMultiplier, 5_000_000, nil),
			testingAccountPoint(AccountPointEventPayoutReliability, 4_000_000, nil),
		), want: AccountPointsSums{Net: 15, Payout: 5, LinkedAccount: 1, Multiplier: 5, Reliability: 4}},
		{name: "an event this sdk does not know counts in the net only", points: testingAccountPoints(
			testingAccountPoint("payout_bonus", 7_000_000, nil),
		), want: AccountPointsSums{Net: 7}},
		{name: "each point counts its whole points", points: testingAccountPoints(
			testingAccountPoint(AccountPointEventPayout, 400_000, nil),
			testingAccountPoint(AccountPointEventPayout, 400_000, nil),
			testingAccountPoint(AccountPointEventPayout, 1_600_000, nil),
		), want: AccountPointsSums{Net: 2, Payout: 2}},
	}
	for _, c := range cases {
		if got := AccountPointsSumsOf(c.points); *got != c.want {
			t.Errorf("%s: sums = %+v, want %+v", c.name, *got, c.want)
		}
	}
}

// One payment's points, by event: those it paid out, never another's or one
// not paid out yet.
func TestAccountPointsPaymentSumsOf(t *testing.T) {
	paid := NewId()
	other := NewId()
	points := testingAccountPoints(
		testingAccountPoint(AccountPointEventPayout, 2_000_000, paid),
		testingAccountPoint(AccountPointEventPayoutReliability, 1_000_000, paid),
		testingAccountPoint(AccountPointEventPayout, 9_000_000, other),
		testingAccountPoint(AccountPointEventPayout, 4_000_000, nil),
	)
	cases := []struct {
		name             string
		accountPaymentId *Id
		want             AccountPointsSums
	}{
		{name: "a payment", accountPaymentId: paid, want: AccountPointsSums{Net: 3, Payout: 2, Reliability: 1}},
		{name: "another payment", accountPaymentId: other, want: AccountPointsSums{Net: 9, Payout: 9}},
		{name: "a payment with no points", accountPaymentId: NewId(), want: AccountPointsSums{}},
		{name: "no payment", accountPaymentId: nil, want: AccountPointsSums{}},
	}
	for _, c := range cases {
		if got := AccountPointsPaymentSumsOf(points, c.accountPaymentId); *got != c.want {
			t.Errorf("%s: sums = %+v, want %+v", c.name, *got, c.want)
		}
	}
}

// Loaded once a read answers; a failed read keeps it loaded, so the figures
// shown stay, and is a failure only with nothing shown.
func TestAccountPointsLoadAfterRead(t *testing.T) {
	cases := []struct {
		before   string
		answered bool
		want     string
	}{
		{before: AccountPointsLoadLoading, answered: true, want: AccountPointsLoadLoaded},
		{before: AccountPointsLoadLoading, answered: false, want: AccountPointsLoadFailed},
		{before: AccountPointsLoadLoaded, answered: true, want: AccountPointsLoadLoaded},
		{before: AccountPointsLoadLoaded, answered: false, want: AccountPointsLoadLoaded},
		{before: AccountPointsLoadFailed, answered: false, want: AccountPointsLoadFailed},
		{before: AccountPointsLoadFailed, answered: true, want: AccountPointsLoadLoaded},
	}
	for _, c := range cases {
		if got := AccountPointsLoadAfterRead(c.before, c.answered); got != c.want {
			t.Errorf("AccountPointsLoadAfterRead(%q, %v) = %q, want %q", c.before, c.answered, got, c.want)
		}
	}
}

// The controller's reads, answered by the test: each Refresh's request is
// held until the test answers it.
type testingAccountPointsReads struct {
	callbacks []GetAccountPointsCallback
}

func newTestingAccountPointsViewController(t *testing.T) (*AccountPointsViewController, *testingAccountPointsReads) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	vc := newAccountPointsViewController(ctx, nil)
	t.Cleanup(vc.Close)
	reads := &testingAccountPointsReads{}
	vc.accountPointsRequest = func(callback GetAccountPointsCallback) {
		reads.callbacks = append(reads.callbacks, callback)
	}
	return vc, reads
}

func (self *testingAccountPointsReads) answer(t *testing.T, result *AccountPointsResult, err error) {
	t.Helper()
	if len(self.callbacks) == 0 {
		t.Fatal("no read is out")
	}
	callback := self.callbacks[0]
	self.callbacks = self.callbacks[1:]
	callback.Result(result, err)
}

func testingAccountPointsSnapshot(load string, refreshing bool, sums AccountPointsSums) AccountPointsSnapshot {
	return AccountPointsSnapshot{
		LoadState:     load,
		Refreshing:    refreshing,
		Net:           sums.Net,
		Payout:        sums.Payout,
		LinkedAccount: sums.LinkedAccount,
		Multiplier:    sums.Multiplier,
		Reliability:   sums.Reliability,
	}
}

// A reload that fails keeps the figures shown: Windows wiped them to "-", and
// Linux hid the card while it reloaded and after it failed.
func TestAccountPointsViewControllerKeepsTheFiguresWhenAReloadFails(t *testing.T) {
	vc, reads := newTestingAccountPointsViewController(t)
	if got := *vc.GetSnapshot(); got != testingAccountPointsSnapshot(AccountPointsLoadLoading, false, AccountPointsSums{}) {
		t.Fatalf("before a read: %+v", got)
	}
	vc.Refresh()
	if got := *vc.GetSnapshot(); got != testingAccountPointsSnapshot(AccountPointsLoadLoading, true, AccountPointsSums{}) {
		t.Fatalf("the first load out: %+v", got)
	}
	reads.answer(t, &AccountPointsResult{AccountPoints: testingAccountPoints(
		testingAccountPoint(AccountPointEventPayout, 12_000_000, nil),
		testingAccountPoint(AccountPointEventPayoutLinkedAccount, 3_000_000, nil),
	)}, nil)
	sums := AccountPointsSums{Net: 15, Payout: 12, LinkedAccount: 3}
	if got := *vc.GetSnapshot(); got != testingAccountPointsSnapshot(AccountPointsLoadLoaded, false, sums) {
		t.Fatalf("answered: %+v", got)
	}
	// the reload keeps the figures while it is out, and after it fails
	vc.Refresh()
	if got := *vc.GetSnapshot(); got != testingAccountPointsSnapshot(AccountPointsLoadLoaded, true, sums) {
		t.Fatalf("a reload out: %+v", got)
	}
	reads.answer(t, nil, errors.New("503 Service Unavailable"))
	if got := *vc.GetSnapshot(); got != testingAccountPointsSnapshot(AccountPointsLoadLoaded, false, sums) {
		t.Fatalf("a failed reload: %+v", got)
	}
	// a reload that answers replaces them, none included
	vc.Refresh()
	reads.answer(t, &AccountPointsResult{}, nil)
	if got := *vc.GetSnapshot(); got != testingAccountPointsSnapshot(AccountPointsLoadLoaded, false, AccountPointsSums{}) {
		t.Fatalf("no points any more: %+v", got)
	}
}

// Only a failure with nothing shown is a failure; Refresh is its retry, which
// loads again.
func TestAccountPointsViewControllerFailsOnlyWithNothingShown(t *testing.T) {
	vc, reads := newTestingAccountPointsViewController(t)
	vc.Refresh()
	reads.answer(t, nil, errors.New("503 Service Unavailable"))
	if got := *vc.GetSnapshot(); got != testingAccountPointsSnapshot(AccountPointsLoadFailed, false, AccountPointsSums{}) {
		t.Fatalf("a failed first load: %+v", got)
	}
	// no answer at all is a failure too
	vc.Refresh()
	if got := *vc.GetSnapshot(); got != testingAccountPointsSnapshot(AccountPointsLoadLoading, true, AccountPointsSums{}) {
		t.Fatalf("the retry out: %+v", got)
	}
	reads.answer(t, nil, nil)
	if got := vc.GetSnapshot().LoadState; got != AccountPointsLoadFailed {
		t.Fatalf("a read with no answer: %q", got)
	}
	vc.Refresh()
	reads.answer(t, &AccountPointsResult{AccountPoints: testingAccountPoints(
		testingAccountPoint(AccountPointEventPayoutReliability, 6_000_000, nil),
	)}, nil)
	if got := *vc.GetSnapshot(); got != testingAccountPointsSnapshot(AccountPointsLoadLoaded, false, AccountPointsSums{Net: 6, Reliability: 6}) {
		t.Fatalf("the retry answered: %+v", got)
	}
}

// One read at a time; after Close nothing is read, and an answer still out
// changes nothing.
func TestAccountPointsViewControllerReadsOnceAtATime(t *testing.T) {
	vc, reads := newTestingAccountPointsViewController(t)
	vc.Refresh()
	vc.Refresh()
	if len(reads.callbacks) != 1 {
		t.Fatalf("%d reads out, want 1", len(reads.callbacks))
	}
	vc.Close()
	reads.answer(t, &AccountPointsResult{AccountPoints: testingAccountPoints(
		testingAccountPoint(AccountPointEventPayout, 2_000_000, nil),
	)}, nil)
	if got := vc.GetSnapshot().LoadState; got != AccountPointsLoadLoading {
		t.Fatalf("an answer after Close: %q", got)
	}
	vc.Refresh()
	if len(reads.callbacks) != 0 {
		t.Fatal("a read after Close")
	}
}

// The per-payment points are the last answer's.
func TestAccountPointsViewControllerPaymentPoints(t *testing.T) {
	vc, reads := newTestingAccountPointsViewController(t)
	paid := NewId()
	if got := *vc.GetPaymentPoints(paid); got != (AccountPointsSums{}) {
		t.Fatalf("before a read: %+v", got)
	}
	vc.Refresh()
	reads.answer(t, &AccountPointsResult{AccountPoints: testingAccountPoints(
		testingAccountPoint(AccountPointEventPayout, 2_000_000, paid),
		testingAccountPoint(AccountPointEventPayoutMultiplier, 2_000_000, paid),
		testingAccountPoint(AccountPointEventPayout, 8_000_000, NewId()),
	)}, nil)
	if got := *vc.GetPaymentPoints(paid); got != (AccountPointsSums{Net: 4, Payout: 2, Multiplier: 2}) {
		t.Fatalf("the payment's points: %+v", got)
	}
}

type testingAccountPointsListener struct {
	snapshots chan AccountPointsSnapshot
}

func (self *testingAccountPointsListener) AccountPointsSnapshotChanged(snapshot *AccountPointsSnapshot) {
	self.snapshots <- *snapshot
}

// A listener hears the changes, the last one included.
func TestAccountPointsViewControllerTellsItsListeners(t *testing.T) {
	vc, reads := newTestingAccountPointsViewController(t)
	listener := &testingAccountPointsListener{snapshots: make(chan AccountPointsSnapshot, 16)}
	vc.AddSnapshotListener(listener)
	vc.Refresh()
	reads.answer(t, &AccountPointsResult{AccountPoints: testingAccountPoints(
		testingAccountPoint(AccountPointEventPayout, 3_000_000, nil),
	)}, nil)
	want := testingAccountPointsSnapshot(AccountPointsLoadLoaded, false, AccountPointsSums{Net: 3, Payout: 3})
	timeout := time.After(10 * time.Second)
	for {
		select {
		case snapshot := <-listener.snapshots:
			if snapshot == want {
				return
			}
		case <-timeout:
			t.Fatalf("the listener never heard %+v", want)
		}
	}
}
