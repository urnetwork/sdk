//go:build !ios_extension

package sdk

// Tests of the guest's sign-in request (subscription_state_guest.go): the
// vectors the TypeScript twin replays too (js/test/guest_sign_in_vectors.json),
// and how the tracker puts it off until the next start.

import (
	"encoding/json"
	"os"
	"testing"
)

func TestGuestSignInVectors(t *testing.T) {
	data, err := os.ReadFile("js/test/guest_sign_in_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Name    string                     `json:"name"`
		Balance *SubscriptionBalanceResult `json:"balance"`
		Want    string                     `json:"want"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) < 8 {
		t.Fatalf("%d vectors", len(vectors))
	}
	for _, vector := range vectors {
		if got := GuestSignInFor(vector.Balance); got != vector.Want {
			t.Errorf("%s: %q, want %q", vector.Name, got, vector.Want)
		}
	}
}

// The request opens on the code of an address that was added without it, and
// only then: a guest has no address yet, and an account that signs in with
// anything is never asked for a code.
func TestGuestSignInCodeUserAuth(t *testing.T) {
	user := func(userAuths ...string) *NetworkUser {
		networkUser := &NetworkUser{UserAuths: NewNetworkUserUserAuthList()}
		for _, userAuth := range userAuths {
			networkUser.UserAuths.Add(&NetworkUserUserAuth{UserAuth: userAuth, AuthType: "email"})
		}
		return networkUser
	}
	balance := func(guest bool, paidWithoutSignIn bool) *SubscriptionBalanceResult {
		return &SubscriptionBalanceResult{Guest: guest, GuestCanPay: guest, PaidWithoutSignIn: paidWithoutSignIn}
	}
	for _, c := range []struct {
		name    string
		balance *SubscriptionBalanceResult
		user    *NetworkUser
		want    string
	}{
		{"an address without its code", balance(false, true), user("a@example.com"), "a@example.com"},
		{"two of them", balance(false, true), user("", "a@example.com", "b@example.com"), "a@example.com"},
		{"a guest", balance(true, true), user(), ""},
		{"a guest, with an address of an older read", balance(true, true), user("a@example.com"), ""},
		{"a sign-in that works", balance(false, false), user("a@example.com"), ""},
		{"no address", balance(false, true), user(), ""},
		{"no list", balance(false, true), &NetworkUser{}, ""},
		{"no user read", balance(false, true), nil, ""},
		{"no balance read", nil, user("a@example.com"), ""},
	} {
		if got := GuestSignInCodeUserAuth(c.balance, c.user); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Putting the request off takes it away for this start alone: the next balance
// doesn't bring it back, the app's next start does, and so does a guest that
// pays after a sign-in was added.
func TestPutOffGuestSignIn(t *testing.T) {
	paid := func(paidWithoutSignIn bool) *SubscriptionBalanceResult {
		balance := subscriptionStateTestBalance("solana", false)
		balance.Guest = paidWithoutSignIn
		balance.GuestCanPay = paidWithoutSignIn
		balance.PaidWithoutSignIn = paidWithoutSignIn
		return balance
	}
	tracker, _, listener := otherPlanTestTracker(nil)
	defer tracker.Close()
	tracker.UpdateBalance(paid(true))
	if ask := tracker.GetGuestSignIn(); ask != GuestSignInAfterPayment {
		t.Fatalf("a guest that has paid: %q", ask)
	}
	notified := listener.get()
	tracker.PutOffGuestSignIn()
	if ask := tracker.GetGuestSignIn(); ask != "" || listener.get() != notified+1 {
		t.Fatalf("put off: %q, notified %d times, want once", ask, listener.get()-notified)
	}
	tracker.UpdateBalance(paid(true))
	if ask := tracker.GetGuestSignIn(); ask != "" {
		t.Fatalf("the next balance asks again: %q", ask)
	}

	// the app's next start
	restarted, _, _ := otherPlanTestTracker(nil)
	defer restarted.Close()
	restarted.UpdateBalance(paid(true))
	if ask := restarted.GetGuestSignIn(); ask != GuestSignInAfterPayment {
		t.Fatalf("after a restart: %q", ask)
	}

	// a sign-in was added, and another guest pays
	tracker.UpdateBalance(paid(false))
	tracker.UpdateBalance(paid(true))
	if ask := tracker.GetGuestSignIn(); ask != GuestSignInAfterPayment {
		t.Fatalf("the next guest that has paid: %q", ask)
	}
}

// A sign-out is asked about exactly while it would lose what the guest paid
// for, also once the request was put off for this start.
func TestAsksBeforeSignOut(t *testing.T) {
	tracker, _, _ := otherPlanTestTracker(nil)
	defer tracker.Close()
	if tracker.AsksBeforeSignOut() {
		t.Fatal("no balance yet, and it asks")
	}
	balance := subscriptionStateTestBalance("solana", false)
	balance.Guest = true
	balance.GuestCanPay = true
	tracker.UpdateBalance(balance)
	if tracker.AsksBeforeSignOut() {
		t.Fatal("a guest that has paid nothing, and it asks")
	}
	paid := subscriptionStateTestBalance("solana", false)
	paid.PaidWithoutSignIn = true
	tracker.UpdateBalance(paid)
	if !tracker.AsksBeforeSignOut() {
		t.Fatal("a guest that has paid is not asked")
	}
	tracker.PutOffGuestSignIn()
	if !tracker.AsksBeforeSignOut() {
		t.Fatal("the request is put off, and the sign-out no longer asks")
	}
	tracker.UpdateBalance(subscriptionStateTestBalance("solana", false))
	if tracker.AsksBeforeSignOut() {
		t.Fatal("a sign-in was added, and it still asks")
	}
}

// The request before a payment can't be put off: the server refuses the
// payment.
func TestGuestSignInBeforePaymentIsNotPutOff(t *testing.T) {
	balance := subscriptionStateTestBalance("", false)
	balance.Guest = true
	tracker, _, listener := otherPlanTestTracker(nil)
	defer tracker.Close()
	tracker.UpdateBalance(balance)
	notified := listener.get()
	tracker.PutOffGuestSignIn()
	if ask := tracker.GetGuestSignIn(); ask != GuestSignInBeforePayment || listener.get() != notified {
		t.Fatalf("%q, notified %d times", ask, listener.get()-notified)
	}
}
