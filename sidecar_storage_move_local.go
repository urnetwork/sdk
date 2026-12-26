//go:build !ios_extension && !js

package sdk

// sidecar_storage_move_local.go -- a move to a plan's hosted storage in the app that
// holds the storage (owner decision 1322), over the core's own runner
// (storage_move_run.go), which goes on by itself while the app is open.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// Whether migrationId is a move of the core's runner, or what was offered of one.
func (self *sidecarStorageLocalBackend) holdsMove(migrationId *Id) bool {
	return migrationId != nil && self.local.StorageMoves().Holds(sidecar.Id(migrationId.id))
}

// A record of this device's as the runner knows it.
func (self *sidecarStorageLocalBackend) moveOfCore(ctx context.Context, record *sidecar.SidecarMigration) *SidecarMigration {
	moves := self.local.StorageMoves()
	view := moves.View(record.MigrationId)
	migration := sidecarStorageMigrationOfCore(record, true)
	migration.PartId, migration.InApp = sidecarMigrationPartOf(string(record.Stage), view.LogStep(record.Stage)), true
	migration.planId = moves.Plan()
	migration.WaitsFor, migration.WaitsForName = string(view.WaitsFor), view.WaitsForName
	migration.closedName = view.ClosedName
	migration.NeedNanoUsd, migration.Running = view.NeedNanoUsd, view.Active
	migration.Phase = sidecarMigrationPhaseOf(string(record.Stage))
	migration.KeptByteCount, migration.KeptCount = record.KeptByteCount, record.KeptCount
	migration.WaitsForCount, migration.trashNames, migration.reconnectNames = int64(view.WaitsForCount), record.TrashNames, record.ReconnectNames
	migration.depositingNames, migration.readerNames = record.DepositingNames, record.ReaderNames
	if record.Stage == sidecar.StorageMoveStageCleaning && record.State == sidecar.SidecarMigrationRunning {
		// everything has moved: what is left to clean here is nobody's concern
		migration.State, migration.Running = string(sidecar.SidecarMigrationDone), false
	}
	migration.devices = sidecarMigrationDevicesOf(moves.Devices(ctx, record))
	return migration
}

// The network's move where this device has no part in it, nil for none.
func (self *sidecarStorageLocalBackend) moveElsewhere(ctx context.Context) *SidecarMigration {
	moves := self.local.StorageMoves()
	if moves.ElsewhereShown() == nil {
		return nil
	}
	return sidecarMigrationElsewhereOf(moves.Elsewhere(), moves.Devices(ctx, nil), moves.Plan(), time.Now())
}

func (self *sidecarStorageLocalBackend) startMove(ctx context.Context, args *sidecarStorageMigrateArgs) (*SidecarMigration, error) {
	if args.destinationId != nil {
		return nil, &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "what a plan keeps goes to URnetwork"}
	}
	return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
		migrationId := sidecar.Id(args.migrationId.id)
		migration, err := moves.Resume(migrationId, sidecar.SidecarActConfirmed)
		if errors.Is(err, sidecar.ErrStorageMigrationUnknown) {
			migration, err = moves.Start(ctx, migrationId, sidecar.SidecarActConfirmed, self.check)
		}
		return migration, err
	})
}

// One confirmed act of the runner's, which the Sidecar's Close joins.
func (self *sidecarStorageLocalBackend) moveAct(ctx context.Context, act func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error)) (*SidecarMigration, error) {
	var record *sidecar.SidecarMigration
	err := self.work(func() (err error) {
		record, err = act(self.local.StorageMoves())
		return err
	})
	if err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	return self.moveOfCore(ctx, record), nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) lookForTeam(ctx context.Context) (*SidecarMigration, error) {
	look, err := self.local.StorageMoves().Look(ctx)
	if err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	if look == nil {
		return nil, nil
	}
	offer := newSidecarMigrationOffer()
	if look.Blocked == "" || 0 < look.ByteCount {
		offer.MigrationId = sidecarIdOfValue(look.MigrationId)
		offer.Source, offer.SourceName = string(look.Source.Mode), look.Source.Name
		offer.ByteCount, offer.EstimateMillis = look.ByteCount, look.Estimate.Milliseconds()
		offer.RepoCount = int64(len(look.Repos))
		offer.devices = sidecarMigrationDevicesOf(look.Devices())
		offer.InApp = true
	}
	offer.Blocked, offer.BlockedName = look.Blocked, look.BlockedName
	offer.NeedByteCount, offer.NeedsSecond = look.NeedByteCount, look.NeedsSecond
	offer.IncludedByteCount, offer.MonthNanoUsd = look.IncludedByteCount, look.MonthNanoUsd
	return offer, nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) useMobileData(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
		return moves.UseMetered(sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
	})
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) answerRemovedDevice(ctx context.Context, migrationId *Id, remove bool) (*SidecarMigration, error) {
	return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
		return moves.AnswerRemovedDevice(ctx, sidecar.Id(migrationId.id), remove, sidecar.SidecarActConfirmed, self.check)
	})
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) approveSecond(ctx context.Context, migration *SidecarMigration) (*SidecarMigration, error) {
	return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
		names := sidecar.StorageSecondNames{ReaderNames: migration.readerNames, DepositingNames: migration.depositingNames}
		return moves.ApproveSecond(ctx, sidecar.Id(migration.MigrationId.id), names, sidecar.SidecarActConfirmed, self.check)
	})
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) pauseSession(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
		return moves.PauseSession(ctx, sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
	})
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) goOnWithout(ctx context.Context, migrationId *Id, leave []*Id) (*SidecarMigration, error) {
	err := self.local.StorageMoves().GoOnWithout(ctx, sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed, self.check, sidecarStorageLeaveOf(leave)...)
	if err != nil {
		err = sidecarStorageLocalErrLeft(err)
		return nil, err
	}
	return self.moveElsewhere(ctx), nil
}

// Tells the core whether the connection costs by the byte, which a move waits for, and the team directory, whose open view
// goes on past the metered cap once it costs nothing (§18.7).
func (self *Sidecar) setMetered(metered bool) {
	if local, _ := self.backends(); local != nil {
		local.SetMetered(metered)
	}
	directory := func() *SidecarDirectory {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.linkUnmetered = !metered
		return self.directory
	}()
	if directory != nil {
		directory.setUnmetered(!metered)
	}
}
