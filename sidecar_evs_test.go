//go:build !ios_extension && !js

package sdk

// SidecarEvs (SDK-M8-03): its calls over a fake of the core's evs client, one repo in memory, so each mapping, bound
// and refusal is shown without a network: a read and write round trip, a 1 MiB + 1 write refused before the core sees
// it, EVS_GIT_REF and evs's own refusals surfaced with their codes, a change listener hearing each commit once, a gap
// for what a full queue missed, Erasures' fields, and one terminal answer for a success, a refusal, a cancelled call
// and a panic. GetEvs is shown over the core's real EvsClient through a test's factory. The TLS enrollment and
// restart test also runs the stock EVS factory. Every repo and path is synthetic.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// One version of a path in the fake.
type testEvsFile struct {
	data    []byte
	version uint64
	commit  uint64
}

// A fake of the core's evs client: repos of paths in memory, each Write a commit raising one change to the listeners,
// and a hook a test sets to answer or hold any call.
type testSidecarEvsBackend struct {
	stateLock sync.Mutex
	// each repo's paths, each path's versions oldest first
	repoIdPaths map[sidecar.Id]map[string][]*testEvsFile
	repoIdHeads map[sidecar.Id]uint64
	erasures    []*sidecar.SidecarErasure
	created     []*sidecar.EvsCreateRepoArgs
	writeCount  int
	leaseCount  map[sidecar.Id]int
	leaseEnded  map[sidecar.Id]int
	listenerSeq int
	listeners   map[int]*testEvsListener
	// answers a call by name before the fake does, or nil to let it
	hook func(ctx context.Context, call string) error
	// format 2's half (sidecar_evs_drop_test.go): versioning asked, dry runs, drops and D-SDK-29's answer
	drop testEvsDropFake
	// a file's erasure (sidecar_evs_erase_test.go)
	erase testEvsEraseFake
	// VerifiedSince by ref
	refIdGaps map[sidecar.Id]time.Time
}

type testEvsListener struct {
	repoId   sidecar.Id
	listener sidecar.EvsRepoChangeFunction
}

func newTestSidecarEvsBackend() *testSidecarEvsBackend {
	return &testSidecarEvsBackend{
		repoIdPaths: map[sidecar.Id]map[string][]*testEvsFile{},
		repoIdHeads: map[sidecar.Id]uint64{},
		leaseCount:  map[sidecar.Id]int{},
		leaseEnded:  map[sidecar.Id]int{},
		listeners:   map[int]*testEvsListener{},
	}
}

func (self *testSidecarEvsBackend) setHook(hook func(ctx context.Context, call string) error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.hook = hook
}

func (self *testSidecarEvsBackend) runHook(ctx context.Context, call string) error {
	self.stateLock.Lock()
	hook := self.hook
	self.stateLock.Unlock()
	if hook == nil {
		return nil
	}
	return hook(ctx, call)
}

func (self *testSidecarEvsBackend) CreateRepo(ctx context.Context, args *sidecar.EvsCreateRepoArgs) (sidecar.Id, error) {
	if err := self.runHook(ctx, "create"); err != nil {
		return sidecar.Id{}, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	copied := *args
	self.created = append(self.created, &copied)
	repoId := sidecar.NewEvsRepoId()
	self.repoIdPaths[repoId] = map[string][]*testEvsFile{}
	return repoId, nil
}

func (self *testSidecarEvsBackend) ReadHead(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsReadArgs, out io.Writer) (*sidecar.EvsFileInfo, error) {
	if err := self.runHook(ctx, "read"); err != nil {
		return nil, err
	}
	file, head := func() (*testEvsFile, uint64) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		versions := self.repoIdPaths[repoId][args.Path]
		if len(versions) == 0 {
			return nil, 0
		}
		return versions[len(versions)-1], self.repoIdHeads[repoId]
	}()
	if file == nil {
		return nil, sidecar.ErrEvsPathAbsent
	}
	// in pieces, as the core's read writes its chunks
	for offset := 0; offset < len(file.data); offset += 1024 {
		if _, err := out.Write(file.data[offset:min(len(file.data), offset+1024)]); err != nil {
			return nil, err
		}
	}
	return &sidecar.EvsFileInfo{
		Path: args.Path, Version: file.version, CommitVersion: file.commit, SignerSidecarId: testEvsSigner,
		Time: time.UnixMilli(1_800_000_000_000 + int64(file.commit)), Size: uint64(len(file.data)), HeadVersion: head,
	}, nil
}

func (self *testSidecarEvsBackend) History(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsReadArgs) (*sidecar.EvsHistory, error) {
	if err := self.runHook(ctx, "history"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	versions := self.repoIdPaths[repoId][args.Path]
	if len(versions) == 0 {
		return nil, sidecar.ErrEvsPathAbsent
	}
	history := &sidecar.EvsHistory{Path: args.Path, HeadVersion: self.repoIdHeads[repoId]}
	for i := len(versions) - 1; 0 <= i; i -= 1 {
		version := &sidecar.EvsHistoryVersion{
			Version: versions[i].version, CommitVersion: versions[i].commit, SignerSidecarId: testEvsSigner,
			Time: time.UnixMilli(1_800_000_000_000 + int64(versions[i].commit)), State: "kept",
		}
		// a version a live drop lists, judged as the core judges it (EvsDropState.Name)
		if drop := self.drop.listing(repoId, args.Path, versions[i].version); drop != nil {
			state := &sidecar.EvsDropState{DropId: drop.dropId, NotBefore: drop.notBefore}
			version.State, version.DropId, version.DropNotBefore = state.Name(self.drop.clock()), drop.dropId, drop.notBefore
		}
		history.Versions = append(history.Versions, version)
	}
	return history, nil
}

func (self *testSidecarEvsBackend) Write(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsWriteArgs) (*sidecar.EvsWriteResult, error) {
	if err := self.runHook(ctx, "write"); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(args.Content)
	if err != nil || int64(len(data)) != args.Size {
		return nil, fmt.Errorf("%w: content of %d bytes", sidecar.ErrEvsWriteInvalid, len(data))
	}
	change, listeners, result := func() (*sidecar.EvsRepoChange, []sidecar.EvsRepoChangeFunction, *sidecar.EvsWriteResult) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.writeCount += 1
		self.drop.versionings = append(self.drop.versionings, args.Versioning)
		paths := self.repoIdPaths[repoId]
		if paths == nil {
			paths = map[string][]*testEvsFile{}
			self.repoIdPaths[repoId] = paths
		}
		self.repoIdHeads[repoId] += 1
		file := &testEvsFile{data: data, version: uint64(len(paths[args.Path]) + 1), commit: self.repoIdHeads[repoId]}
		paths[args.Path] = append(paths[args.Path], file)
		change := &sidecar.EvsRepoChange{
			RepoId: repoId, RefId: testEvsMainRef, Version: file.commit, PushId: sidecar.NewId(), SignerSidecarId: testEvsSigner,
			WholeRef: true,
		}
		listeners := []sidecar.EvsRepoChangeFunction{}
		for _, listenerId := range slices.Sorted(func(yield func(int) bool) {
			for listenerId := range self.listeners {
				if !yield(listenerId) {
					return
				}
			}
		}) {
			if self.listeners[listenerId].repoId == repoId {
				listeners = append(listeners, self.listeners[listenerId].listener)
			}
		}
		return change, listeners, &sidecar.EvsWriteResult{PushId: change.PushId, Version: file.commit, PathVersion: file.version}
	}()
	// the core's subscriber raises a change per verified commit, outside its lock
	for _, listener := range listeners {
		listener(change)
	}
	return result, nil
}

