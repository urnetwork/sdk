//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_conflicts_view_controller.go -- Account > Storage > Changes that aren't in the storage
// (sidecar_storage_conflicts.go has what is drawn).
//
//	rows      each file, message and deposit once, with why and its versions, read again as their count changes
//	compare   the text of both where it is short and this app has the core in itself; else SaveVersions writes both as
//	          files, which the app opens or shares
//	settle    the person's choice for one file, by the versions that they were shown: the VersionKey of an older row does
//	          nothing. It is sent once, and an answer that was lost is told as unsure
//
// Nothing is chosen for the person, and never several files at once.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"unicode/utf8"

	"github.com/urnetwork/sidecar"
)

// The choice was made already, here or on another screen: the row goes with the next read.
const sidecarStorageConflictSettled = "settled"

// A version that is longer than the page shows.
var errSidecarStorageConflictLong = errors.New("storage conflicts: the version is too long to show")

// The tunables of the page.
type sidecarStorageConflictsSettings struct {
	View *sidecarViewSettings
	// The longest version that is shown as text.
	TextByteCount int64
}

func defaultSidecarStorageConflictsSettings() *sidecarStorageConflictsSettings {
	return &sidecarStorageConflictsSettings{View: defaultSidecarViewSettings(), TextByteCount: 256 * 1024}
}

// Why nothing was done.
type sidecarStorageConflictRefusal struct {
	// a SidecarStorageConflictError* value, or sidecarStorageConflictSettled
	id string
}

func (self *sidecarStorageConflictRefusal) Error() string {
	return "storage conflicts: " + self.id
}

// A file as the core has it.
type sidecarStorageConflictFound struct {
	queueId sidecar.Id
	// a SidecarStorageConflictKind* value, and the path of a file
	kind   string
	path   string
	reason string
	// the SidecarStorageConflictTake* values that there are now
	takes     []string
	madeMs    int64
	byteCount int64
	removed   bool
	byAgent   bool
	// this device's version can be written as a file
	readable bool
	// nil where it can't be read now, and for a change that was refused
	theirs        *sidecarStorageConflictTheirs
	holderOffline bool
}

type sidecarStorageConflictTheirs struct {
	version     uint64
	removed     bool
	atMs        int64
	deviceName  string
	versionless bool
}

// What a choice did.
type sidecarStorageConflictTaken struct {
	// the file that was written, "" for none
	path  string
	waits bool
}

// Where the files are. Safe for concurrent use. settle is the person's own act, which they confirmed on the screen.
type sidecarStorageConflictsSource interface {
	// calls changed when the count may have changed, until ctx ends
	follow(ctx context.Context, changed func())
	// how many files there are, false while that isn't known
	count() (int64, bool)
	conflicts(ctx context.Context) ([]*sidecarStorageConflictFound, error)
	// errSidecarStorageConflictLong for one past maxByteCount
	content(ctx context.Context, queueId sidecar.Id, side string, version uint64, maxByteCount int64) ([]byte, error)
	settle(ctx context.Context, queueId sidecar.Id, take string, version *uint64) (*sidecarStorageConflictTaken, error)
	// each version there is as a file: in directory, or on ur.io's page where its page takes it
	save(ctx context.Context, queueId sidecar.Id, directory string) ([]*sidecarStorageConflictFile, error)
	// the view closed
	close()
}

// A version that was written as a file, and the name to show it by.
type sidecarStorageConflictFile struct {
	path string
	name string
}

// A version's text: under way, shown, or why not.
type sidecarStorageConflictText struct {
	stateId string
	text    string
}

// What the person does with one file. Immutable: a change is another value.
type sidecarStorageConflictActs struct {
	// of these versions, else none of it is shown
	versionKey string
	mine       sidecarStorageConflictText
	theirs     sidecarStorageConflictText
	saved      []*sidecarStorageConflictFile
	saving     bool
	takingId   string
	errorId    string
}

type sidecarStorageConflictsState struct {
	read  sidecarRead
	found []*sidecarStorageConflictFound
	// by the file's key; replaced, never changed
	acts map[string]sidecarStorageConflictActs
	done *SidecarStorageConflictDone
	// how often a save of the file failed, by its key; replaced, never changed
	failedSaves map[string]int
}

