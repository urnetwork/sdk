//go:build js

// The question after a free trial that didn't start, as ur.io opens it: through
// the account host, with the server's report as it came. Nothing leaves the
// machine: a request fails at loopback.
package main

import (
	"syscall/js"
	"testing"
)

func TestTrialQuestionWasmBindsTheStateAndActions(t *testing.T) {
	host := NewAccountHost(js.Null(), []js.Value{js.ValueOf("http://127.0.0.1:9"), js.ValueOf("ws://127.0.0.1:9"), js.ValueOf("")}).(js.Value)
	defer func() { awaitApiPromise(t, host.Call("close")) }()
	vc := host.Call("openTrialQuestionViewController")
	defer vc.Call("close")
	for _, method := range []string{"start", "stop", "close", "getState", "addTrialQuestionListener", "open", "subscribe", "takeOtherWay", "notNow"} {
		if vc.Get(method).Type() != js.TypeFunction {
			t.Fatalf("the trial question controller has no %s", method)
		}
	}

	// before open: nothing, with every field of the type
	state := vc.Call("getState")
	if state.Get("phase").String() != "none" || !state.Get("amount_due").IsNull() || !state.Get("renew_price").IsNull() {
		t.Fatalf("before open: %s", js.Global().Get("JSON").Call("stringify", state).String())
	}
	for _, field := range []string{"title_key", "text_key", "terms_key", "other_way_key", "confirm_url"} {
		if state.Get(field).Type() != js.TypeString || state.Get(field).String() != "" {
			t.Fatalf("%s is not empty", field)
		}
	}

	if state.Get("skip_trial").Type() != js.TypeBoolean {
		t.Fatal("skip_trial is not a boolean")
	}

	parse := func(body string) js.Value { return js.Global().Get("JSON").Call("parse", body) }
	if vc.Call("open").Bool() || vc.Call("open", js.Null()).Bool() || vc.Call("open", parse(`{"status":"credited"}`)).Bool() {
		t.Fatal("asked without a question")
	}

	phases := make(chan js.Value, 4)
	listener := js.FuncOf(func(this js.Value, args []js.Value) any {
		phases <- args[0]
		return nil
	})
	defer listener.Release()
	unsubscribe := vc.Call("addTrialQuestionListener", listener)
	if unsubscribe.Type() != js.TypeFunction {
		t.Fatalf("a listener's subscription is a %s", unsubscribe.Type())
	}
	if !vc.Call("open", parse(`{
		"status": "invalid",
		"error": {"code": "trial_used", "message": "for an app without the question"},
		"trial_question": {
			"subscription_id": "sub_synthetic",
			"reason": "account",
			"plan": "yearly",
			"amount_due": {"amount_micros": 30000000, "currency": "USD"},
			"renew_price": {"amount_micros": 40000000, "currency": "USD"},
			"answer_before": "2026-12-24T00:00:00Z"
		}
	}`)).Bool() {
		t.Fatal("the question is not asked")
	}
	state = <-phases
	if state.Get("phase").String() != "asking" || state.Get("title_key").String() != "trial_used_title" ||
		state.Get("text_key").String() != "trial_used_account_body" || state.Get("terms_key").String() != "plan_terms_first_year_billed_today" ||
		state.Get("amount_due").Get("amount_micros").Int() != 30_000_000 || state.Get("renew_price").Get("currency").String() != "USD" {
		t.Fatalf("the question: %s", js.Global().Get("JSON").Call("stringify", state).String())
	}

	vc.Call("notNow")
	state = <-phases
	if state.Get("phase").String() != "closed" || state.Get("text_key").String() != "trial_question_not_now_notice" {
		t.Fatalf("after not now: %s", js.Global().Get("JSON").Call("stringify", state).String())
	}
	unsubscribe.Invoke()
}
