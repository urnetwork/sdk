//go:build !ios_extension && !js

package sdk

import (
	"crypto/sha256"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Reads the local preview manifest before and after the app's ring begins writing.
func TestSidecarSupportLocalLogsCarryPreviewManifest(t *testing.T) {
	world := newTestSidecarWorld(t)
	world.keyStore.setMode(testKeyStoreLocked)
	local := world.open(t)
	awaitTestSidecarState(t, local, sidecar.SidecarStateLocked, "")
	if local.supportLog == nil {
		t.Fatal("the local Sidecar opened without its support log")
	}
	support := local.Support()
	type preview struct {
		Format   string                           `json:"format"`
		Header   *sidecar.SupportLogBundleHeader  `json:"header"`
		Events   []*sidecar.SupportLogBundleEvent `json:"events"`
		Manifest *sidecar.SupportLogManifest      `json:"manifest"`
	}
	readPreview := func() preview {
		t.Helper()
		answer, err := support.Logs("")
		if err != nil {
			t.Fatal(err)
		}
		var got preview
		if err := json.Unmarshal([]byte(answer), &got); err != nil {
			t.Fatal(err)
		}
		if got.Format != sidecar.SupportLogBundleFormat || got.Header == nil || got.Events == nil {
			t.Fatalf("preview lost the local bundle document: %s", answer)
		}
		manifest := got.Manifest
		if manifest == nil || manifest.Events != len(got.Events) || manifest.Events != got.Header.Events ||
			manifest.First != got.Header.First || manifest.Last != got.Header.Last || manifest.ByteCount <= 0 ||
			len(manifest.Sha256) != sha256.Size {
			t.Fatalf("preview lacks the local bundle's manifest: %s", answer)
		}
		return got
	}
	empty := readPreview()
	if len(empty.Events) != 0 || empty.Header.First != 0 || empty.Header.Last != 0 {
		t.Fatalf("the deferred ring answered %d events over %d–%d", len(empty.Events), empty.Header.First, empty.Header.Last)
	}

	world.keyStore.setMode(testKeyStoreWorking)
	if err := local.Core().Unlock(nil); err != nil {
		t.Fatal(err)
	}
	awaitTestSupportLogWriting(t, local)
	const fixtureRelease = "99.88.77"
	local.supportLog.log.Event(sidecar.SupportLogCodeAppStarted, sidecar.SupportLogFieldRelease(fixtureRelease))
	populated := readPreview()
	if !slices.ContainsFunc(populated.Events, func(event *sidecar.SupportLogBundleEvent) bool {
		return event != nil && event.Component == "app" && event.Code == "started" && event.Fields["release"] == fixtureRelease
	}) {
		t.Fatal("the preview did not include the app event recorded after the ring began writing")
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
