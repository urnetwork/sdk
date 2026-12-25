//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_set_up_view_source.go -- the set-up page's host in an app: the account's own sign-in, which mints the client
// that may start the network and names the account's devices, and its presence signer for a later code.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The set-up page of the network that api's person is signed in to. Close it with the page.
func (self *Sidecar) OpenSetUpViewController(api *Api) *SidecarSetUpViewController {
	host := &sidecarSetUpAppHost{owner: self, api: api}
	var source sidecarSetUpSource = newSidecarSetUpCoreSource(self, host)
	if _, remote := self.backends(); remote != nil {
		source = newSidecarSetUpDaemonSource(self, host, remote)
	}
	return newSidecarSetUpViewController(self.ctx, source, newSidecarAccountRowsMember(api))
}

type sidecarSetUpAppHost struct {
	owner *Sidecar
	api   *Api
}

func (self *sidecarSetUpAppHost) mayStart(ctx context.Context) (bool, error) {
	may, err := sidecarMayStartNetwork(ctx, self.api)
	return may, sidecarSetUpAppFailure(err)
}

func (self *sidecarSetUpAppHost) startNetwork(ctx context.Context, keySha256 []byte) error {
	return sidecarSetUpAppFailure(self.owner.startNetwork(ctx, self.api))
}

func (self *sidecarSetUpAppHost) starterName(ctx context.Context, sidecarId string) (string, error) {
	clients, err := self.api.readNetworkClients(ctx, self.api.GetByJwt())
	if err != nil {
		return "", err
	}
	id, err := ParseId(sidecarId)
	if err != nil {
		return "", err
	}
	for _, client := range clients.Clients.getAll() {
		if client.SidecarIds != nil && client.SidecarIds.Contains(id) {
			return sidecarNameOfClient(client), nil
		}
	}
	return "", nil
}

func (self *sidecarSetUpAppHost) presenceCheck() sidecar.SidecarPresenceCheck {
	return sidecarPresenceCheckOf(self.owner.presenceSigner)
}

// Where the store is in this process, OpenStorageRestoreViewController's page takes an export back.
func (self *sidecarSetUpAppHost) restoresExport() bool {
	core, _ := self.owner.backends()
	return core != nil && core.StorageRestoreAloneRun() != nil
}

func sidecarSetUpAppFailure(err error) error {
	var refusal *sidecarChildMintRefusal
	switch {
	case errors.As(err, &refusal) && refusal.code == SidecarCodeNetworkStartSignIn, errors.Is(err, ErrNetworkCredentialRequired):
		return &sidecarSetUpFailure{id: SidecarSetUpErrorSignIn, err: err}
	case errors.As(err, &refusal):
		return &sidecarSetUpFailure{id: SidecarSetUpErrorFailed, err: err}
	}
	return err
}
