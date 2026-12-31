//go:build !ios_extension

package sdk

// sidecar_storage_move_view_controller.go -- moving storage (DESIGN-UI.md ST7 to
// ST16): what moves and where, a clash at a time, the settings another person
// reviews, how it goes, and what came of it. It is the same page for this
// device's store, another device's and an export.
//
// The storage keeps the move, not the page: its step is read from what the
// storage says, so the page opens on where the move is, on any device that may
// drive it. A person says yes to the plan they saw: StartMove and Answer name what
// was shown, and are dropped once that changed.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"strings"
	"sync"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarStorageMoveViewListener interface {
	StorageMoveViewChanged()
}

// Where a move is (SidecarStorageMove.StepId).
const (
	// what would move is not listed yet: StartMove lists it, and asks again only if
	// something in it needs a look
	SidecarStorageMoveStepNew = "new"
	// what moves is listed, and waits for the person's yes
	SidecarStorageMoveStepReview = "review"
	// Clash waits for an answer
	SidecarStorageMoveStepClash = "clash"
	// it waits for someone who may write the network's settings
	SidecarStorageMoveStepSettings = "settings"
	SidecarStorageMoveStepMoving   = "moving"
	SidecarStorageMoveStepPaused   = "paused"
	SidecarStorageMoveStepFailed   = "failed"
	SidecarStorageMoveStepDone     = "done"

	// A move to a Team's storage, before its files move. What would move to our
	// servers, before the person said yes: nothing is recorded or moved yet, and
	// BlockedId says why it can't
	SidecarStorageMoveStepOffer = "offer"
	// the network's log and settings move
	SidecarStorageMoveStepAccount = "account"
	// they are with our servers, and the files stay where they are until the Team is
	// paid
	SidecarStorageMoveStepUnpaid = "unpaid"
	// this is the person's second device, and what it stores joins what is with our
	// servers once they say yes on it: StartMove, with ByteCount, TrashNames and
	// ReconnectNames as they are shown. Until then nothing of it goes anywhere
	SidecarStorageMoveStepAsk = "ask"
	// the device that does the moving hasn't been heard from for long, and
	// GoOnWithout goes on without it
	SidecarStorageMoveStepLost = "lost"
)

// Why what is offered can't be done here now (SidecarStorageMove.BlockedId).
const (
	SidecarStorageMoveBlockedNone = ""
	// the storage is on BlockedName, which alone can move it
	SidecarStorageMoveBlockedDevice = "device"
	// only an Owner may
	SidecarStorageMoveBlockedOwner = "owner"
	// BlockedName runs a version that can't follow the move
	SidecarStorageMoveBlockedUpdate = "update"
	// BlockedName isn't let into the network, not even paired
	SidecarStorageMoveBlockedLetIn = "let_in"
	// this device has no space for what the move keeps here meanwhile, NeedByteCount
	SidecarStorageMoveBlockedRoom = "room"
	// another move isn't finished
	SidecarStorageMoveBlockedBusy       = "busy"
	SidecarStorageMoveBlockedConnection = "connection"
	SidecarStorageMoveBlockedServer     = "server"
	// our servers can't take this storage over, now or later
	SidecarStorageMoveBlockedRefused = "refused"
	// in a browser alone: its page starts anew before it can move its storage, which would
	// end the answer of the session BlockedName
	SidecarStorageMoveBlockedSession = "session"
	// in a browser alone: ur.io has a newer release than this page, which the person loads
	// again first
	SidecarStorageMoveBlockedReload = "reload"
	// ur.io alone: the page loads the program that moves the storage first, NeedByteCount of
	// it, on the person's StartMove or Resume. ErrorId says where it didn't start before
	SidecarStorageMoveBlockedProgram = "program"
)

// What a move that runs waits for (SidecarStorageMove.WaitsForId). It goes on by
// itself once that is there.
const (
	SidecarStorageMoveWaitsForNone = ""
	// the device that does the moving is away. Of another device's move only this,
	// room, server, credit, payment and approval are said
	SidecarStorageMoveWaitsForDevice     = "device"
	SidecarStorageMoveWaitsForConnection = "connection"
	// a connection that costs nothing by the byte, or the person's yes to this one
	// (UseMobileData)
	SidecarStorageMoveWaitsForUnmetered = "unmetered"
	// room on the device that does the moving
	SidecarStorageMoveWaitsForRoom   = "room"
	SidecarStorageMoveWaitsForServer = "server"
	// the person's credit, which NeedNanoUsd is missing of
	SidecarStorageMoveWaitsForCredit = "credit"
	// the plan that keeps the files, which ended while they moved
	SidecarStorageMoveWaitsForPayment = "payment"
	// another admin
	SidecarStorageMoveWaitsForApproval = "approval"
	// the end of the sessions that run on this device, which changes over then:
	// WaitsForName is the first of WaitsForCount, and PauseSession ends its answer
	SidecarStorageMoveWaitsForSession = "session"
	// the person's answer about WaitsForName, which was removed on this device and still
	// stands in the network's list (AnswerRemovedDevice)
	SidecarStorageMoveWaitsForRemovedDevice = "removed_device"
	// the enclave that it goes into: that restarts once, and the person unlocks it
	SidecarStorageMoveWaitsForEnclave = "enclave_restart"
)

// What is done while the files move (SidecarStorageMove.PhaseId): the last two come
// only on the person's second device.
const (
	SidecarStorageMovePhaseNone = ""
	// the first device's storage isn't there yet
	SidecarStorageMovePhaseWait = "wait"
	// repo after repo: everything works where it is
	SidecarStorageMovePhaseFiles = "files"
	// this device changes over, which takes about a minute: what is written waits
	SidecarStorageMovePhaseSwitch = "switch"
	// its sessions, agents and mail are brought together with what is there
	SidecarStorageMovePhaseTogether = "together"
)

// The plan that the storage is offered a place in (SidecarStorageMove.PlanId).
const (
	SidecarStorageMovePlanNone = ""
	// LookForTeam: the settings first, then the payment, then the files
	SidecarStorageMovePlanTeam = "team"
	// LookForPro: Pro is paid, so nothing is paid here and the files follow at once
	SidecarStorageMovePlanPro = "pro"
)

// Where a device's part of the move is (SidecarStorageMoveDeviceRow.StateId).
const (
	// it holds no storage of its own: it only gets full access (LetsIn)
	SidecarStorageMoveDeviceNone = "none"
	// what is on it follows by itself, once URnetwork is open there (WaitsForId device)
	// or the plan is paid
	SidecarStorageMoveDeviceWaiting = "waiting"
	SidecarStorageMoveDeviceMoving  = "moving"
	SidecarStorageMoveDevicePaused  = "paused"
	SidecarStorageMoveDeviceFailed  = "failed"
	SidecarStorageMoveDeviceMoved   = "moved"
)

// Where a repo of a move is (SidecarStorageMoveRepoRow.StateId).
const (
	SidecarStorageMoveRepoWaiting = "waiting"
	SidecarStorageMoveRepoMoving  = "moving"
	// every object of it is at the destination, and its source is being freed
	SidecarStorageMoveRepoFreeing = "freeing"
	SidecarStorageMoveRepoMoved   = "moved"
	// it stays at the source, as the person chose
	SidecarStorageMoveRepoSkipped = "skipped"
	SidecarStorageMoveRepoClash   = "clash"
	SidecarStorageMoveRepoReview  = "review"
	// this device cannot move it, another one can
	SidecarStorageMoveRepoElsewhere = "elsewhere"
)

// What was asked of a move (SidecarStorageMoveSnapshot.ActId).
const (
	SidecarStorageMoveActNone   = ""
	SidecarStorageMoveActStart  = "start"
	SidecarStorageMoveActAnswer = "answer"
	SidecarStorageMoveActPause  = "pause"
	SidecarStorageMoveActResume = "resume"
	// UseMobileData, GoOnWithout
	SidecarStorageMoveActMobileData  = "mobile_data"
	SidecarStorageMoveActGoOnWithout = "go_on_without"
	// AnswerRemovedDevice
	SidecarStorageMoveActRemovedDevice = "removed_device"
	SidecarStorageMoveActPauseSession  = "pause_session"
)

// Why a move can't be run from here (SidecarStorageMove.NotHereId).
const (
	SidecarStorageMoveNotHereNone = ""
	// another device drives it, or ur daemon does
	SidecarStorageMoveNotHereDevice = "device"
)

// The key of the plan's hosted storage among the places a store can move to.
const SidecarStorageMoveToHosted = "hosted"

