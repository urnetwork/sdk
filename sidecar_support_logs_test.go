//go:build !ios_extension && !js

package sdk

import (
	"crypto/sha256"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Reads the local preview manifest while the support release switch is off.
func TestSidecarSupportLocalLogsCarryPreviewManifest(t *testing.T) {
	support := newTestSidecarWorld(t).open(t).Support()
	answer, err := support.Logs("")
	if err != nil {
		t.Fatal(err)
	}
	var preview struct {
		Format   string                           `json:"format"`
		Header   *sidecar.SupportLogBundleHeader  `json:"header"`
		Events   []*sidecar.SupportLogBundleEvent `json:"events"`
		Manifest *sidecar.SupportLogManifest      `json:"manifest"`
	}
	if err := json.Unmarshal([]byte(answer), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Format != sidecar.SupportLogBundleFormat || preview.Header == nil || len(preview.Events) == 0 {
		t.Fatalf("preview lost the local bundle document: %s", answer)
	}
	manifest := preview.Manifest
	if manifest == nil || manifest.Events != len(preview.Events) || manifest.Events != preview.Header.Events ||
		manifest.First != preview.Header.First || manifest.Last != preview.Header.Last || manifest.ByteCount <= 0 ||
		len(manifest.Sha256) != sha256.Size {
		t.Fatalf("preview lacks the local bundle's manifest: %s", answer)
	}
}

// The remote preview preserves the daemon's whole bundle and still reads a legacy document-only answer.
func TestSidecarSupportRemoteLogsCarryDaemonManifest(t *testing.T) {
	log, err := sidecar.OpenSupportLog(&sidecar.SupportLogArgs{
		Directory: t.TempDir(), Settings: sidecar.DefaultSupportSettings(), Deferred: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	log.Event(sidecar.SupportLogCodeDaemonStarted, sidecar.SupportLogFieldRelease(sidecar.Version), sidecar.SupportLogFieldAutoSpawned(false))
	bundle, err := log.Bundle(&sidecar.SupportLogBundleArgs{Host: &sidecar.SupportLogBundleHost{Version: sidecar.Version}})
	if err != nil {
		t.Fatal(err)
	}
	wantDocument, err := json.Marshal(bundle.Document)
	if err != nil {
		t.Fatal(err)
	}
	var wantFields map[string]json.RawMessage
	if err := json.Unmarshal(wantDocument, &wantFields); err != nil {
		t.Fatal(err)
	}
	wantManifest, err := json.Marshal(bundle.Manifest)
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name         string
		request      string
		params       string
		reply        any
		wantManifest string
	}{
		{
			name: "preview", params: `{"network":"the paired network"}`,
			reply:        &sidecarControlSupportLogsReply{Document: bundle.Document, Manifest: bundle.Manifest},
			wantManifest: string(wantManifest),
		},
		{
			name: "legacy preview", params: `{"network":"the paired network"}`,
			reply: map[string]any{"document": bundle.Document},
		},
		{
			name: "sent bundle", request: `{"sent":"abcd"}`, params: `{"network":"the paired network","sent":"abcd"}`,
			reply: &sidecarControlSupportLogsReply{Document: bundle.Document},
		},
	} {
		daemon := newTestSupportDaemon(map[string]any{"support.logs": test.reply})
		support := (&Sidecar{remote: daemon}).Support()
		answer, err := support.Logs(test.request)
		if err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(answer), &fields); err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		if got := string(fields["manifest"]); got != test.wantManifest {
			t.Fatalf("%s: manifest %q, want %q", test.name, got, test.wantManifest)
		}
		delete(fields, "manifest")
		if !reflect.DeepEqual(fields, wantFields) {
			t.Fatalf("%s: bundle document changed: %s", test.name, answer)
		}
		calls := daemon.taken()
		if len(calls) != 1 || calls[0].method != "support.logs" || calls[0].confirmed || string(calls[0].params) != test.params {
			t.Fatalf("%s: want one unconfirmed support.logs read with %s, got %+v", test.name, test.params, calls)
		}
	}
}
