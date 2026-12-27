//go:build !ios_extension && !js

package sdk

// SidecarEvs away from the holder (D-SDK-37; §18.5's Away from the holder): an app's read never waits, asking the core
// for NoWait, so content the cache lacks answers EVS_HOLDER_OFFLINE with the holder's name, which the app shows as
// "on <holder>, offline"; a write the queue holds answers Value queued; a create while the holder is away answers
// EVS_HOLDER_OFFLINE. The holder's id is never in an answer. Synthetic values only.

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The path whose newest change is this device's own and waits for the holder.
const testStorageAwayOwnPath = "notes/mine.txt"

// The fake evs backend with its holder away: reads record their args and answer offline, but for the one path with a
// change that waits, a write is queued, a create answers offline.
type testStorageAwayBackend struct {
	*testSidecarEvsBackend
	holderId sidecar.Id

	stateLock sync.Mutex
	reads     []*sidecar.EvsReadArgs
}

func (self *testStorageAwayBackend) offline() error {
	return &sidecar.EvsHolderOfflineError{HolderId: self.holderId, Holder: "Desk", Err: errors.New("no listener")}
}

func (self *testStorageAwayBackend) ReadHead(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsReadArgs, out io.Writer) (*sidecar.EvsFileInfo, error) {
	self.stateLock.Lock()
	self.reads = append(self.reads, args)
	self.stateLock.Unlock()
	if args.Path == testStorageAwayOwnPath {
		if _, err := io.WriteString(out, "my own change"); err != nil {
			return nil, err
		}
		return &sidecar.EvsFileInfo{Queued: &sidecar.EvsQueued{QueueId: sidecar.NewId(), Count: 1}}, nil
	}
	return nil, self.offline()
}

func (self *testStorageAwayBackend) ReadVersion(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsReadArgs, out io.Writer) (*sidecar.EvsFileInfo, error) {
	return self.ReadHead(ctx, repoId, args, out)
}

func (self *testStorageAwayBackend) Write(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsWriteArgs) (*sidecar.EvsWriteResult, error) {
	return &sidecar.EvsWriteResult{Queued: &sidecar.EvsQueued{QueueId: sidecar.NewId(), Count: 1}}, nil
}

func (self *testStorageAwayBackend) CreateRepo(ctx context.Context, args *sidecar.EvsCreateRepoArgs) (sidecar.Id, error) {
	return sidecar.Id{}, self.offline()
}

func TestSidecarStorageAwayReadsBackTheChangeThatWaits(t *testing.T) {
	evs := newTestSidecarEvs(t, &testStorageAwayBackend{testSidecarEvsBackend: newTestSidecarEvsBackend(), holderId: sidecar.NewId()}, nil)
	read := newTestEvsCallback[*SidecarBytes]()
	evs.ReadHead(testEvsRepoId(4), testStorageAwayOwnPath, read)
	file, err := read.await(t)
	if err != nil || !file.Ok || !file.Queued || string(file.Data) != "my own change" || file.Version != 0 || file.SignerSidecarId != nil {
		t.Fatalf("a change that waits reads back as %+v, %v", file, err)
	}
}

// The store of another device, which is away: every request ends there, and what this device makes meanwhile waits for it.
type testStorageAwayTransport struct{}

func (self testStorageAwayTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return nil, self.offline()
}

func (self testStorageAwayTransport) offline() error {
	return &sidecar.EvsHolderOfflineError{HolderId: self.HintHolderId(), Holder: "Desk", Err: errors.New("no listener")}
}

func (self testStorageAwayTransport) HintHolderId() sidecar.Id {
	return sidecar.Id{0x74}
}

func (self testStorageAwayTransport) StorageGenesisSha256() [sha256.Size]byte {
	return [sha256.Size]byte{0x75}
}

func (self testStorageAwayTransport) FeedHints(ctx context.Context, lane *sidecar.PushHolderLane, opened func()) (func(), error) {
	return func() {}, nil
}

// The keys of a repo this device has yet to use: they too are asked of the store that is away.
type testStorageAwayGkm struct {
	testRefusingGkm
}

func (self testStorageAwayGkm) CurrentRepoKey(ctx context.Context, repoId sidecar.Id) (*sidecar.EvsRepoKey, error) {
	return nil, testStorageAwayTransport{}.offline()
}

// A verified config that holds every repo as a general one.
type testStorageAwayConfig struct {
	sidecar.GkmAuthView
}

func (self testStorageAwayConfig) Repo(repoId sidecar.Id) *protocol.AclRepo {
	return &protocol.AclRepo{RepoId: repoId.Bytes(), Kind: protocol.RepoKind_REPO_KIND_GENERAL}
}

