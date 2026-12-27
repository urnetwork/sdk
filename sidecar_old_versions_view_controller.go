//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_old_versions_view_controller.go -- Account > Storage > Old versions: a person makes room by deleting the versions
// of files that newer ones replaced (sidecar_old_versions.go has what is drawn; DESIGN-UI.md ST19).
//
//	places     where this device may, then the files there with old versions, a folder at a time
//	choice     one file or folder. Choosing it asks for a check, which says what goes and what stays, and changes nothing
//	delete     runs only by the CheckKey of the check that was shown, once the person said when and typed the name, and the
//	           word for now. It is sent once: an answer that was lost is told as unsure, and the deletions say what stands
//	deletions  those of the open place. One that waits can be stopped
//
// Nothing is chosen for the person: no file, no time. A choice doesn't outlive the screen.

import (
	"cmp"
	"context"
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The word a person types to delete at once.
const sidecarOldVersionsNowWord = sidecar.EvsDropConfirmNow

// The tunables of the page.
type sidecarOldVersionsSettings struct {
	View *sidecarViewSettings
	// The rows shown at first, and more with each ShowMore.
	RowCount int
	// The files of a deletion that its row names.
	DeletionPathCount int
}

func defaultSidecarOldVersionsSettings() *sidecarOldVersionsSettings {
	return &sidecarOldVersionsSettings{View: defaultSidecarViewSettings(), RowCount: 100, DeletionPathCount: 3}
}

// Why nothing was done. Every other error of an act leaves open what it did.
type sidecarOldVersionsRefusal struct {
	// a SidecarOldVersionsError* value
	id string
}

func (self *sidecarOldVersionsRefusal) Error() string {
	return "old versions: " + self.id
}

// Where the old versions are. Safe for concurrent use. A delete and a stop are the person's own: they confirmed it on the
// screen, and in a browser with their passkey besides.
type sidecarOldVersionsSource interface {
	places(ctx context.Context) (*sidecar.OldVersionsPlaces, error)
	files(ctx context.Context, placeId sidecar.Id) (*sidecar.OldVersionsFiles, error)
	// what is in a folder of a place whose old versions weren't counted
	folder(ctx context.Context, placeId sidecar.Id, folder string) ([]*sidecar.OldVersionsEntry, error)
	check(ctx context.Context, args *sidecar.OldVersionsCheckArgs) (*sidecar.OldVersionsCheck, error)
	// with an error, the answer names what stands all the same, nil for nothing
	delete(ctx context.Context, args *sidecar.OldVersionsDeleteArgs) (*sidecar.OldVersionsDeleted, error)
	deletions(ctx context.Context, placeId sidecar.Id) ([]*sidecar.OldVersionsDrop, error)
	stop(ctx context.Context, placeId sidecar.Id, dropId sidecar.Id) error
}

// What one read of a place's files found: the files with old versions, or a folder's entries where they weren't counted.
type sidecarOldVersionsFound struct {
	counted bool
	files   []*sidecar.EvsOldVersionsFile
	folder  string
	entries []*sidecar.OldVersionsEntry
}

// Something the person chose. Immutable: a change is another value.
type sidecarOldVersionsChosen struct {
	path     string
	isFolder bool
	checking bool
	errorId  string
	partly   bool
	// nil until it answered, and once it can't be used any more
	check    *sidecar.OldVersionsCheck
	whenId   string
	deleting bool
}

// A stop of a deletion: under way, or not done.
type sidecarOldVersionsStop struct {
	stopping bool
	errorId  string
}

type sidecarOldVersionsState struct {
	read   sidecarRead
	places *sidecar.OldVersionsPlaces

	// nil while the places are shown
	place     *sidecar.OldVersionsPlace
	filesRead sidecarRead
	found     *sidecarOldVersionsFound
	folder    string
	// the folder's rows, made as found or folder changes, and how many are shown
	rows      []*SidecarOldVersionsRow
	shown     int
	deletions sidecarRead
	drops     []*sidecar.OldVersionsDrop
	// by the deletion's key; replaced, never changed
	stops map[string]sidecarOldVersionsStop

	choice *sidecarOldVersionsChosen
	done   *SidecarOldVersionsDone
}

// The page's controller. Safe for concurrent use.
type SidecarOldVersionsViewController struct {
	*sidecarView[sidecarOldVersionsState]
	source   sidecarOldVersionsSource
	settings *sidecarOldVersionsSettings

	// the rest is the view's goroutine's
	places    sidecarReader[sidecarOldVersionsState, *sidecar.OldVersionsPlaces]
	files     sidecarReader[sidecarOldVersionsState, *sidecarOldVersionsFound]
	deletions sidecarReader[sidecarOldVersionsState, []*sidecar.OldVersionsDrop]
	checks    sidecarViewAsks
	acts      sidecarViewSends
}

func newSidecarOldVersionsViewController(
	ownerCtx context.Context,
	source sidecarOldVersionsSource,
	member sidecarViewMember,
	settings *sidecarOldVersionsSettings,
) *SidecarOldVersionsViewController {
	self := &SidecarOldVersionsViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarOldVersionsState{}, sidecarViewHooks[sidecarOldVersionsState]{
		member: member,
		left: func(state *sidecarOldVersionsState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: func() { self.readAgain(false) },
		stop: func() {
			self.places.drop()
			self.files.drop()
			self.deletions.drop()
			self.checks.drop()
		},
		forget: func(state *sidecarOldVersionsState) {
			// a question isn't answered by whoever opens the page next
			state.choice = nil
			if state.read.hidden != "" {
				state.places, state.done = nil, nil
				state.close()
			}
		},
	})
	self.places = sidecarReader[sidecarOldVersionsState, *sidecar.OldVersionsPlaces]{
		view:   self.sidecarView,
		readOf: func(state *sidecarOldVersionsState) *sidecarRead { return &state.read },
		read:   source.places,
		set: func(state *sidecarOldVersionsState, places *sidecar.OldVersionsPlaces) bool {
			state.places = places
			if state.place != nil {
				place := sidecarOldVersionsPlaceIn(places, state.place.RepoId.String())
				if place != nil {
					state.place = place
				} else if !places.Unread {
					state.close()
				}
			}
			return len(places.Places) == 0 && !places.Unread
		},
	}
	self.files = sidecarReader[sidecarOldVersionsState, *sidecarOldVersionsFound]{
		view:   self.sidecarView,
		readOf: func(state *sidecarOldVersionsState) *sidecarRead { return &state.filesRead },
		set: func(state *sidecarOldVersionsState, found *sidecarOldVersionsFound) bool {
			state.found = found
			state.list()
			return len(state.rows) == 0
		},
	}
	self.deletions = sidecarReader[sidecarOldVersionsState, []*sidecar.OldVersionsDrop]{
		view:   self.sidecarView,
		readOf: func(state *sidecarOldVersionsState) *sidecarRead { return &state.deletions },
		set: func(state *sidecarOldVersionsState, drops []*sidecar.OldVersionsDrop) bool {
			state.drops = drops
			return len(drops) == 0
		},
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until the answer closes.
func (self *SidecarOldVersionsViewController) AddListener(listener SidecarOldVersionsListener) Sub {
	return self.listen(listener.OldVersionsChanged)
}

// Reads what is shown again: the person's Retry or pull.
func (self *SidecarOldVersionsViewController) Refresh() {
	self.do(func() { self.readAgain(true) })
}

func (self *SidecarOldVersionsViewController) readAgain(asked bool) {
	self.places.ask(asked)
	self.readPlace(asked)
}

// Reads the open place's files and deletions.
func (self *SidecarOldVersionsViewController) readPlace(asked bool) {
	state := self.current()
	if state.place == nil {
		return
	}
	placeId, folder := state.place.RepoId, state.folder
	self.files.read = func(ctx context.Context) (*sidecarOldVersionsFound, error) {
		files, err := self.source.files(ctx, placeId)
		if err != nil {
			return nil, err
		}
		if files.Counted {
			return &sidecarOldVersionsFound{counted: true, files: files.Files}, nil
		}
		return self.readFolder(ctx, placeId, folder)
	}
	self.files.ask(asked)
	self.deletions.read = func(ctx context.Context) ([]*sidecar.OldVersionsDrop, error) {
		return self.source.deletions(ctx, placeId)
	}
	self.deletions.ask(asked)
}

func (self *SidecarOldVersionsViewController) readFolder(ctx context.Context, placeId sidecar.Id, folder string) (*sidecarOldVersionsFound, error) {
	entries, err := self.source.folder(ctx, placeId, folder)
	if err != nil {
		return nil, err
	}
	return &sidecarOldVersionsFound{folder: folder, entries: entries}, nil
}

// Opens a place at its top, by its Key.
func (self *SidecarOldVersionsViewController) OpenPlace(key string) {
	self.do(func() {
		place := sidecarOldVersionsPlaceIn(self.current().places, key)
		if place == nil {
			return
		}
		self.leavePlace()
		self.change(func(state *sidecarOldVersionsState) {
			state.close()
			state.place, state.shown = place, self.settings.RowCount
		})
		self.readPlace(true)
	})
}

// Shows the places again.
func (self *SidecarOldVersionsViewController) ClosePlace() {
	self.do(func() {
		self.leavePlace()
		self.change(func(state *sidecarOldVersionsState) { state.close() })
	})
}

func (self *SidecarOldVersionsViewController) leavePlace() {
	self.files.drop()
	self.deletions.drop()
	self.checks.drop()
}

// Shows a folder of the open place, "" its top.
func (self *SidecarOldVersionsViewController) OpenFolder(folder string) {
	self.do(func() {
		state := self.current()
		if state.place == nil {
			return
		}
		self.change(func(state *sidecarOldVersionsState) {
			state.folder, state.shown = folder, self.settings.RowCount
			state.list()
		})
		if found := state.found; found == nil || found.counted || found.folder == folder {
			return
		}
		placeId := state.place.RepoId
		self.files.read = func(ctx context.Context) (*sidecarOldVersionsFound, error) {
			return self.readFolder(ctx, placeId, folder)
		}
		self.files.ask(true)
	})
}

func (self *SidecarOldVersionsViewController) ShowMore() {
	self.do(func() {
		self.change(func(state *sidecarOldVersionsState) {
			if state.shown < len(state.rows) {
				state.shown += self.settings.RowCount
			}
		})
	})
}

// Chooses a file or a folder of the open place, by its row, and asks what deleting its old versions would do. It deletes
// nothing.
func (self *SidecarOldVersionsViewController) Choose(chosenPath string, isFolder bool) {
	self.do(func() {
		state := self.current()
		if state.place == nil || state.place.Locked || state.choice.busy() || chosenPath == "" {
			return
		}
		args := &sidecar.OldVersionsCheckArgs{RepoId: state.place.RepoId, Path: chosenPath}
		if isFolder {
			if found := state.found; found != nil && found.counted {
				args.Files = found.under(chosenPath)
			} else {
				args.WholeFolder = true
			}
			if !args.WholeFolder && len(args.Files) == 0 {
				return
			}
		}
		self.change(func(state *sidecarOldVersionsState) {
			state.choice, state.done = &sidecarOldVersionsChosen{path: chosenPath, isFolder: isFolder, checking: true}, nil
		})
		sidecarViewAsk(self.sidecarView, &self.checks, func(ctx context.Context) (*sidecar.OldVersionsCheck, error) {
			return self.source.check(ctx, args)
		}, func(check *sidecar.OldVersionsCheck, err error) {
			chosen := &sidecarOldVersionsChosen{path: chosenPath, isFolder: isFolder, check: check}
			if err != nil {
				// a check changes nothing, so a lost answer is no more than that
				chosen.check, chosen.errorId = nil, sidecarOldVersionsErrorOf(err, SidecarOldVersionsErrorFailed)
			}
			self.change(func(state *sidecarOldVersionsState) { state.choice = chosen })
		})
	})
}

// Leaves what was chosen. A deletion under way goes on.
func (self *SidecarOldVersionsViewController) ClearChoice() {
	self.do(func() {
		self.checks.drop()
		self.change(func(state *sidecarOldVersionsState) { state.choice = nil })
	})
}

// Says when the deletion runs, a SidecarOldVersionsWhen* value.
func (self *SidecarOldVersionsViewController) SetWhen(whenId string) {
	self.do(func() {
		switch whenId {
		case SidecarOldVersionsWhenNone, SidecarOldVersionsWhenWeek, SidecarOldVersionsWhenNow:
		default:
			return
		}
		self.change(func(state *sidecarOldVersionsState) {
			if state.choice == nil || state.choice.check == nil || state.choice.deleting {
				return
			}
			chosen := *state.choice
			chosen.whenId = whenId
			state.choice = &chosen
		})
	})
}

// Whether Delete would run for what the person typed: the check of checkKey is the one that is shown, they said when, and
// what they typed is the name and, for now, the word. It answers at once, for each letter typed.
func (self *SidecarOldVersionsViewController) CanDelete(checkKey string, typedName string, typedWord string) bool {
	state, _, _ := self.since(0)
	return state.choice.confirmed(checkKey, typedName, typedWord)
}

// Deletes the old versions that the check of checkKey showed, at the time the person chose.
func (self *SidecarOldVersionsViewController) Delete(checkKey string, typedName string, typedWord string) {
	self.do(func() {
		state := self.current()
		if state.place == nil || !state.choice.confirmed(checkKey, typedName, typedWord) {
			return
		}
		chosen := *state.choice
		chosen.deleting, chosen.errorId, chosen.partly = true, SidecarOldVersionsErrorNone, false
		self.change(func(state *sidecarOldVersionsState) { state.choice = &chosen })
		now := chosen.whenId == SidecarOldVersionsWhenNow
		args := &sidecar.OldVersionsDeleteArgs{
			Confirmed: true, RepoId: state.place.RepoId, CheckId: checkKey, Confirm: typedName, Now: now,
		}
		if now {
			args.ConfirmNow = typedWord
		}
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (*sidecar.OldVersionsDeleted, error) {
			return self.source.delete(ctx, args)
		}, func(deleted *sidecar.OldVersionsDeleted, err error) {
			self.change(func(state *sidecarOldVersionsState) {
				if err == nil {
					state.done = &SidecarOldVersionsDone{Path: chosen.path, Now: now}
					if deleted != nil {
						state.done.RunsAtMillis, state.done.SmallFilesStay = deleted.RunsAtMs, deleted.SmallFilesStay
					}
				}
				if state.choice != &chosen {
					// the person left it meanwhile
					return
				}
				if err == nil {
					state.choice = nil
					return
				}
				next := chosen
				next.deleting, next.errorId = false, sidecarOldVersionsErrorOf(err, SidecarOldVersionsErrorUnsure)
				next.partly = deleted != nil && 0 < len(deleted.DropIds)
				if next.partly || !sidecarOldVersionsKeepsCheck(next.errorId) {
					next.check, next.whenId = nil, SidecarOldVersionsWhenNone
				}
				state.choice = &next
			})
			self.readPlace(false)
		})
	})
}

// Whether a check can still be deleted by after an error: nothing was sent, or it was refused for a reason that passes.
func sidecarOldVersionsKeepsCheck(errorId string) bool {
	switch errorId {
	case SidecarOldVersionsErrorTyped, SidecarOldVersionsErrorUnlock, SidecarOldVersionsErrorHolderOffline:
		return true
	}
	return false
}

func (self *SidecarOldVersionsViewController) ClearDone() {
	self.do(func() {
		self.change(func(state *sidecarOldVersionsState) { state.done = nil })
	})
}

// Stops a deletion that waits, by its Key: every version stays.
func (self *SidecarOldVersionsViewController) StopDeletion(key string) {
	self.do(func() {
		state := self.current()
		at := slices.IndexFunc(state.drops, func(drop *sidecar.OldVersionsDrop) bool { return drop.DropId == key })
		if state.place == nil || at < 0 || !state.drops[at].CanStop || state.stops[key].stopping {
			return
		}
		placeId := state.place.RepoId
		dropId, err := sidecar.ParseId(key)
		if err != nil {
			return
		}
		self.setStop(placeId, key, sidecarOldVersionsStop{stopping: true})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
			return true, self.source.stop(ctx, placeId, dropId)
		}, func(_ bool, err error) {
			stop := sidecarOldVersionsStop{}
			if err != nil {
				stop.errorId = sidecarOldVersionsErrorOf(err, SidecarOldVersionsErrorUnsure)
			}
			self.setStop(placeId, key, stop)
			self.readPlace(false)
		})
	})
}

