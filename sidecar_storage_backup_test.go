//go:build !ios_extension && !js

package sdk

// A phone's island in its OS backup (sidecar_storage_backup.go; FS-147's T2 case on a fake backup service): the
// switch is applied to the island's directory when the app sets its seam, again at each change of the switch or the
// store's mode, and not otherwise; a seam that fails is named unavailable and tried again at the next change; a host
// that is no phone applies nothing; and a phone's host class takes the core's app-host storage settings. Synthetic
// values only.

import (
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// One applied switch.
type testStorageBackupApply struct {
	storeRoot string
	included  bool
}

// A fake OS backup service: records each switch it was asked to apply and answers code.
type testStorageBackupHost struct {
	stateLock sync.Mutex
	applies   []testStorageBackupApply
	code      int32
}

func (self *testStorageBackupHost) ApplyBackup(storeRoot string, included bool) int32 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.applies = append(self.applies, testStorageBackupApply{storeRoot: storeRoot, included: included})
	return self.code
}

func (self *testStorageBackupHost) setCode(code int32) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.code = code
}

func (self *testStorageBackupHost) applied() []testStorageBackupApply {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]testStorageBackupApply{}, self.applies...)
}

func TestSidecarStorageBackupAppliedAtStartAndEachChange(t *testing.T) {
	backend := newTestStorageBackend()
	storage := newTestStorage(t, backend, nil)
	storage.phone = true
	storeRoot := "/state/store/network"
	storage.storeRoot = func() string { return storeRoot }
	listener := newTestStorageListener()
	storage.AddListener(listener)
	storage.Refresh()
	listener.awaitState(t, storage, func(state *testStorageState) bool { return state.Status != nil })

	// the app's seam at its start: the switch the status names, at once
	host := &testStorageBackupHost{}
	storage.SetBackupHost(host)
	if applies := host.applied(); len(applies) != 1 || applies[0] != (testStorageBackupApply{storeRoot: storeRoot, included: true}) {
		t.Fatalf("at the start: %+v", applies)
	}
	if state := testStorageStateOf(t, storage); !state.Backup {
		t.Fatalf("an applied switch is not in the state: %s", storage.State())
	}
	// the same status again applies nothing
	storage.applyStatus(backend.currentStatus())
	if applies := host.applied(); len(applies) != 1 {
		t.Fatalf("an unchanged switch was applied again: %+v", applies)
	}

	// the person turns it off: kept by the core, then taken out of the backup
	callback := newTestEvsCallback[*SidecarResult]()
	storage.SetBackup(false, callback)
	if result, err := callback.await(t); err != nil || !result.Ok {
		t.Fatalf("the switch: %+v %v", result, err)
	}
	if applies := host.applied(); len(applies) != 2 || applies[1].included {
		t.Fatalf("after the switch: %+v", applies)
	}

	// a seam that fails is named, and tried again at the next change
	host.setCode(5)
	storage.applyStatus(&SidecarStorageStatus{Mode: sidecarStorageModeIsland, HolderThis: true, Backup: true})
	state := testStorageStateOf(t, storage)
	if row := state.unavailable(sidecarStoragePartBackup); row == nil || row.Code != "5" || state.Backup {
		t.Fatalf("a failed apply: %s", storage.State())
	}
	host.setCode(0)
	storage.applyStatus(&SidecarStorageStatus{Mode: sidecarStorageModeIsland, HolderThis: true, Backup: true, QueuedCount: 1})
	state = testStorageStateOf(t, storage)
	if applies := host.applied(); len(applies) != 4 || !applies[3].included || state.unavailable(sidecarStoragePartBackup) != nil || !state.Backup {
		t.Fatalf("the retry: %+v %s", applies, storage.State())
	}

	// the island this phone gives to another device stays in the backup until that one has taken it
	storage.applyStatus(&SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, HolderThis: true, Backup: true})
	if applies := host.applied(); len(applies) != 4 {
		t.Fatalf("the given island: %+v", applies)
	}

	// a store another device holds is not the island: the directory comes out of the backup
	storage.applyStatus(&SidecarStorageStatus{Mode: "network", Backup: true})
	if applies := host.applied(); len(applies) != 5 || applies[4].included {
		t.Fatalf("a network store: %+v", applies)
	}

	// a host that is no phone's applies nothing
	desktop := newTestStorage(t, newTestStorageBackend(), nil)
	desktop.storeRoot = func() string { return storeRoot }
	other := &testStorageBackupHost{}
	desktop.SetBackupHost(other)
	desktop.applyStatus(&SidecarStorageStatus{Mode: sidecarStorageModeIsland, HolderThis: true, Backup: true})
	if applies := other.applied(); len(applies) != 0 {
		t.Fatalf("a desktop applied %+v", applies)
	}
}

// A phone's host class holds its island and cache with the core's app-host storage settings and the backup on, on
// any leg; a desktop's keeps the core's own.
func TestSidecarHostClassGivesPhonesTheirStorage(t *testing.T) {
	appHost := sidecar.DefaultSidecarStorageSettings()
	sidecar.ApplyAppHostStorageSettings(appHost)
	for _, class := range []string{SidecarHostClassIos, SidecarHostClassAndroid} {
		settings := DefaultSidecarSettings()
		settings.HostClass = class
		coreSettings := sidecar.DefaultSidecarSettings()
		if _, err := applySidecarHostClass(settings, coreSettings); err != nil {
			t.Fatal(err)
		}
		storage := coreSettings.Storage
		if storage == nil || storage.CacheByteCount != appHost.CacheByteCount || storage.CacheByteCount != 2<<30 ||
			storage.MemoryByteCount != appHost.MemoryByteCount || !storage.OsBackup {
			t.Errorf("%s: %+v", class, storage)
		}
	}
	settings := DefaultSidecarSettings()
	settings.HostClass = SidecarHostClassDesktop
	coreSettings := sidecar.DefaultSidecarSettings()
	before := coreSettings.Storage
	if _, err := applySidecarHostClass(settings, coreSettings); err != nil {
		t.Fatal(err)
	}
	if coreSettings.Storage != before {
		t.Error("a desktop's storage settings changed")
	}
}
