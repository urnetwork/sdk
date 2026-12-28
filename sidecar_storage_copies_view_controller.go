//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_copies_view_controller.go -- "Full copies" (DESIGN-UI.md ST6; owner decision 1593): further devices that
// keep everything the network stores, so that nothing is gone with the device that holds the storage. The page lists the
// network's devices, says how far each copy is, adds one, takes one away, and has one take the holder's place once that is
// lost.
//
// A copy is never called current without saying since when. What a copy may not read it doesn't hold, and its row counts
// it. What it doesn't hold stays with the lost holder alone once it takes the holder's place, so nothing takes that place
// before the person was shown which repositories those are: TakeOverQuestion lists them, and ConfirmTakeOver names the
// question it answers.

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
	// "Copied until 14:05"
	SidecarStorageCopyCurrent = "current"
	// the same, "Copied until 14:05", for a copy that lacks what the holder's own disk didn't give (LeftOutCount)
	SidecarStorageCopyPartial = "partial"
	// "Catching up. Copied until 14:05"
	SidecarStorageCopyBehind = "behind"
	// "No room left on desk"
	SidecarStorageCopyFull = "full"
	// "Some of it doesn't read and is fetched again"
	SidecarStorageCopyDamaged = "damaged"
	// "Has changes that your network's storage doesn't have, so it stays as it is"
	SidecarStorageCopyAhead = "ahead"
	// "Being deleted on desk"
	SidecarStorageCopyLeaving = "leaving"
	// "Has your storage from before it moved": no copy. It takes the holder's place by the same question where the storage
	// was moving and its new place is lost
	SidecarStorageCopyLeft = "left"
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
	// "Delete this copy", which the app confirms first: this device's own, which has changes that the storage doesn't
	SidecarStorageCopyActionDelete = "delete"
	// "Use this copy": AskTakeOver, whose question the page shows
	SidecarStorageCopyActionTakeOver = "take_over"
	// "Remove nas": RemoveLost, no row's
	SidecarStorageCopyActionRemoveLost = "remove_lost"
	// ConfirmHolderLost, no row's: signs OtherHolder's device out and has the copy take the place again
	SidecarStorageCopyActionHolderLost = "holder_lost"
)

// How taking the holder's place goes (SidecarStorageCopiesSnapshot.TakeOverId).
const (
	SidecarStorageTakeOverNone    = ""
	SidecarStorageTakeOverRunning = "running"
	// the storage is there now, and TakeOverOldName is still in the network: RemoveLost, with the person's key
	SidecarStorageTakeOverWaits = "waits"
	SidecarStorageTakeOverDone  = "done"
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
	// not 0: "Part of your storage can't be read any more where it was kept, so it's missing here.", whatever StateId is
	LeftOutCount int64 `json:"left_out_count"`
	// what it holds is as of then, 0 before the first pass, and when it was last checked whole
	CurrentAtMillis int64 `json:"current_at_millis"`
	CheckedAtMillis int64 `json:"checked_at_millis"`
	// "Last heard 3 days ago", 0 for never
	HeardAtMillis int64 `json:"heard_at_millis"`
	// a SidecarStorageCopyAction* value
	ActionId string `json:"action_id"`
	// beside "Use this copy" and "Delete this copy", which go first
	CanRemove bool `json:"can_remove"`
}

type SidecarStorageCopyRowList struct {
	exportedList[*SidecarStorageCopyRow]
}

func NewSidecarStorageCopyRowList() *SidecarStorageCopyRowList {
	return &SidecarStorageCopyRowList{exportedList: *newExportedList[*SidecarStorageCopyRow]()}
}

// How many missing repositories the question names. The rest is counted.
const sidecarStorageTakeOverNameCount = 50

