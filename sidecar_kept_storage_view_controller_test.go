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
	storages  []*sidecarKeptStorageRead
	refusal   *SidecarResult
	removed   []string
	err       error
}

func (self *testKeptStorageSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testKeptStorageSource) kept(ctx context.Context) ([]*sidecarKeptStorageRead, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.storages), self.err
}

func (self *testKeptStorageSource) remove(ctx context.Context, key string) (*SidecarResult, error) {
	if err := sidecarViewWait(ctx, 10*time.Second); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removed = append(self.removed, key)
	if self.refusal != nil {
		return self.refusal, nil
	}
	self.storages = slices.DeleteFunc(self.storages, func(kept *sidecarKeptStorageRead) bool { return kept.key == key })
	return &SidecarResult{Ok: true}, nil
}

func TestSidecarKeptStorageDeletesOnlyWhatWasNamed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		older := &sidecarKeptStorageRead{key: "older", reasonId: SidecarKeptStorageReasonSignOut, keptAtMillis: 1000}
		newer := &sidecarKeptStorageRead{key: "newer", reasonId: SidecarKeptStorageReasonStartOver, deviceName: "Kitchen tablet", keptAtMillis: 2000, byteCount: 7, canUse: true}
		source := &testKeptStorageSource{storages: []*sidecarKeptStorageRead{older, newer}}
		view := newSidecarKeptStorageViewController(ownerCtx, source)
		view.Start()
		rows := func() []SidecarKeptStorageRow {
			rows := []SidecarKeptStorageRow{}
			for _, row := range view.GetSnapshot().Rows.getAll() {
				rows = append(rows, *row)
			}
			return rows
		}
		newerRow := SidecarKeptStorageRow{
			Key: "newer", ReasonId: SidecarKeptStorageReasonStartOver, DeviceName: "Kitchen tablet", KeptAtMillis: 2000, ByteCount: 7, CanUse: true, CanDelete: true,
		}
		olderRow := SidecarKeptStorageRow{Key: "older", ReasonId: SidecarKeptStorageReasonSignOut, KeptAtMillis: 1000, CanDelete: true}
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

// What another person left here is theirs: a row says that it is there, names nobody, and nothing here deletes it.
func TestSidecarKeptStorageOfAnotherPersonStays(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testKeptStorageSource{storages: []*sidecarKeptStorageRead{
			{key: "theirs", reasonId: SidecarKeptStorageReasonLeftSignedIn, deviceName: "Somebody's phone", keptAtMillis: 1000, byteCount: 7},
		}}
		view := newSidecarKeptStorageViewController(ownerCtx, source)
		view.Start()
		sidecarViewSettle()
		row := SidecarKeptStorageRow{Key: "theirs", ReasonId: SidecarKeptStorageReasonLeftSignedIn, KeptAtMillis: 1000, ByteCount: 7}
		connect.AssertEqual(t, *view.GetSnapshot().Rows.Get(0), row)
		view.Delete("theirs")
		sidecarViewSettle()
		connect.AssertEqual(t, *view.GetSnapshot().Rows.Get(0), row)
		connect.AssertEqual(t, len(source.removed), 0)
		view.Close()
	})
}
