//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind

package sdk

import (
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Over a session with a daemon, the memory page tells a refusal by its code and
// never by its words, and a memory that can't be read is never an empty one.
func TestSidecarMemorySourceOverADaemon(t *testing.T) {
	for own, daemon := range map[int]int{
		sidecarControlCodeNotAllowed:   sidecar.DaemonRpcNotAllowed,
		sidecarControlCodeNotAvailable: sidecar.DaemonRpcNotAvailable,
		sidecarControlCodeWaiting:      sidecar.DaemonRpcWaiting,
	} {
		if own != daemon {
			t.Errorf("the sdk reads %d where the daemon answers %d", own, daemon)
		}
	}
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	answers := make(chan *sidecar.DaemonRpcError, 1)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecar.HarnessDaemonMethodMemory {
			return nil, nil, false
		}
		if refusal := <-answers; refusal != nil {
			return nil, refusal, true
		}
		return &sidecar.HarnessMemory{Entries: []sidecar.HarnessMemoryEntry{}}, nil, true
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	source := newSidecarMemorySource(remote)
	for _, test := range []struct {
		refusal *sidecar.DaemonRpcError
		state   string
		errorId string
	}{
		{&sidecar.DaemonRpcError{Code: sidecar.DaemonRpcNotAllowed, Message: "a"}, SidecarReadNotAllowed, ""},
		{&sidecar.DaemonRpcError{Code: sidecar.DaemonRpcNotAvailable, Message: "b"}, SidecarReadUnavailable, ""},
		{&sidecar.DaemonRpcError{Code: sidecar.DaemonRpcWaiting, Message: "c"}, SidecarReadFailed, SidecarMemoryWaitingForDevice},
		// the words of a refusal say nothing
		{&sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrHarnessConfigNoVault.Error()}, SidecarReadFailed, ""},
		{&sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrHarnessConfigUnreadable.Error()}, SidecarReadFailed, ""},
	} {
		answers <- test.refusal
		_, err := source.read(t.Context())
		if err == nil {
			t.Fatalf("%+v was read as a memory", test.refusal)
		}
		read := sidecarRead{}
		read.fail(err, time.Time{})
		if state := read.snapshot(); state.State != test.state || state.ErrorId != test.errorId {
			t.Errorf("%+v: %+v", test.refusal, state)
		}
		var refused *sidecarControlError
		if test.state == SidecarReadFailed && test.errorId == "" && !errors.As(err, &refused) {
			t.Errorf("%+v lost the daemon's refusal: %v", test.refusal, err)
		}
	}
	answers <- nil
	if answer, err := source.read(t.Context()); err != nil || !answer.noVault || len(answer.rows) != 0 {
		t.Errorf("before the vault: %+v, %v", answer, err)
	}
}
