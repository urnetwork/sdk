//go:build !ios_extension && !js

package sdk

// sidecar_given_folders_view_controller.go -- Settings > Agents > Folders on this phone (DESIGN-COMPUTE §16.8): the
// folders that the person gave to their agents, and whether agents may write there. The app shows its OS's folder picker
// and passes on what was picked. A folder is given for reading; writing is a switch of its own. Files that an agent
// replaces or deletes ask for an approval each time, whatever the switch says.

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// How a folder stands: SidecarGivenFolderRow.StateId. The SidecarGivenFolderError* values right_lost, gone and away are the
// others: with the first two the person can choose it again, with the last they can try again.
const (
	// not looked at so far
	SidecarGivenFolderUnread = ""
	SidecarGivenFolderReady  = "ready"
)

// SidecarGivenFoldersSnapshot.ErrorId, "" for none.
const (
	// the change couldn't be kept, and nothing changed
	SidecarGivenFoldersNotSaved = "not_saved"
	// there are as many folders as a phone keeps
	SidecarGivenFoldersMany = "many"
)

// How long one folder has to answer how it stands.
const sidecarGivenFolderCheckTimeout = 20 * time.Second

type SidecarGivenFolderRow struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// whose it is, "" for the phone's own
	Place    string `json:"place"`
	CanWrite bool   `json:"can_write"`
	StateId  string `json:"state_id"`
	// a change of it is being kept
	IsBusy bool `json:"is_busy"`
}

type SidecarGivenFolderRowList struct {
	exportedList[*SidecarGivenFolderRow]
}

func NewSidecarGivenFolderRowList() *SidecarGivenFolderRowList {
	return &SidecarGivenFolderRowList{exportedList: *newExportedList[*SidecarGivenFolderRow]()}
}

// What the page draws. Immutable.
type SidecarGivenFoldersSnapshot struct {
	Version int64                      `json:"version"`
	Read    *SidecarReadState          `json:"read"`
	Rows    *SidecarGivenFolderRowList `json:"rows"`
	IsBusy  bool                       `json:"is_busy"`
	// a SidecarGivenFolders* value
	ErrorId string `json:"error_id"`
}

type SidecarGivenFoldersListener interface {
	GivenFoldersChanged()
}

// One folder as the source reads it. Immutable.
type sidecarGivenFolder struct {
	key      string
	name     string
	place    string
	canWrite bool
}

type sidecarGivenFoldersSource interface {
	read(ctx context.Context) ([]sidecarGivenFolder, error)
	// how each of them stands, by its key. It may rename one that was moved
	states(ctx context.Context) (map[string]string, error)
	// a new folder for key "", else the one of key chosen again
	give(key string, name string, place string, bookmark []byte) error
	setCanWrite(key string, canWrite bool) error
	remove(key string) error
}

// The snapshot's state. Immutable.
type sidecarGivenFoldersState struct {
	read    sidecarRead
	folders []sidecarGivenFolder
	states  map[string]string
	// the folder that a change is out for, and whether one is
	busyKey string
	isBusy  bool
	errorId string
}

type SidecarGivenFoldersViewController struct {
	*sidecarView[sidecarGivenFoldersState]
	source sidecarGivenFoldersSource
	reads  sidecarReader[sidecarGivenFoldersState, []sidecarGivenFolder]
	checks sidecarViewAsks
	sends  sidecarViewSends
}

// The folders of this phone that agents may use. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenGivenFoldersViewController(api *Api) *SidecarGivenFoldersViewController {
	return newSidecarGivenFoldersViewController(self.ctx, &sidecarGivenFoldersLocal{owner: self}, newSidecarViewMember(self, api), defaultSidecarViewSettings())
}