func (self *testSidecarEvsBackend) VerifiedSince(repoId sidecar.Id, refId sidecar.Id) time.Time {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.refIdGaps[refId]
}

func (self *testSidecarEvsBackend) Erasures(ctx context.Context, repoId sidecar.Id) ([]*sidecar.SidecarErasure, error) {
	if err := self.runHook(ctx, "erasures"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.erasures), nil
}

func (self *testSidecarEvsBackend) Subscribe(ctx context.Context, repoId sidecar.Id) (func(), error) {
	if err := self.runHook(ctx, "subscribe"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.leaseCount[repoId] += 1
	return func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.leaseEnded[repoId] += 1
	}, nil
}

func (self *testSidecarEvsBackend) AddRepoChangeListener(repoId sidecar.Id, listener sidecar.EvsRepoChangeFunction) func() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.listenerSeq += 1
	listenerId := self.listenerSeq
	self.listeners[listenerId] = &testEvsListener{repoId: repoId, listener: listener}
	return func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.listeners, listenerId)
	}
}

// The fake's signer and main ref.
var (
	testEvsSigner  = sidecar.Id{0x51}
	testEvsMainRef = sidecar.Id{0x52}
)

// A callback that counts its answers and hands the first on.
type testEvsCallback[T any] struct {
	stateLock sync.Mutex
	count     int
	answers   chan testEvsAnswer[T]
}

type testEvsAnswer[T any] struct {
	result T
	err    error
}

func newTestEvsCallback[T any]() *testEvsCallback[T] {
	return &testEvsCallback[T]{answers: make(chan testEvsAnswer[T], 16)}
}

func (self *testEvsCallback[T]) Result(result T, err error) {
	self.stateLock.Lock()
	self.count += 1
	self.stateLock.Unlock()
	self.answers <- testEvsAnswer[T]{result: result, err: err}
}

// The first answer, and that it was the only one once a further wait finds none.
func (self *testEvsCallback[T]) await(t *testing.T) (T, error) {
	t.Helper()
	select {
	case answer := <-self.answers:
		return answer.result, answer.err
	case <-time.After(testSidecarTimeout):
		t.Fatal("no answer")
	}
	var zero T
	return zero, nil
}

// The answers so far.
func (self *testEvsCallback[T]) answerCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.count
}

// A SidecarEvs on backend with the defaults, closed at the test's end.
func newTestSidecarEvs(t *testing.T, backend sidecarEvsBackend, settings *sidecarEvsSettings) *SidecarEvs {
	t.Helper()
	if settings == nil {
		settings = defaultSidecarEvsSettings()
	}
	evs := newSidecarEvs(context.Background(), backend, settings)
	t.Cleanup(evs.close)
	return evs
}

// A synthetic repo id.
func testEvsRepoId(b byte) *Id {
	return newId([16]byte{0xe0, b})
}

// Writes data to path and answers the result.
func testEvsWrite(t *testing.T, evs *SidecarEvs, repoId *Id, path string, data []byte, versioning string) *SidecarResult {
	t.Helper()
	callback := newTestEvsCallback[*SidecarResult]()
	evs.Write(repoId, path, data, versioning, callback)
	result, err := callback.await(t)
	if err != nil || result == nil {
		t.Fatalf("write: %v, %+v", err, result)
	}
	return result
}

// Reads path.
func testEvsRead(t *testing.T, evs *SidecarEvs, repoId *Id, path string) *SidecarBytes {
	t.Helper()
	callback := newTestEvsCallback[*SidecarBytes]()
	evs.ReadHead(repoId, path, callback)
	result, err := callback.await(t)
	if err != nil || result == nil {
		t.Fatalf("read: %v, %+v", err, result)
	}
	return result
}

// A write reads back as written, at the version the write answered, and History lists both versions newest first,
// each kept, versioning on.
func TestSidecarEvsReadWriteRoundTrip(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	evs := newTestSidecarEvs(t, backend, nil)
	repoId := testEvsRepoId(1)
	first := []byte("synthetic first content")
	if result := testEvsWrite(t, evs, repoId, "notes/a.txt", first, ""); !result.Ok || result.Value != "1" || result.Code != "" {
		t.Fatalf("first write %+v", result)
	}
	read := testEvsRead(t, evs, repoId, "notes/a.txt")
	if !read.Ok || !bytes.Equal(read.Data, first) || read.Version != 1 || read.CommitVersion != 1 ||
		read.SignerSidecarId.String() != newId([16]byte(testEvsSigner)).String() || read.TimeMillis != 1_800_000_000_001 {
		t.Fatalf("first read %+v", read)
	}
	second := bytes.Repeat([]byte("second "), 2000)
	if result := testEvsWrite(t, evs, repoId, "notes/a.txt", second, ""); !result.Ok || result.Value != "2" {
		t.Fatalf("second write %+v", result)
	}
	if read := testEvsRead(t, evs, repoId, "notes/a.txt"); !read.Ok || !bytes.Equal(read.Data, second) || read.Version != 2 {
		t.Fatalf("second read: version %d, %d bytes", read.Version, len(read.Data))
	}
	callback := newTestEvsCallback[*SidecarHistory]()
	evs.History(repoId, "notes/a.txt", callback)
	history, err := callback.await(t)
	if err != nil || !history.Ok || history.Versions.Len() != 2 || history.HeadVersion != 2 {
		t.Fatalf("history %v %+v", err, history)
	}
	for i, want := range []int64{2, 1} {
		version := history.Versions.Get(i)
		if version.Version != want || version.State != "kept" || version.Versioning != "on" || version.Removed {
			t.Errorf("history[%d] %+v", i, version)
		}
	}
	// a path the head does not hold
	if read := testEvsRead(t, evs, repoId, "notes/absent.txt"); read.Ok || read.Code != sidecarEvsCodeNotFound {
		t.Errorf("an absent path %+v", read)
	}
}

