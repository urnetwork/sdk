//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_storage_view_source_js.go -- Account > Storage over the core of
// ur.io's page Worker: where the network's data lives, what this browser keeps
// of it and what waits to be sent. On Community the browser can hold the store
// itself, which is then all it can export: the page asks its Worker for that
// export part by part (js/cmd/sidecarwasm/storage_export_js.go), so nothing here
// starts one. A browser has no backup of its own, and its cap is the core's. Its
// git repositories are read and made as on any other device.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

type sidecarStoragePageSource struct {
	owner *Sidecar
	sidecarStorageRepositoriesSource
}

// Opens Account > Storage.
func (self *Sidecar) OpenStorageViewController(api *Api) *SidecarStorageViewController {
	return newSidecarStorageViewController(
		self.ctx,
		newSidecarViewMember(self, api),
		&sidecarStoragePageSource{owner: self, sidecarStorageRepositoriesSource: sidecarStorageRepositoriesSource{owner: self}},
		defaultSidecarViewSettings(),
	)
}

func (self *sidecarStoragePageSource) follow(ctx context.Context, changed func()) {
	if core, _ := self.owner.viewBackends(); core != nil {
		remove := core.AddEventCallback(func(event sidecar.SidecarEvent) {
			if event.Storage != nil {
				changed()
			}
		})
		context.AfterFunc(ctx, remove)
	}
	changed()
}

func (self *sidecarStoragePageSource) reading() (*sidecarStorageReading, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	return sidecarStoragePageReadingOf(sidecarStorageStatusOf(core.StorageStatus())), nil
}

// A store that another device holds is exported there.
func sidecarStoragePageReadingOf(status *SidecarStorageStatus) *sidecarStorageReading {
	return &sidecarStorageReading{
		status:   status,
		noExport: status == nil || status.Mode != SidecarStorageStoreIsland || !status.HolderThis,
	}
}

// The core tells of each change, and has its status at hand.
func (self *sidecarStoragePageSource) refresh(ctx context.Context) error {
	return nil
}

func (self *sidecarStoragePageSource) owns(ctx context.Context) (bool, error) {
	return false, nil
}

func (self *sidecarStoragePageSource) setCap(ctx context.Context, partId string, byteCount int64) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStoragePageSource) setBackup(ctx context.Context, on bool) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStoragePageSource) export(dir string) {
}
