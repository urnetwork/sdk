//go:build !ios_extension

package sdk

// sidecar_storage_move_served.go -- another device's part of a move to a plan's
// hosted storage, as our servers have it.

import (
	"time"

	"github.com/urnetwork/sidecar"
)

// The move as a page shows it that has no part in it. files is what the same answer
// says of the network's files.
func sidecarMigrationOfServed(move *sidecar.StorageServedMove, files string, now time.Time) *SidecarMigration {
	state, partId, waitsFor := move.Shown(now, files)
	return &SidecarMigration{
		MigrationId: sidecarIdOfValue(move.MigrationId), Reason: sidecarMigrationUpgrade, State: string(state),
		Source: SidecarStorageStoreNetwork, SourceName: move.DeviceName, Destination: SidecarStorageStoreHosted,
		Choices: NewSidecarDeviceList(), Repos: NewSidecarMigrationRepoList(), Clashes: NewSidecarMigrationClashList(), Readmit: NewSidecarDeviceList(),
		ByteCount: move.ByteCount, MovedByteCount: move.MovedByteCount, RoomByteCount: -1,
		RepoCount: move.RepoCount, MovedRepoCount: move.MovedRepoCount,
		PartId: partId, WaitsFor: string(waitsFor),
		DriverName: move.DeviceName, DriverPhone: move.Phone, HeardMillis: move.HeardAtMs,
		Lost: move.Lost, LostChanges: move.LostChanges,
	}
}
