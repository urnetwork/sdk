//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_unsaved_changes_view_controller.go -- the changes made on this device that
// the storage didn't take (sidecar's owner decision 1458), opened from the line in
// Storage that counts them (SidecarStorageSnapshot.UnsavedCount). A change made while
// the storage's device was away was accepted here, and later it can still be refused,
// or meet a newer version of the file. What was written then stays on this device,
// over restarts, until the person decides.
//
//   - Every change here was written on this device, so a row says "on this device"
//     and names no other.
//   - SaveCopy writes it as a new file. The row stays: saving a copy decides nothing.
//   - TryAgain never writes over a newer version. RetryBeside says that the file goes
//     beside it, under a name that says when and where it was written.
//   - Discard deletes it for good. The app asks once before it.
//   - Another window, or `ur storage unsaved`, can decide meanwhile: the row is gone
//     then, and nothing is said of it.

import (
	"context"
	"errors"
	"path"
	"time"

	"github.com/urnetwork/sidecar"
)

// What a change is of (SidecarUnsavedChangeRow.KindId). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// a file, written, or deleted where Removed
	SidecarUnsavedFile = "file"
	// a message to send
	SidecarUnsavedMail = "mail"
	// something left for somebody else, as a message or a file
	SidecarUnsavedDeposit = "deposit"
)

// Why it wasn't saved (SidecarUnsavedChangeRow.ReasonId). One that an app doesn't
// know reads as SidecarUnsavedRefused.
const (
	// the file has a newer version
	SidecarUnsavedNewerVersion = "newer_version"
	// an earlier change of the same file wasn't saved, and this one was made on it
	SidecarUnsavedEarlierChange = "earlier_change"
	// the person, or this device, may no longer write there
	SidecarUnsavedNoAccess = "no_access"
	// the place it was written to is gone
	SidecarUnsavedGone = "gone"
	// it was sent, and whether it arrived can't be told any more
	SidecarUnsavedUncertain = "uncertain"
	// its content can't be read on this device any more
	SidecarUnsavedContentLost = "content_lost"
	// the storage doesn't take it as it is
	SidecarUnsavedRefused = "refused"
)

// Why no copy can be saved, where the change has a content
// (SidecarUnsavedChangeRow.NoCopyId).
const (
	// opening a file of its folder is recorded, which needs the storage to have it
	SidecarUnsavedNoCopyRecorded = "recorded"
	// it is larger than a browser hands over at once
	SidecarUnsavedNoCopyTooLarge = "too_large"
)

// What a person does about one (SidecarUnsavedChangeRow.ActId and ErrorActId,
// SidecarUnsavedChangesNotice.ActId).
const (
	SidecarUnsavedActSave    = "save"
	SidecarUnsavedActRetry   = "retry"
	SidecarUnsavedActDiscard = "discard"
)

// A change that wasn't saved.
type SidecarUnsavedChangeRow struct {
	// names it for the acts; never shown
	ChangeId string `json:"change_id"`
	// a SidecarUnsaved* kind
	KindId string `json:"kind_id"`
	// the file, and where it lies; "" for a message and for what was left for
	// somebody else
	Name string `json:"name"`
	Path string `json:"path"`
	// the change deletes the file
	Removed   bool  `json:"removed"`
	ByteCount int64 `json:"byte_count"`
	// when it was written on this device, in ms since the epoch, and whether an
	// agent wrote it
	WrittenAtMillis int64 `json:"written_at_millis"`
	ByAgent         bool  `json:"by_agent"`
	// a SidecarUnsaved* reason
	ReasonId string `json:"reason_id"`
	// offer "Save a copy", or why there is none, a SidecarUnsavedNoCopy* value, ""
	// where nothing is to be said of it
	CanSave  bool   `json:"can_save"`
	NoCopyId string `json:"no_copy_id"`
	// offer "Try again": it goes beside the newer version, or it may arrive twice,
	// which the page says beside the button
	CanRetry       bool `json:"can_retry"`
	RetryBeside    bool `json:"retry_beside"`
	MayArriveTwice bool `json:"may_arrive_twice"`
	// the act under way, and the one that failed last, "" for none
	ActId      string `json:"act_id"`
	ErrorActId string `json:"error_act_id"`
}