func (self *SidecarOldVersionsViewController) setStop(placeId sidecar.Id, key string, stop sidecarOldVersionsStop) {
	self.change(func(state *sidecarOldVersionsState) {
		if state.place == nil || state.place.RepoId != placeId {
			return
		}
		stops := map[string]sidecarOldVersionsStop{key: stop}
		for stoppedKey, stopped := range state.stops {
			if stoppedKey != key {
				stops[stoppedKey] = stopped
			}
		}
		state.stops = stops
	})
}

// What err says to the person, lost for one that is no refusal.
func sidecarOldVersionsErrorOf(err error, lost string) string {
	var refusal *sidecarOldVersionsRefusal
	switch {
	case errors.As(err, &refusal):
		return refusal.id
	case errors.Is(err, errSidecarViewLeft):
		// nothing was sent
		return SidecarOldVersionsErrorFailed
	}
	return lost
}

func sidecarOldVersionsPlaceIn(places *sidecar.OldVersionsPlaces, key string) *sidecar.OldVersionsPlace {
	if places == nil {
		return nil
	}
	for _, place := range places.Places {
		if place.RepoId.String() == key {
			return place
		}
	}
	return nil
}

// Forgets the open place. For the state's change.
func (self *sidecarOldVersionsState) close() {
	self.place, self.folder, self.shown = nil, "", 0
	self.filesRead, self.found, self.rows = sidecarRead{}, nil, nil
	self.deletions, self.drops, self.stops, self.choice = sidecarRead{}, nil, nil, nil
}

