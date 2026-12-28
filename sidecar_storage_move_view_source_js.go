//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_storage_move_view_source_js.go -- the move of the network's storage in ur.io's
// page Worker, in a browser that is one of the network's devices. ur.io has two page
// programs, and what drives a move is theirs (newSidecarStorageMovePageSource): the one
// that every browser runs moves nothing (sidecar_storage_move_view_source_part_js.go),
// and the one that has the storage service too moves the storage that this browser holds
// (sidecar_storage_move_view_source_whole_js.go).

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// Opens the move of the network's storage.
func (self *Sidecar) OpenStorageMoveViewController(api *Api) *SidecarStorageMoveViewController {
	return newSidecarStorageMoveViewController(
		self.ctx,
		newSidecarViewMember(self, api),
		newSidecarStorageMovePageSource(self),
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

// The person closed the passkey's prompt, which they know: no notice says it again. A browser that has no approval key
// says that, for the person to make one.
func sidecarStorageMovePresenceError(err error) error {
	switch {
	case errors.Is(err, errSidecarPresenceRefused), sidecarPresenceIdOf(err) == SidecarPresenceKeyRefused:
		return &sidecar.StorageRefusalError{Code: sidecarStorageCodeNotUnlocked, Message: "the passkey wasn't used"}
	case errors.Is(err, errSidecarPresenceNoSigner):
		return &sidecar.StorageRefusalError{Code: SidecarStorageNoticeNoKey, Message: "this browser has no approval key"}
	case errors.Is(err, sidecar.ErrSidecarActPresence):
		return &sidecar.StorageRefusalError{Code: sidecar.StorageRefusalRefused, Message: "the passkey didn't sign it"}
	}
	return err
}

// Why ur.io's page program that can move a storage doesn't run in the place of this one.
type SidecarPageWholeWord string

const (
	// it is on its way: the page starts anew with it
	SidecarPageWholeStarts SidecarPageWholeWord = ""
	// this release of ur.io has none
	SidecarPageWholeNone SidecarPageWholeWord = "none"
	// it couldn't be fetched now
	SidecarPageWholeOffline SidecarPageWholeWord = "offline"
	// ur.io has a newer release than this page, which has to be loaded again
	SidecarPageWholeOutdated SidecarPageWholeWord = "unverified"
	// this browser hasn't the room for it and for what the person stores here
	SidecarPageWholeRoom SidecarPageWholeWord = "room"
	// it was fetched and didn't start here
	SidecarPageWholeFailed SidecarPageWholeWord = "failed"
)

// Has the page Worker run the page program that can move a storage from now on, for as
// long as this browser's storage needs it, or the smaller one again. Safe for concurrent
// use.
type SidecarPageWhole interface {
	// What Run loads, for the page to say before: 0 where this release has no such program.
	LoadByteCount() int64
	// It was run here and didn't start, so the smaller one came back.
	Failed() bool
	// Fetches and checks that program first, and starts the page anew only with it at hand.
	// heldByteCount is what the person stores here: where there is no room for both, nothing
	// is fetched, and missingByteCount says how much is missing.
	Run(ctx context.Context, heldByteCount int64) (word SidecarPageWholeWord, missingByteCount int64)
	// Lets the next start run the smaller program. Nothing starts anew.
	Leave()
}

// Gives the move's page the Worker's way to its other program. Set it before the first
// screen opens.
func (self *Sidecar) SetPageWhole(whole SidecarPageWhole) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.whole = whole
}

func (self *Sidecar) pageWhole() SidecarPageWhole {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.whole
}
