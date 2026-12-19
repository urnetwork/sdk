//go:build !ios_extension && !js

// A device switch while reviewing picks must invalidate the earlier recommendations.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The host's own model is first even when the app runs on a different device.
// Only the explicit confirmed settings write carries a choice back to that host.
func TestModelsPicker(t *testing.T) {
	listing := testModelsListing()
	var err error
	listing.Picker, err = sidecar.BuildInferPicker(listing, nil, sidecar.PickerFiles, false, "")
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
	if err := json.Unmarshal([]byte(data), &view); err != nil || len(view.Rows) == 0 || !view.Rows[0].Own || !view.Rows[0].Local || !view.Rows[0].Free || view.Task != sidecar.PickerFiles {
		t.Fatalf("picker %s, %v", data, err)
	}
	if _, err := models.Picker("guess", false); err == nil {
		t.Fatal("unknown task accepted")
	}
	if err := models.SetPick("files", "a+review:b", true); err == nil {
		t.Fatal("a removed role was sent to the host")
	}
	if err := models.SetPick("chat", "a+mentor:b", true); err == nil {
		t.Fatal("chat pair accepted")
	}
	if err := models.ResetPicks("", false); !errors.Is(err, sidecar.ErrHarnessPersonOnly) {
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

// The same paired network can reconnect during a read. Its old answer
// must never become one of a later connection's saved task choices.
type pickerRebound struct {
	*testModelsDaemon
	version int64
}

// Identify the host originally reviewed by this device.
func (self *pickerRebound) generation() int64 { return self.version }

// Simulate the active host changing while the request is in flight.
func (self *pickerRebound) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.version++
	return self.testModelsDaemon.call(ctx, method, params, confirmed, result)
}

// Seven host-provided choices become one confirmed write. A host change in
// the middle invalidates every row and sends no partially rebuilt key.
func TestModelsPickerReset(t *testing.T) {
	reviewed := map[string]string{}
	script := []any{}
	for _, task := range sidecar.PickerTasks() {
		listing := testModelsListing()
		view, err := sidecar.BuildInferPicker(listing, nil, task, false, "")
		if err != nil {
			t.Fatal(err)
		}
		reviewed[string(task)] = ""
		if task != sidecar.PickerOps {
			reviewed[string(task)] = view.Rows[0].Id
			view.Recommendations = []string{view.Rows[0].Id}
			view.Rows[0].Tag.Recommended = true
		}
		listing.Picker = view
		script = append(script, listing)
	}
	daemon := newTestModelsDaemon(map[string][]any{sidecarControlMethodModelsList: script})
	models := testModelsRemote(t, daemon)
	snapshot := func() string {
		data, err := json.Marshal(reviewed)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if err := models.ResetPicks("{}", true); err == nil {
		t.Fatal("reset accepted a partial review")
	}
	if err := models.ResetPicks(snapshot(), true); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken(sidecarControlMethodModelsSet)
	var sent sidecarControlModelsSetParams
	if len(calls) != 1 || !calls[0].confirmed || json.Unmarshal(calls[0].params, &sent) != nil || sent.Network != daemon.network() || sent.InferModelsChange == nil || len(sent.Picks) != len(sidecar.PickerTasks()) || sent.Picks["ops"] != "" || sent.Picks["files"] != "local-gemma-4-e2b-off" {
		t.Fatalf("wrong reset %+v", calls)
	}
	changed := &pickerRebound{testModelsDaemon: newTestModelsDaemon(map[string][]any{sidecarControlMethodModelsList: script})}
	other := newSidecarModels(&sidecarComputeArgs{remote: changed})
	t.Cleanup(other.close)
	if err := other.ResetPicks(snapshot(), true); err == nil || len(changed.taken(sidecarControlMethodModelsSet)) != 0 {
		t.Fatal("reset crossed a host reconnection")
	}
	revised := newTestModelsDaemon(map[string][]any{sidecarControlMethodModelsList: script})
	fresh := testModelsRemote(t, revised)
	reviewed["files"] = "earlier-worker"
	if err := fresh.ResetPicks(snapshot(), true); err == nil || len(revised.taken(sidecarControlMethodModelsSet)) != 0 {
		t.Fatal("a revised choice replaced a reviewed one")
	}
}
