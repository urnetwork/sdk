//go:build !ios_extension && !js && !ios && !android && !windows

package sdk

import (
	"context"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// ur daemon ends the network first, which its state says at once, and answers when all of it is gone. The hold closes the
// app's Sidecar meanwhile, and the person still hears what became of the erase.
func TestSidecarEraseIsAnsweredAfterTheHoldLetGo(t *testing.T) {
	for _, c := range []struct {
		name    string
		refusal *sidecar.DaemonRpcError
	}{
		{name: "erased"},
		{name: "not all", refusal: &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrSidecarErasePending.Error()}},
	} {
		t.Run(c.name, func(t *testing.T) {
			test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
			defer test.close()
			daemon := test.daemon
			daemon.set("online", "", 1)
			daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
				if request.Method == sidecarControlMethodNetworkErase {
					return nil, c.refusal, true
				}
				return testingEmptyEvents(request)
			}
			closed := make(chan struct{})
			daemon.beforeAnswer = func(request testRemoteDaemonRequest, _ net.Conn) {
				if request.Method != sidecarControlMethodNetworkErase {
					return
				}
				daemon.set("unenrolled", "", 0)
				test.hold.Retry()
				select {
				case <-closed:
				case <-time.After(testSidecarTimeout):
				}
			}
			daemon.start()
			test.hold.start()
			test.untilState(SidecarDaemonStateReady)
			owner := test.hold.GetSidecar()
			context.AfterFunc(owner.ctx, func() { close(closed) })

			result := testEraseAnswer(t, owner, test.api, daemon.networkId.String())
			select {
			case <-closed:
			default:
				t.Fatal("the hold kept the Sidecar of a network that ended")
			}
			if c.refusal == nil && !result.Ok || c.refusal != nil && (result.Ok || result.Code != SidecarErrorErasePending || result.Message != c.refusal.Message) {
				t.Fatalf("the person hears %+v", *result)
			}
			erases := slices.DeleteFunc(daemon.seen(), func(request testRemoteDaemonRequest) bool { return request.Method != sidecarControlMethodNetworkErase })
			if len(erases) != 1 || !erases[0].UrConfirmed {
				t.Fatalf("asked %d times", len(erases))
			}
		})
	}
}
