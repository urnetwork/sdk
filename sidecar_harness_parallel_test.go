//go:build !ios_extension && !js && !sidecar_http

// The SDK's person view keeps the usage counters and open wait cards.
package sdk

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Read a wait while the operation is live. Its elapsed time comes from the
// injected clock, and the same cause total reaches the next usage listener.
func TestSidecarHarnessParallelRunState(t *testing.T) {
	clock := &sidecarHarnessTestClock{now: time.Date(2026, time.November, 26, 12, 0, 0, 0, time.UTC)}
	world := newSidecarHarnessTestWorld(t, &sidecar.HarnessArgs{Clock: clock}, true)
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
	run := mustSidecarHarnessRun(t, world, name)
	wait := &sidecar.HarnessWait{Row: "K-19", Cause: sidecar.HarnessWaitKey, Holds: sidecar.HarnessWaitHoldsCall,
		RunId: run, AgentId: agentId, CallId: "notes", On: "the preceding edit"}
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- world.harness.Wait(t.Context(), wait, ready, nil) }()
	listener.until(t, sidecar.HarnessEventWait)
	world.clock.advance(time.Minute)
	read := func() *sidecar.HarnessRunActivity {
		t.Helper()
		raw, err := world.view.Agents()
		var states []*sidecarHarnessAgentState
		if err != nil || json.Unmarshal([]byte(raw), &states) != nil || len(states) != 1 || states[0].RunActivity == nil {
			t.Fatalf("state %s, %v", raw, err)
		}
		return states[0].RunActivity
	}
	active := read()
	if active.Activity == nil || active.Activity.Busy != sidecar.AgentStateWaiting || len(active.Activity.Waits) != 1 ||
		active.Activity.Waits[0].DurationMs != 60000 || active.Activity.Waits[0].CallId != "notes" {
		t.Fatalf("activity %+v", active.Activity)
	}
	close(ready)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	world.router.script(sidecarHarnessTestText("Checked."))
	if err := world.view.Prompt(name, "Check the notes"); err != nil {
		t.Fatal(err)
	}
	_, raws := listener.until(t, sidecar.HarnessEventUsage)
	var event struct {
		Parallel json.RawMessage `json:"parallel"`
	}
	if err := json.Unmarshal([]byte(raws[len(raws)-1]), &event); err != nil {
		t.Fatal(err)
	}
	const golden = `{"wallMs":0,"workMs":0,"toolMs":0,"waits":{"key":60000},"parallel":0,"toolShare":0}`
	if string(event.Parallel) != golden {
		t.Fatalf("usage %s", event.Parallel)
	}
	after := read()
	if len(after.Activity.Waits) != 0 || after.Parallel == nil || after.Parallel.Waits[sidecar.HarnessWaitKey] != 60000 {
		t.Fatalf("settled %+v", after)
	}
}