// Makes the folder's rows. For the state's change.
func (self *sidecarOldVersionsState) list() {
	switch found := self.found; {
	case found == nil:
		self.rows = nil
	case found.counted:
		self.rows = found.rows(self.folder)
	case found.folder == self.folder:
		self.rows = []*SidecarOldVersionsRow{}
		for _, entry := range found.entries {
			self.rows = append(self.rows, &SidecarOldVersionsRow{Path: entry.Path, Name: path.Base(entry.Path), IsFolder: entry.Folder})
		}
	default:
		// another folder's, while this one's are read
		self.rows, self.filesRead = nil, sidecarRead{}
	}
}

// What is in folder, its files and the folders below it, the most bytes first.
func (self *sidecarOldVersionsFound) rows(folder string) []*SidecarOldVersionsRow {
	rows := []*SidecarOldVersionsRow{}
	folders := map[string]*SidecarOldVersionsRow{}
	prefix := ""
	if folder != "" {
		prefix = folder + "/"
	}
	for _, file := range self.files {
		below, ok := strings.CutPrefix(file.Path, prefix)
		if !ok {
			continue
		}
		name, _, isBelow := strings.Cut(below, "/")
		if !isBelow {
			rows = append(rows, &SidecarOldVersionsRow{
				Path: file.Path, Name: name, VersionCount: int64(file.VersionCount), ByteCount: int64(file.ByteCount),
				Removed: file.Removed, Dropping: file.Dropping,
			})
			continue
		}
		row := folders[name]
		if row == nil {
			row = &SidecarOldVersionsRow{Path: prefix + name, Name: name, IsFolder: true, Removed: true}
			folders[name] = row
			rows = append(rows, row)
		}
		row.FileCount += 1
		row.VersionCount += int64(file.VersionCount)
		row.ByteCount += int64(file.ByteCount)
		row.Removed = row.Removed && file.Removed
		row.Dropping = row.Dropping || file.Dropping
	}
	slices.SortStableFunc(rows, func(a *SidecarOldVersionsRow, b *SidecarOldVersionsRow) int {
		return cmp.Or(cmp.Compare(b.ByteCount, a.ByteCount), strings.Compare(a.Path, b.Path))
	})
	return rows
}

