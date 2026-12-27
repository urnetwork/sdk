//go:build !ios_extension && !js && !ios && !android

package sdk

// Storage()'s remote backend (sidecar_storage_backend.go) against a fake ur daemon: each call goes as the root's
// storage methods take it, its params decoding strictly into the root's own params type, plain or confirmed as §5.8
// names it, and the root's own replies decode into what the app reads; a refusal is an answer; a remote export is
// asked again until it ends; Confirm and Unpair take two calls with the app's presence key signing between them, and a
// refused presence check sends no second call. Synthetic values only.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

func TestSidecarStorageRemoteMethodsAreTheDaemons(t *testing.T) {
	for local, root := range map[string]string{
		sidecarControlMethodStorageStatus:        sidecar.DaemonMethodStorageStatus,
		sidecarControlMethodStorageCache:         sidecar.DaemonMethodStorageCache,
		sidecarControlMethodStorageCap:           sidecar.DaemonMethodStorageCap,
		sidecarControlMethodStorageDesignate:     sidecar.DaemonMethodStorageDesignate,
		sidecarControlMethodMailStoreAllowed:     sidecar.DaemonMethodMailStoreAllowed,
		sidecarControlMethodStorageExport:        sidecar.DaemonMethodStorageExport,
		sidecarControlMethodStorageImport:        sidecar.DaemonMethodStorageImport,
		sidecarControlMethodStorageMigrations:    sidecar.DaemonMethodStorageMigrations,
		sidecarControlMethodStorageMigrate:       sidecar.DaemonMethodStorageMigrate,
		sidecarControlMethodStoragePause:         sidecar.DaemonMethodStoragePause,
		sidecarControlMethodStorageResume:        sidecar.DaemonMethodStorageResume,
		sidecarControlMethodStorageLookForTeam:   sidecar.DaemonMethodStorageLookForTeam,
		sidecarControlMethodStorageLookHome:      sidecar.DaemonMethodStorageLookHome,
		sidecarControlMethodStorageCancelMove:    sidecar.DaemonMethodStorageCancelMove,
		sidecarControlMethodStorageGoOnWithout:   sidecar.DaemonMethodStorageGoOnWithout,
		sidecarControlMethodStorageAnswerGone:    sidecar.DaemonMethodStorageAnswerRemoved,
		sidecarControlMethodStoragePauseSession:  sidecar.DaemonMethodStoragePauseSession,
		sidecarControlMethodStorageApproveSecond: sidecar.DaemonMethodStorageApproveSecond,
		sidecarControlMethodStoragePairings:      sidecar.DaemonMethodStoragePairings,
		sidecarControlMethodStoragePair:          sidecar.DaemonMethodStoragePair,
		sidecarControlMethodStoragePairBegin:     sidecar.DaemonMethodStoragePairBegin,
		sidecarControlMethodStoragePairFinish:    sidecar.DaemonMethodStoragePairFinish,
		sidecarControlMethodStorageUnpair:        sidecar.DaemonMethodStorageUnpair,
		sidecarControlMethodStorageUnpairBegin:   sidecar.DaemonMethodStorageUnpairBegin,
		sidecarControlMethodStorageUnpairFinish:  sidecar.DaemonMethodStorageUnpairFinish,
		sidecarControlStoragePairMatch:           sidecar.DaemonStoragePairMatch,
		sidecarControlStoragePairMismatch:        sidecar.DaemonStoragePairMismatch,
		sidecarStorageExportRunning:              sidecar.DaemonStorageExportRunning,
		sidecarStorageExportDone:                 sidecar.DaemonStorageExportDone,
		sidecarStorageExportFailed:               sidecar.DaemonStorageExportFailed,
		sidecarStorageRefused:                    sidecar.StorageRefusalRefused,
		sidecarStorageNotDriver:                  sidecar.StorageRefusalNotDriver,
		sidecarStorageFolder:                     sidecar.StorageRefusalFolder,
		sidecarStorageModeHosted:                 string(sidecar.StorageModeHosted),
		sidecarStorageModeIsland:                 string(sidecar.StorageModeIsland),
		sidecarMethodStorageKeepOffline:          sidecar.DaemonMethodStorageKeepOffline,
		sidecarControlMethodStorageFormat2:       sidecar.DaemonMethodStorageFormat2,
		sidecarControlMethodStorageLeftExport:    sidecar.DaemonMethodStorageLeftExport,
		sidecarControlMethodStorageJoinStatus:    sidecar.DaemonMethodStorageJoinStatus,
		sidecarControlMethodStorageJoin:          sidecar.DaemonMethodStorageJoin,
	} {
		if local != root {
			t.Errorf("the sdk says %q where the root says %q", local, root)
		}
	}
	// the words of format 2's switch are the root's
	if sidecarControlStorageFormat2On != sidecar.DaemonStorageFormat2On || sidecarControlStorageFormat2Off != sidecar.DaemonStorageFormat2Off {
		t.Errorf("the sdk switches format 2 with %q and %q, the root with %q and %q", sidecarControlStorageFormat2On, sidecarControlStorageFormat2Off,
			sidecar.DaemonStorageFormat2On, sidecar.DaemonStorageFormat2Off)
	}
}

// One storage call the fake daemon took.
type testStorageDaemonCall struct {
	method    string
	confirmed bool
	params    json.RawMessage
}

// The fake daemon's storage side: answers by method, recording each call.
type testStorageDaemon struct {
	stateLock sync.Mutex
	calls     []testStorageDaemonCall
	answers   map[string][]any
}

// Queues answer for method's next call.
func (self *testStorageDaemon) on(method string, answers ...any) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answers[method] = append(self.answers[method], answers...)
}

func (self *testStorageDaemon) answer(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
	if !strings.HasPrefix(request.Method, "storage.") {
		return nil, nil, false
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, testStorageDaemonCall{method: request.Method, confirmed: request.UrConfirmed, params: request.Params})
	queued := self.answers[request.Method]
	if len(queued) == 0 {
		return nil, &sidecar.DaemonRpcError{Code: -32601, Message: "no answer queued"}, true
	}
	self.answers[request.Method] = queued[1:]
	return queued[0], nil, true
}

