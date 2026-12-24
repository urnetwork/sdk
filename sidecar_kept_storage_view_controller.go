//go:build !ios_extension && !js

package sdk

// sidecar_kept_storage_view_controller.go -- storage on this device that isn't in
// use: the last group of Storage, and the foot of the first set-up page. An earlier
// sign-out left it because it couldn't be read (owner decision 1187, D-UI-151), it is
// the old device's after this one lost its keys and started over (1245), or somebody
// who signed in here with another account left it (1255). Only the old device has a
// name here: whoever is signed in now may be somebody else than the others. There is
// nothing to show on a device that kept none.

import (
	"cmp"
	"context"
	"slices"
)

// Why a storage is kept here (SidecarKeptStorageRow.ReasonId).
const (
	// an earlier sign-out left it, and nothing opens it here
	SidecarKeptStorageReasonSignOut = "sign_out"
	// it is the old device's, from before this device started over
	SidecarKeptStorageReasonStartOver = "start_over"
	// it is the newer device's, from before this device went back to the old one
	SidecarKeptStorageReasonTakeBack = "take_back"
	// a person who is signed in here no more left it: only they can open or delete it,
	// once they sign in again
	SidecarKeptStorageReasonLeftSignedIn = "left_signed_in"
)

// One storage that isn't in use.
type sidecarKeptStorageRead struct {
	// its own, whatever network it is of
	key        string
	reasonId   string
	deviceName string
	// when this device signed out of it or started over
	keptAtMillis int64
	byteCount    int64
	canUse       bool
}

// The storages that are kept here. Safe for concurrent use.
type sidecarKeptStorageSource interface {
	kept(ctx context.Context) ([]*sidecarKeptStorageRead, error)
	// deletes it for good, once the person confirmed it in the app
	remove(ctx context.Context, key string) (*SidecarResult, error)
}

type SidecarKeptStorageListener interface {
	KeptStorageChanged()
}

// One storage that is kept here.
type SidecarKeptStorageRow struct {
	// names it for Delete; never shown
	Key string `json:"key"`
	// a SidecarKeptStorageReason*. One that an app doesn't know reads as sign_out's row
	ReasonId string `json:"reason_id"`
	// the old device's name, "" where it can't be read any more, and for a storage that
	// may be somebody else's
	DeviceName string `json:"device_name"`
	// when this device signed out of it or started over, in ms since the epoch
	KeptAtMillis int64 `json:"kept_at_millis"`
	// what its files take, 0 where that isn't known
	ByteCount int64 `json:"byte_count"`
	// the person's recovery code can still open it, which the question before a delete says
	CanUse bool `json:"can_use"`
	// false where only the person who left it can
	CanDelete bool `json:"can_delete"`
	// it is being deleted
	Deleting bool `json:"deleting"`
	// a SidecarSignOut* refusal code, "" for none: it is still here
	ErrorId string `json:"error_id"`
}

type SidecarKeptStorageRowList struct {
	exportedList[*SidecarKeptStorageRow]
}

// What the group draws, nothing while Rows is empty. Immutable.
type SidecarKeptStorageSnapshot struct {
	Version int64                      `json:"version"`
	Rows    *SidecarKeptStorageRowList `json:"rows"`
}

// The snapshot's state. Immutable.
type sidecarKeptStorageState struct {
	kept []*sidecarKeptStorageRead
	// by a row's key
	deleting map[string]bool
	errorIds map[string]string
}

type SidecarKeptStorageViewController struct {
	*sidecarView[sidecarKeptStorageState]
	source sidecarKeptStorageSource
	reads  sidecarViewAsks
	sends  sidecarViewSends
}

func newSidecarKeptStorageViewController(ownerCtx context.Context, source sidecarKeptStorageSource) *SidecarKeptStorageViewController {
	self := &SidecarKeptStorageViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, defaultSidecarViewSettings(), sidecarKeptStorageState{}, sidecarViewHooks[sidecarKeptStorageState]{
		start: func() { self.read() },
	})
	return self
}

func (self *SidecarKeptStorageViewController) AddListener(listener SidecarKeptStorageListener) Sub {
	return self.listen(listener.KeptStorageChanged)
}

func (self *SidecarKeptStorageViewController) read() {
	sidecarViewAsk(self.sidecarView, &self.reads, self.source.kept, func(kept []*sidecarKeptStorageRead, err error) {
		if err != nil {
			// what was shown stays: it is still here as far as anybody knows
			return
		}
		self.change(func(state *sidecarKeptStorageState) { state.kept = kept })
	})
}

