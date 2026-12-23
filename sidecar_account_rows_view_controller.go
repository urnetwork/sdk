//go:build !ios_extension

package sdk

// sidecar_account_rows_view_controller.go -- Account's list with the five tabs
// (DESIGN-UI.md's A1 and A3): which rows an app shows, in their groups and their
// order, whether each opens, and what it says at its end: the network's place on
// the Protocol board, what waits in the team, the devices of Bridge. No app has
// a list of its own. A value that is not known is not there. It is never 0 and
// never a guess, and a row opens its page whatever its value.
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
	// the person's own pages, in the page of Account or in ur.io/app's list
	SidecarAccountRowProfile   = "profile"
	SidecarAccountRowSessions  = "sessions"
	SidecarAccountRowApiKeys   = "api_keys"
	SidecarAccountRowReferrals = "referrals"
	// ur.io/app's
	SidecarAccountRowProvider         = "provider"
	SidecarAccountRowBlockedLocations = "blocked_locations"
	SidecarAccountRowBalanceCodes     = "balance_codes"
	SidecarAccountRowEmbed            = "embed"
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
	// the rows of the page that the row Account opens, on a phone and a Mac: the
	// other apps have none, and that page as it is
	PageRows *SidecarAccountRowList `json:"page_rows"`
}

// A row of an app's list, and the area whose state it shows, "" for none.
type sidecarAccountPage struct {
	id     string
	areaId string
}

// The person's own pages.
func sidecarAccountPersonPages() []sidecarAccountPage {
	return []sidecarAccountPage{
		{id: SidecarAccountRowProfile}, {id: SidecarAccountRowSessions}, {id: SidecarAccountRowApiKeys}, {id: SidecarAccountRowReferrals},
	}
}

// The list of the app appId in the order of the design (UI-87): the account's
// rows, then the app's. The person's own pages open from the first row, Account,
// but in ur.io/app, which has them in the list. Team and Bridge lead the
// sidecar's rows in a team (A3).
func sidecarAccountPagesOf(appId string, team bool) (account []sidecarAccountPage, app []sidecarAccountPage) {
	lead := []sidecarAccountPage{{id: SidecarAccountRowTeam, areaId: "team"}, {id: SidecarAccountRowBridge, areaId: "bridge"}}
	next := []sidecarAccountPage{{id: SidecarAccountRowLeaderboard}, {id: SidecarAccountRowComputeBalance, areaId: "compute"}}
	if !team {
		lead, next = next, lead
	}
	account = slices.Concat(lead, next, []sidecarAccountPage{
		{id: SidecarAccountRowConnectedApps, areaId: "connected_apps"},
		{id: SidecarAccountRowPlans},
		{id: SidecarAccountRowStorage},
		{id: SidecarAccountRowBeta},
	})
	app = []sidecarAccountPage{{id: SidecarAccountRowEarnings}, {id: SidecarAccountRowSettings}, {id: SidecarAccountRowDeveloper}}
	if appId == SidecarAccountAppWeb {
		// its locations are in Connect, so it has no Network
		return slices.Concat(account, sidecarAccountPersonPages(), []sidecarAccountPage{
			{id: SidecarAccountRowProvider}, {id: SidecarAccountRowBlockedLocations}, {id: SidecarAccountRowBalanceCodes}, {id: SidecarAccountRowEmbed},
		}), app
	}
	return slices.Insert(account, 0, sidecarAccountPage{id: SidecarAccountRowAccount}), slices.Insert(app, 0, sidecarAccountPage{id: SidecarAccountRowNetwork})
}

// The row that a page without one is under, where the page opens from another's.
var sidecarAccountRowParents = map[string]string{
	SidecarAccountRowProfile:   SidecarAccountRowAccount,
	SidecarAccountRowSessions:  SidecarAccountRowAccount,
	SidecarAccountRowApiKeys:   SidecarAccountRowAccount,
	SidecarAccountRowReferrals: SidecarAccountRowAccount,
	SidecarAccountRowDeveloper: SidecarAccountRowSettings,
	// Settings' rows (SidecarShellRow*)
	"widgets":   SidecarAccountRowSettings,
	"extenders": SidecarAccountRowSettings,
	"survey":    SidecarAccountRowSettings,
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

// What the rows read of the attached Sidecar. Safe for concurrent use.
type sidecarAccountRowsOwner interface {
	sidecarTeamSource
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

	facts        *sidecarTeamFacts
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

// Whether the app's developer options are on, which show Developer.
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
		owner.listen(looks(self.takeTeam)),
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
	facts, _ := self.owner.facts()
	if facts == nil {
		return
	}
	self.changeOwned(func(state *sidecarAccountRowsState) {
		state.facts = facts.keeping(state.facts)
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
	switch state.appId {
	case SidecarAccountAppAndroid, SidecarAccountAppIos, SidecarAccountAppMac:
		for _, page := range sidecarAccountPersonPages() {
			snapshot.PageRows.addAll(state.row(page, SidecarAccountGroupAccount))
		}
	}
	return snapshot
}

func (self *sidecarAccountRowsState) rows() []*SidecarAccountRow {
	account, app := sidecarAccountPagesOf(self.appId, self.facts != nil && self.facts.refused == nil && self.facts.team)
	if self.preview {
		account, app = []sidecarAccountPage{{id: SidecarAccountRowLeaderboard}}, nil
	}
	rows := []*SidecarAccountRow{}
	for _, page := range account {
		if page.id != SidecarAccountRowBeta || self.beta {
			rows = append(rows, self.row(page, SidecarAccountGroupAccount))
		}
	}
	for _, page := range app {
		if page.id != SidecarAccountRowDeveloper || self.developer {
			rows = append(rows, self.row(page, SidecarAccountGroupApp))
		}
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
	facts := self.facts
	switch {
	case 0 < self.waitingCount:
		row.ValueId, row.Count = SidecarAccountValueWaiting, self.waitingCount
	case facts == nil || facts.refused != nil:
	case facts.team:
		if name := sidecarViewLine(facts.networkName); name != "" {
			row.ValueId, row.Name = SidecarAccountValueTeamName, name
		}
	case facts.tier != "":
		// the network's plan was read, and is no team's
		row.ValueId = SidecarAccountValueCreateTeam
	}
}
