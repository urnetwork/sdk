//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

import (
	"encoding/json"
	"strings"
	"syscall/js"
	"testing"

	"github.com/urnetwork/sidecar"
)

func (self *testPageControllers) put(t *testing.T, fields string, file js.Value) *pageFileReply {
	t.Helper()
	return testPageFileReply(t, self.putFile([]byte(`{"id":"fixture",`+fields+`}`), file))
}

func testPageFileReply(t *testing.T, raw []byte) *pageFileReply {
	t.Helper()
	reply := &pageFileReply{}
	if err := json.Unmarshal(raw, reply); err != nil || reply.Ok == (reply.Code != "") || reply.Ok == (reply.File == "") {
		t.Fatalf("answered %s", raw)
	}
	return reply
}

const (
	testPageFilePut        = `"op":"file_put","purpose":"program_import"`
	testPageFilePutMessage = `"op":"file_put","purpose":"message_file"`
)

func TestPageFilesPutOnlyABlobForAPurpose(t *testing.T) {
	controllers := newTestPageControllers(t)
	blob := pageProgramsTestBlob([]byte("picked"))
	if reply := controllers.put(t, testPageFilePut, blob); reply.Id != "fixture" || !strings.HasPrefix(reply.File, "page-file-") {
		t.Fatalf("answered %+v", reply)
	}
	// one to go with a mail or with a message to support
	if reply := controllers.put(t, testPageFilePutMessage, blob); !strings.HasPrefix(reply.File, "page-file-") {
		t.Fatalf("a message's file answered %+v", reply)
	}
	for _, fields := range []string{
		testPageFilePutMessage + `,"file":"/etc/hosts"`,
		`"op":"file_put"`,
		`"op":"file_put","purpose":"other"`,
		`"op":"file_take","purpose":"program_import"`,
		testPageFilePut + `,"file":"/etc/hosts"`,
		testPageFilePut + `,"path":"/etc/hosts"`,
	} {
		if reply := controllers.put(t, fields, blob); reply.Code != "invalid" {
			t.Fatalf("%s answered %+v", fields, reply)
		}
	}
	for _, other := range []js.Value{js.Undefined(), js.Null(), js.ValueOf("/etc/hosts"), bytesToJs([]byte("bytes"))} {
		if reply := controllers.put(t, testPageFilePut, other); reply.Code != "invalid" {
			t.Fatalf("%v answered %+v", other, reply)
		}
	}
}

// A file past the bound is refused by its size: its stream is never opened.
func TestPageFilesRefuseALargeOneUnread(t *testing.T) {
	controllers := newTestPageControllers(t)
	blob := pageProgramsTestBlob([]byte("small"))
	js.Global().Get("Object").Call("defineProperty", blob, "size", js.ValueOf(map[string]any{"value": 64*1024*1024 + 1}))
	opened := false
	stream := js.FuncOf(func(this js.Value, args []js.Value) any { opened = true; return nil })
	defer stream.Release()
	js.Global().Get("Object").Call("defineProperty", blob, "stream", js.ValueOf(map[string]any{"value": stream}))
	if reply := controllers.put(t, testPageFilePut, blob); reply.Code != "too_large" || opened {
		t.Fatalf("answered %+v, opened %t", reply, opened)
	}
}

// An export is given back on a device that isn't let in yet, and on no other than an enrolled one.
func TestPageFilesTakeAnExportBeforeTheAdmission(t *testing.T) {
	const put = `"op":"file_put","purpose":"store_import"`
	controllers := newTestPageControllers(t)
	controllers.isAdmitted = false
	directory := sidecar.StorageExportDirectoryName(sidecar.NewId(), sidecar.NewId())
	list := testPageStorageImportList(map[string]js.Value{directory + "/manifest": testPageStorageImportBlob([]byte("one"))}, false)
	reply := controllers.put(t, put, list)
	if !strings.HasPrefix(reply.File, "page-file-") {
		t.Fatalf("answered %+v", reply)
	}
	if again := controllers.put(t, put, list); !again.Ok || again.File == reply.File {
		t.Fatalf("a second pick answered %+v", again)
	}
	if reply := controllers.put(t, testPageFilePut, testPageStorageImportBlob([]byte("one"))); reply.Code != "unavailable" {
		t.Fatalf("another file before the admission answered %+v", reply)
	}
	for _, other := range []js.Value{js.Undefined(), js.Null(), js.ValueOf(directory), js.Global().Get("Array").New(), testPageStorageImportBlob([]byte("one"))} {
		if reply := controllers.put(t, put, other); reply.Code != "invalid" {
			t.Fatalf("%v answered %+v", other, reply)
		}
	}
	if reply := controllers.put(t, put+`,"file":"`+reply.File+`"`, list); reply.Code != "invalid" {
		t.Fatalf("a name of the page's own answered %+v", reply)
	}
	controllers.isEnrolled = false
	if reply := controllers.put(t, put, list); reply.Code != "unavailable" {
		t.Fatalf("with nobody enrolled: %+v", reply)
	}
}

func TestPageFilesAreOfTheMember(t *testing.T) {
	controllers := newTestPageControllers(t)
	blob := pageProgramsTestBlob([]byte("picked"))
	picked := controllers.put(t, testPageFilePut, blob).File
	for _, name := range []string{picked, "/etc/hosts", "page-file-" + strings.Repeat("0", 32)} {
		raw, taken := controllers.takeFile([]byte(`{"id":"t1","op":"file_take","file":"` + name + `"}`))
		if reply := testPageFileReply(t, raw); reply.Code != "not_found" || !taken.IsNull() {
			t.Fatalf("%s answered %+v", name, reply)
		}
	}
	before := controllers.admitted.owner
	controllers.identity.member = sidecar.Id{9}
	controllers.put(t, testPageFilePut, blob)
	if controllers.admitted.owner == before {
		t.Fatal("another member's files are the first one's")
	}
	controllers.isAdmitted = false
	if reply := controllers.put(t, testPageFilePut, blob); reply.Code != "unavailable" {
		t.Fatalf("with no admission: %+v", reply)
	}
	raw, taken := controllers.takeFile([]byte(`{"id":"t2","op":"file_take","file":"` + picked + `"}`))
	if reply := testPageFileReply(t, raw); reply.Code != "unavailable" || !taken.IsNull() {
		t.Fatalf("with no admission: %+v", reply)
	}
	var none *pageControllers
	if reply := testPageFileReply(t, none.putFile([]byte(`{"id":"t3",`+testPageFilePut+`}`), blob)); reply.Code != "unavailable" {
		t.Fatalf("with no controllers: %+v", reply)
	}
}
