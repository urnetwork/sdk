//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_local_network.go -- the network that the core in this process acts on, for a controller that holds what it
// read to that network.

import (
	"github.com/urnetwork/sidecar"
)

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