// The files below folder.
func (self *sidecarOldVersionsFound) under(folder string) []string {
	paths := []string{}
	for _, file := range self.files {
		if strings.HasPrefix(file.Path, folder+"/") {
			paths = append(paths, file.Path)
		}
	}
	return paths
}

func (self *sidecarOldVersionsChosen) busy() bool {
	return self != nil && self.deleting
}

// See CanDelete.
func (self *sidecarOldVersionsChosen) confirmed(checkKey string, typedName string, typedWord string) bool {
	if self == nil || self.check == nil || self.deleting || checkKey == "" || self.check.CheckId != checkKey || typedName != self.check.Confirm {
		return false
	}
	switch self.whenId {
	case SidecarOldVersionsWhenWeek:
		return true
	case SidecarOldVersionsWhenNow:
		return typedWord == sidecarOldVersionsNowWord
	}
	return false
}

// The page as it is now.
func (self *SidecarOldVersionsViewController) GetSnapshot() *SidecarOldVersionsSnapshot {
	state, version, _ := self.since(0)
	return state.snapshot(version, self.settings)
}

func sidecarOldVersionsPlaceOf(place *sidecar.OldVersionsPlace) *SidecarOldVersionsPlace {
	key := place.RepoId.String()
	return &SidecarOldVersionsPlace{Key: key, Name: place.Name, ShortId: key[:min(8, len(key))], Locked: place.Locked}
}

