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

// A person whose desktop runs its own daemon reads the same reason as one whose app holds the login: a company that
// does not let the plan in is not an ended login. Words the daemon does not own never reach the screen.
func TestPlansDaemonRefusalKeepsItsReason(t *testing.T) {
	for _, c := range []struct {
		message string
		want    error
	}{
		{message: sidecar.ErrPlanNotEligible.Error(), want: sidecar.ErrPlanNotEligible},
		{message: sidecar.ErrPlanSigninUnanswered.Error(), want: sidecar.ErrPlanSigninUnanswered},
		{message: sidecar.ErrPlanCompanyRefused.Error(), want: sidecar.ErrPlanCompanyRefused},
		{message: "a provider text containing a credential", want: sidecar.ErrPlanSigninRefused},
	} {
		daemon := newTestModelsDaemon(map[string][]any{sidecar.DaemonMethodPlanDisconnect: {&sidecarControlError{Message: c.message}}})
		plans := (&Sidecar{remote: daemon}).Plans()
		t.Cleanup(plans.close)
		if err := plans.Disconnect("grok"); err != c.want {
			t.Fatalf("the daemon's %q reads as %v, want %v", c.message, err, c.want)
		}
	}
}

// A login that is gone from the device is a change that everyone who shows the plans hears of, though its company could
// not be told. A refusal changed nothing.
func TestPlansChangeIsHeardWhenTheCompanyWasNotTold(t *testing.T) {
	for message, changes := range map[string]int{
		sidecar.ErrPlanNotRevoked.Error():   1,
		sidecar.ErrPlanNotConnected.Error(): 0,
	} {
		daemon := newTestModelsDaemon(map[string][]any{sidecar.DaemonMethodPlanDisconnect: {&sidecarControlError{Message: message}}})
		plans := (&Sidecar{remote: daemon}).Plans()
		t.Cleanup(plans.close)
		heard := &testPlanChanges{}
		defer plans.AddListener(heard).Close()
		if err := plans.Disconnect("chatgpt"); err == nil || err.Error() != message || heard.changes != changes {
			t.Errorf("%q: answered %v, heard %d changes, want %d", message, err, heard.changes, changes)
		}
	}
}
