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
