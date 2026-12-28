//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_old_versions.go -- what the page of the old versions of files draws (sidecar_old_versions_view_controller.go):
// Account > Storage > Old versions, where a person makes room.
//
// Names and paths are other people's words too in a Team: draw them as text, and put them into no log and no notification.

// When a deletion runs (SidecarOldVersionsChoice.WhenId). Keep these untyped so gomobile exports them on every app platform.
const (
	// the person has not said: nothing is chosen for them
	SidecarOldVersionsWhenNone = ""
	// in seven days, and until a minute before it can be stopped
	SidecarOldVersionsWhenWeek = "week"
	// at once, and it can't be stopped
	SidecarOldVersionsWhenNow = "now"
)

// What a deletion leaves (SidecarOldVersionsChoice.StayIds). Where one isn't known to the app, Delete isn't offered.
const (
	// small files can't be opened, but aren't deleted; with what to do for a password or a key
	SidecarOldVersionsStaySmallFiles = "small_files"
	// a device that keeps full copies still has the content until it catches up
	SidecarOldVersionsStayFullCopies = "full_copies"
	// the same if there is one: this device can't tell
	SidecarOldVersionsStayMayFullCopies = "may_full_copies"
	SidecarOldVersionsStayOffline       = "offline_devices"
	SidecarOldVersionsStayUndoCopies    = "undo_copies"
)

// Where a deletion stands (SidecarOldVersionsDeletion.StateId).
const (
	SidecarOldVersionsStatePending = "pending"
	SidecarOldVersionsStateRunning = "running"
	SidecarOldVersionsStateDone    = "done"
	SidecarOldVersionsStateStopped = "stopped"
	// the server refused it, and nothing was deleted
	SidecarOldVersionsStateRefused = "refused"
	// its time passed, and nobody can say yet whether it ran
	SidecarOldVersionsStateUnsure = "unsure"
)

// Why something wasn't done (the ErrorId of a choice and of a deletion), "" for nothing.
const (
	SidecarOldVersionsErrorNone = ""
	// the files changed since the check, or it is too old: it is made again
	SidecarOldVersionsErrorChanged = "changed"
	// the deletion no longer waits
	SidecarOldVersionsErrorGone = "gone"
	// the device that holds the network's storage is away
	SidecarOldVersionsErrorHolderOffline = "holder_offline"
	// too many checks or deletions today
	SidecarOldVersionsErrorLimit = "limit"
	// an admin keeps every version there
	SidecarOldVersionsErrorLocked = "locked"
	// this device may not delete old versions there
	SidecarOldVersionsErrorNotAllowed = "not_allowed"
	// there are no old versions of it that can be deleted
	SidecarOldVersionsErrorNothing = "nothing"
	// the storage is full, and the deletion itself needs a little room for this file
	SidecarOldVersionsErrorStorageFull = "storage_full"
	// one file has more old versions than one deletion takes
	SidecarOldVersionsErrorTooLarge = "too_large"
	// it is about to run, or ran
	SidecarOldVersionsErrorTooLate = "too_late"
	// what was typed isn't the name
	SidecarOldVersionsErrorTyped       = "typed"
	SidecarOldVersionsErrorUnavailable = "unavailable"
	// the file's history can't be followed to its beginning
	SidecarOldVersionsErrorUnfollowed = "unfollowed"
	// the browser's passkey didn't confirm it
	SidecarOldVersionsErrorUnlock = "unlock"
	// the answer was lost: the list of deletions says what stands
	SidecarOldVersionsErrorUnsure = "unsure"
	SidecarOldVersionsErrorFailed = "failed"
)

// A repository of files where this device may delete old versions.
type SidecarOldVersionsPlace struct {
	Key string `json:"key"`
	// "" where nobody named it: then ShortId tells it from others
	Name    string `json:"name"`
	ShortId string `json:"short_id"`
	// an admin keeps every version there, so nothing can be deleted
	Locked bool `json:"locked"`
}

type SidecarOldVersionsPlaceList struct {
	exportedList[*SidecarOldVersionsPlace]
}

func NewSidecarOldVersionsPlaceList() *SidecarOldVersionsPlaceList {
	return &SidecarOldVersionsPlaceList{exportedList: *newExportedList[*SidecarOldVersionsPlace]()}
}

// A file with old versions, or a folder with such files.
type SidecarOldVersionsRow struct {
	// what Choose and OpenFolder take
	Path string `json:"path"`
	// its last part
	Name     string `json:"name"`
	IsFolder bool   `json:"is_folder"`
	// a folder's files that have old versions; 0 for a file, and where they weren't counted
	FileCount int64 `json:"file_count"`
	// 0 where they weren't counted
	VersionCount int64 `json:"version_count"`
	// the most its old versions take
	ByteCount int64 `json:"byte_count"`
	// the file itself was deleted, or each file of the folder
	Removed bool `json:"removed"`
	// others of its old versions are being deleted, or will be
	Dropping bool `json:"dropping"`
}

type SidecarOldVersionsRowList struct {
	exportedList[*SidecarOldVersionsRow]
}

func NewSidecarOldVersionsRowList() *SidecarOldVersionsRowList {
	return &SidecarOldVersionsRowList{exportedList: *newExportedList[*SidecarOldVersionsRow]()}
}

