//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_copies_view_controller.go -- "Full copies" (DESIGN-UI.md ST6; owner decision 1593): further devices that
// keep everything the network stores, so that nothing is gone with the device that holds the storage. The page lists the
// network's devices, says how far each copy is, adds one, takes one away, and has one take the holder's place once that is
// lost.
//
// A copy is never called current without saying since when. What a copy may not read it doesn't hold, and its row counts
// it.

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarStorageCopiesViewListener interface {
	StorageCopiesViewChanged()
}

// How a row's copy stands (SidecarStorageCopyRow.StateId).
const (
	// "No copy"
	SidecarStorageCopyNone = ""
	// "Starts when desk is online"
	SidecarStorageCopyAsked = "asked"
	// "Copying, 1.2 GB of 3 GB"
	SidecarStorageCopyCopying = "copying"
	// "Everything until 14:05"
	SidecarStorageCopyCurrent = "current"
	// "Catching up. Everything until 14:05"
	SidecarStorageCopyBehind = "behind"
	// "No room left on desk"
	SidecarStorageCopyFull = "full"
	// "Some of it doesn't read and is fetched again"
	SidecarStorageCopyDamaged = "damaged"
	// "Being deleted on desk"
	SidecarStorageCopyLeaving = "leaving"
)

// The groups of the rows, in their order (SidecarStorageCopyRow.GroupId).
const (
	SidecarStorageCopyGroupCopies = "copies"
	// the devices that could keep one
	SidecarStorageCopyGroupOther = "other"
)

// What a row's action does (ActionId).
const (
	SidecarStorageCopyActionNone = ""
	// "Keep a copy here" or "Keep a copy on desk"
	SidecarStorageCopyActionAdd = "add"
	// "Remove copy", which the app confirms first
	SidecarStorageCopyActionRemove = "remove"
	// "Use this copy", which the app confirms first with what is lost: everything after CurrentAtMillis
	SidecarStorageCopyActionTakeOver = "take_over"
)

// How taking the holder's place goes (SidecarStorageCopiesSnapshot.TakeOverId).
const (
	SidecarStorageTakeOverNone    = ""
	SidecarStorageTakeOverRunning = "running"
	SidecarStorageTakeOverWaits   = "waits"
	SidecarStorageTakeOverDone    = "done"
)

// One device and its copy. Immutable.
type SidecarStorageCopyRow struct {
	Key     string `json:"key"`
	GroupId string `json:"group_id"`
	// the device's name, and whether it is this one
	DeviceName string `json:"device_name"`
	ThisDevice bool   `json:"this_device"`
	// a SidecarStorageHolderDevice or -Enclave
	KindId string `json:"kind_id"`
	// a SidecarStorageCopy* value
	StateId        string `json:"state_id"`
	DoneByteCount  int64  `json:"done_byte_count"`
	TotalByteCount int64  `json:"total_byte_count"`
	// repositories that it may not read and doesn't hold
	UnreadCount int64 `json:"unread_count"`
	// everything until then is in it, 0 before the first pass, and when it was last checked whole
	CurrentAtMillis int64 `json:"current_at_millis"`
	CheckedAtMillis int64 `json:"checked_at_millis"`
	// "Last heard 3 days ago", 0 for never
	HeardAtMillis int64 `json:"heard_at_millis"`
	// a SidecarStorageCopyAction* value
	ActionId string `json:"action_id"`
	// beside "Use this copy", which goes first
	CanRemove bool `json:"can_remove"`
}

type SidecarStorageCopyRowList struct {
	exportedList[*SidecarStorageCopyRow]
}

func NewSidecarStorageCopyRowList() *SidecarStorageCopyRowList {
	return &SidecarStorageCopyRowList{exportedList: *newExportedList[*SidecarStorageCopyRow]()}
}

