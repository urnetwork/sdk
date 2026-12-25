//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_storage_move_page_js.go -- the move of the network's storage on ur.io by the
// person's own sign-in, for a browser that isn't set up: the storage may be on a phone
// alone. Going on without a lost device is a removal, which one of the network's
// devices signs (sidecar_storage_move_view_source_js.go).

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// Opens the move of the network's storage, for the person signed in to this Api.
func (self *Api) OpenSidecarStorageMoveViewController() *SidecarStorageMoveViewController {
	return newSidecarStorageMoveViewController(
		self.ctx,
		newSidecarViewPersonMember(nil, self),
		newSidecarStorageMoveServedSource(self.storageServedMoves),
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

// GET /network/storage/move: how far each device is, and which one holds the storage.
func (self *Api) storageServedMoves(ctx context.Context) (*sidecar.StorageServedMoves, error) {
	body, err := self.teamGet(ctx, self.apiUrl+"/network/storage/move")
	if err != nil {
		return nil, err
	}
	served := &sidecar.StorageServedMoves{}
	if err := json.Unmarshal(body, served); err != nil {
		return nil, err
	}
	return served, nil
}
