//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

type testMailIndexerPageStore struct {
	state   *sidecar.SidecarStorageState
	allowed bool
}

func (self *testMailIndexerPageStore) StorageStatus() *sidecar.SidecarStorageState { return self.state }

func (self *testMailIndexerPageStore) CanSetUpMailStore() bool { return self.allowed }

// A browser that holds the network's storage, or whose network keeps it on another device, says so to the screen. While the
// plan isn't known the core still names a hosted store, which is no answer.
func TestMailIndexerPageReadsWhoseTheStorageIs(t *testing.T) {
	for _, test := range []struct {
		name    string
		store   testMailIndexerPageStore
		setup   sidecarDeskStoreSetup
		unknown bool
	}{
		{name: "this browser's", store: testMailIndexerPageStore{state: &sidecar.SidecarStorageState{Mode: string(sidecar.StorageModeIsland), HolderThis: true}},
			setup: sidecarDeskStoreSetup{own: true}},
		{name: "this browser's, and files can move", store: testMailIndexerPageStore{state: &sidecar.SidecarStorageState{Mode: string(sidecar.StorageModeIsland)}, allowed: true},
			setup: sidecarDeskStoreSetup{allowed: true, own: true}},
		{name: "another device's", store: testMailIndexerPageStore{state: &sidecar.SidecarStorageState{Mode: string(sidecar.StorageModeNetwork)}},
			setup: sidecarDeskStoreSetup{own: true}},
		{name: "ours", store: testMailIndexerPageStore{state: &sidecar.SidecarStorageState{Mode: string(sidecar.StorageModeHosted)}}},
		{name: "a plan not known", store: testMailIndexerPageStore{state: &sidecar.SidecarStorageState{Mode: string(sidecar.StorageModeHosted), ModeUnknown: true}}, unknown: true},
		{name: "no answer", unknown: true},
	} {
		setup, err := sidecarMailIndexerPageStoreSetup(&test.store)
		if (err != nil) != test.unknown || setup != test.setup {
			t.Errorf("%s: %+v, %v", test.name, setup, err)
		}
	}
	if _, err := (&sidecarMailIndexerPageSource{sidecarMailOwnerSource: &sidecarMailOwnerSource{owner: &Sidecar{}}}).canSetUpStore(t.Context()); err == nil {
		t.Error("a page with no core knows whose the storage is")
	}
}
