//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"syscall/js"
	"testing"

	"github.com/urnetwork/sdk/js/sidecarworker"
	"github.com/urnetwork/sidecar"
)

// The export's directory the fake core writes, as a store names one.
var testActsDirectory = sidecar.StorageExportDirectoryName(sidecar.Id{1}, sidecar.Id{2})

// A core whose store is files. Its export holds the list's file open through every object's, as the core's own does.
type testActsCore struct {
	status    *sidecar.SidecarStorageState
	joins     *sidecar.StorageJoinStatus
	files     map[string]string
	acts      []string
	exportErr error
	// what an import read of the files picked
	imported map[string]string
}

func (self *testActsCore) StorageStatus() *sidecar.SidecarStorageState { return self.status }

func (self *testActsCore) SetStorageCap(choice string, byteCount int64, origin sidecar.SidecarActOrigin) error {
	self.acts = append(self.acts, fmt.Sprintf("cap %s %d %t", choice, byteCount, origin == sidecar.SidecarActConfirmed))
	return nil
}

func (self *testActsCore) SetStorageCache(choice string, byteCount int64) error {
	if choice == "" {
		return sidecar.ErrStorageChoice
	}
	self.acts = append(self.acts, fmt.Sprintf("cache %s %d", choice, byteCount))
	return nil
}

func (self *testActsCore) StoreJoinStatus() *sidecar.StorageJoinStatus { return self.joins }

func (self *testActsCore) ConfirmStoreJoin(holderId sidecar.Id, number string, origin sidecar.SidecarActOrigin) error {
	self.acts = append(self.acts, fmt.Sprintf("same %d %s %t", holderId[0], number, origin == sidecar.SidecarActConfirmed))
	return nil
}

func (self *testActsCore) DeclineStoreJoin(holderId sidecar.Id, origin sidecar.SidecarActOrigin) error {
	self.acts = append(self.acts, fmt.Sprintf("different %d %t", holderId[0], origin == sidecar.SidecarActConfirmed))
	return nil
}

func (self *testActsCore) StorageExport(ctx context.Context, folder sidecar.StorageFolder, progress func(sidecar.StorageExportProgress)) (*sidecar.StorageExportResult, error) {
	list, err := folder.CreateFile(testActsDirectory + "/objects.list")
	if err != nil {
		return nil, err
	}
	defer list.Abort()
	written := int64(0)
	names := []string{}
	for name := range self.files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		fmt.Fprintln(list, name)
		file, err := folder.CreateFile(testActsDirectory + "/objects/" + name)
		if err != nil {
			return nil, err
		}
		if _, err := io.Copy(file, strings.NewReader(self.files[name])); err != nil {
			file.Abort()
			return nil, err
		}
		if err := file.Commit(); err != nil {
			return nil, err
		}
		written += int64(len(self.files[name]))
		progress(sidecar.StorageExportProgress{ObjectCount: 1, WrittenByteCount: written})
	}
	if self.exportErr != nil {
		return nil, self.exportErr
	}
	return &sidecar.StorageExportResult{WrittenByteCount: written}, list.Commit()
}

func (self *testActsCore) StorageImport(ctx context.Context, folder sidecar.StorageFolder, origin sidecar.SidecarActOrigin) (*sidecar.StorageImportOffer, error) {
	self.imported = map[string]string{}
	err := folder.ListFiles("", func(name string, byteCount int64) error {
		file, size, err := folder.OpenFile(name)
		if err != nil {
			return err
		}
		defer file.Close()
		content, err := io.ReadAll(file)
		if err == nil && (int64(len(content)) != byteCount || size != byteCount) {
			err = io.ErrUnexpectedEOF
		}
		self.imported[name] = string(content)
		return err
	})
	if err != nil {
		return nil, err
	}
	return nil, sidecar.ErrStorageExportInvalid
}

