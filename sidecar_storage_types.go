//go:build !ios_extension

// Storage()'s bound value types (§18.5's SidecarStorage, SidecarMigrations and SidecarPairings; owner decision 816;
// D-SDK-33, D-SDK-34, D-SDK-40), beside the status a storage event already carries (sidecar_event_storage.go). Each
// crosses gobind, and as json the C ABI and js, so each field is a string, a bool, an int32 or int64 count or
// milliseconds, an *Id or an exportedList, never a sidecar-package value (R-SDK-5). The app-implemented interfaces,
// the storage folders and the backup host, are a phone's and an app host's: no c callback carries their answers, so
// the C ABI skips their setters by name (cgo/gen/gen.go) and a desktop app reaches its daemon's folders by path.

package sdk

import (
	"github.com/urnetwork/connect"
)

// Answers Status once.
type SidecarStorageStatusCallback connect.ApiCallback[*SidecarStorageStatus]

// Hears Storage()'s state change: State answers anew. On a Go thread, so hop to the UI's.
type SidecarStorageListener interface {
	OnStorageChanged()
}

// A migration's stores, as Source and Destination name them (§11.13.1).
const (
	SidecarStorageStoreHosted  = "hosted"
	SidecarStorageStoreNetwork = "network"
	SidecarStorageStoreIsland  = "island"
	SidecarStorageStoreExport  = "export"
)

// A clash's answers (Resolve's choice), as the clash's Choices offer them.
const (
	SidecarMigrationKeepBoth = "keep-both"
	SidecarMigrationMerge    = "merge"
	SidecarMigrationSkip     = "skip"
	// A clash a repo's run raised (no admin, mismatch, no room): go again, or leave the repo where it is.
	SidecarMigrationRetry = "retry"
	// Offered where a store moves whole and this device isn't an admin of one of its repos: it becomes one, for good, and
	// moves the repo.
	SidecarMigrationTake = "take"
)

// One migration of the network's store (§11.13.1's migration engine; §18.5's SidecarMigration): the bar's and the
// wizard's row. json in the C ABI and js.
type SidecarMigration struct {
	MigrationId *Id `json:"migration_id"`
	// designated, upgrade, downgrade, lapse, store_moved, store_removed, holder_stopped, holder_lost or import.
	Reason string `json:"reason"`
	// island, network, hosted or export.
	Source string `json:"source"`
	// Its holder's config device name; "" when hosted.
	SourceName string `json:"source_name,omitempty"`
	// hosted, network or island; "" while Choices stand open.
	Destination string `json:"destination,omitempty"`
	// The holder it moves to; nil when hosted or while Choices stand open.
	DestinationId   *Id    `json:"destination_id,omitempty"`
	DestinationName string `json:"destination_name,omitempty"`
	// The stores Start may name, each a device with its sidecar_id and name, a hosted one with none and State
	// hosted; empty where none is asked.
	Choices *SidecarDeviceList `json:"choices"`
	// pending, clash (an answer awaited), running, paused, done or failed, as §5.4's.
	State string `json:"state"`
	// This device may answer its clashes and Start it (§11.13.1's driver row).
	Driver bool `json:"driver,omitempty"`
	// Another device's daemon, the store's holder, drives it, and this device's acts go there.
	HeldElsewhere bool                       `json:"held_elsewhere,omitempty"`
	Repos         *SidecarMigrationRepoList  `json:"repos"`
	Clashes       *SidecarMigrationClashList `json:"clashes"`
	// What moves, and what has moved: the bytes of the repos the destination verified.
	ByteCount      int64 `json:"byte_count"`
	MovedByteCount int64 `json:"moved_byte_count"`
	// The destination's room, -1 unknown: under ByteCount, Start answers STORAGE_NO_ROOM until there is room or enough
	// repos are left out (Resolve).
	RoomByteCount int64 `json:"room_byte_count"`
	// The time left: the inventory's estimate, in milliseconds.
	EstimateMillis int64 `json:"estimate_millis,omitempty"`
	// The inventory asks the person's review before the copy (Start approves it), and whether they gave it.
	NeedsReview bool `json:"needs_review,omitempty"`
	Reviewed    bool `json:"reviewed,omitempty"`
	// An act of it runs on its driver now.
	Running bool `json:"running,omitempty"`
	// What a removal of the store indexer does, a sentence a line, for the person before Start: what moves, what each
	// other device keeps and loses, and what stays readable. Empty for any other migration.
	Notice string `json:"notice,omitempty"`
	// Sidecars admitted only in the source, to admit again under the destination's config, each by its sidecar_id.
	Readmit *SidecarDeviceList `json:"readmit"`
	// A downgrade's or a lapse's grace end, as Status gives it; 0 none.
	GraceEndMillis int64 `json:"grace_end_millis,omitempty"`
	// failed: a STORAGE_ or EVS_ code where one is known.
	Code string `json:"code,omitempty"`
	// What went wrong, for a person; never a token or a key (I-7).
	Message string `json:"message,omitempty"`
}