// The page as it is now.
type SidecarStorageCopiesSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the network keeps its own storage. False: "URnetwork keeps your storage on more than one machine."
	Offered bool `json:"offered"`
	// where the storage is: a SidecarStorageHolder* value and its name
	HolderKindId string `json:"holder_kind_id"`
	HolderName   string `json:"holder_name"`
	HolderThis   bool   `json:"holder_this"`
	// "nas hasn't been online since Monday", 0 while it is, or "nas was removed from your network"
	AwaySinceMillis int64 `json:"away_since_millis"`
	HolderRemoved   bool  `json:"holder_removed"`

	Rows *SidecarStorageCopyRowList `json:"rows"`
	// the copies that hold everything as of some time. 0: "Your files are on one device only."
	CopyCount int64 `json:"copy_count"`

	// a SidecarStorageTakeOver* value, with the device's name and how far it is
	TakeOverId     string `json:"take_over_id"`
	TakeOverName   string `json:"take_over_name"`
	DoneByteCount  int64  `json:"done_byte_count"`
	TotalByteCount int64  `json:"total_byte_count"`
	WaitsId        string `json:"waits_id"`

	// the SidecarStorageCopyAction* that is under way, and its row
	ActId      string `json:"act_id"`
	ActKey     string `json:"act_key"`
	NoticeId   string `json:"notice_id"`
	NoticeText string `json:"notice_text"`
}

// Where the controller reads and acts. Safe for concurrent use.
type sidecarStorageCopiesSource interface {
	sidecarStorageAskedSource[sidecar.StorageCopies]
	// The app's presence prompt can wait
	setCopy(ctx context.Context, sidecarId sidecar.Id, on bool) (*SidecarResult, error)
	takeOver(ctx context.Context, sidecarId sidecar.Id) (*SidecarResult, error)
}

type SidecarStorageCopiesViewController struct {
	*sidecarStorageAskedPage[sidecar.StorageCopies]
	source sidecarStorageCopiesSource
}

func newSidecarStorageCopiesViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarStorageCopiesSource,
	settings *sidecarViewSettings,
) *SidecarStorageCopiesViewController {
	return &SidecarStorageCopiesViewController{
		sidecarStorageAskedPage: newSidecarStorageAskedPage(ownerCtx, member, sidecarStorageAskedSource[sidecar.StorageCopies](source), settings, sidecarStorageCopiesLooksAfter, nil),
		source:                  source,
	}
}

func sidecarStorageCopiesLooksAfter(reading *sidecar.StorageCopies) time.Duration {
	if reading.TakeOver == sidecar.StorageTakeOverRunning {
		return sidecarStorageAskedRunningInterval
	}
	for _, copy := range reading.Copies {
		if copy != nil && copy.State != sidecar.StorageCopyNone && copy.State != sidecar.StorageCopyCurrent {
			return sidecarStorageAskedWaitingInterval
		}
	}
	if reading.TakeOver == sidecar.StorageTakeOverWaits {
		return sidecarStorageAskedWaitingInterval
	}
	return 0
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarStorageCopiesViewController) AddListener(listener SidecarStorageCopiesViewListener) Sub {
	return self.listen(listener.StorageCopiesViewChanged)
}

// Asks again: the person's Retry or pull.
func (self *SidecarStorageCopiesViewController) Refresh() {
	self.do(func() { self.ask(true) })
}

// The device of the row keeps a full copy from now on.
func (self *SidecarStorageCopiesViewController) Add(key string) {
	self.row(key, SidecarStorageCopyActionAdd, func(copy *sidecar.StorageCopy) bool { return copy.CanAdd }, func(ctx context.Context, sidecarId sidecar.Id) (*SidecarResult, error) {
		return self.source.setCopy(ctx, sidecarId, true)
	})
}

// The device of the row keeps none any more, and deletes the one it has. The app confirms it first.
func (self *SidecarStorageCopiesViewController) Remove(key string) {
	self.row(key, SidecarStorageCopyActionRemove, func(copy *sidecar.StorageCopy) bool { return copy.CanRemove }, func(ctx context.Context, sidecarId sidecar.Id) (*SidecarResult, error) {
		return self.source.setCopy(ctx, sidecarId, false)
	})
}

// The device of the row holds the network's storage from now on, in place of the lost one, which can't come back into it.
// The app confirms it first.
func (self *SidecarStorageCopiesViewController) TakeOver(key string) {
	self.row(key, SidecarStorageCopyActionTakeOver, func(copy *sidecar.StorageCopy) bool { return copy.CanTakeOver }, self.source.takeOver)
}

