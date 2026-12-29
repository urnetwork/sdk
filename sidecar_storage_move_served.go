//go:build !ios_extension

package sdk

// sidecar_storage_move_served.go -- another device's part of a move to a plan's
// hosted storage, as our servers have it. An app shows it where it has no part of its
// own, and so does ur.io.

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// The move as a page shows it that has no part in it. files is what the same answer
// says of the network's files.
func sidecarMigrationOfServed(move *sidecarServedMove, files string, now time.Time) *SidecarMigration {
	state, partId, waitsFor := move.Shown(now, files)
	migration := &SidecarMigration{
		MigrationId: sidecarIdOfValue(move.MigrationId), Reason: sidecarMigrationUpgrade, State: string(state), Direction: SidecarStorageMoveDirectionUp,
		Source: SidecarStorageStoreNetwork, SourceName: move.DeviceName, Destination: SidecarStorageStoreHosted,
		Choices: NewSidecarDeviceList(), Repos: NewSidecarMigrationRepoList(), Clashes: NewSidecarMigrationClashList(), Readmit: NewSidecarDeviceList(),
		ByteCount: move.ByteCount, MovedByteCount: move.MovedByteCount, RoomByteCount: -1,
		RepoCount: move.RepoCount, MovedRepoCount: move.MovedRepoCount,
		PartId: partId, WaitsFor: string(waitsFor),
		DriverName: move.DeviceName, DriverPhone: move.Phone, HeardMillis: move.HeardAtMs,
		Lost: move.Lost, LostChanges: move.LostChanges,
	}
	if move.Home {
		migration.Reason, migration.Direction = "", SidecarStorageMoveDirectionHome
		migration.Source, migration.SourceName, migration.Destination = SidecarStorageStoreHosted, "", SidecarStorageStoreNetwork
		migration.places = []*sidecarMigrationPlace{{
			ClientId: sidecarIdOfValue(move.ClientId), Name: move.DeviceName, Phone: move.Phone, HeardAtMs: move.HeardAtMs,
		}}
		migration = migration.withPlace(migration.places[0].ClientId.String())
	}
	return migration
}

// The move that a page shows which has no part in it, of our servers' answer; nil for
// none. planId is the plan that the network has, "" for not known.
func sidecarMigrationElsewhereOf(served *sidecarServedMoves, devices []*sidecarServedMoveDevice, planId string, now time.Time) *SidecarMigration {
	move := served.Shown()
	if move == nil {
		return nil
	}
	migration := sidecarMigrationOfServed(move, served.Files, now)
	migration.planId = planId
	migration.NeedNanoUsd = served.NeedNanoUsd
	if !move.Home {
		migration.devices = sidecarMigrationDevicesOf(devices)
	}
	return migration
}

func sidecarMigrationDevicesOf(devices []*sidecarServedMoveDevice) []*sidecarMigrationDevice {
	rows := make([]*sidecarMigrationDevice, 0, len(devices))
	for _, device := range devices {
		row := &sidecarMigrationDevice{
			Name: device.Name, This: device.This, Phone: device.Phone, State: device.State, WaitsFor: string(device.WaitsFor),
			ByteCount: device.ByteCount, MovedByteCount: device.MovedByteCount, HeardAtMs: device.HeardAtMs,
			LetIn: device.LetIn, PairedMillis: device.PairedMillis,
		}
		if !device.This {
			row.ClientId = sidecarIdOfValue(device.ClientId)
		}
		rows = append(rows, row)
	}
	return rows
}

// An offer of which nothing is known but that it stands.
func newSidecarMigrationOffer() *SidecarMigration {
	return &SidecarMigration{
		Reason: sidecarMigrationUpgrade, State: "pending", PartId: sidecarMigrationPartOffer, RoomByteCount: -1,
		Destination: SidecarStorageStoreHosted, Driver: true,
		Choices: NewSidecarDeviceList(), Repos: NewSidecarMigrationRepoList(), Clashes: NewSidecarMigrationClashList(), Readmit: NewSidecarDeviceList(),
	}
}

// Between two reads of our servers' answer.
type sidecarStorageMoveServedSettings struct {
	// while a move goes on
	MoveInterval time.Duration
	// while none does: one may begin on another device
	QuietInterval time.Duration
}

func defaultSidecarStorageMoveServedSettings() *sidecarStorageMoveServedSettings {
	return &sidecarStorageMoveServedSettings{
		MoveInterval:  10 * time.Second,
		QuietInterval: time.Minute,
	}
}

// The move's page for whoever moves nothing here: what our servers know of it. What would be
// done on the device that does the moving is unavailable.
// Safe for concurrent use.
type sidecarStorageMoveServedSource struct {
	read func(ctx context.Context) (*sidecarServedMoves, error)
	// each device that brings a storage in, as far as this browser knows
	devices func(ctx context.Context, served *sidecarServedMoves) []*sidecarServedMoveDevice
	// the plan that the network has, "" for not known
	planId func() string
	// what going on without the move's lost device does to its app, a SidecarSignOutHint*
	// value; nil where without is
	signOut func(ctx context.Context, move *sidecarServedMove) string
	// whether the storage is this browser's own
	holds func() bool
	// goes on without the device of a move; nil in a browser that is no device of the
	// network, which removes nobody
	without  func(ctx context.Context, migrationId sidecarServedId, leave ...sidecarServedId) error
	settings *sidecarStorageMoveServedSettings

	stateLock sync.Mutex
	// the asks so far, and the last of them whose answer is held
	asked    int
	answered int
	held     *sidecarMovesReading
	err      error
}