// The migrations, oldest first.
type SidecarMigrationList struct {
	exportedList[*SidecarMigration]
}

// An empty list.
func NewSidecarMigrationList() *SidecarMigrationList {
	return &SidecarMigrationList{exportedList: *newExportedList[*SidecarMigration]()}
}

// The wizard's inventory row: one repo of a migration. json in the C ABI and js.
type SidecarMigrationRepo struct {
	RepoId *Id `json:"repo_id"`
	// Its display name and §11.12's kind.
	Name string `json:"name,omitempty"`
	Kind string `json:"kind,omitempty"`
	// Its objects and bytes.
	ObjectCount int64 `json:"object_count"`
	ByteCount   int64 `json:"byte_count"`
	// A vault's history, counted apart.
	Vault bool `json:"vault,omitempty"`
	// This device can move it; where it cannot, a device that can.
	Admin         bool `json:"admin"`
	AdminDeviceId *Id  `json:"admin_device_id,omitempty"`
	// Another of the person's devices made it, and the move's start makes this one an admin of it too, for good. ST7 says
	// so before Continue.
	JoinsAdmins bool `json:"joins_admins,omitempty"`
	// Where its move stands, and whether its source is freed or a skip left it there.
	Step     string `json:"step,omitempty"`
	Finished bool   `json:"finished,omitempty"`
	// Its clash, nil for none.
	ClashId *Id    `json:"clash_id,omitempty"`
	Message string `json:"message,omitempty"`
}

// A migration's repos.
type SidecarMigrationRepoList struct {
	exportedList[*SidecarMigrationRepo]
}

// An empty list.
func NewSidecarMigrationRepoList() *SidecarMigrationRepoList {
	return &SidecarMigrationRepoList{exportedList: *newExportedList[*SidecarMigrationRepo]()}
}

