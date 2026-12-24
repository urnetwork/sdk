//go:build !ios_extension && !js

package sdk

// sidecar_kept_storage_view_controller.go -- storage on this device that isn't in
// use: the last group of Storage, and the foot of the first set-up page. An earlier
// sign-out left it because it couldn't be read (owner decision 1187, D-UI-151), it is
// the old device's after this one lost its keys and started over (1245), or somebody
// who signed in here with another account left it (1255). A row names nobody, since
// whoever is signed in now may be somebody else. There is nothing to show on a device
// that kept none.

import (
	"cmp"
	"context"
	"fmt"
	"slices"
)

// One storage that isn't in use.
type sidecarKeptStorageRead struct {
	// its own, whatever network it is of
	key string
	// a SidecarKeptStorage* reason. LeftSignedIn's is another person's, whatever became of its keys
	reasonId string
	// when this device signed out of it or started over, 0 for another person's
	keptAtMillis int64
	// when another person's was used last, 0 where that isn't known
	lastUsedAtMillis int64
	byteCount        int64
	canUse           bool
	canDelete        bool
	// the device it was, "" where none can open it, and whether its keys were never lost
	oldSidecarId string
	setAside     bool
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
	// SidecarKeptStorageSignOut, SidecarKeptStorageStartOver, or SidecarKeptStorageLeftSignedIn for another person's, which
	// only they can open or delete, once they sign in here again. One that an app doesn't know reads as a sign-out's
	ReasonId string `json:"reason_id"`
	// when this device signed out of it or started over, in ms since the epoch; 0 for another person's
	KeptAtMillis int64 `json:"kept_at_millis"`
	// when another person's was used last, 0 where that isn't known
	LastUsedAtMillis int64 `json:"last_used_at_millis"`
	// what its files take, 0 where that isn't known
	ByteCount int64 `json:"byte_count"`
	// this device can go back to it (SidecarTakeBackViewController.Choose with OldSidecarId), which the question before a
	// delete says
	CanUse       bool   `json:"can_use"`
	OldSidecarId string `json:"old_sidecar_id"`
	// this device left it to go back to an older one, so it opens without a code or a pass
	SetAside bool `json:"set_aside"`
	// offer Delete
	CanDelete bool `json:"can_delete"`
	// it is being deleted
	Deleting bool `json:"deleting"`
	// why it is still here, "" for no try: SidecarKeptStorageShared, SidecarKeptStorageUnread or a SidecarSignOut* refusal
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
		if i < 0 || state.deleting[key] || !state.kept[i].canDelete {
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

// GetSnapshot is what the group draws now, the latest first, and other people's after
// this person's own.
func (self *SidecarKeptStorageViewController) GetSnapshot() *SidecarKeptStorageSnapshot {
	state, version, _ := self.since(0)
	rows := &SidecarKeptStorageRowList{exportedList: *newExportedList[*SidecarKeptStorageRow]()}
	for _, kept := range slices.SortedStableFunc(slices.Values(state.kept), func(a *sidecarKeptStorageRead, b *sidecarKeptStorageRead) int {
		return cmp.Or(cmp.Compare(b.keptAtMillis, a.keptAtMillis), cmp.Compare(b.lastUsedAtMillis, a.lastUsedAtMillis))
	}) {
		rows.addAll(&SidecarKeptStorageRow{
			Key: kept.key, ReasonId: kept.reasonId, KeptAtMillis: kept.keptAtMillis, LastUsedAtMillis: kept.lastUsedAtMillis, ByteCount: kept.byteCount,
			CanUse: kept.canUse, OldSidecarId: kept.oldSidecarId, SetAside: kept.setAside, CanDelete: kept.canDelete, Deleting: state.deleting[kept.key], ErrorId: state.errorIds[kept.key],
		})
	}
	return &SidecarKeptStorageSnapshot{Version: version, Rows: rows}
}

// The storage that is kept on this device beside the one in use. A desktop app opens it
// from its SidecarDaemon.
func (self *Sidecar) OpenKeptStorageViewController() *SidecarKeptStorageViewController {
	return openSidecarKeptStorageViewController(self.ctx, &sidecarOwnKeptStorageSource{owner: self})
}

func openSidecarKeptStorageViewController(ownerCtx context.Context, source sidecarKeptStorageSource) *SidecarKeptStorageViewController {
	// the group needs no keychain
	return newSidecarKeptStorageViewController(context.WithValue(ownerCtx, sidecarViewUserKey{}, nil), source)
}

type sidecarOwnKeptStorageSource struct {
	owner *Sidecar
}

func (self *sidecarOwnKeptStorageSource) kept(ctx context.Context) ([]*sidecarKeptStorageRead, error) {
	reads, setAside := []*sidecarKeptStorageRead{}, map[string]bool{}
	for _, device := range self.owner.GetKeptDevices().getAll() {
		setAside[device.SidecarId] = device.SetAside
	}
	for _, kept := range self.owner.KeptStorage().getAll() {
		read := &sidecarKeptStorageRead{
			key: kept.Key, reasonId: kept.ReasonId, keptAtMillis: kept.KeptAtMillis, byteCount: kept.ByteCount, canUse: kept.CanUse, canDelete: kept.CanDelete,
		}
		if kept.OldSidecarId != nil {
			read.oldSidecarId = kept.OldSidecarId.String()
			read.setAside = setAside[read.oldSidecarId]
		}
		reads = append(reads, read)
	}
	if self.owner.leftByOthers == nil {
		return reads, nil
	}
	theirs := func(byteCount int64, lastUsedAtMillis int64) {
		// they have no id, and a row of them has no act
		reads = append(reads, &sidecarKeptStorageRead{
			key: fmt.Sprintf("left-%d", len(reads)), reasonId: SidecarKeptStorageLeftSignedIn, byteCount: byteCount, lastUsedAtMillis: lastUsedAtMillis,
		})
	}
	partial, err := self.owner.leftByOthers(ctx, theirs)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil && partial {
		// one more is here, and that is all this device can tell of it
		theirs(0, 0)
	}
	// where they can't be listed at all, the person's own are still told
	return reads, nil
}

func (self *sidecarOwnKeptStorageSource) remove(ctx context.Context, key string) (*SidecarResult, error) {
	for _, kept := range self.owner.KeptStorage().getAll() {
		if kept.Key == key && kept.CanDelete {
			return awaitSidecarSignOutResult(ctx, func(callback SidecarResultCallback) { self.owner.DeleteKeptStorageByKey(key, callback) })
		}
	}
	return &SidecarResult{Code: SidecarKeptStorageAbsent}, nil
}