func newSidecarGivenFoldersViewController(
	ownerCtx context.Context,
	source sidecarGivenFoldersSource,
	member sidecarViewMember,
	settings *sidecarViewSettings,
) *SidecarGivenFoldersViewController {
	self := &SidecarGivenFoldersViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarGivenFoldersState{}, sidecarViewHooks[sidecarGivenFoldersState]{
		member: member,
		left: func(state *sidecarGivenFoldersState) {
			*state = sidecarGivenFoldersState{read: sidecarRead{hidden: SidecarReadNotAllowed}}
		},
		start: func() { self.reads.ask(false) },
	})
	self.reads = sidecarReader[sidecarGivenFoldersState, []sidecarGivenFolder]{
		view:   self.sidecarView,
		readOf: func(state *sidecarGivenFoldersState) *sidecarRead { return &state.read },
		read:   source.read,
		set: func(state *sidecarGivenFoldersState, folders []sidecarGivenFolder) bool {
			state.folders = folders
			return len(folders) == 0
		},
		done: func(err error) {
			if err == nil {
				self.check()
			}
		},
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until the answer closes.
func (self *SidecarGivenFoldersViewController) AddListener(listener SidecarGivenFoldersListener) Sub {
	return self.listen(listener.GivenFoldersChanged)
}

func (self *SidecarGivenFoldersViewController) GetSnapshot() *SidecarGivenFoldersSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot. The page is short, so it is whole whatever version the caller has.
func (self *SidecarGivenFoldersViewController) GetSnapshotSince(heldVersion int64) *SidecarGivenFoldersSnapshot {
	state, version, _ := self.since(heldVersion)
	snapshot := &SidecarGivenFoldersSnapshot{Version: version, Read: state.read.snapshot(), Rows: NewSidecarGivenFolderRowList(), IsBusy: state.isBusy, ErrorId: state.errorId}
	if state.read.hidden != "" {
		return snapshot
	}
	for _, folder := range state.folders {
		snapshot.Rows.Add(&SidecarGivenFolderRow{Key: folder.key, Name: folder.name, Place: folder.place, CanWrite: folder.canWrite,
			StateId: state.states[folder.key], IsBusy: state.isBusy && state.busyKey == folder.key})
	}
	return snapshot
}

// Reads the folders and how they stand again.
func (self *SidecarGivenFoldersViewController) Refresh() {
	self.do(func() { self.reads.ask(true) })
}

// A folder that the person picked just now, with its name and whose it is, "" for the phone's own.
func (self *SidecarGivenFoldersViewController) Add(name string, place string, bookmark []byte) {
	self.send("", func() error { return self.source.give("", name, place, bookmark) }, nil)
}

// The folder of key, as the person picked it once more.
func (self *SidecarGivenFoldersViewController) ChooseAgain(key string, name string, place string, bookmark []byte) {
	if key == "" {
		return
	}
	self.send(key, func() error { return self.source.give(key, name, place, bookmark) }, nil)
}

// Lets agents write in the folder too, or only read.
func (self *SidecarGivenFoldersViewController) SetCanWrite(key string, canWrite bool) {
	self.send(key, func() error { return self.source.setCanWrite(key, canWrite) }, func(folders []sidecarGivenFolder, i int) []sidecarGivenFolder {
		folders[i].canWrite = canWrite
		return folders
	})
}

// Takes the folder from the agents. Its files stay as they are.
func (self *SidecarGivenFoldersViewController) Remove(key string) {
	self.send(key, func() error { return self.source.remove(key) }, func(folders []sidecarGivenFolder, i int) []sidecarGivenFolder {
		return append(folders[:i], folders[i+1:]...)
	})
}

// The person has read what ErrorId says.
func (self *SidecarGivenFoldersViewController) DismissError() {
	self.do(func() { self.change(func(state *sidecarGivenFoldersState) { state.errorId = "" }) })
}

// Reads how the folders stand.
func (self *SidecarGivenFoldersViewController) check() {
	sidecarViewAsk(self.sidecarView, &self.checks, self.source.states, func(states map[string]string, err error) {
		if err == nil {
			self.change(func(state *sidecarGivenFoldersState) { state.states = states })
		}
	})
}

// Makes one change after the other. shown is what the page shows of it once it is kept, before it is read again.
func (self *SidecarGivenFoldersViewController) send(key string, write func() error, shown func(folders []sidecarGivenFolder, i int) []sidecarGivenFolder) {
	self.do(func() {
		self.change(func(state *sidecarGivenFoldersState) { state.busyKey, state.isBusy, state.errorId = key, true, "" })
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) { return struct{}{}, write() }, func(_ struct{}, err error) {
			self.change(func(state *sidecarGivenFoldersState) {
				if state.busyKey == key {
					state.busyKey, state.isBusy = "", false
				}
				switch {
				case errors.Is(err, sidecar.ErrGivenFolderMany):
					state.errorId = SidecarGivenFoldersMany
				case err != nil:
					state.errorId = SidecarGivenFoldersNotSaved
				case shown != nil:
					for i, folder := range state.folders {
						if folder.key == key {
							state.folders = shown(append([]sidecarGivenFolder{}, state.folders...), i)
							break
						}
					}
				}
			})
			self.reads.drop()
			self.reads.ask(false)
		})
	})
}

