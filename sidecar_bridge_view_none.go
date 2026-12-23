//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_bridge_view_none.go -- Account › Bridge where no sidecar is linked, as
// in a page: every read answers that this build has none.
// TODO a page's own source, once it is decided what a browser may reach.

import (
	"context"
)

type sidecarBridgeNoSource struct{}

func newSidecarBridgeViewSource(owner *Sidecar, api *Api) *sidecarBridgeNoSource {
	return &sidecarBridgeNoSource{}
}

func (self *sidecarBridgeNoSource) list(ctx context.Context) ([]byte, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarBridgeNoSource) network() (string, string) {
	return "", ""
}

func (self *sidecarBridgeNoSource) deviceId() string {
	return ""
}

func (self *sidecarBridgeNoSource) disclosure(ctx context.Context) (*SidecarDisclosureText, bool, error) {
	return nil, false, errSidecarViewNotBuilt()
}

func (self *sidecarBridgeNoSource) listenDisclosure(changed func()) Sub {
	return newSub(func() {})
}

func (self *sidecarBridgeNoSource) openDisclosure(ctx context.Context, text *SidecarDisclosureText) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarBridgeNoSource) acknowledgeDisclosure(ctx context.Context, text *SidecarDisclosureText) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarBridgeNoSource) follow(changed func(), asked func()) (Sub, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarBridgeNoSource) askDevices(ctx context.Context) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarBridgeNoSource) planRule(ctx context.Context, deviceId string, kind string, proto string, port int64) ([]byte, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarBridgeNoSource) addRule(ctx context.Context, planId string) ([]byte, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarBridgeNoSource) hideDevice(ctx context.Context, hide bool) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarBridgeNoSource) hidePort(ctx context.Context, proto string, port int64, hide bool) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarBridgeNoSource) labelPort(ctx context.Context, proto string, port int64, text string, serviceType string) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarBridgeNoSource) confirmDevice(ctx context.Context) error {
	return errSidecarViewNotBuilt()
}
