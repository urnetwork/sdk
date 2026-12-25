//go:build !ios_extension && !js

// Storage().Migrations() (§18.5's SidecarMigrations; owner decision 816; D-SDK-33; §11.13.1's migration engine): the
// migration bar's and the wizard's calls. Each answers once, on a goroutine of its own.
//
//	List     each migration whose source this device holds or whose holder it drives, pending, waiting on a clash,
//	         running or paused, and those done or failed lately (storage.migrations)
//	Start    the wizard's Move once every clash is answered, else STORAGE_CLASH_OPEN; destinationId one of the
//	         migration's Choices where it lists several, else nil; a repeat Start resumes a stopped one and approves a
//	         review the inventory asked for (storage.migrate, confirmed)
//	Resolve  keep-both, merge or skip, one of the clash's Choices; retry, skip or an offered take for a clash a repo's
//	         run raised (storage.migrate's clash, confirmed)
//	Pause    the run stopping at its next barrier (storage.pause, confirmed)
//	Resume   where it stopped (storage.resume, confirmed)
//
// Each act's answer is a SidecarResult whose Value is the migration's state after it; the state's migrations are read
// again. Progress comes as storage events, which the controller turns into a fresh List.
//
// The local backend's acts are the core's (StorageMigrationJobs), which ur daemon answers by too: each runs the
// migration as a job that outlives the call and ends with the Sidecar, a later Start or Resume going on from its record,
// and a store another device holds has its migrations listed and driven on that holder. Before enrollment, or while the
// store is locked, List is empty and an act answers UNAVAILABLE.

package sdk

import (
	"context"
	"errors"
	"math"
	"strings"

	"github.com/urnetwork/sidecar"
)

// An act before this app's sidecar is enrolled and unlocked, or as it closes.
const sidecarStorageMigrationNotOpen = "this device has no open store to move from"

// A Storage's migrations. Safe for concurrent use.
type SidecarMigrations struct {
	storage *SidecarStorage
}

