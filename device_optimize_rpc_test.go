package sdk

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type testingOptimizeStatusListener struct {
	statuses chan OptimizeStatus
}

func (self *testingOptimizeStatusListener) OptimizeStatusChanged(status *OptimizeStatus) {
	self.statuses <- *status
}

func (self *testingOptimizeStatusListener) until(t *testing.T, state string) OptimizeStatus {
	t.Helper()
	timeout := time.After(15 * time.Second)
	for {
		select {
		case status := <-self.statuses:
			if status.State == state {
				return status
			}
		case <-timeout:
			t.Fatalf("no status %q arrived", state)
			return OptimizeStatus{}
		}
	}
}

// A device with a listener on its remote, where Optimize says what the test
// publishes and nothing else. Its goroutine never runs: it would tell the
// device's own status right after the test's, and of two reports in a row the
// rpc may send the later one alone. A hosted device starts it with the first
// listener, any other as it is made.
func testingOptimizeStatusRemote(t *testing.T) (*deviceOptimize, *testingOptimizeStatusListener) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace, _, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(t, networkSpace, func(settings *DeviceLocalSettings) {
		settings.HostedIncompatible = true
	})
	optimize := deviceLocal.optimize.need()
	ran := func() bool {
		optimize.runLock.Lock()
		defer optimize.runLock.Unlock()
		ran := optimize.running
		optimize.running = true
		return ran
	}()
	if ran {
		t.Fatal("the goroutine runs already")
	}
	listener := &testingOptimizeStatusListener{statuses: make(chan OptimizeStatus, 1024)}
	sub := deviceRemote.AddOptimizeStatusChangeListener(listener)
	t.Cleanup(sub.Close)
	if len(optimize.listeners.Get()) != 1 {
		t.Fatal("the remote's listener did not reach the device")
	}
	return optimize, listener
}

// The status crosses the device rpc whole, to the remote's listener. The
// listener counts as somebody there on the device's side.
func TestDeviceRemoteOptimizeStatus(t *testing.T) {
	optimize, listener := testingOptimizeStatusRemote(t)
	want := OptimizeStatus{
		Supported: true, State: OptimizeStateDone, Automatic: true, Progress: 0.25,
		Result: OptimizeResultRemoved, RemovedCount: 3, TestRunId: 5,
	}
	optimize.publish(want)
	if heard := listener.until(t, OptimizeStateDone); heard != want {
		t.Fatalf("heard %+v", heard)
	}
}

// Of many statuses in a row the remote's listener may hear some alone, but
// never an older one after a newer, and always the last.
func TestDeviceRemoteOptimizeStatusEndsWithTheLast(t *testing.T) {
	optimize, listener := testingOptimizeStatusRemote(t)
	const count = 200
	for i := range count {
		optimize.publish(OptimizeStatus{Supported: true, State: OptimizeStateRunning, Progress: float64(i) / count})
	}
	optimize.publish(OptimizeStatus{Supported: true, State: OptimizeStateDone, Result: OptimizeResultNone})

	progress := 0.0
	for {
		select {
		case status := <-listener.statuses:
			switch {
			case status.State == OptimizeStateDone:
				return
			case status.Progress < progress:
				t.Fatalf("heard %v after %v", status.Progress, progress)
			}
			progress = status.Progress
		case <-time.After(15 * time.Second):
			t.Fatalf("the last status never came, only up to %v", progress)
		}
	}
}

// The device process as an app talks to it.
type testingOptimizeDeviceProcess struct {
	tapCount atomic.Int32
	status   OptimizeStatus
}

func (self *testingOptimizeDeviceProcess) Optimize(_ RpcNoArg, asked *bool) error {
	self.tapCount.Add(1)
	*asked = true
	return nil
}

func (self *testingOptimizeDeviceProcess) GetOptimizeStatus(_ RpcNoArg, status **OptimizeStatus) error {
	*status = &self.status
	return nil
}

type testingNoOptimizeDeviceProcess struct{}

func (self *testingNoOptimizeDeviceProcess) TestConnectedProviders(_ RpcNoArg, exitCount *int32) error {
	return nil
}

// A tap reaches the device process. An older one, as an iOS packet tunnel that
// still runs after the app was updated, has no Optimize: the control stays
// hidden and the session up.
func TestDeviceRemoteOptimizeWithAnOlderProcess(t *testing.T) {
	deviceRemote := newTestDeviceRemoteWithNoService(t)
	deviceRemote.Optimize()
	if status := deviceRemote.GetOptimizeStatus(); status.Supported || status.State != OptimizeStateHidden {
		t.Fatalf("with no device process %+v", status)
	}

	process := &testingOptimizeDeviceProcess{status: OptimizeStatus{Supported: true, State: OptimizeStateReady, CanTap: true}}
	testExtenderProvideDeviceProcess(t, deviceRemote, process)
	deviceRemote.Optimize()
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	if process.tapCount.Load() != 1 {
		t.Fatalf("%d taps arrived", process.tapCount.Load())
	}
	if status := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetOptimizeStatus); *status != process.status {
		t.Fatalf("with a device process %+v", status)
	}

	testExtenderProvideDeviceProcess(t, deviceRemote, &testingNoOptimizeDeviceProcess{})
	deviceRemote.Optimize()
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	if status := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetOptimizeStatus); status.Supported || status.State != OptimizeStateHidden {
		t.Fatalf("with an older process %+v", status)
	}
	deviceRemote.SetAutomaticOptimize(false)
	if deviceRemote.GetAutomaticOptimize() {
		t.Fatal("the remote forgot what it was told")
	}
	if !deviceRemote.GetRemoteConnected() {
		t.Fatal("the missing method tore the rpc session down")
	}
}

// The history of the automatic runs is kept in the account's storage, and a
// file that can't be read is none.
func TestOptimizeHistoryIsStored(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, _, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	localState := networkSpace.asyncLocalState.localState
	if history := localState.getOptimizeHistory(); history != (optimizeHistory{}) {
		t.Fatalf("a new storage has %+v", history)
	}
	want := optimizeHistory{}.add(time.Date(2030, 1, 2, 12, 0, 0, 0, time.UTC), "place-a", 7)
	if err := localState.setOptimizeHistory(want); err != nil {
		t.Fatal(err)
	}
	if history := localState.getOptimizeHistory(); history != want {
		t.Fatalf("stored %+v, read %+v", want, history)
	}
}
