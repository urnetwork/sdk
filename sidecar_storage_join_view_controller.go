//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_join_view_controller.go -- "Bring this device's files in" (DESIGN-UI.md ST7; owner decision 1593): this
// device has a storage of its own, and its network has one on another device, an enclave or our servers. One page and one
// yes: the person compares a number, sees what comes along, and everything follows by itself, over restarts too. Nothing
// here or there is overwritten. Two things of one name are both kept, and the page names both.
//
// The page opens from Account > Storage while SidecarStorageSnapshot.JoinStateId isn't "", and by itself while
// SidecarShellSnapshot.OpensStorageJoin. "They don't match" and "Not now" join
// nothing.

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/urnetwork/sidecar"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarStorageJoinViewListener interface {
	StorageJoinViewChanged()
}

// Where the join stands (SidecarStorageJoinSnapshot.StateId).
const (
	// nothing to bring anywhere: the page closes
	SidecarStorageJoinNone = ""
	// "Your network's storage is on nas, which isn't online."
	SidecarStorageJoinAway = "away"
	// "Reading your network's storage..."
	SidecarStorageJoinLooking = "looking"
	// NumberText is compared, and what comes along is listed below it
	SidecarStorageJoinCompare = "compare"
	// the same without a number: the devices know each other
	SidecarStorageJoinAsk = "ask"
	// "Now let this device in on nas." NumberText stays, to be compared there
	SidecarStorageJoinLetIn = "let_in"
	// everything follows: a bar with DoneByteCount of TotalByteCount, or what it waits for
	SidecarStorageJoinBringing = "bringing"
	// "Everything is in your network's storage.", with the names that changed. Only where nothing stayed
	SidecarStorageJoinDone = "done"
	// "The rest is in your network's storage.": something stayed on this device, and Stays lists it
	SidecarStorageJoinDoneSome = "done_some"
	// "This device keeps its own storage.", with AskAgain
	SidecarStorageJoinDeclined = "declined"
)

// What holds the network's storage (HolderKindId).
const (
	SidecarStorageHolderDevice  = "device"
	SidecarStorageHolderEnclave = "enclave"
	SidecarStorageHolderHosted  = "hosted"
)

// What was asked of the join (ActId).
const (
	SidecarStorageJoinActNone     = ""
	SidecarStorageJoinActAnswer   = "answer"
	SidecarStorageJoinActAskAgain = "ask_again"
	SidecarStorageJoinActReaders  = "readers"
	SidecarStorageJoinActDone     = "done"
	SidecarStorageJoinActBring    = "bring"
)

// The page as it is now.
type SidecarStorageJoinSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// a SidecarStorageJoin* value
	StateId string `json:"state_id"`
	// where the network's storage is: a SidecarStorageHolder* value, and the device's or enclave's name, "" for ours
	HolderKindId string `json:"holder_kind_id"`
	HolderName   string `json:"holder_name"`
	// 60 digits in three lines, "" for nothing to compare. Answer names NumberVersion
	NumberText    string `json:"number_text"`
	NumberVersion int64  `json:"number_version"`
	// "They match" and "They don't match", or "Bring them in" and "Not now" where there is no number
	CanAnswer bool `json:"can_answer"`

	// what this device holds of its own, and how much it is
	Parts     *SidecarStorageBroughtPartList `json:"parts"`
	ByteCount int64                          `json:"byte_count"`
	// what is called otherwise there. Before the yes: "will be", after it: "is"
	Names *SidecarStorageBroughtNameList `json:"names"`
	// each waits for AllowReaders or LeaveOut
	Readers *SidecarStorageReaderRowList `json:"readers"`
	// what stays on this device. BringStayed tries a row's again while its CanBring
	Stays *SidecarStorageStayedRowList `json:"stays"`

	// while it comes over, and what it waits for, a SidecarStorageBringWaits* value
	DoneByteCount  int64  `json:"done_byte_count"`
	TotalByteCount int64  `json:"total_byte_count"`
	WaitsId        string `json:"waits_id"`
	DoneAtMillis   int64  `json:"done_at_millis"`

	// a SidecarStorageJoinAct* value, and the row of Readers or Stays it is for
	ActId  string `json:"act_id"`
	ActKey string `json:"act_key"`
	// a SidecarStorageNotice* value, and the core's words
	NoticeId   string `json:"notice_id"`
	NoticeText string `json:"notice_text"`
}

