//go:build !ios_extension && !js

// The paired device's keeper wire contract, entirely in memory.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A device that may become ineligible, change settings, or begin a second
// review while the first is being prepared.
type testKeeperBackend struct {
	*testEnclaveBackend
	networkId sidecar.Id
	version   uint64
	offline   bool
}

// Ensure the SDK only confirms the reviewed setting on the selected network.
func (self *testKeeperBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if method == "enclave.resolve" {
		request := &sidecarEnclaveResolve{}
		if err := json.Unmarshal(raw, request); err != nil || confirmed || request.Name != "studio" || request.Network != self.network() {
			return sidecar.ErrEnclaveNameMissing
		}
		result.(*sidecarEnclaveLaunchResult).EnclaveId = self.id.String()
		return nil
	}
	request := &sidecarEnclaveKeeper{}
	if err := json.Unmarshal(raw, request); err != nil {
		return err
	}
	if request.Network != self.network() || request.EnclaveId != self.id ||
		confirmed != (method == "enclave.keeper") || confirmed != (request.Review != nil) {
		return sidecar.ErrEnclaveSettingsConflict
	}
	review := &sidecar.EnclaveKeeperReview{
		Name: "studio", EnclaveId: self.id, NetworkId: self.networkId, MemberId: self.member, DeviceId: self.guest,
		Version: self.version, Role: "agents", Incarnation: 4, Current: self.guest.String(), Choice: request.Choice,
		Eligible: !self.offline || request.Choice == "off", Terms: "The keeper cannot undo a stop.",
		ReserveDefault: request.Choice != "off", CommitmentKnown: true, CommitmentNanoUsd: 50_000_000,
	}
	if !review.Eligible {
		review.Refusal = "Run `ur install-daemon`, then choose it again."
	}
	if confirmed {
		if *request.Review != *review || !review.Eligible {
			return sidecar.ErrEnclaveSettingsConflict
		}
		self.changes++
		return nil
	}
	if method != "enclave.keeper_plan" {
		return sidecar.ErrEnclaveSettingsConflict
	}
	if self.preview != nil {
		if err := self.preview(); err != nil {
			return err
		}
	}
	*result.(*sidecar.EnclaveKeeperReview) = *review
	return nil
}

// Construct the same SDK controller for each fixture.
func testKeeperController(t *testing.T) (*SidecarEnclaves, *testKeeperBackend) {
	t.Helper()
	_, parent := testEnclaveController(t)
	backend := &testKeeperBackend{testEnclaveBackend: parent, networkId: sidecar.NewId(), version: 1}
	return newSidecarEnclaves(&sidecarComputeArgs{ctx: t.Context(), remote: backend}), backend
}

// An assignment or withdrawal consumes the exact review once. The person
// must always see restart terms and current spending separately.
func TestSidecarEnclavesKeeperPlanRequired(t *testing.T) {
	controller, backend := testKeeperController(t)
	for _, choice := range []string{sidecar.NewId().String(), "off"} {
		if err := controller.Keeper("studio", choice); err == nil {
			t.Fatal("confirmed before preview")
		}
		text, err := controller.KeeperPlan("studio", choice)
		review := &sidecar.EnclaveKeeperReview{}
		if err != nil || json.Unmarshal([]byte(text), review) != nil || review.Choice != choice || !review.Eligible ||
			review.Terms == "" || review.ReserveDefault != (choice != "off") || !review.CommitmentKnown || review.CommitmentNanoUsd != 50_000_000 {
			t.Fatal("review", text, err)
		}
		if err := controller.Keeper("studio", choice); err != nil {
			t.Fatal("confirm", err)
		}
		if err := controller.Keeper("studio", choice); err == nil {
			t.Fatal("confirmed twice")
		}
	}
	if backend.changes != 2 {
		t.Fatal("unexpected writes", backend.changes)
	}
}

// Disabled, stale, failed and overlapping plans have no effect.
func TestSidecarEnclavesKeeperInvalidatesOldReview(t *testing.T) {
	controller, backend := testKeeperController(t)
	device := sidecar.NewId().String()
	backend.offline = true
	// the app gets what to do about the device, and nothing to confirm
	if text, err := controller.KeeperPlan("studio", device); err != nil || controller.Keeper("studio", device) == nil ||
		!strings.Contains(text, "\"refusal\":\"Run `ur install-daemon`, then choose it again.\"") {
		t.Fatal("offline appointment", err)
	}
	if _, err := controller.KeeperPlan("studio", "off"); err != nil {
		t.Fatal(err)
	}
	if _, err := controller.KeeperPlan("studio", ""); err == nil || controller.Keeper("studio", "off") == nil {
		t.Fatal("empty input kept an old approval")
	}
	if _, err := controller.KeeperPlan("studio", "off"); err != nil {
		t.Fatal(err)
	}
	backend.version++
	if err := controller.Keeper("studio", "off"); err == nil {
		t.Fatal("accepted changed settings")
	}
	backend.preview = func() error {
		if _, err := controller.KeeperPlan("studio", "off"); !errors.Is(err, sidecar.ErrEnclaveSettingsConflict) {
			t.Fatal("overlap", err)
		}
		return nil
	}
	if _, err := controller.KeeperPlan("studio", "off"); err == nil || controller.Keeper("studio", "off") == nil || backend.changes != 0 {
		t.Fatal("stale or overlapping approval", err, backend.changes)
	}
}
