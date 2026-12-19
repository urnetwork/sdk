//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

// Every mutation uses a Confirm method on the paired network.
package sdk

import (
	"encoding/json"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A desktop requires its current plan and harness warning. The phone and
// a caller reusing an earlier warning cannot silently turn on access.
func TestPlansGatewayConfirmation(t *testing.T) {
	daemon := newTestModelsDaemon(map[string][]any{sidecar.DaemonMethodPlanGateway: {struct{}{}}, sidecar.DaemonMethodPlanDisconnect: {struct{}{}}})
	plans := (&Sidecar{remote: daemon}).Plans()
	t.Cleanup(plans.close)
	if plans.SetGateway("chatgpt", "codex", true) == nil {
		t.Fatal("no warning")
	}
	warning := plans.GatewayWarning("chatgpt", "codex")
	if err := plans.SetGateway("chatgpt", "codex", true); err != nil {
		t.Fatal(err)
	}
	if plans.SetGateway("chatgpt", "codex", true) == nil {
		t.Fatal("used twice")
	}
	if err := plans.Disconnect("chatgpt"); err != nil {
		t.Fatal(err)
	}
	var params sidecar.DaemonPlanGatewayParams
	calls := daemon.taken(sidecar.DaemonMethodPlanGateway)
	if len(calls) != 1 || !calls[0].confirmed || json.Unmarshal(calls[0].params, &params) != nil || params.Warning != warning || !params.On || params.Network != daemon.network() {
		t.Fatalf("calls %v", calls)
	}
	for _, method := range sidecar.DaemonPlanMethods() {
		if !method.Network || method.Confirm != (method.Name != sidecar.DaemonMethodPlanList) {
			t.Fatalf("method %v", method)
		}
	}
}