// A store as a move names it.
type SidecarStorageMovePlace struct {
	// StartMove names it: SidecarStorageMoveToHosted, or its device's id
	Key string `json:"key"`
	// a SidecarStorageStore* value: hosted, network, island or export
	StoreId string `json:"store_id"`
	// its device's name, "" for the hosted one
	Name string `json:"name"`
	// what the device is: this one, a phone, a browser, the person's cloud computer
	ThisDevice bool `json:"this_device"`
	Phone      bool `json:"phone"`
	Browser    bool `json:"browser"`
	Enclave    bool `json:"enclave"`
	// the move makes it an admin of what only the person's other devices administer, for good: a line says so
	JoinsAdmins bool `json:"joins_admins"`
	// why it can't be chosen now, a SidecarStorageMoveBlocked* value, "" for it can
	BlockedId string `json:"blocked_id"`
	// when our servers last heard from it, 0 for not known and for this device
	HeardAtMillis int64 `json:"heard_at_millis"`
	// the last day of a storage in that enclave, 0 where it has none: the lines say so, and Start asks once more
	EndsAtMillis int64 `json:"ends_at_millis"`
}

// Whether it is the device that the app runs on, named or not.
func (self *SidecarStorageMovePlace) isHere() bool {
	return self.ThisDevice || self.Name == "" && self.StoreId == SidecarStorageStoreIsland
}

type SidecarStorageMovePlaceList struct {
	exportedList[*SidecarStorageMovePlace]
}

func NewSidecarStorageMovePlaceList() *SidecarStorageMovePlaceList {
	return &SidecarStorageMovePlaceList{
		exportedList: *newExportedList[*SidecarStorageMovePlace](),
	}
}

// One move of those that stand, to be chosen among.
type SidecarStorageMoveRow struct {
	Key string `json:"key"`
	// a SidecarStorageMoveStep* value
	StepId string                   `json:"step_id"`
	From   *SidecarStorageMovePlace `json:"from"`
	// nil while the person has not chosen
	To        *SidecarStorageMovePlace `json:"to"`
	ByteCount int64                    `json:"byte_count"`
}

type SidecarStorageMoveRowList struct {
	exportedList[*SidecarStorageMoveRow]
}

func NewSidecarStorageMoveRowList() *SidecarStorageMoveRowList {
	return &SidecarStorageMoveRowList{
		exportedList: *newExportedList[*SidecarStorageMoveRow](),
	}
}

// One device's part of a move to a plan's storage: each device that holds a storage
// brings it in itself, and the person agrees once. Immutable.
type SidecarStorageMoveDeviceRow struct {
	Key string `json:"key"`
	// "" for this one
	Name       string `json:"name"`
	ThisDevice bool   `json:"this_device"`
	Phone      bool   `json:"phone"`
	// a SidecarStorageMoveDevice* value, and what it waits for, a
	// SidecarStorageMoveWaitsFor* value
	StateId    string `json:"state_id"`
	WaitsForId string `json:"waits_for_id"`
	// what it holds, 0 for not known, and what of it has moved
	ByteCount      int64 `json:"byte_count"`
	MovedByteCount int64 `json:"moved_byte_count"`
	// when our servers last heard from it, 0 for not known and for this device
	HeardAtMillis int64 `json:"heard_at_millis"`
	// at offer: the person's yes gives this paired device full access, and when it was
	// paired, 0 for not known
	LetsIn         bool  `json:"lets_in"`
	PairedAtMillis int64 `json:"paired_at_millis"`
}

type SidecarStorageMoveDeviceRowList struct {
	exportedList[*SidecarStorageMoveDeviceRow]
}

func NewSidecarStorageMoveDeviceRowList() *SidecarStorageMoveDeviceRowList {
	return &SidecarStorageMoveDeviceRowList{
		exportedList: *newExportedList[*SidecarStorageMoveDeviceRow](),
	}
}

// The move that is shown.
type SidecarStorageMove struct {
	Key string `json:"key"`
	// a SidecarStorageMoveStep* value
	StepId string `json:"step_id"`
	// why there is a move: designated, upgrade, downgrade, lapse, store_moved,
	// store_removed, holder_stopped, holder_lost or import
	ReasonId string `json:"reason_id"`
	// which way it goes, a SidecarStorageMoveDirection* value
	DirectionId string                   `json:"direction_id"`
	From        *SidecarStorageMovePlace `json:"from"`
	// nil while the person has not chosen, from Places
	To     *SidecarStorageMovePlace     `json:"to"`
	Places *SidecarStorageMovePlaceList `json:"places"`

	// StartMove names it: what the person says yes to. It rises when any of that
	// changes, and not with progress
	PlanVersion int64 `json:"plan_version"`
	// what moves, without what stays; 0 repos while it is not listed
	RepoCount   int64 `json:"repo_count"`
	ByteCount   int64 `json:"byte_count"`
	ObjectCount int64 `json:"object_count"`
	// the destination's room, -1 when not known, and whether it is too little
	RoomByteCount int64 `json:"room_byte_count"`
	NoRoom        bool  `json:"no_room"`
	// the start makes the device that moves an admin of repos that only the person's other devices administer, for good
	JoinsAdmins bool `json:"joins_admins"`
	// what stays where the storage comes from, as only its owner can move it: other members'
	// names, the person's own devices that alone can move some of theirs, and those whose
	// folders no device that is left can move; and when our servers delete it, 0 for no day
	StaysNames           *StringList `json:"stays_names"`
	StaysDeviceNames     *StringList `json:"stays_device_names"`
	StaysLostNames       *StringList `json:"stays_lost_names"`
	StaysDeletesAtMillis int64       `json:"stays_deletes_at_millis"`
	// how long the rest should take, 0 when not known
	RemainingMillis int64 `json:"remaining_millis"`

	// what is at the destination, checked there, with its source freed
	MovedRepoCount int64 `json:"moved_repo_count"`
	MovedByteCount int64 `json:"moved_byte_count"`
	// the repo that moves now, "" for none, and what is done to it, a
	// SidecarStorageMoveRepo* value
	NowRepoName  string `json:"now_repo_name"`
	NowRepoState string `json:"now_repo_state"`
	// what stays at the source as the person chose
	SkippedRepoCount int64 `json:"skipped_repo_count"`
	SkippedByteCount int64 `json:"skipped_byte_count"`
	// repos this device cannot move
	ElsewhereRepoCount int64 `json:"elsewhere_repo_count"`
	ClashCount         int64 `json:"clash_count"`
	OpenClashCount     int64 `json:"open_clash_count"`
	// devices the source alone admitted, to admit again
	ReadmitCount int64 `json:"readmit_count"`

	// the device that does the moving, "" for this one: it goes on with this app
	// closed, and waits while that device is away
	DoneByName string `json:"done_by_name"`
	Waits      bool   `json:"waits"`
	// a hosted store's grace end, 0 for none
	GraceEndsAtMillis int64 `json:"grace_ends_at_millis"`
	// what may be done with it on this device now
	CanStart  bool `json:"can_start"`
	CanPause  bool `json:"can_pause"`
	CanResume bool `json:"can_resume"`
	// this device may not drive it, and why, a SidecarStorageMoveNotHere* value
	NotHere   bool   `json:"not_here"`
	NotHereId string `json:"not_here_id"`
	// why it stopped, in the core's words
	ErrorId   string `json:"error_id"`
	ErrorText string `json:"error_text"`

	// why what is offered can't be done, a SidecarStorageMoveBlocked* value, and the
	// device it is about, "" for none
	BlockedId   string `json:"blocked_id"`
	BlockedName string `json:"blocked_name"`
	// the space that is missing here (room), 0 for not known
	NeedByteCount int64 `json:"need_byte_count"`
	// the plan it is for, a SidecarStorageMovePlan* value: at offer the one that the page
	// was opened for, later the one that the network has, "" for none and not known, where
	// the Team's page is the one to pay on. And at offer that another admin has to approve
	// it too
	PlanId      string `json:"plan_id"`
	NeedsSecond bool   `json:"needs_second"`
	// each device that brings a storage in, this one first where it has a part, and at
	// offer each that gets full access. Empty for every other kind of move
	Devices *SidecarStorageMoveDeviceRowList `json:"devices"`
	// "" while the person or time can help it; else Contact Support is offered, and
	// this is the reason for its text: refused, server or failed
	SupportId string `json:"support_id"`
	// what it waits for, a SidecarStorageMoveWaitsFor* value
	WaitsForId string `json:"waits_for_id"`
	// the device that it asks about (removed_device), or the first session that it
	// waits for (session) and how many there are
	WaitsForName  string `json:"waits_for_name"`
	WaitsForCount int64  `json:"waits_for_count"`
	// while it waits: the repo that is closed on this device meanwhile, whose changes
	// wait too and which can be read, "" for none
	ClosedName string `json:"closed_name"`
	// this device's own part, empty for none: what is in its trash and can't be
	// restored once it has changed over; and the agents and servers that it alone had
	// let in, which the person connects again afterwards
	TrashNames     *StringList `json:"trash_names"`
	ReconnectNames *StringList `json:"reconnect_names"`
	// before the yes: the repos that can only be read while they move, whose changes wait
	// until all of each has arrived
	WholeArrivalNames *StringList `json:"whole_arrival_names"`
	// those of ReconnectNames that can't deliver into this device's folders until then
	DepositingNames *StringList `json:"depositing_names"`
	// step ask, which can come once more after a yes: who can read this device's folders
	// once they're there, by the network's rules
	ReaderNames *StringList `json:"reader_names"`
	// step lost, after a GoOnWithout that was refused for them: what the device brought
	// that can't be kept. The next GoOnWithout goes on without these too. Empty for none
	Left *SidecarStorageMoveLeftRowList `json:"left"`
	// step lost, after a GoOnWithout that was refused for them: the other computers that may
	// have the keys of what the device brought. Each has to be on for a few minutes, or be
	// removed from the network, before anything can be given up, so Left is empty then and
	// the next GoOnWithout is the first one again. Empty for none
	TurnOn *SidecarStorageMoveTurnOnRowList `json:"turn_on"`
	// step moving: a SidecarStorageMovePhase* value
	PhaseId string `json:"phase_id"`
	// what stays on the device because it couldn't be read or compared, 0 for nothing
	KeptByteCount int64 `json:"kept_byte_count"`
	KeptCount     int64 `json:"kept_count"`
	// UseMobileData lets it go on
	CanUseMobileData bool `json:"can_use_mobile_data"`
	// this app does the moving, so it goes on only while the app is open
	KeepOpen bool `json:"keep_open"`
	// the device that does the moving is a phone, whose app has to be open
	DoneByPhone bool `json:"done_by_phone"`
	// when our servers last heard from the device that does the moving, 0 for not
	// known and for this device
	HeardAtMillis int64 `json:"heard_at_millis"`
	// what the plan keeps without credit, 0 for not known, and what the storage above
	// it costs a month out of the credit, 0 for nothing or not known
	IncludedByteCount int64 `json:"included_byte_count"`
	MonthNanoUsd      int64 `json:"month_nano_usd"`
	// the credit that is missing, in whole cents and rounded up: to add what is said is enough
	NeedNanoUsd int64 `json:"need_nano_usd"`
	// lost: changes to the network could be missing too, and not files alone
	LostChanges bool `json:"lost_changes"`
	// lost: what the device's removal does to its app, a SidecarSignOutHint* value. The
	// button's ConfirmLines say it
	SignOutHintId string `json:"sign_out_hint_id"`

	// it goes on to our servers by itself from the device that it arrives on
	thenServers bool

	// home, device and enclave: Cancel takes it back, and nothing has changed
	CanCancel bool `json:"can_cancel"`
	// what the page says and offers, in its order, for every direction
	// (sidecar_storage_move_words.go). A clash and a review of settings are drawn from
	// Clash, and Devices, Rows, Left and TurnOn are lists under it
	Lines   *SidecarStorageLineList   `json:"lines"`
	Buttons *SidecarStorageButtonList `json:"buttons"`
}

