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

// The status crosses the device rpc whole, to the remote's listener. The
// listener counts as somebody there on the device's side.
func TestDeviceRemoteOptimizeStatus(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, _, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(t, networkSpace, nil)
	optimize := deviceLocal.optimize.need()
	// Its goroutine never starts. It would tell the device's own status right
	// after the one below, and of two reports in a row the rpc may send the
	// later one alone.
	func() {
		optimize.runLock.Lock()
		defer optimize.runLock.Unlock()
		optimize.running = true
	}()
	listener := &testingOptimizeStatusListener{statuses: make(chan OptimizeStatus, 64)}
	sub := deviceRemote.AddOptimizeStatusChangeListener(listener)
	defer sub.Close()
	if len(optimize.listeners.Get()) != 1 {
		t.Fatal("the remote's listener did not reach the device")
	}

	want := OptimizeStatus{
		Supported: true, State: OptimizeStateDone, Automatic: true, Progress: 0.25,
		Result: OptimizeResultRemoved, RemovedCount: 3, TestRunId: 5,
	}
	optimize.publish(want)
	if heard := listener.until(t, OptimizeStateDone); heard != want {
		t.Fatalf("heard %+v", heard)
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
	networkSpace, _, err := testing_newNetworkSpace(ctx)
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