// Deletes the storage that key names for good, once the person confirmed it in the
// app. Nothing for one that is not shown, is being deleted or isn't theirs to delete.
func (self *SidecarKeptStorageViewController) Delete(key string) {
	self.do(func() {
		state := self.current()
		i := slices.IndexFunc(state.kept, func(kept *sidecarKeptStorageRead) bool { return kept.key == key })
		if i < 0 || state.deleting[key] || !state.kept[i].canDelete() {
			return
		}
		self.mark(key, true, "")
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.remove(ctx, key)
		}, func(result *SidecarResult, err error) {
			errorId := ""
			switch {
			case result == nil:
				errorId = newSidecarSignOutResult(sidecarSignOutError(err)).Code
			case !result.Ok && result.Code != SidecarKeptStorageAbsent:
				errorId = result.Code
			}
			self.mark(key, false, errorId)
			if !self.stopped {
				self.read()
			}
		})
	})
}

func (self *SidecarKeptStorageViewController) mark(key string, deleting bool, errorId string) {
	self.change(func(state *sidecarKeptStorageState) {
		// copies: a snapshot that is out keeps its own
		marks, errorIds := map[string]bool{key: deleting}, map[string]string{key: errorId}
		for other, mark := range state.deleting {
			if other != key {
				marks[other], errorIds[other] = mark, state.errorIds[other]
			}
		}
		state.deleting, state.errorIds = marks, errorIds
	})
}

func (self *sidecarKeptStorageRead) canDelete() bool {
	return self.reasonId != SidecarKeptStorageReasonLeftSignedIn
}

// GetSnapshot is what the group draws now, the latest first.
func (self *SidecarKeptStorageViewController) GetSnapshot() *SidecarKeptStorageSnapshot {
	state, version, _ := self.since(0)
	rows := &SidecarKeptStorageRowList{exportedList: *newExportedList[*SidecarKeptStorageRow]()}
	for _, kept := range slices.SortedStableFunc(slices.Values(state.kept), func(a *sidecarKeptStorageRead, b *sidecarKeptStorageRead) int {
		return cmp.Compare(b.keptAtMillis, a.keptAtMillis)
	}) {
		row := &SidecarKeptStorageRow{
			Key: kept.key, ReasonId: kept.reasonId, KeptAtMillis: kept.keptAtMillis, ByteCount: kept.byteCount,
			CanUse: kept.canUse, CanDelete: kept.canDelete(), Deleting: state.deleting[kept.key], ErrorId: state.errorIds[kept.key],
		}
		if kept.reasonId == SidecarKeptStorageReasonStartOver || kept.reasonId == SidecarKeptStorageReasonTakeBack {
			// the others may be another person's
			row.DeviceName = kept.deviceName
		}
		rows.addAll(row)
	}
	return &SidecarKeptStorageSnapshot{Version: version, Rows: rows}
}

// The storage that is kept on this device beside the one in use. An app that is paired
// with ur daemon has none to show: the computer's own sign-out keeps it.
func (self *Sidecar) OpenKeptStorageViewController() *SidecarKeptStorageViewController {
	// the group needs no keychain
	ctx := context.WithValue(self.ctx, sidecarViewUserKey{}, nil)
	return newSidecarKeptStorageViewController(ctx, &sidecarOwnKeptStorageSource{owner: self})
}

type sidecarOwnKeptStorageSource struct {
	owner *Sidecar
}

func (self *sidecarOwnKeptStorageSource) kept(ctx context.Context) ([]*sidecarKeptStorageRead, error) {
	reads := []*sidecarKeptStorageRead{}
	for _, kept := range self.owner.KeptStorage().getAll() {
		if kept.NetworkId != nil {
			// the core lists what a sign-out left, one for a network
			reads = append(reads, &sidecarKeptStorageRead{
				key: kept.NetworkId.String(), reasonId: SidecarKeptStorageReasonSignOut, keptAtMillis: kept.KeptAtMillis, byteCount: kept.ByteCount,
			})
		}
	}
	return reads, nil
}

func (self *sidecarOwnKeptStorageSource) remove(ctx context.Context, key string) (*SidecarResult, error) {
	networkId, err := ParseId(key)
	if err != nil {
		return nil, err
	}
	return awaitSidecarSignOutResult(ctx, func(callback SidecarResultCallback) { self.owner.DeleteKeptStorage(networkId, callback) })
}
