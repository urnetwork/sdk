//go:build !ios_extension && !sidecar_page

package sdk

// network_menu_rows.go -- the network part of a desktop menu as its rows
// (sidecar DESIGN-UI.md D1 to D4). Each row says what its line is, with ids,
// names and counts in place of words, and what a click does. macOS, Windows and
// Linux look up the words and draw the rows in this order.

import (
	"fmt"
	"strings"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// Where a row stands. The first and the last are on the menu itself, the
	// others are its submenus. A section without rows is not shown.
	NetworkMenuSectionTop       = "top"
	NetworkMenuSectionDevices   = "devices"
	NetworkMenuSectionListeners = "listeners"
	NetworkMenuSectionPrograms  = "programs"
	NetworkMenuSectionLeftOpen  = "left_open"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// says something: a click does nothing
	NetworkMenuRowLabel = "label"
	// a click copies CopyText
	NetworkMenuRowCopy = "copy"
	// a click opens ScreenId in the app
	NetworkMenuRowOpen      = "open"
	NetworkMenuRowSeparator = "separator"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// What a row's line says, and the fields it says it with. Every other field
	// of the row is empty.

	// changes wait for the store: HolderId, Offline, Count
	NetworkMenuLineSync = "sync"
	// over this device, or over its listeners: BadgeId
	NetworkMenuLineThisDevice = "this_device"
	// "laptop — macOS · paired": Name, Detail for its platform, Paired
	NetworkMenuLineDevice = "device"
	// over the devices that are offline
	NetworkMenuLineOffline = "offline"
	// "3 more": Count
	NetworkMenuLineMore = "more"
	// not read yet
	NetworkMenuLineLoading = "loading"
	// a list with nothing in it
	NetworkMenuLineNone           = "none"
	NetworkMenuLineSignInRequired = "sign_in_required"
	NetworkMenuLineDevicesFailed  = "devices_failed"
	// "Pair a device…"
	NetworkMenuLinePairDevice = "pair_device"
	// over another device's listeners: Name, BadgeId
	NetworkMenuLineGroup = "group"
	// "Review in app"
	NetworkMenuLineReviewInApp = "review_in_app"
	// "192.0.2.20:5432 (postgres) · Blocked · grant": Name for its address,
	// Detail for its description, BadgeId, Rule
	NetworkMenuLineListener = "listener"
	// "● name — 12 of 20 · about 10 min left": Program
	NetworkMenuLineProgram        = "program"
	NetworkMenuLineProgramsEmpty  = "programs_empty"
	NetworkMenuLineProgramsFailed = "programs_failed"
	// what waits in Left open: QuestionCount, WorkCount, ProblemCount, Amber,
	// and beside them what KeptId says
	NetworkMenuLineLeftOpen = "left_open"
	// nothing waits there, and this device keeps unsaved work: KeptCount folders
	NetworkMenuLineLeftOpenKept = "left_open_kept"
	// nothing waits there, and whether there is unsaved work can't be read
	NetworkMenuLineLeftOpenKeptUnread = "left_open_kept_unread"
	// Left open alone: no number, and no word that there is nothing. Something
	// else waits there, or it isn't known yet
	NetworkMenuLineLeftOpenOther = "left_open_other"
	// nothing is left behind: NothingLeft
	NetworkMenuLineLeftOpenNone        = "left_open_none"
	NetworkMenuLineLeftOpenLoading     = "left_open_loading"
	NetworkMenuLineLeftOpenUnavailable = "left_open_unavailable"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// what a row opens in the app: BR1, ST3, ST18, T13, T14 with the program of
	// TargetId, and T35
	NetworkMenuScreenBridge        = "bridge"
	NetworkMenuScreenStorage       = "storage"
	NetworkMenuScreenPairedDevices = "paired_devices"
	NetworkMenuScreenPrograms      = "programs"
	NetworkMenuScreenProgram       = "program"
	NetworkMenuScreenThreads       = "threads"
)