// What isn't in a copy that is to take the holder's place. It stays with the lost holder: "What was saved only on nas after
// that isn't in the copy and stays on nas." All of it stands on the page before the person can say yes. Immutable.
type SidecarStorageTakeOverQuestion struct {
	// ConfirmTakeOver names it: another copy, time or list of what is missing is another question
	QuestionVersion int64 `json:"question_version"`
	// the row's Key, the copy's device, and the one that is lost
	Key        string `json:"key"`
	DeviceName string `json:"device_name"`
	OldName    string `json:"old_name"`
	// "The copy is from 14:05.", 0: "The copy isn't finished."
	CurrentAtMillis int64 `json:"current_at_millis"`
	// false: "Checking what this copy is missing", with nothing to confirm
	MissingKnown bool `json:"missing_known"`
	// the repositories that aren't in the copy: how many, their names, and how many have none here
	MissingCount int64       `json:"missing_count"`
	MissingNames *StringList `json:"missing_names"`
	MoreCount    int64       `json:"more_count"`
	// the row's: the same sentence
	LeftOutCount int64 `json:"left_out_count"`
	CanConfirm   bool  `json:"can_confirm"`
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
	// "vault may only be locked, with everything on it.", under it: no row can take its place until the person said that it
	// is gone
	HolderLocked bool `json:"holder_locked"`

	Rows *SidecarStorageCopyRowList `json:"rows"`
	// the copies that got to their end as of some time, whose rows say what they lack. 0: "Your files are on one device only."
	CopyCount int64 `json:"copy_count"`

	// open since AskTakeOver, nil for none. It closes by itself once the holder is heard again
	TakeOverQuestion *SidecarStorageTakeOverQuestion `json:"take_over_question"`
	// open after a yes to it that URnetwork's servers refused, nil for none (sidecar_storage_other_holder.go)
	OtherHolder *SidecarStorageOtherHolder `json:"other_holder"`

	// a SidecarStorageTakeOver* value, with the device's name and how far it is
	TakeOverId   string `json:"take_over_id"`
	TakeOverName string `json:"take_over_name"`
	// within waits, the lost device's name
	TakeOverOldName string `json:"take_over_old_name"`
	// a SidecarSignOutHint* value: what the lost device's removal does to its app. It stands in the question, under what
	// the device loses, and within waits beside RemoveLost
	SignOutHintId  string `json:"sign_out_hint_id"`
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
	deleteCopy(ctx context.Context, sidecarId sidecar.Id) (*SidecarResult, error)
	// missingMark is that of the question the person said yes to
	takeOver(ctx context.Context, sidecarId sidecar.Id, missingMark string) (*SidecarResult, error)
	// signs the device out that our servers refused a yes by
	holderLost(ctx context.Context, sidecarId sidecar.Id) (*SidecarResult, error)
}

type SidecarStorageCopiesViewController struct {
	*sidecarStorageAskedPage[sidecar.StorageCopies]
	source sidecarStorageCopiesSource

	// the goroutine's own: the last yes to a copy on this page, nil for none, which goes again after ConfirmHolderLost
	lastYes func(ctx context.Context) (*SidecarResult, error)
}

func newSidecarStorageCopiesViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarStorageCopiesSource,
	settings *sidecarViewSettings,
) *SidecarStorageCopiesViewController {
	self := &SidecarStorageCopiesViewController{
		sidecarStorageAskedPage: newSidecarStorageAskedPage(ownerCtx, member, sidecarStorageAskedSource[sidecar.StorageCopies](source), settings, sidecarStorageCopiesLooksAfter, sidecarStorageCopiesShownOf),
		source:                  source,
	}
	self.forgot = func() { self.lastYes = nil }
	return self
}

func sidecarStorageCopiesLooksAfter(reading *sidecar.StorageCopies) time.Duration {
	if reading.TakeOver == sidecar.StorageTakeOverRunning {
		return sidecarStorageAskedRunningInterval
	}
	for _, copy := range reading.Copies {
		if copy == nil {
			continue
		}
		switch copy.State {
		case sidecar.StorageCopyNone, sidecar.StorageCopyCurrent, sidecar.StorageCopyPartial, sidecar.StorageCopyLeft:
		default:
			return sidecarStorageAskedWaitingInterval
		}
	}
	if reading.TakeOver == sidecar.StorageTakeOverWaits {
		return sidecarStorageAskedWaitingInterval
	}
	return 0
}

