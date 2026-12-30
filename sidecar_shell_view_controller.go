//go:build !ios_extension && !sidecar_page

// The apps' shell in one controller (DESIGN-UI.md Tabs, A1, ST1): whether the sidecar's tabs show for this build and
// sign-in, the bar's tabs with their badges, the rows the sidecar adds to Account and Settings, each area's state, the
// migration bar's line, and where a tap and a link go. Every app draws its snapshot. The rules are in
// sidecar_shell_rules.go.
//
// It opens from the Api and not from a Sidecar, since it decides whether there may be one: the app's host asks IsOpen
// before it opens a Sidecar, hands it over with AttachSidecar, and takes it back with AttachSidecar(nil) before it
// closes it. The controller holds the Sidecar for its badges, areas and bar alone and never closes it.
//
// The shell is closed at first, by the same rule on every platform (UI-86): the server says when the person's network
// has the sidecar service, and until then each app shows the tabs it has always had. An answer belongs to the sign-in it
// was asked for, and one still out for a sign-in before is dropped. The last yes is remembered with the account's own
// settings (local_state_sidecar_available.go), so the tabs stay while the server can't be reached, over a restart too,
// and each area says that it is offline; a no closes the shell at once and signing out forgets the yes. The developer
// switch's position is the app's to keep, since only the app knows when its storage is readable.
//
// Start it once, as the app starts, and leave it running: the shell shows for as long as the app does.

package sdk

