//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

package sdk

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A Mac's app asks the ur that it started, which ends with the erase and is started again to say that nothing is left. With
// an ur that it didn't start it says so and changes nothing, and it starts one only where it had one before.
func TestSidecarDaemonErasesThroughItsOwnUr(t *testing.T) {
	api := testingSidecarDaemonApi(t)
	test := newTestingSidecarDaemon(t, api, nil)
	defer test.hold.Close()
	test.host.sandboxed = true
	test.hold.localState = newLocalState(t.Context(), t.TempDir())
	daemon := test.daemon
	var some, appStarted, unread atomic.Bool
	var starts, erases atomic.Int32
	var ending sync.WaitGroup
	some.Store(true)
	appStarted.Store(true)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodLeft:
			if unread.Load() {
				return map[string]any{"app_started": appStarted.Load(), "some": some.Load()}, nil, true
			}
			return map[string]any{"app_started": appStarted.Load(), "some": some.Load(), "byte_count": 11, "last_used_at_millis": 7,
				"networks": []map[string]any{{"network_id": testingLeftNetworkId.String(), "network_name": "harbor", "enrolled": true}}}, nil, true
		case sidecarControlMethodLeftErase:
			if named := string(request.Params); !strings.Contains(named, testingLeftNetworkId.String()) {
				t.Errorf("an erase of %s", named)
			}
			if !request.UrConfirmed || !appStarted.Load() {
				t.Error("an erase without the yes, or of another ur")
			}
			erases.Add(1)
			some.Store(false)
			ending.Go(daemon.stop)
			return nil, nil, true
		}
		return nil, nil, false
	}
	test.hold.SetStarter(testingSidecarDaemonStarter(func() bool {
		starts.Add(1)
		ending.Wait()
		daemon.start()
		return true
	}))
	requireLeft := func(when string, want SidecarLeftData) {
		t.Helper()
		callback := make(testLeftDataCallback, 1)
		test.hold.LeftData(callback)
		if left, err := (<-callback)(); err != nil || left.Some != want.Some || left.OtherUr != want.OtherUr || left.ByteCount != want.ByteCount || left.LastUsedAtMillis != want.LastUsedAtMillis {
			t.Fatalf("%s: %+v, %v", when, left, err)
		}
	}
	requireErase := func(when string, want string) {
		t.Helper()
		callback, results := testSidecarResultCallback()
		test.hold.EraseLeftData(sidecarStringListOf([]string{sidecarLeftId(test.hold.instance(), testingLeftNetworkId.String())}), callback)
		if result := <-results; result.Ok != (want == "") || result.Code != want {
			t.Fatalf("%s: %+v", when, *result)
		}
	}

	requireErase("while somebody is signed in", SidecarLeftDataInUse)
	api.SetByJwt("")
	requireLeft("an app that never had an ur", SidecarLeftData{})
	if starts.Load() != 0 {
		t.Fatal("it started an ur to look")
	}
	if err := test.hold.localState.setSidecarLeft(true); err != nil {
		t.Fatal(err)
	}
	// a sign-out keeps the note
	if err := test.hold.localState.Logout(); err != nil {
		t.Fatal(err)
	}
	requireLeft("with its ur started", SidecarLeftData{Some: true, ByteCount: 11, LastUsedAtMillis: 7})
	appStarted.Store(false)
	requireLeft("while another ur runs", SidecarLeftData{Some: true, OtherUr: true})
	requireErase("while another ur runs", SidecarLeftDataOtherUr)
	if erases.Load() != 0 {
		t.Fatal("another ur was asked to erase")
	}
	appStarted.Store(true)
	// what the question said and what is there now have to be of one kind, or nothing goes and the app asks again
	requireRefused := func(when string, networkId string) {
		t.Helper()
		callback, results := testSidecarResultCallback()
		test.hold.EraseLeftData(sidecarStringListOf([]string{sidecarLeftId(test.hold.instance(), networkId)}), callback)
		if result := <-results; result.Ok || erases.Load() != 0 {
			t.Fatalf("%s: %+v, %d erases", when, *result, erases.Load())
		}
	}
	requireRefused("a state that can be read by now", "")
	unread.Store(true)
	requireRefused("a state that can't be read any more", testingLeftNetworkId.String())
	unread.Store(false)
	requireErase("by the yes", "")
	if starts.Load() != 2 || erases.Load() != 1 {
		t.Fatalf("%d starts, %d erases", starts.Load(), erases.Load())
	}
	requireLeft("after the erase", SidecarLeftData{})
	if starts.Load() != 2 {
		t.Fatal("an ur was started where nothing is left")
	}
}
