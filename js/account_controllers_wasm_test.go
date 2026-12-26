//go:build js

package main

import (
	"encoding/base64"
	"errors"
	"strings"
	"syscall/js"
	"testing"
	"time"

	"github.com/urnetwork/sdk"
)

func testAccountControllerArgs(encoded string) js.Value {
	if encoded == "" {
		return js.Undefined()
	}
	return js.Global().Get("JSON").Call("parse", encoded)
}

// An action runs with exactly its arguments, each of its kind, and with nothing
// else: a page of another build is refused rather than guessed at.
func TestAccountControllerTakesItsOwnArguments(t *testing.T) {
	controller := &testSidecarController{}
	ran := []string{}
	openers := map[string]*accountControllerOpener{
		"balance": {
			actions: accountControllerActions{
				{"refresh", nil},
				{"choose", accountControllerParams{
					{"plan", accountControllerArgText}, {"on", accountControllerArgBool},
					{"count", accountControllerArgInteger}, {"share", accountControllerArgNumber},
				}},
				{"refuse", nil},
				{"saved", nil},
			},
			open: func(owner *sdk.Api, args accountControllerArgs) *accountControllerCalls {
				return &accountControllerCalls{
					lifecycle: controller,
					listen: func(changed func()) sdk.Sub {
						controller.changed = changed
						return testSidecarSub(func() { controller.unsubscribed = true })
					},
					since: func(version int64) (any, int64) {
						snapshot := controller.GetSnapshotSince(version)
						return snapshot, snapshot.Version
					},
					act: func(action string, args accountControllerArgs) (any, error) {
						ran = append(ran, action)
						switch action {
						case "choose":
							if args.text("plan") != "mini" || !args.bool("on") || args.integer("count") != 9007199254740991 || args.number("share") != 0.5 {
								t.Fatal("other values")
							}
						case "refuse":
							return nil, errors.New("refused")
						case "saved":
							return "kept", nil
						}
						return nil, nil
					},
				}
			},
		},
	}
	if !openAccountController(nil, openers, "another", js.Undefined()).IsNull() ||
		!openAccountController(nil, openers, "balance", testAccountControllerArgs(`{"plan":"mini"}`)).IsNull() {
		t.Fatal("a controller this build lacks opened")
	}
	bound := openAccountController(nil, openers, "balance", js.Undefined())
	if bound.Call("getSnapshotSince", 3).Get("version").Int() != 4 || controller.sinceVersion != 3 {
		t.Fatalf("since %d", controller.sinceVersion)
	}
	for _, test := range []struct {
		action string
		args   string
		code   string
	}{
		{"refresh", "", ""},
		{"refresh", `{}`, ""},
		{"choose", `{"plan":"mini","on":true,"count":9007199254740991,"share":0.5}`, ""},
		{"refuse", `{}`, "failed"},
		{"saved", `{}`, ""},
		{"start", `{}`, "invalid"},
		{"refresh", `{"plan":"mini"}`, "invalid"},
		{"choose", `{}`, "invalid"},
		{"choose", `{"plan":"mini","on":true,"count":1}`, "invalid"},
		{"choose", `{"plan":"mini","on":true,"count":1.5,"share":0.5}`, "invalid"},
		{"choose", `{"plan":null,"on":true,"count":1,"share":0.5}`, "invalid"},
		{"choose", `{"plan":"mini","on":1,"count":1,"share":0.5}`, "invalid"},
		{"choose", `{"plan":"mini","on":true,"count":1,"share":0.5,"more":1}`, "invalid"},
	} {
		ran = ran[:0]
		answer := bound.Call("act", test.action, testAccountControllerArgs(test.args))
		if answer.Get("code").String() != test.code || answer.Get("ok").Bool() != (test.code == "") || (len(ran) == 0) != (test.code == "invalid") {
			t.Fatalf("%s %s: %s, ran %v", test.action, test.args, js.Global().Get("JSON").Call("stringify", answer).String(), ran)
		}
		if test.action == "saved" && answer.Get("value").String() != "kept" {
			t.Fatal("the action's value is lost")
		}
	}
}

// The plan sheets and the balance open over the Api alone, and a browser cannot
// ask them for what needs a store or a device.
func TestAccountControllersOfTheComputePlans(t *testing.T) {
	networkSpace := sdk.NewUrlsNetworkSpace("https://api.example", "wss://connect.example")
	defer networkSpace.Close()
	for name, fields := range map[string][]string{
		"computePlans": {"read", "plans", "button", "purchase"},
		"compute":      {"read"},
	} {
		bound := openAccountController(networkSpace.GetApi(), accountControllerOpeners, name, js.Undefined())
		if bound.IsNull() {
			t.Fatalf("%s does not open", name)
		}
		snapshot := bound.Call("getSnapshot")
		for _, field := range append(fields, "version") {
			if snapshot.Get(field).IsUndefined() {
				t.Errorf("%s has no %s: %s", name, field, js.Global().Get("JSON").Call("stringify", snapshot).String())
			}
		}
		bound.Call("close")
	}
	for _, action := range accountControllerOpeners["computePlans"].actions {
		if strings.Contains(strings.ToLower(action.name), "store") && action.name != "setProStore" && action.name != "restoreState" {
			t.Errorf("a browser may ask for %s", action.name)
		}
	}
}

// Support's form opens for whoever is signed in, names the web app and its version, and waits for a message.
func TestAccountControllerOfTheSupportForm(t *testing.T) {
	networkSpace := sdk.NewUrlsNetworkSpace("https://api.example", "wss://connect.example")
	defer networkSpace.Close()
	part := func(text string) string { return base64.RawURLEncoding.EncodeToString([]byte(text)) }
	networkSpace.GetApi().SetByJwt(part(`{"alg":"none"}`) + "." + part(`{"network_id":"network","user_id":"person"}`) + "." + part("signature"))

	form := openAccountController(networkSpace.GetApi(), accountControllerOpeners, "supportForm", testAccountControllerArgs(`{"app_version":"2026.12.3-1"}`))
	if form.IsNull() {
		t.Fatal("the form does not open")
	}
	defer form.Call("close")
	form.Call("start")
	shows := func(attached string, canSend bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			snapshot := form.Call("getSnapshot")
			if snapshot.Get("attached").String() == attached && snapshot.Get("can_send").Bool() == canSend {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("not %q, %t: %s", attached, canSend, js.Global().Get("JSON").Call("stringify", snapshot).String())
			}
		}
	}
	shows("start: unknown, app: web 2026.12.3-1", false)
	form.Call("act", "setReason", testAccountControllerArgs(`{"help_reason_id":"failed"}`))
	form.Call("act", "setDraft", testAccountControllerArgs(`{"text":"Bot does not open."}`))
	shows("start: failed, app: web 2026.12.3-1", true)
	form.Call("act", "setOffline", testAccountControllerArgs(`{"offline":true}`))
	shows("start: failed, app: web 2026.12.3-1", false)
}
