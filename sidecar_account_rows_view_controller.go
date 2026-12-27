//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_account_rows_view_controller.go -- Account's list with the five tabs
// (DESIGN-UI.md's A1 and A3): its rows in their groups and their order, whether
// each opens, and what it says at its end: the network's place on the Protocol
// board, what waits in the team, the devices of Bridge. No app has a list of its
// own. A value that is not known is not there. It is never 0 and never a guess,
// and a row opens its page whatever its value.
//
// The list is there without a Sidecar, which adds the values of its own. The
// titles and the icons are the app's.

import (
	"context"
	"slices"
	"sync/atomic"
	"time"
)

// The apps, whose pages differ (OpenSidecarAccountRowsViewController).
const (
	SidecarAccountAppAndroid = "android"
	SidecarAccountAppIos     = "ios"
	SidecarAccountAppMac     = "mac"
	SidecarAccountAppWindows = "windows"
	SidecarAccountAppLinux   = "linux"
	SidecarAccountAppWeb     = "web"
)

// The groups of the list (SidecarAccountRow.GroupId), in their order. Neither
// has a title: a space is between them.
const (
	// the account's own pages
	SidecarAccountGroupAccount = "account"
	// the app's: the same in every app that has the page
	SidecarAccountGroupApp = "app"
)

// A row of Account's list (SidecarAccountRow.Id).
const (
	// the person's own pages (SidecarAccountRowsSnapshot.PageRows)
	SidecarAccountRowAccount        = "account"
	SidecarAccountRowLeaderboard    = "leaderboard"
	SidecarAccountRowComputeBalance = "compute_balance"
	SidecarAccountRowTeam           = "team"
	SidecarAccountRowBridge         = "bridge"
	SidecarAccountRowConnectedApps  = "connected_apps"
	SidecarAccountRowPlans          = "plans"
	SidecarAccountRowStorage        = "storage"
	// early access to Burner and Bot in a test channel's build (SetBeta)
	SidecarAccountRowBeta = "beta"
	// the person's own pages
	SidecarAccountRowProfile   = "profile"
	SidecarAccountRowSessions  = "sessions"
	SidecarAccountRowApiKeys   = "api_keys"
	// the own domains of a network that is no team; a team's are in Team
	SidecarAccountRowDomains   = "domains"
	SidecarAccountRowReferrals = "referrals"
	// the app's group
	SidecarAccountRowNetwork   = "network"
	SidecarAccountRowEarnings  = "earnings"
	SidecarAccountRowSettings  = "settings"
	SidecarAccountRowDeveloper = "developer"
)

// What a row says at its end (SidecarAccountRow.ValueId), "" for nothing.
const (
	// the first read is on its way: a placeholder of the value's size
	SidecarAccountValueLoading = "loading"
	// Count is the place the network's score projects to, from 1
	SidecarAccountValueProjected = "projected"
	// Count admissions wait for the person
	SidecarAccountValueWaiting = "waiting"
	// Name is the team's
	SidecarAccountValueTeamName = "team_name"
	// a personal network, of which a team can be made
	SidecarAccountValueCreateTeam = "create_team"
	// Count devices tell their lists
	SidecarAccountValueDevices = "devices"
)

type sidecarAccountRowsSettings struct {
	// the least time between two counts of the devices
	DeviceCountInterval time.Duration
}

