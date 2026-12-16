// POST captures follow exact publications, even when the installed callable or owner repeats.
package sdk

import (
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

func testingNextHttpPostInstallation(t *testing.T, api *Api, previous apiHttpPostInstallation, label string) apiHttpPostInstallation {
	t.Helper()
	api.mutex.Lock()
	defer api.mutex.Unlock()
	current := api.captureHttpPostInstallationWithLock()
	if current.generation != previous.generation+1 || !api.httpPostInstallationCurrentWithLock(current) || api.httpPostInstallationCurrentWithLock(previous) {
		t.Fatalf("%s did not supersede the capture with exactly one publication", label)
	}
	return current
}

func TestHttpPostInstallationAdvancesOnEverySetter(t *testing.T) {
	api := &Api{clientStrategy: new(connect.ClientStrategy)}
	first := func(context.Context, string, []byte, string) ([]byte, error) { return []byte("first"), nil }
	second := func(context.Context, string, []byte, string) ([]byte, error) { return []byte("second"), nil }
	initial := api.captureHttpPostInstallation()
	if initial.generation != 0 || !initial.origin.builtIn || initial.origin.strategy != api.clientStrategy {
		t.Fatal("the initial capture did not identify the API's default")
	}
	api.setHttpPostRaw(first)
	captured := testingNextHttpPostInstallation(t, api, initial, "first setter")
	current := captured
	for _, step := range []struct {
		label string
		raw   connect.HttpPostRawFunction
	}{
		{label: "same callable", raw: first},
		{label: "different unowned callable", raw: second},
		{label: "reset to default"},
		{label: "repeated default reset"},
	} {
		api.setHttpPostRaw(step.raw)
		current = testingNextHttpPostInstallation(t, api, current, step.label)
		if current.owner != nil || current.origin.builtIn != (step.raw == nil) {
			t.Fatalf("%s incorrectly classified the installed transport", step.label)
		}
		if step.raw != nil {
			want, _ := step.raw(t.Context(), "", nil, "")
			got, err := api.transportHttpPostRaw()(t.Context(), "", nil, "")
			if err != nil || string(got) != string(want) {
				t.Fatalf("%s changed ordinary POST routing", step.label)
			}
		}
	}
	if captured.origin.builtIn {
		t.Fatal("an opaque callable was marked as built-in")
	}
	if got, err := captured.raw(t.Context(), "", nil, ""); err != nil || string(got) != "first" {
		t.Fatal("the captured callable changed after replacement")
	}
}

func TestHttpPostInstallationRetiresOnlyTheCurrentRemoteOwner(t *testing.T) {
	api := newApi(t.Context(), new(connect.ClientStrategy), "https://api.example")
	t.Cleanup(api.Close)
	current := api.captureHttpPostInstallation()
	var owners []*deviceAuthPublicationGate
	for range 2 {
		owner := newDeviceAuthPublicationGate()
		owners = append(owners, owner)
		prepared, err := api.prepareDeviceAuth(nil, "", nil, time.Time{}, owner)
		if err != nil {
			t.Fatal(err)
		}
		if err := api.installDeviceRemote(prepared, owner, nil, nil, nil, connect.DefaultLogger()); err != nil {
			t.Fatal(err)
		}
		current = testingNextHttpPostInstallation(t, api, current, "remote install")
		if current.owner != owner || current.origin.builtIn || current.raw == nil {
			t.Fatal("nil remote callable did not keep its opaque owner and legacy fallback")
		}
	}
	child := api.newSession(t.Context())
	t.Cleanup(child.Close)
	if copied := child.captureHttpPostInstallation(); copied.owner != nil || copied.origin.builtIn || copied.raw == nil {
		t.Fatal("session copy exposed a remote fallback as built-in")
	}

	api.closeDeviceOwner(owners[0])
	api.mutex.Lock()
	stillCurrent := api.httpPostInstallationCurrentWithLock(current)
	api.mutex.Unlock()
	if !stillCurrent {
		t.Fatal("a superseded owner retired the replacement POST binding")
	}
	api.closeDeviceOwner(owners[1])
	retired := testingNextHttpPostInstallation(t, api, current, "remote retirement")
	if retired.owner != nil || !retired.origin.builtIn || retired.origin.strategy != api.clientStrategy {
		t.Fatal("remote retirement did not restore the API's default")
	}
}

func TestHttpPostInstallationAdvancesOnPairedReset(t *testing.T) {
	fixture := testingPairedAuthSpace(t)
	fixture.seedDistinctLogin(t)
	fixture.startRemote(t)
	current := fixture.api.captureHttpPostInstallation()
	if current.owner == nil || current.origin.builtIn {
		t.Fatal("remote constructor did not install an owned POST binding")
	}
	result, err := fixture.networkSpace.ResetLocalStateIfCurrent(testingPairedAuthSnapshot(t, fixture))
	if err != nil || result == nil || !result.GetReset() {
		t.Fatal("paired reset did not retire its owner")
	}
	reset := testingNextHttpPostInstallation(t, fixture.api, current, "paired reset")
	if reset.owner != nil || !reset.origin.builtIn || reset.origin.strategy != fixture.api.clientStrategy {
		t.Fatal("paired reset did not restore the API's default")
	}
}

func TestHttpPostInstallationPreservesSessionDefaultOrigin(t *testing.T) {
	api := newApi(t.Context(), new(connect.ClientStrategy), "https://api.example")
	t.Cleanup(api.Close)
	api.setHttpPostRaw(nil)
	parent := api.captureHttpPostInstallation()
	strategy := new(connect.ClientStrategy)
	child := api.newSessionWithStrategy(t.Context(), strategy)
	t.Cleanup(child.Close)
	child.mutex.Lock()
	inherited := child.captureHttpPostInstallationWithLock()
	parentMatches := child.httpPostInstallationCurrentWithLock(parent)
	child.mutex.Unlock()
	if parentMatches || inherited.generation != parent.generation || inherited.owner != nil ||
		!inherited.origin.builtIn || inherited.origin.strategy != api.clientStrategy {
		t.Fatal("session did not keep the source strategy in an independent publication")
	}
	child.setHttpPostRaw(nil)
	reset := testingNextHttpPostInstallation(t, child, inherited, "session reset")
	if !reset.origin.builtIn || reset.origin.strategy != strategy {
		t.Fatal("explicit session reset did not select its own default strategy")
	}
	child.setHttpPostRaw(inherited.raw)
	opaque := testingNextHttpPostInstallation(t, child, reset, "opaque setter")
	if opaque.origin.builtIn {
		t.Fatal("an opaque setter copied provenance from a callable")
	}
}
