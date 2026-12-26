//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_unsent_changes_view_controller.go -- the files that were changed here while the device with the network's storage was
// away, and that didn't get there (DESIGN.md §11.11's queue row; DESIGN-UI.md T45; owner decision 1466): the file changed there
// too, or the storage refused the change for good. What was written is on this device alone until the person decides.
//
//   - A row has why, the versions there are, and the choices there are now, in the order to show them, with what each is called
//     and what it's asked with. An app draws these and no others.
//   - Preview shows one version's text, where the app runs the core itself. SaveTo writes the versions there are as files into a
//     folder, whatever they hold, and changes nothing; ur.io's page has no folder: SaveFile gives it one version.
//   - Take is the person's choice, made after their yes where the choice has an AskId. It names the row's Shown, so it is never
//     made on a version that they haven't seen: where the file moved on since, nothing is done and the row says so.
//   - Nothing here is logged, and no agent gets at any of it.

import (
	"context"
	"errors"
	"io"
	"maps"
	"path"
	"slices"
	"strconv"
	"unicode/utf8"
)

// Why a change didn't get into the storage (SidecarUnsentChange.ReasonId). Keep these untyped so gomobile exports them on every
// app platform.
const (
	// the file changed there too
	SidecarUnsentReasonChanged = "changed"
	// the person may not write there any more
	SidecarUnsentReasonNotAllowed = "not_allowed"
	// the repository was deleted, or isn't shared with them any more
	SidecarUnsentReasonRepositoryGone = "repository_gone"
	SidecarUnsentReasonNoRoom         = "no_room"
	// the storage can't hold a file with this name in this place
	SidecarUnsentReasonNotStorable = "not_storable"
	// it couldn't be sent, after several tries
	SidecarUnsentReasonFailed = "failed"
	// any other
	SidecarUnsentReasonRefused = "refused"
)

// What Take does with the two versions (SidecarUnsentChoice.TakeId). Keep these untyped so gomobile exports them on every app
// platform.
const (
	// this device's version is written over the other
	SidecarUnsentTakeMine = "mine"
	// this device's version is deleted
	SidecarUnsentTakeTheirs = "theirs"
	// this device's version is written beside the other, as a copy
	SidecarUnsentTakeBoth = "both"
	// a refused change is deleted
	SidecarUnsentTakeDelete = "delete"
)

// What a choice is called (SidecarUnsentChoice.NameId). Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarUnsentNameKeepMine = "keep_mine"
	// this device deleted the file: mine
	SidecarUnsentNameDeleteFile = "delete_file"
	// it was deleted there: mine
	SidecarUnsentNamePutBack    = "put_back"
	SidecarUnsentNameTakeTheirs = "take_theirs"
	// this device deleted the file: theirs
	SidecarUnsentNameKeepFile = "keep_file"
	// it was deleted there: theirs
	SidecarUnsentNameLeaveDeleted = "leave_deleted"
	SidecarUnsentNameSaveCopy     = "save_copy"
	SidecarUnsentNameDelete       = "delete"
	// a refused deletion, with nothing to lose
	SidecarUnsentNameForget = "forget"
)

// What the person is asked before a choice (SidecarUnsentChoice.AskId). Keep these untyped so gomobile exports them on every app
// platform.
const (
	// nothing: the tap is the yes
	SidecarUnsentAskNone = ""
	// the other version stays among the file's old ones
	SidecarUnsentAskTheirsKept = "theirs_kept"
	// this file keeps no old versions: the other can't be brought back
	SidecarUnsentAskTheirsLost = "theirs_lost"
	// the file was deleted there, and is there again for everybody who has the repository
	SidecarUnsentAskPutBack = "put_back"
	// this device's version is only here, and can't be brought back
	SidecarUnsentAskMineLost = "mine_lost"
	// the same, with the other version not seen
	SidecarUnsentAskMineLostUnseen = "mine_lost_unseen"
)

// One of the two versions (Preview, SaveFile). Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarUnsentSideMine   = "mine"
	SidecarUnsentSideTheirs = "theirs"
)

// Why the storage's version isn't there for a file that changed there too (SidecarUnsentChange.TheirsMissingId). Keep these
// untyped so gomobile exports them on every app platform.
const (
	// its device is away
	SidecarUnsentTheirsOffline = "offline"
	SidecarUnsentTheirsUnread  = "unread"
)

