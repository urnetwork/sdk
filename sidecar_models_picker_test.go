//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/picker"
)

// The host's own model is first even when the app runs on a different device.
// Only the explicit confirmed settings write carries a choice back to that host.
func TestModelsPicker(t *testing.T) {
	listing := testModelsListing()
	var err error
	listing.Picker, err = sidecar.BuildInferPicker(listing, nil, picker.Files, false, "")
	if err != nil {
		t.Fatal(err)
	}
	daemon := newTestModelsDaemon(map[string][]any{sidecarControlMethodModelsList: {listing}})
	models := testModelsRemote(t, daemon)
	data, err := models.Picker("files", false)
	if err != nil {
		t.Fatal(err)
	}
	var view sidecar.InferPicker
	if err := json.Unmarshal([]byte(data), &view); err != nil || len(view.Rows) == 0 || !view.Rows[0].Own || !view.Rows[0].Local || !view.Rows[0].Free || view.Task != picker.Files {
		t.Fatalf("picker %s, %v", data, err)
	}
	if _, err := models.Picker("guess", false); err == nil {
		t.Fatal("unknown task accepted")
	}
	if err := models.SetPick("chat", "a+review:b", true); err == nil {
		t.Fatal("chat pair accepted")
	}
	if err := models.ResetPicks(false); !errors.Is(err, sidecar.ErrHarnessPersonOnly) {
		t.Fatalf("unconfirmed reset %v", err)
	}
	if err := models.SetPick("files", view.Rows[0].Id, false); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken(sidecarControlMethodModelsSet)
	var request sidecarControlModelsSetParams
	if len(calls) != 1 || !calls[0].confirmed || json.Unmarshal(calls[0].params, &request) != nil ||
		request.Picks["files"] != view.Rows[0].Id || len(request.Picks) != 1 {
		t.Fatalf("unexpected settings writes %+v", calls)
	}
}