// The question of the row asked: another mark, or none known, is another question, and so is another word on what the lost
// device's app loses. "" once that copy can't take over.
func sidecarStorageCopiesShownOf(reading *sidecar.StorageCopies, asked string) string {
	copy := sidecarStorageCopyToTakeOver(reading, asked)
	switch {
	case copy == nil:
		return ""
	case !sidecarStorageCopyMissingKnown(copy):
		return asked + " ?"
	}
	return asked + " " + copy.MissingMark + " " + reading.OldSignOut
}

// The copy of the row key, where it can take the holder's place, else nil.
func sidecarStorageCopyToTakeOver(reading *sidecar.StorageCopies, key string) *sidecar.StorageCopy {
	if key == "" || reading == nil {
		return nil
	}
	for _, copy := range reading.Copies {
		if copy != nil && copy.SidecarId.String() == key && copy.CanTakeOver {
			return copy
		}
	}
	return nil
}

func sidecarStorageCopyMissingKnown(copy *sidecar.StorageCopy) bool {
	return copy.MissingKnown && copy.MissingMark != ""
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

// This device's copy is deleted, though it has changes that the network's storage doesn't. The app confirms it first.
func (self *SidecarStorageCopiesViewController) Delete(key string) {
	self.row(key, SidecarStorageCopyActionDelete, func(copy *sidecar.StorageCopy) bool { return copy.CanDelete }, self.source.deleteCopy)
}

// Opens the question whether the copy of the row takes the lost holder's place: TakeOverQuestion, with what isn't in it.
func (self *SidecarStorageCopiesViewController) AskTakeOver(key string) {
	self.do(func() {
		state := self.current()
		if state.actId != "" || state.read.failed || sidecarStorageCopyToTakeOver(state.reading, key) == nil {
			return
		}
		self.askAbout(key)
	})
}

// The person's yes to the question of questionVersion: its device holds the network's storage from now on, in place of the lost
// one, which can't come back into it. Nothing happens where the page has another question by now, which is then on it.
func (self *SidecarStorageCopiesViewController) ConfirmTakeOver(questionVersion int64) {
	self.do(func() {
		state := self.current()
		copy := sidecarStorageCopyToTakeOver(state.reading, state.asked)
		if copy == nil || state.shown == "" || state.shownVersion != questionVersion || !sidecarStorageCopyMissingKnown(copy) {
			return
		}
		sidecarId, missingMark := copy.SidecarId, copy.MissingMark
		yes := func(ctx context.Context) (*SidecarResult, error) {
			return self.source.takeOver(ctx, sidecarId, missingMark)
		}
		if self.act(SidecarStorageCopyActionTakeOver, state.asked, func(reading *sidecar.StorageCopies) bool { return true }, yes) {
			self.lastYes = yes
			self.change(func(state *sidecarStorageAskedState[sidecar.StorageCopies]) { state.kept = "" })
			self.askAbout("")
		}
	})
}

// The person's word that OtherHolder's device is lost too: it is signed out for good, and the copy that they said yes to on
// this page takes the storage's place then. Nothing happens where the page asks about another device by now.
func (self *SidecarStorageCopiesViewController) ConfirmHolderLost(key string) {
	self.do(func() {
		holderId, err := sidecar.ParseId(key)
		if err != nil || self.current().kept == key {
			return
		}
		yes := self.lastYes
		self.act(SidecarStorageCopyActionHolderLost, "", func(reading *sidecar.StorageCopies) bool {
			return reading.OtherHolderId != nil && *reading.OtherHolderId == holderId
		}, func(ctx context.Context) (*SidecarResult, error) {
			result, err := self.source.holderLost(ctx, holderId)
			if err != nil || result == nil || !result.Ok || yes == nil {
				return result, err
			}
			return yes(ctx)
		})
	})
}

// The person still has OtherHolder's device: nothing changes.
func (self *SidecarStorageCopiesViewController) CancelHolderLost() {
	self.do(func() {
		self.change(func(state *sidecarStorageAskedState[sidecar.StorageCopies]) {
			state.kept = sidecarStorageOtherHolderOf(state.reading).Key
		})
		self.lastYes = nil
	})
}

// Removes the lost device from the network, once the copy took its place: what the person said yes to, with their key.
func (self *SidecarStorageCopiesViewController) RemoveLost() {
	self.do(func() {
		reading := self.current().reading
		if reading == nil || reading.TakeOverId == nil {
			return
		}
		sidecarId := *reading.TakeOverId
		self.act(SidecarStorageCopyActionRemoveLost, "", func(reading *sidecar.StorageCopies) bool {
			return reading.TakeOver == sidecar.StorageTakeOverWaits && reading.TakeOverId != nil && *reading.TakeOverId == sidecarId
		}, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.takeOver(ctx, sidecarId, "")
		})
	})
}