// How a choice or a save stands (SidecarUnsentTask.State). Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarUnsentTaskRunning = "running"
	SidecarUnsentTaskDone    = "done"
	// nothing was changed, for ErrorId
	SidecarUnsentTaskRefused = "refused"
	// no answer came: the row says what stands once it is read again
	SidecarUnsentTaskUnknown = "unknown"

	// SidecarUnsentTask.ActId of a save; a choice has its TakeId
	SidecarUnsentActSave = "save"
)

// Why a choice, a save or a preview did nothing (ErrorId), the core's own codes. Any other is told as SidecarUnsentErrorRefused.
// Keep these untyped so gomobile exports them on every app platform.
const (
	// the file changed again since it was shown: look at both versions once more
	SidecarUnsentErrorMoved = "STORAGE_CONFLICT_MOVED"
	// a newer change of the file still waits to be sent
	SidecarUnsentErrorWaits = "STORAGE_CONFLICT_WAITS"
	// the device with the storage is away
	SidecarUnsentErrorOffline = "STORAGE_HOLDER_OFFLINE"
	// SaveTo's folder isn't there, or can't be written to
	SidecarUnsentErrorFolder  = "STORAGE_FOLDER"
	SidecarUnsentErrorRefused = "STORAGE_REFUSED"
	// it was chosen on already: the row goes, and nothing is said
	sidecarUnsentErrorSettled = "STORAGE_CONFLICT_SETTLED"
)

// What a preview shows (SidecarUnsentPreview.State). Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarUnsentPreviewLoading = "loading"
	SidecarUnsentPreviewText    = "text"
	// it isn't text, or too much of it: Save as a file
	SidecarUnsentPreviewOther    = "other"
	SidecarUnsentPreviewTooLarge = "too_large"
	SidecarUnsentPreviewFailed   = "failed"
)

// Called when the list changed. Read GetSnapshotSince; the call says nothing more, and comes on a Go thread.
type SidecarUnsentChangesListener interface {
	UnsentChangesChanged()
}

// One version of a file.
type SidecarUnsentVersion struct {
	// the storage's alone: the device that wrote it, "" where it isn't known: "Another device"
	DeviceName string `json:"device_name"`
	// this device's alone: the agent that it was written for, "" for the person's own, and for an agent whose name isn't known
	AgentName string `json:"agent_name"`
	ForAgent  bool   `json:"for_agent"`
	// 0 for not known
	TimeMillis int64 `json:"time_millis"`
	// -1 for not known
	ByteCount int64 `json:"byte_count"`
	// the file was deleted
	Removed bool `json:"removed"`
	// Preview shows it: false for a deletion, and where the app is over ur daemon, which gives no app what a file says
	CanPreview bool `json:"can_preview"`
}

// One thing that Take does.
type SidecarUnsentChoice struct {
	// a SidecarUnsentTake* value
	TakeId string `json:"take_id"`
	// a SidecarUnsentName* value
	NameId string `json:"name_id"`
	// a SidecarUnsentAsk* value
	AskId string `json:"ask_id"`
	// what can't be brought back goes with it
	Loses bool `json:"loses"`
}

type SidecarUnsentChoiceList struct {
	exportedList[*SidecarUnsentChoice]
}

func NewSidecarUnsentChoiceList() *SidecarUnsentChoiceList {
	return &SidecarUnsentChoiceList{
		exportedList: *newExportedList[*SidecarUnsentChoice](),
	}
}

// What the last choice or save of a row came to.
type SidecarUnsentTask struct {
	// a SidecarUnsentTake* value, or SidecarUnsentActSave
	ActId string `json:"act_id"`
	// a SidecarUnsentTask* value
	State string `json:"state"`
	// a SidecarUnsentError* value, "" for none
	ErrorId string `json:"error_id"`
	// the files that a save made, this device's version first
	Files *StringList `json:"files"`
}

