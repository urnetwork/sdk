//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

// Where a device stands with its network's first record (§7.9; INTEGRATION.md START-1; owner decision 1148; the core's
// identity_network_start.go). Any app can start its person's network. Opening Burner, Bot or Storage offers it, on
// SidecarSetUpViewController's page, and nothing starts a network without the person's act there.

package sdk

import "github.com/urnetwork/sidecar"

// Where this device stands with its network's first record (GetNetworkStart), beside "" for a network that has one or
// whose log was not read yet. Keep these untyped so gomobile exports them on every app platform.
const (
	// nobody started the network
	SidecarNetworkStartAbsent = "absent"
	// this device was asked to, and hasn't seen it started
	SidecarNetworkStartAsked = "asked"
	// it is started, and this device goes back to its app's own client
	SidecarNetworkStartReturn = "return"
)

// A SidecarNetworkStart* value, "" for none. A daemon's is as of its last status.
func (self *Sidecar) GetNetworkStart() string {
	local, remote := self.backends()
	if local != nil {
		return string(local.NetworkStart())
	}
	row, _ := sidecarNetworkRowOf(remote)
	switch row.NetworkStart {
	case SidecarNetworkStartAbsent, SidecarNetworkStartAsked, SidecarNetworkStartReturn:
		return row.NetworkStart
	}
	return ""
}

// The daemon's status row of the followed network, false where remote has none.
func sidecarNetworkRowOf(remote sidecarBackend) (sidecarControlNetworkStatus, bool) {
	if rows, ok := remote.(interface {
		networkRow() (sidecarControlNetworkStatus, bool)
	}); ok {
		return rows.networkRow()
	}
	return sidecarControlNetworkStatus{}, false
}

// Whether another device than this one started the network, and its sidecar id, "" while that isn't known.
func (self *Sidecar) networkStarter(local *sidecar.Sidecar) (sidecarId string, other bool) {
	id, ok := local.NetworkStarter()
	if !ok {
		return "", false
	}
	identity := local.Identity()
	return id.String(), identity != nil && identity.SidecarId != id
}