// A sealed store in memory whose directories are stores of their own.
type testStorageAwayStore struct {
	*testingListenersStore
	directories map[string]*testStorageAwayStore
}

func newTestStorageAwayStore() *testStorageAwayStore {
	return &testStorageAwayStore{testingListenersStore: newTestingListenersStore(), directories: map[string]*testStorageAwayStore{}}
}

func (self *testStorageAwayStore) Directory(name string, class string) (sidecar.SidecarStore, error) {
	if name == "" {
		return self, nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	directory := self.directories[name]
	if directory == nil {
		directory = newTestStorageAwayStore()
		self.directories[name] = directory
	}
	return directory, nil
}

// The core's own client behind the app's calls: the change a write left waiting for the store that is away is what the
// app reads back at once, though the store cannot be asked.
func TestSidecarEvsReadsTheCoresQueuedChange(t *testing.T) {
	client, err := sidecar.NewEvsClient(&sidecar.EvsClientArgs{
		NetworkId: sidecar.Id{0x71}, EvsUrl: "https://evs.sdktest.example", Transport: testStorageAwayTransport{}, PeerAuthenticated: true,
		Sign: func(purpose string, signedType bridge.SignedType, body []byte, agentId *sidecar.Id) (*bridge.Signed, error) {
			return nil, errors.New("a test's signer refuses")
		},
		Identity: func() *sidecar.SidecarIdentity {
			return &sidecar.SidecarIdentity{NetworkId: sidecar.Id{0x71}, SidecarId: sidecar.Id{0x72}, ClientId: sidecar.Id{0x73}, Generation: 1}
		},
		Config:   func() sidecar.GkmAuthView { return testStorageAwayConfig{} },
		Gkm:      testStorageAwayGkm{},
		Store:    newTestStorageAwayStore(),
		Settings: sidecar.DefaultEvsSettings(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	evs := newTestSidecarEvs(t, &sidecarEvsClientBackend{client: client}, nil)
	repoId := testEvsRepoId(4)
	if write := testEvsWrite(t, evs, repoId, testStorageAwayOwnPath, []byte("my own change"), ""); !write.Ok || write.Value != sidecarEvsValueQueued {
		t.Fatalf("a write while the store is away: %+v", write)
	}
	if read := testEvsRead(t, evs, repoId, testStorageAwayOwnPath); !read.Ok || !read.Queued || string(read.Data) != "my own change" {
		t.Errorf("the change that waits reads back as %+v", read)
	}
	if read := testEvsRead(t, evs, repoId, "notes/other.txt"); read.Ok || read.Code != sidecarEvsCodeHolderOffline || read.Message != "Desk" {
		t.Errorf("a file with no change that waits: %+v", read)
	}
}

func TestSidecarStorageAwayFromTheHolderAnswersOfflineAndQueued(t *testing.T) {
	backend := &testStorageAwayBackend{testSidecarEvsBackend: newTestSidecarEvsBackend(), holderId: sidecar.NewId()}
	evs := newTestSidecarEvs(t, backend, nil)
	repoId := testEvsRepoId(4)

	read := newTestEvsCallback[*SidecarBytes]()
	evs.ReadHead(repoId, "notes/a.txt", read)
	answered, err := read.await(t)
	if err != nil || answered.Ok || answered.Code != sidecarEvsCodeHolderOffline || answered.Message != "Desk" {
		t.Fatalf("a read the cache lacks: %+v %v", answered, err)
	}
	older := newTestEvsCallback[*SidecarBytes]()
	evs.ReadVersion(repoId, "notes/a.txt", 2, older)
	if answered, err := older.await(t); err != nil || answered.Code != sidecarEvsCodeHolderOffline {
		t.Fatalf("an older version the cache lacks: %+v %v", answered, err)
	}
	backend.stateLock.Lock()
	reads := append([]*sidecar.EvsReadArgs{}, backend.reads...)
	backend.stateLock.Unlock()
	if len(reads) != 2 || !reads[0].NoWait || !reads[1].NoWait {
		t.Fatalf("an app's reads wait for the holder: %d reads", len(reads))
	}

	write := testEvsWrite(t, evs, repoId, "notes/a.txt", []byte("while away"), "")
	if !write.Ok || write.Value != sidecarEvsValueQueued {
		t.Fatalf("a queued write: %+v", write)
	}

	create := newTestEvsCallback[*SidecarResult]()
	evs.CreateRepo("general", "notes", false, create)
	result, err := create.await(t)
	if err != nil || result.Ok || result.Code != sidecarEvsCodeHolderOffline || result.Message != "Desk" ||
		strings.Contains(result.Message, backend.holderId.String()) {
		t.Fatalf("a create while the holder is away: %+v %v", result, err)
	}
}