// §18.5's bound: 1 MiB writes, and 1 MiB + 1 is refused before anything reaches the core.
func TestSidecarEvsWriteOverOneMebibyteRefused(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	evs := newTestSidecarEvs(t, backend, nil)
	repoId := testEvsRepoId(2)
	if result := testEvsWrite(t, evs, repoId, "big.bin", make([]byte, 1024*1024), ""); !result.Ok {
		t.Fatalf("1 MiB: %+v", result)
	}
	result := testEvsWrite(t, evs, repoId, "big.bin", make([]byte, 1024*1024+1), "")
	if result.Ok || result.Code != sidecarEvsCodeTooLarge {
		t.Fatalf("1 MiB + 1: %+v", result)
	}
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	if backend.writeCount != 1 {
		t.Errorf("the core saw %d writes", backend.writeCount)
	}
}

// A read past ReadMaxByteCount answers EVS_TOO_LARGE, its bytes read no further than the bound.
func TestSidecarEvsReadPastItsBoundRefused(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	settings := defaultSidecarEvsSettings()
	settings.ReadMaxByteCount = 4096
	evs := newTestSidecarEvs(t, backend, settings)
	repoId := testEvsRepoId(3)
	testEvsWrite(t, evs, repoId, "at-bound.bin", make([]byte, 4096), "")
	testEvsWrite(t, evs, repoId, "past-bound.bin", make([]byte, 4097), "")
	if read := testEvsRead(t, evs, repoId, "at-bound.bin"); !read.Ok || len(read.Data) != 4096 {
		t.Errorf("at the bound: ok %v, %d bytes", read.Ok, len(read.Data))
	}
	if read := testEvsRead(t, evs, repoId, "past-bound.bin"); read.Ok || read.Code != sidecarEvsCodeTooLarge || read.Data != nil {
		t.Errorf("past the bound %+v", read)
	}
}

// Both read entry points discard data and return a terminal, path-independent result after verified erasure.
func TestSidecarEvsErasedReadResults(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	evs := newTestSidecarEvs(t, backend, nil)
	repoId := testEvsRepoId(1)
	const path = "private-note"
	backend.setHook(func(context.Context, string) error { return fmt.Errorf("%s: %w", path, sidecar.ErrEvsErased) })
	for _, version := range []int64{0, 1} {
		callback := newTestEvsCallback[*SidecarBytes]()
		if version == 0 {
			evs.ReadHead(repoId, path, callback)
		} else {
			evs.ReadVersion(repoId, path, version, callback)
		}
		result, err := callback.await(t)
		if err != nil || result.Ok || len(result.Data) != 0 || result.Code != "EVS_ERASED" || result.Message != "this version was erased" {
			t.Fatalf("version %d: %+v, %v", version, result, err)
		}
	}
}

// The core's EVS_GIT_REF reaches the app with its code, and so does each of evs's refusals by its name; a versioning
// argument that is no setting is refused before the core sees it.
func TestSidecarEvsGitRefAndRefusalsSurfaced(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	evs := newTestSidecarEvs(t, backend, nil)
	repoId := testEvsRepoId(4)
	cases := []struct {
		err  error
		code string
	}{
		{err: fmt.Errorf("plan: %w", sidecar.ErrEvsGitRef), code: "EVS_GIT_REF"},
		{err: &sidecar.EvsError{Status: http.StatusConflict, Code: protocol.EvsRefusalCode_EVS_REFUSAL_PATH_CONFLICT}, code: "EVS_PATH_CONFLICT"},
		{err: &sidecar.EvsPathConflictError{Refusal: &sidecar.EvsError{Status: http.StatusConflict, Code: protocol.EvsRefusalCode_EVS_REFUSAL_PATH_CONFLICT}, Paths: []string{"versionless.txt"}}, code: "EVS_PATH_CONFLICT"},
		{err: &sidecar.EvsError{Status: http.StatusForbidden, Code: protocol.EvsRefusalCode_EVS_REFUSAL_SCOPE}, code: "EVS_SCOPE"},
		{err: &sidecar.EvsError{Status: http.StatusPaymentRequired, Code: protocol.EvsRefusalCode_EVS_REFUSAL_QUOTA_LIMIT}, code: "EVS_QUOTA_LIMIT"},
		{err: sidecar.ErrEvsFormatUnsupported, code: "EVS_FORMAT_UNSUPPORTED"},
		{err: fmt.Errorf("%w: a path of no names", sidecar.ErrEvsWriteInvalid), code: "EVS_INVALID"},
		{err: context.Canceled, code: "EVS_UNAVAILABLE"},
		{err: fmt.Errorf("a read: %w", sidecar.ErrEvsReadStale), code: "EVS_READ_STALE"},
		{err: fmt.Errorf("a write: %w", &sidecar.EvsQueueFullError{WaitingCount: 2}), code: "EVS_QUEUE_FULL"},
		{err: errors.New("a failure with no code"), code: ""},
	}
	for _, c := range cases {
		backend.setHook(func(ctx context.Context, call string) error {
			return c.err
		})
		result := testEvsWrite(t, evs, repoId, "file.txt", []byte("x"), "")
		if result.Ok || result.Code != c.code || result.Message == "" {
			t.Errorf("%v: %+v", c.err, result)
		}
	}
	backend.setHook(nil)
	// format 2 takes "", "on" and "off" (SDK-M10-05's TestSidecarEvsWriteVersioning); anything else never reaches it
	for _, versioning := range []string{"sometimes", "ON", "versionless"} {
		if result := testEvsWrite(t, evs, repoId, "file.txt", []byte("x"), versioning); result.Ok || result.Code != sidecarEvsCodeVersioning {
			t.Errorf("versioning %q: %+v", versioning, result)
		}
	}
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	if backend.writeCount != 0 {
		t.Errorf("the core saw %d writes", backend.writeCount)
	}
}