// The acts over core on the fake browser's disk, tar parts of partByteCount.
func testActs(t *testing.T, core *testActsCore, partByteCount int64) *pageStorageActs {
	t.Helper()
	stores := testOpfsWorkerFs()
	settings := defaultPageStorageFolderSettings()
	settings.PartByteCount = partByteCount
	settings.TransferByteCount = 700
	settings.ListPageCount = 2
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	return &pageStorageActs{
		core: core, settings: settings, ctx: ctx, cancel: cancel, roomLock: &sync.Mutex{},
		member:  func(write bool) (sidecar.Id, error) { return sidecar.Id{9}, nil },
		waiting: func() bool { return false },
		staging: func() (*opfsRoot, error) {
			root, err := stores.OpenStorageRoot(testOpfsStore)
			if err != nil {
				return nil, err
			}
			return root.(*opfsRoot), clearPageStaging(root.(*opfsRoot), settings.ListPageCount)
		},
	}
}

// A page that serves port as answer says: one operation's value, or the refusal's code.
func testActsPage(t *testing.T, answer func(operation string, message js.Value) (any, string)) js.Value {
	t.Helper()
	channel := js.Global().Get("MessageChannel").New()
	page := channel.Get("port1")
	var onMessage js.Func
	onMessage = js.FuncOf(func(this js.Value, args []js.Value) any {
		message := args[0].Get("data")
		go func() {
			value, code := answer(message.Get("op").String(), message)
			if call := message.Get("call"); call.Type() == js.TypeNumber {
				page.Call("postMessage", js.ValueOf(map[string]any{"call": call, "ok": code == "", "code": code, "value": value}))
			}
		}()
		return nil
	})
	page.Set("onmessage", onMessage)
	t.Cleanup(func() {
		page.Set("onmessage", js.Null())
		page.Call("close")
		onMessage.Release()
	})
	return channel.Get("port2")
}

// The bytes of one of the browser's files.
func testActsBytes(t *testing.T, file js.Value) []byte {
	t.Helper()
	content, err := io.ReadAll(pageBlobFile(file))
	if err != nil {
		t.Error(err)
	}
	return content
}

// The files the browser's disk holds, an empty staging directory aside.
func testActsStaged(control js.Value) []string {
	return slices.DeleteFunc(testOpfsPaths(control), func(path string) bool { return strings.HasSuffix(path, "/") })
}

func testActsReply(t *testing.T, encoded []byte) pageViewReply {
	t.Helper()
	reply := pageViewReply{}
	if err := json.Unmarshal(encoded, &reply); err != nil {
		t.Fatalf("%s: %v", encoded, err)
	}
	return reply
}

func testActsIsland() *testActsCore {
	return &testActsCore{
		status: &sidecar.SidecarStorageState{Mode: string(sidecar.StorageModeIsland), HolderThis: true, Clearable: true},
		files: map[string]string{
			"seg/a": strings.Repeat("a", 3000), "seg/b": strings.Repeat("b", 2999), "head/c": "c",
			"seg/" + strings.Repeat("long", 40): strings.Repeat("d", 1024),
		},
	}
}

// What the export of core's files holds, by name.
func (self *testActsCore) exported() map[string]string {
	names, exported := []string{}, map[string]string{}
	for name, content := range self.files {
		names = append(names, name)
		exported[testActsDirectory+"/objects/"+name] = content
	}
	slices.Sort(names)
	exported[testActsDirectory+"/objects.list"] = strings.Join(names, "\n") + "\n"
	return exported
}

func testActsSameFiles(got map[string]string, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for name, content := range want {
		if got[name] != content {
			return false
		}
	}
	return true
}

// A person's own end is told as cancelled, and a store too slow for a request's own time as unavailable, though the
// request that it ended carries the same cancel.
func TestPageStorageTellsASlowStoreFromACancel(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
	}{
		{err: context.Canceled, code: sidecarworker.CodeCancelled},
		{err: errPageFolderEnded, code: sidecarworker.CodeCancelled},
		{err: fmt.Errorf("%w: %w", sidecar.ErrEvsReplyCut, context.Canceled), code: sidecarworker.CodeUnavailable},
		{err: fmt.Errorf("%w: %w", sidecar.ErrEvsReplyLate, context.Canceled), code: sidecarworker.CodeUnavailable},
		{err: errors.Join(sidecar.ErrEvsReplyCut, sidecar.ErrStorageJoinMismatch), code: sidecar.StorageRefusalPairMismatch},
		// a store that shows two histories is told as that, however it ends its answers
		{err: fmt.Errorf("copy: %w", sidecar.ErrEvsPinFork), code: sidecarworker.CodeUnverified},
		{err: errors.Join(sidecar.ErrEvsReplyCut, sidecar.ErrEvsHeadForked), code: sidecarworker.CodeUnverified},
		{err: errors.Join(context.Canceled, sidecar.ErrEvsChainBroken), code: sidecarworker.CodeUnverified},
	} {
		if code := pageStorageCode(c.err); code != c.code {
			t.Errorf("%v is told as %s, not %s", c.err, code, c.code)
		}
	}
}

