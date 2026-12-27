package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// What a rotation of the unique exit comes to
// (device_local_unique_exit_rotation.go): each answer has its state, a refused
// one leaves the connection and its status alone, and a lost answer is settled
// by the next read of the exit.

// The rotation states told so far.
func (self *testingUniqueExit) rotationStates() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.rotations)
}

// Waits until the last state told is state.
func (self *testingUniqueExit) waitRotationState(t *testing.T, state string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		states := self.rotationStates()
		if 0 < len(states) && states[len(states)-1] == state {
			return
		}
		if deadline.Before(time.Now()) {
			t.Fatalf("the rotation states are %q, want a last %q", states, state)
		}
		time.Sleep(time.Millisecond)
	}
}

// Takes the next request, which must be a rotation, and answers it.
func (self *testingUniqueExit) answerRotation(t *testing.T, answer testingUniqueExitAnswer) {
	t.Helper()
	select {
	case request := <-self.api.requests:
		if request.name != "rotate" {
			t.Fatalf("the controller asked %s, want rotate", request.name)
		}
		request.answer <- answer
	case <-time.After(10 * time.Second):
		t.Fatal("the controller did not rotate")
	}
}

// A controller on an exit, ready to rotate; its outcomes stay.
func newTestingUniqueExitOnAnExit(t *testing.T) (fixture *testingUniqueExit, want uniqueExitWant, providerClientId connect.Id) {
	t.Helper()
	fixture = newTestingUniqueExit(t, time.Hour, false)
	fixture.controller.settings.RotationOutcomeDuration = time.Hour
	want = testingUniqueExitWant()
	providerClientId = connect.NewId()
	fixture.controller.update(want)
	fixture.waitRotationState(t, UniqueIpRotationStateWaiting)
	fixture.api.expect(t, "set", &connect.ClientExitResult{Exit: testingClientExit(providerClientId, "assigned")})
	fixture.expectPinChange(t)
	fixture.waitRotationState(t, UniqueIpRotationStateReady)
	return fixture, want, providerClientId
}

// There is something to rotate only once the platform gave an exit, and not
// while Unique IP is off, disconnected or on a provider of its own.
func TestUniqueExitRotatesOnlyAnExitItHas(t *testing.T) {
	fixture := newTestingUniqueExit(t, time.Hour, false)
	want := testingUniqueExitWant()
	fixture.controller.update(want)
	fixture.waitRotationState(t, UniqueIpRotationStateWaiting)
	if fixture.controller.rotate() {
		t.Fatal("rotated before there was an exit")
	}
	fixture.api.expect(t, "set", &connect.ClientExitResult{Exit: testingClientExit(connect.NewId(), "assigned")})
	fixture.waitRotationState(t, UniqueIpRotationStateReady)

	fixture.controller.update(uniqueExitWant{uniqueIp: true})
	fixture.waitRotationState(t, UniqueIpRotationStateUnavailable)
	if fixture.controller.rotate() {
		t.Fatal("rotated while disconnected")
	}
}

// Each answer of a rotation is told as what it means, after changing, and a
// second tap while it runs is the same rotation.
func TestUniqueExitRotationOutcomes(t *testing.T) {
	previous := connect.NewId()
	kept := testingClientExit(previous, "assigned")
	outcomes := []struct {
		name   string
		result *connect.ClientExitResult
		err    error
		state  string
	}{
		{name: "moved", result: &connect.ClientExitResult{Exit: testingClientExit(connect.NewId(), "assigned")}, state: UniqueIpRotationStateChanged},
		{name: "the same exit", result: &connect.ClientExitResult{Exit: kept}, state: UniqueIpRotationStateFailed},
		{name: "too often", result: &connect.ClientExitResult{Exit: kept, Error: &connect.ClientExitError{RateLimited: true}}, state: UniqueIpRotationStateRateLimited},
		{name: "no other", result: &connect.ClientExitResult{Exit: kept, Error: &connect.ClientExitError{NoUniqueSupply: true}}, state: UniqueIpRotationStateNoSupply},
		{name: "another refusal", result: &connect.ClientExitResult{Error: &connect.ClientExitError{Message: "This device has no unique exit."}}, state: UniqueIpRotationStateFailed},
		{name: "never sent", err: &connect.RequestNotSentError{Err: errors.New("no route")}, state: UniqueIpRotationStateFailed},
		{name: "a refused request", err: &connect.HttpStatusError{StatusCode: 400, Status: "400 Bad Request"}, state: UniqueIpRotationStateFailed},
		{name: "a server error", err: &connect.HttpStatusError{StatusCode: 502, Status: "502 Bad Gateway"}, state: UniqueIpRotationStateUnconfirmed},
		{name: "out of time", err: context.DeadlineExceeded, state: UniqueIpRotationStateUnconfirmed},
		{name: "a lost answer", err: fmt.Errorf("the last request: %w", connect.ErrIdempotentOperationFailed), state: UniqueIpRotationStateUnconfirmed},
	}
	for _, outcome := range outcomes {
		if state := uniqueExitRotationOutcome(previous, outcome.result, outcome.err); state != outcome.state {
			t.Fatalf("%s: %q, want %q", outcome.name, state, outcome.state)
		}
	}
}

