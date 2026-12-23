package sdk

import (
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/urnetwork/connect/v2026"
)

// Stands in for the device behind a retry.
type testingNetworkRetryOwner struct {
	failedGeneration int64
}

func (self *testingNetworkRetryOwner) failed() (int64, bool) {
	return self.failedGeneration, true
}

func (self *testingNetworkRetryOwner) retry(generation int64) bool {
	return generation == self.failedGeneration
}

// A device that closes while a retry is pending goes, though the runtime can
// keep the retry's stopped timer until the retry was due, up to 5 minutes. The
// test keeps the timer itself, so it does not depend on the runtime.
//
// Root cause: the timer's function had the retry, and through it the device.
func TestNetworkRetryCloseLetsGoOfItsOwner(t *testing.T) {
	owner, stopTimer := func() (weak.Pointer[testingNetworkRetryOwner], func() bool) {
		owner := &testingNetworkRetryOwner{failedGeneration: 1}
		retry := newNetworkRetry(defaultNetworkRetrySettings(), defaultNetworkRetryClock(), networkRetryOwner{
			failed: owner.failed,
			online: func() bool { return true },
			retry:  owner.retry,
			log:    connect.NewNoopLogger(),
		})
		retry.changed(networkChangePath)
		retry.decide()
		stopTimer := retry.stopTimer
		if stopTimer == nil {
			t.Fatal("a network change while the connect failed armed no retry")
		}
		retry.close()
		return weak.Make(owner), stopTimer
	}()
	defer runtime.KeepAlive(stopTimer)
	for endTime := time.Now().Add(10 * time.Second); owner.Value() != nil; time.Sleep(10 * time.Millisecond) {
		if endTime.Before(time.Now()) {
			t.Fatal("CLOSED_DEVICE_HELD: the timer of its pending retry keeps the closed device live")
		}
		runtime.GC()
	}
}
