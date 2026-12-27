//go:build !ios_extension && !js

// Storage() (§18.5; owner decision 816; D-SDK-33, D-SDK-34, D-SDK-37, D-SDK-40): where a network's store lives, its
// caps, its export and the migrations and pairings that move and reach it, for the apps' migration bar, wizard,
// storage screen and quiet sync status (DESIGN-UI.md ST1 to ST18), which render what it reports and nothing more. It is
// shaped as Team()'s view controller, beside §18.5's calls:
//
//	State()            the storage as last read, as JSON, at once and never waiting: the status, the migrations, the
//	                   pairings, candidates and app controls, an export in flight, and each unread part with its code
//	Refresh()          reads every part again in the background; the listeners hear a change
//	AddListener        OnStorageChanged once a read differs from the one before: after Refresh, an act, and each
//	                   storage event, whose status takes the state's place at once
//	Status             §5.4's SidecarStorageState as SidecarStorageStatus (storage.status)
//	SetCap             this device's cap on the store it holds: 0 none (storage.cap, confirmed)
//	SetCacheCap        the cache of a store another device holds: 0 none, -1 the host class's default (storage.cache)
//	SetKeepOffline     whether that cache keeps a repo offline, evicting nothing of it, and KeepsOffline, whether it
//	                   does (storage.keep_offline)
//	SetStoreIndexer    an Owner's designation of the network's store indexer, or with neither id its removal
//	                   (storage.designate, confirmed)
//	Export             the held store, sealed, into a folder; resumable; Value the bytes written (storage.export)
//	Import             checks an export's manifest (storage.import, confirmed)
//	SetFolders         the app host's folder seam for Export and Import (§18.7's storage hosts)
//	SetBackup          a phone's backup switch for its island, the person's act; SetBackupHost applies it to the
//	                   island's directory at each start and change (QD-1563)
//	Migrations()       sidecar_storage_migrations.go
//	Pairings()         sidecar_storage_pairings.go
//	Bar()              the migration bar's one line, and AddBarListener (sidecar_storage_bar.go)
//
// Two backends: local over the core in this process (a phone's, or a desktop's own; storage_acts.go's acts), remote
// over ur daemon's storage methods (§5.8), each act that the daemon holds Confirm sent with confirmed set, the bound
// call being the person's act in the app's UI (D-CORE-13). No MCP session, hook or harness reaches this. A refusal is
// an answer, SidecarResult{Ok: false, Code: STORAGE_..., Message}; an error is a fault: a closed Sidecar, a daemon
// that does not answer, a store that cannot be read. Nothing here logs a path, a name or an id (I-13).
//
// A phone, or a desktop app's own Sidecar, holds its own island on Community with no store indexer, through the engines
// this sdk hands the core (sidecar_storage_engines.go), and never the network store. The core's storage component asks api for the
// limits at each generation on this sdk's hosts too (QD-1887), so an app knows its tier as a daemon does: its history,
// restricted sessions and grace notices follow it. The js leg has no Storage(): D-SDK-36's browser island is
// js/cmd/sidecarwasm's own.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// Storage()'s tunables.
type sidecarStorageSettings struct {
	// The bound of one act or one read of one part: 30 s, a control call's bound.
	CallTimeout time.Duration
	// The person's time for a presence check, or to unlock a computer for a pairing's match, beside CallTimeout, in an act
	// that may stop for one: 2 min, past the 60 s ur daemon's own prompt waits and what it signs and sends after it.
	PresenceTimeout time.Duration
	// The least time from one read's end to the next, so a burst of storage events reads once: 1 s. Non-positive
	// reads again at once.
	RefreshMinInterval time.Duration
	// How often a remote export's progress is asked of the daemon while it runs: 1 s.
	ExportPollInterval time.Duration
	// The longest message from the core or the daemon that an answer or the state repeats, in bytes: 512; a longer
	// one is cut at a character boundary.
	MessageMaxByteCount int
}

// The defaults, a fresh value each call.
func defaultSidecarStorageSettings() *sidecarStorageSettings {
	return &sidecarStorageSettings{
		CallTimeout:         30 * time.Second,
		PresenceTimeout:     2 * time.Minute,
		RefreshMinInterval:  1 * time.Second,
		ExportPollInterval:  1 * time.Second,
		MessageMaxByteCount: 512,
	}
}

// What SetCap and SetCacheCap send for a byte count, as the core's acts and storage.cap and storage.cache take them.
const (
	sidecarStorageChoiceBytes   = "bytes"
	sidecarStorageChoiceNone    = "none"
	sidecarStorageChoiceDefault = "default"
	// SetCacheCap's count for the host class's default.
	sidecarStorageCacheDefaultCount = -1
)

// The parts of the state, as its unavailable list names them.
const (
	sidecarStoragePartStatus     = "status"
	sidecarStoragePartMigrations = "migrations"
	sidecarStoragePartPairings   = "pairings"
	sidecarStoragePartBackup     = "backup"
)

// The section 3 refusal codes the sdk answers itself, as the core names them (storage_acts.go).
const (
	sidecarStorageRefused   = "STORAGE_REFUSED"
	sidecarStorageNotDriver = "STORAGE_NOT_DRIVER"
	sidecarStorageFolder    = "STORAGE_FOLDER"
)

// An export's states, as storage.export answers them.
const (
	sidecarStorageExportRunning = "running"
	sidecarStorageExportDone    = "done"
	sidecarStorageExportFailed  = "failed"
)