type SidecarUnsavedChangeRowList struct {
	exportedList[*SidecarUnsavedChangeRow]
}

// What became of the last act, for the page to say once.
type SidecarUnsavedChangesNotice struct {
	// SidecarUnsavedActSave or SidecarUnsavedActRetry
	ActId string `json:"act_id"`
	// of a copy: where it is, for the app to show or to hand to its share sheet, and
	// on ur.io the name its page takes the file by, once, and what to call it
	SavedPath   string `json:"saved_path"`
	WrittenFile string `json:"written_file"`
	FileName    string `json:"file_name"`
	// of a try: the newer version stays, and this one goes beside it by the name
	// BesideName; it waits for the storage again; else it is saved
	Beside     bool   `json:"beside"`
	BesideName string `json:"beside_name"`
	Waits      bool   `json:"waits"`
}

// The page now. Immutable.
type SidecarUnsavedChangesSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the changes that still wait: how many, for which device, "" where it has no
	// name, and why, a SidecarStorageWaits* value
	WaitingCount int64  `json:"waiting_count"`
	HolderName   string `json:"holder_name"`
	WaitsId      string `json:"waits_id"`
	// the changes that weren't saved, the first written first
	Rows *SidecarUnsavedChangeRowList `json:"rows"`
	// nil for none
	Notice *SidecarUnsavedChangesNotice `json:"notice"`
}

type SidecarUnsavedChangesListener interface {
	UnsavedChangesChanged()
}

// The page as it was read. Immutable.
type sidecarUnsavedChangesReading struct {
	waitingCount int64
	holderName   string
	waitsId      string
	rows         []*SidecarUnsavedChangeRow
}

func (self *sidecarUnsavedChangesReading) row(changeId string) *SidecarUnsavedChangeRow {
	for _, row := range self.rows {
		if row.ChangeId == changeId {
			return row
		}
	}
	return nil
}

// How a copy or a try ended.
type sidecarUnsavedChangeEnd struct {
	path        string
	writtenFile string
	beside      bool
	waits       bool
}

// The change isn't listed any more: somebody decided about it elsewhere.
var errSidecarUnsavedAbsent = errors.New("the change isn't kept here any more")

// Where the changes are listed and decided about. Safe for concurrent use.
type sidecarUnsavedChangesSource interface {
	// calls changed when the list may have changed, until ctx ends
	follow(ctx context.Context, changed func())
	read(ctx context.Context) (*sidecarUnsavedChangesReading, error)
	// the three acts, once the person asked for them; errSidecarUnsavedAbsent for a
	// change that isn't listed any more
	save(ctx context.Context, changeId string, directory string) (*sidecarUnsavedChangeEnd, error)
	retry(ctx context.Context, changeId string) (*sidecarUnsavedChangeEnd, error)
	discard(ctx context.Context, changeId string) error
	// the view closed
	close()
}

// The snapshot's state. Immutable.
type sidecarUnsavedChangesState struct {
	read    sidecarRead
	reading sidecarUnsavedChangesReading
	// by the change's id
	actIds      map[string]string
	errorActIds map[string]string
	notice      *SidecarUnsavedChangesNotice
}

type SidecarUnsavedChangesViewController struct {
	*sidecarView[sidecarUnsavedChangesState]
	source sidecarUnsavedChangesSource

	// the goroutine's own
	reader *sidecarReader[sidecarUnsavedChangesState, *sidecarUnsavedChangesReading]
	acts   sidecarViewSends
}

func newSidecarUnsavedChangesViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarUnsavedChangesSource,
	settings *sidecarViewSettings,
) *SidecarUnsavedChangesViewController {
	self := &SidecarUnsavedChangesViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarUnsavedChangesState{}, sidecarViewHooks[sidecarUnsavedChangesState]{
		member: member,
		left: func(state *sidecarUnsavedChangesState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
	})
	self.reader = &sidecarReader[sidecarUnsavedChangesState, *sidecarUnsavedChangesReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarUnsavedChangesState) *sidecarRead { return &state.read },
		read:   source.read,
		set: func(state *sidecarUnsavedChangesState, answer *sidecarUnsavedChangesReading) bool {
			state.reading = *answer
			return len(answer.rows) == 0
		},
	}
	context.AfterFunc(self.ctx, source.close)
	return self
}

