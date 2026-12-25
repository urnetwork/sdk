//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_storage_move_view_source_js.go -- the move of the network's storage in ur.io's
// page Worker, in a browser that is one of the network's devices. It moves nothing, and
// can go on without a lost device, which it signs.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// Opens the move of the network's storage.
func (self *Sidecar) OpenStorageMoveViewController(api *Api) *SidecarStorageMoveViewController {
	return newSidecarStorageMoveViewController(
		self.ctx,
		newSidecarViewMember(self, api),
		newSidecarStorageMovePageSource(self),
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

func newSidecarStorageMovePageSource(owner *Sidecar) *sidecarStorageMoveServedSource {
	core, _ := owner.viewBackends()
	if core == nil {
		return newSidecarStorageMoveServedSource(func(ctx context.Context) (*sidecar.StorageServedMoves, error) {
			return nil, errSidecarViewUnavailable
		})
	}
	moves := core.StorageMoves()
	source := newSidecarStorageMoveServedSource(moves.Served)
	source.devices, source.planId = moves.ServedDevices, moves.Plan
	source.holds = func() bool {
		status := core.StorageStatus()
		return status.Mode == string(sidecar.StorageModeIsland) && status.HolderThis
	}
	source.without = func(ctx context.Context, migrationId sidecar.Id, leave ...sidecar.Id) error {
		return sidecarStorageMovePresenceError(moves.GoOnWithout(ctx, migrationId, sidecar.SidecarActConfirmed, owner.PagePresenceCheck(ctx), leave...))
	}
	return source
}

// The person closed the passkey's prompt, which they know: no notice says it again.
func sidecarStorageMovePresenceError(err error) error {
	switch {
	case errors.Is(err, errSidecarPresenceRefused), sidecarPresenceIdOf(err) == SidecarPresenceKeyRefused:
		return &sidecar.StorageRefusalError{Code: sidecarStorageCodeNotUnlocked, Message: "the passkey wasn't used"}
	case errors.Is(err, sidecar.ErrSidecarActPresence), errors.Is(err, errSidecarPresenceNoSigner):
		return &sidecar.StorageRefusalError{Code: sidecar.StorageRefusalRefused, Message: "this browser has no passkey that can sign it"}
	}
	return err
}
