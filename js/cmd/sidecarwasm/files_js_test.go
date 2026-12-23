//go:build js && wasm && sidecar_page

// ur.io's files in the page Worker on the sidecar_page leg, in Node under test/sidecarwasm_harness.mjs: fileCall carries
// a file's text and an export's bytes beside the JSON, exactly; refuses a text past the editor's bound before copying
// it; and refuses everything on a network whose page is not the member's own device, or that has no files part. What a
// page may ask is the root's test (sidecar's file_page_host_test.go).

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"syscall/js"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A page Worker with a files part over call.
func pageFilesTestWorker(t *testing.T, args *sidecar.FilePageHostArgs) *pageWorker {
	t.Helper()
	part, err := newPageFiles(args)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(part.Close)
	return pageProgramsTestWorker(pageProgramsTestEntries(map[string]pageComponent{pageFilesComponentName: part}))
}

// A files page host's sources over call, authorized.
func pageFilesTestArgs(call func(method string, args *sidecar.FileEditorCall) (*sidecar.FileEditorAnswer, error)) *sidecar.FilePageHostArgs {
	return &sidecar.FilePageHostArgs{
		Find: func(ctx context.Context, args sidecar.FileFindArgs) (*sidecar.FileFindResult, error) {
			return &sidecar.FileFindResult{}, nil
		},
		Call: func(ctx context.Context, method string, args *sidecar.FileEditorCall) (*sidecar.FileEditorAnswer, error) {
			return call(method, args)
		},
		Authorized: func() error { return nil },
	}
}

// Sends one request through the published call and reads its answer.
func pageFilesTestCall(t *testing.T, worker *pageWorker, request string, text js.Value) (map[string]any, js.Value) {
	t.Helper()
	answer, err := awaitPromise(pagePublishedCalls[pageFilesCallName](worker, []js.Value{js.ValueOf(request), text}))
	if err != nil {
		t.Fatal(err)
	}
	reply := map[string]any{}
	if err := json.Unmarshal([]byte(answer.Get("reply").String()), &reply); err != nil {
		t.Fatal(err)
	}
	return reply, answer
}

// An open's text, a save's and an export's bytes cross whole, a leading byte order mark and an empty file included, and
// the JSON holds none of them.
func TestFilesPageCallCarriesContentsBesideTheJson(t *testing.T) {
	content := []byte{0, 1, 2, 0xff, 0xfe}
	for _, text := range []string{"", "one\ntwo\n", "\ufeffmarked", "caf\u00e9 \U0001f332\n", strings.Repeat("line of the file\n", 60_000)} {
		var saved *sidecar.FileEditorCall
		worker := pageFilesTestWorker(t, pageFilesTestArgs(func(method string, args *sidecar.FileEditorCall) (*sidecar.FileEditorAnswer, error) {
			switch method {
			case "files.open":
				return &sidecar.FileEditorAnswer{Editor: &sidecar.FileEditorResult{SessionId: "s1", State: "opened", Text: text}}, nil
			case "files.save":
				saved = args
				return &sidecar.FileEditorAnswer{Editor: &sidecar.FileEditorResult{SessionId: "s1", State: "saved", Text: args.Text}}, nil
			case "files.export":
				return &sidecar.FileEditorAnswer{Export: &sidecar.FileExportData{Ticket: "t", Name: "a.bin", Content: content}}, nil
			}
			return &sidecar.FileEditorAnswer{}, nil
		}))
		reply, answer := pageFilesTestCall(t, worker, `{"id":"o1","op":"file_open","path":"ur://notes.example/plan.md"}`, js.Undefined())
		opened := answer.Get("text")
		if reply["ok"] != true || opened.Type() != js.TypeString || !opened.Equal(js.Global().Get("JSON").Call("parse", pageFilesTestJson(t, text))) || !answer.Get("content").IsNull() {
			t.Fatalf("the open of %d bytes answered %v", len(text), reply)
		}
		// the page's own string, handed back as it came
		reply, answer = pageFilesTestCall(t, worker, `{"id":"s1","op":"file_save","session":"s1"}`, opened)
		if reply["ok"] != true || saved == nil || saved.Text != text || !answer.Get("text").Equal(opened) {
			t.Fatalf("the save of %d bytes answered %v", len(text), reply)
		}
		reply, answer = pageFilesTestCall(t, worker, `{"id":"e1","op":"file_export","session":"s1","act":"export"}`, js.Undefined())
		if exported, ok := bytesFromJs(answer.Get("content")); reply["ok"] != true || !ok || !bytes.Equal(exported, content) || !answer.Get("text").IsNull() {
			t.Fatalf("the export answered %v", reply)
		}
	}
}

// text as a JSON string.
func pageFilesTestJson(t *testing.T, text string) string {
	t.Helper()
	encoded, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// A text past the editor's bound, one that is no string, a page that is not the member's device and a network with no
// files part are each refused, and none reaches the core.
func TestFilesPageCallRefuses(t *testing.T) {
	asked := 0
	args := pageFilesTestArgs(func(method string, args *sidecar.FileEditorCall) (*sidecar.FileEditorAnswer, error) {
		asked += 1
		return &sidecar.FileEditorAnswer{}, nil
	})
	settings := sidecar.DefaultFilePageSettings()
	settings.TextByteCount = 4
	args.Settings = settings
	worker := pageFilesTestWorker(t, args)
	save := `{"id":"s1","op":"file_save","session":"s1"}`
	if reply, _ := pageFilesTestCall(t, worker, save, js.ValueOf("12345")); reply["code"] != "too_large" || reply["id"] != "s1" {
		t.Fatalf("a text past the bound answered %v", reply)
	}
	if reply, _ := pageFilesTestCall(t, worker, save, js.ValueOf(7)); reply["code"] != "invalid" {
		t.Fatalf("a text that is no string answered %v", reply)
	}
	open := `{"id":"o1","op":"file_open","path":"p"}`
	args.Authorized = (&pageNetwork{}).programsAuthorized
	if reply, _ := pageFilesTestCall(t, pageFilesTestWorker(t, args), open, js.Undefined()); reply["code"] != "refused" || reply["reason"] != sidecar.FilePageReasonNotAuthorized {
		t.Fatalf("a page that is not the member's device answered %v", reply)
	}
	if reply, _ := pageFilesTestCall(t, pageProgramsTestWorker(pageProgramsTestEntries(map[string]pageComponent{})), open, js.Undefined()); reply["code"] != "unavailable" || reply["id"] != "o1" {
		t.Fatalf("a network with no files part answered %v", reply)
	}
	if asked != 0 {
		t.Fatalf("%d refused requests reached the core", asked)
	}
}
