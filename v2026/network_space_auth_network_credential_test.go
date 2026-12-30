// Paired reset must retire the admin credential at the same boundary as the
// primary API token. Public requests and real session actions prove the effect.
package sdk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The request seam records authorization without any socket or credential log.
// A checked reset's contract includes a live API holding its saved admin token.
func TestPairedResetClearsNetworkCredentialBeforeAdminRequest(t *testing.T) {
	fixture := testingPairedAuthSpace(t)
	fixture.seedDistinctLogin(t)
	fixture.api.SetByJwt(fixture.adminJwt)
	var sends atomic.Int32
	fixture.api.setHttpGetRaw(func(_ context.Context, _ string, byJwt string) ([]byte, error) {
		sends.Add(1)
		if byJwt != fixture.adminJwt {
			t.Error("admin request selected an unexpected credential")
		}
		return []byte(`{}`), nil
	})
	request := func() error {
		return awaitApiCall(func(callback connect.ApiCallback[*NetworkClientsResult]) {
			fixture.api.GetNetworkClients(callback)
		})
	}
	if err := request(); err != nil || sends.Load() != 1 {
		t.Fatal("healthy admin request did not reach the isolated transport")
	}
	result, err := fixture.networkSpace.ResetLocalStateIfCurrent(testingPairedAuthSnapshot(t, fixture))
	if err != nil || result == nil || !result.GetReset() {
		t.Fatal("current paired auth did not reset")
	}
	if err := request(); !errors.Is(err, ErrNetworkCredentialRequired) || sends.Load() != 1 {
		t.Error("accepted reset still sent an admin request with the old sign-in")
	}
	if fixture.api.GetByJwt() != "" || fixture.api.HasNetworkCredential() ||
		!testingPairedAuthSnapshot(t, fixture).GetEmpty() {
		t.Error("accepted reset retained part of the current sign-in")
	}
}

// A failure before destructive work remains an operational error. The reset
// fix must not retire the account merely because its preserved keys are unreadable.
func TestPairedResetReadFailureKeepsNetworkCredential(t *testing.T) {
	fixture := testingPairedAuthSpace(t)
	fixture.seedDistinctLogin(t)
	fixture.api.SetByJwt(fixture.adminJwt)
	snapshot := testingPairedAuthSnapshot(t, fixture)
	if err := os.Mkdir(filepath.Join(fixture.localState.localStorageDir, ".device_local_key_material"), LocalStorageDirectoryPermissions); err != nil {
		t.Fatal("could not prepare the synthetic key-read failure")
	}
	var sends atomic.Int32
	fixture.api.setHttpGetRaw(func(_ context.Context, _ string, byJwt string) ([]byte, error) {
		sends.Add(1)
		if byJwt != fixture.adminJwt {
			t.Error("operational failure changed the selected admin credential")
		}
		return []byte(`{}`), nil
	})
	result, err := fixture.networkSpace.ResetLocalStateIfCurrent(snapshot)
	if err == nil || result != nil {
		t.Fatal("unreadable preserved keys authorized destructive cleanup")
	}
	requestErr := awaitApiCall(func(callback connect.ApiCallback[*NetworkClientsResult]) {
		fixture.api.GetNetworkClients(callback)
	})
	if requestErr != nil || sends.Load() != 1 || !fixture.api.HasNetworkCredential() ||
		fixture.api.GetByJwt() != fixture.adminJwt {
		t.Error("failed reset retired the still-current sign-in")
	}
}
