//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_storage_other_holder_source.go -- the question of sidecar_storage_other_holder.go over the backend of the page of
// the full copies, for the other two pages.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

func (self *Sidecar) storageOtherHolder(ctx context.Context) (SidecarStorageOtherHolder, error) {
	page, err := self.storagePages(nil).copies(ctx)
	if err != nil {
		return SidecarStorageOtherHolder{}, err
	}
	return sidecarStorageOtherHolderOf(page), nil
}

func (self *Sidecar) storageHolderLost(ctx context.Context, key string) error {
	holderId, err := sidecar.ParseId(key)
	if err != nil {
		return err
	}
	return self.storagePages(nil).copiesAct(ctx, &sidecar.StorageCopiesAct{Act: sidecar.StorageCopiesActHolderLost, SidecarId: &holderId})
}
