//go:build !ios_extension && !js

package sdk

// sidecar_storage_move_view_source.go -- moving storage over one Sidecar's
// Storage().Migrations().

import (
	"context"
)

type sidecarStorageMoveSource struct {
	sidecarStorageCoreSource
}

// Opens the move of the network's storage for the member signed in to api. It
// shows nothing once they are not.
func (self *Sidecar) OpenStorageMoveViewController(api *Api) *SidecarStorageMoveViewController {
	return newSidecarStorageMoveViewController(
		self.Support().ctx(),
		newSidecarViewMember(self, api),
		&sidecarStorageMoveSource{sidecarStorageCoreSource{owner: self}},
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveSource) reading() (*sidecarMovesReading, error) {
	view, err := self.now()
	if view == nil {
		return nil, err
	}
	if err == nil {
		err = view.readError(sidecarStoragePartMigrations)
	}
	return &sidecarMovesReading{
		migrations:      view.Migrations,
		holderName:      sidecarShownName(view.Status.Holder),
		holderReachable: view.Status.HolderThis || view.Status.HolderReachable,
	}, err
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveSource) start(ctx context.Context, migration *SidecarMigration, placeKey string) (*SidecarResult, error) {
	args := &sidecarStorageMigrateArgs{migrationId: migration.MigrationId}
	switch placeKey {
	case "":
		// what is offered for a plan goes to one place
		args.hosted = migration.PartId == sidecarMigrationPartOffer
	case SidecarStorageMoveToHosted:
		args.hosted = true
	default:
		destinationId, err := ParseId(placeKey)
		if err != nil {
			return nil, err
		}
		args.destinationId, args.endsMillis = destinationId, migration.placeEndsMillis(placeKey)
	}
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Migrations().start(args, callback)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveSource) answer(ctx context.Context, clash *SidecarMigrationClash, choiceId string) (*SidecarResult, error) {
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Migrations().Resolve(clash.ClashId, choiceId, callback)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveSource) pause(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Migrations().Pause(migration.MigrationId, callback)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveSource) resume(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Migrations().Resume(migration.MigrationId, callback)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveSource) look(ctx context.Context, directionId string) (*SidecarMigration, error) {
	storage := self.owner.Storage()
	if storage == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	return storage.backend.look(ctx, directionId)
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveSource) cancel(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Migrations().cancelMove(migration.MigrationId, callback)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveSource) useMobileData(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Migrations().useMobileData(migration.MigrationId, callback)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveSource) answerRemovedDevice(ctx context.Context, migration *SidecarMigration, remove bool) (*SidecarResult, error) {
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Migrations().answerRemovedDevice(migration.MigrationId, remove, callback)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveSource) pauseSession(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Migrations().pauseSession(migration.MigrationId, callback)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveSource) approveSecond(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Migrations().approveSecond(migration, callback)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveSource) goOnWithout(ctx context.Context, migration *SidecarMigration, leave []*Id) (*SidecarResult, error) {
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Migrations().goOnWithout(migration.MigrationId, leave, callback)
	})
}