func (self *sidecarOldVersionsState) snapshot(version int64, settings *sidecarOldVersionsSettings) *SidecarOldVersionsSnapshot {
	snapshot := &SidecarOldVersionsSnapshot{
		Version: version, Read: self.read.snapshot(), Places: NewSidecarOldVersionsPlaceList(), Deletions: NewSidecarOldVersionsDeletionList(),
		DeletionsUnread: self.deletions.failed || self.deletions.hidden != "",
	}
	if self.places != nil {
		snapshot.PlacesUnread, snapshot.HasGit = self.places.Unread, self.places.HasGit
		for _, place := range self.places.Places {
			snapshot.Places.Add(sidecarOldVersionsPlaceOf(place))
		}
	}
	if self.place != nil {
		folder := &SidecarOldVersionsFolder{
			Place: sidecarOldVersionsPlaceOf(self.place), Read: self.filesRead.snapshot(), Counted: self.found != nil && self.found.counted,
			Path: self.folder, Rows: NewSidecarOldVersionsRowList(), HasMore: self.shown < len(self.rows),
		}
		if at := strings.LastIndexByte(self.folder, '/'); 0 < at {
			folder.ParentPath = self.folder[:at]
		}
		for i, row := range self.rows {
			folder.ByteCount += row.ByteCount
			if i < self.shown {
				copied := *row
				folder.Rows.Add(&copied)
			}
		}
		snapshot.Folder = folder
	}
	if self.choice != nil {
		snapshot.Choice = self.choice.snapshot()
	}
	if self.done != nil {
		done := *self.done
		snapshot.Done = &done
	}
	for _, drop := range self.drops {
		stop := self.stops[drop.DropId]
		deletion := &SidecarOldVersionsDeletion{
			Key: drop.DropId, StateId: sidecarOldVersionsStateOf(drop), RunsAtMillis: drop.RunsAtMs, CanStop: drop.CanStop,
			FreedByteCount: int64(drop.FreedByteCount), Stopping: stop.stopping, ErrorId: stop.errorId,
		}
		named := min(settings.DeletionPathCount, len(drop.Paths))
		deletion.Paths, deletion.MorePathCount = sidecarStringListOf(drop.Paths[:named]), int64(len(drop.Paths)-named)
		snapshot.Deletions.Add(deletion)
	}
	return snapshot
}

