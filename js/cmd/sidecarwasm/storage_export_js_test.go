//go:build js && wasm && sidecar_page

// The Worker's half of an island's export (storage_export_js.go), on the harness's fake private file system: the parts
// a page gets, unpacked, are the folder the core wrote, and no more than one part waits here at a time. The core's own
// export stands in as a function that writes a folder; the browser runs export a real island (mmm's playwright tests).

package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"strings"
	"sync"
	"syscall/js"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// Exports of what write puts into the folder, for a member whose device is identity's.
func testPageStorageExports(t *testing.T, partByteCount int64, identity *pageRunIdentity, write func(ctx context.Context, folder sidecar.StorageFolder) error) *pageStorageExports {
	t.Helper()
	testFakeOpfs(t)
	disk := testOpfsFs(t)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	return &pageStorageExports{
		ctx:      ctx,
		cancel:   cancel,
		settings: &pageStorageExportSettings{PartByteCount: partByteCount},
		current: func(ctx context.Context) (pageRunIdentity, bool) {
			return *identity, *identity != pageRunIdentity{}
		},
		openStaging: func() (*opfsRoot, error) {
			root, err := disk.OpenStorageRoot("network" + pageStorageExportSuffix)
			if err != nil {
				return nil, err
			}
			return root.(*opfsRoot), nil
		},
		roomLock: &sync.Mutex{},
		export: func(ctx context.Context, folder sidecar.StorageFolder, progress func(sidecar.StorageExportProgress)) (*sidecar.StorageExportResult, error) {
			if err := write(ctx, folder); err != nil {
				return nil, err
			}
			progress(sidecar.StorageExportProgress{ObjectCount: 7, ByteCount: 11, Done: true})
			return &sidecar.StorageExportResult{Manifest: &protocol.EvsStoreManifest{LeftOutCount: 3}}, nil
		},
	}
}

func testPageRunIdentity() *pageRunIdentity {
	return &pageRunIdentity{network: sidecar.NewId(), member: sidecar.NewId(), device: sidecar.NewId(), generation: 1}
}

// Writes content at name into folder.
func testPageStorageExportWrite(folder sidecar.StorageFolder, name string, content []byte) error {
	file, err := folder.CreateFile(name)
	if err != nil {
		return err
	}
	defer file.Abort()
	if _, err := file.Write(content); err != nil {
		return err
	}
	return file.Commit()
}

// The files the parts' staging directory holds.
func testPageStorageExportLeft(t *testing.T, exports *pageStorageExports) string {
	t.Helper()
	root, err := exports.openStaging()
	if err != nil {
		t.Fatal(err)
	}
	return testFakeOpfs(t).Call("files", "store/"+root.Disk.Instance+"/network"+pageStorageExportSuffix).Call("join", ",").String()
}

