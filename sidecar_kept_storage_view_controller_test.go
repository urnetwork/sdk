//go:build !ios_extension && !js

package sdk

// The storages that earlier sign-outs left, over a source a test answers for.

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Safe for concurrent use.
type testKeptStorageSource struct {
	stateLock sync.Mutex
	storages  []*SidecarKeptStorage
	refusal   *SidecarResult
	removed   []string
	err       error
}

func (self *testKeptStorageSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testKeptStorageSource) kept(ctx context.Context) ([]*SidecarKeptStorage, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.storages), self.err
}

func (self *testKeptStorageSource) remove(ctx context.Context, networkId *Id) (*SidecarResult, error) {
	if err := sidecarViewWait(ctx, 10*time.Second); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removed = append(self.removed, networkId.String())
	if self.refusal != nil {
		return self.refusal, nil
	}
	self.storages = slices.DeleteFunc(self.storages, func(kept *SidecarKeptStorage) bool { return kept.NetworkId.String() == networkId.String() })
	return &SidecarResult{Ok: true}, nil
}

func TestSidecarKeptStorageDeletesOnlyWhatWasNamed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		older, newer := &SidecarKeptStorage{NetworkId: NewId(), KeptAtMillis: 1000}, &SidecarKeptStorage{NetworkId: NewId(), KeptAtMillis: 2000, ByteCount: 7}
		source := &testKeptStorageSource{storages: []*SidecarKeptStorage{older, newer}}
		view := newSidecarKeptStorageViewController(ownerCtx, source)
		view.Start()
		rows := func() []SidecarKeptStorageRow {
			rows := []SidecarKeptStorageRow{}
			for _, row := range view.GetSnapshot().Rows.getAll() {
				rows = append(rows, *row)
			}
			return rows
		}
		newerRow := SidecarKeptStorageRow{Key: newer.NetworkId.String(), KeptAtMillis: 2000, ByteCount: 7}
		olderRow := SidecarKeptStorageRow{Key: older.NetworkId.String(), KeptAtMillis: 1000}
		sidecarViewSettle()
		connect.AssertEqual(t, rows(), []SidecarKeptStorageRow{newerRow, olderRow})

		view.Delete("another")
		view.Delete(olderRow.Key)
		view.Delete(olderRow.Key)
		time.Sleep(time.Second)
		olderRow.Deleting = true
		connect.AssertEqual(t, rows(), []SidecarKeptStorageRow{newerRow, olderRow})
		sidecarViewSettle()
		connect.AssertEqual(t, rows(), []SidecarKeptStorageRow{newerRow})
		connect.AssertEqual(t, source.removed, []string{olderRow.Key})

		// a refusal leaves it, says why, and a read that fails hides nothing
		source.set(func() {
			source.refusal, source.err = &SidecarResult{Code: SidecarSignOutFailed}, errors.New("no answer")
		})
		view.Delete(newerRow.Key)
		sidecarViewSettle()
		newerRow.ErrorId = SidecarSignOutFailed
		connect.AssertEqual(t, rows(), []SidecarKeptStorageRow{newerRow})
		source.set(func() { source.refusal, source.err = nil, nil })
		view.Delete(newerRow.Key)
		sidecarViewSettle()
		connect.AssertEqual(t, rows(), []SidecarKeptStorageRow{})
		view.Close()
	})
}
