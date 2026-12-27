//go:build !ios_extension

// The tests of api_sessions_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of api_sessions_test.go
// builds there.
package sdk

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

func TestSessionActionNeverUsesNewAccountAfterAdmission(t *testing.T) {
	api := newApi(t.Context(), nil, "https://api.test")
	defer testingCloseAndJoin(t, "api", api)
	api.SetByJwt(taggedSessionTestJwt(t, "old-session", ""))
	vc := NewClientSessionViewControllerWithApi(t.Context(), api)
	defer vc.Close()
	admitted := make(chan struct{})
	release := make(chan struct{})
	completed := make(chan struct{})
	vc.testingBeforeSubmit = func() { close(admitted); <-release }
	vc.testingAfterAction = func() { close(completed) }
	var sends atomic.Int32
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		sends.Add(1)
		return nil, errors.New("unexpected request")
	})
	vc.RevokeOtherSessions()
	<-admitted
	api.SetByJwt(taggedSessionTestJwt(t, "new-session", ""))
	close(release)
	<-completed
	// Wait for the action goroutine to leave the admission hook, then directly
	// prove its captured old target fails and cannot select the new credential.
	vc.stateLock.Lock()
	old := vc.state.BulkAction.target
	vc.stateLock.Unlock()
	if _, err := api.sessionOperationFor(t.Context(), "/network/revoke-other-sessions", &RevokeOtherNetworkSessionsArgs{OperationId: newId(connect.NewId())}, old); !errors.Is(err, ErrNetworkCredentialRequired) {
		t.Fatal(err)
	}
	if sends.Load() != 0 {
		t.Fatal("old operation sent under a new account")
	}
}
func TestClientSessionControllerCloseCancelsAndSnapshotsOwnMetadata(t *testing.T) {
	api := newApi(t.Context(), nil, "https://api.test")
	defer testingCloseAndJoin(t, "api", api)
	api.SetByJwt(taggedSessionTestJwt(t, "session", ""))
	started := make(chan struct{})
	cancelled := make(chan struct{})
	api.setHttpGetRaw(func(ctx context.Context, _ string, _ string) ([]byte, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return nil, ctx.Err()
	})
	vc := NewClientSessionViewControllerWithApi(t.Context(), api)
	vc.state.Sessions.Add(&NetworkSessionInfo{SessionId: newId(connect.NewId()), LastUsed: &SessionLastUsed{City: "Chicago"}})
	snapshot := vc.GetSnapshot()
	snapshot.Sessions.Get(0).LastUsed.City = "changed"
	if vc.GetSnapshot().Sessions.Get(0).LastUsed.City != "Chicago" {
		t.Fatal("snapshot aliases mutable metadata")
	}
	vc.Start()
	<-started
	vc.Close()
	vc.Start()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("close did not cancel request")
	}
	if len(api.networkSessionsListeners.Get()) != 0 {
		t.Fatal("closed controller leaked listener")
	}
}
