//go:build !ios_extension && !js

package sdk

// Storage()'s view controller (sidecar_storage.go) over a fake backend: State reads every part and follows storage
// events; each act maps its arguments as §18.5 gives them and answers a refusal as a result with its code, a fault as
// the error; an export reports its progress in State, one at a time; a folder seam fails closed; and on the local
// backend Storage() is nil until the core runs evs, answers the core's refusals, and closes with the Sidecar.
// Synthetic values only.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A backend in memory: each call recorded, its answers what the test set.
type testStorageBackend struct {
	stateLock sync.Mutex
	calls     []string
	// the status each read and act answers
	statusValue *SidecarStorageStatus
	// an error by call name, answered in place of the call
	errs          map[string]error
	migrationList []*SidecarMigration
	pairingsValue *sidecarStoragePairings
	migrateArgs   []*sidecarStorageMigrateArgs
	confirms      []*Id
	// export: each step sent to progress, then it waits for release, answering ended
	exportSteps []*sidecarStorageExport
	exportHeld  chan struct{}
	exportEnded *sidecarStorageExport
	// how many items an export of a left store could not read
	unwritten int
	backups   []bool
}

func newTestStorageBackend() *testStorageBackend {
	return &testStorageBackend{
		statusValue:   &SidecarStorageStatus{Mode: sidecarStorageModeIsland, Holder: "phone", HolderThis: true, Backup: true},
		errs:          map[string]error{},
		migrationList: []*SidecarMigration{},
		pairingsValue: &sidecarStoragePairings{pairings: []*SidecarPairing{}, candidates: []*SidecarDevice{}},
	}
}

// Records call and answers its error, if the test set one, or panics with it where it is a testStoragePanic.
func (self *testStorageBackend) record(call string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, call)
	name, _, _ := strings.Cut(call, " ")
	err := self.errs[name]
	if _, panics := err.(testStoragePanic); panics {
		panic(err)
	}
	return err
}

// An error that a testStorageBackend's call panics with.
type testStoragePanic struct{}

func (self testStoragePanic) Error() string {
	return "a synthetic panic"
}

func (self *testStorageBackend) setErr(name string, err error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.errs[name] = err
}

func (self *testStorageBackend) setStatus(status *SidecarStorageStatus) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.statusValue = status
}

func (self *testStorageBackend) currentStatus() *SidecarStorageStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	status := *self.statusValue
	return &status
}

// The calls but the reads, in order.
func (self *testStorageBackend) acts() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	acts := []string{}
	for _, call := range self.calls {
		if call != "status" && call != "migrations" && call != "pairings" {
			acts = append(acts, call)
		}
	}
	return acts
}

func (self *testStorageBackend) status(ctx context.Context) (*SidecarStorageStatus, error) {
	if err := self.record("status"); err != nil {
		return nil, err
	}
	return self.currentStatus(), nil
}

func (self *testStorageBackend) setCap(ctx context.Context, choice string, byteCount int64) (*SidecarStorageStatus, error) {
	if err := self.record("cap " + choice + " " + testStorageCount(byteCount)); err != nil {
		return nil, err
	}
	return self.currentStatus(), nil
}

func (self *testStorageBackend) setFormat2(ctx context.Context, format2 sidecarStorageFormat2) (*SidecarStorageStatus, error) {
	if err := self.record(fmt.Sprintf("format2 %t purge %t drop %t", format2.on, format2.purge, format2.drop)); err != nil {
		return nil, err
	}
	return self.currentStatus(), nil
}

func (self *testStorageBackend) setCache(ctx context.Context, choice string, byteCount int64) (*SidecarStorageStatus, error) {
	if err := self.record("cache " + choice + " " + testStorageCount(byteCount)); err != nil {
		return nil, err
	}
	return self.currentStatus(), nil
}

func (self *testStorageBackend) keepOffline(ctx context.Context, repoId *Id, keep *bool) (bool, error) {
	call := "kept"
	if keep != nil {
		call = "keep " + strconv.FormatBool(*keep)
	}
	if err := self.record(call); err != nil {
		return false, err
	}
	return keep == nil || *keep, nil
}

