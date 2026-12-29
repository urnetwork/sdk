//go:build !ios_extension

// The tests of network_space_auth_network_credential_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of network_space_auth_network_credential_test.go
// builds there.
package sdk

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

// Hold an actual controller action before submission. Reset must invalidate
// its captured network generation even though no replacement login follows.
func TestPairedResetSupersedesCapturedSessionAction(t *testing.T) {
	fixture := testingPairedAuthSpace(t)
	fixture.seedDistinctLogin(t)
	fixture.api.SetByJwt(fixture.adminJwt)
	var sends atomic.Int32
	fixture.api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		sends.Add(1)
		return nil, errors.New("unexpected retired session operation")
	})
	fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		return []byte(`{"generation":"synthetic-generation","event_id":1}`), nil
	})
	controller := NewClientSessionViewControllerWithApi(t.Context(), fixture.api)
	t.Cleanup(controller.Close)
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	var releaseOnce sync.Once
	resume := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(resume)
	controller.testingBeforeSubmit = func() { close(entered); <-release }
	controller.testingAfterAction = func() { close(done) }
	controller.RevokeOtherSessions()
	testingAwaitAuthBoundary(t, entered)
	result, err := fixture.networkSpace.ResetLocalStateIfCurrent(testingPairedAuthSnapshot(t, fixture))
	if err != nil || result == nil || !result.GetReset() {
		t.Fatal("current paired auth did not reset while the action was held")
	}
	resume()
	testingAwaitAuthBoundary(t, done)
	if sends.Load() != 0 {
		t.Error("session action admitted before reset used the retired admin credential")
	}
	controller.stateLock.Lock()
	target := controller.state.BulkAction.target
	controller.stateLock.Unlock()
	if _, current := fixture.api.currentNetworkTarget(target); current {
		t.Error("accepted reset retained the captured network generation")
	}
}