// The folders of this phone's own core.
type sidecarGivenFoldersLocal struct {
	owner *Sidecar
}

var errSidecarGivenFoldersNone = &sidecarReadError{state: SidecarReadUnavailable}

func (self *sidecarGivenFoldersLocal) read(ctx context.Context) ([]sidecarGivenFolder, error) {
	local, _ := self.owner.backends()
	if local == nil {
		return nil, errSidecarGivenFoldersNone
	}
	given, err := local.GivenFolders()
	if err != nil {
		return nil, err
	}
	folders := []sidecarGivenFolder{}
	for _, folder := range given {
		folders = append(folders, sidecarGivenFolder{key: folder.Id.String(), name: folder.Name, place: folder.Place, canWrite: folder.CanWrite})
	}
	return folders, nil
}

func (self *sidecarGivenFoldersLocal) states(ctx context.Context) (map[string]string, error) {
	local, _ := self.owner.backends()
	if local == nil {
		return nil, errSidecarGivenFoldersNone
	}
	given, err := local.GivenFolders()
	if err != nil {
		return nil, err
	}
	states := map[string]string{}
	statesLock := sync.Mutex{}
	checks := sync.WaitGroup{}
	for _, folder := range given {
		checks.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, sidecarGivenFolderCheckTimeout)
			defer cancel()
			state := SidecarGivenFolderReady
			switch err := local.CheckGivenFolder(ctx, folder); {
			case errors.Is(err, sidecar.ErrGivenFolderRight):
				state = SidecarGivenFolderErrorRight
			case errors.Is(err, sidecar.ErrGivenFolderGone):
				state = SidecarGivenFolderErrorGone
			case err != nil:
				state = SidecarGivenFolderErrorAway
			}
			statesLock.Lock()
			defer statesLock.Unlock()
			states[folder.Id.String()] = state
		})
	}
	checks.Wait()
	return states, ctx.Err()
}

func (self *sidecarGivenFoldersLocal) change(key string, change func(local *sidecar.Sidecar, folderId sidecar.Id) error) error {
	local, _ := self.owner.backends()
	if local == nil {
		return errSidecarGivenFoldersNone
	}
	folderId := sidecar.Id{}
	if key != "" {
		var err error
		if folderId, err = sidecar.ParseId(key); err != nil {
			return err
		}
	}
	return change(local, folderId)
}

func (self *sidecarGivenFoldersLocal) give(key string, name string, place string, bookmark []byte) error {
	return self.change(key, func(local *sidecar.Sidecar, folderId sidecar.Id) error {
		_, err := local.GiveFolder(folderId, name, place, bookmark)
		return err
	})
}

func (self *sidecarGivenFoldersLocal) setCanWrite(key string, canWrite bool) error {
	return self.change(key, func(local *sidecar.Sidecar, folderId sidecar.Id) error {
		return local.SetGivenFolderCanWrite(folderId, canWrite)
	})
}

func (self *sidecarGivenFoldersLocal) remove(key string) error {
	return self.change(key, func(local *sidecar.Sidecar, folderId sidecar.Id) error { return local.TakeGivenFolder(folderId) })
}