func (self *testStorageDaemon) taken() []testStorageDaemonCall {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]testStorageDaemonCall{}, self.calls...)
}

// The last call, which must be method sent as confirmed says, its params decoding strictly into params.
func (self *testStorageDaemon) last(t *testing.T, method string, confirmed bool, params any) {
	t.Helper()
	calls := self.taken()
	if len(calls) == 0 {
		t.Fatalf("no call; wanted %s", method)
	}
	call := calls[len(calls)-1]
	if call.method != method || call.confirmed != confirmed {
		t.Fatalf("%s confirmed %t, wanted %s confirmed %t", call.method, call.confirmed, method, confirmed)
	}
	decoder := json.NewDecoder(bytes.NewReader(call.params))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(params); err != nil {
		t.Fatalf("%s's params %s do not decode as the root's: %v", method, call.params, err)
	}
}

// A clock whose waits end at once.
func testStorageNow(time.Duration) <-chan time.Time {
	now := make(chan time.Time, 1)
	now <- time.Time{}
	return now
}

// A remote Storage over a fake daemon whose storage methods daemon answers.
func openTestStorageRemote(t *testing.T) (*SidecarStorage, *testStorageDaemon) {
	t.Helper()
	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	daemon := &testStorageDaemon{answers: map[string][]any{}}
	fake.answer = daemon.answer
	fake.start()
	_, remote, _ := openTestRemoteSidecar(t, socketPath)
	// no reader runs, so each call the daemon takes is the test's own
	storage := newSidecarStorageIdle(context.Background(), &sidecarStorageRemoteBackend{remote: remote, after: testStorageNow}, nil, testStorageSettings())
	t.Cleanup(storage.close)
	return storage, daemon
}

