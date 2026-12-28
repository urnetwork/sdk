//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_takeout.go -- Account > Storage > Take everything out: a readable, whole copy of what a person has, for every
// network, also after its plan ended (sidecar's takeout.go; owner decisions 1497, 1500 to 1502). It is something else than
// Export, which is sealed. What is drawn is here, and what is done in sidecar_takeout_view_controller.go.

// Where the copy stands (SidecarTakeoutSnapshot.StateId), "" while that isn't known. Keep these untyped so gomobile exports
// them on every app platform.
const (
	// nothing goes on, and nothing is counted yet
	SidecarTakeoutStateIdle     = "idle"
	SidecarTakeoutStateCounting = "counting"
	SidecarTakeoutStateReady    = "ready"
	SidecarTakeoutStateRunning  = "running"
	// it runs, and nothing can be reached: it goes on by itself
	SidecarTakeoutStateWaiting = "waiting"
	SidecarTakeoutStateStopped = "stopped"
	SidecarTakeoutStateDone    = "done"
)

// The parts of a copy (SidecarTakeoutPart.PartId), in its order. One that an app doesn't know is left out.
const (
	SidecarTakeoutPartFiles        = "files"
	SidecarTakeoutPartRepositories = "repositories"
	SidecarTakeoutPartMail         = "mail"
	SidecarTakeoutPartLogins       = "logins"
	SidecarTakeoutPartSessions     = "sessions"
	SidecarTakeoutPartPrograms     = "programs"
	SidecarTakeoutPartSettings     = "settings"
)

// What isn't in the copy, and why (SidecarTakeoutLeft.LeftId). One that an app doesn't know is left out.
const (
	// older versions of files
	SidecarTakeoutLeftOldVersions = "old_versions"
	// folders that this device can't open
	SidecarTakeoutLeftElsewhere = "elsewhere"
	// mail that another device receives and keeps
	SidecarTakeoutLeftMailElsewhere = "mail_elsewhere"
	SidecarTakeoutLeftCalendars     = "calendars"
	SidecarTakeoutLeftPasskeys      = "passkeys"
	// saved logins: not asked for, or not to be had here
	SidecarTakeoutLeftLogins     = "logins"
	SidecarTakeoutLeftLoginsHere = "logins_here"
	// the Team's things, which its Owner's copy has
	SidecarTakeoutLeftTeam = "team"
	// what others in the Team keep to themselves, and this member could open
	SidecarTakeoutLeftMembers = "members"
	// what of the Team its Owner can't open: whoever made it has it in their copy
	SidecarTakeoutLeftTeamClosed = "team_closed"
	// the mail of a Team's groups that this person isn't in
	SidecarTakeoutLeftGroups = "groups"
	// branches that single devices keep to themselves
	SidecarTakeoutLeftDrafts = "drafts"
	// what couldn't be read
	SidecarTakeoutLeftUnread = "unread"
)

// Why nothing was done, or why the copy stopped (SidecarTakeoutSnapshot.ErrorId): one of these, or a SidecarUnlock* value,
// of which SidecarUnlockKindOf says what to do with it; on ur.io also SidecarSaveNoKey, in a browser that holds no passkey.
// One that an app doesn't know is read as failed.
const (
	SidecarTakeoutErrorNone = ""
	// the folder can't be written to
	SidecarTakeoutErrorFolder = "folder"
	// the stopped copy's folder isn't there, and another one than it
	SidecarTakeoutErrorFolderGone  = "folder_gone"
	SidecarTakeoutErrorFolderOther = "folder_other"
	SidecarTakeoutErrorNoRoom      = "no_room"
	SidecarTakeoutErrorNetwork     = "network"
	SidecarTakeoutErrorLocked      = "locked"
	SidecarTakeoutErrorBusy        = "busy"
	// another word than AsksWord
	SidecarTakeoutErrorTyped = "typed"
	// the person didn't unlock the device, or closed the key origin's sheet
	SidecarTakeoutErrorUnlock      = "unlock"
	SidecarTakeoutErrorPersonOnly  = "person_only"
	SidecarTakeoutErrorUnavailable = "unavailable"
	SidecarTakeoutErrorFailed      = "failed"
)

// What is being sent (SidecarTakeoutSnapshot.ActId): the buttons wait.
const (
	SidecarTakeoutActNone   = ""
	SidecarTakeoutActBegin  = "begin"
	SidecarTakeoutActGoOn   = "go_on"
	SidecarTakeoutActCancel = "cancel"
)

// One part of the copy.
type SidecarTakeoutPart struct {
	// a SidecarTakeoutPart* value
	PartId    string `json:"part_id"`
	Count     int64  `json:"count"`
	ByteCount int64  `json:"byte_count"`
	// the size is an estimate
	About bool `json:"about"`
	// the copy that runs or stopped has it whole
	Done bool `json:"done"`
	// it can't be read whole now: Count and ByteCount are of what could be, and Missing has the rest
	Unread bool `json:"unread"`
}

type SidecarTakeoutPartList struct {
	exportedList[*SidecarTakeoutPart]
}

func NewSidecarTakeoutPartList() *SidecarTakeoutPartList {
	return &SidecarTakeoutPartList{exportedList: *newExportedList[*SidecarTakeoutPart]()}
}

