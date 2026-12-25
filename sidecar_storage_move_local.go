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
	migration.NeedNanoUsd, migration.Running = view.NeedNanoUsd, view.Active
	migration.Phase = sidecarMigrationPhaseOf(string(record.Stage))
	migration.KeptByteCount, migration.KeptCount = record.KeptByteCount, record.KeptCount
	migration.WaitsForCount, migration.trashNames, migration.reconnectNames = int64(view.WaitsForCount), record.TrashNames, record.ReconnectNames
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
	move := moves.ElsewhereShown()
	if move == nil {
		return nil
	}
	_, files := moves.Elsewhere()
	migration := sidecarMigrationOfServed(move, files, time.Now())
	migration.planId = moves.Plan()
	migration.devices = sidecarMigrationDevicesOf(moves.Devices(ctx, nil))
	return migration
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
func (self *sidecarStorageLocalBackend) approveSecond(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
		return moves.ApproveSecond(ctx, sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed, self.check)
	})
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) pauseSession(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
		return moves.PauseSession(ctx, sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
	})
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) goOnWithout(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	if err := self.local.StorageMoves().GoOnWithout(ctx, sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed, self.check); err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	return self.moveElsewhere(ctx), nil
}

func sidecarMigrationDevicesOf(devices []*sidecar.StorageMoveDevice) []*sidecarMigrationDevice {
	rows := make([]*sidecarMigrationDevice, 0, len(devices))
	for _, device := range devices {
		row := &sidecarMigrationDevice{
			Name: device.Name, This: device.This, Phone: device.Phone, State: device.State, WaitsFor: string(device.WaitsFor),
			ByteCount: device.ByteCount, MovedByteCount: device.MovedByteCount, HeardAtMs: device.HeardAtMs,
			LetIn: device.LetIn, PairedMillis: device.PairedMillis,
		}
		if !device.This {
			row.ClientId = sidecarIdOfValue(device.ClientId)
		}
		rows = append(rows, row)
	}
	return rows
}

// Tells the core whether the connection costs by the byte, which a move waits for.
func (self *Sidecar) setMetered(metered bool) {
	if local, _ := self.backends(); local != nil {
		local.SetMetered(metered)
	}
}