// Calls listener once for the changes of the snapshot that come together, until the
// answer closes.
func (self *SidecarUnsavedChangesViewController) AddListener(listener SidecarUnsavedChangesListener) Sub {
	return self.listen(listener.UnsavedChangesChanged)
}

func (self *SidecarUnsavedChangesViewController) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	self.reader.ask(false)
	go self.source.follow(ctx, func() {
		self.do(func() { self.reader.ask(false) })
	})
}

// Reads the list again: the person's Retry or pull.
func (self *SidecarUnsavedChangesViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// Saves the change's content as a new file in directory, beside whatever stands there.
// A phone's app gives a folder of its own and hands Notice.SavedPath to the share
// sheet. ur.io gives "", and its page takes Notice.WrittenFile.
func (self *SidecarUnsavedChangesViewController) SaveCopy(changeId string, directory string) {
	self.act(changeId, SidecarUnsavedActSave, func(row *SidecarUnsavedChangeRow) bool { return row.CanSave }, func(ctx context.Context) (*sidecarUnsavedChangeEnd, error) {
		return self.source.save(ctx, changeId, directory)
	})
}

// Tries the change again. It never writes over a newer version.
func (self *SidecarUnsavedChangesViewController) TryAgain(changeId string) {
	self.act(changeId, SidecarUnsavedActRetry, func(row *SidecarUnsavedChangeRow) bool { return row.CanRetry }, func(ctx context.Context) (*sidecarUnsavedChangeEnd, error) {
		return self.source.retry(ctx, changeId)
	})
}

// Deletes the change for good, once the person confirmed it in the app.
func (self *SidecarUnsavedChangesViewController) Discard(changeId string) {
	self.act(changeId, SidecarUnsavedActDiscard, func(row *SidecarUnsavedChangeRow) bool { return true }, func(ctx context.Context) (*sidecarUnsavedChangeEnd, error) {
		return nil, self.source.discard(ctx, changeId)
	})
}

// The notice was seen, and its file taken.
func (self *SidecarUnsavedChangesViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarUnsavedChangesState) { state.notice = nil })
	})
}

// Makes one act on a change that is shown, has the act and has none under way.
func (self *SidecarUnsavedChangesViewController) act(
	changeId string,
	actId string,
	can func(row *SidecarUnsavedChangeRow) bool,
	run func(ctx context.Context) (*sidecarUnsavedChangeEnd, error),
) {
	self.do(func() {
		state := self.current()
		row := state.reading.row(changeId)
		if row == nil || state.actIds[changeId] != "" || !can(row) {
			return
		}
		self.mark(changeId, actId, "")
		self.change(func(state *sidecarUnsavedChangesState) { state.notice = nil })
		sidecarViewSend(self.sidecarView, &self.acts, run, func(end *sidecarUnsavedChangeEnd, err error) {
			switch {
			case err != nil && !errors.Is(err, errSidecarUnsavedAbsent):
				self.mark(changeId, "", actId)
			default:
				self.mark(changeId, "", "")
			}
			if err == nil && end != nil {
				self.change(func(state *sidecarUnsavedChangesState) { state.notice = sidecarUnsavedNoticeOf(row, actId, end) })
			}
			if !self.stopped {
				self.reader.ask(false)
			}
		})
	})
}

func sidecarUnsavedNoticeOf(row *SidecarUnsavedChangeRow, actId string, end *sidecarUnsavedChangeEnd) *SidecarUnsavedChangesNotice {
	notice := &SidecarUnsavedChangesNotice{ActId: actId, Beside: end.beside, Waits: end.waits}
	switch {
	case actId == SidecarUnsavedActSave:
		notice.SavedPath, notice.WrittenFile, notice.FileName = end.path, end.writtenFile, row.Name
		if notice.FileName == "" {
			notice.FileName = "message.eml"
		}
	case end.beside:
		notice.BesideName = sidecarShownText(path.Base(end.path))
	}
	return notice
}

