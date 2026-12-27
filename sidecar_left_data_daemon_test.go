//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

package sdk

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A computer's state, and whether an ur that isn't the app's runs.
type testingLeftHost struct {
	*testingSignOutHost
	some, other atomic.Bool
	erased      atomic.Int32
}

func (self *testingLeftHost) left(instance string) (sidecar.SidecarStateLeft, error) {
	if self.other.Load() {
		return sidecar.SidecarStateLeft{}, errSidecarLeftDataInUse
	}
	return sidecar.SidecarStateLeft{Some: self.some.Load()}, nil
}

func (self *testingLeftHost) eraseLeft(ctx context.Context, instance string) error {
	if self.other.Load() {
		return errSidecarLeftDataInUse
	}
	self.erased.Add(1)
	self.some.Store(false)
	return nil
}

// With nobody signed in, what is left is told and goes by the call alone. A sign-in, an ur that isn't the app's and the
// services of the app that still end each keep it.
func TestSidecarDaemonErasesWhatEarlierSignInsLeft(t *testing.T) {
	api := testingSidecarDaemonApi(t)
	test := newTestingSidecarDaemon(t, api, &SidecarDaemonSettings{InApp: true})
	defer test.hold.Close()
	host := &testingLeftHost{testingSignOutHost: &testingSignOutHost{testingSidecarDaemonHost: test.host}}
	host.some.Store(true)
	test.hold.host = host
	requireLeft := func(when string, want bool) {
		t.Helper()
		callback := make(testLeftDataCallback, 1)
		test.hold.LeftData(callback)
		if left, err := (<-callback)(); err != nil || left.Some != want {
			t.Fatalf("%s: %+v, %v", when, left, err)
		}
	}
	requireErase := func(when string, want string) {
		t.Helper()
		callback, results := testSidecarResultCallback()
		test.hold.EraseLeftData(callback)
		if result := <-results; result.Ok != (want == "") || result.Code != want {
			t.Fatalf("%s: %+v", when, *result)
		}
	}
	requireLeft("while somebody is signed in", false)
	requireErase("while somebody is signed in", SidecarLeftDataInUse)
	api.SetByJwt("")
	host.other.Store(true)
	requireLeft("while an ur of somebody's runs", false)
	requireErase("while an ur of somebody's runs", SidecarLeftDataInUse)
	host.other.Store(false)
	if host.erased.Load() != 0 {
		t.Fatalf("%d erases", host.erased.Load())
	}
	host.inApp.Store(true)
	time.AfterFunc(20*time.Millisecond, func() { host.inApp.Store(false) })
	requireLeft("once the app's services ended", true)
	requireErase("with nobody signed in", "")
	requireLeft("after the erase", false)
	if host.erased.Load() != 1 {
		t.Fatalf("%d erases", host.erased.Load())
	}
}
