//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_storage_enclave_view_source.go -- the network's storage in an enclave over one Sidecar's CloudSetup(), on its
// core or its daemon (storage.enclave, storage.enclave.unlock).

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// Opens the line of the network's storage in an enclave, for a page elsewhere.
func (self *Sidecar) OpenStorageEnclaveViewController(api *Api) *SidecarStorageEnclaveViewController {
	member := newSidecarViewMember(self, api)
	return newSidecarStorageEnclaveViewController(
		self.Support().ctx(),
		member,
		&sidecarCloudCoreSource{owner: self, memberId: sidecarViewMemberId(member)},
		defaultSidecarViewSettings(),
	)
}

// Where the network's storage in an enclave stands, from either backend.
func (self *SidecarCloudSetup) storageEnclave(ctx context.Context) (*sidecar.EnclaveStoreStatus, error) {
	wizard, remote, err := self.backend()
	if err != nil {
		return nil, err
	}
	if remote == nil {
		return wizard.EnclaveStore(ctx)
	}
	status := &sidecar.EnclaveStoreStatus{}
	return status, remote.call(ctx, sidecarControlMethodStorageEnclave, &sidecarControlCloudStackParams{Network: sidecarSupportNetwork(remote)}, false, status)
}

// The person's yes that opens stackId's storage again. The steps after it are the Sidecar's or the daemon's own.
func (self *SidecarCloudSetup) unlockStorageEnclave(ctx context.Context, stackId sidecar.Id) error {
	wizard, remote, err := self.backend()
	if err != nil {
		return err
	}
	if remote != nil {
		params := &sidecarControlCloudStackParams{Network: sidecarSupportNetwork(remote), StackId: &stackId}
		return sidecarCloudCall(self.ctx(), remote, self.settings.ActCallTimeout, sidecarControlMethodStorageEnclaveUnlock, params, true, &sidecar.CloudCreateResult{})
	}
	// the steps go on when the page that asked closes, and a question on that page ends with it
	actCtx := sidecarCloudLettingIn(self.owner, self.ctx())
	if view := ctx.Value(sidecarViewOpenKey{}); view != nil {
		actCtx = context.WithValue(actCtx, sidecarViewOpenKey{}, view)
	}
	if self.args != nil && self.args.presence != nil {
		actCtx = sidecar.WithEnclavePresence(actCtx, self.args.presence)
	}
	_, err = wizard.UnlockEnclaveStore(actCtx, stackId)
	return err
}

// See sidecarStorageEnclaveViewSource.
func (self *sidecarCloudCoreSource) storageEnclave(ctx context.Context) (*sidecarStorageEnclaveReading, error) {
	setup, err := self.setup()
	if err != nil {
		return nil, err
	}
	status, err := sidecarCloudUntil(ctx, func() (*sidecar.EnclaveStoreStatus, error) { return setup.storageEnclave(ctx) })
	if err != nil {
		return nil, err
	}
	reading := &sidecarStorageEnclaveReading{
		held: status.Held, locked: status.Locked, silent: status.Silent, opens: status.Opens, running: status.Running, renews: status.Renews,
		endsSoon: status.EndsSoon, ended: status.Ended,
		pending: status.Pending, cloudId: status.Cloud, errorId: status.Code, errorText: sidecarCloudReasonText(status.Code, status.Message),
		endsAtMillis: status.EndsMs,
	}
	if status.StackId != nil {
		reading.key = status.StackId.String()
	}
	if status.Code == SidecarStorageEnclaveErrorOtherHolder {
		// without it the line says why the storage stayed closed, and Unlock asks again
		reading.otherHolder, _ = self.owner.storageOtherHolder(ctx)
	}
	return reading, nil
}

// See sidecarStorageEnclaveViewSource.
func (self *sidecarCloudCoreSource) holderLost(ctx context.Context, key string) error {
	return self.owner.storageHolderLost(ctx, key)
}

// See sidecarStorageEnclaveViewSource.
func (self *sidecarCloudCoreSource) unlockStorageEnclave(ctx context.Context, key string) error {
	setup, err := self.setup()
	if err != nil {
		return err
	}
	stackId, err := sidecar.ParseId(key)
	if err != nil {
		return &sidecarCloudRefusal{id: sidecar.CloudCodeInvalid}
	}
	return sidecarCloudRefusalOf(setup.unlockStorageEnclave(ctx, stackId))
}
