//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_bring_back_view_controller.go -- "Bring files back" (DESIGN-UI.md ST5, ST16, ST21; owner decision 1593):
// an export or a takeout comes back into the storage in use, whole or in chosen parts. Nothing that is there is
// overwritten: what is missing comes in under its own name, and what differs comes in beside what is there. It works
// wherever the storage is.
//
// A device that has no storage in use yet restores an export instead (SidecarStorageRestoreViewController), and this page
// says so (SidecarStorageBringBackRestore).
//
// An export of another storage opens with the 12 words it was made under. They come as one text of Open, a code is made of
// them at once, and they are kept nowhere. What was picked and what is chosen belong to the core: a page that opens again
// shows them, and a bringing that was cut goes on.

import (
	"context"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarStorageBringBackViewListener interface {
	StorageBringBackViewChanged()
}

// Where it stands (SidecarStorageBringBackSnapshot.StateId).
const (
	// a folder or file may be picked
	SidecarStorageBringBackPick = "pick"
	// it is read and checked, with DoneByteCount of TotalByteCount
	SidecarStorageBringBackChecking = "checking"
	// the 12 words open it
	SidecarStorageBringBackWords = "words"
	// the words were right, and the old storage lets this device in at AdmitsAtMillis
	SidecarStorageBringBackLetIn = "let_in"
	// it is compared with what is in the storage
	SidecarStorageBringBackComparing = "comparing"
	// Rows are chosen
	SidecarStorageBringBackChoose   = "choose"
	SidecarStorageBringBackBringing = "bringing"
	SidecarStorageBringBackDone     = "done"
	// another move of this device's storage isn't done: Account > Storage shows it
	SidecarStorageBringBackBusy = "busy"
	// this device has no storage in use: the page of "Restore from an export" is the way
	SidecarStorageBringBackRestore = "restore"
)

// What was picked (SourceKindId).
const (
	SidecarStorageBringBackExport  = "export"
	SidecarStorageBringBackTakeout = "takeout"
)

// How a row stands against the storage (SidecarStorageBringBackRow.StateId), in the order the rows stand.
const (
	// "Not in your storage"
	SidecarStorageBringBackMissing = "missing"
	// "3 files differ": they come in beside what is there
	SidecarStorageBringBackDiffers = "differs"
	// "Deleted for good since": it comes back only where the person ticks it
	SidecarStorageBringBackErased = "erased"
	// "Already there"
	SidecarStorageBringBackSame = "same"
	// "Can't be opened by you"
	SidecarStorageBringBackClosed = "closed"
)

var sidecarStorageBringBackOrder = []string{
	SidecarStorageBringBackMissing, SidecarStorageBringBackDiffers, SidecarStorageBringBackErased, SidecarStorageBringBackSame,
	SidecarStorageBringBackClosed,
}

// Why the last step did nothing (ErrorId).
const (
	SidecarStorageBringBackErrorNone = ""
	// "This is no export or takeout, or files are missing."
	SidecarStorageBringBackErrorFiles = "files"
	// "The folder can't be read."
	SidecarStorageBringBackErrorFolder = "folder"
	// "This is another network's."
	SidecarStorageBringBackErrorNetwork = "network"
	// "These words don't open it."
	SidecarStorageBringBackErrorWords = "words"
	// "This device has no room for it."
	SidecarStorageBringBackErrorRoom = "room"
	// "The storage has no room for it."
	SidecarStorageBringBackErrorRoomThere = "room_there"
	// "Your network's rules don't allow it."
	SidecarStorageBringBackErrorRules = "rules"
	SidecarStorageBringBackErrorRetry = "retry"
)

// What was asked (ActId).
const (
	SidecarStorageBringBackActNone   = ""
	SidecarStorageBringBackActCheck  = "check"
	SidecarStorageBringBackActOpen   = "open"
	SidecarStorageBringBackActChoose = "choose"
	SidecarStorageBringBackActBring  = "bring"
	SidecarStorageBringBackActCancel = "cancel"
	SidecarStorageBringBackActGiveUp = "give_up"
	SidecarStorageBringBackActDone   = "done"
)

// One repository, mailbox or other part of what was picked. Immutable.
type SidecarStorageBringBackRow struct {
	Key string `json:"key"`
	// a SidecarStorageBrought* value
	KindId string `json:"kind_id"`
	Name   string `json:"name"`
	// a SidecarStorageBringBack state of a row
	StateId string `json:"state_id"`
	// what would come in, or came: files, messages or entries, and their size
	Count     int64 `json:"count"`
	ByteCount int64 `json:"byte_count"`
	// "comes in as notes (export 20 Nov)", "" where it keeps its name
	AsName    string `json:"as_name"`
	Chosen    bool   `json:"chosen"`
	CanChoose bool   `json:"can_choose"`
	// while it is brought in, and once it is
	DoneByteCount int64 `json:"done_byte_count"`
	Done          bool  `json:"done"`
	// a SidecarStorageStays* value, "" where nothing kept it out
	StayedId string `json:"stayed_id"`
}

type SidecarStorageBringBackRowList struct {
	exportedList[*SidecarStorageBringBackRow]
}

func NewSidecarStorageBringBackRowList() *SidecarStorageBringBackRowList {
	return &SidecarStorageBringBackRowList{exportedList: *newExportedList[*SidecarStorageBringBackRow]()}
}

// The page as it is now.
type SidecarStorageBringBackSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// a SidecarStorageBringBack* value
	StateId string `json:"state_id"`
	// a SidecarStorageBringBackExport or -Takeout, when it was made, and on which device, "" for not known
	SourceKindId string `json:"source_kind_id"`
	MadeAtMillis int64  `json:"made_at_millis"`
	DeviceName   string `json:"device_name"`
	// things in it that this app doesn't know, since a newer one made it: they stay out
	UnknownCount int64 `json:"unknown_count"`
	// not 0: "Part of your storage can't be read any more where it was kept, so it's missing here."
	LeftOutCount int64 `json:"left_out_count"`
	// from when the 12 words open it, while StateId is let_in
	AdmitsAtMillis int64 `json:"admits_at_millis"`

	Rows *SidecarStorageBringBackRowList `json:"rows"`
	// the rows that are chosen, and what comes in with them. "Bring 3 back (1.2 GB)"
	ChosenCount     int64 `json:"chosen_count"`
	ChosenByteCount int64 `json:"chosen_byte_count"`
	// every row that can be chosen is, so one press clears them all
	AllChosen bool `json:"all_chosen"`
	// what is free where the storage is, -1 for not known, and whether the choice fits
	FreeByteCount int64 `json:"free_byte_count"`
	HasRoom       bool  `json:"has_room"`

	// what the buttons may do
	CanPick bool `json:"can_pick"`
	// "Use the copy on this device": it has changes that the storage doesn't have (CheckCopy)
	CanPickCopy bool `json:"can_pick_copy"`
	CanOpen     bool `json:"can_open"`
	CanBring    bool `json:"can_bring"`
	CanCancel   bool `json:"can_cancel"`
	// a bringing that stopped, or a checked file, is let go of: what came in already stays
	CanGiveUp bool `json:"can_give_up"`
	CanDone   bool `json:"can_done"`

	DoneByteCount  int64  `json:"done_byte_count"`
	TotalByteCount int64  `json:"total_byte_count"`
	WaitsId        string `json:"waits_id"`
	// the device that holds the network's storage, which a wait names, "" for our servers
	HolderName string `json:"holder_name"`

	// a SidecarStorageBringBackAct* value and the row it is for
	ActId  string `json:"act_id"`
	ActKey string `json:"act_key"`
	// a SidecarStorageBringBackError* value
	ErrorId    string `json:"error_id"`
	NoticeId   string `json:"notice_id"`
	NoticeText string `json:"notice_text"`
	// the picked folder is still read: the app keeps its access to it
	HoldsFolder bool `json:"holds_folder"`
}

