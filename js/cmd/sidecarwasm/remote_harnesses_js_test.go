//go:build js && wasm && sidecar_page

// The page's inventory read stays in the existing Harness component.
package main

import (
	"context"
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
