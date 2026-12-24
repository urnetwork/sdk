//go:build !ios_extension && (sidecar_http || js)

package sdk

// sidecar_connected_apps_view_none.go -- the Connected apps page where no sidecar
// is linked, as in a page.
// TODO a page's own source: the sites are the server's, so a page may read them
// once it is decided what a browser may reach.

import (
	"context"
)

type sidecarConnectedAppsNoSource struct{}

func newSidecarConnectedAppsViewSource(owner *Sidecar, api *Api) *sidecarConnectedAppsNoSource {
	return &sidecarConnectedAppsNoSource{}
}

func newSidecarConnectedAppsApiSource(ctx context.Context, api *Api) (source sidecarConnectedAppsSource, member sidecarViewMember, end func()) {
	return &sidecarConnectedAppsNoSource{}, newSidecarViewPersonMember(nil, api), func() {}
}

func (self *sidecarConnectedAppsNoSource) sites() ([]byte, error) {
	return []byte(`{"sites":[],"unavailable":[{"part":"sites","code":"` + SidecarViewNotBuilt + `"}]}`), nil
}

func (self *sidecarConnectedAppsNoSource) listen(changed func()) Sub {
	return newSub(func() {})
}

func (self *sidecarConnectedAppsNoSource) refresh() {
}

func (self *sidecarConnectedAppsNoSource) deviceNames(ctx context.Context) (map[string]string, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarConnectedAppsNoSource) revoke(ctx context.Context, scope string, grantId string) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarConnectedAppsNoSource) forget(ctx context.Context, scope string, origin string) error {
	return errSidecarViewNotBuilt()
}