// The place that is open, in one of its folders.
type SidecarOldVersionsFolder struct {
	Place *SidecarOldVersionsPlace `json:"place"`
	Read  *SidecarReadState        `json:"read"`
	// whether the old versions were counted. Where not, the rows are what the folder holds now, with no counts, and a file
	// that was deleted isn't among them
	Counted bool `json:"counted"`
	// "" is the top
	Path string `json:"path"`
	// where up leads, "" also from the top
	ParentPath string `json:"parent_path"`
	// the most that the old versions of the folder take
	ByteCount int64 `json:"byte_count"`
	// the most first
	Rows    *SidecarOldVersionsRowList `json:"rows"`
	HasMore bool                       `json:"has_more"`
}

// One file of a check.
type SidecarOldVersionsCheckedFile struct {
	Path         string `json:"path"`
	VersionCount int64  `json:"version_count"`
	Removed      bool   `json:"removed"`
}

type SidecarOldVersionsCheckedFileList struct {
	exportedList[*SidecarOldVersionsCheckedFile]
}

func NewSidecarOldVersionsCheckedFileList() *SidecarOldVersionsCheckedFileList {
	return &SidecarOldVersionsCheckedFileList{exportedList: *newExportedList[*SidecarOldVersionsCheckedFile]()}
}

// What the person chose, and what deleting its old versions would do.
type SidecarOldVersionsChoice struct {
	Path     string `json:"path"`
	IsFolder bool   `json:"is_folder"`
	// the check is under way
	Checking bool `json:"checking"`
	// a SidecarOldVersionsError* value
	ErrorId string `json:"error_id"`
	// a part of the folder was deleted, or waits to be, before the error
	Partly bool `json:"partly"`
	// "" until the check answered, and once it can't be used any more: the rest is empty then
	CheckKey     string                             `json:"check_key"`
	Files        *SidecarOldVersionsCheckedFileList `json:"files"`
	FileCount    int64                              `json:"file_count"`
	VersionCount int64                              `json:"version_count"`
	// 0 for not known
	OldestAtMillis int64 `json:"oldest_at_millis"`
	NewestAtMillis int64 `json:"newest_at_millis"`
	// the room it makes, about a day after it ran
	FreedByteCount int64 `json:"freed_byte_count"`
	// of what it lists: what a version that is kept has too
	SharedByteCount int64 `json:"shared_byte_count"`
	// and what stays in storage, unreadable: small files, and what is packed with others
	KeptByteCount int64 `json:"kept_byte_count"`
	// changes to deleted files that were made on this device and never got into the storage: they go too, and no other
	// device has them. A sentence before the button while it is over 0
	UnsentCount int64 `json:"unsent_count"`
	// SidecarOldVersionsStay* values, each a sentence before the button
	StayIds *StringList `json:"stay_ids"`
	// a SidecarOldVersionsWhen* value
	WhenId string `json:"when_id"`
	// what the person types
	ConfirmName string `json:"confirm_name"`
	// what they type besides for now, "" else
	ConfirmWord string `json:"confirm_word"`
	Deleting    bool   `json:"deleting"`
}

// The last deletion, until ClearDone.
type SidecarOldVersionsDone struct {
	Path string `json:"path"`
	// it runs at once; else at RunsAtMillis, and can be stopped until then
	Now          bool  `json:"now"`
	RunsAtMillis int64 `json:"runs_at_millis"`
	// small files among it stay in storage, unreadable
	SmallFilesStay bool `json:"small_files_stay"`
}

// A deletion of the open place.
type SidecarOldVersionsDeletion struct {
	Key string `json:"key"`
	// a SidecarOldVersionsState* value
	StateId      string `json:"state_id"`
	RunsAtMillis int64  `json:"runs_at_millis"`
	CanStop      bool   `json:"can_stop"`
	// 0 until it ran
	FreedByteCount int64 `json:"freed_byte_count"`
	// the first files it takes, and how many more; none that this device can't name
	Paths         *StringList `json:"paths"`
	MorePathCount int64       `json:"more_path_count"`
	Stopping      bool        `json:"stopping"`
	// why it wasn't stopped, a SidecarOldVersionsError* value
	ErrorId string `json:"error_id"`
}

type SidecarOldVersionsDeletionList struct {
	exportedList[*SidecarOldVersionsDeletion]
}

func NewSidecarOldVersionsDeletionList() *SidecarOldVersionsDeletionList {
	return &SidecarOldVersionsDeletionList{exportedList: *newExportedList[*SidecarOldVersionsDeletion]()}
}

// The page as it is now.
type SidecarOldVersionsSnapshot struct {
	Version int64 `json:"version"`
	// the places
	Read   *SidecarReadState            `json:"read"`
	Places *SidecarOldVersionsPlaceList `json:"places"`
	// a place may be missing
	PlacesUnread bool `json:"places_unread"`
	// this device opens a git repository: the sentence that its old versions can't be deleted here
	HasGit bool `json:"has_git"`
	// nil while the places are shown
	Folder *SidecarOldVersionsFolder `json:"folder"`
	// nil while nothing is chosen
	Choice *SidecarOldVersionsChoice `json:"choice"`
	Done   *SidecarOldVersionsDone   `json:"done"`
	// the open place's, the newest first
	Deletions *SidecarOldVersionsDeletionList `json:"deletions"`
	// they couldn't be read: one that waits may be missing
	DeletionsUnread bool `json:"deletions_unread"`
}

// Hears that the snapshot changed, on any goroutine.
type SidecarOldVersionsListener interface {
	OldVersionsChanged()
}
