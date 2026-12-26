//go:build !ios_extension && !js

// Storage().Migrations() (§18.5's SidecarMigrations; owner decision 816; D-SDK-33; §11.13.1's migration engine): the
// migration bar's and the wizard's calls. Each answers once, on a goroutine of its own.
//
//	List     each migration whose source this device holds or whose holder it drives, pending, waiting on a clash,
//	         running or paused, and those done or failed lately (storage.migrations)
//	Start    the wizard's Move once every clash is answered, else STORAGE_CLASH_OPEN; destinationId one of the
//	         migration's Choices where it lists several, else nil; a repeat Start resumes a stopped one and approves a
//	         review the inventory asked for (storage.migrate, confirmed)
//	Resolve  keep-both, merge or skip, one of the clash's Choices; retry or skip for a clash a repo's run raised
//	         (storage.migrate's clash, confirmed)
//	Pause    the run stopping at its next barrier (storage.pause, confirmed)
//	Resume   where it stopped (storage.resume, confirmed)
//
// Each act's answer is a SidecarResult whose Value is the migration's state after it; the state's migrations are read
// again. Progress comes as storage events, which the controller turns into a fresh List.
//
// A move to a plan's hosted storage runs in an app too, by the core's own runner (sidecar_storage_move_local.go).
//
// Incomplete: the local backend lists the core's own migrations (StorageMigrationEngine.List) and answers every act of
// any other migration UNAVAILABLE. The acts run the migration as a job that outlives the call, which ur daemon's job layer does
// (daemon_storage_migrate.go: the jobs, a held store's migrations driven on its holder, a whole move's refusal, a
// review's approval); that layer links into no app host yet, and an app's own runner beside it would be a second
// copy of its rules. A store held elsewhere lists only this device's records locally.

package sdk

import (
	"context"
	"errors"
	"math"

	"github.com/urnetwork/sidecar"
)

// The local backend's acts, until the job layer links into app hosts (the file's comment).
const sidecarStorageMigrationActsNotBuilt = "moving a store from this app is not built yet: move it from ur daemon"

// A Storage's migrations. Safe for concurrent use.
type SidecarMigrations struct {
	storage *SidecarStorage
}

// The bar's and the wizard's migrations (storage.migrations). Its answer also takes the state's place.
func (self *SidecarMigrations) List(callback SidecarMigrationListCallback) {
	storage := self.storage
	storage.run1(func(ctx context.Context) error {
		migrations, err := storage.backend.migrations(ctx)
		if err == nil {
			storage.update(func(state *sidecarStorageState) {
				state.Migrations = migrations
				storage.clashMigrations = sidecarStorageClashMigrations(migrations)
			})
		}
		err = storage.errOf(err)
		if callback == nil {
			return nil
		}
		var list *SidecarMigrationList
		if err == nil {
			list = NewSidecarMigrationList()
			list.addAll(migrations...)
		}
		trace(func() {
			callback.Result(list, err)
		})
		return nil
	})
}

// Answers an act's callback with the migration's state, and reads the state's migrations again.
func (self *SidecarMigrations) act(callback SidecarResultCallback, act func(ctx context.Context) (*SidecarMigration, error)) {
	storage := self.storage
	storage.run1(func(ctx context.Context) error {
		migration, err := act(ctx)
		value := ""
		if err == nil && migration != nil {
			value = migration.State
		}
		storage.answer(callback, value, err)
		storage.Refresh()
		return nil
	})
}

// The wizard's Move: starts migrationId into destinationId, one of its Choices, or nil where it offers one store.
func (self *SidecarMigrations) Start(migrationId *Id, destinationId *Id, callback SidecarResultCallback) {
	if migrationId == nil {
		self.storage.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a migration is named"})
		return
	}
	self.start(&sidecarStorageMigrateArgs{migrationId: migrationId, destinationId: destinationId}, callback)
}

func (self *SidecarMigrations) start(args *sidecarStorageMigrateArgs, callback SidecarResultCallback) {
	self.act(callback, func(ctx context.Context) (*SidecarMigration, error) {
		return self.storage.backend.migrate(ctx, args)
	})
}