// What a choice about found names: the versions that were shown, and no save of them that failed since, so that nobody
// deletes what they believe to be saved.
func (self *sidecarStorageConflictsState) versionKey(found *sidecarStorageConflictFound) string {
	key := found.versionKey()
	if failedCount := self.failedSaves[found.queueId.String()]; 0 < failedCount {
		key = fmt.Sprintf("%s s%d", key, failedCount)
	}
	return key
}

// The page's controller. Safe for concurrent use.
type SidecarStorageConflictsViewController struct {
	*sidecarView[sidecarStorageConflictsState]
	source   sidecarStorageConflictsSource
	settings *sidecarStorageConflictsSettings
	told     sidecarViewFold

	// the rest is the view's goroutine's
	rows      sidecarReader[sidecarStorageConflictsState, []*sidecarStorageConflictFound]
	texts     sidecarViewAsks
	sends     sidecarViewSends
	readCount int64
}

func newSidecarStorageConflictsViewController(
	ownerCtx context.Context,
	source sidecarStorageConflictsSource,
	member sidecarViewMember,
	settings *sidecarStorageConflictsSettings,
) *SidecarStorageConflictsViewController {
	self := &SidecarStorageConflictsViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarStorageConflictsState{}, sidecarViewHooks[sidecarStorageConflictsState]{
		member: member,
		left: func(state *sidecarStorageConflictsState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: self.start,
		stop: func() {
			self.rows.drop()
			self.texts.drop()
			if self.sidecarView.ctx.Err() != nil {
				self.source.close()
			}
		},
		forget: func(state *sidecarStorageConflictsState) {
			// what files say isn't kept for a screen that nobody sees
			acts := map[string]sidecarStorageConflictActs{}
			for key, act := range state.acts {
				if act.takingId != "" || act.saving {
					act.mine, act.theirs = sidecarStorageConflictText{}, sidecarStorageConflictText{}
					acts[key] = act
				}
			}
			state.acts = acts
			if state.read.hidden != "" {
				state.found, state.done, state.acts, state.failedSaves = nil, nil, nil, nil
			}
		},
	})
	self.rows = sidecarReader[sidecarStorageConflictsState, []*sidecarStorageConflictFound]{
		view:   self.sidecarView,
		readOf: func(state *sidecarStorageConflictsState) *sidecarRead { return &state.read },
		read:   source.conflicts,
		set: func(state *sidecarStorageConflictsState, found []*sidecarStorageConflictFound) bool {
			state.found = found
			state.keepActs()
			return len(found) == 0
		},
	}
	return self
}

func (self *SidecarStorageConflictsViewController) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	self.readCount, _ = self.source.count()
	self.rows.ask(false)
	go self.source.follow(ctx, func() {
		self.told.do(self.do, func() {
			// the storage tells of much else, and each read of the list asks the storage's device
			if count, known := self.source.count(); known && count != self.readCount {
				self.readCount = count
				self.rows.ask(false)
			}
		})
	})
}

// Calls listener once for the changes of the snapshot that come together, until the answer closes.
func (self *SidecarStorageConflictsViewController) AddListener(listener SidecarStorageConflictsListener) Sub {
	return self.listen(listener.StorageConflictsChanged)
}

// Reads the files again: the person's Retry or pull.
func (self *SidecarStorageConflictsViewController) Refresh() {
	self.do(func() { self.rows.ask(true) })
}

