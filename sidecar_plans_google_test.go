//go:build !ios_extension && !js

// The managed-plan machine and the user's code travel in two separate
// confirmed control calls. No other plan receives the answer.
package sdk

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// T61's one recorded relay presentation.
type testGooglePlanPresentation struct {
	payload string
}

// Receive the content shown to the person.
func (self *testGooglePlanPresentation) PlanMachine(raw string) { self.payload = raw }

// Answer the same machine through the bound SDK surface.
func TestPlansGoogleSignInRelay(t *testing.T) {
	host := sidecar.NewId().String()
	page := &sidecar.GooglePlanChallenge{Host: host, Url: "https://accounts.google.com/fixture", NeedsCode: true}
	daemon := newTestModelsDaemon(map[string][]any{sidecar.DaemonMethodPlanConnect: {page, &sidecar.GooglePlanChallenge{Host: host}}, sidecar.DaemonMethodPlanDisconnect: {&sidecar.GooglePlanChallenge{Host: host}}})
	plans := (&Sidecar{remote: daemon}).Plans()
	t.Cleanup(plans.close)
	listener := &testGooglePlanPresentation{}
	sub := plans.AddMachineListener(listener)
	defer sub.Close()
	if err := plans.Connect(sidecar.PlanIdGoogle, host); err != nil {
		t.Fatal(err)
	}
	var question sidecar.GooglePlanChallenge
	if json.Unmarshal([]byte(listener.payload), &question) != nil || question != *page {
		t.Fatal("unexpected challenge")
	}
	if err := plans.SendCode(sidecar.PlanIdGrok, host, "answer"); !errors.Is(err, sidecar.ErrPlanSigninRefused) {
		t.Fatal("sent answer to another plan")
	}
	if err := plans.SendCode(sidecar.PlanIdGoogle, host, "answer"); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken(sidecar.DaemonMethodPlanConnect)
	if len(calls) != 2 || !calls[0].confirmed || !calls[1].confirmed {
		t.Fatal("missing human confirmation")
	}
	for index, call := range calls {
		var request sidecar.DaemonPlanParams
		if json.Unmarshal(call.params, &request) != nil || request.Id != sidecar.PlanIdGoogle || request.Host != host || (index == 1) != (request.Code == "answer") {
			t.Fatal("wrong machine or code")
		}
	}
	if err := plans.DisconnectMachine(sidecar.PlanIdGoogle, host); err != nil {
		t.Fatal(err)
	}
	if err := plans.SetGateway(sidecar.PlanIdGoogle, "codex", true); !errors.Is(err, sidecar.ErrGooglePlanGateway) {
		t.Fatal("Google reached the gateway")
	}
}

// A presentation for a different machine and a label in place of the
// authenticated machine id must fail before any code can be answered.
func TestPlansGoogleMachineIdentity(t *testing.T) {
	host := sidecar.NewId().String()
	other := &sidecar.GooglePlanChallenge{Host: sidecar.NewId().String(), Url: "https://accounts.google.com/fixture", NeedsCode: true}
	daemon := newTestModelsDaemon(map[string][]any{sidecar.DaemonMethodPlanConnect: {other}})
	plans := (&Sidecar{remote: daemon}).Plans()
	t.Cleanup(plans.close)
	for _, name := range []string{"laptop", host} {
		if err := plans.Connect(sidecar.PlanIdGoogle, name); !errors.Is(err, sidecar.ErrPlanSigninRefused) {
			t.Fatal("challenge not bound to machine")
		}
	}
	if len(daemon.taken(sidecar.DaemonMethodPlanConnect)) != 1 {
		t.Fatal("display label reached the daemon")
	}
}

// Discovery carries no relay code. Setup and changing sandbox settings
// are independent confirmed methods scoped to the selected machine.
func TestPlansGoogleMachineControls(t *testing.T) {
	host := sidecar.NewId().String()
	row := &sidecar.GooglePlanMachineView{MachineId: host, ManagedHost: "office", Enclave: true, Incarnation: sidecar.NewId().String(),
		State: "not_found", CanSetup: true, SandboxEnabled: true}
	ok := &sidecar.GooglePlanChallenge{Host: host}
	daemon := newTestModelsDaemon(map[string][]any{
		sidecar.DaemonMethodPlanMachines: {[]*sidecar.GooglePlanMachineView{row}},
		sidecar.DaemonMethodPlanSetup:    {ok},
		sidecar.DaemonMethodPlanSandbox:  {ok},
	})
	plans := (&Sidecar{remote: daemon}).Plans()
	t.Cleanup(plans.close)
	raw, err := plans.Machines()
	var rows []*sidecar.GooglePlanMachineView
	if err != nil || json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 || *rows[0] != *row {
		t.Fatal("lost machine state", err)
	}
	if err := plans.SetupMachine(sidecar.PlanIdGoogle, host); err != nil {
		t.Fatal(err)
	}
	if err := plans.SetMachineSandbox(sidecar.PlanIdGoogle, host, false); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{sidecar.DaemonMethodPlanSetup, sidecar.DaemonMethodPlanSandbox} {
		calls := daemon.taken(method)
		var args sidecar.DaemonPlanParams
		if len(calls) != 1 || !calls[0].confirmed || json.Unmarshal(calls[0].params, &args) != nil || args.Host != host ||
			(method == sidecar.DaemonMethodPlanSandbox) != (args.SandboxEnabled != nil) || args.SandboxEnabled != nil && *args.SandboxEnabled {
			t.Fatal("wrong machine control")
		}
	}
}

// The app over a daemon gives the daemon's own reason for refusing a machine's connection, setup or list, or the list
// of the plans. Words the daemon does not own never reach the screen.
func TestPlansGoogleRefusalKeepsItsReason(t *testing.T) {
	host := sidecar.NewId().String()
	for _, c := range []struct {
		message string
		want    error
	}{
		{message: sidecar.ErrPlanSigninDark.Error(), want: sidecar.ErrPlanSigninDark},
		{message: sidecar.ErrGooglePlanVersion.Error(), want: sidecar.ErrGooglePlanVersion},
		{message: sidecar.ErrGooglePlanRestart.Error(), want: sidecar.ErrGooglePlanRestart},
		{message: "a provider text containing a credential", want: sidecar.ErrPlanSigninRefused},
	} {
		refusal := &sidecarControlError{Message: c.message}
		plans := (&Sidecar{remote: newTestModelsDaemon(map[string][]any{
			sidecar.DaemonMethodPlanConnect: {refusal}, sidecar.DaemonMethodPlanSetup: {refusal}, sidecar.DaemonMethodPlanMachines: {refusal},
			sidecar.DaemonMethodPlanList: {refusal},
		})}).Plans()
		t.Cleanup(plans.close)
		_, listed := plans.Machines()
		_, plansListed := plans.List()
		for action, err := range map[string]error{
			"Connect": plans.Connect(sidecar.PlanIdGoogle, host), "SetupMachine": plans.SetupMachine(sidecar.PlanIdGoogle, host), "Machines": listed,
			"List": plansListed,
		} {
			if err != c.want {
				t.Errorf("%s reads the daemon's %q as %v, want %v", action, c.message, err, c.want)
			}
		}
	}
}