// One setting a clash's review offers: a device's name, a tag or an access rule, in the wizard's words.
type SidecarMigrationReviewItem struct {
	ItemId string `json:"item_id"`
	// name | tag | rule
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

// A review's settings.
type SidecarMigrationReviewItemList struct {
	exportedList[*SidecarMigrationReviewItem]
}

// An empty list.
func NewSidecarMigrationReviewItemList() *SidecarMigrationReviewItemList {
	return &SidecarMigrationReviewItemList{exportedList: *newExportedList[*SidecarMigrationReviewItem]()}
}

// A source repo that meets the destination's (§18.5's SidecarMigrationClash), as the wizard asks it, one at a time in
// Order. json in the C ABI and js.
type SidecarMigrationClash struct {
	// What Resolve names: a detected clash's id, else the repo id of the clash its run raised.
	ClashId *Id `json:"clash_id"`
	// Detection's clash (name, singleton, diverged), else one a repo's run raised (no_admin, mismatch, no_room, refused).
	Detected bool   `json:"detected,omitempty"`
	Reason   string `json:"reason"`
	// The source's repo, and the destination's it meets.
	RepoId     *Id    `json:"repo_id"`
	WithRepoId *Id    `json:"with_repo_id,omitempty"`
	Name       string `json:"name,omitempty"`
	Kind       string `json:"kind,omitempty"`
	// Only its answers: keep-both, merge, skip as its kind offers them; retry and skip for a raised one.
	Choices *StringList `json:"choices"`
	// keep-both's display name, the source device's in parentheses: "notes (Pixel)".
	KeepBothName string `json:"keep_both_name,omitempty"`
	// keep-both gives that name to the destination's repo, and the one that moves keeps its own: into a store an
	// export brought back, whose copy goes by the export's date, "notes (export 20 Nov)".
	KeepBothHeld bool `json:"keep_both_held,omitempty"`
	// "" until answered.
	Choice string `json:"choice,omitempty"`
	// Its place in D-UI-5's order, from 1.
	Order int32 `json:"order,omitempty"`
	// config's merge: waiting for a config writer to review the source's device names, tags and rules.
	Review bool `json:"review,omitempty"`
	// What the review offers: each setting of the source's that the destination does not have (ApproveSettings).
	ReviewItems *SidecarMigrationReviewItemList `json:"review_items,omitempty"`
	// It waits for an answer.
	Open    bool   `json:"open"`
	Message string `json:"message,omitempty"`
}

// A migration's clashes.
type SidecarMigrationClashList struct {
	exportedList[*SidecarMigrationClash]
}

// An empty list.
func NewSidecarMigrationClashList() *SidecarMigrationClashList {
	return &SidecarMigrationClashList{exportedList: *newExportedList[*SidecarMigrationClash]()}
}

// Answers List once.
type SidecarMigrationListCallback connect.ApiCallback[*SidecarMigrationList]

// One pairing of this island with another of its network's (§5.8's storage.pairings row; D-SDK-40). json in the C ABI
// and js.
type SidecarPairing struct {
	PairingId *Id `json:"pairing_id"`
	PeerId    *Id `json:"peer_id"`
	// The peer's device name, as its client names it.
	Peer string `json:"peer,omitempty"`
	// offered (by this device), incoming (by the peer), confirming, paired, ended (unpaired, cancelled or refused by
	// either side) or retired (by a store indexer's designation).
	State string `json:"state"`
	// confirming: the pairing number, 60 digits in 12 groups of 5, as both devices show it; "" otherwise.
	Number string `json:"number,omitempty"`
	// This island has signed its admission of the peer, and the peer said it has too.
	Confirmed     bool `json:"confirmed,omitempty"`
	PeerConfirmed bool `json:"peer_confirmed,omitempty"`
	// confirming: both persons confirmed, and this island's admission of the peer has not landed yet, so the devices are
	// not paired: the app says that it waits, and offers nothing.
	FilingPending bool `json:"filing_pending,omitempty"`
	// ended: that admission was refused or lapsed, so the devices never paired here: the app says so, and Start pairs
	// again.
	NotFiled bool `json:"not_filed,omitempty"`
	// With NotFiled: the other device could not record the pairing, and is refused here meanwhile. Start pairs again, and
	// Unpair ends this device's side.
	NotFiledByPeer bool `json:"not_filed_by_peer,omitempty"`
	// The peer is the network's mail receiver, whose mail this device reads through it (§15.4).
	Receiver bool `json:"receiver,omitempty"`
	// The peer unpaired this device; this island's own revocation waits for its person's Unpair.
	UnpairedByPeer bool `json:"unpaired_by_peer,omitempty"`
	// This island's unpairing is filed and its hand-off to the peer has not landed yet.
	HandOffPending bool `json:"hand_off_pending,omitempty"`
	// The signed unpairing expired before it was filed: Unpair again.
	UnpairNeedsConfirmation bool `json:"unpair_needs_confirmation,omitempty"`
	// When it took its state, in unix milliseconds; 0 for one read from the config alone.
	SinceMillis int64 `json:"since_millis,omitempty"`
}

// This island's pairings.
type SidecarPairingList struct {
	exportedList[*SidecarPairing]
}

// An empty list.
func NewSidecarPairingList() *SidecarPairingList {
	return &SidecarPairingList{exportedList: *newExportedList[*SidecarPairing]()}
}

// Answers Start once.
type SidecarPairingCallback connect.ApiCallback[*SidecarPairing]

// Answers List once.
type SidecarPairingListCallback connect.ApiCallback[*SidecarPairingList]

// Answers Candidates once.
type SidecarDeviceListCallback connect.ApiCallback[*SidecarDeviceList]

// The folder the person picked for Export or Import (§18.7's storage hosts), which dir names in the app's own terms:
// app-implemented, gobind-safe, never throwing across (D-SDK-15's rule). Names are the export layout's paths. A file
// is written under a name no object has and renamed over its own once whole, and a killed export's leftovers removed,
// so an export through the seam resumes as one into a path does (sidecar_storage_folders.go).
type SidecarStorageFolders interface {
	// A new file at name in dir, its folders made as needed, open for writing: its descriptor, which the core owns and
	// closes; -1 refused. Never replaces a file.
	CreateFile(dir string, name string) int32
	// An existing file open for reading; -1 absent.
	OpenFile(dir string, name string) int32
	// The folder's files, as such paths.
	ListFiles(dir string) *StringList
	// Renames from to to in dir, replacing any file there: 0 done, -1 refused (QD-1870).
	RenameFile(dir string, from string, to string) int32
	// Removes name in dir: 0 done or none there, -1 refused (QD-1870).
	RemoveFile(dir string, name string) int32
}

// A phone's backup seam for its island (§18.7's storage hosts; QD-1563): app-implemented, gobind-safe, never throwing
// across. ApplyBackup puts storeRoot, the island's directory, into the OS backup where included is set, and out of it
// otherwise: iOS marks the directory excluded or not, Android mirrors the flag its BackupAgent reads. 0 applied; any
// other value is the app's failure code, and the next start or change applies it again.
type SidecarStorageBackupHost interface {
	ApplyBackup(storeRoot string, included bool) int32
}
