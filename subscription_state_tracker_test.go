//go:build !ios_extension

package sdk

// Tests of SubscriptionStateTracker (subscription_state_tracker.go): when it
// reads the details, what it keeps across a failed or dropped read, and what
// the listeners see. The details are a fake that answers when the test says,
// and the clock is the test's.

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// The fake details: each read waits for answer.
type subscriptionStateDetailsFake struct {
	stateLock sync.Mutex
	callbacks []SubscriptionDetailsCallback
}

func (self *subscriptionStateDetailsFake) read(callback SubscriptionDetailsCallback) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.callbacks = append(self.callbacks, callback)
}

func (self *subscriptionStateDetailsFake) reads() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.callbacks)
}

// Answers the read at index.
func (self *subscriptionStateDetailsFake) answer(index int, result *SubscriptionDetailsResult, err error) {
	self.stateLock.Lock()
	callback := self.callbacks[index]
	self.stateLock.Unlock()
	callback.Result(result, err)
}

type subscriptionStateListenerCount struct {
	stateLock sync.Mutex
	count     int
}

func (self *subscriptionStateListenerCount) SubscriptionStateChanged() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.count += 1
}

func (self *subscriptionStateListenerCount) get() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.count
}

// A balance with a plan on store, and the stores billing it.
func subscriptionStateTestBalance(store string, pastDue bool) *SubscriptionBalanceResult {
	balance := &SubscriptionBalanceResult{}
	if store != "" {
		balance.CurrentSubscription = &Subscription{Store: store, Plan: "supporter"}
		balance.Subscriptions = NewSubscriptionList()
		balance.Subscriptions.Add(&Subscription{Store: store, Plan: "supporter"})
	}
	if pastDue {
		balance.PaymentPastDue = &PaymentPastDue{Store: "stripe", FailTime: "2026-12-01T00:00:00Z", UpdatePaymentUrl: "https://ur.io/app/subscription", FirstCharge: true}
	}
	return balance
}

// Details with one entry on store in a trial ending at end.
func subscriptionStateTestDetails(store string, end time.Time, autoRenew bool) *SubscriptionDetailsResult {
	details := &SubscriptionDetailsResult{Subscriptions: NewSubscriptionDetailList()}
	details.Subscriptions.Add(&SubscriptionDetail{
		Store:          store,
		Cadence:        "yearly",
		AutoRenew:      autoRenew,
		AutoRenewKnown: true,
		Trial: &SubscriptionTrial{
			EndTime: end.UTC().Format(time.RFC3339),
			Price:   &SubscriptionPrice{AmountMicros: 39_990_000, Currency: "USD"},
		},
	})
	return details
}

func TestSubscriptionStateTrackerReadsTheDetailsWhenDue(t *testing.T) {
	fake := &subscriptionStateDetailsFake{}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	tracker := newSubscriptionStateTracker(fake.read, true, clock, defaultSubscriptionStateTrackerSettings())
	listener := &subscriptionStateListenerCount{}
	tracker.AddSubscriptionStateListener(listener)
	end := now.Add(14 * 24 * time.Hour)

	// a free plan reads nothing; the trial is known: there is none
	tracker.UpdateBalance(subscriptionStateTestBalance("", false))
	if fake.reads() != 0 || tracker.GetTrialStatus() != nil || !tracker.GetState().TrialKnown || listener.get() != 1 {
		t.Fatalf("free: reads %d, trial %+v, state %+v, notified %d", fake.reads(), tracker.GetTrialStatus(), tracker.GetState(), listener.get())
	}

	// a plan: one read, and until it answers the trial is not known, so the
	// reminder is left as it is
	tracker.UpdateBalance(subscriptionStateTestBalance("stripe", false))
	tracker.UpdateBalance(subscriptionStateTestBalance("stripe", false))
	if fake.reads() != 1 {
		t.Fatalf("reads %d, want one in flight", fake.reads())
	}
	if tracker.GetState().TrialKnown || listener.get() != 2 {
		t.Fatalf("before the read: state %+v, notified %d", tracker.GetState(), listener.get())
	}
	if plan := tracker.TrialReminderPlan(true, "trial-scheduled"); plan.Action != TrialReminderActionNone {
		t.Fatalf("the reminder before the read: %+v", plan)
	}
	// then its trial shows
	fake.answer(0, subscriptionStateTestDetails("stripe", end, true), nil)
	trial := tracker.GetTrialStatus()
	if trial == nil || trial.EndTimeMillis != end.UnixMilli() || !trial.Renews || trial.MessageKey != TrialStatusMessageThenYearly {
		t.Fatalf("trial %+v", trial)
	}
	if listener.get() != 3 {
		t.Fatalf("notified %d, want once more", listener.get())
	}

	// the same balance reads nothing more, until the refresh interval
	tracker.UpdateBalance(subscriptionStateTestBalance("stripe", false))
	if fake.reads() != 1 || listener.get() != 3 {
		t.Fatalf("an unchanged balance read again: %d, notified %d", fake.reads(), listener.get())
	}
	now = now.Add(6 * time.Hour)
	tracker.UpdateBalance(subscriptionStateTestBalance("stripe", false))
	if fake.reads() != 2 {
		t.Fatalf("after the refresh interval: reads %d", fake.reads())
	}

	// renewal turned off in the store: the next answer says so
	fake.answer(1, subscriptionStateTestDetails("stripe", end, false), nil)
	if trial := tracker.GetTrialStatus(); trial == nil || trial.Renews || trial.MessageKey != TrialStatusMessageNoRenew {
		t.Fatalf("renewal off: %+v", trial)
	}
	if plan := tracker.TrialReminderPlan(true, "trial-old"); plan.Action != TrialReminderActionCancel || plan.CancelId != "trial-old" {
		t.Fatalf("the reminder of a trial that won't renew: %+v", plan)
	}

	// Refresh reads at once
	tracker.Refresh()
	if fake.reads() != 3 {
		t.Fatalf("refresh: reads %d", fake.reads())
	}
	fake.answer(2, subscriptionStateTestDetails("stripe", end, true), nil)

	// the balance's stores change (a purchase on another store): read
	moved := subscriptionStateTestBalance("stripe", false)
	moved.Subscriptions.Add(&Subscription{Store: "apple", Plan: "supporter"})
	tracker.UpdateBalance(moved)
	if fake.reads() != 4 {
		t.Fatalf("stores changed: reads %d", fake.reads())
	}
	fake.answer(3, subscriptionStateTestDetails("stripe", end, true), nil)

	// the trial ends: read to learn whether it converted, and it shows no
	// more
	now = end
	tracker.UpdateBalance(moved)
	if tracker.GetTrialStatus() != nil {
		t.Fatalf("an ended trial shows: %+v", tracker.GetTrialStatus())
	}
	if fake.reads() != 5 {
		t.Fatalf("after the trial's end: reads %d", fake.reads())
	}
}

