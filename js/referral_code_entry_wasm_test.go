//go:build js

// The sign-up form's referral code field as ur.io's create forms open it
// (URnetworkNewReferralCodeEntry): an edited code is the code the server reads
// and goes with network create while unchecked, and a check that does not
// answer is check_failed, with the code still going along. The check goes to a
// closed loopback port, so nothing leaves the machine.
package main

import (
	"syscall/js"
	"testing"
	"time"
)

func TestReferralCodeEntryWasmCheckFailedKeepsTheCode(t *testing.T) {
	// a loopback api: the check's request fails there
	entry := NewReferralCodeEntry(js.Null(), []js.Value{js.ValueOf("http://127.0.0.1:9"), js.ValueOf("ws://127.0.0.1:9")}).(js.Value)
	// closed at the end (a deferred call's arguments are evaluated at once)
	defer func() {
		awaitApiPromise(t, entry.Call("close"))
	}()
	for _, method := range []string{"getSnapshot", "addListener", "setCode", "checkNow", "close"} {
		if entry.Get(method).Type() != js.TypeFunction {
			t.Fatalf("the referral code entry has no %s", method)
		}
	}

	snapshots := make(chan js.Value, 64)
	listener := js.FuncOf(func(this js.Value, args []js.Value) any {
		select {
		case snapshots <- args[0]:
		default:
		}
		return nil
	})
	defer listener.Release()
	unsubscribe := entry.Call("addListener", listener)
	if unsubscribe.Type() != js.TypeFunction {
		t.Fatalf("a listener's subscription is a %s", unsubscribe.Type())
	}
	defer unsubscribe.Invoke()

	// an edit: the code as the server reads it, not checked yet, and it goes
	// with network create
	entry.Call("setCode", " abc123 ")
	edited := entry.Call("getSnapshot")
	if edited.Get("code").String() != "ABC123" || edited.Get("verdict").String() != "unchecked" || edited.Get("create_code").String() != "ABC123" {
		t.Fatalf("an edited code is %q, %q, create %q", edited.Get("code").String(), edited.Get("verdict").String(), edited.Get("create_code").String())
	}

	// the check does not answer: check_failed, and the code still goes with
	// network create
	entry.Call("checkNow")
	deadline := time.After(10 * time.Second)
	for {
		select {
		case snapshot := <-snapshots:
			if snapshot.Get("verdict").String() != "check_failed" {
				continue
			}
			if snapshot.Get("code").String() != "ABC123" || snapshot.Get("create_code").String() != "ABC123" {
				t.Fatalf("a failed check left %q, create %q", snapshot.Get("code").String(), snapshot.Get("create_code").String())
			}
			if current := entry.Call("getSnapshot"); current.Get("verdict").String() != "check_failed" || current.Get("create_code").String() != "ABC123" {
				t.Fatalf("the entry reads %q, create %q", current.Get("verdict").String(), current.Get("create_code").String())
			}
			return
		case <-deadline:
			t.Fatalf("no check_failed verdict: the entry reads %q", entry.Call("getSnapshot").Get("verdict").String())
		}
	}
}
