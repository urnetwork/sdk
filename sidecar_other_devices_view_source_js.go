//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_other_devices_view_source_js.go -- sdk.wasm links no core: the page's
// own host reads the devices and signs.

import (
	"context"
)

// Opens Other devices.
func (self *Sidecar) OpenOtherDevicesViewController(api *Api) *SidecarOtherDevicesViewController {
	return newSidecarOtherDevicesViewController(self.ctx, nil, sidecarOtherDevicesNoSource{}, defaultSidecarViewSettings(), defaultSidecarListSettings())
}

type sidecarOtherDevicesNoSource struct{}

func (self sidecarOtherDevicesNoSource) follow(ctx context.Context, changed func()) {
}

func (self sidecarOtherDevicesNoSource) devices(ctx context.Context) ([]*SidecarDevice, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarOtherDevicesNoSource) preview(ctx context.Context, device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan {
	return nil
}

func (self sidecarOtherDevicesNoSource) revoke(ctx context.Context, plan *SidecarRevokePlan, keyIds [][]byte) *SidecarResult {
	return nil
}

func (self sidecarOtherDevicesNoSource) hasPresence() bool {
	return false
}
