//go:build js

package main

import (
	"encoding/base64"
	"syscall/js"
	"testing"

	"github.com/urnetwork/sdk"
)

// A snapshot with a list, as the sidecar's controllers give them.
type testSidecarSnapshot struct {
	Version int64                  `json:"version"`
	Read    *sdk.SidecarReadState  `json:"read"`
	List    *sdk.SidecarListWindow `json:"list"`
	Rows    []*testSidecarRow      `json:"rows"`
}

type testSidecarRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	Kind    string `json:"kind"`
	Text    string `json:"text"`
	RunId   string `json:"run_id"`
}

// A controller as one row of its list changes, for what the binding does with
// it. It counts what is asked of it.
type testSidecarController struct {
	sdk.ViewController
	sinceVersion int64
	changed      func()
	unsubscribed bool
	action       string
}

func (self *testSidecarController) GetSnapshot() *testSidecarSnapshot {
	return self.GetSnapshotSince(0)
}

func (self *testSidecarController) GetSnapshotSince(version int64) *testSidecarSnapshot {
	self.sinceVersion = version
	return newTestSidecarSnapshot(1, 100)
}

type testSidecarSub func()

func (self testSidecarSub) Close() {
	self()
}

// A snapshot that brings rowCount rows of textByteCount bytes of text.
func newTestSidecarSnapshot(rowCount int, textByteCount int) *testSidecarSnapshot {
	text := make([]byte, textByteCount)
	for i := range text {
		text[i] = byte('a' + i%26)
	}
	rows := []*testSidecarRow{}
	for range rowCount {
		rows = append(rows, &testSidecarRow{
			Key:     "01890f3e-6a2b-7c10-8000-000000000001",
			Version: 3,
			Kind:    "success",
			Text:    string(text),
			RunId:   "01890f3e-6a2b-7c10-8000-000000000002",
		})
	}
	edits := sdk.NewSidecarListEditList()
	edits.Add(&sdk.SidecarListEdit{Start: 20, Removed: rowCount, Added: rowCount})
	return &testSidecarSnapshot{
		Version: 4,
		Read:    &sdk.SidecarReadState{State: sdk.SidecarReadContent, Stale: sdk.SidecarStaleNone},
		List:    &sdk.SidecarListWindow{Count: 200, TotalCount: 10000, Older: sdk.SidecarListIdle, Newer: sdk.SidecarListIdle, Edits: edits},
		Rows:    rows,
	}
}

// The page passes the version it holds and gets plain data, and its callback
// stops with its unsubscribe.
func TestSidecarViewControllerBinding(t *testing.T) {
	controller := &testSidecarController{}
	bound := jsSidecarViewController(controller, func(changed func()) sdk.Sub {
		controller.changed = changed
		return testSidecarSub(func() { controller.unsubscribed = true })
	}, map[string]jsSidecarAction{
		"search": func(args []js.Value) { controller.action = stringArg(args, 0) + "/" + stringArg(args, 1) },
	})
	snapshot := bound.Call("getSnapshotSince", 3)
	if controller.sinceVersion != 3 || snapshot.Get("version").Int() != 4 || snapshot.Get("rows").Length() != 1 ||
		snapshot.Get("rows").Index(0).Get("kind").String() != "success" ||
		snapshot.Get("list").Get("edits").Index(0).Get("start").Int() != 20 || snapshot.Get("read").Get("state").String() != sdk.SidecarReadContent {
		t.Fatalf("since %d: %s", controller.sinceVersion, js.Global().Get("JSON").Call("stringify", snapshot).String())
	}
	bound.Call("getSnapshot")
	if controller.sinceVersion != 0 {
		t.Fatal("getSnapshot is not everything")
	}
	bound.Call("search", "repair", "text")
	if controller.action != "repair/text" {
		t.Fatalf("search %q", controller.action)
	}
	calls := 0
	callback := js.FuncOf(func(this js.Value, args []js.Value) any {
		calls += 1
		return nil
	})
	defer callback.Release()
	unsubscribe := bound.Call("addListener", callback)
	controller.changed()
	unsubscribe.Invoke()
	if calls != 1 || !controller.unsubscribed {
		t.Fatalf("%d calls, unsubscribed %t", calls, controller.unsubscribed)
	}
}

// The page's shell: closed at first and from no storage at all, open at once from
// the line that the page kept for this account, and it hands plain rows.
func TestSidecarShellBinding(t *testing.T) {
	line := ""
	storage := js.Global().Get("Object").New()
	get := js.FuncOf(func(this js.Value, args []js.Value) any { return line })
	defer get.Release()
	set := js.FuncOf(func(this js.Value, args []js.Value) any {
		line = args[0].String()
		return nil
	})
	defer set.Release()
	storage.Set("get", get)
	storage.Set("set", set)

	const networkId = "01890f3e-6a2b-7c10-8000-000000000001"
	const userId = "01890f3e-6a2b-7c10-8000-000000000002"
	space := sdk.NewUrlsNetworkSpace("https://api.example.test", "wss://connect.example.test")
	defer space.Close()
	api := space.GetApi()
	claims := `{"network_id":"` + networkId + `","user_id":"` + userId + `","network_name":"example"}`
	api.SetByJwt(base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`)) + "." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".c2ln")

	shell := jsShellViewController(api, storage)
	defer shell.Call("close")
	snapshot := shell.Call("getSnapshot")
	if snapshot.Get("open").Bool() || shell.Call("isSettled").Bool() || snapshot.Get("settings_rows").Length() != 0 {
		t.Fatalf("closed at first: %s", js.Global().Get("JSON").Call("stringify", snapshot).String())
	}

	line = networkId + "/" + userId
	reloaded := jsShellViewController(api, storage)
	defer reloaded.Call("close")
	snapshot = reloaded.Call("getSnapshot")
	tabs := snapshot.Get("tabs")
	if !snapshot.Get("open").Bool() || !reloaded.Call("isSettled").Bool() || tabs.Length() != 5 || tabs.Index(1).Get("id").String() != sdk.SidecarShellTabBurner {
		t.Fatalf("open from the line kept: %s", js.Global().Get("JSON").Call("stringify", snapshot).String())
	}
}

// What one snapshot costs to hand to a page: one changed row, and a whole
// window, which is what each change would cost without the splices.
func BenchmarkJsSidecarOneChangedRow(b *testing.B) {
	benchmarkJsSidecarSnapshot(b, newTestSidecarSnapshot(1, 200))
}

func BenchmarkJsSidecarWholeWindow(b *testing.B) {
	benchmarkJsSidecarSnapshot(b, newTestSidecarSnapshot(200, 200))
}

func benchmarkJsSidecarSnapshot(b *testing.B, snapshot *testSidecarSnapshot) {
	b.ReportAllocs()
	b.ReportMetric(float64(len(js.Global().Get("JSON").Call("stringify", jsJson(snapshot)).String())), "B/snapshot")
	for b.Loop() {
		jsJson(snapshot)
	}
}