// Where the controller reads and acts. Safe for concurrent use.
type sidecarStorageBringBackSource interface {
	sidecarStorageAskedSource[sidecar.StorageBringBackPage]
	// begins the check of what the person picked, and answers once it began
	check(ctx context.Context, file string) (*SidecarResult, error)
	// the same with this device's own full copy
	checkCopy(ctx context.Context) (*SidecarResult, error)
	// opens it with the person's words, and erases them
	open(ctx context.Context, code *sidecar.RecoveryCode) (*SidecarResult, error)
	// chooses the rows of keys, or lets them go
	choose(ctx context.Context, keys []string, on bool) (*SidecarResult, error)
	bring(ctx context.Context) (*SidecarResult, error)
	cancel(ctx context.Context) (*SidecarResult, error)
	giveUp(ctx context.Context) (*SidecarResult, error)
	// the person has read the end
	seen(ctx context.Context) (*SidecarResult, error)
}

type SidecarStorageBringBackViewController struct {
	*sidecarStorageAskedPage[sidecar.StorageBringBackPage]
	source sidecarStorageBringBackSource
}

func newSidecarStorageBringBackViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarStorageBringBackSource,
	settings *sidecarViewSettings,
) *SidecarStorageBringBackViewController {
	return &SidecarStorageBringBackViewController{
		sidecarStorageAskedPage: newSidecarStorageAskedPage(ownerCtx, member, sidecarStorageAskedSource[sidecar.StorageBringBackPage](source), settings, sidecarStorageBringBackLooksAfter, nil),
		source:                  source,
	}
}

