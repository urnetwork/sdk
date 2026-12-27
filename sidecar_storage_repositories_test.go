//go:build !ios_extension && (!js || sidecar_page)

package sdk

// The git repositories on Account > Storage, over a source that stands in.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

type testStorageRepositorySource struct {
	repositoriesLock sync.Mutex
	listed           *sidecarStorageRepositoriesReading
	listErr          error
	lists            int
	// what was asked, and its answer after a second
	made    []string
	answer  *SidecarStorageRepositoryAnswer
	makeErr error
}

func (self *testStorageRepositorySource) setRepositories(change func()) {
	self.repositoriesLock.Lock()
	defer self.repositoriesLock.Unlock()
	change()
}

func (self *testStorageRepositorySource) repositories(ctx context.Context) (reading *sidecarStorageRepositoriesReading, err error) {
	self.setRepositories(func() {
		self.lists += 1
		reading, err = self.listed, self.listErr
	})
	if reading == nil && err == nil {
		reading = &sidecarStorageRepositoriesReading{}
	}
	return
}

func (self *testStorageRepositorySource) makeRepository(ctx context.Context, name string, forTeam bool) (answer *SidecarStorageRepositoryAnswer, err error) {
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return nil, err
	}
	self.setRepositories(func() {
		self.made = append(self.made, fmt.Sprintf("%s %t", name, forTeam))
		answer, err = self.answer, self.makeErr
	})
	return
}

func testRepository(name string, change func(repository *SidecarStorageRepository)) *SidecarStorageRepository {
	repository := &SidecarStorageRepository{
		Key: "id-" + name, Name: name, Address: "ur://network.example/id:" + name, FolderName: name, Own: true, AccessId: SidecarStorageRepositoryWrites,
	}
	if change != nil {
		change(repository)
	}
	return repository
}

// The list, a repository that is made with its address to copy, and the list
// read again after it.
func TestSidecarStorageRepositoryIsMade(t *testing.T) {
	testStoragePageShown(t, testIslandReading(), func(t *testing.T, page *testStoragePage) {
		repositories := page.settled().Repositories
		connect.AssertEqual(t, repositories.Read.State, SidecarReadEmpty)
		connect.AssertEqual(t, repositories.CanMake, false)
		page.MakeRepository("notes", false)
		page.settled()
		connect.AssertEqual(t, len(page.source.made), 0)

		notes := testRepository("notes", nil)
		page.source.setRepositories(func() {
			page.source.listed = &sidecarStorageRepositoriesReading{canMake: true, hasTeam: true}
			page.source.answer = &SidecarStorageRepositoryAnswer{Name: "notes", Repository: notes}
		})
		page.Refresh()
		repositories = page.settled().Repositories
		connect.AssertEqual(t, repositories.CanMake && repositories.HasTeam, true)

		page.MakeRepository("  ", false)
		page.MakeRepository(" notes ", true)
		page.MakeRepository("again", true)
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().Repositories.Making, true)
		page.source.setRepositories(func() {
			page.source.listed = &sidecarStorageRepositoriesReading{rows: []*SidecarStorageRepository{notes}, canMake: true, hasTeam: true}
		})
		repositories = page.settled().Repositories
		connect.AssertEqual(t, page.source.made, []string{"notes true"})
		connect.AssertEqual(t, repositories.Making, false)
		connect.AssertEqual(t, repositories.Answer.RefusalId, SidecarRepositoryRefusedNone)
		connect.AssertEqual(t, repositories.Answer.Repository.Address, notes.Address)
		connect.AssertEqual(t, repositories.Read.State, SidecarReadContent)
		connect.AssertEqual(t, repositories.Rows.Len(), 1)
		connect.AssertEqual(t, repositories.Rows.Get(0).FolderName, "notes")

		page.DismissRepositoryAnswer()
		connect.AssertEqual(t, page.settled().Repositories.Answer == nil, true)
	})
}

// A refusal shows what has the name. An answer that was lost says that the same
// name goes on, and asking again is allowed.
func TestSidecarStorageRepositoryIsRefused(t *testing.T) {
	testStoragePageShown(t, testIslandReading(), func(t *testing.T, page *testStoragePage) {
		begun := testRepository("notes", func(repository *SidecarStorageRepository) {
			repository.Unfinished, repository.DeviceName = true, "Phone"
		})
		page.source.setRepositories(func() {
			page.source.listed = &sidecarStorageRepositoriesReading{rows: []*SidecarStorageRepository{begun}, canMake: true}
			page.source.answer = &SidecarStorageRepositoryAnswer{Name: "notes", RefusalId: SidecarRepositoryRefusedElsewhere, Repository: begun}
		})
		page.Refresh()
		page.settled()
		page.MakeRepository("notes", false)
		answer := page.settled().Repositories.Answer
		connect.AssertEqual(t, answer.RefusalId, SidecarRepositoryRefusedElsewhere)
		connect.AssertEqual(t, answer.Repository.DeviceName, "Phone")

		lists := page.source.lists
		page.source.setRepositories(func() { page.source.answer, page.source.makeErr = nil, errors.New("no answer") })
		page.MakeRepository("plans", false)
		answer = page.settled().Repositories.Answer
		connect.AssertEqual(t, *answer, SidecarStorageRepositoryAnswer{Name: "plans", RefusalId: SidecarRepositoryRefusedUnfinished})
		connect.AssertEqual(t, page.source.lists, lists+1)
		page.MakeRepository("plans", false)
		page.settled()
		connect.AssertEqual(t, page.source.made, []string{"notes false", "plans false", "plans false"})
	})
}

// The list is a read of its own: it fails, and is unavailable, while the
// storage is shown. It is asked for again once the storage has news.
func TestSidecarStorageRepositoriesRead(t *testing.T) {
	testStoragePageShown(t, testIslandReading(), func(t *testing.T, page *testStoragePage) {
		read := func(reading *sidecarStorageRepositoriesReading, err error) *SidecarStorageSnapshot {
			page.source.setRepositories(func() { page.source.listed, page.source.listErr = reading, err })
			page.Refresh()
			return page.settled()
		}
		held := &sidecarStorageRepositoriesReading{rows: []*SidecarStorageRepository{testRepository("notes", nil)}, canMake: true}
		connect.AssertEqual(t, read(held, nil).Repositories.Rows.Len(), 1)
		snapshot := read(nil, &sidecarReadError{offline: true})
		connect.AssertEqual(t, snapshot.Repositories.Read.Stale, SidecarStaleOffline)
		connect.AssertEqual(t, snapshot.Repositories.Rows.Len(), 1)
		connect.AssertEqual(t, snapshot.Read.Stale, SidecarStaleNone)

		snapshot = read(nil, errSidecarViewUnavailable)
		connect.AssertEqual(t, snapshot.Repositories.Read.State, SidecarReadUnavailable)
		connect.AssertEqual(t, snapshot.Repositories.Rows.Len(), 0)
		connect.AssertEqual(t, snapshot.Repositories.CanMake, false)
		connect.AssertEqual(t, snapshot.Where.Id, SidecarStorageWhereIsland)

		page.source.setRepositories(func() { page.source.listed, page.source.listErr = held, nil })
		page.source.show(testIslandReading(), nil)
		connect.AssertEqual(t, page.settled().Repositories.Rows.Len(), 1)

		page.member.left.Store(true)
		page.MakeRepository("plans", false)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Repositories.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.Repositories.Rows.Len(), 0)
		connect.AssertEqual(t, len(page.source.made), 0)
	})
}