// CreateRepo makes a general or record repo with its private flag and answers its id; another kind is refused before
// the core sees it.
func TestSidecarEvsCreateRepo(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	evs := newTestSidecarEvs(t, backend, nil)
	for _, c := range []struct {
		kind    string
		private bool
		want    protocol.RepoKind
	}{
		{kind: "general", private: false, want: protocol.RepoKind_REPO_KIND_GENERAL},
		{kind: "record", private: true, want: protocol.RepoKind_REPO_KIND_RECORD},
	} {
		callback := newTestEvsCallback[*SidecarResult]()
		evs.CreateRepo(c.kind, "synthetic repo", c.private, callback)
		result, err := callback.await(t)
		if err != nil || !result.Ok {
			t.Fatalf("%s: %v %+v", c.kind, err, result)
		}
		if _, err := ParseId(result.Value); err != nil {
			t.Errorf("%s: value %q", c.kind, result.Value)
		}
		backend.stateLock.Lock()
		created := backend.created[len(backend.created)-1]
		backend.stateLock.Unlock()
		if created.Kind != c.want || created.Private != c.private || created.DisplayName != "synthetic repo" || created.OwnerMemberId != nil {
			t.Errorf("%s: created %+v", c.kind, created)
		}
	}
	for _, kind := range []string{"vault", "config", "mailbox", ""} {
		callback := newTestEvsCallback[*SidecarResult]()
		evs.CreateRepo(kind, "synthetic repo", false, callback)
		if result, _ := callback.await(t); result.Ok || result.Code != sidecarEvsCodeInvalid {
			t.Errorf("%q: %+v", kind, result)
		}
	}
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	if len(backend.created) != 2 {
		t.Errorf("the core made %d repos", len(backend.created))
	}
}

// A listener the core's changes reach.
type testRepoChangeListener struct {
	changes chan *SidecarRepoChange
	// held until a test lets the first call return
	hold chan struct{}
}

func (self *testRepoChangeListener) RepoChanged(change *SidecarRepoChange) {
	self.changes <- change
	if self.hold != nil {
		<-self.hold
	}
}

// The next change, or a failure.
func (self *testRepoChangeListener) next(t *testing.T) *SidecarRepoChange {
	t.Helper()
	select {
	case change := <-self.changes:
		return change
	case <-time.After(testSidecarTimeout):
		t.Fatal("no change")
		return nil
	}
}

// Nothing more arrives once the queue's work is done: a write the test makes after it, read through to the change it
// raises, is the next thing heard.
func (self *testRepoChangeListener) requireNoneBefore(t *testing.T, evs *SidecarEvs, repoId *Id, wantVersion int64) {
	t.Helper()
	testEvsWrite(t, evs, repoId, "marker.txt", []byte("marker"), "")
	if change := self.next(t); change.Version != wantVersion {
		t.Fatalf("heard version %d before the marker's %d", change.Version, wantVersion)
	}
}

// Each commit reaches a listener of its repo once, in order, with its ref, version, push and signer; another repo's
// does not; the repo is leased once however many listeners it has, and Close ends both listeners and the lease.
func TestSidecarEvsChangeListenerFiresOncePerCommit(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	evs := newSidecarEvs(context.Background(), backend, defaultSidecarEvsSettings())
	settled := make(chan bool, 4)
	evs.leaseSettled = func(repoId sidecar.Id, kept bool) {
		settled <- kept
	}
	repoId := testEvsRepoId(5)
	other := testEvsRepoId(6)
	listener := &testRepoChangeListener{changes: make(chan *SidecarRepoChange, 16)}
	second := &testRepoChangeListener{changes: make(chan *SidecarRepoChange, 16)}
	sub := evs.AddRepoChangeListener(repoId, listener)
	select {
	case kept := <-settled:
		if !kept {
			t.Fatal("the repo's lease was not kept")
		}
	case <-time.After(testSidecarTimeout):
		t.Fatal("the repo was never leased")
	}
	// a second listener of a leased repo takes no second lease
	evs.AddRepoChangeListener(repoId, second)
	for i := 1; i <= 3; i += 1 {
		testEvsWrite(t, evs, repoId, fmt.Sprintf("file-%d.txt", i), []byte("x"), "")
	}
	testEvsWrite(t, evs, other, "elsewhere.txt", []byte("x"), "")
	for _, heard := range []*testRepoChangeListener{listener, second} {
		for want := int64(1); want <= 3; want += 1 {
			change := heard.next(t)
			if change.Version != want || change.RepoId.String() != repoId.String() || change.RefId == nil || change.PushId == nil ||
				change.SignerSidecarId.String() != newId([16]byte(testEvsSigner)).String() || change.Gap {
				t.Fatalf("change %d: %+v", want, change)
			}
		}
	}
	listener.requireNoneBefore(t, evs, repoId, 4)
	second.next(t)
	// a closed sub leaves the core's listeners at once and hears nothing more, while the other listener does
	sub.Close()
	backend.stateLock.Lock()
	listenerCount := len(backend.listeners)
	backend.stateLock.Unlock()
	if listenerCount != 1 {
		t.Fatalf("%d listeners after a Close", listenerCount)
	}
	testEvsWrite(t, evs, repoId, "after.txt", []byte("x"), "")
	if change := second.next(t); change.Version != 5 {
		t.Fatalf("the other listener heard %+v", change)
	}
	select {
	case change := <-listener.changes:
		t.Fatalf("a closed sub heard %+v", change)
	default:
	}
	evs.close()
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	if backend.leaseCount[sidecar.Id(repoId.id)] != 1 || backend.leaseEnded[sidecar.Id(repoId.id)] != 1 || backend.leaseCount[sidecar.Id(other.id)] != 0 {
		t.Errorf("leases %v, ended %v", backend.leaseCount, backend.leaseEnded)
	}
}