// A repo that can't be kept without the device that brought it. Immutable.
type SidecarStorageMoveLeftRow struct {
	// its id
	Key string `json:"key"`
	// "" where this device doesn't know it
	Name string `json:"name"`
	// only that device can read it. Else its copy isn't whole, or it's someone else's own
	Keyless bool `json:"keyless"`
}

type SidecarStorageMoveLeftRowList struct {
	exportedList[*SidecarStorageMoveLeftRow]
}

func NewSidecarStorageMoveLeftRowList() *SidecarStorageMoveLeftRowList {
	return &SidecarStorageMoveLeftRowList{
		exportedList: *newExportedList[*SidecarStorageMoveLeftRow](),
	}
}

// A computer or a phone that has to be on before a move goes on without another.
// Immutable.
type SidecarStorageMoveTurnOnRow struct {
	Key string `json:"key"`
	// "" where nobody here knows it
	Name  string `json:"name"`
	Phone bool   `json:"phone"`
	// when our servers last heard from it, 0 for not known
	HeardAtMillis int64 `json:"heard_at_millis"`
}

type SidecarStorageMoveTurnOnRowList struct {
	exportedList[*SidecarStorageMoveTurnOnRow]
}

func NewSidecarStorageMoveTurnOnRowList() *SidecarStorageMoveTurnOnRowList {
	return &SidecarStorageMoveTurnOnRowList{
		exportedList: *newExportedList[*SidecarStorageMoveTurnOnRow](),
	}
}

// A repo that meets one of the destination's, for the person to choose.
type SidecarStorageMoveClash struct {
	// Answer names it: it rises when what is asked changes
	Version int64 `json:"version"`
	// its place among Count, from 1
	Number int64 `json:"number"`
	Count  int64 `json:"count"`

	RepoName string `json:"repo_name"`
	// what the repo is, a SidecarStorageMoveRepoRow.KindId
	KindId string `json:"kind_id"`
	// name, same_id, singleton, diverged or git (its git history isn't merged on
	// any device yet, so merge is no choice); no_admin, mismatch or no_room for one
	// that came while it moved
	ReasonId string `json:"reason_id"`
	// the source's side
	ByteCount   int64 `json:"byte_count"`
	ObjectCount int64 `json:"object_count"`
	// what may be answered, none of it chosen ahead: keep-both, merge and skip,
	// or retry and skip
	ChoiceIds *StringList `json:"choice_ids"`
	// the name the source's gets with keep-both, "" where that is no choice
	KeepBothName string `json:"keep_both_name"`
	Text         string `json:"text"`
}

// One repo of the move. Immutable.
type SidecarStorageMoveRepoRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	Name    string `json:"name"`
	// general, record, config, directory, team_record, mailcfg, vault, mailbox,
	// secret, agents, agent or listeners, "" when not known
	KindId string `json:"kind_id"`
	// a SidecarStorageMoveRepo* value
	StateId     string `json:"state_id"`
	ObjectCount int64  `json:"object_count"`
	ByteCount   int64  `json:"byte_count"`
	// a vault's history, which is counted apart
	History bool `json:"history"`
	// changes to it wait until all of it has arrived, which the page says before the yes
	WholeArrival bool `json:"whole_arrival"`
	// what became of its clash, a choice's id, "" for none
	ChoiceId string `json:"choice_id"`
	Text     string `json:"text"`

	place int
}

type SidecarStorageMoveRepoRowList struct {
	exportedList[*SidecarStorageMoveRepoRow]
}

func NewSidecarStorageMoveRepoRowList() *SidecarStorageMoveRepoRowList {
	return &SidecarStorageMoveRepoRowList{
		exportedList: *newExportedList[*SidecarStorageMoveRepoRow](),
	}
}

// See sidecarListRow.
func (self *SidecarStorageMoveRepoRow) rowKey() string {
	return self.Key
}

// See sidecarListRow.
func (self *SidecarStorageMoveRepoRow) rowVersion() *int64 {
	return &self.Version
}

func compareSidecarStorageMoveRepoRows(a *SidecarStorageMoveRepoRow, b *SidecarStorageMoveRepoRow) int {
	return b.place - a.place
}

// The page as it is now.
type SidecarStorageMoveSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the moves that stand, newest first: more than one is chosen among
	Moves *SidecarStorageMoveRowList `json:"moves"`
	// nil when nothing is to move
	Move *SidecarStorageMove `json:"move"`
	// the one to answer now, nil for none
	Clash *SidecarStorageMoveClash `json:"clash"`
	// the move's repos
	List *SidecarListWindow             `json:"list"`
	Rows *SidecarStorageMoveRepoRowList `json:"rows"`
	// what is being asked, a SidecarStorageMoveAct* value
	ActId string `json:"act_id"`
	// a SidecarStorageNotice* value, and the core's words
	NoticeId   string `json:"notice_id"`
	NoticeText string `json:"notice_text"`
}

// The moves as the storage gives them. Nothing of it is written to.
type sidecarMovesReading struct {
	// oldest first
	migrations []*SidecarMigration
	// the network store's holder, which drives what this device does not hold
	holderName      string
	holderReachable bool
	// ChoosePlace's of a move that offers several places, "" for none
	chosenMoveKey  string
	chosenPlaceKey string
}

func (self *sidecarMovesReading) migration(key string) *SidecarMigration {
	for _, migration := range self.migrations {
		if key != "" && sidecarMoveKeyOf(migration) == key {
			return migration
		}
	}
	return nil
}

