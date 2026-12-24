//go:build !ios_extension && !js

package sdk

// sidecar_kept_storage_view_controller.go -- the storage that an earlier sign-out
// left on this device because it couldn't be read (owner decision 1187,
// D-UI-151): the last group of Storage, and the foot of the first set-up page. The
// rows name nobody, since whoever is signed in now may be somebody else. There is
// nothing to show on a device that kept none.

import (
	"context"
	"slices"
)

// The storages that were left here. Safe for concurrent use.
type sidecarKeptStorageSource interface {
	kept(ctx context.Context) ([]*SidecarKeptStorage, error)
	// deletes it for good, once the person confirmed it in the app
	remove(ctx context.Context, networkId *Id) (*SidecarResult, error)
}

type SidecarKeptStorageListener interface {
	KeptStorageChanged()
}

// One storage that was left here.
type SidecarKeptStorageRow struct {
	// names it for Delete; never shown
	Key string `json:"key"`
	// when this device signed out of it, in ms since the epoch
	KeptAtMillis int64 `json:"kept_at_millis"`
	// what its files take, 0 where that isn't known
	ByteCount int64 `json:"byte_count"`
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
	kept []*SidecarKeptStorage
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
	sidecarViewAsk(self.sidecarView, &self.reads, self.source.kept, func(kept []*SidecarKeptStorage, err error) {
		if err != nil {
			// what was shown stays: it is still here as far as anybody knows
			return
		}
		self.change(func(state *sidecarKeptStorageState) { state.kept = kept })
	})
}

// Deletes the storage that key names for good, once the person confirmed it in the
// app. Nothing for one that is not shown or is being deleted.
func (self *SidecarKeptStorageViewController) Delete(key string) {
	self.do(func() {
		state := self.current()
		i := slices.IndexFunc(state.kept, func(kept *SidecarKeptStorage) bool { return sidecarKeptStorageKey(kept) == key })
		if i < 0 || state.deleting[key] {
			return
		}
		networkId := state.kept[i].NetworkId
		self.mark(key, true, "")
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.remove(ctx, networkId)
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

func sidecarKeptStorageKey(kept *SidecarKeptStorage) string {
	if kept.NetworkId == nil {
		return ""
	}
	return kept.NetworkId.String()
}

// GetSnapshot is what the group draws now, the latest sign-out first.
func (self *SidecarKeptStorageViewController) GetSnapshot() *SidecarKeptStorageSnapshot {
	state, version, _ := self.since(0)
	rows := &SidecarKeptStorageRowList{exportedList: *newExportedList[*SidecarKeptStorageRow]()}
	for _, kept := range slices.SortedStableFunc(slices.Values(state.kept), func(a *SidecarKeptStorage, b *SidecarKeptStorage) int {
		return int(max(-1, min(1, b.KeptAtMillis-a.KeptAtMillis)))
	}) {
		key := sidecarKeptStorageKey(kept)
		if key == "" {
			continue
		}
		rows.addAll(&SidecarKeptStorageRow{
			Key: key, KeptAtMillis: kept.KeptAtMillis, ByteCount: kept.ByteCount, Deleting: state.deleting[key], ErrorId: state.errorIds[key],
		})
	}
	return &SidecarKeptStorageSnapshot{Version: version, Rows: rows}
}

// The storage that earlier sign-outs left on this device. An app that is paired
// with ur daemon has none to show: the computer's own sign-out keeps it.
func (self *Sidecar) OpenKeptStorageViewController() *SidecarKeptStorageViewController {
	// the group needs no keychain
	ctx := context.WithValue(self.ctx, sidecarViewUserKey{}, nil)
	return newSidecarKeptStorageViewController(ctx, &sidecarOwnKeptStorageSource{owner: self})
}

type sidecarOwnKeptStorageSource struct {
	owner *Sidecar
}

func (self *sidecarOwnKeptStorageSource) kept(ctx context.Context) ([]*SidecarKeptStorage, error) {
	return self.owner.KeptStorage().getAll(), nil
}

func (self *sidecarOwnKeptStorageSource) remove(ctx context.Context, networkId *Id) (*SidecarResult, error) {
	return awaitSidecarSignOutResult(ctx, func(callback SidecarResultCallback) { self.owner.DeleteKeptStorage(networkId, callback) })
}
