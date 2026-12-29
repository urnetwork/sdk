//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Our servers' answer as a test sets it. Safe for concurrent use.
type testServedMoves struct {
	stateLock sync.Mutex
	served    *sidecar.StorageServedMoves
	err       error
	asked     int
}

func (self *testServedMoves) set(served *sidecar.StorageServedMoves, err error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.served, self.err = served, err
}

func (self *testServedMoves) askedCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.asked
}

func (self *testServedMoves) read(ctx context.Context) (*sidecar.StorageServedMoves, error) {
	if err := sidecarViewWait(ctx, time.Millisecond); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.asked += 1
	return self.served, self.err
}

func testServedMove(state string, name string) *sidecar.StorageServedMove {
	return &sidecar.StorageServedMove{
		StorageMoveReport: sidecar.StorageMoveReport{MigrationId: sidecar.NewId(), State: state, RepoCount: 4, MovedRepoCount: 1, ByteCount: 4000, MovedByteCount: 1000},
		ClientId:          sidecar.NewId(),
		DeviceName:        name,
		HeardAtMs:         time.Now().UnixMilli(),
	}
}

func TestAMoveIsReadFromOurServersAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		servers := &testServedMoves{}
		source := newSidecarStorageMoveServedSource(servers.read)
		source.planId = func() string { return SidecarStorageMovePlanPro }
		if reading, err := source.reading(); reading != nil || err != nil {
			t.Fatal("read before the first answer", reading, err)
		}

		moving, done := testServedMove("moving", "desk"), testServedMove("done", "sam-phone")
		servers.set(&sidecar.StorageServedMoves{
			Moves: []*sidecar.StorageServedMove{done, moving}, Files: sidecar.StorageServedFilesCredit, NeedNanoUsd: 5,
		}, nil)
		if err := source.refresh(ownerCtx); err != nil {
			t.Fatal(err)
		}
		reading, err := source.reading()
		if err != nil || len(reading.migrations) != 1 {
			t.Fatal(reading, err)
		}
		migration := reading.migrations[0]
		if migration.Driver || migration.planId != SidecarStorageMovePlanPro || migration.NeedNanoUsd != 5 || len(migration.devices) != 2 {
			t.Fatalf("%+v", migration)
		}
		if migration.Direction != SidecarStorageMoveDirectionUp {
			t.Errorf("another device's move to our servers goes %q", migration.Direction)
		}
		if row := migration.devices[1]; row.Name != "desk" || row.This || row.State != sidecar.StorageMoveDeviceMoving || row.MovedByteCount != 1000 {
			t.Fatalf("%+v", row)
		}

		// a move home names the device that the storage arrives on, and no other device has a part in it
		home := testServedMove("moving", "sam-phone")
		home.Home, home.Phone = true, true
		servers.set(&sidecar.StorageServedMoves{Moves: []*sidecar.StorageServedMove{done, home}, Log: sidecar.StorageServedLogHosted}, nil)
		if err := source.refresh(ownerCtx); err != nil {
			t.Fatal(err)
		}
		reading, err = source.reading()
		if err != nil || len(reading.migrations) != 1 {
			t.Fatal(reading, err)
		}
		migration = reading.migrations[0]
		if migration.Direction != SidecarStorageMoveDirectionHome || migration.Source != SidecarStorageStoreHosted || migration.Destination != SidecarStorageStoreNetwork ||
			migration.DestinationName != "sam-phone" || migration.Reason != "" || migration.MovedByteCount != 1000 || len(migration.devices) != 0 || len(migration.places) != 1 || !migration.places[0].Phone {
			t.Fatalf("%+v", migration)
		}

		// no answer takes nothing away
		servers.set(nil, &net.DNSError{IsTimeout: true})
		var readErr *sidecarReadError
		if err := source.refresh(ownerCtx); !errors.As(err, &readErr) || !readErr.offline {
			t.Fatal(err)
		}
		if held, err := source.reading(); held != reading || err == nil {
			t.Fatal(held, err)
		}

		servers.set(&sidecar.StorageServedMoves{}, nil)
		if err := source.refresh(ownerCtx); err != nil {
			t.Fatal(err)
		}
		if reading, err := source.reading(); err != nil || reading == nil || len(reading.migrations) != 0 {
			t.Fatal("no move is an answer too", reading, err)
		}
	})
}

