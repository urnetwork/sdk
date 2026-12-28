//go:build !ios_extension && (!js || sidecar_page_whole)

package sdk

// sidecar_storage_move_runner.go -- a move to a plan's hosted storage in the program that
// holds the storage (owner decision 1322), over the core's own runner
// (storage_move_run.go), which goes on by itself while the app is open: an app's, and
// ur.io's page program that has the storage service in it (the core's
// sidecar_page_whole_leg.go). An app's every other migration is here too, which the
// core's jobs run (storage_migrate_jobs.go).

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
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
	// the other migrations' acts, each a job that ends with the Sidecar; nil for ur.io's page, which drives none
	jobs *sidecar.StorageMigrationJobs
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
	if errors.Is(err, sidecar.ErrStorageChoice) || errors.Is(err, sidecar.ErrStorageMigrateParams) {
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
	// the destination's last day as the person confirmed it, 0 for one without
	endsMillis int64
	// the plan's hosted store, one of several choices
	hosted  bool
	clashId *Id
	choice  string
	// the answer to a clash's review, in place of a choice, and the items it signs
	approve  bool
	approved []string
}

// An act before this app's sidecar is enrolled and unlocked, or as it closes, and on ur.io's page any but a move's.
const sidecarStorageMigrationNotOpen = "this device has no open store to move from"

// The core's own records, and those of the store's holder. ErrSidecarNoIdentity before enrollment, or while the store is
// locked.
func (self *sidecarStorageMoveRunner) jobStates(ctx context.Context) ([]*sidecar.StorageMigrationJobState, error) {
	if self.jobs != nil {
		list, err := self.jobs.List(ctx, self.local)
		if err != nil {
			return nil, err
		}
		return list.Migrations, nil
	}
	engine := self.local.StorageMigrations()
	if engine == nil {
		return nil, sidecar.ErrSidecarNoIdentity
	}
	records, err := engine.List()
	if err != nil {
		return nil, err
	}
	states := make([]*sidecar.StorageMigrationJobState, 0, len(records))
	for _, record := range records {
		states = append(states, &sidecar.StorageMigrationJobState{Migration: record})
	}
	return states, nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageMoveRunner) migrations(ctx context.Context) ([]*SidecarMigration, error) {
	states, err := self.jobStates(ctx)
	if errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		// no record to read
		return []*SidecarMigration{}, nil
	}
	if err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	migrations := make([]*SidecarMigration, 0, len(states))
	for _, state := range states {
		if state.HolderId == nil && state.Migration.Home != nil {
			migrations = append(migrations, self.homeOfCore(state.Migration))
			continue
		}
		if state.HolderId == nil && state.Migration.Stage != "" {
			// the app's own runner drives it
			migrations = append(migrations, self.moveOfCore(ctx, state.Migration))
			continue
		}
		migration := sidecarStorageMigrationOfJob(state)
		migration.Driver = self.jobs != nil
		migrations = append(migrations, migration)
	}
	if elsewhere := self.moveElsewhere(ctx); elsewhere != nil {
		// its holder's own word of it may be listed too: what our servers have of it is what this device follows
		migrations = slices.DeleteFunc(migrations, func(migration *SidecarMigration) bool {
			return migration.HeldElsewhere && migration.MigrationId != nil && elsewhere.MigrationId != nil && migration.MigrationId.id == elsewhere.MigrationId.id
		})
		migrations = append(migrations, elsewhere)
	}
	return migrations, nil
}

// One of the core's migrations as this app drives it.
func sidecarStorageMigrationOfJob(state *sidecar.StorageMigrationJobState) *SidecarMigration {
	migration := sidecarStorageMigrationOfCore(state.Migration, true)
	migration.Running = state.Running
	migration.HeldElsewhere = state.HolderId != nil
	if migration.Message == "" {
		migration.Message = state.JobError
	}
	return migration
}

// An act's answer: the migration after it, or its refusal.
func sidecarStorageMigrationAnswer(state *sidecar.StorageMigrationJobState, err error) (*SidecarMigration, error) {
	if !sidecar.EvsForkFound(err) && (errors.Is(err, sidecar.ErrSidecarNoIdentity) || errors.Is(err, sidecar.ErrStorageStoreUnreachable)) {
		// a store found with two histories is told as that, also where the other store is out of reach beside it
		return nil, &sidecarStorageRefusal{code: SidecarCodeUnavailable, message: sidecarStorageMigrationNotOpen}
	}
	if err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	return sidecarStorageMigrationOfJob(state), nil
}

// One act of the core's jobs.
func (self *sidecarStorageMoveRunner) jobAct(act func(jobs *sidecar.StorageMigrationJobs) (*sidecar.StorageMigrationJobState, error)) (*SidecarMigration, error) {
	if self.jobs == nil {
		return nil, &sidecarStorageRefusal{code: SidecarCodeUnavailable, message: sidecarStorageMigrationNotOpen}
	}
	return sidecarStorageMigrationAnswer(act(self.jobs))
}