// Where the controller reads and acts. Safe for concurrent use.
type sidecarStorageMoveViewSource interface {
	// calls changed when a move may have changed, until ctx ends
	follow(ctx context.Context, changed func())
	// the moves as last read, at once; nil when they were not read yet. With a
	// reading an error says that it is old
	reading() (*sidecarMovesReading, error)
	refresh(ctx context.Context) error
	// starts the move to the place of a key, "" for the one it has or offers, or
	// says yes to what it listed
	start(ctx context.Context, migration *SidecarMigration, placeKey string) (*SidecarResult, error)
	answer(ctx context.Context, clash *SidecarMigrationClash, choiceId string) (*SidecarResult, error)
	pause(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error)
	resume(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error)
	// what would move in a direction, or why it can't: a move at offer, which nothing
	// records, or nil when nothing is to move that way
	look(ctx context.Context, directionId string) (*SidecarMigration, error)
	// takes back a move that hasn't changed anything, with what was copied
	cancel(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error)
	useMobileData(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error)
	goOnWithout(ctx context.Context, migration *SidecarMigration, leave []*Id) (*SidecarResult, error)
	answerRemovedDevice(ctx context.Context, migration *SidecarMigration, remove bool) (*SidecarResult, error)
	pauseSession(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error)
	approveSecond(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error)
}

// The key of what is offered, before it is a move of an id.
const sidecarMoveOfferKey = "offer"

func sidecarMoveKeyOf(migration *SidecarMigration) string {
	if migration != nil && migration.PartId == sidecarMigrationPartOffer {
		return sidecarMoveOfferKey
	}
	if migration == nil || migration.MigrationId == nil {
		return ""
	}
	return migration.MigrationId.String()
}

// A move and what is asked of the person in it, made whole from the storage's
// record.
type sidecarMoveReading struct {
	migration *SidecarMigration
	move      SidecarStorageMove
	devices   []*SidecarStorageMoveDeviceRow
	places    []*SidecarStorageMovePlace
	rows      []*SidecarStorageMoveRepoRow
	// the first clash that waits, nil for none, and it as it is shown
	openClash *SidecarMigrationClash
	clash     sidecarMoveClash
	// the place in places that the person chose, "" for none
	chosenKey string
	// what the person says yes to
	plan [sha256.Size]byte
}

// A clash as the state holds it; no choices for none.
type sidecarMoveClash struct {
	key       string
	shown     SidecarStorageMoveClash
	choiceIds []string
}

func sidecarMoveClashKeyOf(clash *SidecarMigrationClash) string {
	if clash.ClashId != nil {
		return clash.ClashId.String()
	}
	return ""
}

func sidecarMovePlaceOf(storeId string, sidecarId *Id, name string) *SidecarStorageMovePlace {
	place := &SidecarStorageMovePlace{StoreId: storeId, Name: sidecarShownName(name)}
	switch {
	case storeId == SidecarStorageStoreHosted:
		place.Key = SidecarStorageMoveToHosted
	case sidecarId != nil:
		place.Key = sidecarId.String()
	}
	return place
}

func sidecarMoveFromOf(migration *SidecarMigration) *SidecarStorageMovePlace {
	return sidecarMovePlaceOf(migration.Source, nil, migration.SourceName)
}

// Where migration goes, nil while none of its places is chosen.
func sidecarMoveToOf(migration *SidecarMigration) *SidecarStorageMovePlace {
	if migration.Destination == "" || migration.DestinationId == nil && len(migration.places) != 0 {
		return nil
	}
	return sidecarMovePlaceOf(migration.Destination, migration.DestinationId, migration.DestinationName)
}

// The clashes in the order they are asked in.
func sidecarMoveClashesOf(migration *SidecarMigration) []*SidecarMigrationClash {
	if migration.Clashes == nil {
		return nil
	}
	clashes := slices.DeleteFunc(slices.Clone(migration.Clashes.getAll()), func(clash *SidecarMigrationClash) bool {
		return clash == nil
	})
	slices.SortStableFunc(clashes, func(a *SidecarMigrationClash, b *SidecarMigrationClash) int {
		return int(a.Order) - int(b.Order)
	})
	return clashes
}

func sidecarMoveReposOf(migration *SidecarMigration) []*SidecarMigrationRepo {
	if migration.Repos == nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(migration.Repos.getAll()), func(repo *SidecarMigrationRepo) bool {
		return repo == nil || repo.RepoId == nil
	})
}

// A repo's kind: the core's name of it without its prefix.
func sidecarMoveKindOf(kind string) string {
	kind = strings.ToLower(strings.TrimPrefix(kind, "REPO_KIND_"))
	if kind == "unspecified" {
		return ""
	}
	return kind
}

func sidecarMoveStepOf(migration *SidecarMigration) string {
	waits, settings := false, false
	for _, clash := range sidecarMoveClashesOf(migration) {
		waits = waits || clash.Open && !clash.Review
		settings = settings || clash.Review
	}
	switch {
	case migration.PartId == sidecarMigrationPartOffer:
		return SidecarStorageMoveStepOffer
	case migration.Lost:
		return SidecarStorageMoveStepLost
	}
	switch migration.State {
	case "done":
		return SidecarStorageMoveStepDone
	case "failed":
		return SidecarStorageMoveStepFailed
	}
	switch migration.PartId {
	case sidecarMigrationPartAccount:
		return SidecarStorageMoveStepAccount
	case sidecarMigrationPartUnpaid:
		return SidecarStorageMoveStepUnpaid
	case sidecarMigrationPartAsk:
		return SidecarStorageMoveStepAsk
	}
	switch migration.State {
	case "running":
		return SidecarStorageMoveStepMoving
	}
	switch {
	case migration.Running:
		// an act of it runs, before its state says so
		return SidecarStorageMoveStepMoving
	case waits:
		return SidecarStorageMoveStepClash
	case migration.NeedsReview && !migration.Reviewed:
		return SidecarStorageMoveStepReview
	case settings:
		return SidecarStorageMoveStepSettings
	case migration.State == "pending":
		return SidecarStorageMoveStepNew
	}
	return SidecarStorageMoveStepPaused
}

func sidecarMoveRepoStateOf(repo *SidecarMigrationRepo, clash *SidecarMigrationClash) string {
	switch repo.Step {
	case "freed":
		return SidecarStorageMoveRepoMoved
	case "skipped":
		return SidecarStorageMoveRepoSkipped
	case "review":
		return SidecarStorageMoveRepoReview
	}
	switch {
	case clash != nil && clash.Open && !clash.Review:
		return SidecarStorageMoveRepoClash
	case !repo.Admin:
		return SidecarStorageMoveRepoElsewhere
	}
	switch repo.Step {
	case "", "inventoried":
		return SidecarStorageMoveRepoWaiting
	case "verified", "activated", "freeing_source", "delivering_keys":
		return SidecarStorageMoveRepoFreeing
	}
	return SidecarStorageMoveRepoMoving
}