func TestARefusedReadOfTheMoveIsNotAllowed(t *testing.T) {
	for _, refusal := range []error{
		&connect.HttpStatusError{StatusCode: http.StatusForbidden},
		&sidecar.SidecarApiError{Status: http.StatusForbidden},
	} {
		var readErr *sidecarReadError
		if err := sidecarStorageServedError(refusal); !errors.As(err, &readErr) || readErr.state != SidecarReadNotAllowed {
			t.Errorf("%T: %v", refusal, err)
		}
	}
	broken := &connect.HttpStatusError{StatusCode: http.StatusInternalServerError}
	if err := sidecarStorageServedError(broken); err != error(broken) {
		t.Error(err)
	}
}

func TestAnEarlierAnswerDoesNotReplaceALaterOne(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		var stateLock sync.Mutex
		asks := 0
		source := newSidecarStorageMoveServedSource(func(ctx context.Context) (*sidecar.StorageServedMoves, error) {
			stateLock.Lock()
			asks += 1
			first := asks == 1
			stateLock.Unlock()
			if first {
				time.Sleep(time.Second)
				return &sidecar.StorageServedMoves{}, nil
			}
			return &sidecar.StorageServedMoves{Moves: []*sidecar.StorageServedMove{testServedMove("moving", "desk")}}, nil
		})
		slow := make(chan error)
		go func() { slow <- source.refresh(ownerCtx) }()
		time.Sleep(time.Millisecond)
		if err := source.refresh(ownerCtx); err != nil {
			t.Fatal(err)
		}
		if err := <-slow; err != nil {
			t.Fatal(err)
		}
		if reading, err := source.reading(); err != nil || len(reading.migrations) != 1 {
			t.Fatal(reading, err)
		}
	})
}

func TestAMoveIsAskedForMoreOftenWhileItGoesOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		servers := &testServedMoves{served: &sidecar.StorageServedMoves{}}
		source := newSidecarStorageMoveServedSource(servers.read)
		ctx, cancel := context.WithCancel(ownerCtx)
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			source.follow(ctx, func() {})
		}()
		time.Sleep(10*time.Minute + 30*time.Second)
		quiet := servers.askedCount()
		if quiet != 11 {
			t.Error("asked while nothing moves", quiet)
		}
		servers.set(&sidecar.StorageServedMoves{Moves: []*sidecar.StorageServedMove{testServedMove("moving", "desk")}}, nil)
		time.Sleep(10 * time.Minute)
		if moving := servers.askedCount() - quiet; moving < 50 {
			t.Error("asked while it moves", moving)
		}
		cancel()
		<-ended
	})
}

func TestABrowserSaysWhichDeviceCanMoveTheStorage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		servers := &testServedMoves{served: &sidecar.StorageServedMoves{Log: sidecar.StorageServedLogDevices, LogDeviceName: "sam-phone"}}
		source := newSidecarStorageMoveServedSource(servers.read)
		look, err := source.look(ownerCtx, SidecarStorageMoveDirectionUp)
		if err != nil || look.Driver || look.Blocked != SidecarStorageMoveBlockedDevice || look.BlockedName != "sam-phone" {
			t.Fatalf("%+v %v", look, err)
		}

		source.holds = func() bool { return true }
		if look, err := source.look(ownerCtx, SidecarStorageMoveDirectionUp); err != nil || look.Blocked != SidecarStorageMoveBlockedRefused || look.BlockedName != "" {
			t.Fatalf("the browser's own: %+v %v", look, err)
		}

		servers.set(&sidecar.StorageServedMoves{Log: sidecar.StorageServedLogHosted}, nil)
		if look, err := source.look(ownerCtx, SidecarStorageMoveDirectionUp); look != nil || err != nil {
			t.Fatalf("it is there: %+v %v", look, err)
		}

		servers.set(nil, context.DeadlineExceeded)
		var readErr *sidecarReadError
		if look, err := source.look(ownerCtx, SidecarStorageMoveDirectionUp); look != nil || !errors.As(err, &readErr) || !readErr.offline {
			t.Fatalf("%+v %v", look, err)
		}
	})
}

