//go:build !ios_extension

package sdk

// Tests of the other-plan notice outside the shared vectors
// (subscription_state_test.go): the app stores' builds, the field on the wire,
// and what the tracker does when the user closes it, in this run and after a
// restart.

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

const (
	otherPlanTestCreditTime = "2026-12-22T15:00:00Z"
	otherPlanTestAppleUrl   = "https://apps.apple.com/account/subscriptions"
	otherPlanTestGoogleUrl  = "https://play.google.com/store/account/subscriptions"
	otherPlanTestUrIoUrl    = "https://ur.io/app/subscription"
)

// A balance whose crypto payment was credited beside a plan on store.
func otherPlanTestBalance(store string, renewalOff bool, creditTime string, manageUrl string) *SubscriptionBalanceResult {
	balance := subscriptionStateTestBalance("solana", false)
	balance.CryptoOtherPlan = &CryptoOtherPlan{
		Store:      store,
		RenewalOff: renewalOff,
		CreditTime: creditTime,
		ManageUrl:  manageUrl,
	}
	return balance
}

// The builds that sell no crypto are the App Store's and Google Play's.
func TestSubscriptionStateAppStore(t *testing.T) {
	for _, c := range []struct {
		cryptoPaySupported bool
		goos               string
		want               string
	}{
		{false, "ios", "apple"},
		{false, "darwin", "apple"},
		{false, "android", "google"},
		{true, "darwin", ""},
		{true, "android", ""},
		{true, "windows", ""},
		{true, "linux", ""},
		{false, "linux", ""},
	} {
		if got := subscriptionStateAppStore(c.cryptoPaySupported, c.goos); got != c.want {
			t.Errorf("crypto %t on %s: %q, want %q", c.cryptoPaySupported, c.goos, got, c.want)
		}
	}
}

// An App Store or Google Play build links to its own store's page alone: every
// other plan still has its words, with no action.
func TestOtherPlanNoticeInAppStoreBuilds(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC).UnixMilli()
	manageUrls := map[string]string{
		"apple":  otherPlanTestAppleUrl,
		"google": otherPlanTestGoogleUrl,
		"stripe": otherPlanTestUrIoUrl,
		"gamma":  "https://gamma.example/manage",
	}
	for _, appStore := range []string{"apple", "google"} {
		for store, manageUrl := range manageUrls {
			balance := otherPlanTestBalance(store, false, otherPlanTestCreditTime, manageUrl)
			notice := subscriptionStateFor(balance, nil, false, appStore, "", now).OtherPlan
			if notice == nil || notice.RenewalOff || notice.MessageKey != otherPlanRenewsMessage(store) {
				t.Fatalf("%s plan in the %s build: %+v", store, appStore, notice)
			}
			want := ""
			if store == appStore {
				want = manageUrl
			}
			if notice.CancelUrl != want || notice.CancelOnUrIo {
				t.Errorf("%s plan in the %s build opens %q, on ur.io %t, want %q", store, appStore, notice.CancelUrl, notice.CancelOnUrIo, want)
			}
		}
	}
}

// The server's field reaches the notice, and its absence (nothing to say, or an
// older server) is no notice.
func TestCryptoOtherPlanWire(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC).UnixMilli()
	var balance SubscriptionBalanceResult
	if err := json.Unmarshal([]byte(`{"crypto_other_plan": {
		"store": "apple",
		"trial": true,
		"renewal_off": false,
		"credit_time": "2026-12-22T15:00:00Z",
		"end_time": "2027-01-05T10:00:00Z",
		"manage_url": "https://apps.apple.com/account/subscriptions"
	}}`), &balance); err != nil {
		t.Fatal(err)
	}
	want := CryptoOtherPlan{
		Store:      "apple",
		Trial:      true,
		CreditTime: "2026-12-22T15:00:00Z",
		EndTime:    "2027-01-05T10:00:00Z",
		ManageUrl:  otherPlanTestAppleUrl,
	}
	if balance.CryptoOtherPlan == nil || *balance.CryptoOtherPlan != want {
		t.Fatalf("crypto other plan %+v, want %+v", balance.CryptoOtherPlan, want)
	}
	if notice := SubscriptionStateFor(&balance, nil, true, now).OtherPlan; notice == nil || notice.CancelUrl != otherPlanTestAppleUrl {
		t.Fatalf("notice %+v", notice)
	}

	var older SubscriptionBalanceResult
	if err := json.Unmarshal([]byte(`{"balance_byte_count": 1}`), &older); err != nil {
		t.Fatal(err)
	}
	if notice := SubscriptionStateFor(&older, nil, true, now).OtherPlan; notice != nil {
		t.Fatalf("notice %+v without the field", notice)
	}
}

// A tracker that keeps what the user closed in localState, with no details.
func otherPlanTestTracker(localState *LocalState) (*SubscriptionStateTracker, *subscriptionStateDetailsFake, *subscriptionStateListenerCount) {
	fake := &subscriptionStateDetailsFake{}
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	tracker := newSubscriptionStateTracker(fake.read, true, func() time.Time { return now }, defaultSubscriptionStateTrackerSettings())
	tracker.closedOtherPlan = localState
	listener := &subscriptionStateListenerCount{}
	tracker.AddSubscriptionStateListener(listener)
	return tracker, fake, listener
}