func TestSidecarStorageRemoteSendsEachCallAsTheDaemonTakesIt(t *testing.T) {
	storage, daemon := openTestStorageRemote(t)
	act := func(call func(callback SidecarResultCallback)) *SidecarResult {
		t.Helper()
		callback := newTestEvsCallback[*SidecarResult]()
		call(callback)
		result, err := callback.await(t)
		if err != nil {
			t.Fatalf("a fault: %v", err)
		}
		return result
	}
	holderId := sidecar.NewId()

	// status: plain, the root's state decoding into the app's
	daemon.on(sidecar.DaemonMethodStorageStatus, &sidecar.DaemonStorageReply{Storage: sidecar.NewDaemonStorageState(&sidecar.SidecarStorageState{
		Mode: "island", Holder: "desk", HolderId: &holderId, HolderThis: true, CapBytes: 7, Queued: 2, Left: 4, Paired: 1,
	})})
	status := newTestEvsCallback[*SidecarStorageStatus]()
	storage.Status(status)
	if answered, err := status.await(t); err != nil || answered.Mode != "island" || answered.HolderId == nil ||
		answered.HolderId.id != holderId || answered.CapByteCount != 7 || answered.QueuedCount != 2 || answered.LeftCount != 4 || answered.PairedCount != 1 {
		t.Fatalf("status: %+v %v", answered, err)
	}
	daemon.last(t, sidecar.DaemonMethodStorageStatus, false, &sidecar.DaemonStorageStatusParams{})

	// the cap: confirmed; the cache: plain; a refusal is the answer
	daemon.on(sidecar.DaemonMethodStorageCap, &sidecar.DaemonStorageReply{Storage: &sidecar.DaemonStorageState{Mode: "island"}},
		&sidecar.DaemonStorageReply{Refusal: &sidecar.DaemonStorageRefusal{Code: sidecar.StorageRefusalNotDriver, Message: "only the holder"}})
	if result := act(func(callback SidecarResultCallback) { storage.SetCap(5, callback) }); !result.Ok {
		t.Fatalf("cap: %+v", result)
	}
	capParams := &sidecar.DaemonStorageCapParams{}
	daemon.last(t, sidecar.DaemonMethodStorageCap, true, capParams)
	if capParams.Cap != "bytes" || capParams.ByteCount != 5 {
		t.Fatalf("cap params %+v", capParams)
	}
	if result := act(func(callback SidecarResultCallback) { storage.SetCap(0, callback) }); result.Ok || result.Code != sidecar.StorageRefusalNotDriver {
		t.Fatalf("a refused cap: %+v", result)
	}
	// format 2: confirmed, the whole choice in each call
	for _, c := range []struct {
		on, purge, drop bool
		want            sidecar.DaemonStorageFormat2Params
	}{
		{on: true, want: sidecar.DaemonStorageFormat2Params{Format2: sidecar.DaemonStorageFormat2On}},
		{on: true, purge: true, want: sidecar.DaemonStorageFormat2Params{Format2: sidecar.DaemonStorageFormat2On, Purge: true}},
		{on: true, drop: true, want: sidecar.DaemonStorageFormat2Params{Format2: sidecar.DaemonStorageFormat2On, Drop: true}},
		{want: sidecar.DaemonStorageFormat2Params{Format2: sidecar.DaemonStorageFormat2Off}},
	} {
		daemon.on(sidecar.DaemonMethodStorageFormat2, &sidecar.DaemonStorageReply{Storage: &sidecar.DaemonStorageState{Mode: "island"}})
		if result := act(func(callback SidecarResultCallback) { storage.SetFormat2(c.on, c.purge, c.drop, callback) }); !result.Ok {
			t.Fatalf("format 2 %+v: %+v", c.want, result)
		}
		format2Params := &sidecar.DaemonStorageFormat2Params{}
		daemon.last(t, sidecar.DaemonMethodStorageFormat2, true, format2Params)
		format2Params.Network = ""
		if *format2Params != c.want {
			t.Fatalf("format 2 params %+v, want %+v", format2Params, c.want)
		}
	}
	daemon.on(sidecar.DaemonMethodStorageCache, &sidecar.DaemonStorageReply{Storage: &sidecar.DaemonStorageState{Mode: "network"}})
	if result := act(func(callback SidecarResultCallback) { storage.SetCacheCap(-1, callback) }); !result.Ok {
		t.Fatalf("cache: %+v", result)
	}
	cacheParams := &sidecar.DaemonStorageCacheParams{}
	daemon.last(t, sidecar.DaemonMethodStorageCache, false, cacheParams)
	if cacheParams.Cache != "default" || cacheParams.ByteCount != 0 {
		t.Fatalf("cache params %+v", cacheParams)
	}

	// a repo kept offline: plain, the reply saying whether it is
	repoId := NewId()
	daemon.on(sidecar.DaemonMethodStorageKeepOffline,
		&sidecar.DaemonStorageReply{Storage: &sidecar.DaemonStorageState{Mode: "network"}, KeptOffline: []sidecar.Id{sidecar.NewId(), sidecar.Id(repoId.id)}},
		&sidecar.DaemonStorageReply{Refusal: &sidecar.DaemonStorageRefusal{Code: sidecar.StorageRefusalRefused, Message: "no such repo"}})
	if result := act(func(callback SidecarResultCallback) { storage.SetKeepOffline(repoId, true, callback) }); !result.Ok || result.Value != "true" {
		t.Fatalf("keep offline: %+v", result)
	}
	keepParams := &sidecar.DaemonStorageKeepOfflineParams{}
	daemon.last(t, sidecar.DaemonMethodStorageKeepOffline, false, keepParams)
	if keepParams.RepoId != sidecar.Id(repoId.id) || keepParams.Keep == nil || !*keepParams.Keep {
		t.Fatalf("keep params %+v", keepParams)
	}
	if result := act(func(callback SidecarResultCallback) { storage.KeepsOffline(repoId, callback) }); result.Ok || result.Code != sidecar.StorageRefusalRefused {
		t.Fatalf("a refused repo: %+v", result)
	}

	// the store indexer: confirmed, naming its subject
	subjectId := NewId()
	daemon.on(sidecar.DaemonMethodStorageDesignate, &sidecar.DaemonStorageReply{Storage: &sidecar.DaemonStorageState{Mode: "network"}})
	if result := act(func(callback SidecarResultCallback) { storage.SetStoreIndexer(subjectId, nil, callback) }); !result.Ok {
		t.Fatalf("designate: %+v", result)
	}
	designate := &sidecar.DaemonStorageDesignateParams{}
	daemon.last(t, sidecar.DaemonMethodStorageDesignate, true, designate)
	if designate.Subject != subjectId.String() || designate.Enclave != "" {
		t.Fatalf("designate params %+v", designate)
	}
	// its removal, confirmed, which names no subject
	daemon.on(sidecar.DaemonMethodStorageDesignate, &sidecar.DaemonStorageReply{Storage: &sidecar.DaemonStorageState{Mode: "network"}})
	if result := act(func(callback SidecarResultCallback) { storage.SetStoreIndexer(nil, nil, callback) }); !result.Ok {
		t.Fatalf("remove: %+v", result)
	}
	removal := &sidecar.DaemonStorageDesignateParams{}
	daemon.last(t, sidecar.DaemonMethodStorageDesignate, true, removal)
	if !removal.Remove || removal.Subject != "" || removal.Enclave != "" {
		t.Fatalf("remove params %+v", removal)
	}

	// a phone's backup switch has no daemon method: refused, nothing sent
	before := len(daemon.taken())
	if result := act(func(callback SidecarResultCallback) { storage.SetBackup(true, callback) }); result.Ok || result.Code != sidecar.StorageRefusalRefused {
		t.Fatalf("a remote backup switch: %+v", result)
	}
	if after := len(daemon.taken()); after != before {
		t.Fatal("a remote backup switch reached the daemon")
	}

	// the export: plain, asked again until it ends
	daemon.on(sidecar.DaemonMethodStorageExport,
		&sidecar.DaemonStorageExportReply{Export: &sidecar.DaemonStorageExportJob{Dir: "/x", State: sidecar.DaemonStorageExportRunning, WrittenByteCount: 1}},
		&sidecar.DaemonStorageExportReply{Export: &sidecar.DaemonStorageExportJob{Dir: "/x", State: sidecar.DaemonStorageExportRunning, WrittenByteCount: 2}},
		&sidecar.DaemonStorageExportReply{Export: &sidecar.DaemonStorageExportJob{Dir: "/x", State: sidecar.DaemonStorageExportDone, WrittenByteCount: 3}})
	if result := act(func(callback SidecarResultCallback) { storage.Export("/x", callback) }); !result.Ok || result.Value != "3" {
		t.Fatalf("export: %+v", result)
	}
	exports := 0
	for _, call := range daemon.taken() {
		if call.method == sidecar.DaemonMethodStorageExport {
			exports += 1
		}
	}
	folder := &sidecar.DaemonStorageFolderParams{}
	daemon.last(t, sidecar.DaemonMethodStorageExport, false, folder)
	if exports != 3 || folder.Dir != "/x" {
		t.Fatalf("export asked %d times, dir %q", exports, folder.Dir)
	}
	// the import: confirmed; a whole check answers what is not built
	daemon.on(sidecar.DaemonMethodStorageImport, &sidecar.DaemonStorageImportReply{
		Import:  &sidecar.DaemonStorageImportCheck{Directory: "export-1", RepoCount: 2},
		Refusal: &sidecar.DaemonStorageRefusal{Code: sidecar.StorageRefusalRefused, Message: "not built"},
	})
	if result := act(func(callback SidecarResultCallback) { storage.Import("/x", callback) }); result.Ok || result.Code != sidecar.StorageRefusalRefused {
		t.Fatalf("import: %+v", result)
	}
	imported := &sidecar.DaemonStorageImportParams{}
	if daemon.last(t, sidecar.DaemonMethodStorageImport, true, imported); imported.Dir != "/x" || imported.GiveUp {
		t.Fatalf("import asked %+v", imported)
	}
	// one that brought a store back names what it waits for, and it can be given up
	daemon.on(sidecar.DaemonMethodStorageImport, &sidecar.DaemonStorageImportReply{
		Import: &sidecar.DaemonStorageImportCheck{Directory: "export-1", RepoCount: 2}, Restored: sidecar.StorageRestoredWords,
	})
	if result := act(func(callback SidecarResultCallback) { storage.Import("/x", callback) }); !result.Ok || result.Value != sidecar.StorageRestoredWords {
		t.Fatalf("an import that brought a store back: %+v", result)
	}
	daemon.on(sidecar.DaemonMethodStorageImport, &sidecar.DaemonStorageImportReply{})
	if result := act(storage.GiveUpImport); !result.Ok {
		t.Fatalf("giving it up: %+v", result)
	}
	givenUp := &sidecar.DaemonStorageImportParams{}
	if daemon.last(t, sidecar.DaemonMethodStorageImport, true, givenUp); !givenUp.GiveUp || givenUp.Dir != "" {
		t.Fatalf("giving up asked %+v", givenUp)
	}
}

