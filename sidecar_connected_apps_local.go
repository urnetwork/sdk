//go:build !ios_extension && !js

package sdk

// sidecar_connected_apps_local.go -- a Sidecar's Connected apps, which follow the
// network that the core on this device is enrolled in. A browser has the account's
// sign-in alone (sidecar_connected_apps_view_js.go).

import (
	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The Connected apps controller for this Sidecar. The same handle is returned after Close.
func (self *Sidecar) ConnectedApps() *SidecarConnectedApps {
	apps, _ := traceWithReturn(func() *SidecarConnectedApps {
		apps, local := func() (*SidecarConnectedApps, *sidecar.Sidecar) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.connectedApps != nil {
				return self.connectedApps, nil
			}
			local := self.local
			if self.closed {
				local = nil
			}
			network := sidecarConnectedAppsLocalNetwork(local)
			if self.remote != nil {
				// the daemon has no part in it: the sites are those of the app's own sign-in
				network = nil
			}
			apps := newSidecarConnectedApps(self.ctx, self, network, defaultSidecarConnectedAppsSettings())
			if self.closed {
				apps.cancel()
			}
			self.connectedApps = apps
			return apps, local
		}()
		if local != nil {
			apps.watchLocalSelection(local)
		}
		return apps
	})
	return apps
}

// Tracks the local identity as the core installs it. The controller samples this reader under its state lock.
// A new sidecar id restarts its generation even when it enrolls in the same network.
func sidecarConnectedAppsLocalNetwork(local *sidecar.Sidecar) func() (string, uint64) {
	type selection struct {
		networkId  sidecar.Id
		sidecarId  sidecar.Id
		generation int64
	}
	var selected selection
	var revision uint64
	return func() (string, uint64) {
		var current selection
		if local != nil {
			if identity := local.Identity(); identity != nil && identity.Generation > 0 {
				if networkId := local.NetworkId(); networkId != nil && *networkId == identity.NetworkId {
					current = selection{networkId: *networkId, sidecarId: identity.SidecarId, generation: identity.Generation}
				}
			}
		}
		if selected != current {
			selected = current
			revision++
		}
		if selected.networkId == (sidecar.Id{}) {
			return "", revision
		}
		return selected.networkId.String(), revision
	}
}

// Reads the current selection after a core state event, even while a transport or app listener waits.
func (self *SidecarConnectedApps) watchLocalSelection(local *sidecar.Sidecar) {
	wake := make(chan struct{}, 1)
	remove := local.AddEventCallback(func(event sidecar.SidecarEvent) {
		if event.Kind == sidecar.SidecarEventState {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	})
	self.stateLock.Lock()
	if self.closedWithLock() {
		self.stateLock.Unlock()
		remove()
		return
	}
	self.removeLocalWatch = remove
	self.stateLock.Unlock()
	go connect.HandleError(func() {
		// Subscribe before the first read to cover an enrollment during attachment.
		for {
			self.refreshScope(false)
			select {
			case <-self.ctx.Done():
				return
			case <-wake:
			}
		}
	})
}
