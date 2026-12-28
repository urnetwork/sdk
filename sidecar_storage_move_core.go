//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"errors"
	"net/http"

	"github.com/urnetwork/sidecar"
)

// What the move's page reads wherever the core is. ur.io's account pages have their own
// (sidecar_storage_move_account.go).
type (
	sidecarServedId         = sidecar.Id
	sidecarServedMove       = sidecar.StorageServedMove
	sidecarServedMoves      = sidecar.StorageServedMoves
	sidecarServedMoveDevice = sidecar.StorageMoveDevice
)

const (
	sidecarServedMoveDone   = string(sidecar.SidecarMigrationDone)
	sidecarServedLogDevices = sidecar.StorageServedLogDevices
)

// Whether the core's client was told that this person may not read it.
func sidecarServedForbidden(err error) bool {
	var refusal *sidecar.SidecarApiError
	return errors.As(err, &refusal) && refusal.Status == http.StatusForbidden
}

// Why the network can't go on without a device, nil for no refusal.
func sidecarServedRefusal(err error) *SidecarResult {
	refusal := sidecar.StorageActRefusal(err)
	if refusal == nil {
		return nil
	}
	return &SidecarResult{Code: refusal.Code, Message: refusal.Message, left: sidecarStorageLeftOf(err)}
}
