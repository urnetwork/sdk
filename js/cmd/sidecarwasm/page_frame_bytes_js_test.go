//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

import (
	"fmt"
	"strings"
	"syscall/js"
	"testing"

	"github.com/urnetwork/connect"
)

const testPageFrameSecret = "canary-of-the-sheet"

func testPageFrameBytes(text string) js.Value {
	array := js.Global().Get("Uint8Array").New(len(text))
	js.CopyBytesToJS(array, []byte(text))
	return array
}

func testPageFrameByteSum(array js.Value) int {
	sum := 0
	for i := range array.Length() {
		sum += array.Index(i).Int()
	}
	return sum
}

// What the sheet hands over reaches the one action that takes it, and is overwritten on both sides.
func TestPageFrameBytesReachTheirActionAlone(t *testing.T) {
	controllers := newTestPageControllers(t)
	view, code := controllers.ask(t, `"op":"view_frame_open","controller":"sheet","args":{"name":"n"}`)
	connect.AssertEqual(t, code, "")
	id := view["id"].(string)
	ask := func(raw string, names ...string) string {
		given := js.Global().Get("Object").New()
		arrays := []js.Value{}
		for _, name := range names {
			array := testPageFrameBytes(testPageFrameSecret)
			given.Set(name, array)
			arrays = append(arrays, array)
		}
		beside, ok := takePageFrameBytes(given)
		connect.AssertEqual(t, ok, true)
		answer := string(controllers.handleJson([]byte(raw), beside))
		clearPageFrameBytes(beside)
		for _, array := range arrays {
			connect.AssertEqual(t, testPageFrameByteSum(array), 0)
		}
		if strings.Contains(answer, testPageFrameSecret) {
			t.Errorf("the answer has the secret: %s", answer)
		}
		return answer
	}
	take := func(op string, controller string, view string, action string, args string) string {
		return fmt.Sprintf(`{"id":"r","op":%q,"view":%q,"controller":%q,"action":%q,"args":%s}`, op, view, controller, action, args)
	}

	connect.AssertEqual(t, ask(take("view_frame", "sheet", id, "take", `{"times":2}`), "key"), `{"id":"r","ok":true,"view":{}}`)
	controller := controllers.opened[len(controllers.opened)-1]
	connect.AssertEqual(t, controller.calls[len(controller.calls)-1], "take 2 "+testPageFrameSecret)
	connect.AssertEqual(t, string(controller.taken), strings.Repeat("\x00", len(testPageFrameSecret)))

	calls := len(controller.calls)
	for name, raw := range map[string]string{
		"another name":                take("view_frame", "sheet", id, "tell", `{"times":2}`),
		"the key as text":             take("view_frame", "sheet", id, "take", `{"times":2,"key":"text"}`),
		"without the other":           take("view_frame", "sheet", id, "take", `{}`),
		"beside an act of the page's": take("view_act", "sheet", id, "take", `{"times":2}`),
		"beside an opening":           `{"id":"r","op":"view_frame_open","controller":"sheet","args":{"name":"n"}}`,
	} {
		if answer := ask(raw, "key"); !strings.Contains(answer, `"code":"invalid"`) {
			t.Errorf("%s: %s", name, answer)
		}
	}
	// text never stands for bytes, nor bytes that nobody handed over
	for _, args := range []string{`{"times":2,"key":"text"}`, `{"times":2}`} {
		if answer := string(controllers.handleJson([]byte(take("view_frame", "sheet", id, "take", args)), nil)); !strings.Contains(answer, `"code":"invalid"`) {
			t.Errorf("%s: %s", args, answer)
		}
	}
	connect.AssertEqual(t, len(controller.calls), calls)
}

// Whatever is refused is overwritten too.
func TestPageFrameBytesAreOverwrittenWhereTheyAreRefused(t *testing.T) {
	long := js.Global().Get("Uint8Array").New(pageFrameBytesMaxByteCount + 1)
	long.Call("fill", 7)
	secrets := []js.Value{testPageFrameBytes(testPageFrameSecret), testPageFrameBytes(testPageFrameSecret), testPageFrameBytes(testPageFrameSecret), testPageFrameBytes(testPageFrameSecret), long}
	for name, given := range map[string]map[string]any{
		"text beside it": {"key": secrets[0], "other": "text"},
		"three of them":  {"a": secrets[1], "b": secrets[2], "c": secrets[3]},
		"a long one":     {"key": long},
		"none":           {},
	} {
		if taken, ok := takePageFrameBytes(js.ValueOf(given)); ok || len(taken) != 0 {
			t.Errorf("%s was taken", name)
		}
	}
	for i, secret := range secrets {
		if testPageFrameByteSum(secret) != 0 {
			t.Errorf("%d still stands", i)
		}
	}
	if _, ok := takePageFrameBytes(js.ValueOf("text")); ok {
		t.Error("text was taken")
	}
}
