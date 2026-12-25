//go:build !ios_extension

// The tests of subscription_state_pro_ending_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of subscription_state_pro_ending_test.go
// builds there.
package sdk

import (
	"errors"
	"testing"
	"time"
)

// The tracker carries the notice from the details it reads: none until they
// are read, none from a failed read, and gone with the plan.
func TestSubscriptionStateTrackerProEnding(t *testing.T) {
	fake := &subscriptionStateDetailsFake{}
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	tracker := newSubscriptionStateTracker(fake.read, true, clock, defaultSubscriptionStateTrackerSettings())
	listener := &subscriptionStateListenerCount{}
	tracker.AddSubscriptionStateListener(listener)
	end := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	gift := &SubscriptionDetailsResult{Subscriptions: NewSubscriptionDetailList()}
	gift.Subscriptions.Add(&SubscriptionDetail{
		Store:          "gift",
		Plan:           "supporter",
		Cadence:        SubscriptionCadenceYearly,
		StartTime:      end.AddDate(-1, 0, 0).Format(time.RFC3339),
		EndTime:        end.Format(time.RFC3339),
		AutoRenewKnown: true,
	})

	tracker.UpdateBalance(subscriptionStateTestBalance("gift", false))
	if tracker.GetProEnding() != nil || fake.reads() != 1 {
		t.Fatalf("before the read: %+v, reads %d", tracker.GetProEnding(), fake.reads())
	}
	// a failed first read makes no end
	fake.answer(0, nil, errors.New("synthetic failure"))
	if tracker.GetProEnding() != nil {
		t.Fatalf("a failed read made an end: %+v", tracker.GetProEnding())
	}

	now = now.Add(5 * time.Minute)
	notified := listener.get()
	tracker.Refresh()
	fake.answer(1, gift, nil)
	ending := tracker.GetProEnding()
	if ending == nil || ending.Store != "gift" || ending.EndTimeMillis != end.UnixMilli() ||
		ending.NoticeTimeMillis != end.Add(-14*24*time.Hour).UnixMilli() || ending.Crypto || !ending.NotificationAllowed {
		t.Fatalf("pro ending %+v", ending)
	}
	if listener.get() != notified+1 {
		t.Fatalf("notified %d, want once", listener.get()-notified)
	}
	if !ProEndingBannerShows(ending, false, now.UnixMilli()) || !ProEndingNotificationDue(ending, now.UnixMilli()) {
		t.Fatalf("not due at %s", now)
	}

	// a failed read keeps the end read before
	now = now.Add(6 * time.Hour)
	tracker.UpdateBalance(subscriptionStateTestBalance("gift", false))
	fake.answer(2, nil, errors.New("synthetic failure"))
	if tracker.GetProEnding() == nil {
		t.Fatalf("a failed read dropped the end")
	}

	// the plan goes: so does the end
	tracker.UpdateBalance(subscriptionStateTestBalance("", false))
	if tracker.GetProEnding() != nil {
		t.Fatalf("no plan: %+v", tracker.GetProEnding())
	}
}