// Closing the notice that we turned the renewal off takes it off every screen at
// once, and it stays closed, also after a restart. A later payment's shows.
func TestCloseOtherPlanNotice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	localState := newLocalState(ctx, dir)

	tracker, _, listener := otherPlanTestTracker(localState)
	tracker.UpdateBalance(otherPlanTestBalance("stripe", true, otherPlanTestCreditTime, ""))
	if notice := tracker.GetOtherPlanNotice(); notice == nil || !notice.RenewalOff || notice.MessageKey != OtherPlanMessageRenewalOff {
		t.Fatalf("notice %+v", notice)
	}
	notified := listener.get()
	tracker.CloseOtherPlanNotice()
	if notice := tracker.GetOtherPlanNotice(); notice != nil {
		t.Fatalf("closed, and still shown: %+v", notice)
	}
	if listener.get() != notified+1 {
		t.Fatalf("notified %d times by the close, want once", listener.get()-notified)
	}
	// the next poll of the same balance
	tracker.UpdateBalance(otherPlanTestBalance("stripe", true, otherPlanTestCreditTime, ""))
	if notice := tracker.GetOtherPlanNotice(); notice != nil {
		t.Fatalf("the next balance shows it again: %+v", notice)
	}
	tracker.Close()

	// a restart
	restarted, _, _ := otherPlanTestTracker(newLocalState(ctx, dir))
	restarted.UpdateBalance(otherPlanTestBalance("stripe", true, otherPlanTestCreditTime, ""))
	if notice := restarted.GetOtherPlanNotice(); notice != nil {
		t.Fatalf("after a restart it shows again: %+v", notice)
	}
	restarted.UpdateBalance(otherPlanTestBalance("stripe", true, "2027-12-20T08:00:00Z", ""))
	if notice := restarted.GetOtherPlanNotice(); notice == nil {
		t.Fatal("a later payment's notice does not show")
	}
	restarted.Close()
}

// The notice of a plan that still renews can't be closed. It goes when the
// server leaves it out, and when the server turned the renewal off after all
// the other form shows.
func TestOtherPlanNoticeThatRenewsStays(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	localState := newLocalState(ctx, t.TempDir())

	tracker, _, listener := otherPlanTestTracker(localState)
	defer tracker.Close()
	tracker.UpdateBalance(otherPlanTestBalance("stripe", false, otherPlanTestCreditTime, otherPlanTestUrIoUrl))
	notified := listener.get()
	tracker.CloseOtherPlanNotice()
	notice := tracker.GetOtherPlanNotice()
	if notice == nil || notice.RenewalOff || !notice.CancelOnUrIo || listener.get() != notified {
		t.Fatalf("notice %+v, notified %d", notice, listener.get()-notified)
	}
	if closedId := localState.closedOtherPlanNoticeId(); closedId != "" {
		t.Fatalf("stored as closed: %q", closedId)
	}

	tracker.UpdateBalance(otherPlanTestBalance("stripe", true, otherPlanTestCreditTime, ""))
	if notice := tracker.GetOtherPlanNotice(); notice == nil || !notice.RenewalOff || notice.CancelUrl != "" {
		t.Fatalf("the renewal is off: %+v", notice)
	}

	tracker.UpdateBalance(subscriptionStateTestBalance("solana", false))
	if notice := tracker.GetOtherPlanNotice(); notice != nil {
		t.Fatalf("the server left it out: %+v", notice)
	}
}

// Turning a renewal off moves no plan or store on the balance, so the notice's
// own change reads the details again: the trial's status line must not say that
// the store charges, beside a notice that it won't.
func TestOtherPlanReadsTheDetailsAgain(t *testing.T) {
	tracker, fake, _ := otherPlanTestTracker(nil)
	defer tracker.Close()
	end := time.Date(2027, 1, 5, 10, 0, 0, 0, time.UTC)
	balance := func() *SubscriptionBalanceResult {
		return otherPlanTestBalance("stripe", false, otherPlanTestCreditTime, otherPlanTestUrIoUrl)
	}
	tracker.UpdateBalance(balance())
	fake.answer(0, subscriptionStateTestDetails("stripe", end, true), nil)
	tracker.UpdateBalance(balance())
	if fake.reads() != 1 {
		t.Fatalf("an unchanged balance read the details again: %d reads", fake.reads())
	}
	turnedOff := balance()
	turnedOff.CryptoOtherPlan.RenewalOff = true
	tracker.UpdateBalance(turnedOff)
	if fake.reads() != 2 {
		t.Fatalf("%d reads of the details, want one more", fake.reads())
	}
	fake.answer(1, subscriptionStateTestDetails("stripe", end, false), nil)
	if trial := tracker.GetTrialStatus(); trial == nil || trial.MessageKey != TrialStatusMessageNoRenew {
		t.Fatalf("trial %+v", trial)
	}
}

// What one account closed is no concern of the next one on this device.
func TestSignOutForgetsTheClosedOtherPlanNotice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	localState := newLocalState(ctx, t.TempDir())
	if err := localState.setClosedOtherPlanNoticeId("stripe@1"); err != nil {
		t.Fatal(err)
	}
	if closedId := localState.closedOtherPlanNoticeId(); closedId != "stripe@1" {
		t.Fatalf("closed %q", closedId)
	}
	if err := localState.Logout(); err != nil {
		t.Fatal(err)
	}
	if closedId := localState.closedOtherPlanNoticeId(); closedId != "" {
		t.Fatalf("after a sign-out: %q", closedId)
	}
}
