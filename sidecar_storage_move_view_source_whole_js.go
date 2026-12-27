//go:build !ios_extension && js && sidecar_page && sidecar_page_whole

package sdk

// sidecar_storage_move_view_source_whole_js.go -- the move's page in the page program that
// has the storage service: the core's runner moves the storage that this browser holds,
// by the same calls as an app's (sidecar_storage_move_runner.go). The person's passkey
// signs what the network's log asks it for.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

type sidecarStorageMoveWholeSource struct {
	owner *Sidecar
	core  *sidecar.Sidecar
}

func newSidecarStorageMovePageSource(owner *Sidecar) sidecarStorageMoveViewSource {
	core, _ := owner.viewBackends()
	if core == nil {
		return newSidecarStorageMoveServedSource(func(ctx context.Context) (*sidecar.StorageServedMoves, error) {
			return nil, errSidecarViewUnavailable
		})
	}
	return &sidecarStorageMoveWholeSource{owner: owner, core: core}
}

// The runner for one act of the view's, whose prompt ends with ctx.
func (self *sidecarStorageMoveWholeSource) runner(ctx context.Context) *sidecarStorageMoveRunner {
	return &sidecarStorageMoveRunner{local: self.core, check: self.owner.PagePresenceCheck(ctx)}
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveWholeSource) follow(ctx context.Context, changed func()) {
	remove := self.core.AddEventCallback(func(event sidecar.SidecarEvent) {
		if event.Storage != nil {
			changed()
		}
	})
	context.AfterFunc(ctx, remove)
	changed()
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveWholeSource) reading() (*sidecarMovesReading, error) {
	ctx := self.owner.ctx
	migrations, err := self.runner(ctx).migrations(ctx)
	if err != nil {
		return nil, err
	}
	status := self.core.StorageStatus()
	return &sidecarMovesReading{
		migrations:      migrations,
		holderName:      sidecarShownName(status.Holder),
		holderReachable: status.HolderThis || status.HolderReachable,
	}, nil
}

// The core tells of each change, and has its records at hand.
func (self *sidecarStorageMoveWholeSource) refresh(ctx context.Context) error {
	return nil
}

// One act of the person's, as the view takes its answer.
func (self *sidecarStorageMoveWholeSource) act(ctx context.Context, act func(runner *sidecarStorageMoveRunner) (*SidecarMigration, error)) (*SidecarResult, error) {
	migration, err := act(self.runner(ctx))
	err = sidecarStorageMovePresenceError(err)
	if refused := sidecarServedRefusal(err); refused != nil {
		return refused, nil
	}
	if refusal := (*sidecarStorageRefusal)(nil); errors.As(err, &refusal) {
		return &SidecarResult{Code: refusal.code, Message: refusal.message, left: refusal.left}, nil
	}
	if err != nil {
		return nil, err
	}
	result := &SidecarResult{Ok: true}
	if migration != nil {
		result.Value = migration.State
	}
	return result, nil
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveWholeSource) look(ctx context.Context, directionId string) (*SidecarMigration, error) {
	return self.runner(ctx).look(ctx, directionId)
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveWholeSource) cancel(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, func(runner *sidecarStorageMoveRunner) (*SidecarMigration, error) {
		return runner.cancelMove(ctx, migration.MigrationId)
	})
}

// See sidecarStorageMoveViewSource. A browser's storage goes to a plan's hosted storage and nowhere else.
func (self *sidecarStorageMoveWholeSource) start(ctx context.Context, migration *SidecarMigration, placeKey string) (*SidecarResult, error) {
	args := &sidecarStorageMigrateArgs{migrationId: migration.MigrationId, hosted: true}
	if placeKey != "" && placeKey != SidecarStorageMoveToHosted {
		destinationId, err := ParseId(placeKey)
		if err != nil {
			return nil, err
		}
		args.destinationId = destinationId
	}
	return self.act(ctx, func(runner *sidecarStorageMoveRunner) (*SidecarMigration, error) {
		return runner.migrate(ctx, args)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveWholeSource) answer(ctx context.Context, clash *SidecarMigrationClash, choiceId string) (*SidecarResult, error) {
	return self.act(ctx, func(runner *sidecarStorageMoveRunner) (*SidecarMigration, error) {
		return runner.migrate(ctx, &sidecarStorageMigrateArgs{clashId: clash.ClashId, choice: choiceId})
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveWholeSource) pause(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, func(runner *sidecarStorageMoveRunner) (*SidecarMigration, error) {
		return runner.pause(ctx, migration.MigrationId)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveWholeSource) resume(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, func(runner *sidecarStorageMoveRunner) (*SidecarMigration, error) {
		return runner.resume(ctx, migration.MigrationId)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveWholeSource) useMobileData(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, func(runner *sidecarStorageMoveRunner) (*SidecarMigration, error) {
		return runner.useMobileData(ctx, migration.MigrationId)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveWholeSource) answerRemovedDevice(ctx context.Context, migration *SidecarMigration, remove bool) (*SidecarResult, error) {
	return self.act(ctx, func(runner *sidecarStorageMoveRunner) (*SidecarMigration, error) {
		return runner.answerRemovedDevice(ctx, migration.MigrationId, remove)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveWholeSource) pauseSession(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, func(runner *sidecarStorageMoveRunner) (*SidecarMigration, error) {
		return runner.pauseSession(ctx, migration.MigrationId)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveWholeSource) approveSecond(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, func(runner *sidecarStorageMoveRunner) (*SidecarMigration, error) {
		return runner.approveSecond(ctx, migration)
	})
}

// See sidecarStorageMoveViewSource.
func (self *sidecarStorageMoveWholeSource) goOnWithout(ctx context.Context, migration *SidecarMigration, leave []*Id) (*SidecarResult, error) {
	return self.act(ctx, func(runner *sidecarStorageMoveRunner) (*SidecarMigration, error) {
		return runner.goOnWithout(ctx, migration.MigrationId, leave)
	})
}
