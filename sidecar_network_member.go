//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_network_member.go -- the member a controller's source opened for, on
// the core or the daemon that it reads from.

import (
	"github.com/urnetwork/sidecar"
)

type sidecarNetworkMember struct {
	owner    *Sidecar
	signedIn sidecarViewMember
	// the two the source reads from, as they were then
	core   *sidecar.Sidecar
	remote sidecarBackend
}

func newSidecarNetworkMember(owner *Sidecar, api *Api) *sidecarNetworkMember {
	core, remote := owner.viewBackends()
	return &sidecarNetworkMember{owner: owner, signedIn: newSidecarViewMember(owner, api), core: core, remote: remote}
}

func (self *sidecarNetworkMember) current() bool {
	core, remote := self.owner.viewBackends()
	return core == self.core && remote == self.remote && self.signedIn.current()
}

// The generation of the enrollment, 0 for none.
func (self *sidecarNetworkMember) generation() int64 {
	if self.core != nil {
		return self.core.Enrollment().Generation
	}
	if self.remote != nil {
		return self.remote.generation()
	}
	return 0
}
