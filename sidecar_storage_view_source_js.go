//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_storage_view_source_js.go -- Account > Storage over the core of
// ur.io's page Worker: where the network's data lives, what this browser keeps
// of it and what waits to be sent. On Community the browser can hold the store
// itself, which is then all it can export: the page asks its Worker for that
// export part by part (js/cmd/sidecarwasm/storage_export_js.go), so nothing here
// starts one. A browser has no backup of its own. Its cap is kept, and its git
// repositories are read and made, as on any other device.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

type sidecarStoragePageSource struct {
	owner    *Sidecar
	thisName sidecarThisName
	sidecarStorageRepositoriesSource
	sidecarStorageKeptCoreSource
}

// Opens Account > Storage. In a browser that is out of the network and
// still keeps its storage it shows that alone, to export it
// (sidecar_storage_signed_out.go).
func (self *Sidecar) OpenStorageViewController(api *Api) *SidecarStorageViewController {
	source := &sidecarStoragePageSource{
		owner: self, sidecarStorageRepositoriesSource: sidecarStorageRepositoriesSource{owner: self},
		sidecarStorageKeptCoreSource: sidecarStorageKeptCoreSource{owner: self},
	}
	source.thisName.readFrom(api)
	member, shown := self.storageViewOf(api, source)
	return newSidecarStorageViewController(self.ctx, member, shown, defaultSidecarViewSettings())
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
	return sidecarStoragePageReadingOf(self.thisName.put(sidecarStorageStatusOf(core.StorageStatus()))), nil
}

// A store that another device holds is exported there.
func sidecarStoragePageReadingOf(status *SidecarStorageStatus) *sidecarStorageReading {
	return &sidecarStorageReading{
		status:   status,
		noExport: status == nil || status.Mode != SidecarStorageStoreIsland || !status.HolderThis,
	}
}

// The core has its status at hand. What api counts it asks for, and tells of.
func (self *sidecarStoragePageSource) refresh(ctx context.Context) error {
	if core, _ := self.owner.viewBackends(); core != nil {
		core.StorageViewed()
		self.thisName.read(ctx, sidecarStorageStatusOf(core.StorageStatus()))
	}
	return nil
}

func (self *sidecarStoragePageSource) owns(ctx context.Context) (bool, error) {
	return false, nil
}

// The core has kept the choice once it answers, and tells of the change. As in
// the apps, the person's press on Save is the confirmed act that it asks for.
func (self *sidecarStoragePageSource) setCap(ctx context.Context, partId string, byteCount int64) (*SidecarResult, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	return sidecarStoragePageCap(core, partId, byteCount)
}

// What of the core keeps this browser's caps: the store's, which the program
// that holds the store follows at once and after each start, and the cache's.
type sidecarStorageCapCore interface {
	SetStorageCap(choice string, byteCount int64, origin sidecar.SidecarActOrigin) error
	SetStorageCache(choice string, byteCount int64) error
}

// The core's own refusal is an answer, and any other error is one that was lost.
func sidecarStoragePageCap(core sidecarStorageCapCore, partId string, byteCount int64) (*SidecarResult, error) {
	choice := "bytes"
	if byteCount == 0 {
		choice = "none"
	}
	var err error
	if partId == SidecarStoragePartCache {
		err = core.SetStorageCache(choice, byteCount)
	} else {
		err = core.SetStorageCap(choice, byteCount, sidecar.SidecarActConfirmed)
	}
	var refusal *sidecar.StorageRefusalError
	switch {
	case err == nil:
		return &SidecarResult{Ok: true}, nil
	case errors.As(err, &refusal):
		return &SidecarResult{Code: refusal.Code, Message: refusal.Message}, nil
	}
	return nil, err
}

func (self *sidecarStoragePageSource) setBackup(ctx context.Context, on bool) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStoragePageSource) export(dir string) {
}
