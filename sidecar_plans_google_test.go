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
	page := &sidecar.GooglePlanChallenge{Host: "laptop", Url: "https://accounts.google.com/fixture", NeedsCode: true}
	daemon := newTestModelsDaemon(map[string][]any{sidecar.DaemonMethodPlanConnect: {page, &sidecar.GooglePlanChallenge{}}, sidecar.DaemonMethodPlanDisconnect: {&sidecar.GooglePlanChallenge{}}})
	plans := (&Sidecar{remote: daemon}).Plans()
	t.Cleanup(plans.close)
	listener := &testGooglePlanPresentation{}
	sub := plans.AddMachineListener(listener)
	defer sub.Close()
	if err := plans.Connect(sidecar.PlanIdGoogle, "laptop"); err != nil {
		t.Fatal(err)
	}
	var question sidecar.GooglePlanChallenge
	if json.Unmarshal([]byte(listener.payload), &question) != nil || question != *page {
		t.Fatal("unexpected challenge")
	}
	if err := plans.SendCode(sidecar.PlanIdGrok, "laptop", "answer"); !errors.Is(err, sidecar.ErrPlanSigninRefused) {
		t.Fatal("sent answer to another plan")
	}
	if err := plans.SendCode(sidecar.PlanIdGoogle, "laptop", "answer"); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken(sidecar.DaemonMethodPlanConnect)
	if len(calls) != 2 || !calls[0].confirmed || !calls[1].confirmed {
		t.Fatal("missing human confirmation")
	}
	for index, call := range calls {
		var request sidecar.DaemonPlanParams
		if json.Unmarshal(call.params, &request) != nil || request.Id != sidecar.PlanIdGoogle || request.Host != "laptop" || (index == 1) != (request.Code == "answer") {
			t.Fatal("wrong machine or code")
		}
	}
	if err := plans.DisconnectMachine(sidecar.PlanIdGoogle, "laptop"); err != nil {
		t.Fatal(err)
	}
	if err := plans.SetGateway(sidecar.PlanIdGoogle, "codex", true); !errors.Is(err, sidecar.ErrGooglePlanGateway) {
		t.Fatal("Google reached the gateway")
	}
}
