//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_set_up_view_source_js.go -- the set-up page's host in ur.io's page Worker. The browser runs on a client of the
// account's own from its sign-in on, so it starts the network on that one. The Worker has no sign-in and no
// authenticator: the page says who may start, asks for the person's presence before WroteDown, Later and, with OwnStore,
// SetUp, and reads the starter's name in the account's devices, by StarterSidecarId.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The set-up page of the browser's network. mayStart says that the person signed in to the page may start it: anybody in
// a personal network, and a Team's Owner. check is the page's presence ceremony, which a new code needs once this browser
// has a presence key of its own; nil where the page has none.
func (self *Sidecar) OpenSetUpViewController(mayStart bool, check sidecar.SidecarPresenceCheck) *SidecarSetUpViewController {
	host := &sidecarSetUpPageHost{owner: self, may: mayStart, check: check}
	return newSidecarSetUpViewController(self.ctx, newSidecarSetUpCoreSource(self, host), newSidecarViewMember(self, nil))
}

// The whole snapshot, whatever version the page has.
func (self *SidecarSetUpViewController) GetSnapshotSince(version int64) *SidecarSetUpSnapshot {
	return self.GetSnapshot()
}

type sidecarSetUpPageHost struct {
	owner *Sidecar
	may   bool
	check sidecar.SidecarPresenceCheck
}

func (self *sidecarSetUpPageHost) mayStart(ctx context.Context) (bool, error) {
	return self.may, nil
}

func (self *sidecarSetUpPageHost) startNetwork(ctx context.Context, keySha256 []byte) error {
	local, _ := self.owner.backends()
	if local == nil {
		return sidecar.ErrSidecarClosed
	}
	return local.StartNetwork(ctx, sidecar.SidecarActConfirmed, func(context.Context) (*sidecar.SidecarAuthClientResult, error) {
		return nil, sidecar.ErrSidecarEnrolled
	})
}

func (self *sidecarSetUpPageHost) starterName(ctx context.Context, sidecarId string) (string, error) {
	return "", nil
}

func (self *sidecarSetUpPageHost) presenceCheck() sidecar.SidecarPresenceCheck {
	return self.check
}

func (self *sidecarSetUpPageHost) restoresExport() bool {
	return true
}