// What a page of the account knows by itself.
func newSidecarStorageMoveServedSource(read func(ctx context.Context) (*sidecarServedMoves, error)) *sidecarStorageMoveServedSource {
	return &sidecarStorageMoveServedSource{
		read: read,
		devices: func(ctx context.Context, served *sidecarServedMoves) []*sidecarServedMoveDevice {
			return served.Devices(time.Now())
		},
		planId:   func() string { return SidecarStorageMovePlanNone },
		holds:    func() bool { return false },
		settings: defaultSidecarStorageMoveServedSettings(),
	}
}

// Asks our servers, and holds the answer unless a later ask has answered.
func (self *sidecarStorageMoveServedSource) ask(ctx context.Context) (*sidecarServedMoves, error) {
	self.stateLock.Lock()
	self.asked += 1
	ask := self.asked
	self.stateLock.Unlock()
	served, err := self.read(ctx)
	if ctx.Err() != nil {
		// the page closed, or asked again
		return nil, ctx.Err()
	}
	err = sidecarStorageServedError(err)
	var reading *sidecarMovesReading
	if err == nil {
		reading = &sidecarMovesReading{}
		if migration := sidecarMigrationElsewhereOf(served, self.devices(ctx, served), self.planId(), time.Now()); migration != nil {
			if self.signOut != nil {
				migration.SignOutHintId = self.signOut(ctx, served.Shown())
			}
			reading.migrations = append(reading.migrations, migration)
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.answered < ask {
		self.answered, self.err = ask, err
		if reading != nil {
			self.held = reading
		}
	}
	return served, err
}

// What a failed read of our servers' answer tells the page.
func sidecarStorageServedError(err error) error {
	var status *connect.HttpStatusError
	var netErr net.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &status) && status.StatusCode == http.StatusForbidden, sidecarServedForbidden(err):
		return &sidecarReadError{state: SidecarReadNotAllowed, cause: err}
	case errors.As(err, &netErr), errors.Is(err, context.DeadlineExceeded):
		return &sidecarReadError{offline: true, cause: err}
	}
	return err
}

// Nobody tells a browser of a change, so it asks again and again.
func (self *sidecarStorageMoveServedSource) follow(ctx context.Context, changed func()) {
	for {
		self.ask(ctx)
		if ctx.Err() != nil {
			return
		}
		changed()
		if err := sidecarViewWait(ctx, self.interval()); err != nil {
			return
		}
	}
}

func (self *sidecarStorageMoveServedSource) interval() time.Duration {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.held != nil {
		for _, migration := range self.held.migrations {
			if migration.State != sidecarServedMoveDone {
				return self.settings.MoveInterval
			}
		}
	}
	return self.settings.QuietInterval
}

func (self *sidecarStorageMoveServedSource) reading() (*sidecarMovesReading, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.held, self.err
}

func (self *sidecarStorageMoveServedSource) refresh(ctx context.Context) error {
	_, err := self.ask(ctx)
	return err
}

// The device that holds the storage moves it, and the person goes there. A page that holds no storage itself takes none
// home and names no other device.
func (self *sidecarStorageMoveServedSource) look(ctx context.Context, directionId string) (*SidecarMigration, error) {
	served, err := self.ask(ctx)
	if err == nil && sidecarMoveIsOwn(directionId) {
		return sidecarMoveServedOwn(served, directionId), nil
	}
	if err != nil || served.Log != sidecarServedLogDevices {
		return nil, err
	}
	offer := newSidecarMigrationOffer()
	offer.Source, offer.Driver = SidecarStorageStoreNetwork, false
	offer.Blocked, offer.BlockedName = SidecarStorageMoveBlockedDevice, served.LogDeviceName
	if self.holds() {
		// our servers would name another device, or this browser, whose storage may not go
		offer.Blocked, offer.BlockedName = SidecarStorageMoveBlockedRefused, ""
	}
	return offer, nil
}

// What the person goes on without too, as the core takes it.
func sidecarStorageLeaveOf(leave []*Id) []sidecarServedId {
	repoIds := []sidecarServedId{}
	for _, repoId := range leave {
		repoIds = append(repoIds, sidecarServedId(repoId.id))
	}
	return repoIds
}

func (self *sidecarStorageMoveServedSource) goOnWithout(ctx context.Context, migration *SidecarMigration, leave []*Id) (*SidecarResult, error) {
	if self.without == nil {
		return nil, errSidecarViewUnavailable
	}
	err := self.without(ctx, sidecarServedId(migration.MigrationId.id), sidecarStorageLeaveOf(leave)...)
	if refused := sidecarServedRefusal(err); refused != nil {
		return refused, nil
	}
	if err != nil {
		return nil, err
	}
	return &SidecarResult{Ok: true}, nil
}

func (self *sidecarStorageMoveServedSource) start(ctx context.Context, migration *SidecarMigration, placeKey string) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStorageMoveServedSource) answer(ctx context.Context, clash *SidecarMigrationClash, choiceId string) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStorageMoveServedSource) cancel(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStorageMoveServedSource) pause(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStorageMoveServedSource) resume(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStorageMoveServedSource) useMobileData(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStorageMoveServedSource) answerRemovedDevice(ctx context.Context, migration *SidecarMigration, remove bool) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStorageMoveServedSource) pauseSession(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStorageMoveServedSource) approveSecond(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}
