//go:build !ios_extension && js && sidecar_page && !sidecar_page_whole

package sdk

// sidecar_storage_move_view_source_part_js.go -- the move's page in the page program that
// opens no store itself. It shows what our servers know, and can go on without a lost
// device, which it signs. Where the storage is this browser's own, the person who opens
// the move, or goes on with it, has the page start anew with the program that can move it.
// Nothing is recorded or moved by that, and nothing starts it but the person.

import (
	"context"
	"slices"

	"github.com/urnetwork/sidecar"
)

// The code of a move whose program didn't start in this browser when it was last run.
const sidecarStorageMoveProgramFailed = "PROGRAM_FAILED"

type sidecarStorageMovePartSource struct {
	*sidecarStorageMoveServedSource
	owner *Sidecar
	moves *sidecar.StorageMoves

	// why the other program didn't start when the person last asked for it, a
	// SidecarStorageMoveBlocked* value, with what stands in the way and what is missing.
	// Under stateLock
	blocked          string
	blockedName      string
	missingByteCount int64
}

func newSidecarStorageMovePageSource(owner *Sidecar) sidecarStorageMoveViewSource {
	core, _ := owner.viewBackends()
	if core == nil {
		return newSidecarStorageMoveServedSource(func(ctx context.Context) (*sidecar.StorageServedMoves, error) {
			return nil, errSidecarViewUnavailable
		})
	}
	moves := core.StorageMoves()
	source := newSidecarStorageMoveServedSource(moves.Served)
	source.devices, source.planId, source.signOut = moves.ServedDevices, moves.Plan, moves.LostSignOut
	source.holds = func() bool {
		status := core.StorageStatus()
		return status.Mode == string(sidecar.StorageModeIsland) && status.HolderThis
	}
	source.without = func(ctx context.Context, migrationId sidecar.Id, leave ...sidecar.Id) error {
		return sidecarStorageMovePresenceError(moves.GoOnWithout(ctx, migrationId, sidecar.SidecarActConfirmed, owner.PagePresenceCheck(ctx), leave...))
	}
	return &sidecarStorageMovePartSource{sidecarStorageMoveServedSource: source, owner: owner, moves: moves}
}

// Has the page start anew with the other program, on the person's word: it doesn't return
// then. Otherwise the page says why not, with no notice beside it.
func (self *sidecarStorageMovePartSource) runWhole(ctx context.Context) (*SidecarResult, error) {
	blocked, name, missing := SidecarStorageMoveBlockedRefused, "", int64(0)
	if session, count := self.moves.SessionInWay(); 0 < count {
		// the page's new start would end its answer
		blocked, name = SidecarStorageMoveBlockedSession, session
	} else if whole := self.owner.pageWhole(); whole != nil {
		word, missingByteCount := whole.Run(ctx, self.moves.HeldByteCount())
		switch word {
		case SidecarPageWholeStarts:
			// this page and its Worker end now
			<-ctx.Done()
			return nil, ctx.Err()
		case SidecarPageWholeRoom:
			blocked, missing = SidecarStorageMoveBlockedRoom, missingByteCount
		case SidecarPageWholeOffline:
			blocked = SidecarStorageMoveBlockedConnection
		case SidecarPageWholeOutdated:
			blocked = SidecarStorageMoveBlockedReload
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.blocked, self.blockedName, self.missingByteCount = blocked, name, missing
	return &SidecarResult{Ok: true}, nil
}

// Puts into migration what the page says before the other program is loaded, or why it
// couldn't be.
func (self *sidecarStorageMovePartSource) setProgram(migration *SidecarMigration) {
	self.stateLock.Lock()
	migration.Blocked, migration.BlockedName, migration.NeedByteCount = self.blocked, self.blockedName, self.missingByteCount
	self.stateLock.Unlock()
	if migration.Blocked != SidecarStorageMoveBlockedNone {
		return
	}
	whole := self.owner.pageWhole()
	if whole == nil || whole.LoadByteCount() == 0 {
		migration.Blocked = SidecarStorageMoveBlockedRefused
		return
	}
	migration.Blocked, migration.NeedByteCount = SidecarStorageMoveBlockedProgram, whole.LoadByteCount()
	if whole.Failed() {
		migration.Code = sidecarStorageMoveProgramFailed
	}
}

// A move of what this browser stores, as far as this program knows it.
func (self *sidecarStorageMovePartSource) ownMove() *SidecarMigration {
	own := newSidecarMigrationOffer()
	own.Source, own.InApp, own.planId = SidecarStorageStoreIsland, true, self.planId()
	return own
}

// What would move is this browser's to say only in the other program, which the person has
// loaded first. A look asks anew.
func (self *sidecarStorageMovePartSource) look(ctx context.Context, directionId string) (*SidecarMigration, error) {
	if !sidecarMoveIsOwn(directionId) && !self.moves.NeedsMover() {
		return self.sidecarStorageMoveServedSource.look(ctx, directionId)
	}
	offer := self.ownMove()
	self.setProgram(offer)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.blocked, self.blockedName, self.missingByteCount = SidecarStorageMoveBlockedNone, "", 0
	return offer, nil
}

// Beside what our servers know, a move of this browser's own that stands still because this
// program runs: the other one couldn't be had at the start. And a storage of this browser's
// that the network's move waits for.
func (self *sidecarStorageMovePartSource) reading() (*sidecarMovesReading, error) {
	reading, err := self.sidecarStorageMoveServedSource.reading()
	own := self.ownMove()
	var served []*SidecarMigration
	if reading != nil {
		served = reading.migrations
	}
	if unfinished := self.moves.Unfinished(); unfinished != nil {
		own.MigrationId = sidecarIdOfValue(unfinished.MigrationId)
		for _, migration := range served {
			if migration.MigrationId.Cmp(own.MigrationId) == 0 {
				own.RepoCount, own.MovedRepoCount = migration.RepoCount, migration.MovedRepoCount
				own.ByteCount, own.MovedByteCount = migration.ByteCount, migration.MovedByteCount
			}
		}
		own.PartId, own.State = "", "paused"
		if unfinished.Stage == sidecar.StorageMoveStageAsk {
			// nothing of it began
			own.PartId, own.State = sidecarMigrationPartAsk, "running"
		}
	} else if slices.ContainsFunc(served, sidecarStorageMoveAsksHere) {
		own.PartId, own.State = sidecarMigrationPartAsk, "running"
	} else {
		return reading, err
	}
	self.setProgram(own)
	return &sidecarMovesReading{migrations: []*SidecarMigration{own}}, nil
}

// Whether migration waits for the person's yes in this browser.
func sidecarStorageMoveAsksHere(migration *SidecarMigration) bool {
	return slices.ContainsFunc(migration.devices, func(device *sidecarMigrationDevice) bool {
		return device.This && device.State == SidecarStorageMoveDeviceWaiting && device.WaitsFor == SidecarStorageMoveWaitsForDevice
	})
}

// The person has the other program loaded, which lists what moves and asks: this yes only
// brings it up.
func (self *sidecarStorageMovePartSource) start(ctx context.Context, migration *SidecarMigration, placeKey string) (*SidecarResult, error) {
	return self.runWhole(ctx)
}

// See start.
func (self *sidecarStorageMovePartSource) resume(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.runWhole(ctx)
}

// See start.
func (self *sidecarStorageMovePartSource) approveSecond(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.runWhole(ctx)
}
