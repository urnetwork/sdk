//go:build !ios_extension && !js

// The mobile listener forwards the structured wait envelope without exposing tool arguments.
package sdk

import (
	"encoding/json"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The listener sees both phases under the same run, call and wait id.
func TestSidecarHarnessWaitListener(t *testing.T) {
	world := newSidecarHarnessTestWorld(t, nil, true)
	listener := newSidecarHarnessTestListener()
	sub := world.view.AddListener(listener)
	defer sub.Close()
	name, err := world.view.NewAgent(`{"model":"` + sidecarHarnessTestModel + `"}`)
	if err != nil {
		t.Fatal(err)
	}
	agentId, err := sidecar.ParseId(name)
	if err != nil {
		t.Fatal(err)
	}
	runId := mustSidecarHarnessRun(t, world, name)
	wait := &sidecar.HarnessWait{Row: "K-19", Cause: sidecar.HarnessWaitKey, Holds: sidecar.HarnessWaitHoldsCall,
		RunId: runId, AgentId: agentId, CallId: "read-notes", On: "the preceding edit"}
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- world.harness.Wait(t.Context(), wait, ready, nil) }()
	var id uint64
	for _, phase := range []string{sidecar.HarnessWaitPhaseStart, sidecar.HarnessWaitPhaseEnd} {
		events, raws := listener.until(t, sidecar.HarnessEventWait)
		var event struct {
			Wait sidecar.HarnessWaitRecord `json:"wait"`
		}
		if err := json.Unmarshal([]byte(raws[len(raws)-1]), &event); err != nil {
			t.Fatal(err)
		}
		record := event.Wait
		if record.Id == 0 || record.RunId != runId || events[len(events)-1].Agent != name || record.Phase != phase ||
			record.Row != wait.Row || record.Cause != wait.Cause || record.On != wait.On || record.Holds != wait.Holds || record.CallId != wait.CallId {
			t.Fatalf("listener wait %+v", record)
		}
		if phase == sidecar.HarnessWaitPhaseStart {
			id = record.Id
			close(ready)
		} else if record.Id != id || record.Ended != sidecar.HarnessWaitDone {
			t.Fatalf("completion %+v", record)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
