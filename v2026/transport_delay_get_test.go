package sdk

// Android's VPN notification reads the device's transport delay on the main
// thread (MainService.updateSlowInternetNotice): at each change of its level,
// at each attach of the service and every 30 s while the slow notice shows.
// The delay window's get took the window's stateLock, which an evaluation
// holds while it sorts and scores the samples and every transport goroutine
// takes for each sample it adds. Play Android vitals (12-13) had the main
// thread inside DeviceLocal.getTransportDelay, and inside
// TransportDelay.getUpQuality, when the system declared it not responding
// (factury crash/android A24).
//
// Each test holds the window's lock as an evaluation does and reads. The
// timeout only bounds a failure; a fixed window answers at once.

import (
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A window whose last evaluation read a slow download, as two seconds of a
// standing receive queue make it.
func testSlowTransportDelayWindow(t *testing.T, window *transportDelayWindow, multi *connect.RemoteUserNatMultiClient) *TransportDelay {
	base := testTransportDelayBase()
	now := testTransportDelayAt(base, 1)
	for second := range 2 {
		stats := testTransportDelayQueue(connect.NewId(), connect.TransportTypeH1, testTransportDelayAt(base, second), testTransportDelayNoQueueDelay, 2500*time.Millisecond)
		if !window.add(1, multi, stats, now) {
			t.Fatal("the window dropped a sample of its generation")
		}
	}
	evaluated, _ := window.evaluate(now)
	if evaluated.DownQuality == 0 {
		t.Fatalf("the window read no slow download: %+v", evaluated)
	}
	return evaluated
}

func TestTransportDelayWindowGetAnswersWhileAnEvaluationHoldsTheWindow(t *testing.T) {
	window, multi := testTransportDelayWindow()
	evaluated := testSlowTransportDelayWindow(t, window, multi)

	window.stateLock.Lock()
	defer window.stateLock.Unlock()
	answered := make(chan *TransportDelay, 1)
	go func() {
		answered <- window.get()
	}()
	select {
	case delay := <-answered:
		connect.AssertEqual(t, delay, evaluated)
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("get waited on stateLock while an evaluation held it")
	}
}

func TestDeviceLocalGetTransportDelayAnswersWhileTheDelayWindowIsHeld(t *testing.T) {
	device := newHeldDestinationDevice(t).device
	window := device.transportDelay
	multi := new(connect.RemoteUserNatMultiClient)
	// the test device's window has no multi client of its own (its generator
	// builds none): a stand-in one takes the samples
	window.reset(1, multi)
	testSlowTransportDelayWindow(t, window, multi)

	window.stateLock.Lock()
	defer window.stateLock.Unlock()
	answered := make(chan *TransportDelay, 1)
	go func() {
		answered <- device.GetTransportDelay()
	}()
	select {
	case delay := <-answered:
		if delay.DownQuality == 0 {
			t.Fatalf("the device read %+v, not the last evaluation's slow download", delay)
		}
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("GetTransportDelay waited on the delay window's stateLock while an evaluation held it")
	}
}

// A reader's copy is its own: the device sets NoNetwork on what it returns, and
// a write through a returned delay never reaches the window's next reader.
func TestTransportDelayWindowGetReturnsACopy(t *testing.T) {
	window, multi := testTransportDelayWindow()
	evaluated := testSlowTransportDelayWindow(t, window, multi)

	first := window.get()
	first.NoNetwork = true
	first.DownQuality = 0
	connect.AssertEqual(t, window.get(), evaluated)

	window.reset(2, multi)
	connect.AssertEqual(t, window.get(), noneTransportDelay())
}