func TestSubscriptionStateTrackerFailedAndDroppedReads(t *testing.T) {
	fake := &subscriptionStateDetailsFake{}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	tracker := newSubscriptionStateTracker(fake.read, false, clock, defaultSubscriptionStateTrackerSettings())
	listener := &subscriptionStateListenerCount{}
	tracker.AddSubscriptionStateListener(listener)
	end := now.Add(14 * 24 * time.Hour)

	tracker.UpdateBalance(subscriptionStateTestBalance("google", false))
	fake.answer(0, subscriptionStateTestDetails("google", end, true), nil)
	if tracker.GetTrialStatus() == nil {
		t.Fatalf("no trial")
	}

	// a failed read keeps the trial, and waits 5 minutes before the next
	tracker.Refresh()
	fake.answer(1, nil, errors.New("synthetic failure"))
	if tracker.GetTrialStatus() == nil {
		t.Fatalf("a failed read dropped the trial")
	}
	tracker.Refresh()
	if fake.reads() != 2 {
		t.Fatalf("read again inside the wait: %d", fake.reads())
	}
	now = now.Add(5 * time.Minute)
	tracker.Refresh()
	if fake.reads() != 3 {
		t.Fatalf("after the wait: reads %d", fake.reads())
	}

	// the plan goes (refunded, or ended unpaid) while that read is in flight:
	// the trial leaves at once, and the read's answer is dropped
	notified := listener.get()
	tracker.UpdateBalance(subscriptionStateTestBalance("", false))
	if tracker.GetTrialStatus() != nil || listener.get() != notified+1 {
		t.Fatalf("no plan: trial %+v, notified %d", tracker.GetTrialStatus(), listener.get()-notified)
	}
	fake.answer(2, subscriptionStateTestDetails("google", end, true), nil)
	if tracker.GetTrialStatus() != nil {
		t.Fatalf("a dropped read brought the trial back")
	}
	if plan := tracker.TrialReminderPlan(true, "trial-old"); plan.Action != TrialReminderActionCancel {
		t.Fatalf("the reminder after a refund: %+v", plan)
	}

	// a failing payment shows from the balance alone, with no read
	reads := fake.reads()
	tracker.UpdateBalance(subscriptionStateTestBalance("", true))
	notice := tracker.GetPaymentFailedNotice()
	if notice == nil || !notice.FirstCharge || notice.MessageKey != PaymentFailedMessageFirstCharge || notice.CryptoOffered || fake.reads() != reads {
		t.Fatalf("payment failed: %+v, reads %d", notice, fake.reads()-reads)
	}

	// closed: no read starts, and answers are dropped
	tracker.Close()
	tracker.UpdateBalance(subscriptionStateTestBalance("stripe", false))
	if fake.reads() != reads {
		t.Fatalf("a closed tracker read")
	}
}