// The move of migration as the page shows it.
func newSidecarMoveReading(reading *sidecarMovesReading, migration *SidecarMigration) *sidecarMoveReading {
	now := &sidecarMoveReading{
		migration: migration,
		move: SidecarStorageMove{
			Key:               sidecarMoveKeyOf(migration),
			StepId:            sidecarMoveStepOf(migration),
			ReasonId:          migration.Reason,
			DirectionId:       migration.Direction,
			From:              sidecarMoveFromOf(migration),
			To:                sidecarMoveToOf(migration),
			RoomByteCount:     migration.RoomByteCount,
			GraceEndsAtMillis: migration.GraceEndMillis,
			ErrorId:           migration.Code,
			ErrorText:         sidecarShownText(migration.Message),
			NotHere:           !migration.Driver,
			thenServers:       migration.thenServers,
		},
	}
	move := &now.move
	if move.NotHere {
		move.NotHereId = SidecarStorageMoveNotHereDevice
	}
	if migration.Choices != nil {
		for _, choice := range migration.Choices.getAll() {
			if choice == nil {
				continue
			}
			storeId := SidecarStorageStoreNetwork
			if choice.State == SidecarStorageStoreHosted {
				storeId = SidecarStorageStoreHosted
			}
			now.places = append(now.places, sidecarMovePlaceOf(storeId, choice.SidecarId, choice.Name))
		}
	}
	if len(migration.places) != 0 {
		now.places = sidecarMovePlacesOf(migration)
	}
	if move.To == nil && move.Key == reading.chosenMoveKey {
		for _, place := range now.places {
			if place.Key == reading.chosenPlaceKey {
				move.To, now.chosenKey = place, place.Key
			}
		}
	}
	move.WholeArrivalNames = NewStringList()
	if migration.Readmit != nil {
		move.ReadmitCount = int64(migration.Readmit.Len())
	}
	if migration.HeldElsewhere {
		move.DoneByName = reading.holderName
		move.Waits = !reading.holderReachable
	}
	now.setTeam()

	repoClashes := map[string]*SidecarMigrationClash{}
	repos := map[string]*SidecarMigrationRepo{}
	clashes := sidecarMoveClashesOf(migration)
	for i, clash := range clashes {
		if clash.RepoId != nil {
			repoClashes[clash.RepoId.String()] = clash
		}
		if clash.Open && !clash.Review {
			move.OpenClashCount += 1
			if now.openClash == nil {
				now.openClash = clash
				now.clash.shown.Number = int64(i + 1)
			}
		}
	}
	move.ClashCount = int64(len(clashes))
	for i, repo := range sidecarMoveReposOf(migration) {
		row := &SidecarStorageMoveRepoRow{
			Key:          repo.RepoId.String(),
			Name:         sidecarShownName(repo.Name),
			KindId:       sidecarMoveKindOf(repo.Kind),
			ObjectCount:  repo.ObjectCount,
			ByteCount:    repo.ByteCount,
			History:      repo.Vault,
			WholeArrival: repo.WholeArrival,
			Text:         sidecarShownText(repo.Message),
			place:        i,
		}
		move.JoinsAdmins = move.JoinsAdmins || repo.JoinsAdmins
		clash := repoClashes[row.Key]
		row.StateId = sidecarMoveRepoStateOf(repo, clash)
		if clash != nil {
			row.ChoiceId = clash.Choice
		}
		repos[row.Key] = repo
		now.rows = append(now.rows, row)
		if row.WholeArrival {
			move.WholeArrivalNames.Add(row.Name)
		}
		if row.StateId == SidecarStorageMoveRepoSkipped {
			move.SkippedRepoCount += 1
			move.SkippedByteCount += row.ByteCount
			continue
		}
		move.RepoCount += 1
		move.ByteCount += row.ByteCount
		move.ObjectCount += row.ObjectCount
		switch row.StateId {
		case SidecarStorageMoveRepoMoved:
			move.MovedRepoCount += 1
			move.MovedByteCount += row.ByteCount
		case SidecarStorageMoveRepoElsewhere:
			move.ElsewhereRepoCount += 1
		case SidecarStorageMoveRepoMoving, SidecarStorageMoveRepoFreeing:
			if move.NowRepoState == "" {
				move.NowRepoName, move.NowRepoState = row.Name, row.StateId
			}
		}
	}
	if len(now.rows) == 0 {
		move.ByteCount = migration.ByteCount
		if 0 < migration.RepoCount {
			// a device that isn't this one says how much, and not what
			move.RepoCount, move.MovedRepoCount, move.MovedByteCount = migration.RepoCount, migration.MovedRepoCount, migration.MovedByteCount
		}
	}
	switch move.StepId {
	case SidecarStorageMoveStepOffer, SidecarStorageMoveStepAccount, SidecarStorageMoveStepUnpaid, SidecarStorageMoveStepAsk:
		// no file moves yet, so no list of them stands under it
		now.rows = nil
	}
	left := move.ByteCount - move.MovedByteCount
	move.NoRoom = 0 <= move.RoomByteCount && move.StepId != SidecarStorageMoveStepDone && move.RoomByteCount < left
	if 0 < move.ByteCount && 0 < migration.EstimateMillis {
		move.RemainingMillis = int64(float64(migration.EstimateMillis) * float64(left) / float64(move.ByteCount))
	}

	// a device that is away answers nothing
	drives := migration.Driver && !move.Waits
	move.CanStart = drives && (move.StepId == SidecarStorageMoveStepNew || move.StepId == SidecarStorageMoveStepReview && !move.NoRoom ||
		move.StepId == SidecarStorageMoveStepOffer && (move.BlockedId == SidecarStorageMoveBlockedNone || move.BlockedId == SidecarStorageMoveBlockedProgram) ||
		move.StepId == SidecarStorageMoveStepAsk)
	// a change-over is not left halfway, and what is brought together after it neither
	move.CanPause = drives && move.StepId == SidecarStorageMoveStepMoving &&
		move.PhaseId != SidecarStorageMovePhaseSwitch && move.PhaseId != SidecarStorageMovePhaseTogether
	move.CanResume = drives && (move.StepId == SidecarStorageMoveStepPaused || move.StepId == SidecarStorageMoveStepFailed)
	if sidecarMoveIsOwn(move.DirectionId) {
		now.setOwn()
	}
	now.setStays()
	now.setClash(repos, int64(len(clashes)))
	now.setPlan()
	return now
}

// What a move to a Team's storage says beside the rest: what it waits for, what it
// costs, and who does it.
func (self *sidecarMoveReading) setTeam() {
	migration, move := self.migration, &self.move
	move.PlanId = migration.planId
	move.BlockedId = migration.Blocked
	move.BlockedName = sidecarShownName(migration.BlockedName)
	move.WaitsForId = migration.WaitsFor
	move.WaitsForName, move.WaitsForCount = sidecarShownName(migration.WaitsForName), migration.WaitsForCount
	if !move.NotHere && !migration.HeldElsewhere {
		move.ClosedName = sidecarShownName(migration.closedName)
	}
	move.TrashNames, move.ReconnectNames = NewStringList(), NewStringList()
	for _, name := range migration.trashNames {
		move.TrashNames.Add(sidecarShownName(name))
	}
	for _, name := range migration.reconnectNames {
		move.ReconnectNames.Add(sidecarShownName(name))
	}
	move.DepositingNames, move.ReaderNames = NewStringList(), NewStringList()
	for _, name := range migration.depositingNames {
		move.DepositingNames.Add(sidecarShownName(name))
	}
	for _, name := range migration.readerNames {
		move.ReaderNames.Add(sidecarShownName(name))
	}
	move.PhaseId = migration.Phase
	move.KeptByteCount, move.KeptCount = migration.KeptByteCount, migration.KeptCount
	move.KeepOpen = migration.InApp && migration.Driver && !migration.HeldElsewhere
	move.HeardAtMillis = migration.HeardMillis
	move.IncludedByteCount = migration.IncludedByteCount
	move.MonthNanoUsd = migration.MonthNanoUsd
	move.NeedByteCount = migration.NeedByteCount
	move.NeedsSecond = migration.NeedsSecond
	for _, device := range migration.devices {
		row := &SidecarStorageMoveDeviceRow{
			Name: sidecarShownName(device.Name), ThisDevice: device.This, Phone: device.Phone, StateId: device.State, WaitsForId: device.WaitsFor,
			ByteCount: device.ByteCount, MovedByteCount: device.MovedByteCount, HeardAtMillis: device.HeardAtMs,
			LetsIn: device.LetIn, PairedAtMillis: device.PairedMillis,
		}
		if device.This {
			row.Key, row.Name = "this", ""
		} else if device.ClientId != nil {
			row.Key = device.ClientId.String()
		}
		self.devices = append(self.devices, row)
	}
	move.NeedNanoUsd = sidecarNanoUsdInCents(migration.NeedNanoUsd)
	move.LostChanges, move.SignOutHintId = migration.LostChanges, migration.SignOutHintId
	if migration.DriverName != "" {
		move.DoneByName = sidecarShownName(migration.DriverName)
		move.DoneByPhone = migration.DriverPhone
	}
	if move.NotHere || migration.HeldElsewhere {
		// "you are offline" and "waits for Wi-Fi" would speak of the device that shows
		// it, and not of the one that moves
		switch move.WaitsForId {
		case SidecarStorageMoveWaitsForNone, SidecarStorageMoveWaitsForRoom, SidecarStorageMoveWaitsForServer, SidecarStorageMoveWaitsForCredit,
			SidecarStorageMoveWaitsForPayment, SidecarStorageMoveWaitsForApproval:
		default:
			move.WaitsForId, move.WaitsForName, move.WaitsForCount = SidecarStorageMoveWaitsForDevice, "", 0
		}
	}
	if move.Waits {
		move.WaitsForId = SidecarStorageMoveWaitsForDevice
	}
	move.Waits = move.WaitsForId == SidecarStorageMoveWaitsForDevice
	move.CanUseMobileData = !move.NotHere && move.WaitsForId == SidecarStorageMoveWaitsForUnmetered
	if migration.Reason == sidecarMigrationUpgrade {
		// only while it waits for a plan, with nothing moved
		move.CanCancel = !move.NotHere && !move.Waits && migration.CanCancel && move.WaitsForId == SidecarStorageMoveWaitsForPayment
		switch {
		case move.BlockedId == SidecarStorageMoveBlockedRefused:
			move.SupportId = SidecarStorageMoveBlockedRefused
		case move.StepId == SidecarStorageMoveStepFailed:
			move.SupportId = SidecarStorageMoveStepFailed
		case move.WaitsForId == SidecarStorageMoveWaitsForServer:
			move.SupportId = SidecarStorageMoveWaitsForServer
		}
	}
}