// A panic while evs follows the member replica ends neither the app nor the following: a listener added before it hears a
// gap and then the commits of the store the device joined as it came, its lease moved with it.
func TestSidecarEvsFollowsAJoinAfterAPanic(t *testing.T) {
	first, second := newTestSidecarEvsBackend(), newTestSidecarEvsBackend()
	joining := &testSidecarEvsJoin{testSidecarEvsBackend: first, replica: first, changed: make(chan struct{})}
	settings := defaultSidecarEvsSettings()
	settings.FollowRetryTimeout = time.Millisecond
	evs := newTestSidecarEvs(t, joining, settings)
	panics := atomic.Bool{}
	evs.watchReplica = func() (any, <-chan struct{}) {
		// the panic is asked after the look: a look under way as the panic falls due, which a check before it would let
		// pass, could find the joined store already, and nothing would look again
		replica, changed := joining.watch()
		if panics.CompareAndSwap(true, false) {
			panic(errors.New("a synthetic panic"))
		}
		return replica, changed
	}
	settled := make(chan bool, 4)
	evs.leaseSettled = func(repoId sidecar.Id, kept bool) {
		settled <- kept
	}
	awaitLease := func() {
		t.Helper()
		select {
		case kept := <-settled:
			if !kept {
				t.Fatal("the repo's lease was not kept")
			}
		case <-time.After(testSidecarTimeout):
			t.Fatal("the repo was never leased")
		}
	}
	repoId := testEvsRepoId(12)
	listener := &testRepoChangeListener{changes: make(chan *SidecarRepoChange, 16)}
	defer evs.AddRepoChangeListener(repoId, listener).Close()
	awaitLease()

	panics.Store(true)
	joining.move(second, second)
	awaitLease()
	if change := listener.next(t); !change.Gap || change.RefId != nil {
		t.Fatalf("the join's gap %+v", change)
	}
	testEvsWrite(t, evs, repoId, "joined.txt", []byte("x"), "")
	if change := listener.next(t); change.Version != 1 || change.Gap {
		t.Fatalf("after the join %+v", change)
	}
	if panics.Load() {
		t.Fatal("the replica was never watched as the panic was due")
	}
}

// A panic in the very first look at the member replica, as an app adds its first listener, costs neither the listener nor
// the following: the listener hears its repo, and then the store the device joins.
func TestSidecarEvsFollowsThoughItsFirstLookPanics(t *testing.T) {
	first, second := newTestSidecarEvsBackend(), newTestSidecarEvsBackend()
	joining := &testSidecarEvsJoin{testSidecarEvsBackend: first, replica: first, changed: make(chan struct{})}
	settings := defaultSidecarEvsSettings()
	settings.FollowRetryTimeout = time.Millisecond
	evs := newTestSidecarEvs(t, joining, settings)
	looked := atomic.Bool{}
	evs.watchReplica = func() (any, <-chan struct{}) {
		if looked.CompareAndSwap(false, true) {
			panic(errors.New("a synthetic panic"))
		}
		return joining.watch()
	}
	repoId := testEvsRepoId(13)
	listener := &testRepoChangeListener{changes: make(chan *SidecarRepoChange, 16)}
	defer evs.AddRepoChangeListener(repoId, listener).Close()
	if change := listener.next(t); !change.Gap {
		t.Fatalf("the following began with %+v", change)
	}
	testEvsWrite(t, evs, repoId, "before.txt", []byte("x"), "")
	if change := listener.next(t); change.Version != 1 || change.Gap {
		t.Fatalf("before the join %+v", change)
	}
	joining.move(second, second)
	if change := listener.next(t); !change.Gap {
		t.Fatalf("the join's gap %+v", change)
	}
	testEvsWrite(t, evs, repoId, "joined.txt", []byte("x"), "")
	if change := listener.next(t); change.Version != 1 || change.Gap {
		t.Fatalf("after the join %+v", change)
	}
}

// A panic while evs follows the member replica ends neither the app nor what a listener hears already: the commits of its
// repo go on reaching it while the following waits to start again.
func TestSidecarEvsOutlivesAPanicInItsReplica(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	evs := newTestSidecarEvs(t, backend, nil)
	panicked := make(chan struct{})
	watchCount := atomic.Int32{}
	evs.watchReplica = func() (any, <-chan struct{}) {
		switch watchCount.Add(1) {
		case 1:
			// the replica the first listener finds, before anything follows it
			return backend, nil
		case 2:
			// told once: the following starts again later, and panics again
			defer close(panicked)
		}
		panic(errors.New("a synthetic panic"))
	}
	repoId := testEvsRepoId(11)
	listener := &testRepoChangeListener{changes: make(chan *SidecarRepoChange, 16)}
	defer evs.AddRepoChangeListener(repoId, listener).Close()
	select {
	case <-panicked:
	case <-time.After(testSidecarTimeout):
		t.Fatal("evs never followed its replica")
	}
	testEvsWrite(t, evs, repoId, "file.txt", []byte("x"), "")
	if change := listener.next(t); change.Version != 1 || change.Gap {
		t.Fatalf("the listener heard %+v", change)
	}
}

// A store the device joins replaces the core's client: the calls go to the new one, and a listener added before the join
// hears one gap and then the new store's commits, its lease moved with it and nothing of it left on the old client.
// Between the two clients, while no replica runs, nothing moves (START-2 store).
func TestSidecarEvsFollowsTheStoreTheDeviceJoined(t *testing.T) {
	first, second := newTestSidecarEvsBackend(), newTestSidecarEvsBackend()
	joining := &testSidecarEvsJoin{testSidecarEvsBackend: first, replica: first, changed: make(chan struct{})}
	evs := newSidecarEvs(context.Background(), joining, defaultSidecarEvsSettings())
	t.Cleanup(evs.close)
	evs.watchReplica = joining.watch
	settled := make(chan bool, 4)
	evs.leaseSettled = func(repoId sidecar.Id, kept bool) {
		settled <- kept
	}
	awaitLease := func() {
		t.Helper()
		select {
		case kept := <-settled:
			if !kept {
				t.Fatal("the repo's lease was not kept")
			}
		case <-time.After(testSidecarTimeout):
			t.Fatal("the repo was never leased")
		}
	}
	repoId := testEvsRepoId(9)
	listener := &testRepoChangeListener{changes: make(chan *SidecarRepoChange, 16)}
	sub := evs.AddRepoChangeListener(repoId, listener)
	awaitLease()
	testEvsWrite(t, evs, repoId, "island.txt", []byte("x"), "")
	if change := listener.next(t); change.Version != 1 || change.Gap {
		t.Fatalf("before the join %+v", change)
	}

	joining.move(first, nil)
	joining.move(second, second)
	awaitLease()
	if change := listener.next(t); !change.Gap || change.RepoId.String() != repoId.String() || change.RefId != nil {
		t.Fatalf("the join's gap %+v", change)
	}
	testEvsWrite(t, evs, repoId, "joined.txt", []byte("x"), "")
	if change := listener.next(t); change.Version != 1 || change.Gap {
		t.Fatalf("after the join %+v", change)
	}
	id := sidecar.Id(repoId.id)
	for name, want := range map[*testSidecarEvsBackend][4]int{first: {1, 1, 0, 1}, second: {1, 0, 1, 1}} {
		name.stateLock.Lock()
		got := [4]int{name.leaseCount[id], name.leaseEnded[id], len(name.listeners), name.writeCount}
		name.stateLock.Unlock()
		if got != want {
			t.Fatalf("leases, ended leases, listeners and writes %v, want %v", got, want)
		}
	}
	sub.Close()
	second.stateLock.Lock()
	defer second.stateLock.Unlock()
	if len(second.listeners) != 0 {
		t.Fatalf("%d listeners after a Close", len(second.listeners))
	}
}

