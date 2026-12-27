//go:build !ios_extension && (!js || sidecar_page_whole)

package sdk

// sidecar_storage_move_runner.go -- a move to a plan's hosted storage in the program that
// holds the storage (owner decision 1322), over the core's own runner
// (storage_move_run.go), which goes on by itself while the app is open: an app's, and
// ur.io's page program that has the storage service in it (the core's
// sidecar_page_whole_leg.go).

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/urnetwork/sidecar"
)

// Over one core. Safe for concurrent use.
type sidecarStorageMoveRunner struct {
	local *sidecar.Sidecar
	// Admits an act that writes the state directory or reads the store, which the Sidecar's Close joins.
	beginWork func() (func(), bool)
	// the presence key of the app or the page, which a move's signed acts ask where the network's log does, nil for none
	check sidecar.SidecarPresenceCheck
}

// The Sidecar has no core and no daemon, or it closed.
var errSidecarStorageClosed = errors.New("the sidecar's storage is closed")

// Runs act as local work, or answers errSidecarStorageClosed once the Sidecar closed.
func (self *sidecarStorageMoveRunner) work(act func() error) error {
	if self.beginWork != nil {
		end, ok := self.beginWork()
		if !ok {
			return errSidecarStorageClosed
		}
		defer end()
	}
	return act()
}

// A storage refusal, as an act answers it: an answer for the app, never a fault.
type sidecarStorageRefusal struct {
	code    string
	message string
	// goOnWithout's alone, which its result carries on
	left *sidecarStorageLeftRepos
}

// The code and message.
func (self *sidecarStorageRefusal) Error() string {
	if self.message == "" {
		return self.code
	}
	return self.code + ": " + self.message
}

// The core's refusal of err as the sdk's, the error unchanged where it is no refusal.
func sidecarStorageLocalErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sidecar.ErrStorageChoice) {
		return &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: err.Error()}
	}
	if refusal := sidecar.StorageActRefusal(err); refusal != nil {
		return &sidecarStorageRefusal{code: refusal.Code, message: refusal.Message}
	}
	return err
}

// The same, with what a move can't keep beside the refusal to go on without its device.
func sidecarStorageLocalErrLeft(err error) error {
	left := sidecarStorageLeftOf(err)
	err = sidecarStorageLocalErr(err)
	if refusal := (*sidecarStorageRefusal)(nil); left != nil && errors.As(err, &refusal) {
		refusal.left = left
	}
	return err
}

// What a backend's storage.migrate takes: a migration and its destination, or a clash and its answer.
type sidecarStorageMigrateArgs struct {
	migrationId   *Id
	destinationId *Id
	// the plan's hosted store, one of several choices
	hosted  bool
	clashId *Id
	choice  string
}

// The local backend's acts, until the job layer links into app hosts (the file's comment).
const sidecarStorageMigrationActsNotBuilt = "moving a store from this app is not built yet: move it from ur daemon"

// See sidecarStorageBackend: the core's own records.
func (self *sidecarStorageMoveRunner) migrations(ctx context.Context) ([]*SidecarMigration, error) {
	engine := self.local.StorageMigrations()
	if engine == nil {
		// before enrollment, or while the store is locked: no record to read
		return []*SidecarMigration{}, nil
	}
	records, err := engine.List()
	if err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	migrations := make([]*SidecarMigration, 0, len(records))
	for _, record := range records {
		if record.Home != nil {
			migrations = append(migrations, self.homeOfCore(record))
			continue
		}
		if record.Stage != "" {
			// the app's own runner drives it
			migrations = append(migrations, self.moveOfCore(ctx, record))
			continue
		}
		// no act of this app drives it yet (the file's comment)
		migrations = append(migrations, sidecarStorageMigrationOfCore(record, false))
	}
	if elsewhere := self.moveElsewhere(ctx); elsewhere != nil {
		migrations = append(migrations, elsewhere)
	}
	return migrations, nil
}

// See sidecarStorageBackend: a move to a plan's hosted storage is the core's own runner's, and no other is built in an app
// host (the file's comment).
func (self *sidecarStorageMoveRunner) migrate(ctx context.Context, args *sidecarStorageMigrateArgs) (*SidecarMigration, error) {
	if args.clashId == nil && self.holdsHome(args.migrationId) {
		return self.startHome(ctx, args)
	}
	if args.clashId == nil && self.holdsMove(args.migrationId) {
		return self.startMove(ctx, args)
	}
	return nil, &sidecarStorageRefusal{code: SidecarCodeUnavailable, message: sidecarStorageMigrationActsNotBuilt}
}

