//go:build !ios_extension

package sdk

// sidecar_storage_move_account.go -- our servers' answer about a network's moves, as
// ur.io's account pages read it. They load no core (TestTheBrowserProgramLinksNoCore), so
// the answer and its rules stand here once more; TestAccountStorageMovesReadAsTheCore
// holds them to the core's.

import (
	"time"

	"github.com/urnetwork/connect"
)

const (
	accountStorageMoveRunning = "running"
	accountStorageMovePaused  = "paused"
	accountStorageMoveFailed  = "failed"
	accountStorageMoveDone    = "done"

	// a report's states before anything moves
	accountStorageMoveAccount = "account"
	accountStorageMoveUnpaid  = "unpaid"

	accountStorageMoveWaitDevice     = "device"
	accountStorageMoveWaitConnection = "connection"
	accountStorageMoveWaitUnmetered  = "unmetered"

	accountStorageFilesUnpaid = "unpaid"
	accountStorageLogDevices  = "devices"

	// a device that isn't heard for this long is away
	accountStorageMoveAwayInterval = 5 * time.Minute
)

// One move: the last report of the device that does it.
type accountStorageMove struct {
	MigrationId    connect.Id `json:"migration_id"`
	State          string     `json:"state"`
	WaitsFor       string     `json:"waits_for"`
	Home           bool       `json:"home,omitempty"`
	RepoCount      int64      `json:"repo_count"`
	MovedRepoCount int64      `json:"moved_repo_count"`
	ByteCount      int64      `json:"byte_count"`
	MovedByteCount int64      `json:"moved_byte_count"`
	ClientId       connect.Id `json:"client_id"`
	DeviceName     string     `json:"device_name,omitempty"`
	Phone          bool       `json:"phone,omitempty"`
	HeardAtMs      int64      `json:"heard_at"`
	Lost           bool       `json:"lost,omitempty"`
	LostChanges    bool       `json:"lost_changes,omitempty"`
}

// The core's StorageServedMove.Shown.
func (self *accountStorageMove) Shown(now time.Time, files string) (state string, logStep string, waitsFor string) {
	switch self.State {
	case accountStorageMovePaused, accountStorageMoveFailed, accountStorageMoveDone:
		return self.State, "", ""
	case accountStorageMoveUnpaid:
		if files == accountStorageFilesUnpaid || files == "" {
			return accountStorageMoveRunning, accountStorageMoveUnpaid, ""
		}
	case accountStorageMoveAccount:
		logStep = accountStorageMoveAccount
	}
	waitsFor = self.WaitsFor
	switch {
	case waitsFor == accountStorageMoveWaitConnection, waitsFor == accountStorageMoveWaitUnmetered,
		accountStorageMoveAwayInterval < now.Sub(time.UnixMilli(self.HeardAtMs)):
		waitsFor = accountStorageMoveWaitDevice
	}
	return accountStorageMoveRunning, logStep, waitsFor
}

// One device's part of a move.
type accountStorageMoveDevice struct {
	ClientId       connect.Id
	Name           string
	This           bool
	Phone          bool
	State          string
	WaitsFor       string
	ByteCount      int64
	MovedByteCount int64
	HeardAtMs      int64
	LetIn          bool
	PairedMillis   int64
}

// GET /network/storage/move's body, as far as a page reads it.
type accountStorageMoves struct {
	Moves         []*accountStorageMove `json:"moves"`
	Log           string                `json:"log"`
	LogDeviceName string                `json:"log_device_name,omitempty"`
	Files         string                `json:"files"`
	NeedNanoUsd   int64                 `json:"need_nano_usd,omitempty"`
}

// The core's StorageServedMoves.Shown.
func (self *accountStorageMoves) Shown() *accountStorageMove {
	rank := func(move *accountStorageMove) int {
		switch {
		case move.Lost:
			return 0
		case move.State == accountStorageMoveDone:
			return 3
		case move.State == accountStorageMoveFailed, move.State == accountStorageMovePaused:
			return 1
		}
		return 2
	}
	var shown *accountStorageMove
	for _, move := range self.Moves {
		if move != nil && (shown == nil || rank(move) < rank(shown) ||
			move.State == accountStorageMoveDone && rank(move) == rank(shown) && shown.HeardAtMs < move.HeardAtMs) {
			shown = move
		}
	}
	return shown
}

// The core's StorageServedMoves.Devices.
func (self *accountStorageMoves) Devices(now time.Time) []*accountStorageMoveDevice {
	devices := []*accountStorageMoveDevice{}
	for _, move := range self.Moves {
		if move == nil {
			continue
		}
		state, logStep, waitsFor := move.Shown(now, self.Files)
		part := "moving"
		switch {
		case state == accountStorageMoveDone:
			part = "moved"
		case state == accountStorageMoveFailed, state == accountStorageMovePaused:
			part = state
		case logStep == accountStorageMoveUnpaid:
			part = "waiting"
		}
		devices = append(devices, &accountStorageMoveDevice{
			ClientId: move.ClientId, Name: move.DeviceName, Phone: move.Phone, State: part, WaitsFor: waitsFor,
			ByteCount: move.ByteCount, MovedByteCount: move.MovedByteCount, HeardAtMs: move.HeardAtMs,
		})
	}
	return devices
}