// A core whose client a join replaces: the calls go to the backend that runs now, as sidecarEvsClientBackend's do.
type testSidecarEvsJoin struct {
	*testSidecarEvsBackend
	joinLock sync.Mutex
	backend  *testSidecarEvsBackend
	replica  *testSidecarEvsBackend
	changed  chan struct{}
}

// The replica that runs now, nil for none, and the signal of the next change.
func (self *testSidecarEvsJoin) watch() (any, <-chan struct{}) {
	self.joinLock.Lock()
	defer self.joinLock.Unlock()
	if self.replica == nil {
		return nil, self.changed
	}
	return self.replica, self.changed
}

// Runs replica from here on, with the calls going to backend.
func (self *testSidecarEvsJoin) move(backend *testSidecarEvsBackend, replica *testSidecarEvsBackend) {
	self.joinLock.Lock()
	defer self.joinLock.Unlock()
	self.backend, self.replica = backend, replica
	close(self.changed)
	self.changed = make(chan struct{})
}

func (self *testSidecarEvsJoin) current() *testSidecarEvsBackend {
	self.joinLock.Lock()
	defer self.joinLock.Unlock()
	if self.backend == nil {
		return self.testSidecarEvsBackend
	}
	return self.backend
}

func (self *testSidecarEvsJoin) Write(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsWriteArgs) (*sidecar.EvsWriteResult, error) {
	return self.current().Write(ctx, repoId, args)
}

func (self *testSidecarEvsJoin) Subscribe(ctx context.Context, repoId sidecar.Id) (func(), error) {
	return self.current().Subscribe(ctx, repoId)
}

func (self *testSidecarEvsJoin) AddRepoChangeListener(repoId sidecar.Id, listener sidecar.EvsRepoChangeFunction) func() {
	return self.current().AddRepoChangeListener(repoId, listener)
}

// A listener that falls a full queue behind hears what was queued and then one gap for its repo, never a change twice.
func TestSidecarEvsListenerHearsAGapForWhatAFullQueueMissed(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	settings := defaultSidecarEvsSettings()
	settings.ChangeQueueCount = 1
	evs := newTestSidecarEvs(t, backend, settings)
	repoId := testEvsRepoId(7)
	listener := &testRepoChangeListener{changes: make(chan *SidecarRepoChange, 16), hold: make(chan struct{})}
	evs.AddRepoChangeListener(repoId, listener)
	// the first change holds the listener, the second fills the queue, and the third and fourth are missed
	testEvsWrite(t, evs, repoId, "a.txt", []byte("x"), "")
	if change := listener.next(t); change.Version != 1 {
		t.Fatalf("first %+v", change)
	}
	for i := 2; i <= 4; i += 1 {
		testEvsWrite(t, evs, repoId, "a.txt", []byte("x"), "")
	}
	close(listener.hold)
	if change := listener.next(t); change.Version != 2 || change.Gap {
		t.Fatalf("queued %+v", change)
	}
	if change := listener.next(t); !change.Gap || change.RepoId.String() != repoId.String() || change.RefId != nil {
		t.Fatalf("gap %+v", change)
	}
	listener.requireNoneBefore(t, evs, repoId, 5)
}

// Erasures maps each of the core's SidecarErasure fields, times as unix milliseconds and zero as 0.
func TestSidecarEvsErasuresFields(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	erasureId := sidecar.Id{0x61}
	backend.erasures = []*sidecar.SidecarErasure{
		{ErasureId: erasureId, State: "waiting", ObjectsLeft: 12, BytesLeft: 3456, NextTry: time.UnixMilli(1_800_000_060_000), Finish: time.UnixMilli(1_800_003_600_000)},
		{
			ErasureId: sidecar.Id{0x62}, State: "done", Path: "notes/plan.md", ErasedAt: time.UnixMilli(1_800_000_000_000), EraserSidecarId: sidecar.Id{0x63},
			HoldersKnown: true, Holders: []*sidecar.SidecarErasureHolder{
				{SidecarId: sidecar.Id{0x64}, MemberId: &sidecar.Id{0x65}, LastSync: time.UnixMilli(1_799_999_000_000)},
				{SidecarId: sidecar.Id{0x66}, Removed: true},
			},
		},
	}
	evs := newTestSidecarEvs(t, backend, nil)
	callback := newTestEvsCallback[*SidecarErasures]()
	evs.Erasures(testEvsRepoId(8), callback)
	result, err := callback.await(t)
	if err != nil || !result.Ok || result.Erasures.Len() != 2 {
		t.Fatalf("%v %+v", err, result)
	}
	first := result.Erasures.Get(0)
	if first.ErasureId.String() != newId([16]byte(erasureId)).String() || first.State != "waiting" || first.ObjectsLeft != 12 ||
		first.BytesLeft != 3456 || first.NextTryMillis != 1_800_000_060_000 || first.FinishMillis != 1_800_003_600_000 {
		t.Errorf("first %+v", first)
	}
	if first.Path != "" || first.EraserSidecarId != nil || first.ErasedAtMillis != 0 || first.HoldersKnown || first.Holders != nil {
		t.Errorf("first's holders, which the core did not know: %+v", first)
	}
	second := result.Erasures.Get(1)
	if second.State != "done" || second.NextTryMillis != 0 || second.FinishMillis != 0 || second.Path != "notes/plan.md" ||
		second.ErasedAtMillis != 1_800_000_000_000 || second.EraserSidecarId.String() != newId([16]byte{0x63}).String() || !second.HoldersKnown || second.Holders.Len() != 2 {
		t.Fatalf("second %+v", second)
	}
	synced, gone := second.Holders.Get(0), second.Holders.Get(1)
	if synced.SidecarId.String() != newId([16]byte{0x64}).String() || synced.MemberId.String() != newId([16]byte{0x65}).String() ||
		synced.LastSyncMillis != 1_799_999_000_000 || synced.Removed {
		t.Errorf("the first holder %+v", synced)
	}
	if gone.SidecarId.String() != newId([16]byte{0x66}).String() || gone.MemberId != nil || gone.LastSyncMillis != 0 || !gone.Removed {
		t.Errorf("the second holder %+v", gone)
	}
	if result.UnknownCopies != sidecar.SidecarErasureUnknownCopies {
		t.Errorf("the copies no device reports: %q", result.UnknownCopies)
	}
}