// The person's no.
func (self *SidecarStorageCopiesViewController) CancelTakeOver() {
	self.do(func() { self.askAbout("") })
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
		HolderLocked:    reading.HolderLocked,
		Rows:            NewSidecarStorageCopyRowList(),
		TakeOverId:      reading.TakeOver,
		TakeOverOldName: sidecarShownName(reading.TakeOverOldName),
		SignOutHintId:   reading.OldSignOut,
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
			UnreadCount: copy.UnreadCount, LeftOutCount: copy.HolderUnreadCount, CurrentAtMillis: copy.CurrentAtMs, CheckedAtMillis: copy.CheckedAtMs, HeardAtMillis: copy.HeardAtMs,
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
		case copy.CanDelete:
			row.ActionId = SidecarStorageCopyActionDelete
		case copy.CanRemove:
			row.ActionId = SidecarStorageCopyActionRemove
		}
		if copy.CurrentAtMs != 0 && copy.State != sidecar.StorageCopyLeaving && copy.State != sidecar.StorageCopyAhead && copy.State != sidecar.StorageCopyLeft {
			snapshot.CopyCount += 1
		}
		if reading.TakeOverId != nil && *reading.TakeOverId == copy.SidecarId {
			snapshot.TakeOverName = row.DeviceName
		}
		snapshot.Rows.Add(row)
	}
	if reading.TakeOverId != nil && reading.HolderId != nil && *reading.TakeOverId == *reading.HolderId {
		snapshot.TakeOverName = snapshot.HolderName
	}
	snapshot.OtherHolder = sidecarStorageOtherHolderOf(state.reading).shown(state.kept)
	snapshot.TakeOverQuestion = sidecarStorageTakeOverQuestionOf(state, snapshot.HolderName)
	return snapshot
}

func sidecarStorageTakeOverQuestionOf(state *sidecarStorageAskedState[sidecar.StorageCopies], oldName string) *SidecarStorageTakeOverQuestion {
	copy := sidecarStorageCopyToTakeOver(state.reading, state.asked)
	if copy == nil || state.shown == "" {
		return nil
	}
	question := &SidecarStorageTakeOverQuestion{
		QuestionVersion: state.shownVersion,
		Key:             state.asked,
		DeviceName:      sidecarShownName(copy.Name),
		OldName:         oldName,
		CurrentAtMillis: copy.CurrentAtMs,
		LeftOutCount:    copy.HolderUnreadCount,
		MissingKnown:    sidecarStorageCopyMissingKnown(copy),
		MissingNames:    NewStringList(),
	}
	if !question.MissingKnown {
		return question
	}
	names := slices.Clone(copy.MissingNames)
	slices.Sort(names)
	for _, name := range names {
		if shown := sidecarShownName(name); shown != "" && question.MissingNames.Len() < sidecarStorageTakeOverNameCount {
			question.MissingNames.Add(shown)
		}
	}
	// never fewer than are named, or than it says it may not read
	question.MissingCount = max(copy.MissingCount, copy.UnreadCount, int64(len(copy.MissingNames)))
	question.MoreCount = question.MissingCount - int64(question.MissingNames.Len())
	question.CanConfirm = state.actId == "" && !state.read.failed
	return question
}
