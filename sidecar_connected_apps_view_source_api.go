//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_connected_apps_view_source_api.go -- the Connected apps page over an Api
// alone, as in a browser: the sites are the account's, so whoever is signed in may
// end what they allowed, and no device needs to be set up for it.

import (
	"context"
	"sync"
)

func newSidecarConnectedAppsApiSource(ctx context.Context, api *Api) *sidecarConnectedAppsCoreSource {
	apps := &sidecarConnectedAppsOfApi{ctx: ctx, api: api}
	return newSidecarConnectedAppsCoreSource(apps.hold, api)
}

// The sites of one Api, kept from the first use of them to the last: while the page
// is shown, and until a change that was sent is answered.
type sidecarConnectedAppsOfApi struct {
	ctx context.Context
	api *Api

	stateLock sync.Mutex
	apps      *SidecarConnectedApps
	useCount  int
}

func (self *sidecarConnectedAppsOfApi) hold() (*SidecarConnectedApps, func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.useCount == 0 {
		self.apps = newSidecarConnectedApps(self.ctx, nil, self.network, defaultSidecarConnectedAppsSettings())
	}
	self.useCount += 1
	apps := self.apps
	return apps, sync.OnceFunc(func() {
		last := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.useCount -= 1
			return self.useCount == 0
		}()
		if last {
			apps.close()
		}
	})
}

// The network of the sign-in: there is no device here whose network could be
// another. The sign-in's own generation tells one from the next.
func (self *sidecarConnectedAppsOfApi) network() (string, uint64) {
	claims, _ := unverifiedCredentialClaims(self.api.networkCredential())
	text, _ := claims["network_id"].(string)
	networkId := parseConnectedAppsId(text)
	if networkId == nil {
		return "", 0
	}
	return networkId.String(), 0
}
