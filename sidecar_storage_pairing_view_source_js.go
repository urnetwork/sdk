//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_storage_pairing_view_source_js.go -- a browser's own store does not
// pair (DESIGN.md D-SDK-40).

import (
	"context"
)

// Opens Paired devices.
func (self *Sidecar) OpenStoragePairingViewController(api *Api) *SidecarStoragePairingViewController {
	return newSidecarStoragePairingViewController(self.ctx, nil, sidecarStoragePairingNoSource{}, defaultSidecarViewSettings(), defaultSidecarListSettings())
}

type sidecarStoragePairingNoSource struct{}

func (self sidecarStoragePairingNoSource) follow(ctx context.Context, changed func()) {
}

func (self sidecarStoragePairingNoSource) refresh(ctx context.Context) error {
	return errSidecarViewUnavailable
}

func (self sidecarStoragePairingNoSource) owns(ctx context.Context) (bool, error) {
	return false, errSidecarViewUnavailable
}

func (self sidecarStoragePairingNoSource) reading() (*sidecarPairingReading, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStoragePairingNoSource) open(ctx context.Context) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStoragePairingNoSource) offer(ctx context.Context, row *SidecarStoragePairingRow) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStoragePairingNoSource) confirm(ctx context.Context, row *SidecarStoragePairingRow, matches bool) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStoragePairingNoSource) unpair(ctx context.Context, row *SidecarStoragePairingRow) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}