// A rotation tells changing, then what it came to; a second tap while it runs
// is the same rotation, and the next one after it is a new one.
func TestUniqueExitRotationTellsWhatItCameTo(t *testing.T) {
	fixture, want, _ := newTestingUniqueExitOnAnExit(t)
	if !fixture.controller.rotate() || !fixture.controller.rotate() {
		t.Fatal("did not rotate")
	}
	moved := connect.NewId()
	fixture.answerRotation(t, testingUniqueExitAnswer{result: &connect.ClientExitResult{Exit: testingClientExit(moved, "assigned")}})
	fixture.waitRotationState(t, UniqueIpRotationStateChanged)
	if pin := fixture.controller.pin(want); pin.providerClientId != moved {
		t.Fatalf("rotated: %+v", pin)
	}
	if states := fixture.rotationStates(); !slices.Equal(states, []string{
		UniqueIpRotationStateWaiting, UniqueIpRotationStateReady,
		UniqueIpRotationStateChanging, UniqueIpRotationStateChanged,
	}) {
		t.Fatalf("the states: %q", states)
	}
	select {
	case request := <-fixture.api.requests:
		t.Fatalf("the second tap asked %s", request.name)
	case <-time.After(50 * time.Millisecond):
	}

	// the platform says no: the exit, the connection and its status stay
	if !fixture.controller.rotate() {
		t.Fatal("did not rotate again")
	}
	fixture.answerRotation(t, testingUniqueExitAnswer{result: &connect.ClientExitResult{
		Exit:  testingClientExit(moved, "assigned"),
		Error: &connect.ClientExitError{Message: "too often", RateLimited: true},
	}})
	fixture.waitRotationState(t, UniqueIpRotationStateRateLimited)
	if pin := fixture.controller.pin(want); pin.providerClientId != moved {
		t.Fatalf("a refused rotation moved the exit: %+v", pin)
	}
	if status := fixture.status(); status != ExitFilterStatusNone {
		t.Fatalf("a refused rotation set the connection's status to %q", status)
	}
}

// A lost answer is unconfirmed until the exit is read again: changed when it
// moved.
func TestUniqueExitRotationSettlesALostAnswer(t *testing.T) {
	fixture, want, _ := newTestingUniqueExitOnAnExit(t)
	fixture.controller.settings.RetryInterval = time.Millisecond
	if !fixture.controller.rotate() {
		t.Fatal("did not rotate")
	}
	fixture.answerRotation(t, testingUniqueExitAnswer{err: errors.New("synthetic transport failure")})
	fixture.waitRotationState(t, UniqueIpRotationStateUnconfirmed)
	moved := connect.NewId()
	fixture.api.expect(t, "get", &connect.ClientExitResult{Exit: testingClientExit(moved, "assigned")})
	fixture.waitRotationState(t, UniqueIpRotationStateChanged)
	if pin := fixture.controller.pin(want); pin.providerClientId != moved {
		t.Fatalf("read again: %+v", pin)
	}
}

// What a rotation came to is told for a while, and then the exit is ready
// again; a new destination ends it at once.
func TestUniqueExitRotationOutcomeEnds(t *testing.T) {
	fixture, _, _ := newTestingUniqueExitOnAnExit(t)
	fixture.controller.settings.RotationOutcomeDuration = time.Millisecond
	if !fixture.controller.rotate() {
		t.Fatal("did not rotate")
	}
	fixture.answerRotation(t, testingUniqueExitAnswer{result: &connect.ClientExitResult{Exit: testingClientExit(connect.NewId(), "assigned")}})
	fixture.waitRotationState(t, UniqueIpRotationStateReady)

	fixture, _, _ = newTestingUniqueExitOnAnExit(t)
	if !fixture.controller.rotate() {
		t.Fatal("did not rotate")
	}
	fixture.answerRotation(t, testingUniqueExitAnswer{result: &connect.ClientExitResult{Exit: testingClientExit(connect.NewId(), "assigned")}})
	fixture.waitRotationState(t, UniqueIpRotationStateChanged)
	fixture.controller.update(testingUniqueExitWant())
	fixture.waitRotationState(t, UniqueIpRotationStateReady)
}

type testingUniqueIpRotationStateListener struct {
	states chan string
}

func (self *testingUniqueIpRotationStateListener) UniqueIpRotationStateChanged(uniqueIpRotationState string) {
	self.states <- uniqueIpRotationState
}

// The state crosses the device rpc: the remote's listener and getter report
// the device process's state, and the getter keeps the last one while the
// device process is gone.
func TestDeviceRemoteUniqueIpRotationState(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, _, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(t, networkSpace, nil)
	listener := &testingUniqueIpRotationStateListener{states: make(chan string, 64)}
	sub := deviceRemote.AddUniqueIpRotationStateChangeListener(listener)
	defer sub.Close()
	if state := deviceRemote.GetUniqueIpRotationState(); state != UniqueIpRotationStateUnavailable {
		t.Fatalf("a new remote reads %q", state)
	}
	// the listener's registration reaches the device process with a sync
	deviceRemote.Sync()
	if !deviceRemote.waitForSync(15 * time.Second) {
		t.Fatal("the remote did not sync")
	}

	if notify := deviceLocal.uniqueExitRotationStateChanged(UniqueIpRotationStateRateLimited); notify != nil {
		notify()
	}
	// the sync may push the current unavailable when the listener attaches
	state := UniqueIpRotationStateUnavailable
	for state == UniqueIpRotationStateUnavailable {
		select {
		case state = <-listener.states:
		case <-time.After(15 * time.Second):
			t.Fatal("the remote's listener heard nothing")
		}
	}
	if state != UniqueIpRotationStateRateLimited || deviceRemote.GetUniqueIpRotationState() != UniqueIpRotationStateRateLimited {
		t.Fatalf("the remote reads %q", state)
	}

	deviceLocal.Close()
	testWaitRemoteDisconnected(t, deviceRemote)
	if state := deviceRemote.GetUniqueIpRotationState(); state != UniqueIpRotationStateRateLimited {
		t.Fatalf("a disconnected remote reads %q", state)
	}
}