// Shows the clash that waits, where this device may answer it.
func (self *sidecarMoveReading) setClash(repos map[string]*SidecarMigrationRepo, clashCount int64) {
	clash := self.openClash
	if clash == nil || self.move.StepId != SidecarStorageMoveStepClash || self.move.NotHere || self.move.Waits {
		self.openClash = nil
		self.clash = sidecarMoveClash{}
		return
	}
	self.clash.key = sidecarMoveClashKeyOf(clash)
	if clash.Choices != nil {
		self.clash.choiceIds = slices.Clone(clash.Choices.getAll())
	}
	shown := &self.clash.shown
	shown.Count = clashCount
	shown.RepoName = sidecarShownName(clash.Name)
	shown.KindId = sidecarMoveKindOf(clash.Kind)
	shown.ReasonId = clash.Reason
	shown.Text = sidecarShownText(clash.Message)
	if slices.Contains(self.clash.choiceIds, SidecarMigrationKeepBoth) {
		shown.KeepBothName = sidecarShownName(clash.KeepBothName)
	}
	if clash.RepoId != nil {
		if repo := repos[clash.RepoId.String()]; repo != nil {
			shown.ByteCount, shown.ObjectCount = repo.ByteCount, repo.ObjectCount
			if shown.RepoName == "" {
				shown.RepoName = sidecarShownName(repo.Name)
			}
		}
	}
}

// What StartMove says yes to, in short: the places, the repos with their sizes and
// what stays, and the room. Progress is no part of it.
func (self *sidecarMoveReading) setPlan() {
	hash := sha256.New()
	add := func(text string) {
		hash.Write(binary.AppendUvarint(nil, uint64(len(text))))
		hash.Write([]byte(text))
	}
	count := func(value int64) {
		hash.Write(binary.AppendVarint(nil, value))
	}
	add(self.move.Key)
	add(self.move.StepId)
	for _, place := range append([]*SidecarStorageMovePlace{self.move.From, self.move.To}, self.places...) {
		if place == nil {
			add("")
			continue
		}
		add(place.StoreId)
		add(place.Key)
		add(place.Name)
		// Start gives the core this day as the one that the person confirmed
		count(place.EndsAtMillis)
		if place.JoinsAdmins {
			// for good, and a line says so
			add("joins admins")
		}
	}
	count(self.move.RoomByteCount)
	if self.move.StepId == SidecarStorageMoveStepAsk {
		// what the person loses with the yes is part of it
		count(self.move.ByteCount)
		for _, name := range self.move.TrashNames.getAll() {
			add(name)
		}
		add("reconnect")
		for _, name := range self.move.ReconnectNames.getAll() {
			add(name)
		}
		add("depositing")
		for _, name := range self.move.DepositingNames.getAll() {
			add(name)
		}
		add("readers")
		for _, name := range self.move.ReaderNames.getAll() {
			add(name)
		}
	}
	if self.move.StepId == SidecarStorageMoveStepOffer || self.move.StepId == SidecarStorageMoveStepLost {
		// what the person reads there has its sizes, its price and its times in it
		count(self.move.ByteCount)
		count(self.move.IncludedByteCount)
		count(self.move.MonthNanoUsd)
		add(self.move.PlanId)
		if self.move.NeedsSecond {
			add("second")
		}
		for _, device := range self.devices {
			// a yes gives exactly these devices what the page says
			add(device.Key)
			add(device.Name)
			add(device.StateId)
			if device.LetsIn {
				add("lets in")
				count(device.PairedAtMillis)
			}
		}
		count(self.move.HeardAtMillis)
		self.addStays(add)
		count(self.move.StaysDeletesAtMillis)
		add(self.move.DirectionId)
		add(self.move.BlockedId)
		add(self.move.DoneByName)
		if self.move.LostChanges {
			add("changes")
		}
		add(self.move.SignOutHintId)
	}
	for _, row := range self.rows {
		add(row.Key)
		count(row.ByteCount)
		if row.StateId == SidecarStorageMoveRepoSkipped || row.StateId == SidecarStorageMoveRepoElsewhere {
			add(row.StateId)
		}
	}
	hash.Sum(self.plan[:0])
}

// The rows of the move that is shown as their list's source. Safe for concurrent
// use.
type sidecarMoveRepoPages struct {
	stateLock sync.Mutex
	rows      []*SidecarStorageMoveRepoRow
}

func (self *sidecarMoveRepoPages) set(rows []*SidecarStorageMoveRepoRow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.rows = rows
}

// The names of the repos of the move, by key.
func (self *sidecarMoveRepoPages) names() map[string]string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	names := map[string]string{}
	for _, row := range self.rows {
		names[row.Key] = row.Name
	}
	return names
}

// See sidecarListSource.
func (self *sidecarMoveRepoPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarStorageMoveRepoRow]) (*sidecarPage[SidecarStorageMoveRepoRow], error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return sidecarPageOf(self.rows, request, compareSidecarStorageMoveRepoRows), nil
}

type sidecarStorageMoveViewState struct {
	read sidecarRead
	// newest first
	moves []*SidecarStorageMoveRow
	// the move that is shown, "" for none: it stays the one shown while it stands
	shownKey    string
	move        SidecarStorageMove
	devices     []*SidecarStorageMoveDeviceRow
	places      []*SidecarStorageMovePlace
	plan        [sha256.Size]byte
	planVersion int64
	// what the move of leftKey can't keep without its device, or which computers have to be on
	// before that is known, nil for nothing known
	left    *sidecarStorageLeftRepos
	leftKey string
	// their names by id, of every repo of the move and not the shown rows alone
	leftNames map[string]string

	clash        sidecarMoveClash
	clashVersion int64

	reposRead sidecarRead
	window    sidecarWindow[SidecarStorageMoveRepoRow]

	actId      string
	noticeId   string
	noticeText string
}

type SidecarStorageMoveViewController struct {
	*sidecarView[sidecarStorageMoveViewState]
	source sidecarStorageMoveViewSource
	told   sidecarViewFold

	// the goroutine's own
	pages      *sidecarMoveRepoPages
	list       *sidecarList[sidecarStorageMoveViewState, SidecarStorageMoveRepoRow]
	refreshes  sidecarViewAsks
	acts       sidecarViewSends
	answeredAt time.Time
	// LookForTeam, LookForPro: the plan that what would move is asked for; LookForHome,
	// LookForDevice: the direction; "" for none. And what came of it. It ends once the move
	// is recorded
	looksForId string
	// ChoosePlace's
	placeKey string
	// and the move that it is of, "" for what a LookFor... offers
	placeMoveKey string
	looks        sidecarViewAsks
	looked       bool
	look         *SidecarMigration
	lookErr      error
}

func newSidecarStorageMoveViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarStorageMoveViewSource,
	settings *sidecarViewSettings,
	listSettings *sidecarListSettings,
) *SidecarStorageMoveViewController {
	self := &SidecarStorageMoveViewController{
		source: source,
		pages:  &sidecarMoveRepoPages{},
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarStorageMoveViewState{}, sidecarViewHooks[sidecarStorageMoveViewState]{
		member: member,
		left: func(state *sidecarStorageMoveViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
		stop:  func() { self.pages.set(nil) },
		forget: func(state *sidecarStorageMoveViewState) {
			if state.read.hidden != "" {
				state.moves = nil
				state.shownKey = ""
				state.move = SidecarStorageMove{}
				state.devices, state.places = nil, nil
				state.clash = sidecarMoveClash{}
				state.window = sidecarWindow[SidecarStorageMoveRepoRow]{}
			}
		},
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarStorageMoveViewState, SidecarStorageMoveRepoRow]{
		source:   self.pages,
		settings: listSettings,
		windowOf: func(state *sidecarStorageMoveViewState) *sidecarWindow[SidecarStorageMoveRepoRow] {
			return &state.window
		},
		readOf:      func(state *sidecarStorageMoveViewState) *sidecarRead { return &state.reposRead },
		compare:     compareSidecarStorageMoveRepoRows,
		newestFirst: true,
	})
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarStorageMoveViewController) AddListener(listener SidecarStorageMoveViewListener) Sub {
	return self.listen(listener.StorageMoveViewChanged)
}

func (self *SidecarStorageMoveViewController) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go self.source.follow(ctx, func() {
		self.told.do(self.do, self.take)
	})
	if self.looksForId != "" {
		self.lookNow(true)
	}
	self.take()
}

// The purchase of a Team opened the page: what would move to its storage is asked,
// and shown as a move at offer. It can be called before Start, and a second call
// changes nothing.
func (self *SidecarStorageMoveViewController) LookForTeam() {
	self.lookFor(SidecarStorageMovePlanTeam)
}