func sidecarStorageBringBackLooksAfter(reading *sidecar.StorageBringBackPage) time.Duration {
	switch reading.Stage {
	case sidecar.StorageBringBackChecking, sidecar.StorageBringBackComparing, sidecar.StorageBringBackBringing:
		return sidecarStorageAskedRunningInterval
	case sidecar.StorageBringBackLetIn, sidecar.StorageBringBackBusy:
		return sidecarStorageAskedWaitingInterval
	}
	return 0
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarStorageBringBackViewController) AddListener(listener SidecarStorageBringBackViewListener) Sub {
	return self.listen(listener.StorageBringBackViewChanged)
}

// Asks again: the person's Retry or pull.
func (self *SidecarStorageBringBackViewController) Refresh() {
	self.do(func() { self.ask(true) })
}

// Checks what the person picked, by the name the app's folder seam or the page's Worker gave it. Another check replaces it.
// Nothing is written.
func (self *SidecarStorageBringBackViewController) Check(file string) {
	self.do(func() {
		if file == "" {
			return
		}
		self.act(SidecarStorageBringBackActCheck, "", sidecarStorageBringBackPicks, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.check(ctx, file)
		})
	})
}

// Checks this device's own full copy in place of picked files. All that follows is as with an export, and the copy stays.
func (self *SidecarStorageBringBackViewController) CheckCopy() {
	self.do(func() {
		self.act(SidecarStorageBringBackActCheck, "", sidecarStorageBringBackPicksCopy, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.checkCopy(ctx)
		})
	})
}

func sidecarStorageBringBackPicksCopy(reading *sidecar.StorageBringBackPage) bool {
	return reading.CanPickCopy && sidecarStorageBringBackPicks(reading)
}

func sidecarStorageBringBackPicks(reading *sidecar.StorageBringBackPage) bool {
	switch reading.Stage {
	case sidecar.StorageBringBackPick, sidecar.StorageBringBackChecking, sidecar.StorageBringBackWords, sidecar.StorageBringBackChoose,
		sidecar.StorageBringBackDone:
		return true
	}
	return false
}

// Opens it with the 12 words. False at once where words is no recovery code, and nothing begins.
func (self *SidecarStorageBringBackViewController) Open(words string) bool {
	code, err := sidecar.ParseRecoveryCode(words)
	if err != nil {
		return false
	}
	self.do(func() {
		began := self.act(SidecarStorageBringBackActOpen, "", func(reading *sidecar.StorageBringBackPage) bool {
			return reading.Stage == sidecar.StorageBringBackWords
		}, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.open(ctx, code)
		})
		if !began {
			code.Erase()
		}
	})
	return true
}

// Ticks a row, or clears it.
func (self *SidecarStorageBringBackViewController) Choose(key string, on bool) {
	self.choose(key, on, func(part *sidecar.StorageBringBackPart) bool { return part.Key == key })
}