// See sidecarStorageBackend: the person's act in the app. A move to a plan's hosted storage is the core's own runner's,
// and every other migration the core's jobs'.
func (self *sidecarStorageMoveRunner) migrate(ctx context.Context, args *sidecarStorageMigrateArgs) (*SidecarMigration, error) {
	if args.clashId == nil && self.holdsHome(args.migrationId) {
		return self.startHome(ctx, args)
	}
	if args.clashId == nil && self.holdsMove(args.migrationId) {
		return self.startMove(ctx, args)
	}
	params := &sidecar.StorageMigrateParams{
		MigrationId: sidecarCoreIdOf(args.migrationId), ClashId: sidecarCoreIdOf(args.clashId),
		Choice: sidecar.SidecarMigrationResolution(args.choice), Approve: args.approve, Approved: args.approved,
	}
	switch {
	case args.destinationId != nil:
		params.Destination = args.destinationId.String()
	case args.hosted:
		params.Destination = sidecar.StorageDestinationHosted
	}
	return self.jobAct(func(jobs *sidecar.StorageMigrationJobs) (*sidecar.StorageMigrationJobState, error) {
		return jobs.Migrate(ctx, self.local, params, sidecar.SidecarActConfirmed)
	})
}

// See sidecarStorageBackend: as migrate.
func (self *sidecarStorageMoveRunner) pause(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	if self.holdsMove(migrationId) {
		return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
			return moves.Pause(sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
		})
	}
	return self.jobAct(func(jobs *sidecar.StorageMigrationJobs) (*sidecar.StorageMigrationJobState, error) {
		return jobs.Pause(ctx, self.local, sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
	})
}

// See sidecarStorageBackend: as migrate.
func (self *sidecarStorageMoveRunner) resume(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	if self.holdsMove(migrationId) {
		return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
			return moves.Resume(sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
		})
	}
	return self.jobAct(func(jobs *sidecar.StorageMigrationJobs) (*sidecar.StorageMigrationJobState, error) {
		return jobs.Resume(ctx, self.local, sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
	})
}

// Whether migrationId is a move of the core's runner, or what was offered of one.
func (self *sidecarStorageMoveRunner) holdsMove(migrationId *Id) bool {
	return migrationId != nil && (self.local.StorageMoves().Holds(sidecar.Id(migrationId.id)) || self.holdsHome(migrationId))
}

// A record of this device's as the runner knows it.
func (self *sidecarStorageMoveRunner) moveOfCore(ctx context.Context, record *sidecar.SidecarMigration) *SidecarMigration {
	if record.Home != nil {
		migration := self.homeOfCore(record)
		migration.setStays(sidecarMigrationStaysOf(self.local.StorageStays(record)), self.local.StorageStaysDeleteTime(record.Source))
		return migration
	}
	moves := self.local.StorageMoves()
	view := moves.View(record.MigrationId)
	migration := sidecarStorageMigrationOfCore(record, true)
	migration.PartId, migration.InApp = sidecarMigrationPartOf(string(record.Stage), view.LogStep(record.Stage)), true
	migration.planId = moves.Plan()
	migration.setStays(sidecarMigrationStaysOf(self.local.StorageStays(record)), nil)
	migration.WaitsFor, migration.WaitsForName = string(view.WaitsFor), view.WaitsForName
	migration.CanCancel = record.Cancels()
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
	move := moves.ElsewhereShown()
	if move == nil {
		return nil
	}
	migration := sidecarMigrationElsewhereOf(moves.Elsewhere(), moves.Devices(ctx, nil), moves.Plan(), time.Now())
	if migration != nil {
		migration.SignOutHintId = moves.LostSignOut(ctx, move)
	}
	return migration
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
		offer.RepoCount, offer.joinsAdmins = int64(len(sidecar.StorageMovingRepos(look.Repos))), look.JoinsAdmins()
		offer.setStays(sidecarMigrationStaysOf(look.Stays), nil)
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
		Notice:         strings.Join(sidecar.StoreRemovalNotice(record), "\n"),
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
	for _, repo := range record.MovingRepos() {
		if repo == nil {
			continue
		}
		row := &SidecarMigrationRepo{
			RepoId: sidecarIdOfValue(repo.RepoId), Name: repo.Name, ObjectCount: repo.ObjectCount, ByteCount: repo.ByteCount,
			Vault: repo.Vault, Admin: repo.Movable(), AdminDeviceId: sidecarIdOf(repo.AdminDeviceId), JoinsAdmins: repo.JoinsAdmins(), Step: string(repo.Step),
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
			WithRepoId: sidecarIdOf(clash.WithRepoId), Name: clash.Name, Choices: NewStringList(), ReviewItems: NewSidecarMigrationReviewItemList(),
			KeepBothName: clash.KeepBothName, KeepBothHeld: clash.KeepBothHeld, Choice: string(clash.Choice), Order: int32(min(max(clash.Order, 0), math.MaxInt32)),
			Review: clash.Review, Open: clash.Open(), Message: clash.Error,
		}
		if clash.ClashId != nil {
			row.ClashId = sidecarIdOf(clash.ClashId)
			for _, item := range clash.ReviewItems {
				row.ReviewItems.Add(&SidecarMigrationReviewItem{ItemId: item.Id, Kind: item.Kind, Label: item.Label})
			}
		}
		for _, choice := range clash.Answers() {
			row.Choices.Add(string(choice))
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