// As LookForTeam, for a person on Pro who opened it from the storage's page.
func (self *SidecarStorageMoveViewController) LookForPro() {
	self.lookFor(SidecarStorageMovePlanPro)
}

func (self *SidecarStorageMoveViewController) lookFor(planId string) {
	self.do(func() {
		if self.looksForId != "" {
			return
		}
		self.looksForId = planId
		if !self.stopped {
			self.lookNow(true)
		}
	})
}

func (self *SidecarStorageMoveViewController) lookNow(asked bool) {
	self.change(func(state *sidecarStorageMoveViewState) { state.read.begin(asked) })
	directionId, planId := sidecarMoveLooksFor(self.looksForId)
	sidecarViewAsk(self.sidecarView, &self.looks, func(ctx context.Context) (*SidecarMigration, error) {
		return self.source.look(ctx, directionId)
	}, func(look *SidecarMigration, err error) {
		if look != nil {
			look.planId = planId
			if look.Direction == "" {
				look.Direction = directionId
			}
		}
		self.looked, self.look, self.lookErr = true, look, err
		self.take()
	})
}

// The moves as last read, with what is offered for a plan among them; nil when they
// were not read yet.
func (self *SidecarStorageMoveViewController) reading() (*sidecarMovesReading, error) {
	reading, err := self.source.reading()
	if reading != nil && self.placeMoveKey != "" {
		chosen := *reading
		chosen.chosenMoveKey, chosen.chosenPlaceKey = self.placeMoveKey, self.placeKey
		reading = &chosen
	}
	if self.looksForId == "" {
		return reading, err
	}
	if reading != nil {
		for _, migration := range reading.migrations {
			if sidecarMoveStartedFor(self.looksForId, migration) {
				// it was started, here or before
				self.looksForId, self.look = "", nil
				return reading, err
			}
		}
	}
	switch {
	case !self.looked:
		return nil, nil
	case self.look == nil:
		if self.lookErr != nil {
			return nil, self.lookErr
		}
		return reading, err
	}
	offered := &sidecarMovesReading{}
	if reading != nil {
		*offered = *reading
	}
	offered.migrations = append(slices.Clone(offered.migrations), self.look.withPlace(self.placeKey))
	return offered, self.lookErr
}

func sidecarStorageMoveReadOf(state *sidecarStorageMoveViewState) *sidecarRead {
	return &state.read
}

// The move to show: the one shown while it stands, else the one that asks for
// the person or runs, the newest of those alike.
func sidecarMoveShownOf(reading *sidecarMovesReading, shownKey string) *SidecarMigration {
	if migration := reading.migration(shownKey); migration != nil {
		return migration
	}
	stepIds := []string{
		SidecarStorageMoveStepLost,
		SidecarStorageMoveStepAsk,
		SidecarStorageMoveStepAccount,
		SidecarStorageMoveStepMoving,
		SidecarStorageMoveStepClash,
		SidecarStorageMoveStepReview,
		SidecarStorageMoveStepPaused,
		SidecarStorageMoveStepFailed,
		SidecarStorageMoveStepUnpaid,
		SidecarStorageMoveStepOffer,
		SidecarStorageMoveStepNew,
		SidecarStorageMoveStepSettings,
		SidecarStorageMoveStepDone,
	}
	var shown *SidecarMigration
	rank := len(stepIds)
	for _, migration := range reading.migrations {
		if sidecarMoveKeyOf(migration) == "" {
			continue
		}
		if at := slices.Index(stepIds, sidecarMoveStepOf(migration)); at <= rank {
			shown, rank = migration, at
		}
	}
	return shown
}

// Shows the moves as they were last read.
func (self *SidecarStorageMoveViewController) take() {
	reading, err := self.reading()
	if reading == nil && err == nil {
		// not read yet
		return
	}
	if err == nil {
		self.answeredAt = time.Now()
	}
	var now *sidecarMoveReading
	var moves []*SidecarStorageMoveRow
	if reading != nil {
		if migration := sidecarMoveShownOf(reading, self.current().shownKey); migration != nil {
			now = newSidecarMoveReading(reading, migration)
		}
		for _, migration := range slices.Backward(reading.migrations) {
			if key := sidecarMoveKeyOf(migration); key != "" {
				moves = append(moves, &SidecarStorageMoveRow{
					Key: key, StepId: sidecarMoveStepOf(migration), From: sidecarMoveFromOf(migration), To: sidecarMoveToOf(migration), ByteCount: migration.ByteCount,
				})
			}
		}
	}
	hidden := false
	self.change(func(state *sidecarStorageMoveViewState) {
		hidden = sidecarReadHeld(state, sidecarStorageMoveReadOf, reading != nil, err, self.answeredAt, func() bool {
			state.moves = moves
			state.show(now)
			return now == nil
		})
	})
	if hidden {
		self.forgetState()
		return
	}
	if reading == nil {
		return
	}
	if now == nil {
		self.pages.set(nil)
	} else {
		self.pages.set(now.rows)
	}
	self.list.refresh(false)
}

// Sets the move that is shown, nil for none. What the person says yes to gets
// another version when it is another.
func (self *sidecarStorageMoveViewState) show(now *sidecarMoveReading) {
	if now == nil {
		self.shownKey, self.move, self.devices, self.places, self.clash = "", SidecarStorageMove{}, nil, nil, sidecarMoveClash{}
		return
	}
	self.shownKey, self.move, self.devices, self.places = now.move.Key, now.move, now.devices, now.places
	if self.plan != now.plan {
		self.plan = now.plan
		self.planVersion += 1
	}
	if clash := self.clash; clash.key != now.clash.key || !clash.asksAs(&now.clash) {
		self.clashVersion += 1
	}
	self.clash = now.clash
}

// What the move of key can't keep without its device, nil for nothing known.
func (self *sidecarStorageMoveViewState) leftOf(key string) *sidecarStorageLeftRepos {
	if self.left == nil || self.leftKey != key {
		return nil
	}
	return self.left
}

// Whether other asks the same of the person.
func (self *sidecarMoveClash) asksAs(other *sidecarMoveClash) bool {
	return self.shown == other.shown && slices.Equal(self.choiceIds, other.choiceIds)
}

// Shows the move of key, which stays shown while it stands.
func (self *SidecarStorageMoveViewController) Choose(key string) {
	self.do(func() {
		reading, err := self.reading()
		if err != nil || reading == nil || reading.migration(key) == nil || self.current().shownKey == key {
			return
		}
		self.change(func(state *sidecarStorageMoveViewState) {
			state.shownKey = key
			state.noticeId, state.noticeText = SidecarStorageNoticeNone, ""
		})
		self.take()
		self.list.openNewest()
	})
}

// Reads the moves again: the person's Retry or pull.
func (self *SidecarStorageMoveViewController) Refresh() {
	self.do(func() { self.refresh(true) })
}

func (self *SidecarStorageMoveViewController) refresh(asked bool) {
	if self.looksForId != "" {
		self.lookNow(asked)
	}
	self.change(func(state *sidecarStorageMoveViewState) { state.read.begin(asked) })
	sidecarViewAsk(self.sidecarView, &self.refreshes, func(ctx context.Context) (bool, error) {
		return true, self.source.refresh(ctx)
	}, func(refreshed bool, err error) {
		if err != nil {
			hidden := false
			self.change(func(state *sidecarStorageMoveViewState) { hidden = state.read.fail(err, self.answeredAt) })
			if hidden {
				self.forgetState()
			}
			return
		}
		self.take()
	})
}