import (
	"context"
	"slices"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarShellListener interface {
	ShellChanged()
}

// One tab of the bar.
type SidecarShellTab struct {
	// a SidecarShellTab* value
	Id string `json:"id"`
	// the first screen it draws, a SidecarShellScreen* value
	ScreenId string `json:"screen_id"`
	// the badge shows BadgeCount, with a plus where there are more
	HasBadge   bool  `json:"has_badge"`
	BadgeCount int64 `json:"badge_count"`
	BadgeOver  bool  `json:"badge_over"`
	// its icon moves: Bot's while an agent is at work on any of the person's devices, Burner's while mail moves on this
	// one (sidecar_shell_working.go). Always false on the other tabs and where the sidecar's tabs are not open
	Working bool `json:"working"`
	// a dot on its icon, without a number: an agent on any of the person's devices waits for the person, for an approval
	// or an answer. The tab's accessible name says so too. Always false on the tabs but Bot's and where the sidecar's
	// tabs are not open
	NeedsYou bool `json:"needs_you"`
}

// The bar's tabs, in order.
type SidecarShellTabList struct {
	exportedList[*SidecarShellTab]
}

// One row the sidecar adds to a list of Account or Settings.
type SidecarShellRow struct {
	// a SidecarShellRow* value
	Id string `json:"id"`
	// the titled group it is under, a SidecarShellGroup* value; "" for none, as each of Account's
	GroupId string `json:"group_id"`
	// the row opens its screen; false where this build has no such screen
	Enabled bool `json:"enabled"`
	// why its area is not open, as the area's ReasonId; "" where it is, or is not known
	ReasonId string `json:"reason_id"`
}

// A list's rows, in order.
type SidecarShellRowList struct {
	exportedList[*SidecarShellRow]
}

// One area of the sidecar and whether it is open on this network.
type SidecarShellArea struct {
	// burner, bot, support, compute, team, bridge, connected_apps or storage
	Id string `json:"id"`
	// a SidecarShellArea* value
	StateId string `json:"state_id"`
	// why it is off or not built, as the core says it
	ReasonId string `json:"reason_id"`
}

// The areas, in the core's order; none while they are not known.
type SidecarShellAreaList struct {
	exportedList[*SidecarShellArea]
}

// The migration bar's one line above every tab (ST1), as SidecarStorage.Bar counts it.
type SidecarShellBar struct {
	// the snapshot's version: the skipped repos are a list
	Version int64 `json:"version"`
	// none, waiting, outside, moving, skipped, countdown, ends, plan_end or offer. outside: how much isn't in the store, and
	// not whose or where; ends: a countdown, and not on whose storage; offer: the plan's storage with our servers is ready,
	// and nothing moves before the person starts it. An app has a sentence for each, and no other case; a plan_end and an
	// offer have their own in Lines
	KindId           string      `json:"kind_id"`
	RepoCount        int64       `json:"repo_count"`
	ByteCount        int64       `json:"byte_count"`
	MovedByteCount   int64       `json:"moved_byte_count"`
	HolderName       string      `json:"holder_name"`
	DestinationName  string      `json:"destination_name"`
	SkippedRepoNames *StringList `json:"skipped_repo_names"`
	// a countdown's or a grace's end, 0 for none
	EndsAtMillis int64 `json:"ends_at_millis"`
	// the days until then, of which a part counts as one, and 1 at the least; 0 for none
	DaysLeft int64 `json:"days_left"`
	// its button, a SidecarShellBarAction* value, and the screen that opens
	ActionId string `json:"action_id"`
	ScreenId string `json:"screen_id"`
	// plan_end and offer: what the bar says, in its order. A tap opens the storage's page for the first, the move's for the
	// second, which has no button on a device that doesn't hold the store. Empty for every other kind
	Lines *SidecarStorageLineList `json:"lines"`
}

// The quiet status lines (ST2): at the foot of Burner's lists and Bot's run, in a sidebar's foot and in a menu. They open
// Storage, and are never the bar.
type SidecarShellSync struct {
	// none; waiting: changes wait for the network's store; offline: its holder is out of reach
	StateId     string `json:"state_id"`
	HolderName  string `json:"holder_name"`
	QueuedCount int64  `json:"queued_count"`
	// whose store is at its cap, "" for none, and whether this device holds it and so can change the cap
	FullHolderName string `json:"full_holder_name"`
	FullHere       bool   `json:"full_here"`
}

// The shell as it is now.
type SidecarShellSnapshot struct {
	Version int64 `json:"version"`
	// the sidecar's tabs show, and the host may run a Sidecar
	Open bool `json:"open"`
	// Tabs is the sidecar's bar, each tab with its title under its icon. Else the app shows the bar it has always had,
	// in its own order and style: Tabs names the places every such bar has
	Titled       bool                  `json:"titled"`
	Tabs         *SidecarShellTabList  `json:"tabs"`
	AccountRows  *SidecarShellRowList  `json:"account_rows"`
	SettingsRows *SidecarShellRowList  `json:"settings_rows"`
	Areas        *SidecarShellAreaList `json:"areas"`
	Bar          *SidecarShellBar      `json:"bar"`
	Sync         *SidecarShellSync     `json:"sync"`
	// a SidecarShellWarning* value
	WarningId string `json:"warning_id"`
	// The network needs a newer version of URnetwork: one line over every page of the sidecar, with the way to update,
	// and in the place of what a page can't load. What is on the device stays readable, and the VPN isn't touched. It
	// ends by itself (sidecar_update.go)
	UpdateRequired bool `json:"update_required"`
	// The network has as many devices connected as its plan allows, so this one isn't: one line over the same pages,
	// with how many of how many and what helps, which each app shows by the rules of its store. nil for not so. It ends
	// by itself, within a minute once another device disconnects
	DeviceLimit *SidecarLimitText `json:"device_limit"`
	// Open "Bring this device's files in" by itself now, over what shows (OpenStorageJoinViewController): this device has
	// files of its own, the network's storage is found, and nobody opened the page here since. False for good once its
	// controller has started, also after a restart
	OpensStorageJoin bool `json:"opens_storage_join"`
}

// Where a link lands.
type SidecarShellLanding struct {
	// the tab to select, "" to keep the selected one
	TabId string `json:"tab_id"`
	// reach the tab as a tap on it does (TabTap); else show it as it was left
	Tap bool `json:"tap"`
	// the screens to put on it, in order
	ScreenIds *StringList `json:"screen_ids"`
	// where the last screen already shows, with the same ItemId, keep it rather than put a second on it
	Once bool `json:"once"`
	// what the last screen shows, "" for a screen that is one: the program's id, the approval's, or the message's
	ItemId string `json:"item_id"`
	// SidecarShellScreenSession: what OpenHarnessThreadViewController takes beside ItemId, the agent. "" for another
	HarnessId string `json:"harness_id"`
	RunId     string `json:"run_id"`
}

// The bar as its source answers it; the zero value is no bar.
type sidecarShellBarState struct {
	kindId           string
	repoCount        int64
	byteCount        int64
	movedByteCount   int64
	holderName       string
	destinationName  string
	skippedRepoNames []string
	endsAtMillis     int64
	// of an offer: this device holds the store that would move
	holderThis bool
}

// What the snapshot is made of.
type sidecarShellState struct {
	gate sidecarShellGate
	// the sign-in the gate's answers are of, 0 for none
	signInId      int64
	burnerUnread  sidecarShellCount
	supportUnread sidecarShellCount
	areas         []SidecarShellArea
	bar           sidecarShellBarState
	sync          SidecarShellSync
	joinOpens     bool
	warningId     string
	// the network needs a newer version
	standing      sidecarShellStanding
	botWorking    bool
	burnerWorking bool
	botNeedsYou   bool
}

// Where the shell reads the network's answer. Safe for concurrent use.
type sidecarShellSource interface {
	// The sign-in held now, 0 for none: another id at each sign-in, the same one through its token's renewals.
	signInId() int64
	// Whether the server has the sidecar open for that sign-in; an error once it is not the one held.
	available(ctx context.Context, signInId int64) (bool, error)
	// Whether the last answer kept for that sign-in's account was a yes, and keeps this one.
	remembered(signInId int64) bool
	remember(signInId int64, available bool)
}

// What the shell reads of the attached Sidecar. Safe for concurrent use.
type sidecarShellOwner interface {
	// Calls changed at each change of what the reads below answer, until the answers close. Subscribed before the first
	// read.
	listen(changed sidecarShellChanged) []Sub
	// Tells what moves the icons of Bot and Burner, from two that are still, until the answer closes, which waits for
	// nothing.
	listenWorking(changed sidecarShellWorkingChanged) Sub
	unread(ctx context.Context) (sidecarShellUnread, error)
	areas(ctx context.Context) ([]SidecarShellArea, error)
	// false for no answer, which keeps the bar shown
	bar(ctx context.Context) (sidecarShellBarState, bool)
	// the same of the status lines
	sync(ctx context.Context) (SidecarShellSync, bool)
	// whether the storage's join page is to open by itself, false while it isn't known
	joinOpens() bool
	// a SidecarShellWarning* value, none while it isn't known
	warning() string
	// what keeps the whole Sidecar from what is new
	standing(ctx context.Context) (sidecarShellStanding, error)
}

type sidecarShellStanding struct {
	// the network needs a newer version of this app
	updateRequired bool
	// SidecarShellSnapshot.DeviceLimit
	deviceLimit *SidecarLimitText
}

// The unread counts of the badges.
type sidecarShellUnread struct {
	burner  sidecarShellCount
	support sidecarShellCount
}

// What a Sidecar tells: a count's or the areas' new answer, and that the bar, the status lines, the warning or the
// update are to be read again.
type sidecarShellChanged struct {
	unread  func(unread sidecarShellUnread)
	areas   func(areas []SidecarShellArea)
	bar     func()
	sync    func()
	warning func()
	update  func()
}

// The controller. Safe for concurrent use.
type SidecarShellViewController struct {
	*sidecarView[sidecarShellState]
	source sidecarShellSource

	// the goroutine's own
	owner         sidecarShellOwner
	following     bool
	ownerSubs     []Sub
	ownerId       int64
	availableAsks sidecarViewAsks
	// the sign-in the last ask is for
	availableSignInId int64
	unreadAsks        sidecarViewAsks
	areaAsks          sidecarViewAsks
	updateAsks        sidecarViewAsks
	// what moves the icons (sidecar_shell_working.go): followed under workingId while the app is not hidden
	workingHold   time.Duration
	hidden        bool
	workingSub    Sub
	workingId     int64
	botWorking    sidecarShellWorking
	burnerWorking sidecarShellWorking
}

func newSidecarShellViewController(ctx context.Context, source sidecarShellSource, settings *sidecarShellSettings) *SidecarShellViewController {
	self := &SidecarShellViewController{source: source, workingHold: settings.WorkingHold}
	// open from the first snapshot where it was open before
	opening := sidecarShellState{signInId: source.signInId()}
	opening.gate.restart(opening.signInId != 0 && source.remembered(opening.signInId))
	self.sidecarView = newSidecarView(ctx, settings.View, opening, sidecarViewHooks[sidecarShellState]{start: self.start, stop: self.stop})
	return self
}

// Holds the answers of signInId: another one starts from what is remembered for its account.
func (self *SidecarShellViewController) follow(signInId int64) {
	if self.current().signInId == signInId {
		return
	}
	remembered := signInId != 0 && self.source.remembered(signInId)
	self.change(func(state *sidecarShellState) {
		state.signInId = signInId
		state.gate.restart(remembered)
	})
}

// Calls listener once for the changes of the snapshot that come together, until the answer closes.
func (self *SidecarShellViewController) AddListener(listener SidecarShellListener) Sub {
	return self.listen(listener.ShellChanged)
}

// The build's own fact, once, before Start: whether it has the developer switch.
func (self *SidecarShellViewController) SetBuild(developerSwitchAllowed bool) {
	self.do(func() {
		self.change(func(state *sidecarShellState) {
			state.gate.developerAllowed = developerSwitchAllowed
		})
		self.askAvailable()
	})
}

// The developer switch's position, which the app keeps. A build without the switch ignores it.
func (self *SidecarShellViewController) SetDeveloperShell(on bool) {
	self.do(func() {
		self.change(func(state *sidecarShellState) {
			state.gate.developer = on
		})
	})
}

// Asks whether the server has the sidecar open for the sign-in held now: at each sign-in and sign-out, and as the app
// comes to the front. The answer in place stays while the same sign-in is asked for again, and one ask is out at a time,
// so an app says each of its own changes without counting them.
func (self *SidecarShellViewController) RefreshAvailability() {
	self.do(self.askAvailable)
}

func (self *SidecarShellViewController) askAvailable() {
	signInId := self.source.signInId()
	self.follow(signInId)
	if signInId == 0 {
		self.availableAsks.drop()
		return
	}
	if self.availableAsks.asking() && self.availableSignInId == signInId {
		return
	}
	self.availableSignInId = signInId
	sidecarViewAsk(self.sidecarView, &self.availableAsks, func(ctx context.Context) (bool, error) {
		return self.source.available(ctx, signInId)
	}, func(available bool, err error) {
		held := self.source.signInId() == signInId
		if held && err == nil {
			self.source.remember(signInId, available)
		}
		self.change(func(state *sidecarShellState) {
			if held {
				state.gate.answer(available, err)
			} else {
				state.gate.available = false
			}
		})
	})
}

// Whether the shell is open for the sign-in held now. The host asks it before it opens a Sidecar: it is exact at once
// when a sign-in ends or is replaced, before the snapshot follows.
func (self *SidecarShellViewController) IsOpen() bool {
	state := self.current()
	gate := state.gate
	if signInId := self.source.signInId(); signInId == 0 || signInId != state.signInId {
		gate.available = false
	}
	return gate.open()
}

// Whether the snapshot is the answer for the sign-in held now: the server's, or the one remembered. A read that failed
// with none remembered settles as closed, and signed out nothing does. An app that opened at an address waits for it
// before it asks where that lands, since the tabs are not known until then. The listeners hear it change, also where
// nothing they can see does.
func (self *SidecarShellViewController) IsSettled() bool {
	state := self.current()
	return state.signInId == self.source.signInId() && state.gate.settled
}

func (self *SidecarShellViewController) start() {
	self.following = true
	self.askAvailable()
	self.followOwner()
}

func (self *SidecarShellViewController) stop() {
	self.following = false
	self.leaveOwner()
}

// Opens the shell over this Api, which it ends with. The app calls SetBuild and Start next.
func (self *Api) OpenSidecarShellViewController() *SidecarShellViewController {
	return newSidecarShellViewController(self.ctx, &sidecarShellApiSource{api: self}, defaultSidecarShellSettings())
}

// Whether the shell reads this Api. A host whose device has another one closes this shell and opens one over that.
func (self *SidecarShellViewController) ReadsApi(api *Api) bool {
	source, ok := self.source.(*sidecarShellApiSource)
	return ok && api != nil && source.api == api
}

// Shows this Sidecar's badges, areas and migration bar, and none of the one before; nil for none, which the host calls
// before it closes the one it attached.
func (self *SidecarShellViewController) AttachSidecar(owner *Sidecar) {
	if owner == nil {
		self.attach(nil)
		return
	}
	if source, ok := self.source.(*sidecarShellApiSource); ok {
		sidecarShellNames(owner, source.api)
	}
	self.attach(newSidecarShellOwner(owner))
}

func (self *SidecarShellViewController) attach(owner sidecarShellOwner) {
	self.do(func() {
		self.leaveOwner()
		self.owner = owner
		self.change(func(state *sidecarShellState) {
			state.burnerUnread = sidecarShellCount{}
			state.supportUnread = sidecarShellCount{}
			state.areas = nil
			state.bar = sidecarShellBarState{}
			state.sync = SidecarShellSync{}
			state.joinOpens = false
			state.warningId = SidecarShellWarningNone
			state.standing = sidecarShellStanding{}
		})
		if self.following {
			self.followOwner()
		}
	})
}

// Stops hearing the Sidecar, whose answers still out are dropped with it.
func (self *SidecarShellViewController) leaveOwner() {
	self.ownerId += 1
	self.leaveWorking()
	self.unreadAsks.drop()
	self.areaAsks.drop()
	self.updateAsks.drop()
	for _, sub := range self.ownerSubs {
		sub.Close()
	}
	self.ownerSubs = nil
}

// Hears the Sidecar's changes, then reads it once. What a change carries is newer than a read still out, which it
// replaces.
func (self *SidecarShellViewController) followOwner() {
	if self.owner == nil {
		return
	}
	owner, ownerId := self.owner, self.ownerId
	told := func(set func()) {
		self.do(func() {
			if self.ownerId == ownerId {
				set()
			}
		})
	}
	self.ownerSubs = owner.listen(sidecarShellChanged{
		unread: func(unread sidecarShellUnread) {
			told(func() {
				self.unreadAsks.drop()
				self.setUnread(unread)
			})
		},
		areas: func(areas []SidecarShellArea) {
			told(func() {
				self.areaAsks.drop()
				self.setAreas(areas)
			})
		},
		bar: func() {
			told(self.readBar)
		},
		sync: func() {
			told(self.readSync)
		},
		warning: func() {
			told(self.readWarning)
		},
		update: func() {
			told(self.readUpdate)
		},
	})
	sidecarViewAsk(self.sidecarView, &self.unreadAsks, owner.unread, func(unread sidecarShellUnread, err error) {
		if err == nil {
			self.setUnread(unread)
		}
	})
	sidecarViewAsk(self.sidecarView, &self.areaAsks, owner.areas, func(areas []SidecarShellArea, err error) {
		if err == nil {
			self.setAreas(areas)
		}
	})
	self.readBar()
	self.readSync()
	self.readWarning()
	self.readUpdate()
	self.followWorking()
}

func (self *SidecarShellViewController) setUnread(unread sidecarShellUnread) {
	self.change(func(state *sidecarShellState) {
		state.burnerUnread = unread.burner
		state.supportUnread = unread.support
	})
}

func (self *SidecarShellViewController) setAreas(areas []SidecarShellArea) {
	self.change(func(state *sidecarShellState) {
		state.areas = areas
	})
}

// The bar answers from what its storage holds, so it is read here.
func (self *SidecarShellViewController) readBar() {
	if bar, ok := self.owner.bar(self.ctx); ok {
		self.change(func(state *sidecarShellState) {
			state.bar = bar
		})
	}
}

// As the bar.
func (self *SidecarShellViewController) readSync() {
	joinOpens := self.owner.joinOpens()
	sync, ok := self.owner.sync(self.ctx)
	self.change(func(state *sidecarShellState) {
		state.joinOpens = joinOpens
		if ok {
			state.sync = sync
		}
	})
}

func (self *SidecarShellViewController) readWarning() {
	warningId := self.owner.warning()
	self.change(func(state *sidecarShellState) {
		state.warningId = warningId
	})
}

// A read that failed keeps what is shown.
func (self *SidecarShellViewController) readUpdate() {
	self.asking(true, func() {
		sidecarViewAsk(self.sidecarView, &self.updateAsks, self.owner.standing, func(standing sidecarShellStanding, err error) {
			if err == nil {
				self.change(func(state *sidecarShellState) {
					state.standing = standing
				})
			}
		})
	})
}

// The shell now.
func (self *SidecarShellViewController) GetSnapshot() *SidecarShellSnapshot {
	return self.GetSnapshotSince(0)
}

// The shell now, for an app that holds an earlier version. Its lists are short, so it is always whole.
func (self *SidecarShellViewController) GetSnapshotSince(version int64) *SidecarShellSnapshot {
	state, nowVersion, _ := self.since(version)
	return state.snapshot(nowVersion)
}

func (self *sidecarShellState) snapshot(version int64) *SidecarShellSnapshot {
	open := self.gate.open()
	places, titled := self.gate.places()
	snapshot := &SidecarShellSnapshot{
		Version:      version,
		Open:         open,
		Titled:       titled,
		Tabs:         &SidecarShellTabList{},
		AccountRows:  self.rows(self.gate.accountRows()),
		SettingsRows: self.rows(self.gate.settingsRows()),
		Areas:        &SidecarShellAreaList{},
	}
	for _, place := range places {
		tab := &SidecarShellTab{Id: place.tabId, ScreenId: place.screenId}
		switch place.screenId {
		case SidecarShellScreenBurner:
			tab.BadgeCount, tab.BadgeOver = self.burnerUnread.badge()
			tab.Working = open && self.burnerWorking
		case SidecarShellScreenBot:
			tab.Working = open && self.botWorking
			tab.NeedsYou = open && self.botNeedsYou
		case SidecarShellScreenConversation:
			tab.BadgeCount, tab.BadgeOver = self.supportUnread.badge()
		}
		tab.HasBadge = 0 < tab.BadgeCount
		snapshot.Tabs.Add(tab)
	}
	bar := sidecarShellBarState{}
	sync := SidecarShellSync{}
	if open {
		for _, area := range self.areas {
			snapshot.Areas.Add(&area)
		}
		bar = self.bar
		sync = self.sync
		snapshot.WarningId = self.warningId
		snapshot.OpensStorageJoin = self.joinOpens
		snapshot.UpdateRequired, snapshot.DeviceLimit = self.standing.updateRequired, self.standing.deviceLimit
	}
	snapshot.Bar = bar.snapshot(version)
	if sync.StateId == "" {
		sync.StateId = SidecarShellSyncNone
	}
	snapshot.Sync = &sync
	return snapshot
}

// The rows as the areas have them. An area that is off keeps its row, whose screen says why.
func (self *sidecarShellState) rows(rows []sidecarShellRow) *SidecarShellRowList {
	list := &SidecarShellRowList{}
	for _, row := range rows {
		item := &SidecarShellRow{Id: row.id, GroupId: row.groupId, Enabled: true}
		index := slices.IndexFunc(self.areas, func(area SidecarShellArea) bool {
			return row.areaId != "" && area.Id == row.areaId
		})
		if 0 <= index {
			item.Enabled = self.areas[index].StateId != SidecarShellAreaNotBuilt
			item.ReasonId = self.areas[index].ReasonId
		}
		list.Add(item)
	}
	return list
}

func (self sidecarShellBarState) snapshot(version int64) *SidecarShellBar {
	bar := &SidecarShellBar{Version: version, KindId: "none", SkippedRepoNames: NewStringList(), Lines: NewSidecarStorageLineList()}
	if self.kindId == "" || self.kindId == "none" {
		return bar
	}
	bar.RepoCount = self.repoCount
	bar.ByteCount = self.byteCount
	bar.MovedByteCount = self.movedByteCount
	bar.HolderName = self.holderName
	bar.DestinationName = self.destinationName
	// shared between snapshots; clipped, so that an app's Add never writes to it
	bar.SkippedRepoNames.values = slices.Clip(self.skippedRepoNames)
	bar.EndsAtMillis, bar.DaysLeft = self.endsAtMillis, sidecarShellDaysLeft(self.endsAtMillis, time.Now().UnixMilli())
	bar.KindId = self.saidKindId()
	bar.ActionId = sidecarShellBarAction(self.kindId)
	if self.kindId == "offer" && !self.holderThis {
		// the store moves from the device that the line names, and this one has no page that could start it
		bar.ActionId = SidecarShellBarActionNone
	}
	switch {
	case bar.KindId == "plan_end":
		bar.Lines.addAll(sidecarStoragePlanEndBarLines(bar.EndsAtMillis, bar.ByteCount)...)
		bar.ScreenId = SidecarShellScreenStorage
	case bar.ActionId != SidecarShellBarActionNone:
		bar.ScreenId = SidecarShellScreenStorageMove
	}
	if bar.KindId == "offer" {
		bar.Lines.Add(sidecarStorageOfferBarLine(bar.HolderName, bar.ByteCount))
	}
	return bar
}

// What a tap on tappedTabId does while selectedTabId shows, atRoot while that shows its first screen: a SidecarShellTap*
// value.
func (self *SidecarShellViewController) TabTap(selectedTabId string, tappedTabId string, atRoot bool) string {
	return sidecarShellTap(selectedTabId, tappedTabId, atRoot)
}

// The tab to show after the bar's tabs changed: the one shown where it is still there, else Connect.
func (self *SidecarShellViewController) TabAfterGateChange(selectedTabId string) string {
	return self.current().gate.tabAfterChange(selectedTabId)
}

// The tab a screen selects when it is reached another way, as back or a link; "" to keep the selected one.
func (self *SidecarShellViewController) TabForScreen(screenId string) string {
	return sidecarShellTabForScreen(screenId)
}

// Where a link lands now: a home screen widget's, a notification's or a campaign email's name for a place, or "open_" and
// the section SidecarShellSectionForAddress names, asked once IsSettled.
func (self *SidecarShellViewController) Land(link string) *SidecarShellLanding {
	return self.current().gate.landing(link).landing()
}

// Where the survey is now, for what opens it from inside the app.
func (self *SidecarShellViewController) LandSurvey() *SidecarShellLanding {
	return self.current().gate.survey().landing()
}

func (self sidecarShellLanding) landing() *SidecarShellLanding {
	landing := &SidecarShellLanding{TabId: self.tabId, Tap: self.tap, ScreenIds: NewStringList(), Once: self.once, ItemId: self.itemId, HarnessId: self.harnessId, RunId: self.runId}
	landing.ScreenIds.addAll(self.screenIds...)
	return landing
}