// VerifiedSince is the time of the ref's newest gap, and 0 for a ref with none and for a call that names no ref.
func TestSidecarEvsVerifiedSinceIsTheRefsNewestGap(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	backend.refIdGaps = map[sidecar.Id]time.Time{{0x71}: time.UnixMilli(1_800_000_060_000)}
	evs := newTestSidecarEvs(t, backend, nil)
	repoId := testEvsRepoId(9)
	if since := evs.VerifiedSince(repoId, newId([16]byte{0x71})); since != 1_800_000_060_000 {
		t.Errorf("the ref's gap is at %d", since)
	}
	if since := evs.VerifiedSince(repoId, newId([16]byte{0x72})); since != 0 {
		t.Errorf("a ref with no gap has one at %d", since)
	}
	if since := evs.VerifiedSince(repoId, nil); since != 0 {
		t.Errorf("no ref has a gap at %d", since)
	}
}

// Each call answers once: on success, on a refusal, when the Sidecar closes under it with the core still working, when
// it is made after the close, and when the core panics, whose panic reaches the callback as its error.
func TestOneTerminalResult(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	evs := newSidecarEvs(context.Background(), backend, defaultSidecarEvsSettings())
	repoId := testEvsRepoId(9)
	requireOne := func(name string, count func() int) {
		t.Helper()
		// a further answer, if one came, would be on its way by the time a marker write's answer is back
		testEvsWrite(t, evs, repoId, "marker.txt", []byte("m"), "")
		if got := count(); got != 1 {
			t.Errorf("%s: %d answers", name, got)
		}
	}
	success := newTestEvsCallback[*SidecarResult]()
	evs.Write(repoId, "ok.txt", []byte("ok"), "", success)
	if result, err := success.await(t); err != nil || !result.Ok {
		t.Fatalf("success %v %+v", err, result)
	}
	requireOne("success", success.answerCount)
	refusal := newTestEvsCallback[*SidecarResult]()
	evs.Write(repoId, "big.bin", make([]byte, 1024*1024+1), "", refusal)
	if result, err := refusal.await(t); err != nil || result.Code != sidecarEvsCodeTooLarge {
		t.Fatalf("refusal %v %+v", err, result)
	}
	requireOne("refusal", refusal.answerCount)
	panicking := newTestEvsCallback[*SidecarHistory]()
	backend.setHook(func(ctx context.Context, call string) error {
		if call == "history" {
			panic("a synthetic panic in the core")
		}
		return nil
	})
	evs.History(repoId, "ok.txt", panicking)
	if result, err := panicking.await(t); err == nil || result != nil {
		t.Fatalf("panic %v %+v", err, result)
	}
	requireOne("panic", panicking.answerCount)

	// the core holds a read until its context ends, which the close ends
	entered := make(chan struct{})
	backend.setHook(func(ctx context.Context, call string) error {
		if call != "read" {
			return nil
		}
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	})
	cancelled := newTestEvsCallback[*SidecarBytes]()
	evs.ReadHead(repoId, "ok.txt", cancelled)
	<-entered
	evs.close()
	if result, err := cancelled.await(t); err != nil || result.Ok || result.Code != sidecarEvsCodeUnavailable {
		t.Fatalf("cancelled %v %+v", err, result)
	}
	after := newTestEvsCallback[*SidecarErasures]()
	evs.Erasures(repoId, after)
	if result, err := after.await(t); err != nil || result.Ok || result.Code != sidecarEvsCodeUnavailable {
		t.Fatalf("after the close %v %+v", err, result)
	}
	// each answer is its call's goroutine's last act, so the counts at the answers are the counts for good
	if cancelled.answerCount() != 1 || after.answerCount() != 1 {
		t.Errorf("answers %d and %d", cancelled.answerCount(), after.answerCount())
	}
	// a nil callback takes its answer nowhere, and nothing panics
	evs.Write(repoId, "ok.txt", []byte("ok"), "", nil)
}

// A gkm client that refuses everything, for an EvsClient that must exist and need never key anything.
type testRefusingGkm struct{}

var errTestGkm = errors.New("a test's gkm refuses")

func (self testRefusingGkm) CurrentRepoKey(ctx context.Context, repoId sidecar.Id) (*sidecar.EvsRepoKey, error) {
	return nil, errTestGkm
}
func (self testRefusingGkm) RepoKey(ctx context.Context, repoId sidecar.Id, generation uint64) (*sidecar.EvsRepoKey, error) {
	return nil, errTestGkm
}
func (self testRefusingGkm) EnsureWritable(ctx context.Context, repoId sidecar.Id) (*sidecar.EvsRepoKey, error) {
	return nil, errTestGkm
}
func (self testRefusingGkm) DropKey(ctx context.Context, repoId sidecar.Id) (*sidecar.GkmDropKey, error) {
	return nil, errTestGkm
}
func (self testRefusingGkm) CreateGroup(ctx context.Context, args *sidecar.GkmCreateGroupArgs) (*sidecar.EvsRepoKey, error) {
	return nil, errTestGkm
}
func (self testRefusingGkm) RotateRepo(ctx context.Context, repoId sidecar.Id) (*sidecar.EvsRepoKey, error) {
	return nil, errTestGkm
}
func (self testRefusingGkm) AuthAdvanced(state sidecar.GkmAuthView) {}
func (self testRefusingGkm) ForgetRepo(ctx context.Context, repoId sidecar.Id) error {
	return errTestGkm
}

