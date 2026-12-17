//go:build !ios_extension

package sdk

// Tests of the Pro-ending notice beyond the shared vectors
// (js/test/subscription_state_vectors.json, TestSubscriptionStateVectors): the
// banner's and the notification's edges, every coin's market, and the tracker
// carrying the notice from the details it reads.

import (
	"errors"
	"testing"
	"time"
)

// The banner and the notification start at the notice time and stop at the
// end; nil is none.
func TestProEndingWindowEdges(t *testing.T) {
	end := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC).UnixMilli()
	notice := end - 14*24*time.Hour.Milliseconds()
	ending := &ProEndingStatus{Store: "gift", EndTimeMillis: end, NoticeTimeMillis: notice, NotificationAllowed: true}
	for _, c := range []struct {
		now  int64
		want bool
	}{
		{notice - 1, false},
		{notice, true},
		{end - 1, true},
		{end, false},
	} {
		if got := ProEndingBannerShows(ending, false, c.now); got != c.want {
			t.Errorf("banner at %d: %t, want %t", c.now-notice, got, c.want)
		}
		if got := ProEndingNotificationDue(ending, c.now); got != c.want {
			t.Errorf("notification at %d: %t, want %t", c.now-notice, got, c.want)
		}
	}
	if ProEndingBannerShows(ending, true, notice) {
		t.Errorf("the banner beside the crypto term's own notice")
	}
	notAllowed := *ending
	notAllowed.NotificationAllowed = false
	if ProEndingNotificationDue(&notAllowed, notice) || !ProEndingBannerShows(&notAllowed, false, notice) {
		t.Errorf("a store with no notification: the banner alone")
	}
	if ProEndingBannerShows(nil, false, notice) || ProEndingNotificationDue(nil, notice) {
		t.Errorf("nil shows")
	}
}

// Every coin this sdk sells is a coin's year: a new coin's market needs no
// change here.
func TestProEndingEveryCoinMarket(t *testing.T) {
	for asset, coin := range cryptoAssetCoins {
		if !proEndingStoreCoin(coin.market) {
			t.Errorf("%s: market %q is not a coin's", asset, coin.market)
		}
		if proEndingStoreNotifies(coin.market) {
			t.Errorf("%s: market %q may notify", asset, coin.market)
		}
	}
	for _, store := range []string{"", "gift", "manual", "stripe", "apple", "google", "gamma", "x402", "apple_family"} {
		if proEndingStoreCoin(store) {
			t.Errorf("%q is a coin's", store)
		}
	}
}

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