// The files of a part, unpacked.
func testPageStorageExportUnpack(t *testing.T, file js.Value) map[string][]byte {
	t.Helper()
	buffer, err := awaitBrowser(file, "arrayBuffer")
	if err != nil {
		t.Fatal(err)
	}
	data, ok := bytesFromJs(buffer)
	if !ok {
		t.Fatal("a part of no bytes")
	}
	files := map[string][]byte{}
	for reader := tar.NewReader(bytes.NewReader(data)); ; {
		header, err := reader.Next()
		if err == io.EOF {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		files[header.Name] = content
	}
}

// Files of every length around a tar's block, one larger than a part, one with a name as deep as the store's deepest
// key, and one written from first to last while the others are: each arrives once, whole, in parts within their limit.
func TestPageStorageExportParts(t *testing.T) {
	const partByteCount = 64 * 1024
	want := map[string][]byte{}
	for index, byteCount := range []int{0, 1, 511, 512, 513, 20_000, 30_000, 30_000, 5 * 1024, 200_000, 3, 40_000} {
		name := "ur-store/seg/" + strings.Repeat("d", index+1)
		want[name] = bytes.Repeat([]byte{byte('a' + index)}, byteCount)
	}
	want["ur-store/idx/"+strings.Repeat("long-part/", 90)+"end"] = []byte("deep")
	exports := testPageStorageExports(t, partByteCount, testPageRunIdentity(), func(ctx context.Context, folder sidecar.StorageFolder) error {
		list, err := folder.CreateFile("ur-store/objects")
		if err != nil {
			return err
		}
		defer list.Abort()
		for name, content := range want {
			if _, err := io.WriteString(list, name+"\n"); err != nil {
				return err
			}
			if err := testPageStorageExportWrite(folder, name, content); err != nil {
				return err
			}
		}
		return list.Commit()
	})
	got := map[string][]byte{}
	request := &pageStorageExportRequest{Start: true}
	partCount := 0
	for {
		view, file, err := exports.next(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		request = &pageStorageExportRequest{}
		if view.Part == 0 {
			if !view.Done || view.ObjectCount != 7 || view.ByteCount != 11 || view.LeftOutCount != 3 {
				t.Errorf("the end: %+v", view)
			}
			break
		}
		partCount += 1
		if view.Part != partCount || view.PartByteCount != int64(file.Get("size").Int()) || view.Done != (view.LeftOutCount == 3) {
			t.Errorf("part %d: %+v of %d bytes", partCount, view, file.Get("size").Int())
		}
		files := testPageStorageExportUnpack(t, file)
		if partByteCount < view.PartByteCount && len(files) != 1 {
			t.Errorf("part %d holds %d bytes in %d files", partCount, view.PartByteCount, len(files))
		}
		for name, content := range files {
			if _, twice := got[name]; twice {
				t.Errorf("%s arrived twice", name)
			}
			got[name] = content
		}
		if left := testPageStorageExportLeft(t, exports); strings.Count(left, "part-") != 1 {
			t.Errorf("beside part %d: %s", partCount, left)
		}
	}
	if list := string(got["ur-store/objects"]); strings.Count(list, "\n") != len(want) {
		t.Errorf("the list holds %d lines", strings.Count(list, "\n"))
	}
	delete(got, "ur-store/objects")
	if !maps.EqualFunc(got, want, bytes.Equal) {
		t.Errorf("%d files arrived, want %d", len(got), len(want))
	}
	if partCount < 4 {
		t.Errorf("%d parts", partCount)
	}
	if left := testPageStorageExportLeft(t, exports); left != "" {
		t.Errorf("after the export: %s", left)
	}
}

// An export ends, with nothing of it left, when the page cancels it, starts another or is another member's by now, and
// when it fails; and a page that has none gets none.
func TestPageStorageExportEnds(t *testing.T) {
	identity := testPageRunIdentity()
	failure := errors.New("planted")
	fail := false
	exports := testPageStorageExports(t, 1, identity, func(ctx context.Context, folder sidecar.StorageFolder) error {
		for _, name := range []string{"a", "b", "c"} {
			if err := testPageStorageExportWrite(folder, name, []byte(name)); err != nil {
				return err
			}
			if fail {
				return failure
			}
		}
		return nil
	})
	first := func() {
		t.Helper()
		view, file, err := exports.next(t.Context(), &pageStorageExportRequest{Start: true})
		if err != nil || view.Part != 1 {
			t.Fatalf("the first part: %+v, %v", view, err)
		}
		if files := testPageStorageExportUnpack(t, file); string(files["a"]) != "a" {
			t.Fatalf("the first part holds %d files", len(files))
		}
	}
	gone := func(what string, want error, request *pageStorageExportRequest) {
		t.Helper()
		if _, _, err := exports.next(t.Context(), request); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", what, err, want)
		}
		if left := testPageStorageExportLeft(t, exports); left != "" {
			t.Errorf("%s left %s", what, left)
		}
	}
	gone("a part of no export", context.Canceled, &pageStorageExportRequest{})
	first()
	gone("a cancel", nil, &pageStorageExportRequest{Cancel: true})
	gone("a part after a cancel", context.Canceled, &pageStorageExportRequest{})
	first()
	// again from the first part
	first()
	enrolled := *identity
	*identity = *testPageRunIdentity()
	gone("another member's page", context.Canceled, &pageStorageExportRequest{})
	*identity = enrolled
	first()
	*identity = pageRunIdentity{}
	gone("a page that is no member's", errPageView, &pageStorageExportRequest{})
	*identity = enrolled
	fail = true
	gone("a failure", failure, &pageStorageExportRequest{Start: true})
	fail = false
	first()
	exports.SignedOut()
	// before any other call, which a page that signed out may never make
	if left := testPageStorageExportLeft(t, exports); left != "" {
		t.Errorf("a sign-out left %s", left)
	}
	gone("a sign-out", errPageView, &pageStorageExportRequest{})
}

// A quota with no room for a part says so by its code, and one spent in the middle leaves nothing behind.
func TestPageStorageExportQuotaSpent(t *testing.T) {
	control := testFakeOpfs(t)
	defer control.Call("setQuota", 1024*1024*1024)
	exports := testPageStorageExports(t, 1024*1024, testPageRunIdentity(), func(ctx context.Context, folder sidecar.StorageFolder) error {
		return testPageStorageExportWrite(folder, "large", make([]byte, 64*1024))
	})
	control.Call("setQuota", control.Call("usage").Int()+80*1024)
	_, _, err := exports.next(t.Context(), &pageStorageExportRequest{Start: true})
	if code := pageStorageExportCode(err); code != pageStorageExportCodeNoRoom {
		t.Errorf("a full quota answers %q: %v", code, err)
	}
	if left := testPageStorageExportLeft(t, exports); left != "" {
		t.Errorf("left behind: %s", left)
	}
}

// The call answers its request's id with a code where no network is open, and refuses what it cannot read.
func TestPageStorageExportCall(t *testing.T) {
	worker := newPageWorker(t.Context())
	for requestJson, want := range map[string]pageStorageExportReply{
		`{"id":"r1","op":"storage_export","start":true}`:               {Id: "r1", Code: sidecarworker.CodeUnavailable},
		`{"id":"r2","op":"storage_export","start":true,"cancel":true}`: {Code: sidecarworker.CodeInvalid},
		`{"id":"a b","op":"storage_export"}`:                           {Code: sidecarworker.CodeInvalid},
		`{`:                                                            {Code: sidecarworker.CodeInvalid},
	} {
		encoded, part := worker.storageExportNext(t.Context(), []byte(requestJson))
		reply := pageStorageExportReply{}
		if err := json.Unmarshal(encoded, &reply); err != nil || reply != want || !part.IsNull() {
			t.Errorf("%s: %s, %v", requestJson, encoded, err)
		}
	}
}