func sidecarOldVersionsStateOf(drop *sidecar.OldVersionsDrop) string {
	switch sidecar.SidecarDropState(drop.State) {
	case sidecar.SidecarDropPending:
		if !drop.Unsure {
			return SidecarOldVersionsStatePending
		}
	case sidecar.SidecarDropExecuting:
		return SidecarOldVersionsStateRunning
	case sidecar.SidecarDropDone:
		return SidecarOldVersionsStateDone
	case sidecar.SidecarDropCancelled:
		return SidecarOldVersionsStateStopped
	case sidecar.SidecarDropRefused:
		return SidecarOldVersionsStateRefused
	}
	return SidecarOldVersionsStateUnsure
}

func (self *sidecarOldVersionsChosen) snapshot() *SidecarOldVersionsChoice {
	choice := &SidecarOldVersionsChoice{
		Path: self.path, IsFolder: self.isFolder, Checking: self.checking, ErrorId: self.errorId, Partly: self.partly,
		Files: NewSidecarOldVersionsCheckedFileList(), StayIds: NewStringList(), WhenId: self.whenId, Deleting: self.deleting,
	}
	check := self.check
	if check == nil {
		return choice
	}
	choice.CheckKey, choice.ConfirmName = check.CheckId, check.Confirm
	if self.whenId == SidecarOldVersionsWhenNow {
		choice.ConfirmWord = sidecarOldVersionsNowWord
	}
	for _, file := range check.Files {
		choice.Files.Add(&SidecarOldVersionsCheckedFile{Path: file.Path, VersionCount: file.VersionCount, Removed: file.Removed})
	}
	choice.FileCount, choice.VersionCount = int64(len(check.Files)), int64(check.VersionCount)
	choice.OldestAtMillis, choice.NewestAtMillis = check.OldestMs, check.NewestMs
	choice.FreedByteCount, choice.SharedByteCount = int64(check.FreedByteCount), int64(check.SharedByteCount)
	choice.KeptByteCount, choice.UnsentCount = int64(check.SmallByteCount+check.PackedByteCount), int64(check.UnsentCount)
	choice.StayIds.addAll(check.Stays...)
	return choice
}
