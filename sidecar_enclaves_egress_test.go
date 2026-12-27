//go:build !ios_extension && !js

// The SDK must retain the exact proposed route and required warning.
package sdk

import (
	"context"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A synthetic device paired with the app.
type testEgressBackend struct {
	*testKeeperBackend
	missing    bool
	substitute bool
	// what a change comes to
	changeErr error
}

// The preview and action share the real wire types and no network resource.
func (self *testEgressBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if method == "enclave.resolve" {
		return self.testKeeperBackend.call(ctx, method, params, confirmed, result)
	}
	if method == "enclave.egress_status" {
		asked, ok := params.(*sidecarEnclaveEgressStatusParams)
		if !ok || asked.Network != self.network() || asked.EnclaveId != self.id || confirmed {
			return sidecar.ErrEnclaveSettingsConflict
		}
		*result.(*sidecar.EnclaveEgressStatus) = sidecar.EnclaveEgressStatus{
			EnclaveId: self.id, Name: "studio", Incarnation: 1, Chosen: sidecar.EnclaveEgressAuto, Held: &sidecar.EnclaveEgressReport{Mode: sidecar.EnclaveEgressAuto},
		}
		return nil
	}
	request, ok := params.(*sidecarEnclaveChoice[sidecar.EnclaveEgressReview])
	if !ok || request.Network != self.network() || request.EnclaveId != self.id || request.Choice != "direct" ||
		confirmed != (method == "enclave.egress") || confirmed != (request.Review != nil) {
		return sidecar.ErrEnclaveSettingsConflict
	}
	review := sidecar.EnclaveEgressReview{
		Target:    sidecar.EnclaveLifecycleTarget{EnclaveId: self.id, SidecarId: self.guest, Incarnation: 1},
		NetworkId: self.networkId, DeviceId: self.member, MemberId: self.member, Name: "studio", Choice: "direct",
		Current: sidecar.EnclaveEgressAuto, BridgeMode: sidecar.EnclaveEgressAuto, Mode: sidecar.EnclaveEgressDirect,
		Warning: "The provider can observe connection metadata.",
	}
	if self.missing {
		review.Warning = ""
	}
	if self.substitute {
		review.Mode = sidecar.EnclaveEgressNone
	}
	if confirmed {
		if *request.Review != review {
			return sidecar.ErrEnclaveSettingsConflict
		}
		if self.changeErr != nil {
			return self.changeErr
		}
		self.changes++
		return nil
	}
	if method != "enclave.egress_plan" {
		return sidecar.ErrEnclaveSettingsConflict
	}
	*result.(*sidecar.EnclaveEgressReview) = review
	return nil
}

// A substituted route or a suppressed disclosure invalidates the plan.
// Only one confirmation of one unchanged review may be filed.
func TestSidecarEnclavesEgressReview(t *testing.T) {
	_, parent := testKeeperController(t)
	backend := &testEgressBackend{testKeeperBackend: parent, missing: true}
	controller := newSidecarEnclaves(&sidecarComputeArgs{ctx: t.Context(), remote: backend})
	if _, err := controller.EgressPlan("studio", "direct"); err == nil {
		t.Fatal("accepted missing warning")
	}
	backend.missing, backend.substitute = false, true
	if _, err := controller.EgressPlan("studio", "direct"); err == nil || controller.Egress("studio", "direct") == nil {
		t.Fatal("accepted substituted mode")
	}
	backend.substitute = false
	plan, err := controller.EgressPlan("studio", "direct")
	if err != nil || !strings.Contains(plan, "metadata") || backend.changes != 0 {
		t.Fatal("plan", plan, err)
	}
	if err := controller.Egress("studio", "direct"); err != nil || controller.Egress("studio", "direct") == nil || backend.changes != 1 {
		t.Fatal("confirmed more than once", err, backend.changes)
	}
}