// Sets what is said of one change's acts.
func (self *SidecarUnsavedChangesViewController) mark(changeId string, actId string, errorActId string) {
	self.change(func(state *sidecarUnsavedChangesState) {
		state.actIds = sidecarUnsavedMarksWith(state.actIds, changeId, actId)
		state.errorActIds = sidecarUnsavedMarksWith(state.errorActIds, changeId, errorActId)
	})
}

// A copy of marks with one set, or taken out where it is "": a snapshot that is out
// keeps its own.
func sidecarUnsavedMarksWith(marks map[string]string, changeId string, mark string) map[string]string {
	next := map[string]string{}
	for other, held := range marks {
		if other != changeId {
			next[other] = held
		}
	}
	if mark != "" {
		next[changeId] = mark
	}
	return next
}

// GetSnapshot is what the page draws now.
func (self *SidecarUnsavedChangesViewController) GetSnapshot() *SidecarUnsavedChangesSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarUnsavedChangesSnapshot{
		Version: version, Read: state.read.snapshot(), Notice: state.notice,
		WaitingCount: state.reading.waitingCount, HolderName: state.reading.holderName, WaitsId: state.reading.waitsId,
		Rows: &SidecarUnsavedChangeRowList{exportedList: *newExportedList[*SidecarUnsavedChangeRow]()},
	}
	for _, read := range state.reading.rows {
		row := *read
		row.ActId, row.ErrorActId = state.actIds[row.ChangeId], state.errorActIds[row.ChangeId]
		snapshot.Rows.addAll(&row)
	}
	return snapshot
}

// The page's reading of the core's list. copyByteCount is the largest copy that can
// be handed over, 0 for any.
func sidecarUnsavedReadingOf(changes []*sidecar.EvsQueueKept, status *SidecarStorageStatus, copyByteCount int64) *sidecarUnsavedChangesReading {
	reading := newSidecarUnsavedReading(status)
	for _, change := range changes {
		reading.rows = append(reading.rows, newSidecarUnsavedChangeRow(&SidecarUnsavedChangeRow{
			ChangeId: change.QueueId.String(), KindId: string(change.Kind), Path: change.Path, Removed: change.Remove, ByteCount: change.ByteCount,
			WrittenAtMillis: change.MadeTime.UnixMilli(), ByAgent: change.AgentId != nil, ReasonId: string(change.Reason),
			CanSave: change.CanSave, CanRetry: change.CanRetry, RetryBeside: change.RetryBeside,
		}, change.SaveRecorded, copyByteCount))
	}
	return reading
}

func newSidecarUnsavedReading(status *SidecarStorageStatus) *sidecarUnsavedChangesReading {
	reading := &sidecarUnsavedChangesReading{}
	if status != nil {
		reading.waitingCount, reading.waitsId = max(0, int64(status.QueuedCount)), status.QueueWaitsId
		if !status.HolderThis {
			reading.holderName = sidecarShownName(status.Holder)
		}
	}
	return reading
}

// row with what follows from its fields, whichever way they came.
func newSidecarUnsavedChangeRow(row *SidecarUnsavedChangeRow, saveRecorded bool, copyByteCount int64) *SidecarUnsavedChangeRow {
	if row.Path != "" {
		row.Name, row.Path = sidecarShownText(path.Base(row.Path)), sidecarShownText(row.Path)
	}
	switch {
	case saveRecorded:
		row.CanSave, row.NoCopyId = false, SidecarUnsavedNoCopyRecorded
	case row.CanSave && 0 < copyByteCount && copyByteCount < row.ByteCount:
		row.CanSave, row.NoCopyId = false, SidecarUnsavedNoCopyTooLarge
	}
	row.MayArriveTwice = row.CanRetry && row.ReasonId == SidecarUnsavedUncertain
	return row
}
