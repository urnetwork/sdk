//go:build !ios_extension

package sdk

// sidecar_storage_notice.go -- what the storage's pages say of an act that did not
// go through.

// How the last act went, where that is not to be seen
// (SidecarStorageSnapshot.NoticeId, SidecarStorageMoveSnapshot.NoticeId).
const (
	SidecarStorageNoticeNone = ""
	// it was refused, and NoticeText says why
	SidecarStorageNoticeRefused = "refused"
	// it may have been done: what is shown once read again says
	SidecarStorageNoticeCheck = "check"
	// nothing was done: it asks for the person's unlock, and no window of this computer
	// can ask for its password (as SidecarSetUpErrorNoUnlock)
	SidecarStorageNoticeNoUnlock = "no_unlock"
	// nothing was done: it asks for the approval key of the browser that ur.io runs in, which has none (as
	// SidecarSaveNoKey). The person makes one there and presses again
	SidecarStorageNoticeNoKey = "presence"
	// nothing changed: URnetwork's servers know another device as the one with the storage, which OtherHolder asks about. The
	// words stand once the person said that they still have it (storage_other_holder_kept)
	SidecarStorageNoticeOtherHolder = "other_holder"
)

// The refusal of an act that the person closed the prompt of: nothing was done, and
// they know it.
const sidecarStorageCodeNotUnlocked = "not_unlocked"

// sidecar's StorageRefusalOtherHolder.
const sidecarStorageCodeOtherHolder = "STORAGE_OTHER_HOLDER"

// What to say of an act by its answer: nothing of one that was done.
func sidecarStorageNoticeOf(result *SidecarResult, err error) (noticeId string, text string) {
	switch {
	case err == nil && result != nil && (result.Code == SidecarStorageNoticeNoUnlock || result.Code == SidecarStorageNoticeNoKey):
		return result.Code, ""
	case err == nil && result != nil && result.Code == sidecarStorageCodeNotUnlocked:
		return SidecarStorageNoticeNone, ""
	case err == nil && result != nil && result.Code == sidecarStorageCodeOtherHolder:
		return SidecarStorageNoticeOtherHolder, ""
	case err != nil || result == nil || result.Code == SidecarCodeUnavailable:
		return SidecarStorageNoticeCheck, ""
	case result.Ok:
		return SidecarStorageNoticeNone, ""
	}
	return SidecarStorageNoticeRefused, sidecarShownText(result.Message)
}