// The person's answer to clashId: one of its Choices.
func (self *SidecarMigrations) Resolve(clashId *Id, choice string, callback SidecarResultCallback) {
	if clashId == nil || choice == "" {
		self.storage.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a clash and one of its choices are named"})
		return
	}
	self.act(callback, func(ctx context.Context) (*SidecarMigration, error) {
		args := &sidecarStorageMigrateArgs{clashId: clashId, choice: choice}
		// a clash a repo's run raised is named by its repo in its migration, which the last list knows
		self.storage.stateLock.Lock()
		if migrationId, ok := self.storage.clashMigrations[clashId.id]; ok {
			args.migrationId = newId(migrationId)
		}
		self.storage.stateLock.Unlock()
		return self.storage.backend.migrate(ctx, args)
	})
}

// Stops migrationId's run at its next barrier.
func (self *SidecarMigrations) Pause(migrationId *Id, callback SidecarResultCallback) {
	if migrationId == nil {
		self.storage.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a migration is named"})
		return
	}
	self.act(callback, func(ctx context.Context) (*SidecarMigration, error) {
		return self.storage.backend.pause(ctx, migrationId)
	})
}

// Goes on with migrationId where it stopped.
func (self *SidecarMigrations) Resume(migrationId *Id, callback SidecarResultCallback) {
	if migrationId == nil {
		self.storage.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a migration is named"})
		return
	}
	self.act(callback, func(ctx context.Context) (*SidecarMigration, error) {
		return self.storage.backend.resume(ctx, migrationId)
	})
}

// Lets migrationId's run go on over a connection that costs by the byte.
func (self *SidecarMigrations) useMobileData(migrationId *Id, callback SidecarResultCallback) {
	self.act(callback, func(ctx context.Context) (*SidecarMigration, error) {
		return self.storage.backend.useMobileData(ctx, migrationId)
	})
}

// Goes on without the device that did the moving, which leaves the network.
// leave names what can't be kept, as the refusal before it did.
func (self *SidecarMigrations) goOnWithout(migrationId *Id, leave []*Id, callback SidecarResultCallback) {
	self.act(callback, func(ctx context.Context) (*SidecarMigration, error) {
		return self.storage.backend.goOnWithout(ctx, migrationId, leave)
	})
}

// Answers what migrationId asks about a device that was removed here.
func (self *SidecarMigrations) answerRemovedDevice(migrationId *Id, remove bool, callback SidecarResultCallback) {
	self.act(callback, func(ctx context.Context) (*SidecarMigration, error) {
		return self.storage.backend.answerRemovedDevice(ctx, migrationId, remove)
	})
}

// The person's yes, on their second device, to bring in what it stores, as they read it in
// migration.
func (self *SidecarMigrations) approveSecond(migration *SidecarMigration, callback SidecarResultCallback) {
	self.act(callback, func(ctx context.Context) (*SidecarMigration, error) {
		return self.storage.backend.approveSecond(ctx, migration)
	})
}

// Ends the answer of the session that migrationId waits for.
func (self *SidecarMigrations) pauseSession(migrationId *Id, callback SidecarResultCallback) {
	self.act(callback, func(ctx context.Context) (*SidecarMigration, error) {
		return self.storage.backend.pauseSession(ctx, migrationId)
	})
}

// See sidecarStorageBackend: the core's own records.
func (self *sidecarStorageLocalBackend) migrations(ctx context.Context) ([]*SidecarMigration, error) {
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
func (self *sidecarStorageLocalBackend) migrate(ctx context.Context, args *sidecarStorageMigrateArgs) (*SidecarMigration, error) {
	if args.clashId == nil && self.holdsMove(args.migrationId) {
		return self.startMove(ctx, args)
	}
	return nil, &sidecarStorageRefusal{code: SidecarCodeUnavailable, message: sidecarStorageMigrationActsNotBuilt}
}

// See sidecarStorageBackend: as migrate.
func (self *sidecarStorageLocalBackend) pause(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	if self.holdsMove(migrationId) {
		return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
			return moves.Pause(sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
		})
	}
	return nil, &sidecarStorageRefusal{code: SidecarCodeUnavailable, message: sidecarStorageMigrationActsNotBuilt}
}

