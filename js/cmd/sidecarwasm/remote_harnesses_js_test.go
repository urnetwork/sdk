//go:build js && wasm && sidecar_page

// The page's inventory read stays in the existing Harness component.
package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A fake roster and no connect leg. No remote endpoint is opened.
func TestPageRemoteHarnessesList(t *testing.T) {
	harness, _, _ := newPageHarnessTest(t, nil, "")
	reads := 0
	part, err := newPageHarnessWithRoster(&sidecar.HarnessPageHostArgs{
		Harness: harness, Port: pageHarnessEventPort{},
		RemoteList: func(context.Context) (*sidecar.RemoteHarnessList, error) {
			reads++
			return &sidecar.RemoteHarnessList{Harnesses: []*sidecar.RemoteHarnessListEntry{
				{RemoteHarnessView: sidecar.RemoteHarnessView{Kind: "enclave", Name: "studio", Id: "enclave:studio", State: "running", Reach: "unknown"}},
			}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer part.Close()
	entries := pageHarnessTestEntries(part)
	result := &sidecar.RemoteHarnessList{}
	if reply := pageHarnessTestCall(t, entries, `{"id":"r1","op":"harness_remote_list"}`, result); reply["ok"] != true ||
		reads != 1 || len(result.Harnesses) != 1 || result.Harnesses[0].Id != "enclave:studio" || result.Harnesses[0].Reach != "unknown" {
		t.Fatal("page roster", reply, result)
	}
	if reply := pageHarnessTestCall(t, entries, `{"id":"r2","op":"harness_remote_list","origin":"person"}`, nil); reply["ok"] != false || reads != 1 {
		t.Fatal("accepted a caller-supplied origin", reply)
	}
}

// A single page's typed control and its lifetime.
type testPageRemote struct {
	calls  int
	closed bool
}

// Count a local operation only if the caller supplied the exact typed body.
func (self *testPageRemote) Call(ctx context.Context, raw json.RawMessage) (any, error) {
	if self.closed || ctx.Err() != nil || string(raw) != `{"operation":"manage","harness":"enclave:studio"}` {
		return nil, sidecar.ErrHarnessSpecInvalid
	}
	self.calls++
	return &sidecar.HarnessRemoteReply{View: "view-from-owner"}, nil
}

// Release the one view with this Worker.
func (self *testPageRemote) Close() { self.closed = true }

// A frame cannot request authority on the outer envelope or invoke its
// control through local operations, and closing drops all remote views.
func TestPageRemoteHarnessesFrame(t *testing.T) {
	harness, _, _ := newPageHarnessTest(t, nil, "")
	owner := &testPageRemote{}
	part, err := newPageHarnessWithRoster(&sidecar.HarnessPageHostArgs{Harness: harness, Port: pageHarnessEventPort{}, Remote: owner})
	if err != nil {
		t.Fatal(err)
	}
	defer part.Close()
	entries := pageHarnessTestEntries(part)
	request := `{"id":"view","op":"harness_remote","remote":{"operation":"manage","harness":"enclave:studio"}}`
	result := &sidecar.HarnessRemoteReply{}
	if reply := pageHarnessTestCall(t, entries, request, result); reply["ok"] != true || owner.calls != 1 || result.View != "view-from-owner" {
		t.Fatal(reply)
	}
	for _, raw := range []string{
		`{"id":"other","op":"harness_remote","remote":{"operation":"manage","harness":"enclave:studio"},"network":""}`,
		`{"id":"other","op":"harness_remote","remote":{"operation":"manage","harness":"enclave:studio"},"origin":"person"}`,
		`{"id":"other","op":"harness_remote_list","remote":{"operation":"manage","harness":"enclave:studio"}}`,
	} {
		if reply := pageHarnessTestCall(t, entries, raw, nil); reply["ok"] != false || owner.calls != 1 {
			t.Fatal(reply)
		}
	}
	part.Close()
	if reply := pageHarnessTestCall(t, entries, request, nil); !owner.closed || owner.calls != 1 || reply["ok"] != false {
		t.Fatal(reply)
	}
}
