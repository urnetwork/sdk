//go:build !ios_extension && !js

package sdk

// sidecar_storage_view.go -- Storage() as its screens' controllers read it: the
// state as it was last read, typed, with nothing of it encoded or copied. What
// it points at is never written again.

import (
	"context"
	"sync"
)

// The storage's area (Sidecar.Areas).
const sidecarStorageAreaId = "storage"

// The storage as last read.
type sidecarStorageView struct {
	sidecarStorageState
	// the export's folder, which State does not say, "" for none
	exportDir string
	// the app gave a way to put a phone's store into the phone's backup
	backupHosted bool
	// that way was used since, for a store in the backup or out of it as
	// BackupApplied says
	backupTold bool
	// the device is a phone
	phone     bool
	nowMillis int64
}

// The part that could not be read, nil where it was.
func (self *sidecarStorageView) unread(part string) *sidecarStorageUnavailable {
	for _, unavailable := range self.Unavailable {
		if unavailable.Part == part && !unavailable.isAnswer() {
			return unavailable
		}
	}
	return nil
}

// Why a part could not be read, as a read's error; nil where it was.
func (self *sidecarStorageView) readError(part string) error {
	unread := self.unread(part)
	switch {
	case unread == nil:
		return nil
	case unread.offline:
		return &sidecarReadError{offline: true, cause: unread.cause}
	}
	return &sidecarReadError{id: unread.Code, cause: unread.cause}
}

func (self *SidecarStorage) view() *sidecarStorageView {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	view := &sidecarStorageView{
		sidecarStorageState: self.toldWithLock(),
		backupHosted:        self.backupHost != nil,
		backupTold:          self.backupApplied,
		phone:               self.phone,
		nowMillis:           self.now().UnixMilli(),
	}
	if self.export != nil {
		view.exportDir = self.export.dir
	}
	return view
}

// Reads every part again, and waits for a read to end. One that ran already may
// end first; what the one after it finds is heard as a change.
func (self *SidecarStorage) refresh(ctx context.Context) error {
	ended := self.readMonitor.NotifyChannel()
	self.Refresh()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-self.ctx.Done():
		return errSidecarStorageClosed
	case <-ended:
		return nil
	}
}

// The storage of one Sidecar for its screens' controllers, on its core or its
// daemon.
type sidecarStorageCoreSource struct {
	owner *Sidecar
}

// Calls changed at each change of the storage, and once it opens, until ctx
// ends. A core opens it as it starts, which its areas tell of.
func (self *sidecarStorageCoreSource) follow(ctx context.Context, changed func()) {
	hears := &sidecarStorageHears{owner: self.owner, changed: changed}
	areas := self.owner.AddAreasListener(hears)
	hears.followStorage()
	context.AfterFunc(ctx, func() {
		areas.Close()
		hears.close()
	})
	changed()
}

// Hears a Sidecar for one controller of its storage.
type sidecarStorageHears struct {
	owner   *Sidecar
	changed func()

	stateLock sync.Mutex
	sub       Sub
	closed    bool
}

func (self *sidecarStorageHears) OnAreasChanged(areasJson string) {
	self.followStorage()
	self.changed()
}

func (self *sidecarStorageHears) OnStorageChanged() {
	self.changed()
}

// Follows the storage once there is one.
func (self *sidecarStorageHears) followStorage() {
	storage := self.owner.Storage()
	if storage == nil {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.closed && self.sub == nil {
		self.sub = storage.AddListener(self)
	}
}

func (self *sidecarStorageHears) close() {
	sub := func() Sub {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		return self.sub
	}()
	if sub != nil {
		sub.Close()
	}
}

// The storage as it was last read, nil before its first read ended. With a view
// an error says that its status is an older one.
func (self *sidecarStorageCoreSource) now() (*sidecarStorageView, error) {
	storage := self.owner.Storage()
	if storage == nil {
		// it opens as the core starts, unless its area is off here
		areas, err := self.owner.areas()
		if err != nil {
			return nil, err
		}
		for _, area := range sidecarShellAreasOf(areas) {
			if area.Id == sidecarStorageAreaId && (area.StateId == SidecarShellAreaOff || area.StateId == SidecarShellAreaNotBuilt) {
				return nil, &sidecarReadError{state: SidecarReadUnavailable, id: area.ReasonId}
			}
		}
		return nil, nil
	}
	view := storage.view()
	err := view.readError(sidecarStoragePartStatus)
	if view.Status == nil {
		return nil, err
	}
	return view, err
}

func (self *sidecarStorageCoreSource) refresh(ctx context.Context) error {
	storage := self.owner.Storage()
	if storage == nil {
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	return storage.refresh(ctx)
}

// Whether this device is an Owner's: false where that could not be read.
func (self *sidecarStorageCoreSource) owns(ctx context.Context) (bool, error) {
	storage := self.owner.Storage()
	if storage == nil {
		return false, nil
	}
	reader, ok := storage.backend.(sidecarStorageOwnerReader)
	return ok && reader.ownerDevice(ctx), nil
}

// The answer of an act of the storage, or ctx's end before it came.
func (self *sidecarStorageCoreSource) act(ctx context.Context, act func(storage *SidecarStorage, callback SidecarResultCallback)) (*SidecarResult, error) {
	storage := self.owner.Storage()
	if storage == nil {
		return nil, errSidecarStorageClosed
	}
	answers := make(sidecarViewAnswers, 1)
	act(storage, answers)
	return answers.wait(ctx)
}