// See sidecarStorageBackend: as migrate.
func (self *sidecarStorageLocalBackend) resume(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	if self.holdsMove(migrationId) {
		return self.moveAct(ctx, func(moves *sidecar.StorageMoves) (*sidecar.SidecarMigration, error) {
			return moves.Resume(sidecar.Id(migrationId.id), sidecar.SidecarActConfirmed)
		})
	}
	return nil, &sidecarStorageRefusal{code: SidecarCodeUnavailable, message: sidecarStorageMigrationActsNotBuilt}
}

// A store as the source and destination name it, and its holder's row among the choices.
func sidecarStorageStoreRowOf(mode string, holderId *Id, name string) *SidecarDevice {
	row := &SidecarDevice{SidecarId: holderId, Name: name, State: sidecarStorageDeviceLive}
	if mode == sidecarStorageModeHosted {
		row.State = SidecarStorageStoreHosted
	}
	return row
}

// A device row's state for a store's holder or a readmission's subject.
const sidecarStorageDeviceLive = "live"

// A count as an int64 the bindings carry, capped.
func sidecarStorageCount(count uint64) int64 {
	return int64(min(count, uint64(math.MaxInt64)))
}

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

// One store as the daemon's migrations name it.
type sidecarControlStorageStore struct {
	Mode     string `json:"mode"`
	HolderId *Id    `json:"holder_id,omitempty"`
	Name     string `json:"name,omitempty"`
}

// One readmission as the daemon names it.
type sidecarControlStorageReadmit struct {
	SidecarId *Id `json:"sidecar_id"`
}

// One repo as the daemon names it.
type sidecarControlStorageMigrationRepo struct {
	RepoId        *Id    `json:"repo_id"`
	Name          string `json:"name,omitempty"`
	Kind          string `json:"kind,omitempty"`
	ObjectCount   int64  `json:"object_count"`
	ByteCount     int64  `json:"byte_count"`
	Vault         bool   `json:"vault,omitempty"`
	Admin         bool   `json:"admin"`
	AdminDeviceId *Id    `json:"admin_device_id,omitempty"`
	Step          string `json:"step"`
	Finished      bool   `json:"finished,omitempty"`
	Error         string `json:"error,omitempty"`
	WholeArrival  bool   `json:"whole_arrival,omitempty"`
}

// One clash as the daemon names it.
type sidecarControlStorageMigrationClash struct {
	Clash        string   `json:"clash"`
	Detected     bool     `json:"detected,omitempty"`
	RepoId       *Id      `json:"repo_id"`
	Reason       string   `json:"reason"`
	WithRepoId   *Id      `json:"with_repo_id,omitempty"`
	Name         string   `json:"name,omitempty"`
	Kind         string   `json:"kind,omitempty"`
	Choices      []string `json:"choices"`
	KeepBothName string   `json:"keep_both_name,omitempty"`
	Choice       string   `json:"choice,omitempty"`
	Order        int      `json:"order,omitempty"`
	Review       bool     `json:"review,omitempty"`
	Open         bool     `json:"open"`
	Error        string   `json:"error,omitempty"`
}