func defaultSidecarAccountRowsSettings() *sidecarAccountRowsSettings {
	return &sidecarAccountRowsSettings{DeviceCountInterval: 5 * time.Second}
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarAccountRowsViewListener interface {
	AccountRowsChanged()
}

type SidecarAccountRow struct {
	// a SidecarAccountRow* value
	Id string `json:"id"`
	// a SidecarAccountGroup* value. The rows of one group are together
	GroupId string `json:"group_id"`
	// the row opens its page; false where this build has none
	Enabled bool `json:"enabled"`
	// why its area is not open, as the area's reason: the page says it too. ""
	// where it is open, or is not known
	ReasonId string `json:"reason_id"`
	// a SidecarAccountValue* value. The balance is its own controller's
	ValueId string `json:"value_id"`
	Count   int64  `json:"count"`
	// written by a person
	Name string `json:"name"`
}

type SidecarAccountRowList struct {
	exportedList[*SidecarAccountRow]
}

type SidecarAccountRowsSnapshot struct {
	Version int64                  `json:"version"`
	Rows    *SidecarAccountRowList `json:"rows"`
	// the rows of the page that the row Account opens, the person's own pages. An
	// app whose page has more than rows, as on Windows and Linux, keeps that page
	PageRows *SidecarAccountRowList `json:"page_rows"`
}

// A row of an app's list, and the area whose state it shows, "" for none.
type sidecarAccountPage struct {
	id     string
	areaId string
}

// The person's own pages, behind the row Account. Their domains are there once the
// network's plan was read and is no team's.
func (self *sidecarAccountRowsState) personPages() []sidecarAccountPage {
	pages := []sidecarAccountPage{{id: SidecarAccountRowProfile}, {id: SidecarAccountRowSessions}, {id: SidecarAccountRowApiKeys}}
	if team := self.team; team != nil && !team.refused && !team.isTeam && team.tier != "" {
		pages = append(pages, sidecarAccountPage{id: SidecarAccountRowDomains})
	}
	return append(pages, sidecarAccountPage{id: SidecarAccountRowReferrals})
}

// The list in the order of the design (UI-87): the account's rows, then the
// app's. Team and Bridge lead the sidecar's rows in a team (A3).
func (self *sidecarAccountRowsState) pages() (account []sidecarAccountPage, app []sidecarAccountPage) {
	if self.preview {
		return []sidecarAccountPage{{id: SidecarAccountRowLeaderboard}}, nil
	}
	lead := []sidecarAccountPage{{id: SidecarAccountRowLeaderboard}, {id: SidecarAccountRowComputeBalance, areaId: "compute"}}
	next := []sidecarAccountPage{{id: SidecarAccountRowTeam, areaId: "team"}, {id: SidecarAccountRowBridge, areaId: "bridge"}}
	if self.team != nil && !self.team.refused && self.team.isTeam {
		lead, next = next, lead
	}
	account = slices.Concat([]sidecarAccountPage{{id: SidecarAccountRowAccount}}, lead, next, []sidecarAccountPage{
		{id: SidecarAccountRowConnectedApps, areaId: "connected_apps"},
		{id: SidecarAccountRowPlans},
		{id: SidecarAccountRowStorage},
	})
	if self.beta {
		account = append(account, sidecarAccountPage{id: SidecarAccountRowBeta})
	}
	if self.appId != SidecarAccountAppWeb {
		// ur.io/app has its locations in Connect
		app = append(app, sidecarAccountPage{id: SidecarAccountRowNetwork})
	}
	app = append(app, sidecarAccountPage{id: SidecarAccountRowEarnings}, sidecarAccountPage{id: SidecarAccountRowSettings})
	if self.showsDeveloper() {
		app = append(app, sidecarAccountPage{id: SidecarAccountRowDeveloper})
	}
	return account, app
}

// Whether the list has Developer: always on a phone and a Mac (Q-UI-116), in
// advanced mode on Windows and Linux. ur.io/app has no such page.
func (self *sidecarAccountRowsState) showsDeveloper() bool {
	switch self.appId {
	case SidecarAccountAppAndroid, SidecarAccountAppIos, SidecarAccountAppMac:
		return true
	case SidecarAccountAppWeb:
		return false
	}
	return self.developer
}

// The row that a page without one is under, where the page opens from another's.
var sidecarAccountRowParents = map[string]string{
	SidecarAccountRowProfile:   SidecarAccountRowAccount,
	SidecarAccountRowSessions:  SidecarAccountRowAccount,
	SidecarAccountRowApiKeys:   SidecarAccountRowAccount,
	SidecarAccountRowDomains:   SidecarAccountRowAccount,
	SidecarAccountRowReferrals: SidecarAccountRowAccount,
	SidecarAccountRowDeveloper: SidecarAccountRowSettings,
	// Settings' rows (SidecarShellRow*)
	"widgets":           SidecarAccountRowSettings,
	"extenders":         SidecarAccountRowSettings,
	"provider":          SidecarAccountRowSettings,
	"blocked_locations": SidecarAccountRowSettings,
	"balance_codes":     SidecarAccountRowSettings,
	"embed":             SidecarAccountRowSettings,
	"review":            SidecarAccountRowSettings,
	"survey":            SidecarAccountRowSettings,
}

// Where the network's place is read. Safe for concurrent use.
type sidecarAccountRowsSource interface {
	// The network's place on the Protocol board, 0 for one it does not rank.
	position(ctx context.Context) (int64, error)
}

// An area of the sidecar, as its core says it.
type sidecarAccountArea struct {
	// this build has no page for it
	notBuilt bool
	reasonId string
}

// What the rows read of the person's team.
type sidecarAccountTeam struct {
	networkId string
	// the person's network name, shown as the team's
	networkName string
	isTeam      bool
	// the network's plan, "" while it is not known
	tier string
	// the network or the sign-in was refused, so nothing of a team is shown
	refused bool
}

// This team with the plan that last held where this read had none: a read that
// failed for a moment moves no row. last is nil for none.
func (self *sidecarAccountTeam) keeping(last *sidecarAccountTeam) *sidecarAccountTeam {
	if self.tier != "" || self.refused || last == nil || last.refused || last.networkId != self.networkId {
		return self
	}
	kept := *self
	kept.tier, kept.isTeam = last.tier, self.isTeam || last.isTeam
	return &kept
}

// What the rows read of the attached Sidecar. Safe for concurrent use.
type sidecarAccountRowsOwner interface {
	// The team as last read, from memory; nil before a read. The listening reads.
	team() *sidecarAccountTeam
	listenTeam(changed func()) Sub
	// Whether the person is signed in still, on the enrollment there was.
	current() bool
	// Tells how many admissions wait for the person, at once and at each change.
	listenWaiting(waiting func(count int64)) Sub
	// How many devices Bridge lists.
	deviceCount(ctx context.Context) (int64, error)
	listenDevices(changed func()) (Sub, error)
	// The areas by their ids, from memory.
	areas() (map[string]sidecarAccountArea, error)
	listenAreas(changed func()) Sub
}

type sidecarAccountRowsState struct {
	appId string
	// the early access preview, whose list is the app's own with one row more
	preview   bool
	beta      bool
	developer bool

	team         *sidecarAccountTeam
	areas        map[string]sidecarAccountArea
	waitingCount int64
	// the place, and whether it was answered for this person
	positionRead bool
	position     int64
	positionWait bool
	// the devices, whether they were counted
	devicesRead bool
	devices     int64
}

// The controller. Safe for concurrent use.
type SidecarAccountRowsViewController struct {
	*sidecarView[sidecarAccountRowsState]
	api      *Api
	source   sidecarAccountRowsSource
	settings *sidecarAccountRowsSettings
	// what the app said, for the list of a person who signed out
	preview   atomic.Bool
	beta      atomic.Bool
	developer atomic.Bool

	// the goroutine's own
	owner        sidecarAccountRowsOwner
	ownerId      int64
	ownerSubs    []Sub
	following    bool
	positionAsks sidecarViewAsks
	countAsks    sidecarViewAsks
	countAgain   bool
	countedAt    time.Time
}

// The list of the app appId, a SidecarAccountApp* value, for the person signed
// in to this Api. It shows no values after that person signed out (ReadsApi).
// Start it as the list appears and stop it as it leaves: each appearance asks for
// the place again.
func (self *Api) OpenSidecarAccountRowsViewController(appId string) *SidecarAccountRowsViewController {
	view := newSidecarAccountRowsViewController(self.ctx, appId, &sidecarAccountRowsApiSource{api: self}, newSidecarAccountRowsMember(self), defaultSidecarAccountRowsSettings())
	view.api = self
	return view
}

func newSidecarAccountRowsViewController(ctx context.Context, appId string, source sidecarAccountRowsSource, member sidecarViewMember, settings *sidecarAccountRowsSettings) *SidecarAccountRowsViewController {
	self := &SidecarAccountRowsViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarAccountRowsState{appId: appId}, sidecarViewHooks[sidecarAccountRowsState]{
		member: member,
		left: func(state *sidecarAccountRowsState) {
			state.preview, state.beta, state.developer = self.preview.Load(), self.beta.Load(), self.developer.Load()
		},
		start: self.start,
		stop:  self.stop,
	})
	return self
}