// A store that holds nothing and keeps nothing: what an EvsClient that never reads a pin needs.
type testEmptySidecarStore struct{}

func (self testEmptySidecarStore) Open(name string) (io.ReadCloser, error) {
	return nil, sidecar.ErrSidecarStoreAbsent
}
func (self testEmptySidecarStore) Create(name string) (sidecar.SidecarStoreWriter, error) {
	return nil, errors.New("a test's store keeps nothing")
}
func (self testEmptySidecarStore) Remove(name string) error {
	return nil
}
func (self testEmptySidecarStore) List(prefix string) ([]sidecar.SidecarStoreEntry, error) {
	return nil, nil
}
func (self testEmptySidecarStore) Directory(name string, class string) (sidecar.SidecarStore, error) {
	return self, nil
}

// A transport that reaches nothing and counts what it was asked.
type testCountingTransport struct {
	stateLock sync.Mutex
	count     int
}

func (self *testCountingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.count += 1
	return nil, errors.New("a test's transport reaches nothing")
}

// GetEvs is nil unless the settings name evs; with evs named, it wraps the core's EvsComponent a factory attached, the
// core's real EvsClient answering, here with no verified config, by refusing a read before any request.
func TestGetEvsWrapsTheCoresEvsComponent(t *testing.T) {
	world := newTestSidecarWorld(t)
	if bare := world.open(t); bare.GetEvs() != nil {
		t.Error("GetEvs without evs named")
	}

	transport := &testCountingTransport{}
	var built *sidecar.EvsComponent
	options := &sidecarLocalOptions{componentFactories: map[string]sidecarComponentFactory{
		SidecarComponentEvs: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
			client, err := sidecar.NewEvsClient(&sidecar.EvsClientArgs{
				NetworkId: sidecar.Id{0x71},
				EvsUrl:    "https://evs.sdktest.example",
				Transport: transport,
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
			built = sidecar.NewEvsComponent(client)
			return built, nil
		},
	}}
	settings := DefaultSidecarSettings()
	settings.Components.Add(SidecarComponentEvs)
	second := newTestSidecarWorld(t)
	local := second.openWith(t, settings, options)
	evs := local.GetEvs()
	if evs == nil || built == nil || local.GetEvs() != evs {
		t.Fatalf("GetEvs %v, built %v", evs, built)
	}
	callback := newTestEvsCallback[*SidecarBytes]()
	evs.ReadHead(testEvsRepoId(10), "a.txt", callback)
	if result, err := callback.await(t); err != nil || result.Ok || result.Message == "" {
		t.Fatalf("a read with no verified config: %v %+v", err, result)
	}
	second.close(t, local)
	if local.GetEvs() != nil {
		t.Error("GetEvs after Close")
	}
	after := newTestEvsCallback[*SidecarBytes]()
	evs.ReadHead(testEvsRepoId(10), "a.txt", after)
	if result, _ := after.await(t); result.Ok || result.Code != sidecarEvsCodeUnavailable {
		t.Errorf("a read after Close %+v", result)
	}

}

// EVS_PREFIX_RULE through the SDK (EVS1-M6-05; DESIGN-DETAILS 16.2.7, 8.2.8; QD-801): the planner's and a reader's
// refusal and publish's, each of the seven details, answer the one code, with the detail in the message, never the
// path, and the path in the result's Value.
func TestSidecarEvsMapsThePrefixRuleRefusalWithItsDetails(t *testing.T) {
	details := []sidecar.EvsPrefixDetail{
		sidecar.EvsPrefixDetailRefused, sidecar.EvsPrefixDetailPending, sidecar.EvsPrefixDetailUpdate, sidecar.EvsPrefixDetailDepth,
		sidecar.EvsPrefixDetailUnavailable, sidecar.EvsPrefixDetailBase, sidecar.EvsPrefixDetailTag,
	}
	for _, detail := range details {
		err := fmt.Errorf("a write: %w", &sidecar.EvsPrefixRuleError{Detail: detail, Path: "src/secret-name.go"})
		result := sidecarEvsResultOf("", err)
		if result.Code != sidecarEvsCodePrefixRule || !strings.Contains(sidecarEvsMessageOf(err), string(detail)) ||
			strings.Contains(sidecarEvsMessageOf(err), "secret-name") || result.Value != "src/secret-name.go" {
			t.Errorf("%s: code %q, message %q, value %q", detail, result.Code, sidecarEvsMessageOf(err), result.Value)
		}
	}
	for _, detail := range []sidecar.AclPrefixDetail{sidecar.AclPrefixDetailBase, sidecar.AclPrefixDetailTag, sidecar.AclPrefixDetailRefused} {
		err := &sidecar.AclPrefixRuleError{Detail: detail, Path: "src/secret-name.go"}
		if result := sidecarEvsResultOf("", err); result.Code != sidecarEvsCodePrefixRule || !strings.Contains(err.Error(), detail.String()) ||
			strings.Contains(err.Error(), "secret-name") || result.Value != "src/secret-name.go" {
			t.Errorf("publish's %s: code %q, message %q, value %q", detail, result.Code, err, result.Value)
		}
	}
}

// A repo's name needs a repo and the network's config: without either nothing is named, and a repo nobody named reads
// as none. What a name is and who may give one is the core's (sidecar config_repo_names_test.go).
func TestSidecarEvsRepoNameNeedsItsConfig(t *testing.T) {
	evs := newSidecarEvs(context.Background(), newTestSidecarEvsBackend(), defaultSidecarEvsSettings())
	defer evs.close()
	repoId := testEvsRepoId(7)
	if name := evs.RepoName(repoId); name != "" || evs.RepoName(nil) != "" {
		t.Fatalf("a repo nobody named reads %q", name)
	}
	for _, c := range []struct {
		repoId *Id
		code   string
	}{{code: sidecarEvsCodeInvalid}, {repoId: repoId, code: sidecarEvsCodeUnavailable}} {
		answer := newTestEvsCallback[*SidecarResult]()
		evs.SetRepoName(c.repoId, "notes", answer)
		if result, err := answer.await(t); err != nil || result.Ok || result.Code != c.code {
			t.Errorf("naming %v: %+v, %v, not %s", c.repoId, result, err, c.code)
		}
	}
}