// Reads what both versions of a file say, by its Key, where that is a short text. An app over the daemon can't
// (SidecarStorageConflictTextOther): SaveVersions writes them as files.
func (self *SidecarStorageConflictsViewController) CompareConflict(key string) {
	self.do(func() {
		found := self.current().conflict(key)
		if found == nil {
			return
		}
		reading := func(there bool) sidecarStorageConflictText {
			if !there {
				return sidecarStorageConflictText{}
			}
			return sidecarStorageConflictText{stateId: SidecarStorageConflictTextReading}
		}
		readsMine, readsTheirs := found.readable, found.theirs != nil && !found.theirs.gone()
		self.setActs(found, func(acts *sidecarStorageConflictActs) {
			acts.mine, acts.theirs = reading(readsMine), reading(readsTheirs)
		})
		sidecarViewAsk(self.sidecarView, &self.texts, func(ctx context.Context) ([2]sidecarStorageConflictText, error) {
			texts := [2]sidecarStorageConflictText{}
			if readsMine {
				texts[0] = self.text(ctx, found, SidecarStorageConflictTakeMine, 0)
			}
			if readsTheirs {
				texts[1] = self.text(ctx, found, SidecarStorageConflictTakeTheirs, found.theirs.version)
			}
			return texts, nil
		}, func(texts [2]sidecarStorageConflictText, err error) {
			if err != nil {
				if readsMine {
					texts[0].stateId = SidecarStorageConflictTextFailed
				}
				if readsTheirs {
					texts[1].stateId = SidecarStorageConflictTextFailed
				}
			}
			self.setActs(found, func(acts *sidecarStorageConflictActs) { acts.mine, acts.theirs = texts[0], texts[1] })
		})
	})
}

func (self *SidecarStorageConflictsViewController) text(ctx context.Context, found *sidecarStorageConflictFound, side string, version uint64) sidecarStorageConflictText {
	content, err := self.source.content(ctx, found.queueId, side, version, self.settings.TextByteCount)
	switch {
	case errors.Is(err, errSidecarStorageConflictLong), errors.Is(err, errSidecarViewUnavailable):
		return sidecarStorageConflictText{stateId: SidecarStorageConflictTextOther}
	case err != nil:
		return sidecarStorageConflictText{stateId: SidecarStorageConflictTextFailed}
	case !utf8.Valid(content) || bytes.IndexByte(content, 0) != -1:
		return sidecarStorageConflictText{stateId: SidecarStorageConflictTextOther}
	}
	return sidecarStorageConflictText{stateId: SidecarStorageConflictTextShown, text: sidecarShownText(string(content))}
}

// Writes both versions of a file into directory, a folder of this device that is there, by its Key. Nothing changes in the
// storage, and no file is replaced. The paths are in SavedPaths. ur.io's page has no folder: it gives "", and takes each path
// with fileTake.
func (self *SidecarStorageConflictsViewController) SaveVersions(key string, directory string) {
	self.do(func() {
		state := self.current()
		found := state.conflict(key)
		if found == nil || !found.saves() || state.acts[key].saving || state.acts[key].takingId != "" {
			return
		}
		self.setActs(found, func(acts *sidecarStorageConflictActs) {
			acts.saving, acts.saved, acts.errorId = true, nil, SidecarStorageConflictErrorNone
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) ([]*sidecarStorageConflictFile, error) {
			return self.source.save(ctx, found.queueId, directory)
		}, func(saved []*sidecarStorageConflictFile, err error) {
			self.setActs(found, func(acts *sidecarStorageConflictActs) {
				// a file more or less changes nothing, so a lost answer is no more than that
				acts.saving, acts.saved, acts.errorId = false, saved, sidecarStorageConflictErrorOf(err, SidecarStorageConflictErrorFailed)
			})
			if err != nil {
				self.change(func(state *sidecarStorageConflictsState) {
					failedSaves := maps.Clone(state.failedSaves)
					if failedSaves == nil {
						failedSaves = map[string]int{}
					}
					failedSaves[key] += 1
					state.failedSaves = failedSaves
				})
				self.rows.ask(false)
			}
		})
	})
}