func (self *SidecarStorageCopiesViewController) row(
	key string,
	actId string,
	may func(copy *sidecar.StorageCopy) bool,
	act func(ctx context.Context, sidecarId sidecar.Id) (*SidecarResult, error),
) {
	self.do(func() {
		sidecarId, err := sidecar.ParseId(key)
		if err != nil {
			return
		}
		self.act(actId, key, func(reading *sidecar.StorageCopies) bool {
			return slices.ContainsFunc(reading.Copies, func(copy *sidecar.StorageCopy) bool {
				return copy != nil && copy.SidecarId == sidecarId && may(copy)
			})
		}, func(ctx context.Context) (*SidecarResult, error) {
			return act(ctx, sidecarId)
		})
	})
}

// The notice was seen.
func (self *SidecarStorageCopiesViewController) DismissNotice() {
	self.dismissNotice()
}

// The page now.
func (self *SidecarStorageCopiesViewController) GetSnapshot() *SidecarStorageCopiesSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, for an app that holds version.
func (self *SidecarStorageCopiesViewController) GetSnapshotSince(version int64) *SidecarStorageCopiesSnapshot {
	state, nowVersion, _ := self.since(version)
	reading := state.reading
	if reading == nil {
		reading = &sidecar.StorageCopies{}
	}
	snapshot := &SidecarStorageCopiesSnapshot{
		Version:         nowVersion,
		Read:            state.read.snapshot(),
		Offered:         reading.Offered,
		HolderKindId:    reading.HolderKind,
		HolderName:      sidecarShownName(reading.HolderName),
		HolderThis:      reading.HolderThis,
		AwaySinceMillis: reading.AwaySinceMs,
		HolderRemoved:   reading.HolderRemoved,
		Rows:            NewSidecarStorageCopyRowList(),
		TakeOverId:      reading.TakeOver,
		DoneByteCount:   min(reading.Progress.DoneByteCount, reading.Progress.ByteCount),
		TotalByteCount:  reading.Progress.ByteCount,
		WaitsId:         reading.Progress.Waits,
		ActId:           state.actId,
		ActKey:          state.actKey,
		NoticeId:        state.noticeId,
		NoticeText:      state.noticeText,
	}
	copies := slices.DeleteFunc(slices.Clone(reading.Copies), func(copy *sidecar.StorageCopy) bool { return copy == nil })
	slices.SortStableFunc(copies, func(a *sidecar.StorageCopy, b *sidecar.StorageCopy) int {
		rank := func(copy *sidecar.StorageCopy) int {
			switch {
			case copy.State != sidecar.StorageCopyNone:
				return 0
			case copy.ThisDevice:
				return 1
			}
			return 2
		}
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.Name, b.Name), cmp.Compare(a.SidecarId.String(), b.SidecarId.String()))
	})
	for _, copy := range copies {
		row := &SidecarStorageCopyRow{
			Key: copy.SidecarId.String(), GroupId: SidecarStorageCopyGroupCopies, DeviceName: sidecarShownName(copy.Name), ThisDevice: copy.ThisDevice,
			KindId: copy.Kind, StateId: copy.State, DoneByteCount: min(copy.DoneByteCount, copy.ByteCount), TotalByteCount: copy.ByteCount,
			UnreadCount: copy.UnreadCount, CurrentAtMillis: copy.CurrentAtMs, CheckedAtMillis: copy.CheckedAtMs, HeardAtMillis: copy.HeardAtMs,
			CanRemove: copy.CanRemove,
		}
		switch {
		case copy.State == sidecar.StorageCopyNone:
			row.GroupId = SidecarStorageCopyGroupOther
			if !copy.CanAdd {
				// nothing to say of it
				continue
			}
			row.ActionId = SidecarStorageCopyActionAdd
		case copy.CanTakeOver:
			row.ActionId = SidecarStorageCopyActionTakeOver
		case copy.CanRemove:
			row.ActionId = SidecarStorageCopyActionRemove
		}
		if copy.CurrentAtMs != 0 && copy.State != sidecar.StorageCopyLeaving {
			snapshot.CopyCount += 1
		}
		if reading.TakeOverId != nil && *reading.TakeOverId == copy.SidecarId {
			snapshot.TakeOverName = row.DeviceName
		}
		snapshot.Rows.Add(row)
	}
	return snapshot
}
