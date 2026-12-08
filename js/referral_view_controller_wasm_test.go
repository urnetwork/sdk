//go:build js

// The referral controller as ur.io's referral panel and Refer and earn open it
// (useReferralCode): through the account host, its snapshot and its actions.
// Nothing leaves the machine: the test never starts the controller, and the
// changes it asks for are ones the sdk refuses before any request.
package main

import (
	"syscall/js"
	"testing"
)

func TestReferralWasmBindsTheSnapshotAndActions(t *testing.T) {
	// loopback urls: a request the test did not mean to send fails there
	host := NewAccountHost(js.Null(), []js.Value{js.ValueOf("http://127.0.0.1:9"), js.ValueOf("ws://127.0.0.1:9"), js.ValueOf("")}).(js.Value)
	// closed at the end (a deferred call's arguments are evaluated at once)
	defer func() {
		awaitApiPromise(t, host.Call("close"))
	}()
	vc := host.Call("openReferralCodeViewController")
	defer vc.Call("close")
	for _, method := range []string{"getSnapshot", "addSnapshotListener", "retry", "refreshReferralNetwork", "updateReferralNetwork", "unlinkReferralNetwork", "referralCodeComplete"} {
		if vc.Get(method).Type() != js.TypeFunction {
			t.Fatalf("the referral controller has no %s", method)
		}
	}

	// before its first read: loading, with the default terms (20, +3, +3),
	// and every field the page reads
	snapshot := vc.Call("getSnapshot")
	if snapshot.Get("load_state").String() != "loading" || snapshot.Get("referral_network_state").String() != "loading" {
		t.Fatalf("an unread controller is %q, its referral network %q", snapshot.Get("load_state").String(), snapshot.Get("referral_network_state").String())
	}
	if snapshot.Get("max_referrals").Int() != 20 || snapshot.Get("bonus_gib_per_day").Int() != 3 || snapshot.Get("referred_bonus_gib_per_day").Int() != 3 {
		t.Fatalf("the default terms are %d, +%d, +%d", snapshot.Get("max_referrals").Int(), snapshot.Get("bonus_gib_per_day").Int(), snapshot.Get("referred_bonus_gib_per_day").Int())
	}
	for _, field := range []string{"referral_code", "total_referrals", "paid_referrals", "earned_gib_per_day", "capped", "has_referral_network", "referral_network_name", "referral_network_updating"} {
		if snapshot.Get(field).IsUndefined() {
			t.Fatalf("the snapshot has no %s", field)
		}
	}

	// a listener's subscription is the function that ends it
	listener := js.FuncOf(func(this js.Value, args []js.Value) any { return nil })
	defer listener.Release()
	unsubscribe := vc.Call("addSnapshotListener", listener)
	if unsubscribe.Type() != js.TypeFunction {
		t.Fatalf("a snapshot listener's subscription is a %s", unsubscribe.Type())
	}
	unsubscribe.Invoke()

	// the update form's gate, the sdk's: 6 characters once trimmed and
	// upper-cased
	if !vc.Call("referralCodeComplete", " abc123 ").Bool() || vc.Call("referralCodeComplete", "abc12").Bool() {
		t.Fatal("the referral code gate differs from the sdk's")
	}

	// no change, and no outcome, for an incomplete code, or for an unlink with
	// no referral network linked
	outcomes := 0
	outcome := js.FuncOf(func(this js.Value, args []js.Value) any {
		outcomes += 1
		return nil
	})
	defer outcome.Release()
	if vc.Call("updateReferralNetwork", "abc12", outcome).Bool() {
		t.Fatal("an incomplete code started a link")
	}
	if vc.Call("unlinkReferralNetwork", outcome).Bool() {
		t.Fatal("an unlink with no referral network linked started")
	}
	if outcomes != 0 {
		t.Fatalf("%d outcomes for changes never started", outcomes)
	}
}