// One migration as storage.migrations answers it.
type sidecarControlStorageMigration struct {
	MigrationId       *Id                                    `json:"migration_id"`
	Reason            string                                 `json:"reason"`
	State             string                                 `json:"state"`
	Source            sidecarControlStorageStore             `json:"source"`
	Choices           []sidecarControlStorageStore           `json:"choices"`
	Destination       *sidecarControlStorageStore            `json:"destination,omitempty"`
	Driver            *Id                                    `json:"driver,omitempty"`
	Readmit           []*sidecarControlStorageReadmit        `json:"readmit,omitempty"`
	Repos             []*sidecarControlStorageMigrationRepo  `json:"repos"`
	Clashes           []*sidecarControlStorageMigrationClash `json:"clashes,omitempty"`
	ByteCount         int64                                  `json:"byte_count"`
	RoomByteCount     int64                                  `json:"room_byte_count"`
	EstimateMs        int64                                  `json:"estimate_ms"`
	NeedsReview       bool                                   `json:"needs_review,omitempty"`
	Reviewed          bool                                   `json:"reviewed,omitempty"`
	FinishedByteCount int64                                  `json:"finished_byte_count"`
	Running           bool                                   `json:"running,omitempty"`
	Error             string                                 `json:"error,omitempty"`
	JobError          string                                 `json:"job_error,omitempty"`
	Holder            *Id                                    `json:"holder,omitempty"`

	// a move to a plan's hosted storage alone
	LogStep           string                    `json:"log_step,omitempty"`
	WaitsFor          string                    `json:"waits_for,omitempty"`
	WaitsForName      string                    `json:"waits_for_name,omitempty"`
	WaitsForCount     int64                     `json:"waits_for_count,omitempty"`
	ClosedName        string                    `json:"closed_name,omitempty"`
	TrashNames        []string                  `json:"trash_names,omitempty"`
	ReconnectNames    []string                  `json:"reconnect_names,omitempty"`
	DepositingNames   []string                  `json:"depositing_names,omitempty"`
	ReaderNames       []string                  `json:"reader_names,omitempty"`
	Plan              string                    `json:"plan,omitempty"`
	Stage             string                    `json:"stage,omitempty"`
	KeptByteCount     int64                     `json:"kept_byte_count,omitempty"`
	KeptCount         int64                     `json:"kept_count,omitempty"`
	NeedNanoUsd       int64                     `json:"need_nano_usd,omitempty"`
	IncludedByteCount int64                     `json:"included_byte_count,omitempty"`
	MonthNanoUsd      int64                     `json:"month_nano_usd,omitempty"`
	RepoCount         int64                     `json:"repo_count,omitempty"`
	FinishedRepoCount int64                     `json:"finished_repo_count"`
	HeardAtMs         int64                     `json:"heard_at,omitempty"`
	HolderPhone       bool                      `json:"holder_phone,omitempty"`
	Lost              bool                      `json:"lost,omitempty"`
	LostChanges       bool                      `json:"lost_changes,omitempty"`
	Devices           []*sidecarMigrationDevice `json:"devices,omitempty"`
	InApp             bool                      `json:"in_app,omitempty"`
}

// storage.look_for_team's reply.
type sidecarControlStorageLookForTeamReply struct {
	Migration     *sidecarControlStorageMigration `json:"migration,omitempty"`
	Blocked       string                          `json:"blocked,omitempty"`
	BlockedName   string                          `json:"blocked_name,omitempty"`
	NeedByteCount int64                           `json:"need_byte_count,omitempty"`
	NeedsSecond   bool                            `json:"needs_second,omitempty"`
	Refusal       *sidecarControlStorageRefusal   `json:"refusal,omitempty"`
}

// storage.migrations's reply.
type sidecarControlStorageMigrationsReply struct {
	Migrations []*sidecarControlStorageMigration `json:"migrations"`
	Refusal    *sidecarControlStorageRefusal     `json:"refusal,omitempty"`
}

// storage.migrate's, storage.pause's and storage.resume's reply.
type sidecarControlStorageMigrateReply struct {
	Migration *sidecarControlStorageMigration `json:"migration,omitempty"`
	Refusal   *sidecarControlStorageRefusal   `json:"refusal,omitempty"`
	// beside storage.go_on_without's refusal: what can't be kept
	Left []*sidecarControlStorageLeft `json:"left,omitempty"`
	// beside it in place of Left, while that can't be said: the computers that have to be on first
	TurnOn []*sidecarControlStorageTurnOn `json:"turn_on,omitempty"`
}

type sidecarControlStorageLeft struct {
	RepoId  *Id  `json:"repo_id"`
	Keyless bool `json:"keyless,omitempty"`
}

type sidecarControlStorageTurnOn struct {
	SidecarId *Id    `json:"sidecar_id"`
	Name      string `json:"name"`
	Phone     bool   `json:"phone,omitempty"`
	HeardAtMs int64  `json:"heard_at,omitempty"`
}

// storage.go_on_without's params.
type sidecarControlStorageGoOnWithoutParams struct {
	Network   string `json:"network,omitempty"`
	Migration string `json:"migration"`
	Leave     []*Id  `json:"leave,omitempty"`
}