// Where the controller reads and acts. Safe for concurrent use.
type sidecarStorageJoinSource interface {
	sidecarStorageAskedSource[sidecar.StorageJoinPage]
	// the person's answer to the storage of that holder. The app's presence prompt can wait
	answer(ctx context.Context, answer *sidecar.StorageJoinAnswer) (*SidecarResult, error)
	// the question that was answered with no is asked anew
	askAgain(ctx context.Context) (*SidecarResult, error)
	// who may read a repository there, or that it stays here
	readers(ctx context.Context, reader *sidecar.StorageBroughtReader, allow bool) (*SidecarResult, error)
	// the person has read the end
	seen(ctx context.Context) (*SidecarResult, error)
	// what stayed is tried again
	bring(ctx context.Context, repoId *sidecar.Id) (*SidecarResult, error)
}

type SidecarStorageJoinViewController struct {
	*sidecarStorageAskedPage[sidecar.StorageJoinPage]
	source sidecarStorageJoinSource
	// Done was taken: this page closes, also where something stayed, which the next page shows
	closed atomic.Bool
}

func newSidecarStorageJoinViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarStorageJoinSource,
	settings *sidecarViewSettings,
) *SidecarStorageJoinViewController {
	return &SidecarStorageJoinViewController{
		sidecarStorageAskedPage: newSidecarStorageAskedPage(ownerCtx, member, sidecarStorageAskedSource[sidecar.StorageJoinPage](source), settings, sidecarStorageJoinLooksAfter, sidecarStorageJoinShownOf),
		source:                  source,
	}
}

func sidecarStorageJoinLooksAfter(reading *sidecar.StorageJoinPage) time.Duration {
	switch reading.Stage {
	case sidecar.StorageJoinPageBringing, sidecar.StorageJoinPageLooking:
		return sidecarStorageAskedRunningInterval
	case sidecar.StorageJoinPageAway, sidecar.StorageJoinPageLetIn:
		return sidecarStorageAskedWaitingInterval
	}
	return 0
}

// The storage and the number that an answer is for: another of either is another question.
func sidecarStorageJoinShownOf(reading *sidecar.StorageJoinPage, asked string) string {
	switch reading.Stage {
	case sidecar.StorageJoinPageCompare, sidecar.StorageJoinPageAsk, sidecar.StorageJoinPageLetIn:
	default:
		return ""
	}
	holder := reading.HolderKind
	if reading.HolderId != nil {
		holder = reading.HolderId.String()
	}
	return holder + " " + reading.Number
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarStorageJoinViewController) AddListener(listener SidecarStorageJoinViewListener) Sub {
	return self.listen(listener.StorageJoinViewChanged)
}

// Asks again: the person's Retry or pull.
func (self *SidecarStorageJoinViewController) Refresh() {
	self.do(func() { self.ask(true) })
}

// The person's answer to what the page showed as numberVersion: that the numbers match, or without a number that the files
// are to come along. A no joins nothing.
func (self *SidecarStorageJoinViewController) Answer(numberVersion int64, yes bool) {
	self.do(func() {
		state := self.current()
		if state.reading == nil || state.shownVersion != numberVersion || state.shown == "" || !sidecarStorageJoinAnswers(state.reading) {
			return
		}
		answer := &sidecar.StorageJoinAnswer{HolderId: state.reading.HolderId, Number: state.reading.Number, Yes: yes}
		self.act(SidecarStorageJoinActAnswer, "", sidecarStorageJoinAnswers, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.answer(ctx, answer)
		})
	})
}

// The state of a join at stage, for the page and the row of Account > Storage: done only where everything came along, which the
// core works out once for both.
func sidecarStorageJoinStateOf(stage string, someStays bool) string {
	if stage == SidecarStorageJoinDone && someStays {
		return SidecarStorageJoinDoneSome
	}
	return stage
}

func sidecarStorageJoinAnswers(reading *sidecar.StorageJoinPage) bool {
	return reading.Stage == sidecar.StorageJoinPageAsk || reading.Stage == sidecar.StorageJoinPageCompare && sidecarStorageJoinNumber(reading) != ""
}

func sidecarStorageJoinNumber(reading *sidecar.StorageJoinPage) string {
	switch reading.Stage {
	case sidecar.StorageJoinPageCompare, sidecar.StorageJoinPageLetIn:
		return sidecarPairingNumberText(reading.Number)
	}
	return ""
}

