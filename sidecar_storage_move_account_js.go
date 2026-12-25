//go:build !ios_extension && js && !sidecar_page

package sdk

import (
	"github.com/urnetwork/connect"
)

// What the move's page reads on ur.io's account pages, which load no core
// (sidecar_storage_move_account.go).
type (
	sidecarServedId         = connect.Id
	sidecarServedMove       = accountStorageMove
	sidecarServedMoves      = accountStorageMoves
	sidecarServedMoveDevice = accountStorageMoveDevice
)

const (
	sidecarServedMoveDone   = accountStorageMoveDone
	sidecarServedLogDevices = accountStorageLogDevices
)

// The bound id of an id, nil for the zero id.
func sidecarIdOfValue(id connect.Id) *Id {
	if id == (connect.Id{}) {
		return nil
	}
	return newId([16]byte(id))
}

// The core's client asks nothing here.
func sidecarServedForbidden(err error) bool {
	return false
}

// Nor does anything here go on without a device.
func sidecarServedRefusal(err error) *SidecarResult {
	return nil
}