// storage.migrate's params.
type sidecarControlStorageMigrateParams struct {
	Network     string `json:"network,omitempty"`
	Migration   string `json:"migration,omitempty"`
	Destination string `json:"destination,omitempty"`
	Clash       string `json:"clash,omitempty"`
	Choice      string `json:"choice,omitempty"`
}

// storage.pause's and storage.resume's params.
type sidecarControlStorageMigrationParams struct {
	Network   string `json:"network,omitempty"`
	Migration string `json:"migration"`
}

// The daemon's migration as the bindings carry it: driven here where the daemon names itself its driver.
func (self *sidecarControlStorageMigration) bound() *SidecarMigration {
	migration := &SidecarMigration{
		MigrationId:    self.MigrationId,
		Reason:         self.Reason,
		Source:         self.Source.Mode,
		SourceName:     self.Source.Name,
		Choices:        NewSidecarDeviceList(),
		State:          self.State,
		Driver:         self.Driver != nil,
		HeldElsewhere:  self.Holder != nil,
		Repos:          NewSidecarMigrationRepoList(),
		Clashes:        NewSidecarMigrationClashList(),
		ByteCount:      self.ByteCount,
		MovedByteCount: self.FinishedByteCount,
		RoomByteCount:  self.RoomByteCount,
		EstimateMillis: self.EstimateMs,
		NeedsReview:    self.NeedsReview,
		Reviewed:       self.Reviewed,
		Running:        self.Running,
		Readmit:        NewSidecarDeviceList(),
		Message:        self.Error,
	}
	if migration.Message == "" {
		migration.Message = self.JobError
	}
	if self.Stage != "" || self.LogStep != "" || 0 < self.RepoCount || 0 < len(self.Devices) {
		self.boundMove(migration)
	}
	for _, choice := range self.Choices {
		migration.Choices.Add(sidecarStorageStoreRowOf(choice.Mode, choice.HolderId, choice.Name))
	}
	if destination := self.Destination; destination != nil {
		migration.Destination = destination.Mode
		migration.DestinationId = destination.HolderId
		migration.DestinationName = destination.Name
	}
	for _, readmit := range self.Readmit {
		if readmit != nil {
			migration.Readmit.Add(&SidecarDevice{SidecarId: readmit.SidecarId, State: sidecarStorageDeviceLive})
		}
	}
	clashOfRepo := map[[16]byte]*Id{}
	for _, clash := range self.Clashes {
		if clash == nil {
			continue
		}
		row := &SidecarMigrationClash{
			Detected: clash.Detected, Reason: clash.Reason, RepoId: clash.RepoId, WithRepoId: clash.WithRepoId,
			Name: clash.Name, Kind: clash.Kind, Choices: NewStringList(), KeepBothName: clash.KeepBothName,
			Choice: clash.Choice, Order: int32(min(max(clash.Order, 0), math.MaxInt32)), Review: clash.Review,
			Open: clash.Open, Message: clash.Error,
		}
		if clashId, err := ParseId(clash.Clash); err == nil {
			row.ClashId = clashId
		}
		row.Choices.addAll(clash.Choices...)
		if row.ClashId != nil && row.RepoId != nil {
			clashOfRepo[row.RepoId.id] = row.ClashId
		}
		migration.Clashes.Add(row)
	}
	for _, repo := range self.Repos {
		if repo == nil {
			continue
		}
		row := &SidecarMigrationRepo{
			RepoId: repo.RepoId, Name: repo.Name, Kind: repo.Kind, ObjectCount: repo.ObjectCount, ByteCount: repo.ByteCount,
			Vault: repo.Vault, Admin: repo.Admin, AdminDeviceId: repo.AdminDeviceId, Step: repo.Step,
			Finished: repo.Finished, Message: repo.Error, WholeArrival: repo.WholeArrival,
		}
		if repo.RepoId != nil {
			row.ClashId = clashOfRepo[repo.RepoId.id]
		}
		migration.Repos.Add(row)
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

// Fills what a move to a plan's hosted storage says beside the rest.
func (self *sidecarControlStorageMigration) boundMove(migration *SidecarMigration) {
	migration.PartId, migration.WaitsFor, migration.InApp = sidecarMigrationPartOf(self.Stage, self.LogStep), self.WaitsFor, self.InApp
	migration.planId = self.Plan
	migration.WaitsForName, migration.Phase = self.WaitsForName, sidecarMigrationPhaseOf(self.Stage)
	migration.closedName = self.ClosedName
	migration.KeptByteCount, migration.KeptCount = self.KeptByteCount, self.KeptCount
	migration.WaitsForCount, migration.trashNames, migration.reconnectNames = self.WaitsForCount, self.TrashNames, self.ReconnectNames
	migration.depositingNames, migration.readerNames = self.DepositingNames, self.ReaderNames
	migration.IncludedByteCount, migration.MonthNanoUsd, migration.NeedNanoUsd = self.IncludedByteCount, self.MonthNanoUsd, self.NeedNanoUsd
	migration.RepoCount, migration.MovedRepoCount = self.RepoCount, self.FinishedRepoCount
	migration.HeardMillis, migration.Lost, migration.LostChanges = self.HeardAtMs, self.Lost, self.LostChanges
	if self.Holder != nil {
		// another device's part, as our servers have it: nothing is asked of it from here
		migration.HeldElsewhere, migration.Driver = false, false
		migration.DriverName, migration.DriverPhone = self.Source.Name, self.HolderPhone
	}
	for _, device := range self.Devices {
		if device != nil {
			migration.devices = append(migration.devices, device)
		}
	}
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) lookForTeam(ctx context.Context) (*SidecarMigration, error) {
	reply := &sidecarControlStorageLookForTeamReply{}
	if err := self.remote.call(ctx, sidecarControlMethodStorageLookForTeam, &sidecarControlStorageParams{Network: self.network()}, false, reply); err != nil {
		return nil, err
	}
	if err := reply.Refusal.refusal(); err != nil {
		return nil, err
	}
	if reply.Migration == nil && reply.Blocked == "" {
		return nil, nil
	}
	offer := newSidecarMigrationOffer()
	if reply.Migration != nil {
		offer = reply.Migration.bound()
	}
	offer.Blocked, offer.BlockedName = reply.Blocked, reply.BlockedName
	offer.NeedByteCount, offer.NeedsSecond = reply.NeedByteCount, reply.NeedsSecond
	return offer, nil
}

// See sidecarStorageBackend: a daemon's move never waits for a connection that costs nothing.
func (self *sidecarStorageRemoteBackend) useMobileData(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return nil, &sidecarStorageRefusal{code: SidecarCodeUnavailable, message: "ur daemon moves over any connection"}
}

// See sidecarStorageBackend. The answer has no migration where our servers list none any more.
func (self *sidecarStorageRemoteBackend) goOnWithout(ctx context.Context, migrationId *Id, leave []*Id) (*SidecarMigration, error) {
	params := &sidecarControlStorageGoOnWithoutParams{Network: self.network(), Migration: migrationId.String(), Leave: leave}
	reply := &sidecarControlStorageMigrateReply{}
	if err := self.remote.call(ctx, sidecarControlMethodStorageGoOnWithout, params, true, reply); err != nil {
		return nil, err
	}
	if reply.Refusal != nil && 0 < len(reply.TurnOn) {
		left := &sidecarStorageLeftRepos{}
		for _, device := range reply.TurnOn {
			if device == nil || device.SidecarId == nil {
				return nil, reply.Refusal.refusal()
			}
			left.turnOn = append(left.turnOn, newSidecarStorageMoveTurnOnRow(device.SidecarId.String(), device.Name, device.Phone, device.HeardAtMs))
		}
		return nil, &sidecarStorageRefusal{code: reply.Refusal.Code, message: reply.Refusal.Message, left: left}
	}
	if reply.Refusal != nil && 0 < len(reply.Left) {
		left := &sidecarStorageLeftRepos{}
		for _, repo := range reply.Left {
			switch {
			case repo == nil || repo.RepoId == nil:
				return nil, reply.Refusal.refusal()
			case repo.Keyless:
				left.keylessIds = append(left.keylessIds, repo.RepoId)
			default:
				left.repoIds = append(left.repoIds, repo.RepoId)
			}
		}
		return nil, &sidecarStorageRefusal{code: reply.Refusal.Code, message: reply.Refusal.Message, left: left}
	}
	if err := reply.Refusal.refusal(); err != nil {
		return nil, err
	}
	if reply.Migration == nil {
		return nil, nil
	}
	return reply.Migration.bound(), nil
}

// storage.answer_removed_device's params.
type sidecarControlStorageAnswerRemovedParams struct {
	Network   string `json:"network,omitempty"`
	Migration string `json:"migration"`
	Remove    bool   `json:"remove"`
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) answerRemovedDevice(ctx context.Context, migrationId *Id, remove bool) (*SidecarMigration, error) {
	params := &sidecarControlStorageAnswerRemovedParams{Network: self.network(), Migration: migrationId.String(), Remove: remove}
	return self.callMigrate(ctx, sidecarControlMethodStorageAnswerGone, params)
}

// storage.approve_second's params.
type sidecarControlStorageApproveSecondParams struct {
	Network         string   `json:"network,omitempty"`
	Migration       string   `json:"migration"`
	ReaderNames     []string `json:"reader_names,omitempty"`
	DepositingNames []string `json:"depositing_names,omitempty"`
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) approveSecond(ctx context.Context, migration *SidecarMigration) (*SidecarMigration, error) {
	return self.callMigrate(ctx, sidecarControlMethodStorageApproveSecond, &sidecarControlStorageApproveSecondParams{
		Network: self.network(), Migration: migration.MigrationId.String(), ReaderNames: migration.readerNames, DepositingNames: migration.depositingNames,
	})
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) pauseSession(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	params := &sidecarControlStorageMigrationParams{Network: self.network(), Migration: migrationId.String()}
	return self.callMigrate(ctx, sidecarControlMethodStoragePauseSession, params)
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) migrations(ctx context.Context) ([]*SidecarMigration, error) {
	reply := &sidecarControlStorageMigrationsReply{}
	if err := self.remote.call(ctx, sidecarControlMethodStorageMigrations, &sidecarControlStorageParams{Network: self.network()}, false, reply); err != nil {
		return nil, err
	}
	if err := reply.Refusal.refusal(); err != nil {
		return nil, err
	}
	migrations := make([]*SidecarMigration, 0, len(reply.Migrations))
	for _, migration := range reply.Migrations {
		if migration != nil {
			migrations = append(migrations, migration.bound())
		}
	}
	return migrations, nil
}

// A migrate method's call.
func (self *sidecarStorageRemoteBackend) callMigrate(ctx context.Context, method string, params any) (*SidecarMigration, error) {
	reply := &sidecarControlStorageMigrateReply{}
	if err := self.remote.call(ctx, method, params, true, reply); err != nil {
		return nil, err
	}
	if err := reply.Refusal.refusal(); err != nil {
		return nil, err
	}
	if reply.Migration == nil {
		return nil, errSidecarStorageReply
	}
	return reply.Migration.bound(), nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) migrate(ctx context.Context, args *sidecarStorageMigrateArgs) (*SidecarMigration, error) {
	params := &sidecarControlStorageMigrateParams{Network: self.network(), Choice: args.choice}
	if args.migrationId != nil {
		params.Migration = args.migrationId.String()
	}
	if args.hosted {
		params.Destination = SidecarStorageStoreHosted
	} else if args.destinationId != nil {
		params.Destination = args.destinationId.String()
	}
	if args.clashId != nil {
		params.Clash = args.clashId.String()
	}
	return self.callMigrate(ctx, sidecarControlMethodStorageMigrate, params)
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) pause(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	params := &sidecarControlStorageMigrationParams{Network: self.network(), Migration: migrationId.String()}
	return self.callMigrate(ctx, sidecarControlMethodStoragePause, params)
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) resume(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	params := &sidecarControlStorageMigrationParams{Network: self.network(), Migration: migrationId.String()}
	return self.callMigrate(ctx, sidecarControlMethodStorageResume, params)
}