func (self *SidecarStorageMoveViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

func (self *SidecarStorageMoveViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// The move that is shown as it is now, while nothing is asked of it; else nil,
// and the page shows what changed.
func (self *SidecarStorageMoveViewController) moveNow() *sidecarMoveReading {
	state := self.current()
	if state.actId != "" || state.shownKey == "" {
		return nil
	}
	if reading, err := self.reading(); err == nil && reading != nil {
		if migration := reading.migration(state.shownKey); migration != nil {
			return newSidecarMoveReading(reading, migration)
		}
	}
	self.take()
	return nil
}

// Starts the move to the place of placeKey, "" where it has one or offers only
// one, or says yes to what it listed. planVersion is the plan that was shown. At
// offer and at ask a phone and a Mac check that the person is there first, as at
// set-up; elsewhere ur asks for the computer's unlock. GoOnWithout is the same.
func (self *SidecarStorageMoveViewController) StartMove(planVersion int64, placeKey string) {
	self.do(func() {
		now := self.moveNow()
		if now == nil {
			return
		}
		if state := self.current(); state.planVersion != planVersion || state.plan != now.plan || !now.move.CanStart || !now.takesTo(placeKey) {
			self.take()
			return
		}
		toKey := cmp.Or(placeKey, now.chosenKey)
		if toKey == "" && sidecarMoveIsOwn(now.move.DirectionId) && now.move.To != nil {
			// the offer lists several devices, and the core has to hear which one was chosen
			toKey = now.move.To.Key
		}
		self.act(SidecarStorageMoveActStart, func(ctx context.Context) (*SidecarResult, error) {
			if now.move.StepId == SidecarStorageMoveStepAsk {
				return self.source.approveSecond(ctx, now.migration)
			}
			return self.source.start(ctx, now.migration, toKey)
		})
	})
}

// Whether the move can go to the place of key, "" for the only one.
func (self *sidecarMoveReading) takesTo(key string) bool {
	switch {
	case self.move.To != nil:
		return key == "" || key == self.move.To.Key
	case key == "":
		return len(self.places) <= 1
	}
	return slices.ContainsFunc(self.places, func(place *SidecarStorageMovePlace) bool { return place.Key == key })
}

// Answers the clash that was shown as clashVersion with one of its choices.
func (self *SidecarStorageMoveViewController) Answer(clashVersion int64, choiceId string) {
	self.do(func() {
		now := self.moveNow()
		if now == nil {
			return
		}
		state := self.current()
		if now.openClash == nil || now.move.NotHere || now.move.Waits || state.clashVersion != clashVersion ||
			state.clash.key != now.clash.key || !state.clash.asksAs(&now.clash) || !slices.Contains(now.clash.choiceIds, choiceId) {
			self.take()
			return
		}
		self.act(SidecarStorageMoveActAnswer, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.answer(ctx, now.openClash, choiceId)
		})
	})
}

// Stops the move of key at the next point it can go on from.
func (self *SidecarStorageMoveViewController) Pause(key string) {
	self.do(func() {
		if now := self.moveNow(); now != nil && now.move.Key == key && now.move.CanPause {
			self.act(SidecarStorageMoveActPause, func(ctx context.Context) (*SidecarResult, error) {
				return self.source.pause(ctx, now.migration)
			})
		}
	})
}

// Goes on with the move of key where it stopped.
func (self *SidecarStorageMoveViewController) Resume(key string) {
	self.do(func() {
		if now := self.moveNow(); now != nil && now.move.Key == key && now.move.CanResume {
			self.act(SidecarStorageMoveActResume, func(ctx context.Context) (*SidecarResult, error) {
				return self.source.resume(ctx, now.migration)
			})
		}
	})
}

// Lets the move of key go on over a connection that costs by the byte.
func (self *SidecarStorageMoveViewController) UseMobileData(key string) {
	self.do(func() {
		if now := self.moveNow(); now != nil && now.move.Key == key && now.move.CanUseMobileData {
			self.act(SidecarStorageMoveActMobileData, func(ctx context.Context) (*SidecarResult, error) {
				return self.source.useMobileData(ctx, now.migration)
			})
		}
	})
}

// Goes on without the device that did the moving, as the person read it at
// planVersion. That device leaves the network, and what was on it alone is gone. Where
// not all that it brought can be kept, this is refused with Left, and the same call with
// the new version gives that up too. Where that can't be said yet it is refused with
// TurnOn, and the call after it gives up nothing either.
func (self *SidecarStorageMoveViewController) GoOnWithout(planVersion int64) {
	self.do(func() {
		now := self.moveNow()
		if now == nil {
			return
		}
		if state := self.current(); state.planVersion != planVersion || state.plan != now.plan ||
			now.move.StepId != SidecarStorageMoveStepLost || now.move.BlockedId != SidecarStorageMoveBlockedNone {
			self.take()
			return
		}
		left := self.current().leftOf(now.move.Key)
		if left != nil && len(left.turnOn) != 0 {
			// it is asked anew who has to be on
			self.change(func(state *sidecarStorageMoveViewState) { state.left = nil })
		}
		self.act(SidecarStorageMoveActGoOnWithout, func(ctx context.Context) (*SidecarResult, error) {
			result, err := self.source.goOnWithout(ctx, now.migration, left.all())
			if err != nil || result == nil || result.left == nil {
				return result, err
			}
			names := self.pages.names()
			self.do(func() {
				self.change(func(state *sidecarStorageMoveViewState) {
					state.left, state.leftKey, state.leftNames = result.left, now.move.Key, names
					state.planVersion += 1
				})
			})
			// Left or TurnOn says it, and no notice beside it
			return &SidecarResult{Ok: true}, nil
		})
	})
}

// Answers what the move of key asks about WaitsForName: remove takes that device out
// of the network too, else it stays in it. The move goes on after either.
func (self *SidecarStorageMoveViewController) AnswerRemovedDevice(key string, remove bool) {
	self.do(func() {
		now := self.moveNow()
		if now == nil || now.move.Key != key {
			return
		}
		if shown := self.current().move; now.move.NotHere || now.move.WaitsForId != SidecarStorageMoveWaitsForRemovedDevice || shown.WaitsForName != now.move.WaitsForName {
			// it asks about another device than the one that was shown
			self.take()
			return
		}
		self.act(SidecarStorageMoveActRemovedDevice, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.answerRemovedDevice(ctx, now.migration, remove)
		})
	})
}

// Ends the answer of the session that the move of key waits for, as Stop does in the
// session: the person can go on in it once this device has changed over.
func (self *SidecarStorageMoveViewController) PauseSession(key string) {
	self.do(func() {
		if now := self.moveNow(); now != nil && now.move.Key == key && !now.move.NotHere && now.move.WaitsForId == SidecarStorageMoveWaitsForSession {
			self.act(SidecarStorageMoveActPauseSession, func(ctx context.Context) (*SidecarResult, error) {
				return self.source.pauseSession(ctx, now.migration)
			})
		}
	})
}

func (self *SidecarStorageMoveViewController) act(actId string, act func(ctx context.Context) (*SidecarResult, error)) {
	self.change(func(state *sidecarStorageMoveViewState) {
		state.actId = actId
		state.noticeId, state.noticeText = SidecarStorageNoticeNone, ""
	})
	sidecarViewSend(self.sidecarView, &self.acts, act, func(result *SidecarResult, err error) {
		noticeId, text := sidecarStorageNoticeOf(result, err)
		self.change(func(state *sidecarStorageMoveViewState) {
			state.actId = ""
			state.noticeId, state.noticeText = noticeId, text
		})
		if self.stopped {
			// start takes what the page shows then
			return
		}
		self.take()
		self.refresh(false)
	})
}

// The notice was seen.
func (self *SidecarStorageMoveViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarStorageMoveViewState) {
			state.noticeId, state.noticeText = SidecarStorageNoticeNone, ""
		})
	})
}

// The page now, whole.
func (self *SidecarStorageMoveViewController) GetSnapshot() *SidecarStorageMoveSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, its repos as what changed since the version the app holds.
func (self *SidecarStorageMoveViewController) GetSnapshotSince(version int64) *SidecarStorageMoveSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarStorageMoveRepoRow]
	if held != nil {
		heldWindow = &held.window
	}
	snapshot := &SidecarStorageMoveSnapshot{
		Version:    nowVersion,
		Read:       sidecarReadWithRows(&state.read, &state.reposRead).snapshot(),
		Moves:      NewSidecarStorageMoveRowList(),
		Rows:       NewSidecarStorageMoveRepoRowList(),
		ActId:      state.actId,
		NoticeId:   state.noticeId,
		NoticeText: state.noticeText,
	}
	snapshot.Moves.addAll(state.moves...)
	snapshot.List = sidecarListWindowOf(&state.window, heldWindow, snapshot.Rows.Add)
	if state.shownKey != "" {
		move := state.move
		move.PlanVersion = state.planVersion
		move.Places = NewSidecarStorageMovePlaceList()
		move.Places.addAll(state.places...)
		move.Devices = NewSidecarStorageMoveDeviceRowList()
		move.Devices.addAll(state.devices...)
		move.Left = NewSidecarStorageMoveLeftRowList()
		move.TurnOn = NewSidecarStorageMoveTurnOnRowList()
		if left := state.leftOf(move.Key); left != nil && move.StepId == SidecarStorageMoveStepLost {
			for i, repoId := range left.all() {
				key := repoId.String()
				move.Left.Add(&SidecarStorageMoveLeftRow{Key: key, Name: state.leftNames[key], Keyless: len(left.repoIds) <= i})
			}
			move.TurnOn.addAll(left.turnOn...)
		}
		move.setWords(len(state.clash.choiceIds) != 0)
		snapshot.Move = &move
	}
	if len(state.clash.choiceIds) != 0 {
		clash := state.clash.shown
		clash.Version = state.clashVersion
		clash.ChoiceIds = NewStringList()
		clash.ChoiceIds.addAll(state.clash.choiceIds...)
		snapshot.Clash = &clash
	}
	return snapshot
}