// Asks the question again that was answered with no.
func (self *SidecarStorageJoinViewController) AskAgain() {
	self.do(func() {
		self.act(SidecarStorageJoinActAskAgain, "", func(reading *sidecar.StorageJoinPage) bool {
			return reading.Stage == sidecar.StorageJoinPageDeclined
		}, self.source.askAgain)
	})
}

// The people of the row of Readers may read it there, and it comes along.
func (self *SidecarStorageJoinViewController) AllowReaders(key string) {
	self.answerReaders(key, true)
}

// The row of Readers stays on this device.
func (self *SidecarStorageJoinViewController) LeaveOut(key string) {
	self.answerReaders(key, false)
}

func (self *SidecarStorageJoinViewController) answerReaders(key string, allow bool) {
	self.do(func() {
		var shown *sidecar.StorageBroughtReader
		self.act(SidecarStorageJoinActReaders, key, func(reading *sidecar.StorageJoinPage) bool {
			for _, reader := range reading.Readers {
				if reader != nil && sidecarStorageReaderKey(reader) == key {
					shown = reader
				}
			}
			return shown != nil
		}, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.readers(ctx, shown, allow)
		})
	})
}

// What stayed is tried again, the row of Stays with that key: who could read it there is asked anew.
func (self *SidecarStorageJoinViewController) BringStayed(key string) {
	self.do(func() {
		var repoId *sidecar.Id
		self.act(SidecarStorageJoinActBring, key, func(reading *sidecar.StorageJoinPage) bool {
			for _, stayed := range reading.Stays {
				if reading.Stage == sidecar.StorageJoinPageDone && stayed != nil && stayed.RepoId != nil && stayed.RepoId.String() == key {
					repoId = stayed.RepoId
				}
			}
			return repoId != nil
		}, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.bring(ctx, repoId)
		})
	})
}

// The person has read that it is done, and the page closes. Account > Storage says no more of it, unless something stayed.
func (self *SidecarStorageJoinViewController) Done() {
	self.do(func() {
		self.act(SidecarStorageJoinActDone, "", func(reading *sidecar.StorageJoinPage) bool {
			return reading.Stage == sidecar.StorageJoinPageDone
		}, func(ctx context.Context) (*SidecarResult, error) {
			result, err := self.source.seen(ctx)
			if err == nil && result != nil && result.Ok {
				self.closed.Store(true)
			}
			return result, err
		})
	})
}

// The notice was seen.
func (self *SidecarStorageJoinViewController) DismissNotice() {
	self.dismissNotice()
}

// The page now.
func (self *SidecarStorageJoinViewController) GetSnapshot() *SidecarStorageJoinSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, for an app that holds version.
func (self *SidecarStorageJoinViewController) GetSnapshotSince(version int64) *SidecarStorageJoinSnapshot {
	state, nowVersion, _ := self.since(version)
	reading := state.reading
	if reading == nil || self.closed.Load() {
		reading = &sidecar.StorageJoinPage{}
	}
	return &SidecarStorageJoinSnapshot{
		Version:       nowVersion,
		Read:          state.read.snapshot(),
		StateId:       sidecarStorageJoinStateOf(string(reading.Stage), reading.SomeStays),
		HolderKindId:  reading.HolderKind,
		HolderName:    sidecarShownName(reading.HolderName),
		NumberText:    sidecarStorageJoinNumber(reading),
		NumberVersion: state.shownVersion,
		CanAnswer:     state.actId == "" && !state.read.failed && state.shown != "" && sidecarStorageJoinAnswers(reading),

		Parts:     sidecarStorageBroughtPartsOf(reading.Parts),
		ByteCount: reading.ByteCount,
		Names:     sidecarStorageBroughtNamesOf(reading.Names),
		Readers:   sidecarStorageReadersOf(reading.Readers),
		Stays:     sidecarStorageStayedOf(reading.Stays, reading.Stage == sidecar.StorageJoinPageDone),

		DoneByteCount:  min(reading.Progress.DoneByteCount, reading.Progress.ByteCount),
		TotalByteCount: reading.Progress.ByteCount,
		WaitsId:        reading.Progress.Waits,
		DoneAtMillis:   reading.DoneAtMs,

		ActId:      state.actId,
		ActKey:     state.actKey,
		NoticeId:   state.noticeId,
		NoticeText: state.noticeText,
	}
}
