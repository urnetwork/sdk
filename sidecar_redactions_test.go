//go:build !ios_extension && !sidecar_http && !js

// Redaction controls on the app's native and paired backends.
package sdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A retained controller cannot read a closed owner's list or change it.
func TestSidecarRedactionsNative(t *testing.T) {
	if _, err := (&Sidecar{}).Redactions().List(); !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatal(err)
	}
	owner := newTestSidecarWorld(t).open(t)
	controller := owner.Redactions()
	if owner.Redactions() != controller {
		t.Fatal("controller was replaced")
	}
	if _, err := controller.List(); err == nil {
		t.Fatal("read a list before enrollment")
	}
	owner.Close()
	if _, err := controller.Redact([]byte("synthetic")); !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatal(err)
	}
}

// An app reads the harnesses' own files and answers for them over the paired control path, the answer alone confirmed, and
// nothing malformed is sent.
func TestSidecarRedactionStoresRemote(t *testing.T) {
	store := &sidecar.RedactionStore{Id: "0011223344556677", Harness: "claude", Name: "Claude Code", Kind: sidecar.RedactionStoreTranscript,
		Path: "/home/dana/.claude/projects/app/s.jsonl", Count: 2, EntryIds: []string{"0123456789"}, State: sidecar.RedactionStoreOffered}
	daemon := newTestComputeDaemon(map[string]any{
		sidecar.RedactionsDaemonMethodStores:       &sidecar.RedactionStoresView{Stores: []*sidecar.RedactionStore{store}, Checked: true},
		sidecar.RedactionsDaemonMethodStoresRedact: &sidecar.RedactionStoresView{Stores: []*sidecar.RedactionStore{store}},
	})
	controller := (&Sidecar{remote: daemon}).Redactions()
	for _, malformed := range []func() (string, error){
		func() (string, error) { return controller.Stores("") },
		func() (string, error) { return controller.Stores("[]") },
		func() (string, error) { return controller.Stores(`[""]`) },
		func() (string, error) { return controller.RedactStores(`["0123456789"]`, "[]") },
		func() (string, error) { return controller.RedactStores("[]", `["0011223344556677"]`) },
	} {
		if _, err := malformed(); !errors.Is(err, sidecar.ErrRedactionAnswer) {
			t.Fatal(err)
		}
	}
	encoded, err := controller.Stores(`["0123456789"]`)
	var view sidecar.RedactionStoresView
	if err != nil || json.Unmarshal([]byte(encoded), &view) != nil || !view.Checked || len(view.Stores) != 1 || view.Stores[0].Path != store.Path {
		t.Fatalf("the stores read %s: %v", encoded, err)
	}
	if _, err := controller.RedactStores(`["0123456789"]`, `["0011223344556677"]`); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	if len(calls) != 2 || calls[0].confirmed || !calls[1].confirmed {
		t.Fatalf("%d calls were made, or the wrong one was confirmed", len(calls))
	}
	var params sidecar.RedactionsStoresRedactParams
	if json.Unmarshal(calls[1].params, &params) != nil || params.Network != "the paired network" || len(params.EntryIds) != 1 || len(params.StoreIds) != 1 {
		t.Fatalf("the answer sent %s", calls[1].params)
	}
	if _, err := (&Sidecar{}).Redactions().Stores(`["0123456789"]`); !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatal(err)
	}
}

// The paired control path confirms writes only and refuses malformed answers before dispatch.
func TestSidecarRedactionsRemote(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{
		sidecar.RedactionsDaemonMethodList:    &sidecar.RedactionListView{DeviceOnly: true},
		sidecar.RedactionsDaemonMethodPreview: &sidecar.RedactionPreview{Length: 9},
		sidecar.RedactionsDaemonMethodRedact:  &sidecar.RedactionDecided{HistoryRewritePending: true},
		sidecar.RedactionsDaemonMethodDecide:  &sidecar.RedactionDecided{},
		sidecar.RedactionsDaemonMethodDrop:    &sidecar.RedactionDecided{},
		sidecar.RedactionsDaemonMethodDisplay: &sidecar.RedactionDisplay{Text: "a [REDACTED:redact:0a1b2c3d] line"},
	})
	controller := (&Sidecar{remote: daemon}).Redactions()
	if _, err := controller.Decide("[]"); !errors.Is(err, sidecar.ErrRedactionAnswer) {
		t.Fatal(err)
	}
	if _, err := controller.Preview(nil); !errors.Is(err, sidecar.ErrRedactionAnswer) {
		t.Fatal(err)
	}
	value := []byte("synthetic")
	if _, err := controller.List(); err != nil {
		t.Fatal(err)
	}
	if _, err := controller.Preview(value); err != nil {
		t.Fatal(err)
	}
	if _, err := controller.Redact(value); err != nil {
		t.Fatal(err)
	}
	if _, err := controller.Decide(`[{"entry_id":"0123456789","answer":"keep"}]`); err != nil {
		t.Fatal(err)
	}
	if _, err := controller.Drop("fixture"); err != nil {
		t.Fatal(err)
	}
	if shown, err := controller.Display(""); err != nil || shown != "" {
		t.Fatalf("no text is drawn as %q, %v", shown, err)
	}
	if shown, err := controller.Display("synthetic"); err != nil || shown != "a [REDACTED:redact:0a1b2c3d] line" {
		t.Fatalf("the text is drawn as %q, %v", shown, err)
	}
	calls := daemon.taken()
	if len(calls) != 6 || string(value) != "synthetic" {
		t.Fatal("wrong call count or caller's value overwritten")
	}
	for i, call := range calls {
		var params sidecar.RedactionsValueParams
		if json.Unmarshal(call.params, &params) != nil || params.Network != "the paired network" || call.confirmed != (i >= 2 && i != 5) {
			t.Fatalf("incorrect pairing or confirmation for %s", call.method)
		}
		if bytes.Equal(params.Value, value) != (i == 1 || i == 2 || i == 5) {
			t.Fatalf("wrong value ownership for %s", call.method)
		}
	}
}
