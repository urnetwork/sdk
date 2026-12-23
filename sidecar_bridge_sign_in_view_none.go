//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_bridge_sign_in_view_none.go -- a public name's sign-in where no sidecar
// is linked, as in a page.
// TODO a page's own source, once it is decided what a browser may reach.

import (
	"context"
)

type sidecarBridgeSignInNoSource struct{}

func newSidecarBridgeSignInViewSource(owner *Sidecar, api *Api) *sidecarBridgeSignInNoSource {
	return &sidecarBridgeSignInNoSource{}
}

func (self *sidecarBridgeSignInNoSource) names() ([]byte, bool) {
	return []byte(`{"endpoints":[],"unavailable":{"code":"` + SidecarViewNotBuilt + `"}}`), true
}

func (self *sidecarBridgeSignInNoSource) listen(changed func()) Sub {
	return newSub(func() {})
}

func (self *sidecarBridgeSignInNoSource) refresh() {
}

func (self *sidecarBridgeSignInNoSource) setInvites(ctx context.Context, name string, emails []string) (*sidecarBridgeSignInAnswer, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarBridgeSignInNoSource) setRoutes(ctx context.Context, name string, routesJson []byte) (*sidecarBridgeSignInAnswer, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarBridgeSignInNoSource) settle(ctx context.Context, name string, routesJson []byte) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarBridgeSignInNoSource) setSignIn(ctx context.Context, name string, audience string, visitorsPay string) (*sidecarBridgeSignInAnswer, error) {
	return nil, errSidecarViewNotBuilt()
}