// Where the place is read of an Api.
type sidecarAccountRowsApiSource struct {
	api *Api
}

// See sidecarAccountRowsSource.
func (self *sidecarAccountRowsApiSource) position(ctx context.Context) (int64, error) {
	return sidecarAccountPosition(ctx, self.api)
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarAccountRowsViewController) AddListener(listener SidecarAccountRowsViewListener) Sub {
	return self.listen(listener.AccountRowsChanged)
}

// Whether the list is of the person signed in to api now. Ask as the device's Api
// or the sign-in may have changed: when it is not, close the list and open
// another over the Api there is.
func (self *SidecarAccountRowsViewController) ReadsApi(api *Api) bool {
	return api != nil && self.api == api && self.checkMember()
}

// The early access preview's bar (UI-86), which has no Leaderboard: the list is
// then that row alone, above the app's list as it was.
func (self *SidecarAccountRowsViewController) SetPreview(on bool) {
	self.preview.Store(on)
	self.do(func() {
		self.change(func(state *sidecarAccountRowsState) {
			state.preview = on
		})
	})
}

// Whether the app offers the account early access, which shows Beta.
func (self *SidecarAccountRowsViewController) SetBeta(on bool) {
	self.beta.Store(on)
	self.do(func() {
		self.change(func(state *sidecarAccountRowsState) {
			state.beta = on
		})
	})
}