// One row of the menu. Names, descriptions and rules are other people's and
// machines' words, on one line, to be shown as text alone.
type NetworkMenuRow struct {
	// what the row is with where its click goes: the same in two snapshots only
	// while the click means the same (GetRow)
	Key string
	// a NetworkMenuSection, a NetworkMenuRow and a NetworkMenuLine constant
	SectionId string
	KindId    string
	LineId    string

	Name   string
	Detail string
	Paired bool
	// a NetworkMenuBadge constant, none where the row is plainly reachable
	BadgeId string
	Rule    string
	Count   int64

	// where the network's data is kept, as SyncHolder
	HolderId string
	Offline  bool

	Program *NetworkMenuProgram

	QuestionCount int64
	WorkCount     int64
	ProblemCount  int64
	// something of it waits on the person for long
	Amber bool
	// Left open's: a SidecarLeftOpenKept* value, and how many folders
	KeptId    string
	KeptCount int64

	CopyText string
	// a NetworkMenuScreen constant
	ScreenId string
	TargetId string
	// the Left open that ScreenId opens
	ThreadVersion int64
}

type NetworkMenuRowList struct {
	exportedList[*NetworkMenuRow]
}

func NewNetworkMenuRowList() *NetworkMenuRowList {
	return &NetworkMenuRowList{exportedList: *newExportedList[*NetworkMenuRow]()}
}

// The row of key while the menu still has it, for a click: nil once what it
// would copy or open is gone, and after Close. A menu can deliver a click long
// after it drew the row, so an app acts on this answer and not on the row drawn.
func (self *NetworkMenuViewController) GetRow(key string) *NetworkMenuRow {
	if key == "" || self.ctx.Err() != nil {
		return nil
	}
	for _, row := range self.GetSnapshot().Rows.getAll() {
		if row.Key == key {
			return row
		}
	}
	return nil
}

// The rows of one snapshot, as they are added.
type networkMenuRows struct {
	rows  []*NetworkMenuRow
	keys  map[string]int
	count map[string]int
}

func (self *networkMenuRows) add(sectionId string, kindId string, row NetworkMenuRow) {
	row.SectionId, row.KindId = sectionId, kindId
	key := strings.Join([]string{sectionId, kindId, row.LineId, row.CopyText, row.ScreenId, row.TargetId}, "|")
	if row.ThreadVersion != 0 {
		key = fmt.Sprintf("%s|%d", key, row.ThreadVersion)
	}
	self.keys[key] += 1
	if n := self.keys[key]; 1 < n {
		key = fmt.Sprintf("%s#%d", key, n)
	}
	row.Key = key
	self.rows = append(self.rows, &row)
	self.count[sectionId] += 1
}

func (self *networkMenuRows) label(sectionId string, lineId string) {
	self.add(sectionId, NetworkMenuRowLabel, NetworkMenuRow{LineId: lineId})
}

// A line between groups, never at a section's top.
func (self *networkMenuRows) separator(sectionId string) {
	if self.count[sectionId] != 0 {
		self.add(sectionId, NetworkMenuRowSeparator, NetworkMenuRow{})
	}
}

// The menu's rows for snapshot.
func networkMenuRowsOf(snapshot *NetworkMenuSnapshot) []*NetworkMenuRow {
	rows := &networkMenuRows{keys: map[string]int{}, count: map[string]int{}}
	if snapshot.ShowSyncStatus {
		rows.add(NetworkMenuSectionTop, NetworkMenuRowOpen, NetworkMenuRow{
			LineId: NetworkMenuLineSync, HolderId: snapshot.SyncHolder, Offline: snapshot.SyncOffline, Count: int64(snapshot.SyncWaitingCount),
			ScreenId: NetworkMenuScreenStorage,
		})
	}
	if snapshot.ThisDevice != nil {
		rows.label(NetworkMenuSectionTop, NetworkMenuLineThisDevice)
		rows.addDevice(NetworkMenuSectionTop, snapshot.ThisDevice)
	}
	rows.addDevices(snapshot)
	rows.addListeners(snapshot)
	rows.addPrograms(snapshot)
	rows.addLeftOpen(snapshot)
	return rows.rows
}

