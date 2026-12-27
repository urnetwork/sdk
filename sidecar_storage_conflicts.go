//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_conflicts.go -- Account > Storage > Changes that aren't in the storage: files that were changed on this
// device while the device that holds the storage was away, and that changed there too, or that the storage refused for good.
// What was written here is nowhere else, so it stays until the person decides (sidecar_storage_conflicts_view_controller.go;
// sidecar DESIGN.md §11.11, DESIGN-UI.md T45, owner decision 1466).

// Why a change isn't in the storage (SidecarStorageConflict.ReasonId).
const (
	// the file changed there too: the person takes a version
	SidecarStorageConflictReasonChanged = "changed"
	// the storage refused it for good: the person saves it as a file (SaveVersions), or deletes it
	SidecarStorageConflictReasonNotAllowed     = "not_allowed"
	SidecarStorageConflictReasonRepositoryGone = "repository_gone"
	SidecarStorageConflictReasonNoRoom         = "no_room"
	SidecarStorageConflictReasonNotStorable    = "not_storable"
	// it couldn't be sent, after several tries
	SidecarStorageConflictReasonFailed = "failed"
	// any other
	SidecarStorageConflictReasonRefused = "refused"
)

// What the person takes (SettleConflict).
const (
	// this device's version over the other, which stays among the file's old versions unless KeepsNoOldVersions
	SidecarStorageConflictTakeMine = "mine"
	// the other version. This device's is deleted, and can't be brought back
	SidecarStorageConflictTakeTheirs = "theirs"
	// the other stays, and this device's goes beside it as a file of its own
	SidecarStorageConflictTakeBoth = "both"
	// a change that the storage refused is deleted here, and can't be brought back
	SidecarStorageConflictTakeDelete = "delete"
)

// Why nothing was done (SidecarStorageConflict.ErrorId). What was written here is still there, but for unsure.
const (
	SidecarStorageConflictErrorNone = ""
	// the file changed again, and the row shows its newest versions: the person looks once more
	SidecarStorageConflictErrorMoved = "moved"
	// a newer change of the file still waits to be sent
	SidecarStorageConflictErrorWaits = "waits"
	// the device that holds the storage is offline
	SidecarStorageConflictErrorHolderOffline = "holder_offline"
	// the folder isn't there, or nothing can be written to it
	SidecarStorageConflictErrorFolder = "folder"
	// the answer was lost: the list says what stands
	SidecarStorageConflictErrorUnsure = "unsure"
	SidecarStorageConflictErrorFailed = "failed"
)

// What a version says, as far as the page shows it (SidecarStorageConflictVersion.TextStateId).
const (
	// not asked for, or not to be had here: SaveVersions writes both as files
	SidecarStorageConflictTextNone    = ""
	SidecarStorageConflictTextReading = "reading"
	SidecarStorageConflictTextShown   = "shown"
	// it is no text, or a long one
	SidecarStorageConflictTextOther  = "other"
	SidecarStorageConflictTextFailed = "failed"
)

// One of a file's two versions.
type SidecarStorageConflictVersion struct {
	// this device's, else the one in the storage
	Here bool `json:"here"`
	// who wrote the one in the storage, "" for not known: "Another device"
	DeviceName string `json:"device_name"`
	// 0 for not known
	AtMillis int64 `json:"at_millis"`
	// of this device's alone, 0 for the other
	ByteCount int64 `json:"byte_count"`
	// this version deletes the file
	Removed bool `json:"removed"`
	// an agent made it on this device
	ByAgent bool `json:"by_agent"`
	// a SidecarStorageConflictText* value, and the text once it is shown
	TextStateId string `json:"text_state_id"`
	Text        string `json:"text"`
}

// A file whose change here isn't in the storage.
type SidecarStorageConflict struct {
	// what the calls take
	Key string `json:"key"`
	// what the person sees of it: SettleConflict does nothing for an older one
	VersionKey string `json:"version_key"`
	Name       string `json:"name"`
	// "" at the top
	FolderPath string `json:"folder_path"`
	// a SidecarStorageConflictReason* value
	ReasonId string                         `json:"reason_id"`
	Mine     *SidecarStorageConflictVersion `json:"mine"`
	// of a changed file alone: nil where it can't be read now, and TheirsOffline says that its device is offline
	Theirs        *SidecarStorageConflictVersion `json:"theirs"`
	TheirsOffline bool                           `json:"theirs_offline"`
	// the other version is not kept once this device's is written over it
	KeepsNoOldVersions bool `json:"keeps_no_old_versions"`
	// what is offered, and no more
	CanTakeMine   bool `json:"can_take_mine"`
	CanTakeTheirs bool `json:"can_take_theirs"`
	CanTakeBoth   bool `json:"can_take_both"`
	CanDelete     bool `json:"can_delete"`
	// there is a version to write as a file
	CanSave bool `json:"can_save"`
	// what is being done, a SidecarStorageConflictTake* value, "" for nothing
	TakingId string `json:"taking_id"`
	// both are being written as files
	Saving bool `json:"saving"`
	// a SidecarStorageConflictError* value
	ErrorId string `json:"error_id"`
	// the files that SaveVersions made, this device's version first; one that deletes the file, or can't be read, has none
	SavedPaths *StringList `json:"saved_paths"`
}

type SidecarStorageConflictList struct {
	exportedList[*SidecarStorageConflict]
}

func NewSidecarStorageConflictList() *SidecarStorageConflictList {
	return &SidecarStorageConflictList{exportedList: *newExportedList[*SidecarStorageConflict]()}
}

// What the last choice did, until ClearConflictDone.
type SidecarStorageConflictDone struct {
	// the file that the person chose about
	Name string `json:"name"`
	// a SidecarStorageConflictTake* value
	TakenId string `json:"taken_id"`
	// the copy's name for both
	CopyName string `json:"copy_name"`
	// the storage's device went away again: it is sent once that is back
	Waits bool `json:"waits"`
}

// The page as it is now.
type SidecarStorageConflictsSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// in the order that the changes were made here
	Rows *SidecarStorageConflictList `json:"rows"`
	Done *SidecarStorageConflictDone `json:"done"`
}

// Hears that the snapshot changed, on any goroutine.
type SidecarStorageConflictsListener interface {
	StorageConflictsChanged()
}