// The sdk's own refusals' words. None names an id or a path (I-13).
const (
	sidecarStorageRefusedBackupHost     = "only a phone's island goes into its OS backup"
	sidecarStorageRefusedExportRunning  = "an export of this network is running into another folder"
	sidecarStorageRefusedImportNotBuilt = "the export checked whole, but bringing it back over the store this device uses is not built yet"
)

var (
	// A daemon's reply that names neither the answer nor a refusal.
	errSidecarStorageReply = errors.New("the daemon's storage reply named nothing")
)

// An export as the state carries it: the one this controller runs, and how it ended. json in State.
type sidecarStorageExport struct {
	// running, done or failed.
	State string `json:"state"`
	// What the snapshot listed so far, and what this run wrote, the rest already in the folder.
	ObjectCount      int64 `json:"object_count"`
	ByteCount        int64 `json:"byte_count"`
	WrittenByteCount int64 `json:"written_byte_count"`
	KeptByteCount    int64 `json:"kept_byte_count,omitempty"`
	// failed: its refusal's code, and why.
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	// The folder, which State never carries: a path is the person's (I-13).
	dir string
}

// One part that could not be read. json in State.
type sidecarStorageUnavailable struct {
	Part    string `json:"part"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	// Its daemon did not answer.
	offline bool
	// what Code and Message were made of, which is in no JSON
	cause error
}

// Whether that is the part's answer rather than a failed read: a hosted or a network store refuses to list pairings,
// for it has none.
func (self *sidecarStorageUnavailable) isAnswer() bool {
	return self.Part == sidecarStoragePartPairings && self.Code == sidecarStorageRefused
}

// State's JSON.
type sidecarStorageState struct {
	Status     *SidecarStorageStatus `json:"status"`
	Migrations []*SidecarMigration   `json:"migrations"`
	// Pairing is open on this device until OpenUntilMillis.
	PairingControls        *sidecarStoragePairingControls `json:"pairing_controls,omitempty"`
	PairingOpen            bool                           `json:"pairing_open,omitempty"`
	PairingOpenUntilMillis int64                          `json:"pairing_open_until_millis,omitempty"`
	Pairings               []*SidecarPairing              `json:"pairings"`
	Candidates             []*SidecarDevice               `json:"candidates"`
	Export                 *sidecarStorageExport          `json:"export,omitempty"`
	// A phone's backup seam has applied the switch the status names.
	BackupApplied bool                         `json:"backup_applied,omitempty"`
	Unavailable   []*sidecarStorageUnavailable `json:"unavailable,omitempty"`
}

// The pairings as a backend reads them.
type sidecarStoragePairings struct {
	open            bool
	openUntilMillis int64
	pairings        []*SidecarPairing
	candidates      []*SidecarDevice
}

// What Storage() reaches: the core in this process, or ur daemon. Each answers a *sidecarStorageRefusal for a refusal.
type sidecarStorageBackend interface {
	status(ctx context.Context) (*SidecarStorageStatus, error)
	setCap(ctx context.Context, choice string, byteCount int64) (*SidecarStorageStatus, error)
	setCache(ctx context.Context, choice string, byteCount int64) (*SidecarStorageStatus, error)
	setFormat2(ctx context.Context, format2 sidecarStorageFormat2) (*SidecarStorageStatus, error)
	// Keeps repoId offline on this device or stops, where keep is set, and answers whether it is kept.
	keepOffline(ctx context.Context, repoId *Id, keep *bool) (bool, error)
	setBackup(ctx context.Context, enabled bool) (*SidecarStorageStatus, error)
	setStoreIndexer(ctx context.Context, sidecarId *Id, enclaveId *Id, signer SidecarPresenceSigner) (*SidecarStorageStatus, error)
	// Runs the export to its end, progress called as it moves; folders, where set, opens dir.
	export(ctx context.Context, dir string, folders SidecarStorageFolders, progress func(*sidecarStorageExport)) (*sidecarStorageExport, error)
	importExport(ctx context.Context, dir string, folders SidecarStorageFolders) (string, error)
	giveUpImport(ctx context.Context) error
	// Writes what a store that left this device never got into a new folder in dir, and answers that folder, "" with
	// nothing to write.
	exportLeft(ctx context.Context, dir string) (sidecarStorageLeft, error)
	migrations(ctx context.Context) ([]*SidecarMigration, error)
	migrate(ctx context.Context, args *sidecarStorageMigrateArgs) (*SidecarMigration, error)
	pause(ctx context.Context, migrationId *Id) (*SidecarMigration, error)
	resume(ctx context.Context, migrationId *Id) (*SidecarMigration, error)
	// What would move in a direction, a SidecarStorageMoveDirection* value, or why it can't, at sidecarMigrationPartOffer;
	// nil where nothing of the network's storage is to move that way.
	look(ctx context.Context, directionId string) (*SidecarMigration, error)
	// Takes back a move that changed nothing, with what was copied.
	cancelMove(ctx context.Context, migrationId *Id) (*SidecarMigration, error)
	useMobileData(ctx context.Context, migrationId *Id) (*SidecarMigration, error)
	goOnWithout(ctx context.Context, migrationId *Id, leave []*Id) (*SidecarMigration, error)
	answerRemovedDevice(ctx context.Context, migrationId *Id, remove bool) (*SidecarMigration, error)
	pauseSession(ctx context.Context, migrationId *Id) (*SidecarMigration, error)
	// migration is the one that the person read: the yes is to whom it names. An answer that
	// still asks names others.
	approveSecond(ctx context.Context, migration *SidecarMigration) (*SidecarMigration, error)
	pairings(ctx context.Context) (*sidecarStoragePairings, error)
	openPairing(ctx context.Context) (*sidecarStoragePairings, error)
	startPairing(ctx context.Context, peerId *Id) (*SidecarPairing, error)
	confirmPairing(ctx context.Context, peerId *Id, matches bool, signer SidecarPresenceSigner) (*SidecarPairing, error)
	unpair(ctx context.Context, peerId *Id, signer SidecarPresenceSigner) error
}

// A Sidecar's storage view controller. Safe for concurrent use.
type SidecarStorage struct {
	ctx      context.Context
	cancel   context.CancelFunc
	backend  sidecarStorageBackend
	settings *sidecarStorageSettings
	signer   SidecarPresenceSigner
	// The host is a phone, whose island the backup seam applies.
	phone bool
	// The island's directory, "" before the network is known: StateDir's store/<network_id>.
	storeRoot func() string
	// Admits a local act that can write the state directory, and ends it; nil admits always (remote, a test).
	beginWork func() (end func(), ok bool)
	// The clock a refresh's spacing, a remote export's poll and the bar's deadline wait on.
	after func(time.Duration) <-chan time.Time
	// The time the bar's deadlines are read against.
	now  func() time.Time
	wake chan struct{}
	// The migration bar's answer and its listeners (sidecar_storage_bar.go); its own lock, taken under stateLock and
	// never the other way.
	bar sidecarStorageBarFeed

	migrationsView *SidecarMigrations
	pairingsView   *SidecarPairings

	closeOnce    sync.Once
	removeEvents func()
	// held across one apply of the backup switch (sidecar_storage_backup.go), never under stateLock
	backupLock sync.Mutex

	// Each end of a read, whatever it found.
	readMonitor *connect.Monitor

	stateLock sync.Mutex
	state     sidecarStorageState
	// State's answer, "" until it is asked for after a change.
	stateJson string
	// What the listeners last heard of. What it points at is never written again.
	told      sidecarStorageState
	listeners map[*sidecarStorageListen]struct{}
	// The clash's migration, as the last list read it, which a raised clash's answer names.
	clashMigrations map[[16]byte][16]byte
	// The export this controller runs, nil for none since it was made.
	export *sidecarStorageExport
	// The app's seams, as it last set them.
	folders    SidecarStorageFolders
	backupHost SidecarStorageBackupHost
	// What the backup seam last applied, and to which directory; applied false until it answered 0.
	backupAppliedRoot     string
	backupAppliedIncluded bool
	backupApplied         bool
	// This device is an Owner's, as the last read of every part found it where a bar line needed it.
	barOwner bool
	// The bar's deadline a wait is set for, 0 none.
	barExpiryMillis int64
}

// One subscription: two registrations of one listener close independently.
type sidecarStorageListen struct {
	listener SidecarStorageListener
}

// A controller over backend, until ctx ends or close. events is the Sidecar's dispatch, whose storage events move the
// status; nil hears none.
func newSidecarStorage(ctx context.Context, backend sidecarStorageBackend, events *sidecarEventDispatch, settings *sidecarStorageSettings) *SidecarStorage {
	self := newSidecarStorageIdle(ctx, backend, events, settings)
	go self.run()
	return self
}

// newSidecarStorage with no reader running: Refresh reads nothing, and the state moves only by the calls' own answers
// and the storage events. A test of the calls alone takes it, so no read crosses a call.
func newSidecarStorageIdle(ctx context.Context, backend sidecarStorageBackend, events *sidecarEventDispatch, settings *sidecarStorageSettings) *SidecarStorage {
	cancelCtx, cancel := context.WithCancel(ctx)
	self := &SidecarStorage{
		ctx:             cancelCtx,
		cancel:          cancel,
		backend:         backend,
		settings:        settings,
		storeRoot:       func() string { return "" },
		after:           time.After,
		now:             time.Now,
		wake:            make(chan struct{}, 1),
		readMonitor:     connect.NewMonitor(),
		listeners:       map[*sidecarStorageListen]struct{}{},
		clashMigrations: map[[16]byte][16]byte{},
	}
	self.state = sidecarStorageState{Migrations: []*SidecarMigration{}, Pairings: []*SidecarPairing{}, Candidates: []*SidecarDevice{}}
	self.told = self.toldWithLock()
	self.migrationsView = &SidecarMigrations{storage: self}
	self.pairingsView = &SidecarPairings{storage: self}
	if events != nil {
		self.removeEvents = events.addListener(&sidecarStorageEvents{storage: self})
	}
	return self
}

// Hears the Sidecar's storage events.
type sidecarStorageEvents struct {
	storage *SidecarStorage
}

// A storage event's status takes the state's place at once, and the other parts are read again.
func (self *sidecarStorageEvents) SidecarEventReceived(event *SidecarEvent) {
	if event == nil || event.Kind != string(sidecar.SidecarEventStorage) || event.Storage == nil {
		return
	}
	self.storage.applyStatus(event.Storage)
	self.storage.Refresh()
}

// The storage view controller of this Sidecar, made at the first call and the same one at every call after, the
// Sidecar open or closed: nil on the local backend until the core runs its evs component (§18.5's "nil unless evs is
// registered"); on the remote backend the daemon's. A closed Sidecar's answers closed.
func (self *Sidecar) Storage() *SidecarStorage {
	storage, err := traceWithReturn(func() *SidecarStorage {
		self.stateLock.Lock()
		made := self.storage
		self.stateLock.Unlock()
		if made != nil {
			return made
		}
		local, remote := self.backends()
		if local != nil {
			if component, ok := self.component(SidecarComponentEvs).(*sidecar.EvsComponent); !ok || component == nil {
				return nil
			}
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.storage != nil {
			return self.storage
		}
		settings := defaultSidecarStorageSettings()
		var backend sidecarStorageBackend
		switch {
		case local != nil:
			backend = &sidecarStorageLocalBackend{
				sidecarStorageMoveRunner: sidecarStorageMoveRunner{
					local: local, beginWork: self.beginStorageWork, check: sidecarPresenceCheckOf(self.presenceSigner),
					jobs: sidecar.NewStorageMigrationJobs(self.ctx, self.beginStorageWork),
				},
				unlocker: self.approvalUnlocker,
			}
		case remote != nil:
			backend = &sidecarStorageRemoteBackend{remote: remote, exportPollInterval: settings.ExportPollInterval, after: time.After}
		default:
			return nil
		}
		storage := newSidecarStorage(self.ctx, backend, self.events, settings)
		storage.signer = self.presenceSigner
		if local != nil {
			storage.beginWork = self.beginStorageWork
			storage.phone = self.hostClass != nil && (self.hostClass.name == SidecarHostClassIos || self.hostClass.name == SidecarHostClassAndroid)
			storage.storeRoot = sidecarStorageStoreRootOf(local, self.settings.StateDir)
		}
		storage.folders = self.storageFolders
		if self.closed {
			storage.close()
		}
		self.storage = storage
		storage.Refresh()
		return storage
	})
	if err != nil {
		return nil
	}
	return storage
}

// Admits local work that writes the state directory, which Close joins.
func (self *Sidecar) beginStorageWork() (func(), bool) {
	if !self.beginLocalWork() {
		return nil, false
	}
	return self.localWork.Done, true
}

// Ends reads, acts' answers to listeners and the storage events. A call in flight answers closed.
func (self *SidecarStorage) close() {
	self.closeOnce.Do(func() {
		self.cancel()
		if self.removeEvents != nil {
			self.removeEvents()
		}
		self.stateLock.Lock()
		self.listeners = map[*sidecarStorageListen]struct{}{}
		self.stateLock.Unlock()
		// the bar's listeners hear its answer go, once
		self.bar.close()
	})
}

// Reads every part when woken, RefreshMinInterval apart, until close.
func (self *SidecarStorage) run() {
	var started <-chan struct{}
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.wake:
		case <-started:
		}
		// a read that panics changes nothing, and the next one goes on
		started = nil
		trace(func() { started = self.read().through(self.ctx) })
		if 0 < self.settings.RefreshMinInterval {
			select {
			case <-self.ctx.Done():
				return
			case <-self.after(self.settings.RefreshMinInterval):
			}
		}
	}
}

// Reads every part again in the background; the listeners hear a change.
func (self *SidecarStorage) Refresh() {
	trace(func() {
		select {
		case self.wake <- struct{}{}:
		default:
		}
	})
}

// One read of every part, which a device that still starts makes again before it tells of one (sidecar_view_starting.go).
func (self *SidecarStorage) read() *sidecarViewStart {
	defer self.readMonitor.NotifyAll()
	apply := func() {}
	start := sidecarReadStarted(self.ctx, func(ctx context.Context) (err error) {
		apply, err = self.readParts(ctx)
		return
	})
	if self.ctx.Err() == nil {
		apply()
	}
	return start
}

// Reads every part: the status first, since the others' refusals depend on its mode. Answers what puts it in the state,
// and what failed. A part's own refusal is no failure, and one whose read panics is unavailable, as one whose read fails.
func (self *SidecarStorage) readParts(ctx context.Context) (apply func(), failure error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.CallTimeout)
	defer cancel()
	unavailable := []*sidecarStorageUnavailable{}
	status, err := traceWithReturnError(func() (*SidecarStorageStatus, error) { return self.backend.status(ctx) })
	if err != nil {
		unavailable = append(unavailable, self.unavailableOf(sidecarStoragePartStatus, err))
	}
	migrations, migrationsErr := traceWithReturnError(func() ([]*SidecarMigration, error) { return self.backend.migrations(ctx) })
	if migrationsErr != nil {
		unavailable = append(unavailable, self.unavailableOf(sidecarStoragePartMigrations, migrationsErr))
	}
	pairings, pairingsErr := traceWithReturnError(func() (*sidecarStoragePairings, error) { return self.backend.pairings(ctx) })
	if pairingsErr != nil {
		unavailable = append(unavailable, self.unavailableOf(sidecarStoragePartPairings, pairingsErr))
	}
	owner := false
	if err == nil && migrationsErr == nil {
		owner = self.readBarOwner(ctx, status, migrations)
	}
	for _, part := range unavailable {
		if !part.isAnswer() {
			failure = errors.Join(err, migrationsErr, pairingsErr)
		}
	}
	return func() {
		self.applyParts(owner, status, err, migrations, migrationsErr, pairings, pairingsErr, unavailable)
	}, failure
}

func (self *SidecarStorage) applyParts(owner bool, status *SidecarStorageStatus, err error, migrations []*SidecarMigration, migrationsErr error, pairings *sidecarStoragePairings, pairingsErr error, unavailable []*sidecarStorageUnavailable) {
	self.update(func(state *sidecarStorageState) {
		self.barOwner = owner
		if err == nil {
			state.Status = status
		}
		if migrationsErr == nil {
			state.Migrations = migrations
			self.clashMigrations = sidecarStorageClashMigrations(migrations)
		}
		if pairingsErr == nil {
			state.PairingOpen, state.PairingOpenUntilMillis = pairings.open, pairings.openUntilMillis
			state.Pairings, state.Candidates = pairings.pairings, pairings.candidates
		}
		// a part that did not read keeps its last answer and names why
		kept := []*sidecarStorageUnavailable{}
		for _, part := range state.Unavailable {
			if part.Part == sidecarStoragePartBackup {
				kept = append(kept, part)
			}
		}
		state.Unavailable = append(kept, unavailable...)
	})
	self.applyBackup()
}

// What Resolve may name, each to its migration: the clash ids of migrations, and the repos of one whose review waits.
func sidecarStorageClashMigrations(migrations []*SidecarMigration) map[[16]byte][16]byte {
	clashes := map[[16]byte][16]byte{}
	for _, migration := range migrations {
		if migration.MigrationId == nil || migration.Clashes == nil {
			continue
		}
		if migration.NeedsReview && !migration.Reviewed && migration.Repos != nil {
			for _, repo := range migration.Repos.getAll() {
				if repo != nil && repo.RepoId != nil {
					clashes[repo.RepoId.id] = migration.MigrationId.id
				}
			}
		}
		for _, clash := range migration.Clashes.getAll() {
			if clash != nil && clash.ClashId != nil {
				clashes[clash.ClashId.id] = migration.MigrationId.id
			}
		}
	}
	return clashes
}

// err as the part's unavailable row: a refusal's code and words, else a fault's words, cut.
func (self *SidecarStorage) unavailableOf(part string, err error) *sidecarStorageUnavailable {
	row := &sidecarStorageUnavailable{Part: part, Code: SidecarCodeUnavailable, Message: self.cut(err.Error()), offline: sidecarIsOffline(err), cause: err}
	var refusal *sidecarStorageRefusal
	if errors.As(err, &refusal) {
		row.Code, row.Message = refusal.code, self.cut(refusal.message)
	}
	return row
}

// message cut at MessageMaxByteCount, at a character boundary.
func (self *SidecarStorage) cut(message string) string {
	if len(message) <= self.settings.MessageMaxByteCount {
		return message
	}
	end := self.settings.MessageMaxByteCount
	for 0 < end && !utf8.RuneStart(message[end]) {
		end -= 1
	}
	return message[:end]
}

// The status a storage event or an act answered takes the state's place.
func (self *SidecarStorage) applyStatus(status *SidecarStorageStatus) {
	if status == nil {
		return
	}
	self.update(func(state *sidecarStorageState) {
		state.Status = status
		kept := []*sidecarStorageUnavailable{}
		for _, part := range state.Unavailable {
			if part.Part != sidecarStoragePartStatus {
				kept = append(kept, part)
			}
		}
		state.Unavailable = kept
	})
	self.applyBackup()
}

// Changes the state under the lock and tells each listener once State's answer differs; the bar reads it again, its listeners
// hearing a change of its answer.
func (self *SidecarStorage) update(change func(state *sidecarStorageState)) {
	self.updateAt(0, change)
}

// update, the bar read as of floorMillis at the earliest.
func (self *SidecarStorage) updateAt(floorMillis int64, change func(state *sidecarStorageState)) {
	var bar *sidecarStorageBarRead
	var barOk bool
	var barMillis int64
	listeners := func() []SidecarStorageListener {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil {
			return nil
		}
		change(&self.state)
		bar, barOk, barMillis = self.beginBarWithLock(floorMillis)
		told := self.toldWithLock()
		if reflect.DeepEqual(&told, &self.told) {
			return nil
		}
		self.told = told
		self.stateJson = ""
		listeners := []SidecarStorageListener{}
		for listen := range self.listeners {
			listeners = append(listeners, listen.listener)
		}
		return listeners
	}()
	for _, listener := range listeners {
		trace(listener.OnStorageChanged)
	}
	self.finishBar(bar, barOk, barMillis)
}

// The state with what State adds to it. The parts are replaced and never written to, so one of them that did not
// change compares at once, however long it is. Called with stateLock held.
func (self *SidecarStorage) toldWithLock() sidecarStorageState {
	state := self.state
	state.PairingControls = state.pairingControls(self.now().UnixMilli())
	state.Export = self.export
	state.BackupApplied = self.backupApplied && self.backupAppliedIncluded
	if len(state.Unavailable) == 0 {
		state.Unavailable = nil
	}
	return state
}

// The state as JSON. Called with stateLock held.
func (self *SidecarStorage) encodeWithLock() string {
	state := self.toldWithLock()
	encoded, err := json.Marshal(&state)
	if err != nil {
		return `{"status":null,"migrations":[],"pairings":[],"candidates":[]}`
	}
	return string(encoded)
}

// The storage as last read, as JSON: see the file's header. Never waits on the core or the daemon.
func (self *SidecarStorage) State() string {
	state, _ := traceWithReturn(func() string {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		// A click can land after expiry and before the next daemon event.
		if self.state.PairingOpen && self.state.PairingOpenUntilMillis <= self.now().UnixMilli() {
			return self.encodeWithLock()
		}
		if self.stateJson == "" {
			self.stateJson = self.encodeWithLock()
		}
		return self.stateJson
	})
	return state
}

// Calls listener with each change of State until the answer closes; on a Go thread.
func (self *SidecarStorage) AddListener(listener SidecarStorageListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		if listener == nil {
			return newSub(func() {})
		}
		listen := &sidecarStorageListen{listener: listener}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil {
			return newSub(func() {})
		}
		self.listeners[listen] = struct{}{}
		return newSub(func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			delete(self.listeners, listen)
		})
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// The bar's, the wizard's and the storage screen's migrations (sidecar_storage_migrations.go).
func (self *SidecarStorage) Migrations() *SidecarMigrations {
	return self.migrationsView
}

// This island's pairings with other islands of its network (sidecar_storage_pairings.go).
func (self *SidecarStorage) Pairings() *SidecarPairings {
	return self.pairingsView
}

// Runs call within CallTimeout, away from the caller. call answers the app's callback itself and returns nil. One that
// panics has answered nothing, so fault answers with the panic: an app that waits for an answer always gets one.
func (self *SidecarStorage) run1(fault func(err error), call func(ctx context.Context) error) {
	self.runWithin(self.settings.CallTimeout, fault, call)
}

// run1 for an act that may stop for the person's presence check, whose time is beside the call's.
func (self *SidecarStorage) runSigned(fault func(err error), call func(ctx context.Context) error) {
	self.runWithin(self.settings.CallTimeout+self.settings.PresenceTimeout, fault, call)
}

// See run1: timeout is of the act's own work (sidecar_config_save.go).
func (self *SidecarStorage) runWithin(timeout time.Duration, fault func(err error), call func(ctx context.Context) error) {
	go func() {
		ctx, cancel := sidecar.WithRequestTimeout(self.ctx, nil, timeout)
		defer cancel()
		if err := traceWithError(func() error { return call(ctx) }); err != nil {
			trace(func() {
				fault(err)
			})
		}
	}()
}

// run1's fault for an act: err as callback's answer. The act may have gone before it panicked, so the state is read
// again, as after any other answer. A read's fault reads nothing again: a screen that asks at each change would go round.
func (self *SidecarStorage) faultOf(callback SidecarResultCallback) func(err error) {
	return func(err error) {
		self.answer(callback, "", err)
		self.Refresh()
	}
}

// run1's fault for a typed read: err as callback's answer, nil for no callback.
func sidecarStorageReadFaultOf[T any](storage *SidecarStorage, callback interface{ Result(result *T, err error) }) func(err error) {
	return func(err error) {
		if callback != nil {
			callback.Result(nil, storage.errOf(err))
		}
	}
}

// Answers callback once with err's result: a refusal as an answer, Ok for none, a fault as the error. value is the
// result's Value on Ok.
func (self *SidecarStorage) answer(callback SidecarResultCallback, value string, err error) {
	if callback == nil {
		return
	}
	result, err := self.resultOf(value, err)
	trace(func() {
		callback.Result(result, err)
	})
}

// err as a SidecarResult, or as the fault it is; closed once the controller closed, whatever the call did.
func (self *SidecarStorage) resultOf(value string, err error) (*SidecarResult, error) {
	if self.ctx.Err() != nil {
		return nil, errSidecarStorageClosed
	}
	if err == nil {
		return &SidecarResult{Ok: true, Value: value}, nil
	}
	var refusal *sidecarStorageRefusal
	if errors.As(err, &refusal) {
		return &SidecarResult{Ok: false, Code: refusal.code, Message: self.cut(refusal.message), left: refusal.left}, nil
	}
	var controlErr *sidecarControlError
	if errors.As(err, &controlErr) {
		// the daemon refused the call itself: a params error, a confirmation it requires, a locked sidecar
		return &SidecarResult{Ok: false, Code: SidecarCodeFailedPrecondition, Message: self.cut(controlErr.Message)}, nil
	}
	return nil, err
}

// err, or closed once the controller closed: a typed call's answer.
func (self *SidecarStorage) errOf(err error) error {
	if self.ctx.Err() != nil {
		return errSidecarStorageClosed
	}
	return err
}

// The network's storage now (storage.status). Its answer also takes the state's place.
func (self *SidecarStorage) Status(callback SidecarStorageStatusCallback) {
	self.run1(sidecarStorageReadFaultOf[SidecarStorageStatus](self, callback), func(ctx context.Context) error {
		status, err := self.backend.status(ctx)
		if err == nil {
			self.applyStatus(status)
		}
		if err = self.errOf(err); err != nil {
			status = nil
		}
		if callback != nil {
			trace(func() {
				callback.Result(status, err)
			})
		}
		return nil
	})
}

// This device's cap on any store it holds, now or later: 0 none, the default; the person's act (storage.cap,
// confirmed). STORAGE_REFUSED on a hosted network, STORAGE_NOT_DRIVER on a device that does not hold the store.
func (self *SidecarStorage) SetCap(byteCount int64, callback SidecarResultCallback) {
	choice := sidecarStorageChoiceBytes
	switch {
	case byteCount == 0:
		choice = sidecarStorageChoiceNone
	case byteCount < 0:
		self.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a cap is 0 for none or a positive byte count"})
		return
	}
	self.run1(self.faultOf(callback), func(ctx context.Context) error {
		status, err := self.backend.setCap(ctx, choice, byteCount)
		if err == nil {
			self.applyStatus(status)
		}
		self.answer(callback, "", err)
		return nil
	})
}

// Whether the store this device holds takes storage format 2 (versioning off for a path, the search index, saved
// logins, removing history), off until the person who holds it turns it on: their act alone, after the app asked them
// (storage.format2, confirmed), never an agent's. On alone deletes nothing. purge and drop delete for good, the first
// what a file with versioning off held before, the second a removed history once its wait ends, so the app's question
// names each. The call says the whole choice: one that leaves a deletion out turns it off. Off refuses new format-2
// writes and keeps what is written readable. STORAGE_REFUSED on a hosted network, STORAGE_NOT_DRIVER on a device that
// does not hold the store.
func (self *SidecarStorage) SetFormat2(on bool, purge bool, drop bool, callback SidecarResultCallback) {
	if !on && (purge || drop) {
		self.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a store deletes replaced or removed content only with storage format 2 on"})
		return
	}
	self.run1(self.faultOf(callback), func(ctx context.Context) error {
		status, err := self.backend.setFormat2(ctx, sidecarStorageFormat2{on: on, purge: purge, drop: drop})
		if err == nil {
			self.applyStatus(status)
		}
		self.answer(callback, "", err)
		return nil
	})
}

// This device's cache of a store another device holds: 0 none, -1 the host class's default; a lower cap evicts clean,
// unpinned content at once (storage.cache).
func (self *SidecarStorage) SetCacheCap(byteCount int64, callback SidecarResultCallback) {
	choice := sidecarStorageChoiceBytes
	switch {
	case byteCount == 0:
		choice = sidecarStorageChoiceNone
	case byteCount == sidecarStorageCacheDefaultCount:
		choice, byteCount = sidecarStorageChoiceDefault, 0
	case byteCount < 0:
		self.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a cache cap is 0 for none, -1 for the default or a positive byte count"})
		return
	}
	self.run1(self.faultOf(callback), func(ctx context.Context) error {
		status, err := self.backend.setCache(ctx, choice, byteCount)
		if err == nil {
			self.applyStatus(status)
		}
		self.answer(callback, "", err)
		return nil
	})
}

// Keeps a repo offline on this device, or stops, at once: this device's cache of a store another device holds never
// evicts it (storage.keep_offline). STORAGE_REFUSED where this device caches no other device's store, or knows no such repo.
func (self *SidecarStorage) SetKeepOffline(repoId *Id, keep bool, callback SidecarResultCallback) {
	self.keepOffline(repoId, &keep, callback)
}

// Whether this device keeps a repo offline (SetKeepOffline): the result's Value is "true" or "false".
func (self *SidecarStorage) KeepsOffline(repoId *Id, callback SidecarResultCallback) {
	self.keepOffline(repoId, nil, callback)
}

// See SetKeepOffline and KeepsOffline, whose keep is nil.
func (self *SidecarStorage) keepOffline(repoId *Id, keep *bool, callback SidecarResultCallback) {
	if repoId == nil {
		self.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "name a repo"})
		return
	}
	self.run1(self.faultOf(callback), func(ctx context.Context) error {
		kept, err := self.backend.keepOffline(ctx, repoId, keep)
		self.answer(callback, strconv.FormatBool(kept), err)
		return nil
	})
}

// An Owner's designation of the network's store indexer, the person's act in the app's UI (storage.designate,
// confirmed): sidecarId a ur daemon this device's store admits, or enclaveId the network's indexer enclave; exactly one.
// With neither, the store indexer's removal: the network's store goes back into the own storage of the computer this
// app's ur daemon runs on, wherever it is held now. That records a migration of reason store_removed, whose Notice says
// what moves, what each other device keeps and loses and what stays readable; nothing is signed or moved before
// Migrations().Start. An app that holds its Sidecar itself, as a phone does, is refused: it holds no network's store.
// STORAGE_REFUSED for any subject the signer refuses before anything is signed.
func (self *SidecarStorage) SetStoreIndexer(sidecarId *Id, enclaveId *Id, callback SidecarResultCallback) {
	if sidecarId != nil && enclaveId != nil {
		self.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a store indexer is a daemon or the indexer enclave, not both"})
		return
	}
	self.runSigned(self.faultOf(callback), func(ctx context.Context) error {
		status, err := self.backend.setStoreIndexer(ctx, sidecarId, enclaveId, self.signer)
		if err == nil {
			self.applyStatus(status)
			self.Refresh()
		}
		self.answer(callback, "", err)
		return nil
	})
}

// The store this device holds, sealed, with its manifest, into dir (storage.export): resumable, a second Export into
// the same folder writing only what it lacks. Progress is State's export, the listeners hearing each step; the result's
// Value the bytes this run wrote. One export at a time: another folder's answers STORAGE_REFUSED while one runs.
func (self *SidecarStorage) Export(dir string, callback SidecarResultCallback) {
	go func() {
		var folders SidecarStorageFolders
		started := func() *sidecarStorageRefusal {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.export != nil && self.export.State == sidecarStorageExportRunning {
				return &sidecarStorageRefusal{code: sidecarStorageRefused, message: sidecarStorageRefusedExportRunning}
			}
			folders = self.folders
			self.export = &sidecarStorageExport{State: sidecarStorageExportRunning, dir: dir}
			return nil
		}()
		if started != nil {
			self.answer(callback, "", started)
			return
		}
		self.update(func(*sidecarStorageState) {})
		// a panic is an export that failed, so the next one may run and the caller hears of this one
		result, err := traceWithReturnError(func() (*sidecarStorageExport, error) {
			return self.backend.export(self.ctx, dir, folders, func(progress *sidecarStorageExport) {
				self.update(func(*sidecarStorageState) {
					self.export = &sidecarStorageExport{
						State: progress.State, ObjectCount: progress.ObjectCount, ByteCount: progress.ByteCount,
						WrittenByteCount: progress.WrittenByteCount, KeptByteCount: progress.KeptByteCount, dir: dir,
					}
				})
			})
		})
		self.update(func(*sidecarStorageState) {
			ended := &sidecarStorageExport{State: sidecarStorageExportFailed, dir: dir}
			if result != nil {
				copied := *result
				ended = &copied
				ended.dir = dir
			}
			if err != nil {
				ended.State = sidecarStorageExportFailed
				ended.Code, ended.Message = SidecarCodeUnavailable, self.cut(err.Error())
				var refusal *sidecarStorageRefusal
				if errors.As(err, &refusal) {
					ended.Code, ended.Message = refusal.code, self.cut(refusal.message)
				}
			} else {
				ended.State = sidecarStorageExportDone
			}
			self.export = ended
		})
		value := ""
		if err == nil && result != nil {
			value = strconv.FormatInt(result.WrittenByteCount, 10)
		}
		self.answer(callback, value, err)
	}()
}

// Brings the export in dir back (storage.import, confirmed): the person's act. The export is checked whole before any
// write, STORAGE_EXPORT_INVALID where it fails. On a device that keeps a store of its own or uses the network's, the
// store of devices that are gone is restored beside it, and Value then says what it waits for, as the status' Restored
// does: "words", the 12 words RecoverWithCode takes. They bring it into use in the first case, and in the second they
// open it and its repos wait in Migrations for the person to move them. A copy of the store this device uses answers STORAGE_REFUSED: the core brings none back over a
// store in use. It takes as long as the export is large; one interrupted goes on at the next Import of the same export.
func (self *SidecarStorage) Import(dir string, callback SidecarResultCallback) {
	self.stateLock.Lock()
	folders := self.folders
	self.stateLock.Unlock()
	go trace(func() {
		// a panic is answered as the fault it is
		restored, err := traceWithReturnError(func() (string, error) {
			return self.backend.importExport(self.ctx, dir, folders)
		})
		self.answer(callback, restored, err)
	})
}

// Writes what this device made for a store that left it, and its own cannot take in, into a new folder in dir, an
// absolute one of this device's (storage.left.export, confirmed): the person's act, for text leaves the sealed store. The
// status' LeftCount says how much there is. The result's Value is the folder made, "" with nothing to write; its
// index.jsonl names each change, message, git push and record entry. Nothing on this device changes. Where some could not
// be read, the result is Ok with a Message that says how many are not in the folder.
func (self *SidecarStorage) ExportLeft(dir string, callback SidecarResultCallback) {
	go trace(func() {
		// a panic is answered as the fault it is
		left, err := traceWithReturnError(func() (sidecarStorageLeft, error) {
			return self.backend.exportLeft(self.ctx, dir)
		})
		result, err := self.resultOf(left.dir, err)
		if err == nil && result.Ok {
			result.Message = left.message()
		}
		if callback != nil {
			trace(func() {
				callback.Result(result, err)
			})
		}
	})
}

// What an export of a left store wrote: the folder made, "" with nothing to write, and how many items could not be read
// and so are not in it.
type sidecarStorageLeft struct {
	dir       string
	unwritten int
}

// What of it the person has to know, "" where all of it is there.
func (self sidecarStorageLeft) message() string {
	switch {
	case self.unwritten <= 0:
		return ""
	case self.unwritten == 1:
		return "1 item could not be read and is not in the folder. Its index.jsonl says why."
	}
	return fmt.Sprintf("%d items could not be read and are not in the folder. Its index.jsonl says why.", self.unwritten)
}

// Gives up the store Import brought back, until the 12 words took it into use: its copy on this device is deleted and
// the export stays as it is (storage.import with give_up, confirmed).
func (self *SidecarStorage) GiveUpImport(callback SidecarResultCallback) {
	self.run1(self.faultOf(callback), func(ctx context.Context) error {
		self.answer(callback, "", self.backend.giveUpImport(ctx))
		return nil
	})
}

// A phone's switch for its island in its iCloud or Google backup, sealed objects only, on by default: the person's act
// in the app's UI, kept in §5.9's storage.state; the backup host applies it to the island's directory. STORAGE_REFUSED
// on any other host, and on a phone whose store is not its own island.
func (self *SidecarStorage) SetBackup(enabled bool, callback SidecarResultCallback) {
	self.run1(self.faultOf(callback), func(ctx context.Context) error {
		status, err := self.backend.setBackup(ctx, enabled)
		if err == nil {
			self.applyStatus(status)
		}
		self.answer(callback, "", err)
		return nil
	})
}