// Ticks every row that is missing or differs, or clears all. One that was erased is ticked by itself alone.
func (self *SidecarStorageBringBackViewController) ChooseAll(on bool) {
	self.choose("", on, func(part *sidecar.StorageBringBackPart) bool {
		return !on || part.State != sidecar.StorageBringBackErased
	})
}

func (self *SidecarStorageBringBackViewController) choose(key string, on bool, takes func(part *sidecar.StorageBringBackPart) bool) {
	self.do(func() {
		keys := []string{}
		if reading := self.current().reading; reading != nil {
			for _, part := range reading.Parts {
				if part != nil && part.CanChoose && part.Chosen != on && takes(part) {
					keys = append(keys, part.Key)
				}
			}
		}
		if len(keys) == 0 {
			return
		}
		self.act(SidecarStorageBringBackActChoose, key, func(reading *sidecar.StorageBringBackPage) bool {
			return reading.Stage == sidecar.StorageBringBackChoose
		}, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.choose(ctx, keys, on)
		})
	})
}

// Brings the chosen rows in.
func (self *SidecarStorageBringBackViewController) Bring() {
	self.do(func() {
		self.act(SidecarStorageBringBackActBring, "", sidecarStorageBringBackBrings, self.source.bring)
	})
}

func sidecarStorageBringBackBrings(reading *sidecar.StorageBringBackPage) bool {
	return reading.Stage == sidecar.StorageBringBackChoose && sidecarStorageBringBackFits(reading) &&
		slices.ContainsFunc(reading.Parts, func(part *sidecar.StorageBringBackPart) bool { return part != nil && part.Chosen })
}

func sidecarStorageBringBackFits(reading *sidecar.StorageBringBackPage) bool {
	return reading.FreeByteCount < 0 || reading.NeedByteCount <= reading.FreeByteCount
}

// Ends the check, or stops the bringing: what came in stays, and Bring goes on.
func (self *SidecarStorageBringBackViewController) Cancel() {
	self.do(func() {
		self.act(SidecarStorageBringBackActCancel, "", sidecarStorageBringBackCancels, self.source.cancel)
	})
}

func sidecarStorageBringBackCancels(reading *sidecar.StorageBringBackPage) bool {
	switch reading.Stage {
	case sidecar.StorageBringBackChecking, sidecar.StorageBringBackComparing, sidecar.StorageBringBackBringing:
		return true
	}
	return false
}

// Lets go of what was picked. What came in stays, and the picked files aren't touched.
func (self *SidecarStorageBringBackViewController) GiveUp() {
	self.do(func() {
		self.act(SidecarStorageBringBackActGiveUp, "", sidecarStorageBringBackGivesUp, self.source.giveUp)
	})
}

func sidecarStorageBringBackGivesUp(reading *sidecar.StorageBringBackPage) bool {
	switch reading.Stage {
	case sidecar.StorageBringBackWords, sidecar.StorageBringBackLetIn, sidecar.StorageBringBackChoose:
		return true
	}
	return false
}

// The person has read that it is done.
func (self *SidecarStorageBringBackViewController) Done() {
	self.do(func() {
		self.act(SidecarStorageBringBackActDone, "", func(reading *sidecar.StorageBringBackPage) bool {
			return reading.Stage == sidecar.StorageBringBackDone
		}, self.source.seen)
	})
}

// The notice was seen.
func (self *SidecarStorageBringBackViewController) DismissNotice() {
	self.dismissNotice()
}