func (self *testStorageBackend) setBackup(ctx context.Context, enabled bool) (*SidecarStorageStatus, error) {
	if err := self.record("backup"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	self.backups = append(self.backups, enabled)
	status := *self.statusValue
	status.Backup = enabled
	self.statusValue = &status
	self.stateLock.Unlock()
	return &status, nil
}

func (self *testStorageBackend) setStoreIndexer(ctx context.Context, sidecarId *Id, enclaveId *Id, signer SidecarPresenceSigner) (*SidecarStorageStatus, error) {
	if err := self.record("designate"); err != nil {
		return nil, err
	}
	return self.currentStatus(), nil
}

func (self *testStorageBackend) export(ctx context.Context, dir string, folders SidecarStorageFolders, progress func(*sidecarStorageExport)) (*sidecarStorageExport, error) {
	if folders != nil {
		dir = "seam:" + dir
	}
	if err := self.record("export " + dir); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	steps, held, ended := self.exportSteps, self.exportHeld, self.exportEnded
	self.stateLock.Unlock()
	for _, step := range steps {
		progress(step)
	}
	if held != nil {
		select {
		case <-held:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return ended, nil
}

func (self *testStorageBackend) importExport(ctx context.Context, dir string, folders SidecarStorageFolders) (string, error) {
	if folders != nil {
		dir = "seam:" + dir
	}
	return "words", self.record("import " + dir)
}

func (self *testStorageBackend) giveUpImport(ctx context.Context) error {
	return self.record("give up")
}

func (self *testStorageBackend) exportLeft(ctx context.Context, dir string) (sidecarStorageLeft, error) {
	return sidecarStorageLeft{dir: dir + "/kept", unwritten: self.unwritten}, self.record("export left " + dir)
}

func (self *testStorageBackend) migrations(ctx context.Context) ([]*SidecarMigration, error) {
	if err := self.record("migrations"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.migrationList, nil
}

func (self *testStorageBackend) migrateAct(name string, args *sidecarStorageMigrateArgs) (*SidecarMigration, error) {
	if err := self.record(name); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.migrateArgs = append(self.migrateArgs, args)
	return &SidecarMigration{MigrationId: args.migrationId, State: "running"}, nil
}

func (self *testStorageBackend) migrate(ctx context.Context, args *sidecarStorageMigrateArgs) (*SidecarMigration, error) {
	return self.migrateAct("migrate", args)
}

func (self *testStorageBackend) pause(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return self.migrateAct("pause", &sidecarStorageMigrateArgs{migrationId: migrationId})
}

func (self *testStorageBackend) resume(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return self.migrateAct("resume", &sidecarStorageMigrateArgs{migrationId: migrationId})
}

func (self *testStorageBackend) look(ctx context.Context, directionId string) (*SidecarMigration, error) {
	return nil, self.record("look " + directionId)
}

func (self *testStorageBackend) cancelMove(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return self.migrateAct("cancel move", &sidecarStorageMigrateArgs{migrationId: migrationId})
}

func (self *testStorageBackend) useMobileData(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return self.migrateAct("mobile data", &sidecarStorageMigrateArgs{migrationId: migrationId})
}

func (self *testStorageBackend) goOnWithout(ctx context.Context, migrationId *Id, leave []*Id) (*SidecarMigration, error) {
	return self.migrateAct("go on without", &sidecarStorageMigrateArgs{migrationId: migrationId})
}

func (self *testStorageBackend) answerRemovedDevice(ctx context.Context, migrationId *Id, remove bool) (*SidecarMigration, error) {
	return self.migrateAct("removed device", &sidecarStorageMigrateArgs{migrationId: migrationId})
}

func (self *testStorageBackend) approveSecond(ctx context.Context, migration *SidecarMigration) (*SidecarMigration, error) {
	return self.migrateAct("approve second", &sidecarStorageMigrateArgs{migrationId: migration.MigrationId})
}

func (self *testStorageBackend) pauseSession(ctx context.Context, migrationId *Id) (*SidecarMigration, error) {
	return self.migrateAct("pause session", &sidecarStorageMigrateArgs{migrationId: migrationId})
}

func (self *testStorageBackend) pairingsRead() (*sidecarStoragePairings, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.pairingsValue, nil
}

func (self *testStorageBackend) pairings(ctx context.Context) (*sidecarStoragePairings, error) {
	if err := self.record("pairings"); err != nil {
		return nil, err
	}
	return self.pairingsRead()
}

func (self *testStorageBackend) openPairing(ctx context.Context) (*sidecarStoragePairings, error) {
	if err := self.record("open"); err != nil {
		return nil, err
	}
	return self.pairingsRead()
}

func (self *testStorageBackend) startPairing(ctx context.Context, peerId *Id) (*SidecarPairing, error) {
	if err := self.record("start"); err != nil {
		return nil, err
	}
	return &SidecarPairing{PeerId: peerId, State: "offered"}, nil
}

func (self *testStorageBackend) confirmPairing(ctx context.Context, peerId *Id, matches bool, signer SidecarPresenceSigner) (*SidecarPairing, error) {
	if err := self.record("confirm"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	self.confirms = append(self.confirms, peerId)
	self.stateLock.Unlock()
	state := "confirming"
	if !matches {
		state = "ended"
	}
	return &SidecarPairing{PeerId: peerId, State: state, Confirmed: matches}, nil
}

func (self *testStorageBackend) unpair(ctx context.Context, peerId *Id, signer SidecarPresenceSigner) error {
	return self.record("unpair")
}

// A count as a call's text.
func testStorageCount(count int64) string {
	return strconv.FormatInt(count, 10)
}

// Hears each change of the state.
type testStorageListener struct {
	changed chan struct{}
}

func newTestStorageListener() *testStorageListener {
	return &testStorageListener{changed: make(chan struct{}, 64)}
}

func (self *testStorageListener) OnStorageChanged() {
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

// The state once check accepts it, waiting on the listener's changes.
func (self *testStorageListener) awaitState(t *testing.T, storage *SidecarStorage, check func(state *testStorageState) bool) *testStorageState {
	t.Helper()
	deadline := time.After(testSidecarTimeout)
	for {
		state := testStorageStateOf(t, storage)
		if check(state) {
			return state
		}
		select {
		case <-self.changed:
		case <-deadline:
			t.Fatalf("the state never came: %s", storage.State())
			return nil
		}
	}
}

// State as a test reads it.
type testStorageState struct {
	Status      *SidecarStorageStatus        `json:"status"`
	Migrations  []*SidecarMigration          `json:"migrations"`
	Pairings    []*SidecarPairing            `json:"pairings"`
	Candidates  []*SidecarDevice             `json:"candidates"`
	Export      *sidecarStorageExport        `json:"export"`
	Backup      bool                         `json:"backup_applied"`
	Unavailable []*sidecarStorageUnavailable `json:"unavailable"`
}

func testStorageStateOf(t *testing.T, storage *SidecarStorage) *testStorageState {
	t.Helper()
	state := &testStorageState{}
	if err := json.Unmarshal([]byte(storage.State()), state); err != nil {
		t.Fatal(err)
	}
	return state
}

// The unavailable row of part, nil for none.
func (self *testStorageState) unavailable(part string) *sidecarStorageUnavailable {
	for _, row := range self.Unavailable {
		if row.Part == part {
			return row
		}
	}
	return nil
}

// Settings that read again at once.
func testStorageSettings() *sidecarStorageSettings {
	settings := defaultSidecarStorageSettings()
	settings.CallTimeout = testSidecarTimeout
	settings.RefreshMinInterval = 0
	settings.ExportPollInterval = 0
	return settings
}

// A controller over backend, closed at the test's end.
func newTestStorage(t *testing.T, backend sidecarStorageBackend, events *sidecarEventDispatch) *SidecarStorage {
	t.Helper()
	storage := newSidecarStorage(context.Background(), backend, events, testStorageSettings())
	t.Cleanup(storage.close)
	return storage
}

func TestSidecarStorageStateReadsEveryPartAndHearsStorageEvents(t *testing.T) {
	backend := newTestStorageBackend()
	migrationId, clashId, peerId := NewId(), NewId(), NewId()
	clashes := NewSidecarMigrationClashList()
	clashes.Add(&SidecarMigrationClash{ClashId: clashId, Reason: "name", Choices: NewStringList(), Open: true})
	backend.migrationList = []*SidecarMigration{{MigrationId: migrationId, Reason: "designated", State: "clash", Clashes: clashes,
		Choices: NewSidecarDeviceList(), Repos: NewSidecarMigrationRepoList(), Readmit: NewSidecarDeviceList()}}
	backend.pairingsValue = &sidecarStoragePairings{
		open: true, openUntilMillis: 1_700_000_000_000,
		pairings:   []*SidecarPairing{{PairingId: NewId(), PeerId: peerId, Peer: "laptop", State: "incoming"}},
		candidates: []*SidecarDevice{{SidecarId: peerId, Name: "laptop", State: "live"}},
	}
	events := newSidecarEventDispatch(context.Background(), defaultSidecarEventSettings())
	t.Cleanup(events.close)
	storage := newTestStorage(t, backend, events)
	listener := newTestStorageListener()
	storage.AddListener(listener)

	storage.Refresh()
	state := listener.awaitState(t, storage, func(state *testStorageState) bool {
		return state.Status != nil && len(state.Migrations) == 1 && len(state.Pairings) == 1
	})
	if state.Status.Mode != sidecarStorageModeIsland || !state.Status.HolderThis || len(state.Candidates) != 1 || len(state.Unavailable) != 0 {
		t.Fatalf("the read state: %s", storage.State())
	}

	// a storage event's status takes the state's place at once
	backend.setStatus(&SidecarStorageStatus{Mode: sidecarStorageModeIsland, HolderThis: true, QueuedCount: 3, Backup: true})
	events.offer(sidecar.SidecarEvent{Kind: sidecar.SidecarEventStorage, Generation: 1,
		Storage: &sidecar.SidecarStorageState{Mode: "island", HolderThis: true, Queued: 3, Backup: true}})
	listener.awaitState(t, storage, func(state *testStorageState) bool {
		return state.Status != nil && state.Status.QueuedCount == 3
	})

	// a part that does not read keeps its last answer and names why
	backend.setErr("pairings", &sidecarStorageRefusal{code: sidecarStorageRefused, message: "a hosted network pairs no islands"})
	storage.Refresh()
	state = listener.awaitState(t, storage, func(state *testStorageState) bool {
		return state.unavailable(sidecarStoragePartPairings) != nil
	})
	if row := state.unavailable(sidecarStoragePartPairings); row.Code != sidecarStorageRefused || len(state.Pairings) != 1 {
		t.Fatalf("an unread part: %s", storage.State())
	}

	// a raised clash's answer names its migration from the last list
	callback := newTestEvsCallback[*SidecarResult]()
	storage.Migrations().Resolve(clashId, SidecarMigrationSkip, callback)
	if result, err := callback.await(t); err != nil || !result.Ok || result.Value != "running" {
		t.Fatalf("resolve: %+v %v", result, err)
	}
	backend.stateLock.Lock()
	args := backend.migrateArgs[0]
	backend.stateLock.Unlock()
	if args.clashId.id != clashId.id || args.migrationId == nil || args.migrationId.id != migrationId.id || args.choice != SidecarMigrationSkip {
		t.Fatalf("resolve's args: %+v", args)
	}
}

// What could not be read of a left store is not in the folder, and the person who asked for it is told so.
func TestSidecarStorageExportLeftSaysWhatIsNotThere(t *testing.T) {
	backend := newTestStorageBackend()
	storage := newTestStorage(t, backend, nil)
	for unwritten, message := range map[int]string{
		0: "",
		1: "1 item could not be read and is not in the folder. Its index.jsonl says why.",
		3: "3 items could not be read and are not in the folder. Its index.jsonl says why.",
	} {
		backend.unwritten = unwritten
		callback := newTestEvsCallback[*SidecarResult]()
		storage.ExportLeft("/x", callback)
		if result, err := callback.await(t); err != nil || !result.Ok || result.Value != "/x/kept" || result.Message != message {
			t.Errorf("%d not read: %+v, %v", unwritten, result, err)
		}
	}
	backend.setErr("export", &sidecarStorageRefusal{code: sidecarStorageFolder, message: "no such folder"})
	callback := newTestEvsCallback[*SidecarResult]()
	storage.ExportLeft("/x", callback)
	if result, err := callback.await(t); err != nil || result.Ok || result.Code != sidecarStorageFolder || result.Message != "no such folder" {
		t.Errorf("a refused folder: %+v, %v", result, err)
	}
}

// The store of this device's own core says it as a daemon's reply does.
func TestSidecarStorageLeftOfTheCoreSaysWhatIsNotThere(t *testing.T) {
	left := sidecarStorageLeftExportOf(&sidecar.StorageLeftExport{Dir: "/x/kept", UnwrittenCount: 2})
	if left.dir != "/x/kept" || left.message() != "2 items could not be read and are not in the folder. Its index.jsonl says why." {
		t.Errorf("the core's export of what is left: %+v, %q", left, left.message())
	}
}

func TestSidecarStorageActsMapCountsAndRefusals(t *testing.T) {
	backend := newTestStorageBackend()
	storage := newTestStorage(t, backend, nil)
	resultOf := func(act func(callback SidecarResultCallback)) *SidecarResult {
		t.Helper()
		callback := newTestEvsCallback[*SidecarResult]()
		act(callback)
		result, err := callback.await(t)
		if err != nil {
			t.Fatalf("an act's fault: %v", err)
		}
		return result
	}

	// §18.5's counts: a cap 0 none; a cache cap 0 none and -1 the class's default; any other negative refused unsent
	for _, c := range []struct {
		act   func(callback SidecarResultCallback)
		call  string
		value string
	}{
		{act: func(callback SidecarResultCallback) { storage.SetCap(0, callback) }, call: "cap none 0"},
		{act: func(callback SidecarResultCallback) { storage.SetCap(5<<30, callback) }, call: "cap bytes 5368709120"},
		{act: func(callback SidecarResultCallback) { storage.SetFormat2(true, false, false, callback) }, call: "format2 true purge false drop false"},
		{act: func(callback SidecarResultCallback) { storage.SetFormat2(true, true, false, callback) }, call: "format2 true purge true drop false"},
		{act: func(callback SidecarResultCallback) { storage.SetFormat2(true, false, true, callback) }, call: "format2 true purge false drop true"},
		{act: func(callback SidecarResultCallback) { storage.SetFormat2(false, false, false, callback) }, call: "format2 false purge false drop false"},
		{act: func(callback SidecarResultCallback) { storage.SetCacheCap(0, callback) }, call: "cache none 0"},
		{act: func(callback SidecarResultCallback) { storage.SetCacheCap(-1, callback) }, call: "cache default 0"},
		{act: func(callback SidecarResultCallback) { storage.SetCacheCap(1<<30, callback) }, call: "cache bytes 1073741824"},
		{act: func(callback SidecarResultCallback) { storage.SetKeepOffline(NewId(), true, callback) }, call: "keep true", value: "true"},
		{act: func(callback SidecarResultCallback) { storage.SetKeepOffline(NewId(), false, callback) }, call: "keep false", value: "false"},
		{act: func(callback SidecarResultCallback) { storage.KeepsOffline(NewId(), callback) }, call: "kept", value: "true"},
	} {
		if result := resultOf(c.act); !result.Ok || result.Value != c.value {
			t.Errorf("%s: %+v", c.call, result)
		}
		if acts := backend.acts(); len(acts) == 0 || acts[len(acts)-1] != c.call {
			t.Errorf("%s: sent %v", c.call, acts)
		}
	}
	sent := len(backend.acts())
	for _, act := range []func(callback SidecarResultCallback){
		func(callback SidecarResultCallback) { storage.SetCap(-1, callback) },
		func(callback SidecarResultCallback) { storage.SetFormat2(false, true, false, callback) },
		func(callback SidecarResultCallback) { storage.SetFormat2(false, false, true, callback) },
		func(callback SidecarResultCallback) { storage.SetCacheCap(-2, callback) },
		func(callback SidecarResultCallback) { storage.SetKeepOffline(nil, true, callback) },
		func(callback SidecarResultCallback) { storage.SetStoreIndexer(NewId(), NewId(), callback) },
		func(callback SidecarResultCallback) { storage.Migrations().Start(nil, nil, callback) },
		func(callback SidecarResultCallback) { storage.Migrations().Resolve(NewId(), "", callback) },
		func(callback SidecarResultCallback) { storage.Pairings().Confirm(nil, true, callback) },
	} {
		if result := resultOf(act); result.Ok || result.Code != SidecarCodeInvalidArgument {
			t.Errorf("a malformed act: %+v", result)
		}
	}
	if acts := backend.acts(); len(acts) != sent {
		t.Fatalf("a refused act was sent: %v", acts[sent:])
	}

	// a refusal is an answer with its code and words, cut at a character boundary
	long := strings.Repeat("é", 400)
	backend.setErr("cap", &sidecarStorageRefusal{code: sidecarStorageNotDriver, message: long})
	result := resultOf(func(callback SidecarResultCallback) { storage.SetCap(1, callback) })
	if result.Ok || result.Code != sidecarStorageNotDriver || len(result.Message) > 512 || !strings.HasPrefix(long, result.Message) || result.Message == "" {
		t.Fatalf("a refusal: ok %t code %s message %d bytes", result.Ok, result.Code, len(result.Message))
	}
	// a fault is the error
	backend.setErr("cache", errors.New("the store cannot be read"))
	callback := newTestEvsCallback[*SidecarResult]()
	storage.SetCacheCap(1, callback)
	if result, err := callback.await(t); err == nil || result != nil {
		t.Fatalf("a fault: %+v %v", result, err)
	}

	// the migration acts each reach their call
	migrationId := NewId()
	for _, act := range []func(callback SidecarResultCallback){
		func(callback SidecarResultCallback) { storage.Migrations().Start(migrationId, nil, callback) },
		func(callback SidecarResultCallback) { storage.Migrations().Pause(migrationId, callback) },
		func(callback SidecarResultCallback) { storage.Migrations().Resume(migrationId, callback) },
	} {
		if result := resultOf(act); !result.Ok || result.Value != "running" {
			t.Errorf("a migration act: %+v", result)
		}
	}
	acts := backend.acts()
	if tail := strings.Join(acts[len(acts)-3:], ","); tail != "migrate,pause,resume" {
		t.Fatalf("the migration acts sent %s", tail)
	}

	// after close an act answers closed
	storage.close()
	closed := newTestEvsCallback[*SidecarResult]()
	storage.SetCap(0, closed)
	if result, err := closed.await(t); err == nil || result != nil {
		t.Fatalf("after close: %+v %v", result, err)
	}
}

func TestSidecarStorageExportReportsProgressOneAtATime(t *testing.T) {
	backend := newTestStorageBackend()
	held := make(chan struct{})
	backend.exportSteps = []*sidecarStorageExport{{State: sidecarStorageExportRunning, ObjectCount: 3, ByteCount: 300, WrittenByteCount: 100}}
	backend.exportHeld = held
	backend.exportEnded = &sidecarStorageExport{State: sidecarStorageExportDone, ObjectCount: 3, ByteCount: 300, WrittenByteCount: 250, KeptByteCount: 50}
	storage := newTestStorage(t, backend, nil)
	listener := newTestStorageListener()
	storage.AddListener(listener)

	first := newTestEvsCallback[*SidecarResult]()
	storage.Export("/exports/first", first)
	listener.awaitState(t, storage, func(state *testStorageState) bool {
		return state.Export != nil && state.Export.State == sidecarStorageExportRunning && state.Export.WrittenByteCount == 100
	})
	// one at a time: another folder's answers STORAGE_REFUSED
	second := newTestEvsCallback[*SidecarResult]()
	storage.Export("/exports/second", second)
	if result, err := second.await(t); err != nil || result.Ok || result.Code != sidecarStorageRefused {
		t.Fatalf("a second export: %+v %v", result, err)
	}
	close(held)
	if result, err := first.await(t); err != nil || !result.Ok || result.Value != "250" {
		t.Fatalf("the export: %+v %v", result, err)
	}
	state := listener.awaitState(t, storage, func(state *testStorageState) bool {
		return state.Export != nil && state.Export.State == sidecarStorageExportDone
	})
	if state.Export.KeptByteCount != 50 || strings.Contains(storage.State(), "/exports") {
		t.Fatalf("the ended export: %s", storage.State())
	}

	// with a folder seam set, both go through it
	storage.SetFolders(&testStorageFolders{})
	for _, act := range []func(callback SidecarResultCallback){
		func(callback SidecarResultCallback) { storage.Export("picked", callback) },
		func(callback SidecarResultCallback) { storage.Import("picked", callback) },
	} {
		callback := newTestEvsCallback[*SidecarResult]()
		act(callback)
		if result, err := callback.await(t); err != nil || !result.Ok {
			t.Errorf("through the seam: %+v %v", result, err)
		}
	}
	if acts := backend.acts(); strings.Join(acts[len(acts)-2:], ",") != "export seam:picked,import seam:picked" {
		t.Fatalf("the seam's acts: %v", acts)
	}
}

// A backend whose acts on files panic.
type testPanickingStorageBackend struct {
	*testStorageBackend
}

func (self *testPanickingStorageBackend) export(ctx context.Context, dir string, folders SidecarStorageFolders, progress func(*sidecarStorageExport)) (*sidecarStorageExport, error) {
	panic(errors.New("a synthetic panic"))
}

func (self *testPanickingStorageBackend) importExport(ctx context.Context, dir string, folders SidecarStorageFolders) (string, error) {
	panic(errors.New("a synthetic panic"))
}

func (self *testPanickingStorageBackend) exportLeft(ctx context.Context, dir string) (sidecarStorageLeft, error) {
	panic(errors.New("a synthetic panic"))
}

// An act on files that panics is answered as a fault, and the app goes on: an export is told as failed, and the next one
// runs.
func TestSidecarStorageAnswersAFileActThatPanics(t *testing.T) {
	storage := newTestStorage(t, &testPanickingStorageBackend{testStorageBackend: newTestStorageBackend()}, nil)
	for name, act := range map[string]func(dir string, callback SidecarResultCallback){
		"import": storage.Import, "export of a left store": storage.ExportLeft, "export": storage.Export, "next export": storage.Export,
	} {
		callback := newTestEvsCallback[*SidecarResult]()
		act("/x", callback)
		if result, err := callback.await(t); err == nil || result != nil || err.Error() != "a synthetic panic" {
			t.Errorf("%s: %+v, %v", name, result, err)
		}
	}
	if state := testStorageStateOf(t, storage); state.Export == nil || state.Export.State != sidecarStorageExportFailed {
		t.Errorf("the export's state: %s", storage.State())
	}
}

// Whether act answers its callback with the panic its call ended in, and nothing else.
func requireTestStorageFault[T any](t *testing.T, name string, act func(callback *testEvsCallback[*T])) {
	t.Helper()
	callback := newTestEvsCallback[*T]()
	act(callback)
	if result, err := callback.await(t); result != nil || !errors.Is(err, testStoragePanic{}) {
		t.Errorf("%s: %+v, %v", name, result, err)
	}
}

// Every call of a storage that panics is answered as the fault it is, so no screen waits for an answer that never comes.
func TestSidecarStorageAnswersEveryCallThatPanics(t *testing.T) {
	backend := newTestStorageBackend()
	for _, name := range []string{
		"status", "cap", "format2", "cache", "keep", "kept", "backup", "designate", "give",
		"migrations", "migrate", "pause", "resume", "pairings", "open", "start", "confirm", "unpair",
	} {
		backend.setErr(name, testStoragePanic{})
	}
	storage := newSidecarStorageIdle(context.Background(), backend, nil, testStorageSettings())
	t.Cleanup(storage.close)
	migrations, pairings, id := storage.Migrations(), storage.Pairings(), NewId()
	for name, act := range map[string]func(callback SidecarResultCallback){
		"cap":               func(callback SidecarResultCallback) { storage.SetCap(1<<20, callback) },
		"format 2":          func(callback SidecarResultCallback) { storage.SetFormat2(true, false, false, callback) },
		"cache cap":         func(callback SidecarResultCallback) { storage.SetCacheCap(1<<20, callback) },
		"keep offline":      func(callback SidecarResultCallback) { storage.SetKeepOffline(id, true, callback) },
		"kept offline":      func(callback SidecarResultCallback) { storage.KeepsOffline(id, callback) },
		"backup":            func(callback SidecarResultCallback) { storage.SetBackup(true, callback) },
		"store indexer":     func(callback SidecarResultCallback) { storage.SetStoreIndexer(id, nil, callback) },
		"give an import up": storage.GiveUpImport,
		"migration":         func(callback SidecarResultCallback) { migrations.Start(id, nil, callback) },
		"migration's pause": func(callback SidecarResultCallback) { migrations.Pause(id, callback) },
		"migration resumed": func(callback SidecarResultCallback) { migrations.Resume(id, callback) },
		"pairing opened":    pairings.Open,
		"pairing confirmed": func(callback SidecarResultCallback) { pairings.Confirm(id, true, callback) },
		"unpair":            func(callback SidecarResultCallback) { pairings.Unpair(id, callback) },
	} {
		requireTestStorageFault(t, name, func(callback *testEvsCallback[*SidecarResult]) { act(callback) })
	}
	requireTestStorageFault(t, "status", func(callback *testEvsCallback[*SidecarStorageStatus]) { storage.Status(callback) })
	requireTestStorageFault(t, "migrations", func(callback *testEvsCallback[*SidecarMigrationList]) { migrations.List(callback) })
	requireTestStorageFault(t, "candidates", func(callback *testEvsCallback[*SidecarDeviceList]) { pairings.Candidates(callback) })
	requireTestStorageFault(t, "pairings", func(callback *testEvsCallback[*SidecarPairingList]) { pairings.List(callback) })
	requireTestStorageFault(t, "pairing begun", func(callback *testEvsCallback[*SidecarPairing]) { pairings.Start(id, callback) })
}

// An act that panics may have gone, as the state read after it says: a screen does not go on showing what was before it.
func TestSidecarStorageReadsAgainAfterAnActThatPanics(t *testing.T) {
	backend := newTestStorageBackend()
	storage := newTestStorage(t, backend, nil)
	listener := newTestStorageListener()
	storage.AddListener(listener)
	storage.Refresh()
	listener.awaitState(t, storage, func(state *testStorageState) bool { return state.Status != nil && state.Status.Holder == "phone" })
	backend.setErr("unpair", testStoragePanic{})
	// what the act did before it panicked
	backend.setStatus(&SidecarStorageStatus{Mode: sidecarStorageModeIsland, Holder: "tablet"})
	requireTestStorageFault(t, "unpair", func(callback *testEvsCallback[*SidecarResult]) { storage.Pairings().Unpair(NewId(), callback) })
	listener.awaitState(t, storage, func(state *testStorageState) bool { return state.Status != nil && state.Status.Holder == "tablet" })
}

// A pairing begun by an act that panicked may stand, so the state is read again after it too. A read that panics changed
// nothing, and nothing is read again after it: a screen that reads at each change would go round for as long as it panics.
func TestSidecarStorageReadsNothingAgainAfterAReadThatPanics(t *testing.T) {
	for _, test := range []struct {
		name  string
		call  func(storage *SidecarStorage)
		reads bool
	}{
		{"status", func(storage *SidecarStorage) { storage.Status(newTestEvsCallback[*SidecarStorageStatus]()) }, false},
		{"migrations", func(storage *SidecarStorage) { storage.Migrations().List(newTestEvsCallback[*SidecarMigrationList]()) }, false},
		{"pairings", func(storage *SidecarStorage) { storage.Pairings().List(newTestEvsCallback[*SidecarPairingList]()) }, false},
		{"start", func(storage *SidecarStorage) {
			storage.Pairings().Start(NewId(), newTestEvsCallback[*SidecarPairing]())
		}, true},
		{"unpair", func(storage *SidecarStorage) {
			storage.Pairings().Unpair(NewId(), newTestEvsCallback[*SidecarResult]())
		}, true},
	} {
		synctest.Test(t, func(t *testing.T) {
			backend := newTestStorageBackend()
			backend.setErr(test.name, testStoragePanic{})
			// no reader runs, so a read asked for stays asked for
			storage := newSidecarStorageIdle(t.Context(), backend, nil, testStorageSettings())
			defer storage.close()
			test.call(storage)
			// the call's goroutine has ended
			synctest.Wait()
			if asked := len(storage.wake) != 0; asked != test.reads {
				t.Errorf("%s panicked: the state is read again %t, want %t", test.name, asked, test.reads)
			}
		})
	}
}

// While a migration waits for its review, the person's answer for one of its repos, which no clash names, reaches that
// migration (D-UI-5). Once it is reviewed no answer goes by the repo alone.
func TestSidecarStorageResolveNamesTheMigrationOfAReviewedRepo(t *testing.T) {
	for _, reviewed := range []bool{false, true} {
		migrationId, repoId := NewId(), NewId()
		repos := NewSidecarMigrationRepoList()
		repos.Add(&SidecarMigrationRepo{RepoId: repoId, Name: "notes"})
		backend := newTestStorageBackend()
		backend.migrationList = []*SidecarMigration{{MigrationId: migrationId, Reason: "designated", State: "inventory", NeedsReview: true, Reviewed: reviewed,
			Choices: NewSidecarDeviceList(), Repos: repos, Clashes: NewSidecarMigrationClashList(), Readmit: NewSidecarDeviceList()}}
		storage := newTestStorage(t, backend, nil)
		listener := newTestStorageListener()
		storage.AddListener(listener)
		storage.Refresh()
		listener.awaitState(t, storage, func(state *testStorageState) bool { return len(state.Migrations) == 1 })
		callback := newTestEvsCallback[*SidecarResult]()
		storage.Migrations().Resolve(repoId, SidecarMigrationSkip, callback)
		if result, err := callback.await(t); err != nil || !result.Ok {
			t.Fatalf("reviewed %t: %+v, %v", reviewed, result, err)
		}
		backend.stateLock.Lock()
		args := backend.migrateArgs[0]
		backend.stateLock.Unlock()
		if named := args.migrationId != nil && args.migrationId.id == migrationId.id; named == reviewed || args.clashId.id != repoId.id {
			t.Errorf("reviewed %t: the answer went as %+v", reviewed, args)
		}
	}
}

// A part whose read panics is unavailable, as one whose read fails, and the next read finds it again.
func TestSidecarStorageReadsOnPastAPartThatPanics(t *testing.T) {
	for _, part := range []string{sidecarStoragePartStatus, sidecarStoragePartMigrations, sidecarStoragePartPairings} {
		backend := newTestStorageBackend()
		backend.setErr(part, testStoragePanic{})
		storage := newTestStorage(t, backend, nil)
		listener := newTestStorageListener()
		storage.AddListener(listener)
		storage.Refresh()
		state := listener.awaitState(t, storage, func(state *testStorageState) bool { return state.unavailable(part) != nil })
		if row := state.unavailable(part); len(state.Unavailable) != 1 || row.Message != (testStoragePanic{}).Error() {
			t.Fatalf("%s: %s", part, storage.State())
		}
		backend.setErr(part, nil)
		storage.Refresh()
		listener.awaitState(t, storage, func(state *testStorageState) bool { return state.Status != nil && len(state.Unavailable) == 0 })
	}
}

// A folder seam that refuses every call.
type testStorageFolders struct{}

func (self *testStorageFolders) CreateFile(dir string, name string) int32            { return -1 }
func (self *testStorageFolders) OpenFile(dir string, name string) int32              { return -1 }
func (self *testStorageFolders) ListFiles(dir string) *StringList                    { return NewStringList() }
func (self *testStorageFolders) RenameFile(dir string, from string, to string) int32 { return -1 }
func (self *testStorageFolders) RemoveFile(dir string, name string) int32            { return -1 }

// A local Sidecar whose core runs evs, as an app's does.
func openTestStorageLocal(t *testing.T, world *testSidecarWorld) *Sidecar {
	t.Helper()
	options := &sidecarLocalOptions{componentFactories: map[string]sidecarComponentFactory{
		SidecarComponentEvs: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
			client, err := sidecar.NewEvsClient(&sidecar.EvsClientArgs{
				NetworkId: sidecar.Id{0x71},
				EvsUrl:    "https://evs.sdktest.example",
				Transport: &testCountingTransport{},
				ServiceToken: func(ctx context.Context, resource string, scopes []string) (string, error) {
					return "", errors.New("a test's token refuses")
				},
				Sign: func(purpose string, signedType bridge.SignedType, body []byte, agentId *sidecar.Id) (*bridge.Signed, error) {
					return nil, errors.New("a test's signer refuses")
				},
				Identity: func() *sidecar.SidecarIdentity {
					return &sidecar.SidecarIdentity{NetworkId: sidecar.Id{0x71}, SidecarId: sidecar.Id{0x72}, ClientId: sidecar.Id{0x73}, Generation: 1}
				},
				Gkm:      testRefusingGkm{},
				Store:    testEmptySidecarStore{},
				Settings: sidecar.DefaultEvsSettings(),
			})
			if err != nil {
				return nil, err
			}
			return sidecar.NewEvsComponent(client), nil
		},
	}}
	settings := DefaultSidecarSettings()
	settings.Components.Add(SidecarComponentEvs)
	return world.openWith(t, settings, options)
}

func TestSidecarStorageLocalIsTheCoresOnceEvsRuns(t *testing.T) {
	world := newTestSidecarWorld(t)
	if bare := world.open(t); bare.Storage() != nil {
		t.Fatal("Storage() with no evs")
	}
	second := newTestSidecarWorld(t)
	local := openTestStorageLocal(t, second)
	storage := local.Storage()
	if storage == nil || local.Storage() != storage {
		t.Fatalf("Storage() %v", storage)
	}

	// the core's status, as its storage event would carry it: no plan is known here, so it names no mode
	status := newTestEvsCallback[*SidecarStorageStatus]()
	storage.Status(status)
	if answered, err := status.await(t); err != nil || answered == nil || answered.Mode != "" {
		t.Fatalf("status: %+v %v", answered, err)
	}
	// a desktop holds no island in an app's backup: the core refuses the switch, keeping nothing
	backup := newTestEvsCallback[*SidecarResult]()
	storage.SetBackup(false, backup)
	if result, err := backup.await(t); err != nil || result.Ok || result.Code != sidecarStorageRefused {
		t.Fatalf("a desktop's backup switch: %+v %v", result, err)
	}
	// format 2 is the act of whoever holds a store: a desktop that holds none yet, whose store reads as the hosted one
	// before enrollment, turns nothing on
	format2 := newTestEvsCallback[*SidecarResult]()
	storage.SetFormat2(true, true, true, format2)
	if result, err := format2.await(t); err != nil || result.Ok || result.Code != sidecarStorageRefused {
		t.Fatalf("format 2 on a desktop that holds no store: %+v %v", result, err)
	}
	if state := local.Core().StorageStatus(); state.Format2 || state.Format2Purge || state.Format2Drop {
		t.Fatalf("a refused act turned format 2 on: %+v", state)
	}
	// a choice the core does not take is the caller's
	if _, err := (&sidecarStorageLocalBackend{sidecarStorageMoveRunner: sidecarStorageMoveRunner{local: local.Core()}}).setCache(context.Background(), "lots", 0); !sidecarStorageIsRefusal(err, SidecarCodeInvalidArgument) {
		t.Fatalf("a choice the core does not take: %v", err)
	}
	// before enrollment the core holds no migration record: an empty list, never a fault
	list := newTestEvsCallback[*SidecarMigrationList]()
	storage.Migrations().List(list)
	if migrations, err := list.await(t); err != nil || migrations == nil || migrations.Len() != 0 {
		t.Fatalf("migrations: %v %v", migrations, err)
	}
	// before enrollment there is no store to move from: UNAVAILABLE, nothing moved
	start := newTestEvsCallback[*SidecarResult]()
	storage.Migrations().Start(NewId(), nil, start)
	if result, err := start.await(t); err != nil || result.Ok || result.Code != SidecarCodeUnavailable {
		t.Fatalf("a local start: %+v %v", result, err)
	}

	second.close(t, local)
	if local.Storage() != storage {
		t.Error("Storage() after Close is another")
	}
	after := newTestEvsCallback[*SidecarResult]()
	storage.SetCap(0, after)
	if result, err := after.await(t); err == nil || result != nil {
		t.Fatalf("an act after Close: %+v %v", result, err)
	}
}

// A move whose store showed two histories says so, also where the other store is out of reach beside it, and one whose
// store is only out of reach says that there is none open to move from.
func TestSidecarStorageMigrationHidesNoFork(t *testing.T) {
	for _, beside := range []error{sidecar.ErrStorageStoreUnreachable, sidecar.ErrSidecarNoIdentity} {
		if _, err := sidecarStorageMigrationAnswer(nil, beside); !sidecarStorageIsRefusal(err, SidecarCodeUnavailable) {
			t.Errorf("%v alone is told as %v", beside, err)
		}
		if migration, err := sidecarStorageMigrationAnswer(nil, errors.Join(beside, sidecar.ErrEvsHeadForked)); migration != nil || !errors.Is(err, sidecar.ErrEvsHeadForked) {
			t.Errorf("a fork beside %v is told as %v", beside, err)
		}
	}
}

// Whether err is a refusal with code.
func sidecarStorageIsRefusal(err error, code string) bool {
	var refusal *sidecarStorageRefusal
	return errors.As(err, &refusal) && refusal.code == code
}

// The network's store is exported by the device that holds it and through it by another; an island's by its own device
// alone, and a hosted store by none (§11.13.1).
func TestSidecarStorageExportsTheNetworksStoreAnotherDeviceHolds(t *testing.T) {
	for _, test := range []struct {
		mode   string
		holder bool
		code   string
	}{
		{mode: "network", holder: true},
		{mode: "network"},
		{mode: sidecarStorageModeIsland, holder: true},
		{mode: sidecarStorageModeIsland, code: sidecarStorageNotDriver},
		{mode: sidecarStorageModeHosted, code: sidecarStorageRefused},
		{mode: sidecarStorageModeHosted, holder: true, code: sidecarStorageRefused},
	} {
		code := ""
		if refusal := sidecarStorageExportRefusal(test.mode, test.holder); refusal != nil {
			code = refusal.code
		}
		if code != test.code {
			t.Errorf("a store in mode %s, held here %t: refused %q, want %q", test.mode, test.holder, code, test.code)
		}
	}
}