// An import and its giving up run as long as the export is large: neither is under the bound of the app's other calls,
// which here every one of them passes at once.
func TestSidecarStorageRemoteImportHasNoCallBound(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	daemon := &testStorageDaemon{answers: map[string][]any{}}
	fake.answer = daemon.answer
	fake.start()
	remoteSettings := defaultSidecarRemoteSettings()
	remoteSettings.CallTimeout = time.Nanosecond
	remote, err := newSidecarRemote(context.Background(), nil, DefaultSidecarSettings(), &sidecarRemoteOptions{
		dial: sidecarDaemonSocketDial(socketPath, testRemoteDaemonVersion), remoteSettings: remoteSettings, noStatusPoll: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testingCloseAndJoin(t, "remote", remote) })
	storage := &sidecarStorageRemoteBackend{remote: remote.remote, after: testStorageNow}
	if _, err := storage.status(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a call under the bound: %v", err)
	}
	daemon.on(sidecar.DaemonMethodStorageImport, &sidecar.DaemonStorageImportReply{
		Import: &sidecar.DaemonStorageImportCheck{Directory: "export-1"}, Restored: sidecar.StorageRestoredWords,
	}, &sidecar.DaemonStorageImportReply{})
	if restored, err := storage.importExport(t.Context(), "/x", nil); err != nil || restored != sidecar.StorageRestoredWords {
		t.Fatalf("the import: %q, %v", restored, err)
	}
	if err := storage.giveUpImport(t.Context()); err != nil {
		t.Fatalf("the giving up: %v", err)
	}
}

// ST7's first step in a remote-mode app: the join is read as the daemon answers it, and only the person's word on a store
// is a confirmed call, with the number they compared or their no.
func TestSidecarStorageRemoteJoinsThroughTheDaemon(t *testing.T) {
	storage, daemon := openTestStorageRemote(t)
	holderId, deviceId, number := sidecar.NewId(), sidecar.NewId(), strings.Repeat("12345", 12)
	report := &sidecar.StoreJoinReport{SidecarId: deviceId, Stage: string(sidecar.StorageJoinCompare), Lists: 1,
		Candidates: []*sidecar.StoreJoinReportCandidate{{Holder: holderId, SafetyNumber: number, Hosted: true}}}
	act := func(call func(callback SidecarResultCallback)) *SidecarResult {
		t.Helper()
		callback := newTestEvsCallback[*SidecarResult]()
		call(callback)
		result, err := callback.await(t)
		if err != nil {
			t.Fatalf("a fault: %v", err)
		}
		return result
	}
	daemon.on(sidecar.DaemonMethodStorageJoinStatus, report)
	result := act(func(callback SidecarResultCallback) { storage.GetStoreJoin(true, callback) })
	read := &sidecar.StoreJoinReport{}
	if !result.Ok || json.Unmarshal([]byte(result.Value), read) != nil || !reflect.DeepEqual(read, report) {
		t.Fatalf("the join reads %+v", result)
	}
	asked := &sidecar.DaemonStorageJoinParams{}
	if daemon.last(t, sidecar.DaemonMethodStorageJoinStatus, false, asked); !asked.Refresh || asked.Holder != nil {
		t.Fatalf("the read asked %+v", asked)
	}
	holder, err := ParseId(holderId.String())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		call    func(callback SidecarResultCallback)
		number  string
		decline bool
	}{
		{call: func(callback SidecarResultCallback) { storage.ConfirmStoreJoin(holder, number, callback) }, number: number},
		{call: func(callback SidecarResultCallback) { storage.DeclineStoreJoin(holder, callback) }, decline: true},
	} {
		daemon.on(sidecar.DaemonMethodStorageJoin, report)
		if result := act(c.call); !result.Ok || !strings.Contains(result.Value, holderId.String()) {
			t.Fatalf("the person's word: %+v", result)
		}
		judged := &sidecar.DaemonStorageJoinParams{}
		if daemon.last(t, sidecar.DaemonMethodStorageJoin, true, judged); judged.Holder == nil || *judged.Holder != holderId || judged.Number != c.number || judged.Decline != c.decline {
			t.Fatalf("the person's word asked %+v", judged)
		}
	}
	for _, call := range []func(callback SidecarResultCallback){
		func(callback SidecarResultCallback) { storage.ConfirmStoreJoin(nil, number, callback) },
		func(callback SidecarResultCallback) { storage.ConfirmStoreJoin(holder, "", callback) },
		func(callback SidecarResultCallback) { storage.DeclineStoreJoin(nil, callback) },
	} {
		if result := act(call); result.Ok || result.Code != SidecarCodeInvalidArgument {
			t.Fatalf("a word on no store: %+v", result)
		}
	}
}