// The bar's and the wizard's migrations (storage.migrations). Its answer also takes the state's place.
func (self *SidecarMigrations) List(callback SidecarMigrationListCallback) {
	storage := self.storage
	storage.run1(sidecarStorageReadFaultOf[SidecarMigrationList](storage, callback), func(ctx context.Context) error {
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
	storage.run1(storage.faultOf(callback), func(ctx context.Context) error {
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
	self.act(callback, func(ctx context.Context) (*SidecarMigration, error) {
		return self.storage.backend.migrate(ctx, &sidecarStorageMigrateArgs{migrationId: migrationId, destinationId: destinationId})
	})
}

// The person's answer to clashId: one of its Choices. While a migration waits for its review, a repo_id of its Repos
// with skip leaves that repo out of the move, and with retry takes it in again.
func (self *SidecarMigrations) Resolve(clashId *Id, choice string, callback SidecarResultCallback) {
	if clashId == nil || choice == "" {
		self.storage.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a clash and one of its choices are named"})
		return
	}
	self.answerClash(callback, &sidecarStorageMigrateArgs{clashId: clashId, choice: choice})
}

// The person's answer to the review of clashId's settings (DESIGN-UI ST9), where its row says Review: the ids of its
// ReviewItems to sign into the destination's settings, an empty list for none of them.
func (self *SidecarMigrations) ApproveSettings(clashId *Id, itemIds *StringList, callback SidecarResultCallback) {
	if clashId == nil || itemIds == nil {
		self.storage.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a clash and the settings to bring over are named"})
		return
	}
	self.answerClash(callback, &sidecarStorageMigrateArgs{clashId: clashId, approve: true, approved: itemIds.getAll()})
}

// One answer to a clash.
func (self *SidecarMigrations) answerClash(callback SidecarResultCallback, args *sidecarStorageMigrateArgs) {
	self.act(callback, func(ctx context.Context) (*SidecarMigration, error) {
		// a clash a repo's run raised is named by its repo in its migration, which the last list knows
		self.storage.stateLock.Lock()
		if migrationId, ok := self.storage.clashMigrations[args.clashId.id]; ok {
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

// See sidecarStorageBackend: the core's own records, and those of the store's holder.
func (self *sidecarStorageLocalBackend) migrations(ctx context.Context) ([]*SidecarMigration, error) {
	list, err := self.jobs.List(ctx, self.local)
	if errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		// before enrollment, or while the store is locked: no record to read
		return []*SidecarMigration{}, nil
	}
	if err != nil {
		return nil, sidecarStorageLocalErr(err)
	}
	migrations := make([]*SidecarMigration, 0, len(list.Migrations))
	for _, state := range list.Migrations {
		migrations = append(migrations, sidecarStorageMigrationOfJob(state))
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

// See sidecarStorageBackend: the person's act in the app.
func (self *sidecarStorageLocalBackend) migrate(ctx context.Context, args *sidecarStorageMigrateArgs) (*SidecarMigration, error) {
	params := &sidecar.StorageMigrateParams{
		MigrationId: sidecarCoreIdOf(args.migrationId), ClashId: sidecarCoreIdOf(args.clashId),
		Choice: sidecar.SidecarMigrationResolution(args.choice), Approve: args.approve, Approved: args.approved,
	}
	if args.destinationId != nil {
		params.Destination = args.destinationId.String()
	}
	return sidecarStorageMigrationAnswer(self.jobs.Migrate(ctx, self.local, params, sidecar.SidecarActConfirmed))
}

// See sidecarStorageBackend: the person's act in the app.
func (self *sidecarStorageLocalBackend) pause(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return sidecarStorageMigrationAnswer(self.jobs.Pause(ctx, self.local, *sidecarCoreIdOf(migrationId), sidecar.SidecarActConfirmed))
}

// See sidecarStorageBackend: the person's act in the app.
func (self *sidecarStorageLocalBackend) resume(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return sidecarStorageMigrationAnswer(self.jobs.Resume(ctx, self.local, *sidecarCoreIdOf(migrationId), sidecar.SidecarActConfirmed))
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
	for _, repo := range record.Repos {
		if repo == nil {
			continue
		}
		row := &SidecarMigrationRepo{
			RepoId: sidecarIdOfValue(repo.RepoId), Name: repo.Name, ObjectCount: repo.ObjectCount, ByteCount: repo.ByteCount,
			Vault: repo.Vault, Admin: repo.Movable(), AdminDeviceId: sidecarIdOf(repo.AdminDeviceId), JoinsAdmins: repo.JoinsAdmins(), Step: string(repo.Step),
			Finished: repo.Finished(), ClashId: sidecarIdOf(repo.ClashId), Message: repo.Error,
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
	JoinsAdmins   bool   `json:"joins_admins,omitempty"`
	Step          string `json:"step"`
	Finished      bool   `json:"finished,omitempty"`
	Error         string `json:"error,omitempty"`
}

// One setting of a clash's review as the daemon names it.
type sidecarControlStorageReviewItem struct {
	Id    string `json:"id"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

// One clash as the daemon names it.
type sidecarControlStorageMigrationClash struct {
	Clash        string                             `json:"clash"`
	Detected     bool                               `json:"detected,omitempty"`
	RepoId       *Id                                `json:"repo_id"`
	Reason       string                             `json:"reason"`
	WithRepoId   *Id                                `json:"with_repo_id,omitempty"`
	Name         string                             `json:"name,omitempty"`
	Kind         string                             `json:"kind,omitempty"`
	Choices      []string                           `json:"choices"`
	KeepBothName string                             `json:"keep_both_name,omitempty"`
	KeepBothHeld bool                               `json:"keep_both_held,omitempty"`
	Choice       string                             `json:"choice,omitempty"`
	Order        int                                `json:"order,omitempty"`
	Review       bool                               `json:"review,omitempty"`
	ReviewItems  []*sidecarControlStorageReviewItem `json:"review_items,omitempty"`
	Open         bool                               `json:"open"`
	Error        string                             `json:"error,omitempty"`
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
	Notice            []string                               `json:"notice,omitempty"`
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
}

// storage.migrate's params.
type sidecarControlStorageMigrateParams struct {
	Network     string   `json:"network,omitempty"`
	Migration   string   `json:"migration,omitempty"`
	Destination string   `json:"destination,omitempty"`
	Clash       string   `json:"clash,omitempty"`
	Choice      string   `json:"choice,omitempty"`
	Approve     bool     `json:"approve,omitempty"`
	Approved    []string `json:"approved,omitempty"`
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
		Notice:         strings.Join(self.Notice, "\n"),
		Running:        self.Running,
		Readmit:        NewSidecarDeviceList(),
		Message:        self.Error,
	}
	if migration.Message == "" {
		migration.Message = self.JobError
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
			Name: clash.Name, Kind: clash.Kind, Choices: NewStringList(), ReviewItems: NewSidecarMigrationReviewItemList(), KeepBothName: clash.KeepBothName,
			KeepBothHeld: clash.KeepBothHeld, Choice: clash.Choice, Order: int32(min(max(clash.Order, 0), math.MaxInt32)), Review: clash.Review,
			Open: clash.Open, Message: clash.Error,
		}
		if clashId, err := ParseId(clash.Clash); err == nil {
			row.ClashId = clashId
		}
		row.Choices.addAll(clash.Choices...)
		for _, item := range clash.ReviewItems {
			if item != nil {
				row.ReviewItems.Add(&SidecarMigrationReviewItem{ItemId: item.Id, Kind: item.Kind, Label: item.Label})
			}
		}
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
			Vault: repo.Vault, Admin: repo.Admin, AdminDeviceId: repo.AdminDeviceId, JoinsAdmins: repo.JoinsAdmins, Step: repo.Step,
			Finished: repo.Finished, Message: repo.Error,
		}
		if repo.RepoId != nil {
			row.ClashId = clashOfRepo[repo.RepoId.id]
		}
		migration.Repos.Add(row)
	}
	return migration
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
	params := &sidecarControlStorageMigrateParams{
		Network: self.network(), Choice: args.choice, Approve: args.approve, Approved: args.approved,
	}
	if args.migrationId != nil {
		params.Migration = args.migrationId.String()
	}
	if args.destinationId != nil {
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