// One line of what isn't in the copy.
type SidecarTakeoutLeft struct {
	// a SidecarTakeoutLeft* value
	LeftId string `json:"left_id"`
	// 0 for a line without a number
	Count int64 `json:"count"`
}

type SidecarTakeoutLeftList struct {
	exportedList[*SidecarTakeoutLeft]
}

func NewSidecarTakeoutLeftList() *SidecarTakeoutLeftList {
	return &SidecarTakeoutLeftList{exportedList: *newExportedList[*SidecarTakeoutLeft]()}
}

// What was looked for and can't be read whole: a part, or a folder or a repository in one.
type SidecarTakeoutMissing struct {
	// a SidecarTakeoutPart* value
	PartId string `json:"part_id"`
	// as the person knows it, "" for the part itself
	Name string `json:"name"`
	// about how much of it isn't there, 0 for not known
	Count     int64 `json:"count"`
	ByteCount int64 `json:"byte_count"`
}

type SidecarTakeoutMissingList struct {
	exportedList[*SidecarTakeoutMissing]
}

func NewSidecarTakeoutMissingList() *SidecarTakeoutMissingList {
	return &SidecarTakeoutMissingList{exportedList: *newExportedList[*SidecarTakeoutMissing]()}
}

// ur.io's page alone: a file of the copy that waits to be saved.
type SidecarTakeoutFile struct {
	// what the page takes the file by, and FileSaved
	Key string `json:"key"`
	// where it goes in the picked folder, "/" between the folders. A download has the last part alone
	Path string `json:"path"`
	// from 1, over the whole copy
	Number    int64 `json:"number"`
	ByteCount int64 `json:"byte_count"`
}

// A copy that has ended, until ClearDone. It is whole only where the snapshot's MissingCount is 0.
type SidecarTakeoutDone struct {
	// "" for ur.io's downloads
	PlaceName string `json:"place_name"`
	// the whole path of the copy's folder on a computer, "" elsewhere
	Folder      string `json:"folder"`
	ByteCount   int64  `json:"byte_count"`
	FileCount   int64  `json:"file_count"`
	UnreadCount int64  `json:"unread_count"`
	AtMillis    int64  `json:"at_millis"`
}

// The page as it is now.
type SidecarTakeoutSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// a SidecarTakeoutState* value, "" for not known yet
	StateId string `json:"state_id"`
	// the plan has ended, and the network can only be read
	ReadOnly bool `json:"read_only"`

	// what a copy has, as it was counted. A part with nothing in it isn't there
	Parts *SidecarTakeoutPartList `json:"parts"`
	// all of it, and whether that is an estimate
	ByteCount int64 `json:"byte_count"`
	About     bool  `json:"about"`
	// what isn't in it
	Left *SidecarTakeoutLeftList `json:"left"`
	// what a copy made now goes without, though it belongs in it, and with Done what that copy went without. The list has the
	// first ones, whole parts before the rest, and MissingCount is of all
	Missing      *SidecarTakeoutMissingList `json:"missing"`
	MissingCount int64                      `json:"missing_count"`

	// whether a copy made here can have the saved logins, whether the next one will, and how many there are
	CanLogins  bool  `json:"can_logins"`
	Logins     bool  `json:"logins"`
	LoginCount int64 `json:"login_count"`

	// what ChoosePlace took, "" for none, or where the copy is that runs or stopped, and as a person reads it, "" for not
	// known
	Place     string `json:"place"`
	PlaceName string `json:"place_name"`
	// its room is being read: the button waits
	ReadingPlace  bool  `json:"reading_place"`
	NeedByteCount int64 `json:"need_byte_count"`
	// -1 for not known, then nothing is said of the room
	FreeByteCount int64 `json:"free_byte_count"`
	// false only where it is known that the copy doesn't fit
	HasRoom bool `json:"has_room"`
	// the copy is ZIP files of at most this many bytes, 0 for a folder of files
	PartByteCount int64 `json:"part_byte_count"`

	// ask for this device's own unlock right before Begin and GoOn: no unlock, no call
	AsksDeviceUnlock bool `json:"asks_device_unlock"`
	// the word that the person types for Begin and GoOn, "" for none
	AsksWord string `json:"asks_word"`

	CanBegin bool `json:"can_begin"`
	// the copy begins by itself at Place once that is looked at and what there is is counted (ChoosePlaceAndBegin)
	WillBegin bool `json:"will_begin"`
	CanGoOn   bool `json:"can_go_on"`
	CanCancel bool `json:"can_cancel"`
	// a SidecarTakeoutAct* value
	ActId string `json:"act_id"`

	// of the copy that runs or stopped: what is copied now, a SidecarTakeoutPart* value or "", and how far it is
	RunningPartId  string `json:"running_part_id"`
	DoneByteCount  int64  `json:"done_byte_count"`
	TotalByteCount int64  `json:"total_byte_count"`

	// ur.io's page alone, nil for none and in every app: the copy waits until it is saved
	WaitingFile *SidecarTakeoutFile `json:"waiting_file"`

	// nil for none
	Done *SidecarTakeoutDone `json:"done"`
	// a SidecarTakeoutError* or SidecarUnlock* value
	ErrorId string `json:"error_id"`
}

// Hears that the snapshot changed, on any goroutine.
type SidecarTakeoutListener interface {
	TakeoutChanged()
}
