//go:build !ios_extension && !js

// A paired app must return the refs of one current, displayed inventory.
package sdk

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The selected network's held history, without any approval text.
type testReleaseBackend struct {
	*testKeeperBackend
	versionHeld sidecar.HarnessHeldVersion
}

// A held file of one verified run, which a person can review.
func testHeldVersion() sidecar.HarnessHeldVersion {
	held := sidecar.HarnessHeldVersion{
		HarnessHoldVersion: sidecar.HarnessHoldVersion{RepoId: sidecar.NewId(), Path: "draft.md", Version: 3},
		PushId:             sidecar.NewId(), WriterId: sidecar.NewId(), AgentId: sidecar.NewId(), RunId: sidecar.NewId(),
		Attributed: true, ProvenanceKnown: true, Tainted: true,
	}
	held.Ref = held.HarnessHoldVersion.Ref()
	return held
}

// The synthetic device refuses any request other than a read followed
// by a confirmed filing of this exact ref.
func (self *testReleaseBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if method == "enclave.resolve" {
		return self.testKeeperBackend.call(ctx, method, params, confirmed, result)
	}
	request, ok := params.(*sidecarEnclaveRelease)
	if !ok || request.Network != self.network() || request.EnclaveId != self.id || confirmed != (request.List != nil) {
		return sidecar.ErrEnclaveSettingsConflict
	}
	if method == "enclave.held" && !confirmed && len(request.Refs) == 0 {
		held := self.versionHeld
		*result.(*sidecar.HarnessReleaseList) = sidecar.HarnessReleaseList{Name: "studio", EnclaveId: self.id, GuestId: self.guest,
			Incarnation: 1, Version: self.version, Egress: "auto", Held: []*sidecar.HarnessHeldVersion{&held}}
		return nil
	}
	if method != "enclave.release" || !confirmed || !request.List.Matches("studio", self.id) || request.List.Version != self.version ||
		!slices.Equal(request.Refs, []string{self.versionHeld.Ref}) {
		return sidecar.ErrEnclaveSettingsConflict
	}
	self.changes++
	return nil
}

// A failed confirmation also consumes its review. A changed inventory
// cannot replace the one the person was reading.
func TestSidecarEnclavesReleaseExplicitRefs(t *testing.T) {
	_, parent := testKeeperController(t)
	backend := &testReleaseBackend{testKeeperBackend: parent, versionHeld: testHeldVersion()}
	ref := backend.versionHeld.Ref
	good, err := json.Marshal([]string{ref})
	if err != nil {
		t.Fatal(err)
	}
	controller := newSidecarEnclaves(&sidecarComputeArgs{ctx: t.Context(), remote: backend})
	for _, refs := range []string{"null", "[]", "{}", `["unknown"]`, `["` + ref + `","` + ref + `"]`} {
		if _, err := controller.Held("studio"); err != nil {
			t.Fatal(err)
		}
		if controller.Release("studio", refs) == nil || controller.Release("studio", string(good)) == nil || backend.changes != 0 {
			t.Fatal("filed without a current review", refs)
		}
	}
	if _, err := controller.Held("studio"); err != nil {
		t.Fatal(err)
	}
	backend.version++
	if _, err := controller.Held("studio"); err == nil || controller.Release("studio", string(good)) == nil {
		t.Fatal("replaced a live review")
	}
	list, err := controller.Held("studio")
	if err != nil || !strings.Contains(list, ref) {
		t.Fatal(list, err)
	}
	if err := controller.Release("studio", string(good)); err != nil {
		t.Fatal(err)
	}
	if controller.Release("studio", string(good)) == nil || backend.changes != 1 {
		t.Fatal("reused a confirmation")
	}
}
