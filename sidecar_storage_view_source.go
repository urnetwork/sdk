//go:build !ios_extension && !js

package sdk

// sidecar_storage_view_source.go -- Account > Storage over one Sidecar's
// Storage().

import (
	"context"
)

type sidecarStoragePageSource struct {
	sidecarStorageCoreSource
	sidecarStorageRepositoriesSource
	sidecarStorageKeptCoreSource
}

// Opens Account > Storage for the member signed in to api. It shows nothing once
// they are not. On a device that is out of the network and still keeps its
// storage it shows that alone, to export it (sidecar_storage_signed_out.go).
func (self *Sidecar) OpenStorageViewController(api *Api) *SidecarStorageViewController {
	self.thisName.readFrom(api)
	member, source := self.storageViewOf(api, &sidecarStoragePageSource{
		sidecarStorageCoreSource{owner: self}, sidecarStorageRepositoriesSource{owner: self}, sidecarStorageKeptCoreSource{owner: self},
	})
	return newSidecarStorageViewController(self.Support().ctx(), member, source, defaultSidecarViewSettings())
}

// See sidecarStorageViewSource.
func (self *sidecarStoragePageSource) reading() (*sidecarStorageReading, error) {
	view, err := self.now()
	if view == nil {
		return nil, err
	}
	reading := sidecarStorageReadingOf(view)
	owner := self.sidecarStorageCoreSource.owner
	reading.joined = owner.StorageStartId() == SidecarStorageStartJoined
	if core, _ := owner.viewBackends(); core != nil {
		reading.keysMissing = core.StorageKeysMissing()
	}
	return reading, err
}

func sidecarStorageReadingOf(view *sidecarStorageView) *sidecarStorageReading {
	status := view.Status
	reading := &sidecarStorageReading{
		status:    status,
		canPair:   view.PairingControls != nil,
		exportDir: view.exportDir,
	}
	for _, part := range view.Unavailable {
		if !part.isAnswer() {
			reading.unreadPartIds = append(reading.unreadPartIds, part.Part)
		}
	}
	// the store that this device holds: its island, which is the network's while it goes over to the store indexer named
	holds := status.HolderThis && !status.Clearable && (status.Mode == SidecarStorageStoreIsland || status.Mode == SidecarStorageStoreNetwork)
	if view.backupHosted && holds {
		reading.backup = &SidecarStorageBackup{
			On:      status.Backup,
			Applied: view.backupTold && view.BackupApplied == status.Backup,
		}
	}
	if export := view.Export; export != nil {
		reading.export = &SidecarStorageExport{
			StateId:          export.State,
			ObjectCount:      export.ObjectCount,
			ByteCount:        export.ByteCount,
			WrittenByteCount: export.WrittenByteCount,
			KeptByteCount:    export.KeptByteCount,
			LeftOutCount:     export.LeftOutCount,
			ErrorId:          export.Code,
			ErrorText:        sidecarShownText(export.Message),
		}
	}
	return reading
}

// See sidecarStorageViewSource.
func (self *sidecarStoragePageSource) setCap(ctx context.Context, partId string, byteCount int64) (*SidecarResult, error) {
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		if partId == SidecarStoragePartCache {
			storage.SetCacheCap(byteCount, callback)
		} else {
			storage.SetCap(byteCount, callback)
		}
	})
}

// See sidecarStorageViewSource.
func (self *sidecarStoragePageSource) setBackup(ctx context.Context, on bool) (*SidecarResult, error) {
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.SetBackup(on, callback)
	})
}

// See sidecarStorageViewSource. How it goes is in the reading.
func (self *sidecarStoragePageSource) export(dir string) {
	if storage := self.sidecarStorageCoreSource.owner.Storage(); storage != nil {
		storage.Export(dir, nil)
	}
}