func (self *networkMenuRows) addDevice(sectionId string, device *NetworkMenuDevice) {
	self.add(sectionId, NetworkMenuRowCopy, NetworkMenuRow{
		LineId: NetworkMenuLineDevice, Name: sidecarShownName(device.Name), Detail: device.Platform, Paired: device.Paired, CopyText: device.CopyText,
	})
}

func (self *networkMenuRows) more(sectionId string, count int, screenId string) {
	if count <= 0 {
		return
	}
	self.separator(sectionId)
	kindId := NetworkMenuRowLabel
	if screenId != "" {
		kindId = NetworkMenuRowOpen
	}
	self.add(sectionId, kindId, NetworkMenuRow{LineId: NetworkMenuLineMore, Count: int64(count), ScreenId: screenId})
}

// D2: the devices that are online, then the others under Offline.
func (self *networkMenuRows) addDevices(snapshot *NetworkMenuSnapshot) {
	const sectionId = NetworkMenuSectionDevices
	switch peers := snapshot.Peers.getAll(); {
	case !snapshot.Loaded && snapshot.ErrorId == NetworkMenuErrorSignInRequired:
		self.label(sectionId, NetworkMenuLineSignInRequired)
	case !snapshot.Loaded && snapshot.ErrorId != NetworkMenuErrorNone:
		self.label(sectionId, NetworkMenuLineDevicesFailed)
	case !snapshot.Loaded:
		self.label(sectionId, NetworkMenuLineLoading)
	case len(peers) == 0:
		self.label(sectionId, NetworkMenuLineNone)
	default:
		offline := false
		for _, peer := range peers {
			if !peer.Online && !offline {
				offline = true
				self.separator(sectionId)
				self.label(sectionId, NetworkMenuLineOffline)
			}
			self.addDevice(sectionId, peer)
		}
		self.more(sectionId, snapshot.PeerOverflowCount, "")
	}
	if snapshot.ShowPairDevice {
		self.separator(sectionId)
		self.add(sectionId, NetworkMenuRowOpen, NetworkMenuRow{LineId: NetworkMenuLinePairDevice, ScreenId: NetworkMenuScreenPairedDevices})
	}
}

// D3: each device's listeners under its name. Until the person has acknowledged
// what publishing them tells the network, the list's place says to review it in
// the app, never that it is empty.
func (self *networkMenuRows) addListeners(snapshot *NetworkMenuSnapshot) {
	const sectionId = NetworkMenuSectionListeners
	review := func() {
		self.add(sectionId, NetworkMenuRowOpen, NetworkMenuRow{LineId: NetworkMenuLineReviewInApp, ScreenId: NetworkMenuScreenBridge})
	}
	switch snapshot.ListenersState {
	case NetworkMenuListenersUnavailable:
		return
	case NetworkMenuListenersLoading:
		self.label(sectionId, NetworkMenuLineLoading)
		return
	case NetworkMenuListenersShown:
	default:
		// the app's Bridge says why a list could not be read
		review()
		return
	}
	for _, group := range snapshot.ListenerGroups.getAll() {
		self.separator(sectionId)
		header := NetworkMenuRow{LineId: NetworkMenuLineGroup, Name: sidecarShownName(group.DeviceName), BadgeId: networkMenuRowBadge(group.Badge)}
		if group.ThisDevice {
			header.LineId, header.Name = NetworkMenuLineThisDevice, ""
		}
		self.add(sectionId, NetworkMenuRowLabel, header)
		if group.ReviewInApp {
			review()
		}
		for _, entry := range group.Entries.getAll() {
			row := NetworkMenuRow{
				LineId: NetworkMenuLineListener, Name: sidecarShownName(entry.Address), BadgeId: networkMenuRowBadge(entry.Badge), CopyText: entry.CopyText,
			}
			// a socket's and a name's address say what they are
			if entry.Kind != "sock" && entry.Kind != "tls" {
				row.Detail = sidecarShownName(entry.ListenerDescription)
			}
			if entry.Badge == NetworkMenuBadgeBlocked {
				row.Rule = sidecarShownName(entry.Rule)
			}
			self.add(sectionId, NetworkMenuRowCopy, row)
		}
	}
	if self.count[sectionId] == 0 {
		self.label(sectionId, NetworkMenuLineNone)
	}
	self.more(sectionId, snapshot.ListenerOverflowCount, "")
}