// The page now.
func (self *SidecarStorageBringBackViewController) GetSnapshot() *SidecarStorageBringBackSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, for an app that holds version.
func (self *SidecarStorageBringBackViewController) GetSnapshotSince(version int64) *SidecarStorageBringBackSnapshot {
	state, nowVersion, _ := self.since(version)
	reading := state.reading
	if reading == nil {
		reading = &sidecar.StorageBringBackPage{FreeByteCount: -1}
	}
	mayAct := state.reading != nil && state.actId == "" && !state.read.failed
	snapshot := &SidecarStorageBringBackSnapshot{
		Version:        nowVersion,
		Read:           state.read.snapshot(),
		StateId:        string(reading.Stage),
		SourceKindId:   reading.SourceKind,
		MadeAtMillis:   reading.MadeAtMs,
		DeviceName:     sidecarShownName(reading.DeviceName),
		UnknownCount:   reading.UnknownCount,
		LeftOutCount:   reading.LeftOutCount,
		AdmitsAtMillis: reading.AdmitsAtMs,
		Rows:           NewSidecarStorageBringBackRowList(),
		FreeByteCount:  reading.FreeByteCount,
		HasRoom:        sidecarStorageBringBackFits(reading),

		CanPick:     mayAct && sidecarStorageBringBackPicks(reading),
		CanPickCopy: mayAct && sidecarStorageBringBackPicksCopy(reading),
		CanOpen:     mayAct && reading.Stage == sidecar.StorageBringBackWords,
		CanBring:    mayAct && sidecarStorageBringBackBrings(reading),
		CanCancel:   mayAct && sidecarStorageBringBackCancels(reading),
		CanGiveUp:   mayAct && sidecarStorageBringBackGivesUp(reading),
		CanDone:     mayAct && reading.Stage == sidecar.StorageBringBackDone,

		DoneByteCount:  min(reading.Progress.DoneByteCount, reading.Progress.ByteCount),
		TotalByteCount: reading.Progress.ByteCount,
		WaitsId:        reading.Progress.Waits,
		HolderName:     sidecarShownName(reading.HolderName),
		ActId:          state.actId,
		ActKey:         state.actKey,
		ErrorId:        reading.Error,
		NoticeId:       state.noticeId,
		NoticeText:     state.noticeText,
	}
	switch reading.Stage {
	case sidecar.StorageBringBackPick, sidecar.StorageBringBackDone, sidecar.StorageBringBackBusy, "":
		snapshot.HoldsFolder = state.actId == SidecarStorageBringBackActCheck
	default:
		snapshot.HoldsFolder = true
	}
	canChoose, chosen := 0, 0
	for _, part := range sidecarStorageBringBackPartsInOrder(reading.Parts) {
		snapshot.Rows.Add(&SidecarStorageBringBackRow{
			Key: part.Key, KindId: part.Kind, Name: sidecarShownName(part.Name), StateId: part.State, Count: part.Count, ByteCount: part.ByteCount,
			AsName: sidecarShownName(part.As), Chosen: part.Chosen, CanChoose: part.CanChoose && reading.Stage == sidecar.StorageBringBackChoose,
			DoneByteCount: part.DoneByteCount, Done: part.Done, StayedId: part.Stayed,
		})
		if part.CanChoose && part.State != sidecar.StorageBringBackErased {
			canChoose += 1
			if part.Chosen {
				chosen += 1
			}
		}
		if part.Chosen {
			snapshot.ChosenCount += 1
			snapshot.ChosenByteCount += part.ByteCount
		}
	}
	snapshot.AllChosen = 0 < canChoose && chosen == canChoose
	return snapshot
}

// The rows as they stand: by state, then by kind, the largest first.
func sidecarStorageBringBackPartsInOrder(parts []*sidecar.StorageBringBackPart) []*sidecar.StorageBringBackPart {
	ordered := slices.DeleteFunc(slices.Clone(parts), func(part *sidecar.StorageBringBackPart) bool { return part == nil })
	slices.SortStableFunc(ordered, func(a *sidecar.StorageBringBackPart, b *sidecar.StorageBringBackPart) int {
		if order := slices.Index(sidecarStorageBringBackOrder, a.State) - slices.Index(sidecarStorageBringBackOrder, b.State); order != 0 {
			return order
		}
		if order := slices.Index(sidecarStorageBroughtOrder, a.Kind) - slices.Index(sidecarStorageBroughtOrder, b.Kind); order != 0 {
			return order
		}
		switch {
		case a.ByteCount != b.ByteCount && a.ByteCount < b.ByteCount:
			return 1
		case a.ByteCount != b.ByteCount:
			return -1
		}
		return 0
	})
	return ordered
}