func TestABrowserGoesOnWithoutALostDevice(t *testing.T) {
	ctx := context.Background()
	migration := testServedOffer()
	source := newSidecarStorageMoveServedSource(nil)
	if _, err := source.goOnWithout(ctx, migration, nil); err != error(errSidecarViewUnavailable) {
		t.Error("a browser that isn't set up:", err)
	}

	broken := errors.New("broken")
	for name, test := range map[string]struct {
		err    error
		result *SidecarResult
	}{
		"done":            {nil, &SidecarResult{Ok: true}},
		"a prompt closed": {&sidecar.StorageRefusalError{Code: sidecarStorageCodeNotUnlocked}, &SidecarResult{Code: sidecarStorageCodeNotUnlocked}},
		"no answer":       {broken, nil},
	} {
		var withoutId sidecar.Id
		source.without = func(ctx context.Context, migrationId sidecar.Id, leave ...sidecar.Id) error {
			withoutId = migrationId
			return test.err
		}
		result, err := source.goOnWithout(ctx, migration, nil)
		if withoutId != sidecar.Id(migration.MigrationId.id) {
			t.Errorf("%s: %s", name, withoutId)
		}
		if test.result == nil {
			if result != nil || !errors.Is(err, broken) {
				t.Errorf("%s: %+v %v", name, result, err)
			}
			continue
		}
		if err != nil || *result != *test.result {
			t.Errorf("%s: %+v %v", name, result, err)
		}
	}
	if noticeId, _ := sidecarStorageNoticeOf(&SidecarResult{Code: sidecarStorageCodeNotUnlocked}, nil); noticeId != SidecarStorageNoticeNone {
		t.Error("the person closed the prompt, and is told so:", noticeId)
	}
}

// What the core refuses to go on for reaches the page: what can't be kept, or the computers
// that have to be on before that can be said.
func TestABrowserIsToldWhatStandsAgainstGoingOn(t *testing.T) {
	repoId, nasId, phoneId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	source := newSidecarStorageMoveServedSource(nil)
	refused := func(err error) *sidecarStorageLeftRepos {
		t.Helper()
		source.without = func(ctx context.Context, migrationId sidecar.Id, leave ...sidecar.Id) error { return err }
		result, err := source.goOnWithout(context.Background(), testServedOffer(), nil)
		if err != nil || result == nil || result.Ok || result.left == nil {
			t.Fatalf("%+v %v", result, err)
		}
		return result.left
	}
	left := refused(&sidecar.StorageMoveLeftError{KeylessIds: []sidecar.Id{repoId}})
	connect.AssertEqual(t, []any{len(left.repoIds), len(left.keylessIds), len(left.turnOn)}, []any{0, 1, 0})
	left = refused(&sidecar.StorageMoveHoldersError{RepoIds: []sidecar.Id{repoId}, Devices: []*sidecar.StorageServedDevice{
		{SidecarId: nasId, DeviceName: "nas", HeardAtMs: 7}, {SidecarId: phoneId, Phone: true},
	}})
	connect.AssertEqual(t, []any{len(left.all()), len(left.turnOn)}, []any{0, 2})
	connect.AssertEqual(t, *left.turnOn[0], SidecarStorageMoveTurnOnRow{Key: nasId.String(), Name: "nas", HeardAtMillis: 7})
	connect.AssertEqual(t, *left.turnOn[1], SidecarStorageMoveTurnOnRow{Key: phoneId.String(), Phone: true})
}

func testServedOffer() *SidecarMigration {
	migration := newSidecarMigrationOffer()
	migration.MigrationId = NewId()
	return migration
}