// The second device's yes says whom the person read, and what comes back still asking
// names whom it asks for now. Going on without a device names what can't be kept, and the
// next call gives up just that.
func TestSidecarStorageRemoteCarriesWhatThePersonRead(t *testing.T) {
	storage, daemon := openTestStorageRemote(t)
	backend, migrationId := storage.backend, sidecar.NewId()
	asks := func(readers ...string) *sidecar.DaemonStorageMigrateReply {
		return &sidecar.DaemonStorageMigrateReply{Migration: &sidecar.DaemonStorageMigration{
			MigrationId: migrationId, Reason: string(sidecar.SidecarMigrationUpgrade), State: string(sidecar.SidecarMigrationRunning), Running: true,
			Stage: string(sidecar.StorageMoveStageAsk), ReaderNames: readers, DepositingNames: []string{"scanner"},
		}}
	}
	daemon.on(sidecar.DaemonMethodStorageApproveSecond, asks("backup agent"), asks("backup agent"))
	read := &SidecarMigration{MigrationId: newId(migrationId), depositingNames: []string{"scanner"}}
	for _, readers := range [][]string{nil, {"backup agent"}} {
		answered, err := backend.approveSecond(t.Context(), read)
		if err != nil {
			t.Fatal(err)
		}
		params := &sidecar.DaemonStorageApproveSecondParams{}
		daemon.last(t, sidecar.DaemonMethodStorageApproveSecond, true, params)
		connect.AssertEqual(t, []any{params.Migration, params.ReaderNames, params.DepositingNames}, []any{migrationId.String(), readers, []string{"scanner"}})
		connect.AssertEqual(t, []any{answered.PartId, answered.readerNames, answered.depositingNames}, []any{sidecarMigrationPartAsk, []string{"backup agent"}, []string{"scanner"}})
		read = answered
	}

	brokenId, keylessId := sidecar.NewId(), sidecar.NewId()
	daemon.on(sidecar.DaemonMethodStorageGoOnWithout, &sidecar.DaemonStorageMigrateReply{
		Refusal: &sidecar.DaemonStorageRefusal{Code: sidecar.StorageRefusalRefused, Message: "not everything can be kept"},
		Left:    []*sidecar.DaemonStorageLeft{{RepoId: keylessId, Keyless: true}, {RepoId: brokenId}},
	}, &sidecar.DaemonStorageMigrateReply{})
	_, err := backend.goOnWithout(t.Context(), newId(migrationId), nil)
	var refusal *sidecarStorageRefusal
	if !errors.As(err, &refusal) || refusal.left == nil {
		t.Fatalf("the first yes: %v", err)
	}
	connect.AssertEqual(t, []any{len(refusal.left.repoIds), len(refusal.left.keylessIds)}, []any{1, 1})
	if _, err := backend.goOnWithout(t.Context(), newId(migrationId), refusal.left.all()); err != nil {
		t.Fatalf("the second yes: %v", err)
	}
	params := &sidecar.DaemonStorageGoOnWithoutParams{}
	daemon.last(t, sidecar.DaemonMethodStorageGoOnWithout, true, params)
	connect.AssertEqual(t, params.Leave, []sidecar.Id{brokenId, keylessId})
}

// The daemon's names reach the page's result: what can't be kept, or the computers that have
// to be on before that can be said, and then nothing to give up.
func TestSidecarStorageRemoteResultNamesWhatStandsAgainstGoingOn(t *testing.T) {
	storage, daemon := openTestStorageRemote(t)
	repoId, nasId, phoneId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	refusal := &sidecar.DaemonStorageRefusal{Code: sidecar.StorageRefusalRefused, Message: "not yet"}
	daemon.on(sidecar.DaemonMethodStorageGoOnWithout,
		&sidecar.DaemonStorageMigrateReply{Refusal: refusal, Left: []*sidecar.DaemonStorageLeft{{RepoId: repoId}}},
		&sidecar.DaemonStorageMigrateReply{Refusal: refusal, TurnOn: []*sidecar.DaemonStorageTurnOn{
			{SidecarId: nasId, Name: "nas", HeardAtMs: 7}, {SidecarId: phoneId, Phone: true},
		}})
	refused := func() *sidecarStorageLeftRepos {
		t.Helper()
		callback := newTestEvsCallback[*SidecarResult]()
		storage.Migrations().goOnWithout(NewId(), nil, callback)
		result, err := callback.await(t)
		if err != nil || result == nil || result.Ok || result.left == nil {
			t.Fatalf("%+v %v", result, err)
		}
		return result.left
	}
	left := refused()
	connect.AssertEqual(t, []any{len(left.all()), len(left.turnOn)}, []any{1, 0})
	left = refused()
	connect.AssertEqual(t, []any{len(left.all()), len(left.turnOn)}, []any{0, 2})
	connect.AssertEqual(t, *left.turnOn[0], SidecarStorageMoveTurnOnRow{Key: nasId.String(), Name: "nas", HeardAtMillis: 7})
	connect.AssertEqual(t, *left.turnOn[1], SidecarStorageMoveTurnOnRow{Key: phoneId.String(), Phone: true})
}