// A change that wasn't sent. Never logged.
type SidecarUnsentChange struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// the file, and the folder that it is in, "" for the repository's own
	FileName   string `json:"file_name"`
	FolderName string `json:"folder_name"`
	// "" for a name that isn't known
	RepositoryName string `json:"repository_name"`
	RepositoryId   string `json:"repository_id"`
	// a SidecarUnsentReason* value, and the storage's own code, for support alone
	ReasonId string `json:"reason_id"`
	Code     string `json:"code"`
	// what was written here
	Mine *SidecarUnsentVersion `json:"mine"`
	// the storage's version, of a file that changed there too; nil where it can't be read now, for TheirsMissingId
	Theirs          *SidecarUnsentVersion `json:"theirs"`
	TheirsMissingId string                `json:"theirs_missing_id"`
	// in the order to show them, none while one is being done
	Choices *SidecarUnsentChoiceList `json:"choices"`
	// the versions that the row shows. Take is given it back as it was when the person was asked
	Shown string `json:"shown"`
	// there is something to save as a file
	CanSave bool `json:"can_save"`
	// what the last choice or save of it came to, nil for none
	Task *SidecarUnsentTask `json:"task"`
}

func (self *SidecarUnsentChange) rowKey() string {
	return self.Key
}

func (self *SidecarUnsentChange) rowVersion() *int64 {
	return &self.Version
}

type SidecarUnsentChangeList struct {
	exportedList[*SidecarUnsentChange]
}

func NewSidecarUnsentChangeList() *SidecarUnsentChangeList {
	return &SidecarUnsentChangeList{
		exportedList: *newExportedList[*SidecarUnsentChange](),
	}
}

// The version that Preview shows. Its text is others' words: drawn as plain text, never as a link or a page. Never logged.
type SidecarUnsentPreview struct {
	Key string `json:"key"`
	// a SidecarUnsentSide* value
	SideId string `json:"side_id"`
	// a SidecarUnsentPreview* value
	State string `json:"state"`
	Text  string `json:"text"`
	// a SidecarUnsentError* value, "" for none
	ErrorId string `json:"error_id"`
}

// What the last choice did, once its row is gone. Never logged.
type SidecarUnsentAnswer struct {
	// the choice's, a SidecarUnsentName* value
	NameId   string `json:"name_id"`
	FileName string `json:"file_name"`
	// SidecarUnsentTakeBoth: the copy's name
	CopyName string `json:"copy_name"`
	// the device with the storage is away again: it is sent once it is back, and may come to this list again
	Waits bool `json:"waits"`
}

// A version that SaveFile gave ur.io's page. Never logged.
type SidecarUnsentSavedFile struct {
	Key    string `json:"key"`
	SideId string `json:"side_id"`
	Name   string `json:"name"`
	// the name that file_take takes it by, once; "" until it is there
	Path string `json:"path"`
	// a SidecarUnsentError* value, "" for none
	ErrorId string `json:"error_id"`
}

type SidecarUnsentChangesSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`

	List *SidecarListWindow       `json:"list"`
	Rows *SidecarUnsentChangeList `json:"rows"`

	// nil for none
	Preview *SidecarUnsentPreview `json:"preview"`
	Answer  *SidecarUnsentAnswer  `json:"answer"`
	// ur.io's page alone, nil for none
	SavedFile *SidecarUnsentSavedFile `json:"saved_file"`
}

// A change as the core has it.
type sidecarUnsentEntry struct {
	key          string
	repositoryId string
	path         string
	reason       string
	code         string
	choices      []string
	madeMillis   int64
	byteCount    int64
	removed      bool
	agentId      string
	// nil where there is none, or it wasn't read
	theirs        *sidecarUnsentTheirs
	holderOffline bool
}

type sidecarUnsentTheirs struct {
	version     uint64
	removed     bool
	timeMillis  int64
	deviceName  string
	versionless bool
}

// What a choice did: the path written, "" where nothing was, and whether that waits for the storage's device.
type sidecarUnsentTaken struct {
	path   string
	queued bool
}

// Why the core did nothing, by its own code. Any other error of an act is one that did nothing either, but for
// errSidecarUnsentUnsure.
type sidecarUnsentRefusal struct {
	code string
}

func (self *sidecarUnsentRefusal) Error() string {
	return self.code
}

var (
	// no answer came
	errSidecarUnsentUnsure = errors.New("no answer came to the choice")
	// a version past the size that was asked for
	errSidecarUnsentTooLarge = errors.New("the version is too large to show")
)

type sidecarUnsentChangesSource interface {
	// Calls changed at each change of the storage, and once at first, until ctx ends.
	follow(ctx context.Context, changed func())
	// How many changes wait and whether the storage's device answers: what a change of asks for the list again.
	standing() sidecarUnsentStanding
	list(ctx context.Context) ([]*sidecarUnsentEntry, error)
	// The repositories' and the agents' names by id, as far as they are known.
	repositoryNames(ctx context.Context) map[string]string
	agentNames(ctx context.Context) map[string]string
	// The app runs the core itself, which gives a version's content.
	canRead() bool
	// Writes a version to out, or nothing and errSidecarUnsentTooLarge for one past maxByteCount, 0 for no bound.
	read(ctx context.Context, key string, sideId string, version uint64, maxByteCount int64, out io.Writer) error
	saveTo(ctx context.Context, key string, directory string) ([]string, error)
	// The person's choice, for the version of the storage's that they were shown, nil for none.
	take(ctx context.Context, key string, takeId string, version *uint64) (*sidecarUnsentTaken, error)
}

type sidecarUnsentStanding struct {
	count           int64
	holderReachable bool
}

func sidecarUnsentStandingOf(status *SidecarStorageStatus) sidecarUnsentStanding {
	if status == nil {
		return sidecarUnsentStanding{}
	}
	return sidecarUnsentStanding{count: int64(status.UnsentCount), holderReachable: status.HolderThis || status.HolderReachable}
}

type sidecarUnsentChangesSettings struct {
	View *sidecarViewSettings
	// so many rows show at a time: 100
	PageCount int
	// the longest text that a preview shows: 256 KiB
	PreviewMaxByteCount int64
}

func defaultSidecarUnsentChangesSettings() *sidecarUnsentChangesSettings {
	return &sidecarUnsentChangesSettings{
		View:                defaultSidecarViewSettings(),
		PageCount:           100,
		PreviewMaxByteCount: 256 << 10,
	}
}

type sidecarUnsentChangesState struct {
	read            sidecarRead
	entries         []*sidecarUnsentEntry
	repositoryNames map[string]string
	agentNames      map[string]string
	tasks           map[string]*SidecarUnsentTask
	rows            sidecarWindow[SidecarUnsentChange]
	// replaced and never written
	preview   *SidecarUnsentPreview
	answer    *SidecarUnsentAnswer
	savedFile *SidecarUnsentSavedFile
}

// The changes that weren't sent. Its methods return at once and are safe for concurrent use.
type SidecarUnsentChangesViewController struct {
	*sidecarView[sidecarUnsentChangesState]
	source   sidecarUnsentChangesSource
	settings *sidecarUnsentChangesSettings

	// the view's goroutine's own
	reader       *sidecarReader[sidecarUnsentChangesState, *sidecarUnsentReading]
	names        sidecarViewAsks
	previews     sidecarViewAsks
	sends        sidecarViewSends
	keeper       sidecarRowKeeper[SidecarUnsentChange]
	limit        int
	standing     sidecarUnsentStanding
	previewShown string
	// lets go of what SaveFile gave the page, nil for nothing
	dropSaved func()
}

type sidecarUnsentReading struct {
	entries    []*sidecarUnsentEntry
	agentNames map[string]string
}

func newSidecarUnsentChangesViewController(
	ctx context.Context,
	member sidecarViewMember,
	source sidecarUnsentChangesSource,
	settings *sidecarUnsentChangesSettings,
) *SidecarUnsentChangesViewController {
	self := &SidecarUnsentChangesViewController{
		source:   source,
		settings: settings,
		limit:    settings.PageCount,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarUnsentChangesState{}, sidecarViewHooks[sidecarUnsentChangesState]{
		member: member,
		left: func(state *sidecarUnsentChangesState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		// what a file says doesn't outlive the screen
		forget: func(state *sidecarUnsentChangesState) {
			state.preview = nil
		},
	})
	self.reader = &sidecarReader[sidecarUnsentChangesState, *sidecarUnsentReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarUnsentChangesState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarUnsentReading, error) {
			entries, err := source.list(ctx)
			if err != nil {
				return nil, err
			}
			return &sidecarUnsentReading{entries: entries, agentNames: source.agentNames(ctx)}, nil
		},
		set: func(state *sidecarUnsentChangesState, reading *sidecarUnsentReading) bool {
			state.entries, state.agentNames = reading.entries, reading.agentNames
			// a row that is gone was decided on
			state.tasks = maps.Clone(state.tasks)
			maps.DeleteFunc(state.tasks, func(key string, task *SidecarUnsentTask) bool { return state.entry(key) == nil })
			self.workOut(state)
			return len(reading.entries) == 0
		},
		done: func(err error) {
			if err == nil {
				self.checkPreview()
				self.askRepositoryNames()
			}
		},
	}
	return self
}

func (self *SidecarUnsentChangesViewController) AddListener(listener SidecarUnsentChangesListener) Sub {
	return self.listen(listener.UnsentChangesChanged)
}

func (self *SidecarUnsentChangesViewController) GetSnapshot() *SidecarUnsentChangesSnapshot {
	return self.GetSnapshotSince(0)
}

// The list as it is now, its rows as what changed since the version the app holds; 0 for none.
func (self *SidecarUnsentChangesViewController) GetSnapshotSince(version int64) *SidecarUnsentChangesSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := &SidecarUnsentChangesSnapshot{
		Version:   nowVersion,
		Read:      now.read.snapshot(),
		Rows:      NewSidecarUnsentChangeList(),
		Preview:   now.preview,
		Answer:    now.answer,
		SavedFile: now.savedFile,
	}
	var heldRows *sidecarWindow[SidecarUnsentChange]
	if held != nil {
		heldRows = &held.rows
	}
	snapshot.List = sidecarListWindowOf(&now.rows, heldRows, snapshot.Rows.Add)
	return snapshot
}

func (self *SidecarUnsentChangesViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
	})
}

func (self *SidecarUnsentChangesViewController) LoadMore() {
	self.do(func() {
		if self.current().rows.hasOlder {
			self.limit += self.settings.PageCount
			sidecarViewSet(self.sidecarView, self.workOut)
		}
	})
}

// The person's choice for key, a TakeId of the row's Choices, after their yes where it has an AskId. shown is the row's Shown as
// it was when they were asked.
func (self *SidecarUnsentChangesViewController) Take(key string, shown string, takeId string) {
	self.do(func() {
		state := self.current()
		entry, task := state.entry(key), state.tasks[key]
		if entry == nil || task != nil && (task.State == SidecarUnsentTaskRunning || task.ActId != SidecarUnsentActSave && task.State == SidecarUnsentTaskDone) {
			return
		}
		choice := entry.choice(takeId)
		if shown != entry.shown() || choice == nil || !slices.Contains(entry.choices, takeId) {
			self.setTask(key, &SidecarUnsentTask{ActId: takeId, State: SidecarUnsentTaskRefused, ErrorId: SidecarUnsentErrorMoved})
			return
		}
		var version *uint64
		if entry.theirs != nil {
			version = new(entry.theirs.version)
		}
		self.setTask(key, &SidecarUnsentTask{ActId: takeId, State: SidecarUnsentTaskRunning})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarUnsentTaken, error) {
			return self.source.take(ctx, key, takeId, version)
		}, func(taken *sidecarUnsentTaken, err error) {
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			if err == nil {
				answer := &SidecarUnsentAnswer{NameId: choice.NameId, FileName: entry.fileName(), Waits: taken.queued}
				if takeId == SidecarUnsentTakeBoth {
					answer.CopyName = sidecarViewLine(path.Base(taken.path))
				}
				self.change(func(state *sidecarUnsentChangesState) {
					state.answer = answer
				})
			}
			self.setTask(key, sidecarUnsentTaskOf(takeId, err))
			// what stands, whatever came of it
			self.reader.ask(false)
		})
	})
}

// Writes the versions there are of key into directory, a folder of this device that stands already, by its absolute path, as new
// files that only this person reads: the row's Task has their paths. Nothing else changes.
func (self *SidecarUnsentChangesViewController) SaveTo(key string, directory string) {
	self.do(func() {
		state := self.current()
		entry, task := state.entry(key), state.tasks[key]
		if entry == nil || !entry.canSave() || task != nil && task.State == SidecarUnsentTaskRunning {
			return
		}
		self.setTask(key, &SidecarUnsentTask{ActId: SidecarUnsentActSave, State: SidecarUnsentTaskRunning})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) ([]string, error) {
			return self.source.saveTo(ctx, key, directory)
		}, func(files []string, err error) {
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			task := sidecarUnsentTaskOf(SidecarUnsentActSave, err)
			if task != nil {
				task.Files.addAll(files...)
			}
			self.setTask(key, task)
			if err != nil {
				self.reader.ask(false)
			}
		})
	})
}

// Shows a version of key as text: a SidecarUnsentSide* value, where that version CanPreview.
func (self *SidecarUnsentChangesViewController) Preview(key string, sideId string) {
	self.do(func() {
		entry := self.current().entry(key)
		if entry == nil || !entry.has(sideId) || !self.source.canRead() {
			return
		}
		self.previewShown = entry.shown()
		show := func(preview *SidecarUnsentPreview) {
			preview.Key, preview.SideId = key, sideId
			self.change(func(state *sidecarUnsentChangesState) {
				state.preview = preview
			})
		}
		show(&SidecarUnsentPreview{State: SidecarUnsentPreviewLoading})
		sidecarViewAskOnce(self.sidecarView, &self.previews, func(ctx context.Context) ([]byte, error) {
			return entry.content(ctx, self.source, sideId, self.settings.PreviewMaxByteCount)
		}, func(content []byte, err error) {
			switch {
			case errors.Is(err, errSidecarUnsentTooLarge):
				show(&SidecarUnsentPreview{State: SidecarUnsentPreviewTooLarge})
			case err != nil:
				show(&SidecarUnsentPreview{State: SidecarUnsentPreviewFailed, ErrorId: sidecarUnsentErrorOf(err)})
				self.reader.ask(false)
			case !utf8.Valid(content) || slices.Contains(content, 0):
				show(&SidecarUnsentPreview{State: SidecarUnsentPreviewOther})
			default:
				show(&SidecarUnsentPreview{State: SidecarUnsentPreviewText, Text: sidecarShownText(string(content))})
			}
		})
	})
}

func (self *SidecarUnsentChangesViewController) ClosePreview() {
	self.do(self.closePreview)
}

func (self *SidecarUnsentChangesViewController) DismissAnswer() {
	self.do(func() {
		self.change(func(state *sidecarUnsentChangesState) {
			state.answer = nil
		})
	})
}

func (self *SidecarUnsentChangesViewController) closePreview() {
	self.previews.drop()
	self.change(func(state *sidecarUnsentChangesState) {
		state.preview = nil
	})
}

// A preview of a version that isn't the row's any more goes.
func (self *SidecarUnsentChangesViewController) checkPreview() {
	if preview := self.current().preview; preview != nil && preview.State != SidecarUnsentPreviewFailed {
		if entry := self.current().entry(preview.Key); entry == nil || entry.shown() != self.previewShown {
			self.closePreview()
		}
	}
}

func (self *SidecarUnsentChangesViewController) start() {
	self.standing = self.source.standing()
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go self.source.follow(ctx, func() {
		self.do(func() {
			// one more, one less, or the device with the other version is back
			if standing := self.source.standing(); standing != self.standing {
				self.standing = standing
				self.reader.ask(false)
			}
		})
	})
	self.reader.ask(false)
}

// The names of the repositories that the rows are in, which another device may have to give: the list doesn't wait for them.
func (self *SidecarUnsentChangesViewController) askRepositoryNames() {
	state := self.current()
	if !slices.ContainsFunc(state.entries, func(entry *sidecarUnsentEntry) bool { return state.repositoryNames[entry.repositoryId] == "" }) {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.names, func(ctx context.Context) (map[string]string, error) {
		return self.source.repositoryNames(ctx), nil
	}, func(names map[string]string, err error) {
		if err == nil && 0 < len(names) {
			sidecarViewSet(self.sidecarView, func(state *sidecarUnsentChangesState) {
				state.repositoryNames = names
				self.workOut(state)
			})
		}
	})
}

func (self *SidecarUnsentChangesViewController) setTask(key string, task *SidecarUnsentTask) {
	sidecarViewSet(self.sidecarView, func(state *sidecarUnsentChangesState) {
		tasks := maps.Clone(state.tasks)
		if tasks == nil {
			tasks = map[string]*SidecarUnsentTask{}
		}
		if task == nil {
			delete(tasks, key)
		} else {
			if task.Files == nil {
				task.Files = NewStringList()
			}
			tasks[key] = task
		}
		state.tasks = tasks
		self.workOut(state)
	})
}

// The task that ended with err, nil for one that somebody else had done: its row goes by itself.
func sidecarUnsentTaskOf(actId string, err error) *SidecarUnsentTask {
	task := &SidecarUnsentTask{ActId: actId, State: SidecarUnsentTaskDone, Files: NewStringList()}
	switch errorId := sidecarUnsentErrorOf(err); {
	case err == nil:
	case errorId == sidecarUnsentErrorSettled:
		return nil
	case errors.Is(err, errSidecarUnsentUnsure):
		task.State = SidecarUnsentTaskUnknown
	default:
		task.State, task.ErrorId = SidecarUnsentTaskRefused, errorId
	}
	return task
}

// err as an app is told it, "" for none.
func sidecarUnsentErrorOf(err error) string {
	if err == nil {
		return ""
	}
	var refusal *sidecarUnsentRefusal
	if errors.As(err, &refusal) {
		switch refusal.code {
		case SidecarUnsentErrorMoved, SidecarUnsentErrorWaits, SidecarUnsentErrorOffline, SidecarUnsentErrorFolder, sidecarUnsentErrorSettled:
			return refusal.code
		}
	}
	return SidecarUnsentErrorRefused
}

func (self *sidecarUnsentChangesState) entry(key string) *sidecarUnsentEntry {
	for _, entry := range self.entries {
		if entry.key == key {
			return entry
		}
	}
	return nil
}

// The versions that a row shows, by which a choice names them.
func (self *sidecarUnsentEntry) shown() string {
	if self.theirs == nil {
		return self.reason
	}
	return self.reason + " " + strconv.FormatUint(self.theirs.version, 10)
}

// Whether a version has content: no deletion does.
func (self *sidecarUnsentEntry) has(sideId string) bool {
	switch sideId {
	case SidecarUnsentSideMine:
		return !self.removed
	case SidecarUnsentSideTheirs:
		return self.theirs != nil && !self.theirs.removed
	}
	return false
}

func (self *sidecarUnsentEntry) canSave() bool {
	return self.has(SidecarUnsentSideMine) || self.has(SidecarUnsentSideTheirs)
}

func (self *sidecarUnsentEntry) fileName() string {
	return sidecarViewLine(path.Base(self.path))
}

// A version's bytes, up to maxByteCount.
func (self *sidecarUnsentEntry) content(ctx context.Context, source sidecarUnsentChangesSource, sideId string, maxByteCount int64) ([]byte, error) {
	content := &sidecarUnsentContent{}
	if err := source.read(ctx, self.key, sideId, self.versionOf(sideId), maxByteCount, content); err != nil {
		return nil, err
	}
	return content.data, nil
}

func (self *sidecarUnsentEntry) versionOf(sideId string) uint64 {
	if sideId == SidecarUnsentSideTheirs && self.theirs != nil {
		return self.theirs.version
	}
	return 0
}

type sidecarUnsentContent struct {
	data []byte
}

func (self *sidecarUnsentContent) Write(data []byte) (int, error) {
	self.data = append(self.data, data...)
	return len(data), nil
}

// takeId as it is shown for these versions.
func (self *sidecarUnsentEntry) choice(takeId string) *SidecarUnsentChoice {
	choice := &SidecarUnsentChoice{TakeId: takeId}
	theirsRemoved := self.theirs != nil && self.theirs.removed
	switch takeId {
	case SidecarUnsentTakeMine:
		switch {
		case self.removed:
			choice.NameId = SidecarUnsentNameDeleteFile
		case theirsRemoved:
			choice.NameId = SidecarUnsentNamePutBack
		default:
			choice.NameId = SidecarUnsentNameKeepMine
		}
		switch {
		case theirsRemoved:
			choice.AskId = SidecarUnsentAskPutBack
		case self.theirs != nil && !self.theirs.versionless:
			choice.AskId = SidecarUnsentAskTheirsKept
		default:
			choice.AskId, choice.Loses = SidecarUnsentAskTheirsLost, true
		}
	case SidecarUnsentTakeTheirs:
		switch {
		case self.removed:
			choice.NameId = SidecarUnsentNameKeepFile
		case theirsRemoved:
			choice.NameId = SidecarUnsentNameLeaveDeleted
		default:
			choice.NameId = SidecarUnsentNameTakeTheirs
		}
		switch {
		case self.removed:
			// a deletion is no loss
		case self.theirs == nil:
			choice.AskId, choice.Loses = SidecarUnsentAskMineLostUnseen, true
		default:
			choice.AskId, choice.Loses = SidecarUnsentAskMineLost, true
		}
	case SidecarUnsentTakeBoth:
		choice.NameId = SidecarUnsentNameSaveCopy
	case SidecarUnsentTakeDelete:
		if self.removed {
			choice.NameId = SidecarUnsentNameForget
		} else {
			choice.NameId, choice.AskId, choice.Loses = SidecarUnsentNameDelete, SidecarUnsentAskMineLost, true
		}
	default:
		// one that this build doesn't know isn't offered
		return nil
	}
	return choice
}

func (self *SidecarUnsentChangesViewController) rowOf(state *sidecarUnsentChangesState, entry *sidecarUnsentEntry) *SidecarUnsentChange {
	canRead := self.source.canRead()
	row := &SidecarUnsentChange{
		Key: entry.key, FileName: entry.fileName(), RepositoryId: entry.repositoryId, RepositoryName: sidecarShownName(state.repositoryNames[entry.repositoryId]),
		ReasonId: SidecarUnsentReasonRefused, Code: sidecarViewLine(entry.code), Choices: NewSidecarUnsentChoiceList(),
		Shown: entry.shown(), CanSave: entry.canSave(), Task: state.tasks[entry.key],
		Mine: &SidecarUnsentVersion{
			AgentName: sidecarShownName(state.agentNames[entry.agentId]), ForAgent: entry.agentId != "", TimeMillis: entry.madeMillis,
			ByteCount: entry.byteCount, Removed: entry.removed, CanPreview: canRead && entry.has(SidecarUnsentSideMine),
		},
	}
	if folder := path.Dir(entry.path); folder != "." && folder != "/" {
		row.FolderName = sidecarViewLine(folder)
	}
	switch entry.reason {
	case SidecarUnsentReasonChanged, SidecarUnsentReasonNotAllowed, SidecarUnsentReasonRepositoryGone, SidecarUnsentReasonNoRoom,
		SidecarUnsentReasonNotStorable, SidecarUnsentReasonFailed:
		row.ReasonId = entry.reason
	}
	switch theirs := entry.theirs; {
	case theirs != nil:
		row.Theirs = &SidecarUnsentVersion{
			DeviceName: sidecarShownName(theirs.deviceName), TimeMillis: theirs.timeMillis, ByteCount: -1, Removed: theirs.removed,
			CanPreview: canRead && entry.has(SidecarUnsentSideTheirs),
		}
	case entry.reason != SidecarUnsentReasonChanged:
	case entry.holderOffline:
		row.TheirsMissingId = SidecarUnsentTheirsOffline
	default:
		row.TheirsMissingId = SidecarUnsentTheirsUnread
	}
	if task := row.Task; task == nil || task.State != SidecarUnsentTaskRunning && (task.ActId == SidecarUnsentActSave || task.State != SidecarUnsentTaskDone) {
		for _, takeId := range entry.choices {
			if choice := entry.choice(takeId); choice != nil {
				row.Choices.Add(choice)
			}
		}
	}
	return row
}

// Works out the rows that show, in a state that is being changed.
func (self *SidecarUnsentChangesViewController) workOut(state *sidecarUnsentChangesState) {
	entries := state.entries[:min(len(state.entries), self.limit)]
	rows := make([]*SidecarUnsentChange, 0, len(entries))
	for _, entry := range entries {
		rows = append(rows, self.rowOf(state, entry))
	}
	state.rows = self.keeper.keep(&state.rows, rows, len(state.entries))
}