// Takes a version of a file for good, a SidecarStorageConflictTake* value: what the person confirmed for the versions of
// versionKey, as they were shown. It does nothing for a row that has changed since, for what the row doesn't offer, while the
// versions are being saved as files, and, with the VersionKey from before it, after a save that failed.
func (self *SidecarStorageConflictsViewController) SettleConflict(key string, versionKey string, takeId string) {
	self.do(func() {
		state := self.current()
		found := state.conflict(key)
		if found == nil || state.versionKey(found) != versionKey || !found.offers(takeId) ||
			state.acts[key].takingId != "" || state.acts[key].saving {
			return
		}
		var version *uint64
		if found.theirs != nil && takeId != SidecarStorageConflictTakeDelete && takeId != SidecarStorageConflictTakeAgain {
			shown := found.theirs.version
			version = &shown
		}
		self.setActs(found, func(acts *sidecarStorageConflictActs) {
			acts.takingId, acts.errorId = takeId, SidecarStorageConflictErrorNone
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarStorageConflictTaken, error) {
			return self.source.settle(ctx, found.queueId, takeId, version)
		}, func(taken *sidecarStorageConflictTaken, err error) {
			errorId := sidecarStorageConflictErrorOf(err, SidecarStorageConflictErrorUnsure)
			self.change(func(state *sidecarStorageConflictsState) {
				if err == nil && taken != nil {
					state.done = &SidecarStorageConflictDone{Name: found.name(), TakenId: takeId, Waits: taken.waits}
					if takeId == SidecarStorageConflictTakeBoth && taken.path != "" {
						state.done.CopyName = path.Base(taken.path)
					}
				}
				if err == nil || errorId == sidecarStorageConflictSettled {
					state.found = slices.DeleteFunc(slices.Clone(state.found), func(other *sidecarStorageConflictFound) bool { return other.queueId == found.queueId })
					state.keepActs()
				}
			})
			self.setActs(found, func(acts *sidecarStorageConflictActs) { acts.takingId, acts.errorId = "", errorId })
			self.rows.ask(false)
		})
	})
}

func (self *SidecarStorageConflictsViewController) ClearConflictDone() {
	self.do(func() {
		self.change(func(state *sidecarStorageConflictsState) { state.done = nil })
	})
}

// Changes what the person does with found, unless it is gone.
func (self *SidecarStorageConflictsViewController) setActs(found *sidecarStorageConflictFound, set func(acts *sidecarStorageConflictActs)) {
	key := found.queueId.String()
	self.change(func(state *sidecarStorageConflictsState) {
		now := state.conflict(key)
		if now == nil {
			return
		}
		acts := state.acts[key]
		set(&acts)
		// what was read of an older version isn't shown beside a newer one
		if acts.versionKey = now.versionKey(); acts.versionKey != found.versionKey() {
			acts.mine, acts.theirs, acts.saved = sidecarStorageConflictText{}, sidecarStorageConflictText{}, nil
		}
		next := maps.Clone(state.acts)
		if next == nil {
			next = map[string]sidecarStorageConflictActs{}
		}
		next[key] = acts
		state.acts = next
	})
}

// What err says to the person, lost for one that is no refusal.
func sidecarStorageConflictErrorOf(err error, lost string) string {
	var refusal *sidecarStorageConflictRefusal
	switch {
	case err == nil:
		return SidecarStorageConflictErrorNone
	case errors.As(err, &refusal):
		return refusal.id
	case errors.Is(err, errSidecarViewLeft), errors.Is(err, errSidecarViewUnavailable):
		// nothing was sent
		return SidecarStorageConflictErrorFailed
	}
	return lost
}

// Whether the storage has nothing of the file any more.
func (self *sidecarStorageConflictTheirs) gone() bool {
	return self.removed || self.version == 0
}

// The versions that the person sees, for a choice about them.
func (self *sidecarStorageConflictFound) versionKey() string {
	if self.theirs == nil {
		return self.reason
	}
	return fmt.Sprintf("%s v%d", self.reason, self.theirs.version)
}

// See SettleConflict. The core says what there is; nothing is written over a version that nobody saw.
func (self *sidecarStorageConflictFound) offers(takeId string) bool {
	return slices.Contains(self.takes, takeId) && (takeId != SidecarStorageConflictTakeMine || self.theirs != nil)
}

// Whether there is a version to write as a file.
func (self *sidecarStorageConflictFound) saves() bool {
	return self.readable || self.theirs != nil && !self.theirs.gone()
}

// The file's name, "" for what is no file.
func (self *sidecarStorageConflictFound) name() string {
	if self.path == "" {
		return ""
	}
	return path.Base(self.path)
}

// What the change is of, as the page knows it. A newer core may have others, without a path as all but a file.
func (self *sidecarStorageConflictFound) kindId() string {
	switch {
	case self.kind == SidecarStorageConflictKindDeposit, self.kind == SidecarStorageConflictKindMail:
		return self.kind
	case self.path == "":
		return SidecarStorageConflictKindMail
	}
	return SidecarStorageConflictKindFile
}