func TestSidecarStorageRemoteMigrationsDecodeTheDaemons(t *testing.T) {
	storage, daemon := openTestStorageRemote(t)
	migrationId, repoId, clashId, driverId, destinationId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	daemon.on(sidecar.DaemonMethodStorageMigrations, &sidecar.DaemonStorageMigrationsReply{Migrations: []*sidecar.DaemonStorageMigration{{
		MigrationId: migrationId, Reason: "designated", State: "clash",
		Source:  sidecar.DaemonStorageStore{Mode: "island", HolderId: &driverId, Name: "phone"},
		Choices: []sidecar.DaemonStorageStore{{Mode: "network", HolderId: &destinationId, Name: "indexer"}},
		Driver:  &driverId,
		Repos: []*sidecar.DaemonStorageMigrationRepo{{RepoId: repoId, Name: "notes", Kind: "general", ObjectCount: 2, ByteCount: 10,
			Admin: true, JoinsAdmins: true, Step: "done", Finished: true}},
		Clashes: []*sidecar.DaemonStorageMigrationClash{{Clash: clashId.String(), Detected: true, RepoId: repoId, Reason: "name",
			Choices: []string{"keep-both", "merge", "skip"}, KeepBothName: "notes (phone)", Order: 1, Open: true}},
		ByteCount: 10, RoomByteCount: -1, FinishedByteCount: 10,
	}}})
	list := newTestEvsCallback[*SidecarMigrationList]()
	storage.Migrations().List(list)
	migrations, err := list.await(t)
	if err != nil || migrations.Len() != 1 {
		t.Fatalf("list: %v %v", migrations, err)
	}
	daemon.last(t, sidecar.DaemonMethodStorageMigrations, false, &sidecar.DaemonStorageMigrationsParams{})
	migration := migrations.Get(0)
	clash := migration.Clashes.Get(0)
	repo := migration.Repos.Get(0)
	if migration.MigrationId.id != migrationId || !migration.Driver || migration.Source != "island" || migration.SourceName != "phone" ||
		migration.Choices.Len() != 1 || migration.Choices.Get(0).SidecarId.id != destinationId || migration.MovedByteCount != 10 ||
		migration.RoomByteCount != -1 || clash.ClashId.id != clashId || clash.Choices.Len() != 3 || !clash.Open ||
		repo.ClashId == nil || repo.ClashId.id != clashId || !repo.Finished || !repo.JoinsAdmins {
		t.Fatalf("the migration: %+v", migration)
	}

	result := func(call func(callback SidecarResultCallback)) *SidecarResult {
		t.Helper()
		callback := newTestEvsCallback[*SidecarResult]()
		call(callback)
		result, err := callback.await(t)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	running := &sidecar.DaemonStorageMigrateReply{Migration: &sidecar.DaemonStorageMigration{MigrationId: migrationId, State: "running"}}
	// Start: confirmed, naming its destination
	daemon.on(sidecar.DaemonMethodStorageMigrate, running, running)
	if answered := result(func(callback SidecarResultCallback) {
		storage.Migrations().Start(newId(migrationId), newId(destinationId), callback)
	}); !answered.Ok || answered.Value != "running" {
		t.Fatalf("start: %+v", answered)
	}
	migrate := &sidecar.DaemonStorageMigrateParams{}
	daemon.last(t, sidecar.DaemonMethodStorageMigrate, true, migrate)
	if migrate.Migration != migrationId.String() || migrate.Destination != destinationId.String() || migrate.Clash != "" {
		t.Fatalf("start params %+v", migrate)
	}
	// Resolve: the clash and its answer
	if answered := result(func(callback SidecarResultCallback) {
		storage.Migrations().Resolve(newId(clashId), "keep-both", callback)
	}); !answered.Ok {
		t.Fatalf("resolve: %+v", answered)
	}
	migrate = &sidecar.DaemonStorageMigrateParams{}
	daemon.last(t, sidecar.DaemonMethodStorageMigrate, true, migrate)
	if migrate.Clash != clashId.String() || migrate.Choice != "keep-both" || migrate.Destination != "" {
		t.Fatalf("resolve params %+v", migrate)
	}
	// ApproveSettings: the clash and its review's items, none as good an answer as some
	for _, approved := range [][]string{{"tag tag:ci"}, {}} {
		items := NewStringList()
		items.addAll(approved...)
		daemon.on(sidecar.DaemonMethodStorageMigrate, running)
		if answered := result(func(callback SidecarResultCallback) {
			storage.Migrations().ApproveSettings(newId(clashId), items, callback)
		}); !answered.Ok {
			t.Fatalf("approve: %+v", answered)
		}
		migrate = &sidecar.DaemonStorageMigrateParams{}
		daemon.last(t, sidecar.DaemonMethodStorageMigrate, true, migrate)
		if migrate.Clash != clashId.String() || migrate.Choice != "" || !migrate.Approve || !slices.Equal(migrate.Approved, approved) {
			t.Fatalf("approve params %+v", migrate)
		}
	}
	// Pause and Resume: confirmed, the migration named; a refusal is the answer
	daemon.on(sidecar.DaemonMethodStoragePause, &sidecar.DaemonStorageMigrateReply{Refusal: &sidecar.DaemonStorageRefusal{Code: sidecar.StorageRefusalRefused, Message: "ended"}})
	if answered := result(func(callback SidecarResultCallback) { storage.Migrations().Pause(newId(migrationId), callback) }); answered.Ok || answered.Code != sidecar.StorageRefusalRefused {
		t.Fatalf("pause: %+v", answered)
	}
	pause := &sidecar.DaemonStorageMigrationParams{}
	daemon.last(t, sidecar.DaemonMethodStoragePause, true, pause)
	daemon.on(sidecar.DaemonMethodStorageResume, running)
	if answered := result(func(callback SidecarResultCallback) { storage.Migrations().Resume(newId(migrationId), callback) }); !answered.Ok {
		t.Fatalf("resume: %+v", answered)
	}
	resume := &sidecar.DaemonStorageMigrationParams{}
	daemon.last(t, sidecar.DaemonMethodStorageResume, true, resume)
	if pause.Migration != migrationId.String() || resume.Migration != migrationId.String() {
		t.Fatalf("pause %+v resume %+v", pause, resume)
	}
}

// FS-148's Pairings through the remote adapter: List, Open and Start as storage.pairings and storage.pair; Confirm's
// two calls with the app's presence key signing between them; a refused presence check sends no second call.
func TestSidecarStorageRemotePairingsTakeTwoCallsToSign(t *testing.T) {
	storage, daemon := openTestStorageRemote(t)
	signer := newTestPresenceSigner(t)
	storage.signer = signer
	pairingId, peerId := sidecar.NewId(), sidecar.NewId()
	number := strings.Repeat("0123456789", 6)
	listed := &sidecar.IslandPairings{
		Open: true, OpenUntilMs: 1_700_000_000_000,
		Pairings:   []*sidecar.IslandPairing{{PairingId: pairingId, PeerId: peerId, DeviceName: "laptop", State: "confirming", Number: number}},
		Candidates: []*sidecar.IslandPairingCandidate{{SidecarId: peerId, DeviceName: "laptop"}},
	}

	daemon.on(sidecar.DaemonMethodStoragePairings, &sidecar.DaemonStoragePairReply{Pairings: listed})
	list := newTestEvsCallback[*SidecarPairingList]()
	storage.Pairings().List(list)
	pairings, err := list.await(t)
	if err != nil || pairings.Len() != 1 {
		t.Fatalf("list: %v %v", pairings, err)
	}
	if pairing := pairings.Get(0); pairing.PairingId.id != pairingId || pairing.PeerId.id != peerId || pairing.Peer != "laptop" ||
		pairing.Number != sidecar.FormatSafetyNumber(number) || pairing.Number == number {
		t.Fatalf("the pairing: %+v", pairing)
	}
	daemon.last(t, sidecar.DaemonMethodStoragePairings, false, &sidecar.DaemonStoragePairingsParams{})

	// Open and Start: storage.pair, confirmed
	daemon.on(sidecar.DaemonMethodStoragePair, &sidecar.DaemonStoragePairReply{Pairings: listed},
		&sidecar.DaemonStoragePairReply{Pairing: &sidecar.IslandPairing{PairingId: pairingId, PeerId: peerId, State: "offered"}, Pairings: listed})
	open := newTestEvsCallback[*SidecarResult]()
	storage.Pairings().Open(open)
	if result, err := open.await(t); err != nil || !result.Ok || result.Value != "1700000000000" {
		t.Fatalf("open: %+v %v", result, err)
	}
	pair := &sidecar.DaemonStoragePairParams{}
	daemon.last(t, sidecar.DaemonMethodStoragePair, true, pair)
	if pair.Peer != nil || pair.Confirm != "" {
		t.Fatalf("open params %+v", pair)
	}
	start := newTestEvsCallback[*SidecarPairing]()
	storage.Pairings().Start(newId(peerId), start)
	if pairing, err := start.await(t); err != nil || pairing.State != "offered" {
		t.Fatalf("start: %+v %v", pairing, err)
	}
	pair = &sidecar.DaemonStoragePairParams{}
	daemon.last(t, sidecar.DaemonMethodStoragePair, true, pair)
	if pair.Peer == nil || *pair.Peer != peerId || pair.Confirm != "" {
		t.Fatalf("start params %+v", pair)
	}

	// Confirm: the pairing's peer, then begin, the app's key over the countersigned bytes, then finish
	actId := sidecar.NewId()
	daemon.on(sidecar.DaemonMethodStoragePairings, &sidecar.DaemonStoragePairReply{Pairings: listed})
	daemon.on(sidecar.DaemonMethodStoragePairBegin, &sidecar.DaemonPresenceBeginReply{ActId: &actId, Countersigned: []byte("the act's countersigned bytes")})
	daemon.on(sidecar.DaemonMethodStoragePairFinish, &sidecar.DaemonStoragePairReply{
		Pairing: &sidecar.IslandPairing{PairingId: pairingId, PeerId: peerId, State: "paired", Confirmed: true}, Pairings: listed,
	})
	confirm := newTestEvsCallback[*SidecarResult]()
	storage.Pairings().Confirm(newId(pairingId), true, confirm)
	if result, err := confirm.await(t); err != nil || !result.Ok || result.Value != "paired" {
		t.Fatalf("confirm: %+v %v", result, err)
	}
	calls := daemon.taken()
	begin := calls[len(calls)-2]
	beginParams := &sidecar.DaemonStoragePairParams{}
	if err := json.Unmarshal(begin.params, beginParams); err != nil || begin.method != sidecar.DaemonMethodStoragePairBegin || !begin.confirmed ||
		beginParams.Peer == nil || *beginParams.Peer != peerId || beginParams.Confirm != sidecar.DaemonStoragePairMatch {
		t.Fatalf("begin %s %s", begin.method, begin.params)
	}
	finishParams := &sidecar.DaemonPresenceFinishParams{}
	daemon.last(t, sidecar.DaemonMethodStoragePairFinish, true, finishParams)
	if finishParams.ActId != actId || len(finishParams.Evidence) == 0 || len(signer.messages) != 1 ||
		string(signer.messages[0]) != "the act's countersigned bytes" {
		t.Fatalf("finish %+v, signed %d", finishParams, len(signer.messages))
	}

	// a computer that wasn't unlocked for the match says why, as an app that holds the core does
	for reason, code := range map[sidecar.PersonUnlockReason]string{
		sidecar.PersonUnlockDeclined: sidecar.StorageRefusalNotUnlocked, sidecar.PersonUnlockNoDisplay: sidecar.StorageRefusalNoUnlock,
		sidecar.PersonUnlockTooMany: sidecar.StorageRefusalRefused,
	} {
		daemon.on(sidecar.DaemonMethodStoragePairBegin, &sidecar.DaemonPresenceBeginReply{ActId: &actId})
		daemon.on(sidecar.DaemonMethodStoragePairFinish, &sidecar.DaemonStoragePairReply{Refusal: &sidecar.DaemonStorageRefusal{
			Code: sidecar.DaemonRecoveryUnlockPrefix + string(reason), Message: "this computer wasn't unlocked for it",
		}})
		locked := newTestEvsCallback[*SidecarResult]()
		storage.Pairings().Confirm(newId(pairingId), true, locked)
		if result, err := locked.await(t); err != nil || result.Ok || result.Code != code {
			t.Errorf("%s: %+v %v", reason, result, err)
		}
	}

	// a refused presence check signs nothing: no second call
	signer.setMode(testPresenceRefuse)
	daemon.on(sidecar.DaemonMethodStorageUnpairBegin, &sidecar.DaemonPresenceBeginReply{ActId: &actId, Countersigned: []byte("unpair bytes")})
	unpair := newTestEvsCallback[*SidecarResult]()
	storage.Pairings().Unpair(newId(peerId), unpair)
	if result, err := unpair.await(t); err != nil || result.Ok || result.Code != sidecar.StorageRefusalRefused {
		t.Fatalf("a refused unpair: %+v %v", result, err)
	}
	unpairParams := &sidecar.DaemonStorageUnpairParams{}
	daemon.last(t, sidecar.DaemonMethodStorageUnpairBegin, true, unpairParams)
	if unpairParams.Peer != peerId {
		t.Fatalf("unpair params %+v", unpairParams)
	}
	// and a pairing the list does not name is refused before anything is sent but the read
	daemon.on(sidecar.DaemonMethodStoragePairings, &sidecar.DaemonStoragePairReply{Pairings: listed})
	unknown := newTestEvsCallback[*SidecarResult]()
	storage.Pairings().Confirm(NewId(), false, unknown)
	if result, err := unknown.await(t); err != nil || result.Ok || result.Code != sidecar.StorageRefusalRefused {
		t.Fatalf("an unknown pairing: %+v %v", result, err)
	}
	daemon.last(t, sidecar.DaemonMethodStoragePairings, false, &sidecar.DaemonStoragePairingsParams{})
}

// ur daemon's storage.status and storage.migrations through a remote Storage(): the bar counts the daemon's migration,
// and the Owner lines show by storage.status's owner_device (QD-1877), asked only while a line needs it.
func TestSidecarStorageBarReadsTheDaemonsMigrations(t *testing.T) {
	storage, daemon := openTestStorageRemote(t)
	migrationId, holderId, destinationId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	pairings := &sidecar.DaemonStoragePairReply{Pairings: &sidecar.IslandPairings{}}
	daemon.on(sidecar.DaemonMethodStorageStatus, &sidecar.DaemonStorageReply{Storage: sidecar.NewDaemonStorageState(&sidecar.SidecarStorageState{
		Mode: "island", Holder: "desk", HolderId: &holderId, HolderThis: true, Queued: 3,
	})})
	daemon.on(sidecar.DaemonMethodStorageMigrations, &sidecar.DaemonStorageMigrationsReply{Migrations: []*sidecar.DaemonStorageMigration{{
		MigrationId: migrationId, Reason: "designated", State: "running", Running: true,
		Source:      sidecar.DaemonStorageStore{Mode: "island", HolderId: &holderId, Name: "desk"},
		Destination: &sidecar.DaemonStorageStore{Mode: "network", HolderId: &destinationId, Name: "nas"},
		Driver:      &holderId,
		Repos: []*sidecar.DaemonStorageMigrationRepo{
			{RepoId: sidecar.NewId(), Name: "notes", Kind: "general", ByteCount: 400, Admin: true, Step: "freed", Finished: true},
			{RepoId: sidecar.NewId(), Name: "files", Kind: "general", ByteCount: 800, Admin: true, Step: "copied"},
		},
		ByteCount: 1200, RoomByteCount: -1, FinishedByteCount: 400,
	}}})
	daemon.on(sidecar.DaemonMethodStoragePairings, pairings)
	storage.read()
	if got := storage.Bar(); got != `{"v":1,"kind":"moving","repos":1,"bytes":1200,"moved_bytes":400,"holder_name":"desk","destination_name":"nas","skipped_repos":[],"ends_at_millis":0}` {
		t.Fatalf("the daemon's move: %s", got)
	}
	statusCalls := func() int {
		count := 0
		for _, call := range daemon.taken() {
			if call.method == sidecar.DaemonMethodStorageStatus {
				count += 1
			}
		}
		return count
	}
	if statusCalls() != 1 {
		t.Fatalf("the Owner role asked with no Owner line: %d status calls", statusCalls())
	}

	// the holder's migration and an enclave's countdown, which only an Owner's device shows
	endsAt := time.Now().Add(time.Hour)
	enclave := &sidecar.SidecarStorageState{
		Mode: "network", Holder: "enclave", HolderId: &destinationId, HolderEnclave: true, HolderProvider: "Test provider",
		HolderEnd: endsAt,
	}
	held := &sidecar.DaemonStorageMigrationsReply{Migrations: []*sidecar.DaemonStorageMigration{{
		MigrationId: migrationId, Reason: "store_moved", State: "pending", Holder: &destinationId,
		Source: sidecar.DaemonStorageStore{Mode: "network", HolderId: &destinationId, Name: "enclave"},
		Repos:  []*sidecar.DaemonStorageMigrationRepo{{RepoId: sidecar.NewId(), Name: "notes", ByteCount: 400, Step: "inventoried"}},
	}}}
	readAs := func(owner bool) string {
		t.Helper()
		// the read's status, then the Owner read's
		daemon.on(sidecar.DaemonMethodStorageStatus, &sidecar.DaemonStorageReply{Storage: sidecar.NewDaemonStorageState(enclave)},
			&sidecar.DaemonStorageReply{Storage: sidecar.NewDaemonStorageState(enclave), OwnerDevice: owner})
		daemon.on(sidecar.DaemonMethodStorageMigrations, held)
		daemon.on(sidecar.DaemonMethodStoragePairings, pairings)
		storage.read()
		return storage.Bar()
	}
	if got := testStorageBarKind(t, readAs(false)); got != sidecarStorageBarNone {
		t.Fatalf("a member's device: %s", storage.Bar())
	}
	if statusCalls() != 3 {
		t.Fatalf("the Owner role not asked: %d status calls", statusCalls())
	}
	want := `{"v":1,"kind":"countdown","repos":0,"bytes":0,"moved_bytes":0,"holder_name":"Test provider","destination_name":"","skipped_repos":[],"ends_at_millis":` +
		strconv.FormatInt(endsAt.UnixMilli(), 10) + `}`
	if got := readAs(true); got != want {
		t.Fatalf("an Owner's device: %s, want %s", got, want)
	}
	// a daemon that does not answer the role: no Owner's
	daemon.on(sidecar.DaemonMethodStorageStatus, &sidecar.DaemonStorageReply{Storage: sidecar.NewDaemonStorageState(enclave)})
	daemon.on(sidecar.DaemonMethodStorageMigrations, held)
	daemon.on(sidecar.DaemonMethodStoragePairings, pairings)
	storage.read()
	if got := testStorageBarKind(t, storage.Bar()); got != sidecarStorageBarNone {
		t.Fatalf("an unanswered Owner read: %s", storage.Bar())
	}
	for _, call := range daemon.taken() {
		if !strings.HasPrefix(call.method, "storage.") || call.confirmed {
			t.Fatalf("the bar sent %s confirmed %t", call.method, call.confirmed)
		}
	}
}
