//go:build !ios_extension && !js

package sdk

// SidecarEvs away from the holder (D-SDK-37; §18.5's Away from the holder): an app's read never waits, asking the core
// for NoWait, so content the cache lacks answers EVS_HOLDER_OFFLINE with the holder's name, which the app shows as
// "on <holder>, offline"; a write the queue holds answers Value queued; a create while the holder is away answers
// EVS_HOLDER_OFFLINE. The holder's id is never in an answer. Synthetic values only.

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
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