func networkMenuRowBadge(badge string) string {
	if badge == NetworkMenuBadgeReachable {
		return NetworkMenuBadgeNone
	}
	return badge
}

// D4: the programs in the order they were given, needs you first.
func (self *networkMenuRows) addPrograms(snapshot *NetworkMenuSnapshot) {
	const sectionId = NetworkMenuSectionPrograms
	switch snapshot.ProgramsState {
	case NetworkMenuProgramsUnavailable, NetworkMenuProgramsSignedOut:
	case NetworkMenuProgramsLoading:
		self.label(sectionId, NetworkMenuLineLoading)
	case NetworkMenuProgramsShown:
		for _, program := range snapshot.Programs.getAll() {
			shown := *program
			shown.Name, shown.ProgressUnit = sidecarShownName(program.Name), sidecarShownName(program.ProgressUnit)
			self.add(sectionId, NetworkMenuRowOpen, NetworkMenuRow{
				LineId: NetworkMenuLineProgram, Name: shown.Name, Program: &shown, ScreenId: NetworkMenuScreenProgram, TargetId: program.ProgramId,
			})
		}
		self.more(sectionId, snapshot.ProgramOverflowCount, NetworkMenuScreenPrograms)
		if self.count[sectionId] == 0 {
			self.label(sectionId, NetworkMenuLineProgramsEmpty)
		}
	case NetworkMenuProgramsEmpty:
		self.label(sectionId, NetworkMenuLineProgramsEmpty)
	default:
		self.label(sectionId, NetworkMenuLineProgramsFailed)
	}
}

// Left open's words. A read that failed is not a count of nothing, and unsaved work is said whatever was read.
func (self *networkMenuRows) addLeftOpen(snapshot *NetworkMenuSnapshot) {
	const sectionId = NetworkMenuSectionLeftOpen
	open := func(lineId string) {
		row := NetworkMenuRow{LineId: lineId, ScreenId: NetworkMenuScreenThreads, ThreadVersion: snapshot.ThreadVersion,
			KeptId: snapshot.KeptId, KeptCount: int64(snapshot.KeptCount)}
		if lineId == NetworkMenuLineLeftOpen {
			row.Amber = snapshot.ThreadAmber
			row.QuestionCount, row.WorkCount, row.ProblemCount = int64(snapshot.ThreadQuestions), int64(snapshot.ThreadWork), int64(snapshot.ThreadProblems)
		}
		self.add(sectionId, NetworkMenuRowOpen, row)
	}
	isRead := snapshot.ThreadsState == NetworkMenuThreadsReady && 0 < snapshot.ThreadVersion &&
		0 <= snapshot.ThreadQuestions && 0 <= snapshot.ThreadWork && 0 <= snapshot.ThreadProblems
	switch {
	case snapshot.ThreadsState == "":
	case isRead && 0 < snapshot.ThreadQuestions+snapshot.ThreadWork+snapshot.ThreadProblems:
		open(NetworkMenuLineLeftOpen)
	case snapshot.KeptId == SidecarLeftOpenKeptWork:
		open(NetworkMenuLineLeftOpenKept)
	case snapshot.ThreadsState == NetworkMenuThreadsLoading:
		self.label(sectionId, NetworkMenuLineLeftOpenLoading)
	case !isRead:
		self.label(sectionId, NetworkMenuLineLeftOpenUnavailable)
	case snapshot.KeptId == SidecarLeftOpenKeptUnread:
		open(NetworkMenuLineLeftOpenKeptUnread)
	case snapshot.NothingLeft:
		open(NetworkMenuLineLeftOpenNone)
	default:
		open(NetworkMenuLineLeftOpenOther)
	}
}