// See sidecarStorageBackend: as migrate.
func (self *sidecarStorageMoveRunner) pause(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	if self.holdsMove(migrationId) {
		return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
			return moves.Pause(sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
		})
	}
	return nil, &sidecarStorageRefusal{code: SidecarCodeUnavailable, message: sidecarStorageMigrationActsNotBuilt}
}

// See sidecarStorageBackend: as migrate.
func (self *sidecarStorageMoveRunner) resume(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	if self.holdsMove(migrationId) {
		return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
			return moves.Resume(sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
		})
	}
	return nil, &sidecarStorageRefusal{code: SidecarCodeUnavailable, message: sidecarStorageMigrationActsNotBuilt}
}

// Whether migrationId is a move of the core's runner, or what was offered of one.
func (self *sidecarStorageMoveRunner) holdsMove(migrationId *Id) bool {
	return migrationId != nil && (self.local.StorageMoves().Holds(sidecar.Id(migrationId.id)) || self.holdsHome(migrationId))
}

// A record of this device's as the runner knows it.
func (self *sidecarStorageMoveRunner) moveOfCore(ctx context.Context, record *sidecar.SidecarMigration) *SidecarMigration {
	if record.Home != nil {
		return self.homeOfCore(record)
	}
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
func (self *sidecarStorageMoveRunner) moveElsewhere(ctx context.Context) *SidecarMigration {
	moves := self.local.StorageMoves()
	if moves.ElsewhereShown() == nil {
		return nil
	}
	return sidecarMigrationElsewhereOf(moves.Elsewhere(), moves.Devices(ctx, nil), moves.Plan(), time.Now())
}

func (self *sidecarStorageMoveRunner) startMove(ctx context.Context, args *sidecarStorageMigrateArgs) (*SidecarMigration, error) {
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
func (self *sidecarStorageMoveRunner) moveAct(ctx context.Context, act func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error)) (*SidecarMigration, error) {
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
func (self *sidecarStorageMoveRunner) look(ctx context.Context, directionId string) (*SidecarMigration, error) {
	if sidecarMoveIsOwn(directionId) {
		return self.lookForHome(ctx, directionId)
	}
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
func (self *sidecarStorageMoveRunner) useMobileData(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
		return moves.UseMetered(sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
	})
}

// See sidecarStorageBackend.
func (self *sidecarStorageMoveRunner) answerRemovedDevice(ctx context.Context, migrationId *Id, remove bool) (*SidecarMigration, error) {
	return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
		return moves.AnswerRemovedDevice(ctx, sidecar.Id(migrationId.id), remove, sidecar.SidecarActConfirmed, self.check)
	})
}

// See sidecarStorageBackend.
func (self *sidecarStorageMoveRunner) approveSecond(ctx context.Context, migration *SidecarMigration) (*SidecarMigration, error) {
	return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
		names := sidecar.StorageSecondNames{ReaderNames: migration.readerNames, DepositingNames: migration.depositingNames}
		return moves.ApproveSecond(ctx, sidecar.Id(migration.MigrationId.id), names, sidecar.SidecarActConfirmed, self.check)
	})
}

// See sidecarStorageBackend.
func (self *sidecarStorageMoveRunner) pauseSession(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
		return moves.PauseSession(ctx, sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
	})
}

// See sidecarStorageBackend.
func (self *sidecarStorageMoveRunner) goOnWithout(ctx context.Context, migrationId *Id, leave []*Id) (*SidecarMigration, error) {
	err := self.local.StorageMoves().GoOnWithout(ctx, sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed, self.check, sidecarStorageLeaveOf(leave)...)
	if err != nil {
		err = sidecarStorageLocalErrLeft(err)
		return nil, err
	}
	return self.moveElsewhere(ctx), nil
}

// A store as the source and destination name it, and its holder's row among the choices.
func sidecarStorageStoreRowOf(mode string, holderId *Id, name string) *SidecarDevice {
	row := &SidecarDevice{SidecarId: holderId, Name: name, State: sidecarStorageDeviceLive}
	if mode == string(sidecar.StorageModeHosted) {
		row.State = SidecarStorageStoreHosted
	}
	return row
}

