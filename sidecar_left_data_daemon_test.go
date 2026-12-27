//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

package sdk

import (
	"context"
	"slices"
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
	// what is there beside testingLeftNetworkId, whose name an earlier build wrote none of
	both atomic.Bool
}

var testingLeftNetworkId, testingLeftOtherId = sidecar.NewId(), sidecar.NewId()

func (self *testingLeftHost) left(instance string) (sidecar.SidecarStateLeft, error) {
	if self.other.Load() {
		return sidecar.SidecarStateLeft{}, errSidecarLeftDataInUse
	}
	left := sidecar.SidecarStateLeft{}
	if self.some.Load() {
		left.Some, left.Networks = true, append(left.Networks, sidecar.SidecarNetworkLeft{NetworkId: testingLeftNetworkId, NetworkName: "harbor", Enrolled: true})
	}
	if self.both.Load() {
		left.Some, left.Networks = true, append(left.Networks, sidecar.SidecarNetworkLeft{NetworkId: testingLeftOtherId, ByteCount: 9})
	}
	return left, nil
}

func (self *testingLeftHost) eraseLeft(ctx context.Context, instance string, networkIds []sidecar.Id) error {
	if self.other.Load() {
		return errSidecarLeftDataInUse
	}
	self.erased.Add(1)
	if slices.Contains(networkIds, testingLeftNetworkId) {
		self.some.Store(false)
	}
	if slices.Contains(networkIds, testingLeftOtherId) {
		self.both.Store(false)
	}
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
	host.both.Store(true)
	test.hold.host = host
	id := func(networkId sidecar.Id) string { return sidecarLeftId(test.hold.instance(), networkId.String()) }
	requireLeft := func(when string, want bool) {
		t.Helper()
		callback := make(testLeftDataCallback, 1)
		test.hold.LeftData(callback)
		if left, err := (<-callback)(); err != nil || left.Some != want {
			t.Fatalf("%s: %+v, %v", when, left, err)
		}
	}
	requireErase := func(when string, want string, ids ...string) {
		t.Helper()
		callback, results := testSidecarResultCallback()
		test.hold.EraseLeftData(sidecarStringListOf(ids), callback)
		if result := <-results; result.Ok != (want == "") || result.Code != want {
			t.Fatalf("%s: %+v", when, *result)
		}
	}
	requireLeft("while somebody is signed in", false)
	requireErase("while somebody is signed in", SidecarLeftDataInUse, id(testingLeftNetworkId))
	api.SetByJwt("")
	host.other.Store(true)
	requireLeft("while an ur of somebody's runs", false)
	requireErase("while an ur of somebody's runs", SidecarLeftDataInUse, id(testingLeftNetworkId))
	host.other.Store(false)
	if host.erased.Load() != 0 {
		t.Fatalf("%d erases", host.erased.Load())
	}
	host.inApp.Store(true)
	time.AfterFunc(20*time.Millisecond, func() { host.inApp.Store(false) })
	requireLeft("once the app's services ended", true)
	callback := make(testLeftDataCallback, 1)
	test.hold.LeftData(callback)
	left, err := (<-callback)()
	if err != nil || left.Networks.Len() != 2 || left.Networks.Get(0).NetworkName != "harbor" || !left.Networks.Get(0).Enrolled ||
		left.Networks.Get(1).Id != id(testingLeftOtherId) || left.Networks.Get(1).NetworkName != "" || left.Networks.Get(1).ByteCount != 9 {
		t.Fatalf("the question names %+v, %v", left, err)
	}
	for _, ids := range []*StringList{nil, NewStringList(), sidecarStringListOf([]string{"other/" + testingLeftNetworkId.String()}), sidecarStringListOf([]string{"x"})} {
		callback, results := testSidecarResultCallback()
		test.hold.EraseLeftData(ids, callback)
		if result := <-results; result.Ok || host.erased.Load() != 0 {
			t.Fatalf("a yes that names nothing here: %+v, %d erases", *result, host.erased.Load())
		}
	}
	requireErase("of the one that the person left chosen", "", id(testingLeftNetworkId))
	if host.some.Load() || !host.both.Load() {
		t.Fatal("it took another network than the chosen one")
	}
	requireLeft("with one left out", true)
	requireErase("of the other", "", id(testingLeftOtherId))
	requireLeft("after the erase", false)
	if host.erased.Load() != 2 {
		t.Fatalf("%d erases", host.erased.Load())
	}
}
