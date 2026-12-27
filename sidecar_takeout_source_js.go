//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_takeout_source_js.go -- a readable copy on ur.io's page. No page has a folder that the core could write to: each
// file is made in the Worker's own room, and the page takes it (file_take), puts it into the folder that the person picked
// or saves it as a download, and says so (FileSaved). The copy waits meanwhile.
//
//	yes      the person's key, in the key origin's own sheet, which says what is copied (sidecar's takeout_page.go). The
//	         page has no part in it. A browser that holds no key makes no copy (SidecarSaveNoKey)
//	logins   never: a page may not have a password
//	goes on  in the same Worker alone, which knows what the page has. After it a copy begins anew

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The Worker's room for the files of a copy. Safe for concurrent use.
type SidecarPageTakeout interface {
	// names this Worker's room: another one has other files
	Id() string
	// the largest ZIP file
	PartByteCount() int64
	// The folder that a copy writes into. anew removes what an earlier copy left there, and forgets its files.
	Folder(anew bool) (sidecar.StorageFolder, error)
	// The file that waits for the page, nil for none, and that the page saved it.
	Waiting() *SidecarTakeoutFile
	Saved(key string)
	// ends the wait of a copy that was cancelled
	Cancelled()
	// calls changed when another file waits, until remove
	AddCallback(changed func()) (remove func())
}

// Gives the copies their room, nil for a Worker that has none. Set it before the first screen opens.
func (self *Sidecar) SetPageTakeout(takeout SidecarPageTakeout) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pageTakeout = takeout
}

func (self *sidecarTakeoutCoreSource) files() SidecarPageTakeout {
	self.owner.stateLock.Lock()
	defer self.owner.stateLock.Unlock()
	return self.owner.pageTakeout
}

// See sidecarTakeoutSource.
func (self *sidecarTakeoutCoreSource) host() sidecarTakeoutHost {
	host := sidecarTakeoutHost{noLogins: true}
	if files := self.files(); files != nil {
		host.partByteCount = files.PartByteCount()
	}
	return host
}

// See sidecarTakeoutSource.
func (self *sidecarTakeoutCoreSource) canGoOn(copy *sidecar.TakeoutCopy) bool {
	files := self.files()
	return files != nil && files.Id() == copy.PlaceId
}

func (self *sidecarTakeoutCoreSource) cancelled() {
	if files := self.files(); files != nil {
		files.Cancelled()
	}
}

func (self *sidecarTakeoutCoreSource) followFiles(ctx context.Context, changed func()) {
	if files := self.files(); files != nil {
		context.AfterFunc(ctx, files.AddCallback(changed))
	}
}

// See sidecarTakeoutSource.
func (self *sidecarTakeoutCoreSource) waiting() *SidecarTakeoutFile {
	if files := self.files(); files != nil {
		return files.Waiting()
	}
	return nil
}

// See sidecarTakeoutSource.
func (self *sidecarTakeoutCoreSource) saved(key string) {
	if files := self.files(); files != nil {
		files.Saved(key)
	}
}

// Whatever the person picked, the page writes it: the core has the Worker's room. A copy that goes on finds its files
// there by the room's id.
func (self *sidecarTakeoutCoreSource) placeOf(takeout *sidecar.Takeout, dir string, name string) (*sidecar.TakeoutPlace, error) {
	files := self.files()
	if files == nil {
		return nil, &sidecarTakeoutRefusal{id: SidecarTakeoutErrorUnavailable}
	}
	standing, err := takeout.Standing(self.owner.ctx)
	if err != nil {
		return nil, sidecarTakeoutRefusalOf(err)
	}
	stopped := standing.Copy != nil && standing.Copy.PlaceId == files.Id()
	folder, err := files.Folder(!stopped)
	if err != nil {
		return nil, &sidecarTakeoutRefusal{id: SidecarTakeoutErrorNoRoom}
	}
	return &sidecar.TakeoutPlace{Folder: folder, Id: files.Id(), Name: name, ArchiveByteCount: files.PartByteCount()}, nil
}

// Asks in the key origin's own sheet, over the size that the core counted. The page can't answer it, nor word it.
func (self *sidecarTakeoutCoreSource) consent(ctx context.Context, takeout *sidecar.Takeout, ask *sidecarTakeoutAsk, goesOn bool) (sidecar.TakeoutConsent, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return "", errSidecarViewUnavailable
	}
	if !self.owner.pagePresenceHeld() {
		return "", &sidecarTakeoutRefusal{id: SidecarSaveNoKey}
	}
	consent, err := core.ConfirmTakeout(ctx, &sidecar.TakeoutConfirmArgs{GoesOn: goesOn})
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &sidecarTakeoutRefusal{id: SidecarTakeoutErrorUnlock}
	}
	return consent, nil
}

// The page's Worker has the core, and no daemon.
func (self *sidecarTakeoutCoreSource) remoteStanding(ctx context.Context) (*sidecar.TakeoutStanding, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarTakeoutCoreSource) remoteMeasure(ctx context.Context) error {
	return errSidecarViewUnavailable
}

func (self *sidecarTakeoutCoreSource) remoteRoom(ctx context.Context, ask *sidecarTakeoutAsk) (*sidecar.TakeoutRoom, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarTakeoutCoreSource) remoteBegin(ctx context.Context, ask *sidecarTakeoutAsk) error {
	return errSidecarViewUnavailable
}

func (self *sidecarTakeoutCoreSource) remoteGoOn(ctx context.Context, ask *sidecarTakeoutAsk) error {
	return errSidecarViewUnavailable
}

func (self *sidecarTakeoutCoreSource) remoteCancel(ctx context.Context) error {
	return errSidecarViewUnavailable
}

func (self *sidecarTakeoutCoreSource) remoteClear(ctx context.Context, stopped bool) error {
	return errSidecarViewUnavailable
}