// Whether the app's advanced mode is on, which shows Developer on Windows and
// Linux. The others have no such mode.
func (self *SidecarAccountRowsViewController) SetDeveloperOptions(on bool) {
	self.developer.Store(on)
	self.do(func() {
		self.change(func(state *sidecarAccountRowsState) {
			state.developer = on
		})
	})
}

// Shows the values of this Sidecar, and none of the one before; nil for none,
// which the host calls before it closes the one it attached. The team stays as
// it was read, so that the rows keep their places over a background.
func (self *SidecarAccountRowsViewController) AttachSidecar(owner *Sidecar) {
	if owner == nil {
		self.attach(nil)
		return
	}
	self.attach(newSidecarAccountRowsOwner(owner, self.api))
}

func (self *SidecarAccountRowsViewController) attach(owner sidecarAccountRowsOwner) {
	self.do(func() {
		self.leaveOwner()
		self.owner = owner
		self.change(func(state *sidecarAccountRowsState) {
			state.areas = nil
			state.waitingCount = 0
			state.devicesRead, state.devices = false, 0
		})
		if self.following {
			self.followOwner()
		}
	})
}

func (self *SidecarAccountRowsViewController) start() {
	self.following = true
	self.readPosition()
	self.followOwner()
}

func (self *SidecarAccountRowsViewController) stop() {
	self.following = false
	self.leaveOwner()
}

// Stops hearing the Sidecar, whose answers still out are dropped with it.
func (self *SidecarAccountRowsViewController) leaveOwner() {
	self.ownerId += 1
	self.countAsks.drop()
	self.countAgain = false
	self.countedAt = time.Time{}
	for _, sub := range self.ownerSubs {
		sub.Close()
	}
	self.ownerSubs = nil
}

// Hears the Sidecar's changes, then reads what it holds.
func (self *SidecarAccountRowsViewController) followOwner() {
	if self.owner == nil {
		return
	}
	owner, ownerId := self.owner, self.ownerId
	// a device that starts tells of many changes: one look of each is out
	looks := func(look func()) func() {
		var looking atomic.Bool
		return func() {
			if looking.CompareAndSwap(false, true) {
				self.do(func() {
					looking.Store(false)
					if self.ownerId == ownerId {
						look()
					}
				})
			}
		}
	}
	self.ownerSubs = append(self.ownerSubs,
		owner.listenTeam(looks(self.takeTeam)),
		owner.listenAreas(looks(self.takeAreas)),
		owner.listenWaiting(func(count int64) {
			self.do(func() {
				if self.ownerId == ownerId {
					self.changeOwned(func(state *sidecarAccountRowsState) {
						state.waitingCount = count
					})
				}
			})
		}),
	)
	if sub, err := owner.listenDevices(looks(self.countDevices)); err == nil {
		self.ownerSubs = append(self.ownerSubs, sub)
	}
	self.takeTeam()
	self.takeAreas()
	self.countDevices()
}

// Sets what the Sidecar answered, while the person is signed in on it.
func (self *SidecarAccountRowsViewController) changeOwned(change func(state *sidecarAccountRowsState)) {
	if self.checkMember() && self.owner.current() {
		self.change(change)
	}
}

func (self *SidecarAccountRowsViewController) takeTeam() {
	team := self.owner.team()
	if team == nil {
		return
	}
	self.changeOwned(func(state *sidecarAccountRowsState) {
		state.team = team.keeping(state.team)
	})
}

func (self *SidecarAccountRowsViewController) takeAreas() {
	areas, err := self.owner.areas()
	if err != nil {
		return
	}
	self.changeOwned(func(state *sidecarAccountRowsState) {
		state.areas = areas
	})
}