// The core's reason as the page knows it. A newer core may have others.
func sidecarStorageConflictReasonOf(reason string) string {
	switch reason {
	case SidecarStorageConflictReasonChanged, SidecarStorageConflictReasonNotAllowed, SidecarStorageConflictReasonRepositoryGone,
		SidecarStorageConflictReasonNoRoom, SidecarStorageConflictReasonNotStorable, SidecarStorageConflictReasonFailed,
		SidecarStorageConflictReasonUncertain, SidecarStorageConflictReasonContentLost:
		return reason
	}
	return SidecarStorageConflictReasonRefused
}

func (self *sidecarStorageConflictsState) conflict(key string) *sidecarStorageConflictFound {
	at := slices.IndexFunc(self.found, func(found *sidecarStorageConflictFound) bool { return found.queueId.String() == key })
	if at < 0 {
		return nil
	}
	return self.found[at]
}

// Drops what was done with files that are gone, and what was shown of versions that are. For the state's change.
func (self *sidecarStorageConflictsState) keepActs() {
	acts := map[string]sidecarStorageConflictActs{}
	for key, act := range self.acts {
		found := self.conflict(key)
		if found == nil {
			continue
		}
		if act.versionKey != found.versionKey() {
			act = sidecarStorageConflictActs{versionKey: found.versionKey(), takingId: act.takingId, saving: act.saving, errorId: act.errorId}
		}
		acts[key] = act
	}
	self.acts = acts
}

// The page as it is now.
func (self *SidecarStorageConflictsViewController) GetSnapshot() *SidecarStorageConflictsSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarStorageConflictsSnapshot{Version: version, Read: state.read.snapshot(), Rows: NewSidecarStorageConflictList()}
	for _, found := range state.found {
		row := found.row(state.acts[found.queueId.String()])
		row.VersionKey = state.versionKey(found)
		snapshot.Rows.Add(row)
	}
	if state.done != nil {
		done := *state.done
		snapshot.Done = &done
	}
	return snapshot
}

func (self *sidecarStorageConflictFound) row(acts sidecarStorageConflictActs) *SidecarStorageConflict {
	row := &SidecarStorageConflict{
		Key: self.queueId.String(), KindId: self.kindId(), Name: self.name(), TheirsOffline: self.theirs == nil && self.holderOffline,
		ReasonId: sidecarStorageConflictReasonOf(self.reason), CanTakeMine: self.offers(SidecarStorageConflictTakeMine),
		CanTakeTheirs: self.offers(SidecarStorageConflictTakeTheirs), CanTakeBoth: self.offers(SidecarStorageConflictTakeBoth),
		CanTakeAgain: self.offers(SidecarStorageConflictTakeAgain), CanDelete: self.offers(SidecarStorageConflictTakeDelete), CanSave: self.saves(),
		TakingId: acts.takingId, Saving: acts.saving, ErrorId: acts.errorId, SavedPaths: NewStringList(), SavedNames: NewStringList(),
		Mine: &SidecarStorageConflictVersion{
			Here: true, AtMillis: self.madeMs, ByteCount: self.byteCount, Removed: self.removed, ByAgent: self.byAgent,
			TextStateId: acts.mine.stateId, Text: acts.mine.text,
		},
	}
	for _, file := range acts.saved {
		row.SavedPaths.Add(file.path)
		row.SavedNames.Add(file.name)
	}
	if folder := path.Dir(self.path); self.path != "" && folder != "." {
		row.FolderPath = folder
	}
	row.Choices = self.choices()
	if row.ErrorId == sidecarStorageConflictSettled {
		row.ErrorId = SidecarStorageConflictErrorNone
	}
	if theirs := self.theirs; theirs != nil {
		row.KeepsNoOldVersions = theirs.versionless
		row.Theirs = &SidecarStorageConflictVersion{
			DeviceName: sidecarShownName(theirs.deviceName), AtMillis: theirs.atMs, Removed: theirs.gone(),
			TextStateId: acts.theirs.stateId, Text: acts.theirs.text,
		}
	}
	return row
}
