//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"errors"
	"testing"
)

// The app's own reading of whose the network's storage is: a storage that doesn't run, can't be read or doesn't know the
// plan yet is an error, never a network whose storage is ours.
func TestMailIndexerAppReadsWhoseTheStorageIs(t *testing.T) {
	for _, test := range []struct {
		name    string
		status  *SidecarStorageStatus
		err     error
		own     bool
		unknown bool
	}{
		{name: "this device's", status: &SidecarStorageStatus{Mode: SidecarStorageStoreIsland, HolderThis: true}, own: true},
		{name: "another device's", status: &SidecarStorageStatus{Mode: SidecarStorageStoreNetwork}, own: true},
		{name: "ours", status: &SidecarStorageStatus{Mode: SidecarStorageStoreHosted}},
		{name: "a plan not known", status: &SidecarStorageStatus{}, unknown: true},
		{name: "one that can't be read", err: errors.New("the daemon is away"), unknown: true},
	} {
		backend := newTestStorageBackend()
		backend.statusValue = test.status
		backend.setErr("status", test.err)
		source := &sidecarMailOwnerSource{owner: &Sidecar{ctx: t.Context(), storage: newTestStorage(t, backend, nil)}}
		setup, err := source.canSetUpStore(t.Context())
		if (err != nil) != test.unknown || setup.own != test.own || setup.allowed {
			t.Errorf("%s: %+v, %v", test.name, setup, err)
		}
	}
	if _, err := (&sidecarMailOwnerSource{owner: &Sidecar{ctx: t.Context()}}).canSetUpStore(t.Context()); err == nil {
		t.Error("a storage that doesn't run was read")
	}
}