// Storage acts that end before they cleared what a killed export staged open no staging directory any more: it may be
// the next page's by then. Ones that stand clear it.
func TestStorageActsEndedAtOnceOpenNoStaging(t *testing.T) {
	control := testEmptyOpfs(t)
	start := func() (*pageStorageActs, string) {
		network := &pageNetwork{networkId: sidecar.NewId(), ctx: t.Context(), local: &sidecar.Sidecar{}, memberDevice: true}
		component, err := startPageStorageActs(network)
		if err != nil {
			t.Fatal(err)
		}
		return component.(*pageStorageActs), network.networkId.String() + pageStorageExportSuffix
	}
	staged := func(name string) bool {
		return slices.ContainsFunc(testOpfsPaths(control), func(path string) bool { return strings.Contains(path, name) })
	}
	ended, endedName := start()
	ended.Close()
	standing, standingName := start()
	defer standing.Close()
	// both goroutines started before the browser answered either, so by the standing one's directory the ended one is at
	// work or done, and a Close waits for it
	for step := 0; !staged(standingName); step += 1 {
		if step == 1000 {
			t.Fatal("standing acts never opened their staging directory")
		}
		if err := yieldToEventLoop(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	ended.Close()
	if staged(endedName) {
		t.Error("acts that ended opened their staging directory")
	}
}

// An export that comes to acts already closed is told so and opens no staging directory, which may be the next page's.
func TestStorageActsExportNothingOnceClosed(t *testing.T) {
	testEmptyOpfs(t)
	acts := testActs(t, testActsIsland(), 8*1024)
	staging, opened := acts.staging, 0
	acts.staging = func() (*opfsRoot, error) {
		opened += 1
		return staging()
	}
	acts.Close()
	request := []byte(`{"id":"e","op":"app_storage_export","into":"parts"}`)
	reply := testActsReply(t, acts.export(t.Context(), request, testActsPage(t, func(string, js.Value) (any, string) { return nil, "" })))
	if reply.Code != sidecarworker.CodeCancelled || opened != 0 {
		t.Errorf("an export after the close: %+v, staging opened %d times", reply, opened)
	}
}

// An export's parts and those of the page's other export (storage_export_js.go) are made in one directory, so while one of
// them has it the other is told that it runs, and a folder, which needs none of it, is written all the same.
func TestStorageActsLeaveAnotherExportItsParts(t *testing.T) {
	testEmptyOpfs(t)
	acts := testActs(t, testActsIsland(), 8*1024)
	page := func() js.Value { return testActsPage(t, func(string, js.Value) (any, string) { return 1, "" }) }
	request := func(into string) []byte { return []byte(`{"id":"e","op":"app_storage_export","into":"` + into + `"}`) }
	exports := testPageStorageExports(t, 64*1024, testPageRunIdentity(), func(ctx context.Context, folder sidecar.StorageFolder) error { return nil })
	exports.roomLock = acts.roomLock
	acts.roomLock.Lock()
	if reply := testActsReply(t, acts.export(t.Context(), request("parts"), page())); reply.Code != pageStorageCodeRunning {
		t.Errorf("parts beside another export's: %+v", reply)
	}
	if reply := testActsReply(t, acts.export(t.Context(), request("folder"), page())); !reply.Ok {
		t.Errorf("a folder beside another export's parts: %+v", reply)
	}
	if _, _, err := exports.next(t.Context(), &pageStorageExportRequest{Start: true}); !errors.Is(err, errPageExportRunning) {
		t.Errorf("the other export beside these parts: %v", err)
	}
	acts.roomLock.Unlock()
	if reply := testActsReply(t, acts.export(t.Context(), request("parts"), page())); !reply.Ok {
		t.Errorf("parts once the other export ended: %+v", reply)
	}
	if view, _, err := exports.next(t.Context(), &pageStorageExportRequest{Start: true}); err != nil || !view.Done {
		t.Errorf("the other export once these parts are saved: %+v, %v", view, err)
	}
	if !acts.roomLock.TryLock() {
		t.Error("an export that ended keeps the directory")
	}
}

// An export fills the folder the person picked, each file whole, and the page is told how it goes.
func TestStorageActsExportIntoAPickedFolder(t *testing.T) {
	testEmptyOpfs(t)
	core := testActsIsland()
	acts := testActs(t, core, 1024*1024)
	picked, writing, progressed := map[string]string{}, map[int]*bytes.Buffer{}, false
	names := map[int]string{}
	port := testActsPage(t, func(operation string, message js.Value) (any, string) {
		switch operation {
		case "create":
			file := len(names) + 1
			names[file], writing[file] = message.Get("name").String(), &bytes.Buffer{}
			return file, ""
		case "write":
			data, ok := bytesFromJs(message.Get("data"))
			if !ok || 700 < len(data) {
				return nil, "failed"
			}
			writing[message.Get("file").Int()].Write(data)
		case "commit":
			picked[names[message.Get("file").Int()]] = writing[message.Get("file").Int()].String()
		case "progress":
			progressed = progressed || 0 < message.Get("written").Int()
		default:
			return nil, "failed"
		}
		return nil, ""
	})
	reply := testActsReply(t, acts.export(t.Context(), []byte(`{"id":"e","op":"app_storage_export","into":"folder"}`), port))
	if !reply.Ok || reply.Id != "e" || !progressed || !testActsSameFiles(picked, core.exported()) {
		t.Fatalf("the reply %+v, told of progress %t, %d files", reply, progressed, len(picked))
	}
}

// The folder is read, listed a page of names at a time, and cleared of a file, as a resumed export needs.
func TestStorageActsReadThePickedFolder(t *testing.T) {
	held := map[string]string{"d/one": "1", "d/two": "22", "d/three": "333"}
	names := []string{"d/one", "d/two", "d/three"}
	ended := make(chan bool, 1)
	port := testActsPage(t, func(operation string, message js.Value) (any, string) {
		switch operation {
		case "open":
			content, ok := held[message.Get("name").String()]
			if !ok {
				return nil, "missing"
			}
			return js.Global().Get("Blob").New([]any{content}), ""
		case "list":
			return 7, ""
		case "next":
			files := []any{}
			for len(files) < message.Get("count").Int() && 0 < len(names) {
				files = append(files, map[string]any{"name": names[0], "size": len(held[names[0]])})
				names = names[1:]
			}
			return map[string]any{"files": files, "done": len(names) == 0}, ""
		case "end_list":
			ended <- message.Get("list").Int() == 7
		case "remove":
			if message.Get("name").String() == "d/kept" {
				return nil, "denied"
			}
			return nil, "missing"
		}
		return nil, ""
	})
	opened, err := newPageFolderPort(port)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	settings := defaultPageStorageFolderSettings()
	settings.ListPageCount = 2
	folder := &pagePortFolder{ctx: t.Context(), port: opened, settings: settings}
	file, byteCount, err := folder.OpenFile("d/two")
	if err != nil || byteCount != 2 {
		t.Fatalf("open: %d bytes, %v", byteCount, err)
	}
	if content, err := io.ReadAll(file); err != nil || string(content) != "22" {
		t.Errorf("read %q, %v", content, err)
	}
	if _, _, err := folder.OpenFile("d/none"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
	listed := map[string]int64{}
	if err := folder.ListFiles("d", func(name string, byteCount int64) error { listed[name] = byteCount; return nil }); err != nil || len(listed) != 3 || listed["d/three"] != 3 || !<-ended {
		t.Errorf("listed %v, %v", listed, err)
	}
	if err := folder.RemoveFile("d/gone"); err != nil {
		t.Errorf("removing none: %v", err)
	}
	if err := folder.RemoveFile("d/kept"); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("a refused remove: %v", err)
	}
}

// Without a folder to pick, the export is tar parts within their bound, one staged at a time and deleted once saved,
// and an import reads the export back out of them.
func TestStorageActsExportAsPartsAndReadThem(t *testing.T) {
	control := testEmptyOpfs(t)
	core := testActsIsland()
	const partByteCount = 8 * 1024
	acts := testActs(t, core, partByteCount)
	parts, last := []any{}, 0
	port := testActsPage(t, func(operation string, message js.Value) (any, string) {
		if operation != "save" {
			return nil, ""
		}
		content := testActsBytes(t, message.Get("file"))
		if partByteCount < len(content) || last != 0 {
			t.Errorf("a part of %d bytes, %d after the last", len(content), last)
		}
		staged := 0
		for _, path := range testOpfsPaths(control) {
			if strings.HasSuffix(path, ".tar") {
				staged += 1
			}
		}
		if staged != 1 {
			t.Errorf("%d parts staged", staged)
		}
		if message.Get("last").Bool() {
			last += 1
		}
		parts = append(parts, map[string]any{"name": message.Get("name"), "file": js.Global().Get("Blob").New([]any{bytesToJs(content)})})
		return nil, ""
	})
	reply := testActsReply(t, acts.export(t.Context(), []byte(`{"id":"e","op":"app_storage_export","into":"parts"}`), port))
	if !reply.Ok || len(parts) < 2 || last != 1 {
		t.Fatalf("the reply %+v, %d parts, %d last", reply, len(parts), last)
	}
	if left := testActsStaged(control); len(left) != 0 {
		t.Errorf("the export left %q staged", left)
	}
	reply = testActsReply(t, acts.importCheck(t.Context(), []byte(`{"id":"i","op":"app_storage_import","confirmed":true}`), js.ValueOf(parts)))
	if reply.Code != sidecar.StorageRefusalExportInvalid || !testActsSameFiles(core.imported, core.exported()) {
		t.Fatalf("the reply %+v, %d files read", reply, len(core.imported))
	}
	// one part twice names each of its files twice
	core.imported = nil
	reply = testActsReply(t, acts.importCheck(t.Context(), []byte(`{"id":"i","op":"app_storage_import","confirmed":true}`), js.ValueOf(append(parts, parts[0]))))
	if reply.Code != sidecar.StorageRefusalExportInvalid || core.imported != nil {
		t.Fatalf("a part picked twice: %+v, %d files read", reply, len(core.imported))
	}
}

// A picked folder's files are the export's whether the person picked the export's own folder or the one it is in.
func TestStorageActsImportAPickedFolder(t *testing.T) {
	core := testActsIsland()
	acts := testActs(t, core, 1024*1024)
	for _, above := range []string{"", "Backups/"} {
		picked := []any{}
		for name, content := range core.exported() {
			picked = append(picked, map[string]any{"name": above + name, "file": js.Global().Get("Blob").New([]any{content})})
		}
		acts.importCheck(t.Context(), []byte(`{"id":"i","op":"app_storage_import","confirmed":true}`), js.ValueOf(picked))
		if !testActsSameFiles(core.imported, core.exported()) {
			t.Errorf("picked under %q: %d files read", above, len(core.imported))
		}
	}
	core.imported = nil
	for _, picked := range []any{js.Undefined(), "files", []any{"x"}, []any{map[string]any{"name": "x", "file": "y"}},
		[]any{map[string]any{"name": "x/../../y", "file": js.Global().Get("Blob").New()}},
		[]any{map[string]any{"name": "a.tar", "file": js.Global().Get("Blob").New([]any{"no archive"})}}} {
		reply := testActsReply(t, acts.importCheck(t.Context(), []byte(`{"id":"i","op":"app_storage_import","confirmed":true}`), js.ValueOf(picked)))
		if reply.Code != sidecar.StorageRefusalExportInvalid || core.imported != nil {
			t.Errorf("%v: %+v", picked, reply)
		}
	}
}

// An export the person cancels, or that fails, ends with its reason and leaves nothing staged; a second one is refused
// while the first runs.
func TestStorageActsEndedExportLeavesNothing(t *testing.T) {
	control := testEmptyOpfs(t)
	core := testActsIsland()
	acts := testActs(t, core, 8*1024)
	request := []byte(`{"id":"e","op":"app_storage_export","into":"parts"}`)
	var page js.Value
	second := pageViewReply{}
	channel := js.Global().Get("MessageChannel").New()
	page = channel.Get("port1")
	onMessage := js.FuncOf(func(this js.Value, args []js.Value) any {
		if args[0].Get("data").Get("op").String() != "save" {
			return nil
		}
		go func() {
			second = testActsReply(t, acts.export(t.Context(), request, js.Undefined()))
			page.Call("postMessage", js.ValueOf(map[string]any{"cancel": true}))
		}()
		return nil
	})
	defer onMessage.Release()
	page.Set("onmessage", onMessage)
	reply := testActsReply(t, acts.export(t.Context(), request, channel.Get("port2")))
	page.Set("onmessage", js.Null())
	if reply.Code != "cancelled" || second.Code != pageStorageCodeRunning {
		t.Errorf("the cancelled export: %+v, a second: %+v", reply, second)
	}
	core.exportErr = sidecar.ErrStorageExportIncomplete
	reply = testActsReply(t, acts.export(t.Context(), request, testActsPage(t, func(string, js.Value) (any, string) { return nil, "" })))
	if reply.Code != sidecar.StorageRefusalNotDriver {
		t.Errorf("a failed export: %+v", reply)
	}
	core.exportErr = nil
	reply = testActsReply(t, acts.export(t.Context(), request, testActsPage(t, func(string, js.Value) (any, string) { return nil, "denied" })))
	if reply.Code != sidecar.StorageRefusalFolder {
		t.Errorf("a save the browser refused: %+v", reply)
	}
	if left := testActsStaged(control); len(left) != 0 {
		t.Errorf("staged %q", left)
	}
}

// Each act is this admitted device's own person's, on the store it is for, and nothing else is one.
func TestStorageActsAreThePersons(t *testing.T) {
	core := testActsIsland()
	core.joins = &sidecar.StorageJoinStatus{Stage: sidecar.StorageJoinCompare, Candidates: []*sidecar.StorageJoinCandidate{
		{HolderId: sidecar.Id{4}, Verified: true, SafetyNumber: "11111"},
		{HolderId: sidecar.Id{5}, Verified: true, SafetyNumber: "22222", Hosted: true},
		{HolderId: sidecar.Id{6}, SafetyNumber: "33333"},
	}}
	acts := testActs(t, core, 1024*1024)
	admitted := true
	acts.member = func(write bool) (sidecar.Id, error) {
		if !write || !admitted {
			return sidecar.Id{}, errPageView
		}
		return sidecar.Id{9}, nil
	}
	call := func(fields string, wantCode string, wantAct string) {
		t.Helper()
		core.acts = nil
		reply := testActsReply(t, acts.HandleJson(t.Context(), []byte(`{"id":"x",`+fields+`}`)))
		if got := strings.Join(core.acts, "; "); reply.Ok != (wantCode == "") || reply.Code != wantCode || got != wantAct {
			t.Errorf("%s: %+v, did %q", fields, reply, got)
		}
	}
	call(`"op":"app_storage_cap","cap":"bytes","byte_count":"5000","confirmed":true`, "", "cap bytes 5000 true")
	call(`"op":"app_storage_cap","cap":"none"`, "invalid", "")
	call(`"op":"app_storage_cap","cap":"bytes","byte_count":"5e3","confirmed":true`, "invalid", "")
	call(`"op":"app_storage_cache","cache":"default"`, "", "cache default 0")
	call(`"op":"app_storage_cache"`, "invalid", "")
	call(`"op":"store_join","safety_number":"22222","decision":"same"`, "", "same 5 22222 true")
	call(`"op":"store_join","safety_number":"11111","decision":"different"`, "", "different 4 true")
	call(`"op":"store_join","safety_number":"33333","decision":"same"`, "invalid", "")
	call(`"op":"store_join","safety_number":"11111","decision":"maybe"`, "invalid", "")
	call(`"op":"store_join","decision":"same"`, "invalid", "")
	call(`"op":"app_storage_join","number":"11111","decision":"same","confirmed":true`, "invalid", "")
	// what the key origin's sheet says before the word, which reading alone doesn't give
	call(`"op":"store_join","safety_number":"22222"`, "", "")
	want := `{"id":"x","ok":true,"view":{"number":"22222","holder_id":"` + sidecar.Id{5}.String() + `","hosted":true,"opens":"network"}}`
	if read := string(acts.HandleJson(t.Context(), []byte(`{"id":"x","op":"store_join","safety_number":"22222"}`))); read != want {
		t.Errorf("a store as it is asked about: %s, want %s", read, want)
	}
	call(`"op":"app_storage_pair"`, "invalid", "")
	exportCode := func(raw string) string {
		return testActsReply(t, acts.export(t.Context(), []byte(raw), js.Undefined())).Code
	}
	const request = `{"id":"e","op":"app_storage_export","into":"folder"}`
	if code := exportCode(request); code != sidecar.StorageRefusalFolder {
		t.Errorf("an export with no port: %s", code)
	}
	if code := exportCode(`{"id":"e","op":"app_storage_export","into":"cloud"}`); code != "invalid" {
		t.Errorf("an export elsewhere: %s", code)
	}
	core.status = &sidecar.SidecarStorageState{Mode: string(sidecar.StorageModeNetwork)}
	if code := exportCode(request); code != sidecar.StorageRefusalNotDriver {
		t.Errorf("an export of another device's store: %s", code)
	}
	core.status = &sidecar.SidecarStorageState{Mode: string(sidecar.StorageModeHosted), HolderThis: true}
	if code := exportCode(request); code != sidecar.StorageRefusalRefused {
		t.Errorf("an export of a hosted store: %s", code)
	}
	admitted = false
	call(`"op":"app_storage_cap","cap":"none","confirmed":true`, "unavailable", "")
	if code := exportCode(request); code != "unavailable" {
		t.Errorf("an export by no admitted device: %s", code)
	}
	// a browser whose network keeps its store on another device chooses that store first, and does nothing else
	const join = `"op":"store_join","safety_number":"22222","decision":"same"`
	call(join, "unavailable", "")
	acts.waiting = func() bool { return true }
	call(join, "", "same 5 22222 true")
	call(`"op":"store_join","safety_number":"33333","decision":"same"`, "invalid", "")
	call(`"op":"app_storage_cap","cap":"none","confirmed":true`, "unavailable", "")
	if code := exportCode(request); code != "unavailable" {
		t.Errorf("an export by a waiting browser: %s", code)
	}
}

// A waiting page is told of the stores it may join, and where its browser keeps no store, of that; one that awaits no
// store is told of neither. One that was let in and reads its log yet says so.
func TestWaitingPageTellsOfItsStores(t *testing.T) {
	told := func(network *pageNetwork) string {
		view := &sidecarworker.AdmissionView{State: "waiting"}
		network.waiting(view)
		text, err := json.Marshal(view)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	stores, none, reads := pageWaitingStores, pageKeepsNoIsland, pageReadsLog
	defer func() { pageWaitingStores, pageKeepsNoIsland, pageReadsLog = stores, none, reads }()
	network := &pageNetwork{memberDevice: true}
	pageWaitingStores = func(asked *pageNetwork) []*sidecarworker.AdmissionStore {
		if asked != network {
			t.Error("another network's stores were asked for")
		}
		return []*sidecarworker.AdmissionStore{{Number: "11111"}}
	}
	pageKeepsNoIsland = func(asked *pageNetwork) bool { return asked == network }
	pageReadsLog = func(asked *pageNetwork) bool { return asked != network }
	if got := told(network); got != `{"state":"waiting","stores":[{"number":"11111"}],"no_island":true}` {
		t.Error(got)
	}
	pageWaitingStores, pageKeepsNoIsland, pageReadsLog = stores, none, reads
	if got := told(&pageNetwork{local: &sidecar.Sidecar{}}); got != `{"state":"waiting"}` {
		t.Error(got)
	}
	pageWaitingStores, pageKeepsNoIsland, pageReadsLog = nil, nil, nil
	if got := told(network); got != `{"state":"waiting"}` {
		t.Error(got)
	}
	pageReadsLog = func(asked *pageNetwork) bool { return asked == network }
	if got := told(network); got != `{"state":"waiting","reading":true}` {
		t.Error(got)
	}
}

// The page is shown a store to join by the number the person compares, never by its holder.
func TestStorageActsShowAJoinByItsNumber(t *testing.T) {
	for _, waits := range []struct {
		mode   sidecar.StorageMode
		joined *sidecar.StorageJoinCandidate
		want   bool
	}{
		{sidecar.StorageModeIsland, nil, true},
		{sidecar.StorageModeNetwork, nil, true},
		{sidecar.StorageModeNetwork, &sidecar.StorageJoinCandidate{}, false},
		{sidecar.StorageModeHosted, nil, false},
	} {
		if got := pageMayJoinStore(waits.mode, &sidecar.StorageJoinStatus{Joined: waits.joined}); got != waits.want {
			t.Errorf("a browser on %s, joined %t, may join a store: %t", waits.mode, waits.joined != nil, got)
		}
	}
	view, err := json.Marshal(pageJoinViewOf(&sidecar.StorageJoinStatus{Stage: sidecar.StorageJoinCompare, Candidates: []*sidecar.StorageJoinCandidate{
		{HolderId: sidecar.Id{4}, Verified: true, SafetyNumber: "11111", Confirmed: true},
		{HolderId: sidecar.Id{5}, Verified: true, SafetyNumber: "22222", Declined: true},
		{HolderId: sidecar.Id{6}, Refused: "a refusal"},
	}}))
	if err != nil || string(view) != `{"stage":"compare","numbers":[{"number":"11111","confirmed":true}]}` {
		t.Errorf("%s, %v", view, err)
	}
}

// Only a full member device takes what keeps a store, beside the browser's disk that every page of a person has, and
// starts the acts. A quick burner takes neither, and starts the one part that reaches a store another device holds.
func TestPageStoresAreAMemberDevicesAlone(t *testing.T) {
	for _, memberDevice := range []bool{false, true} {
		settings := newPageSettings()
		if err := configurePageComponents(pageComponentRegistrations, settings, memberDevice); err != nil {
			t.Fatal(err)
		}
		if settings.Connect.StorageFs != nil || settings.Connect.StorageEngines != nil || settings.Connect.StorageKeeper != nil {
			t.Errorf("member device %t: a part gives it a store", memberDevice)
		}
		applyPageStore(settings, testOpfsInstance, memberDevice)
		if keeps := settings.Connect.StorageEngines != nil || settings.Connect.StorageKeeper != nil; keeps != memberDevice || settings.Connect.StorageFs == nil {
			t.Errorf("member device %t: it keeps a store %t, on the disk %T", memberDevice, keeps, settings.Connect.StorageFs)
		}
	}
	burner := newPageSettings()
	if err := configurePageBurnerComponents(pageComponentRegistrations, burner); err != nil || burner.Connect.StorageFs != nil ||
		burner.Connect.StorageEngines != nil || burner.Connect.StorageKeeper != nil {
		t.Errorf("a quick burner takes a store or a disk: %v", err)
	}
	starts := []string{}
	for _, registration := range pageComponentRegistrations {
		if registration.startBurner != nil {
			starts = append(starts, registration.name)
		}
	}
	if !slices.Equal(starts, []string{pageSocketsPartName}) {
		t.Errorf("a quick burner starts %v", starts)
	}
	page := &pageNetwork{local: &sidecar.Sidecar{}, ctx: t.Context()}
	for _, network := range []*pageNetwork{nil, {}, page, {ephemeral: true, local: page.local, memberDevice: true, ctx: page.ctx}} {
		if _, err := startPageStorageActs(network); err == nil {
			t.Error("storage acts started on no member device")
		}
	}
	for _, network := range []*pageNetwork{nil, {}, page} {
		if _, err := startPageSockets(network); err == nil {
			t.Error("sockets started on a page with no member operations")
		}
	}
}