func (self *SidecarAccountRowsViewController) readPosition() {
	self.change(func(state *sidecarAccountRowsState) {
		state.positionWait = true
	})
	sidecarViewAsk(self.sidecarView, &self.positionAsks, self.source.position, func(position int64, err error) {
		self.change(func(state *sidecarAccountRowsState) {
			state.positionWait = false
			if err == nil {
				// the place shown stays when this read failed
				state.positionRead, state.position = true, max(position, 0)
			}
		})
	})
}

func (self *SidecarAccountRowsViewController) countDevices() {
	if self.countAsks.asking() {
		self.countAgain = true
		return
	}
	self.countAgain = false
	wait := time.Duration(0)
	if !self.countedAt.IsZero() {
		wait = max(self.settings.DeviceCountInterval-time.Since(self.countedAt), 0)
	}
	owner := self.owner
	sidecarViewAsk(self.sidecarView, &self.countAsks, func(ctx context.Context) (int64, error) {
		if err := sidecarViewWait(ctx, wait); err != nil {
			return 0, err
		}
		return owner.deviceCount(ctx)
	}, func(count int64, err error) {
		self.countedAt = time.Now()
		if err == nil {
			self.changeOwned(func(state *sidecarAccountRowsState) {
				state.devicesRead, state.devices = true, count
			})
		}
		if self.countAgain {
			self.countDevices()
		}
	})
}

// The row to show as selected while the page pageId shows, a
// SidecarAccountRow* value or the id of a row of Settings: its own, or that of
// the page it opens from; "" for none.
func (self *SidecarAccountRowsViewController) RowForPage(pageId string) string {
	rows := self.current().rows()
	for _, id := range []string{pageId, sidecarAccountRowParents[pageId]} {
		if slices.ContainsFunc(rows, func(row *SidecarAccountRow) bool { return row.Id == id }) {
			return id
		}
	}
	return ""
}

// The list now.
func (self *SidecarAccountRowsViewController) GetSnapshot() *SidecarAccountRowsSnapshot {
	return self.GetSnapshotSince(0)
}

// The list now, for an app that holds an earlier version. It is short, so it is
// always whole.
func (self *SidecarAccountRowsViewController) GetSnapshotSince(version int64) *SidecarAccountRowsSnapshot {
	state, nowVersion, _ := self.since(version)
	snapshot := &SidecarAccountRowsSnapshot{Version: nowVersion, Rows: &SidecarAccountRowList{}, PageRows: &SidecarAccountRowList{}}
	snapshot.Rows.addAll(state.rows()...)
	for _, page := range state.personPages() {
		snapshot.PageRows.addAll(state.row(page, SidecarAccountGroupAccount))
	}
	return snapshot
}

func (self *sidecarAccountRowsState) rows() []*SidecarAccountRow {
	account, app := self.pages()
	rows := []*SidecarAccountRow{}
	for _, page := range account {
		rows = append(rows, self.row(page, SidecarAccountGroupAccount))
	}
	for _, page := range app {
		rows = append(rows, self.row(page, SidecarAccountGroupApp))
	}
	return rows
}

func (self *sidecarAccountRowsState) row(page sidecarAccountPage, groupId string) *SidecarAccountRow {
	area := self.areas[page.areaId]
	row := &SidecarAccountRow{Id: page.id, GroupId: groupId, Enabled: !area.notBuilt, ReasonId: area.reasonId}
	switch page.id {
	case SidecarAccountRowLeaderboard:
		self.setPosition(row)
	case SidecarAccountRowTeam:
		self.setTeam(row)
	case SidecarAccountRowBridge:
		if self.devicesRead && 0 < self.devices {
			row.ValueId, row.Count = SidecarAccountValueDevices, self.devices
		}
	}
	return row
}

func (self *sidecarAccountRowsState) setPosition(row *SidecarAccountRow) {
	switch {
	case self.positionRead && 0 < self.position:
		row.ValueId, row.Count = SidecarAccountValueProjected, self.position
	case !self.positionRead && self.positionWait:
		row.ValueId = SidecarAccountValueLoading
	}
}

func (self *sidecarAccountRowsState) setTeam(row *SidecarAccountRow) {
	team := self.team
	switch {
	case 0 < self.waitingCount:
		row.ValueId, row.Count = SidecarAccountValueWaiting, self.waitingCount
	case team == nil || team.refused:
	case team.isTeam:
		if name := sidecarViewLine(team.networkName); name != "" {
			row.ValueId, row.Name = SidecarAccountValueTeamName, name
		}
	case team.tier != "":
		// the network's plan was read, and is no team's
		row.ValueId = SidecarAccountValueCreateTeam
	}
}
