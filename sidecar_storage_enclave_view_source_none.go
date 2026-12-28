//go:build !ios_extension && sidecar_http && !js

package sdk

// sidecar_storage_enclave_view_source_none.go -- a build whose core sets up no cloud: it has no line of an enclave's.

import (
	"context"
)

// Opens the line of the network's storage in an enclave.
func (self *Sidecar) OpenStorageEnclaveViewController(api *Api) *SidecarStorageEnclaveViewController {
	return newSidecarStorageEnclaveViewController(self.ctx, nil, sidecarCloudNoSource{}, defaultSidecarViewSettings())
}

func (self sidecarCloudNoSource) storageEnclave(ctx context.Context) (*sidecarStorageEnclaveReading, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) holderLost(ctx context.Context, key string) error {
	return errSidecarViewUnavailable
}

func (self *Sidecar) storageOtherHolder(ctx context.Context) (SidecarStorageOtherHolder, error) {
	return SidecarStorageOtherHolder{}, errSidecarViewUnavailable
}

func (self *Sidecar) storageHolderLost(ctx context.Context, key string) error {
	return errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) unlockStorageEnclave(ctx context.Context, key string) error {
	return errSidecarViewUnavailable
}
