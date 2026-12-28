//go:build !ios_extension && (!js || sidecar_page_whole)

package sdk

// sidecar_storage_home_runner.go -- the storage's moves that the person chooses (sidecar_storage_home.go) in the
// program that holds the storage, over the core's own runner (the core's storage_home.go), which goes on by itself
// while the app is open.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The direction of a record of this device's, "" for a migration that no page of these shows.
func sidecarMigrationDirectionOf(record *sidecar.SidecarMigration) string {
	switch {
	case record.Home != nil:
		return string(record.Home.Direction)
	case record.Stage != "" || string(record.Reason) == sidecarMigrationUpgrade:
		return SidecarStorageMoveDirectionUp
	}
	return SidecarStorageMoveDirectionNone
}

func (self *sidecarStorageMoveRunner) holdsHome(migrationId *Id) bool {
	return migrationId != nil && self.local.StorageMoves().HoldsHome(sidecar.Id(migrationId.id))
}

// A record of this device's as the core's runner knows it.
func (self *sidecarStorageMoveRunner) homeOfCore(record *sidecar.SidecarMigration) *SidecarMigration {
	view := self.local.StorageMoves().View(record.MigrationId)
	migration := sidecarStorageMigrationOfCore(record, true)
	migration.Direction, migration.Phase = sidecarMigrationDirectionOf(record), string(record.Home.Stage)
	migration.WaitsFor, migration.Running, migration.InApp = string(view.WaitsFor), view.Active, true
	migration.CanCancel = record.Cancels()
	migration.RepoCount, migration.ByteCount = int64(len(record.MovingRepos())), record.ByteCount
	migration.MovedRepoCount, migration.MovedByteCount = record.HomeProgress()
	migration.thenServers = record.Home.ThenUp
	if code := sidecar.StorageEnclaveStopped(record); code != "" {
		migration.Code = code
	}
	return migration
}

func (self *sidecarStorageMoveRunner) lookForHome(ctx context.Context, directionId string) (*SidecarMigration, error) {
	look, err := self.local.StorageMoves().LookFor(ctx, sidecar.StorageHomeDirection(directionId))
	if err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	if look == nil {
		return nil, nil
	}
	offer := newSidecarMigrationOffer()
	offer.Reason, offer.Direction, offer.InApp = "", string(look.Direction), true
	offer.MigrationId = sidecarIdOfValue(look.MigrationId)
	offer.Source, offer.SourceName = string(look.Source.Mode), look.Source.Name
	offer.Destination = SidecarStorageStoreNetwork
	offer.ByteCount, offer.EstimateMillis, offer.RepoCount = look.ByteCount, look.Estimate.Milliseconds(), int64(len(sidecar.StorageMovingRepos(look.Repos)))
	offer.Blocked, offer.BlockedName = look.Blocked, look.BlockedName
	offer.NeedByteCount, offer.NeedsSecond = look.NeedByteCount, look.NeedsSecond
	offer.setStays(nil, self.local.StorageStaysDeleteTime(look.Source))
	for _, place := range look.Places {
		row := &sidecarMigrationPlace{
			ClientId: sidecarIdOfValue(place.ClientId), Name: place.Name, This: place.This, Phone: place.Phone,
			Browser: place.Browser, Enclave: place.Enclave, EndsMs: place.EndsMs, Servers: place.Servers, JoinsAdmins: place.JoinsAdmins, Blocked: place.Blocked,
			Stays: sidecarMigrationStaysOf(place.Stays),
		}
		if !place.HeardAt.IsZero() {
			row.HeardAtMs = place.HeardAt.UnixMilli()
		}
		offer.places = append(offer.places, row)
	}
	if len(offer.places) == 1 {
		// one that can take it is the one: nothing is to be chosen
		offer = offer.withPlace(offer.places[0].ClientId.String())
	}
	return offer, nil
}

func (self *sidecarStorageMoveRunner) startHome(ctx context.Context, args *sidecarStorageMigrateArgs) (*SidecarMigration, error) {
	return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
		yes := sidecar.StorageHomeYes{EndsMs: args.endsMillis}
		if args.destinationId != nil {
			yes.PlaceId = sidecar.Id(args.destinationId.id)
		}
		return moves.StartAt(ctx, sidecar.Id(args.migrationId.id), yes, sidecar.SidecarActConfirmed, self.check)
	})
}

// See sidecarStorageBackend.
func (self *sidecarStorageMoveRunner) cancelMove(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	err := self.work(func() error {
		return self.local.StorageMoves().Cancel(ctx, sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
	})
	return nil, sidecarStorageLocalErr(err)
}

func sidecarMigrationStaysOf(stays []*sidecar.StorageStaysMember) []*sidecarMigrationStay {
	rows := []*sidecarMigrationStay{}
	for _, who := range stays {
		rows = append(rows, &sidecarMigrationStay{Name: who.Name, Device: who.Device, NoDevice: who.NoDevice})
	}
	return rows
}