// A device row's state for a store's holder or a readmission's subject.
const sidecarStorageDeviceLive = "live"

// The core's migration as the bindings carry it; driver says this device drives its records.
func sidecarStorageMigrationOfCore(record *sidecar.SidecarMigration, driver bool) *SidecarMigration {
	migration := &SidecarMigration{
		MigrationId:    sidecarIdOfValue(record.MigrationId),
		Reason:         string(record.Reason),
		Source:         string(record.Source.Mode),
		SourceName:     record.Source.Name,
		Choices:        NewSidecarDeviceList(),
		State:          string(record.State),
		Driver:         driver,
		Repos:          NewSidecarMigrationRepoList(),
		Clashes:        NewSidecarMigrationClashList(),
		ByteCount:      record.ByteCount,
		RoomByteCount:  record.RoomByteCount,
		EstimateMillis: record.Estimate.Milliseconds(),
		NeedsReview:    record.NeedsReview,
		Reviewed:       record.Reviewed,
		Readmit:        NewSidecarDeviceList(),
		Message:        record.Error,
	}
	if record.State == sidecar.SidecarMigrationFailed && record.Error != "" {
		if refusal := sidecar.StorageActRefusal(errors.New(record.Error)); refusal != nil {
			migration.Code = refusal.Code
		}
	}
	for _, ref := range record.Destinations {
		migration.Choices.Add(sidecarStorageStoreRowOf(string(ref.Mode), sidecarIdOf(ref.HolderId), ref.Name))
	}
	if destination := record.Destination; destination != nil {
		migration.Destination = string(destination.Mode)
		migration.DestinationId = sidecarIdOf(destination.HolderId)
		migration.DestinationName = destination.Name
	}
	for _, readmit := range record.Readmit {
		if readmit != nil {
			migration.Readmit.Add(&SidecarDevice{SidecarId: sidecarIdOfValue(readmit.SidecarId), State: sidecarStorageDeviceLive})
		}
	}
	for _, repo := range record.Repos {
		if repo == nil {
			continue
		}
		row := &SidecarMigrationRepo{
			RepoId: sidecarIdOfValue(repo.RepoId), Name: repo.Name, ObjectCount: repo.ObjectCount, ByteCount: repo.ByteCount,
			Vault: repo.Vault, Admin: repo.Admin, AdminDeviceId: sidecarIdOf(repo.AdminDeviceId), Step: string(repo.Step),
			Finished: repo.Finished(), ClashId: sidecarIdOf(repo.ClashId), Message: repo.Error, WholeArrival: repo.WholeArrival && !repo.Finished(),
		}
		if repo.Kind != 0 {
			row.Kind = repo.Kind.String()
		}
		if row.Finished {
			migration.MovedByteCount += repo.ByteCount
		}
		migration.Repos.Add(row)
	}
	for _, clash := range record.Clashes {
		if clash == nil {
			continue
		}
		row := &SidecarMigrationClash{
			ClashId: sidecarIdOfValue(clash.RepoId), Detected: clash.ClashId != nil, Reason: clash.Reason, RepoId: sidecarIdOfValue(clash.RepoId),
			WithRepoId: sidecarIdOf(clash.WithRepoId), Name: clash.Name, Choices: NewStringList(),
			KeepBothName: clash.KeepBothName, Choice: string(clash.Choice), Order: int32(min(max(clash.Order, 0), math.MaxInt32)),
			Review: clash.Review, Open: clash.Open(), Message: clash.Error,
		}
		if clash.ClashId != nil {
			row.ClashId = sidecarIdOf(clash.ClashId)
			for _, choice := range clash.Choices {
				row.Choices.Add(string(choice))
			}
		} else {
			row.Choices.Add(SidecarMigrationRetry)
			row.Choices.Add(SidecarMigrationSkip)
		}
		if clash.Kind != 0 {
			row.Kind = clash.Kind.String()
		}
		migration.Clashes.Add(row)
	}
	return migration
}

// A stage of the core's as the page's phase, "" outside the files.
func sidecarMigrationPhaseOf(stage string) string {
	switch stage {
	case SidecarStorageMovePhaseWait, SidecarStorageMovePhaseFiles, SidecarStorageMovePhaseSwitch, SidecarStorageMovePhaseTogether:
		return stage
	}
	return SidecarStorageMovePhaseNone
}
