//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_storage_view_source_js.go -- sdk.wasm has no Storage(): a browser's own
// store is the page's host to read (DESIGN.md D-SDK-36).

import (
	"context"
)

// Opens Account > Storage.
func (self *Sidecar) OpenStorageViewController(api *Api) *SidecarStorageViewController {
	return newSidecarStorageViewController(self.ctx, nil, sidecarStorageNoSource{}, defaultSidecarViewSettings())
}

type sidecarStorageNoSource struct{}

func (self sidecarStorageNoSource) follow(ctx context.Context, changed func()) {
}

func (self sidecarStorageNoSource) reading() (*sidecarStorageReading, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStorageNoSource) refresh(ctx context.Context) error {
	return errSidecarViewUnavailable
}

func (self sidecarStorageNoSource) owns(ctx context.Context) (bool, error) {
	return false, errSidecarViewUnavailable
}

func (self sidecarStorageNoSource) setCap(ctx context.Context, partId string, byteCount int64) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStorageNoSource) setBackup(ctx context.Context, on bool) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStorageNoSource) export(dir string) {
}
