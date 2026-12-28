//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_go_apps_view_controller.go -- the person's Go apps, the second group
// of the Programs page (DESIGN-UI T13; DESIGN.md owner decision 1201).
//
// The core answers all of them at once, and there are as many as a person wrote.
// So the controller works the rows out whole, the way the list's size asks for,
// and the app holds the first of them until it scrolls on.

import (
	"cmp"
	"context"
	"slices"
	"strings"
)

// The groups of a list of more than 12 (SidecarGoAppGroup.Id), in their order.
const (
	SidecarGoAppGroupNeedsYou   = "needs_you"
	SidecarGoAppGroupRunning    = "running"
	SidecarGoAppGroupNotRunning = "not_running"
)

var sidecarGoAppGroups = []string{SidecarGoAppGroupNeedsYou, SidecarGoAppGroupRunning, SidecarGoAppGroupNotRunning}

type SidecarGoAppsChangeListener interface {
	GoAppsChanged()
}

type SidecarGoAppGroup struct {
	// a SidecarGoAppGroup* value
	Id    string `json:"id"`
	Count int    `json:"count"`
	// a narrow window opens this group first
	Urgent bool `json:"urgent"`
}

type SidecarGoAppGroupList struct {
	exportedList[*SidecarGoAppGroup]
}

func NewSidecarGoAppGroupList() *SidecarGoAppGroupList {
	return &SidecarGoAppGroupList{
		exportedList: *newExportedList[*SidecarGoAppGroup](),
	}
}

// One Go app of the list. Immutable.
type SidecarGoAppRow struct {
	// what OpenGoAppViewController opens it by
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// untrusted
	Name string `json:"name"`
	// a SidecarGoAppGroup* value
	GroupId string `json:"group_id"`

	// a SidecarGoAppState* value, and since when, 0 when not known
	StateId     string `json:"state_id"`
	SinceMillis int64  `json:"since_millis"`
	// a device that is off said so, then: the state is an old one. 0 else
	SeenAtMillis int64 `json:"seen_at_millis"`
	// how many of its questions wait for the person
	QuestionCount int `json:"question_count"`
	// it asks whether it is still needed
	Idle bool `json:"idle"`
	// a build of it is out
	Building bool `json:"building"`

	// where it runs: on this device, and the names of the others, untrusted
	OnThisDevice bool        `json:"on_this_device"`
	DeviceNames  *StringList `json:"device_names"`
	// the first address it publishes, "" for none, and how many more
	Host          string `json:"host"`
	MoreHostCount int    `json:"more_host_count"`
	// the agent that built it, untrusted, until the person allows more
	AgentName string `json:"agent_name"`
	// its Go version has a security hole that is known
	HasHole bool `json:"has_hole"`
}

func (self *SidecarGoAppRow) rowKey() string {
	return self.Key
}

func (self *SidecarGoAppRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarGoAppRowList struct {
	exportedList[*SidecarGoAppRow]
}

func NewSidecarGoAppRowList() *SidecarGoAppRowList {
	return &SidecarGoAppRowList{
		exportedList: *newExportedList[*SidecarGoAppRow](),
	}
}

// The group as it is now. Immutable.
type SidecarGoAppsSnapshot struct {
	Version int64 `json:"version"`
	// Empty leaves the group out of the page, and so does Unavailable
	Read *SidecarReadState `json:"read"`

	// how many there are, and the form that gives the list, a SidecarSize* value:
	// neither moves with a search
	Count int    `json:"count"`
	Size  string `json:"size"`
	// how many wait for the person
	NeedsYouCount int `json:"needs_you_count"`
	// the groups that hold any, in the order of the rows. None in a list of 12 or
	// fewer
	Groups *SidecarGoAppGroupList `json:"groups"`

	// offer a search, what is looked for, and how many that finds
	CanSearch bool   `json:"can_search"`
	Search    string `json:"search"`
	Found     int    `json:"found"`

	List *SidecarListWindow   `json:"list"`
	Rows *SidecarGoAppRowList `json:"rows"`

	// offer "New Go app", also where the group is left out because there is none
	CanMake bool `json:"can_make"`
	// how the last one went, nil until one was asked for and after DismissMake
	Make *SidecarGoAppMake `json:"make"`
}

type sidecarGoAppsState struct {
	read          sidecarRead
	count         int
	needsYouCount int
	groups        *SidecarGoAppGroupList
	search        string
	found         int
	window        sidecarWindow[SidecarGoAppRow]
	make          *SidecarGoAppMake
}

type SidecarGoAppsViewController struct {
	*sidecarView[sidecarGoAppsState]
	source   sidecarGoAppsSource
	settings *sidecarListSettings

	// the goroutine's own
	reader *sidecarReader[sidecarGoAppsState, []*sidecarGoApp]
	apps   []*sidecarGoApp
	keeper sidecarRowKeeper[SidecarGoAppRow]
	// how many rows the app has asked for
	shownCount int
	pace       sidecarViewPace
	makes      sidecarViewSends
}

// Opens the Go apps of the member signed in to api.
func (self *Sidecar) OpenGoAppsViewController(api *Api) *SidecarGoAppsViewController {
	return newSidecarGoAppsViewController(self.ctx, newSidecarGoAppsSource(self, api), defaultSidecarViewSettings(), defaultSidecarListSettings())
}

func newSidecarGoAppsViewController(
	ownerCtx context.Context,
	source sidecarGoAppsSource,
	settings *sidecarViewSettings,
	listSettings *sidecarListSettings,
) *SidecarGoAppsViewController {
	self := &SidecarGoAppsViewController{
		source:     source,
		settings:   listSettings,
		shownCount: listSettings.PageRowCount,
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarGoAppsState{
		groups: NewSidecarGoAppGroupList(),
	}, sidecarViewHooks[sidecarGoAppsState]{
		member: source,
		left: func(state *sidecarGoAppsState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			sidecarViewFollow(self.sidecarView, &self.pace, func(changed func()) Sub {
				return source.follow(func(key string, logOnly bool) {
					if !logOnly {
						changed()
					}
				})
			}, func() { self.reader.ask(false) })
			self.reader.ask(false)
		},
		forget: func(state *sidecarGoAppsState) {
			if state.read.hidden != "" {
				*state = sidecarGoAppsState{read: state.read, groups: NewSidecarGoAppGroupList(), search: state.search}
			}
		},
	})
	self.reader = &sidecarReader[sidecarGoAppsState, []*sidecarGoApp]{
		view:   self.sidecarView,
		readOf: func(state *sidecarGoAppsState) *sidecarRead { return &state.read },
		read:   source.apps,
		set: func(state *sidecarGoAppsState, apps []*sidecarGoApp) bool {
			self.apps = apps
			self.show(state)
			return len(apps) == 0
		},
		done: func(err error) {
			if self.current().read.hidden != "" {
				self.apps = nil
			}
		},
	}
	return self
}

func (self *SidecarGoAppsViewController) AddListener(listener SidecarGoAppsChangeListener) Sub {
	return self.listen(listener.GoAppsChanged)
}

func (self *SidecarGoAppsViewController) GetSnapshot() *SidecarGoAppsSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot, its rows as what changed since the version the app holds.
func (self *SidecarGoAppsViewController) GetSnapshotSince(version int64) *SidecarGoAppsSnapshot {
	state, nowVersion, held := self.since(version)
	size := sidecarSizeOf(state.count)
	snapshot := &SidecarGoAppsSnapshot{
		Version:       nowVersion,
		Read:          state.read.snapshot(),
		Count:         state.count,
		Size:          size,
		NeedsYouCount: state.needsYouCount,
		Groups:        state.groups,
		CanSearch:     size == SidecarSizeLarge || state.search != "",
		Search:        state.search,
		Found:         state.found,
		Rows:          NewSidecarGoAppRowList(),
		CanMake:       state.canMake(),
		Make:          state.make,
	}
	var heldWindow *sidecarWindow[SidecarGoAppRow]
	if held != nil {
		heldWindow = &held.window
	}
	snapshot.List = sidecarListWindowOf(&state.window, heldWindow, func(row *SidecarGoAppRow) {
		snapshot.Rows.Add(row)
	})
	return snapshot
}

// Works the list out of the Go apps held, into state.
func (self *SidecarGoAppsViewController) show(state *sidecarGoAppsState) {
	words := sidecarGoAppWords(state.search)
	rows := []*SidecarGoAppRow{}
	groupCounts := map[string]int{}
	state.count, state.needsYouCount = len(self.apps), 0
	for _, app := range self.apps {
		row := newSidecarGoAppRow(app)
		if row.GroupId == SidecarGoAppGroupNeedsYou {
			state.needsYouCount += 1
		}
		if sidecarGoAppFinds(words, row.Name, row.Host, row.AgentName) {
			groupCounts[row.GroupId] += 1
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, compareSidecarGoAppRows)
	state.found = len(rows)

	groups := NewSidecarGoAppGroupList()
	if sidecarSizeOf(state.count) != SidecarSizeSmall {
		for _, id := range sidecarGoAppGroups {
			if count := groupCounts[id]; 0 < count {
				groups.Add(&SidecarGoAppGroup{Id: id, Count: count, Urgent: id == SidecarGoAppGroupNeedsYou})
			}
		}
	}
	state.groups = groups

	// a list that is not large comes whole, as a narrow window folds its groups
	shownCount := len(rows)
	if sidecarSizeMediumCount < shownCount {
		shownCount = min(shownCount, self.shownCount)
	}
	state.window = self.keeper.keep(&state.window, rows[:shownCount], len(rows))
}

// By group, then what began to be so last first.
func compareSidecarGoAppRows(a *SidecarGoAppRow, b *SidecarGoAppRow) int {
	return cmp.Or(
		cmp.Compare(slices.Index(sidecarGoAppGroups, a.GroupId), slices.Index(sidecarGoAppGroups, b.GroupId)),
		cmp.Compare(b.SinceMillis, a.SinceMillis),
		strings.Compare(a.Name, b.Name),
		strings.Compare(a.Key, b.Key),
	)
}

func newSidecarGoAppRow(app *sidecarGoApp) *SidecarGoAppRow {
	row := &SidecarGoAppRow{
		Key:           app.key,
		Name:          sidecarViewLine(app.name),
		QuestionCount: len(app.questions),
		Idle:          app.isIdle(),
		Building:      app.building,
		DeviceNames:   NewStringList(),
		AgentName:     sidecarViewLine(app.agentName),
		HasHole:       app.file != nil && app.file.hasHole,
	}
	row.StateId, row.SinceMillis = app.state()
	switch {
	case 0 < row.QuestionCount || row.Idle:
		row.GroupId = SidecarGoAppGroupNeedsYou
	case app.isActive():
		row.GroupId = SidecarGoAppGroupRunning
	default:
		row.GroupId = SidecarGoAppGroupNotRunning
	}
	if run := app.lastRun(); run != nil && !run.thisDevice && !run.online {
		row.SeenAtMillis = run.seenAtMillis
	}
	for _, run := range app.runs {
		switch {
		case !run.running():
		case run.thisDevice:
			row.OnThisDevice = true
		default:
			row.DeviceNames.Add(sidecarViewLine(run.deviceName))
		}
	}
	if names := app.names(); 0 < len(names) {
		row.Host, row.MoreHostCount = sidecarViewLine(names[0].host), len(names)-1
	}
	return row
}

// Reads the list again: the person's pull or Retry.
func (self *SidecarGoAppsViewController) Refresh() {
	self.do(func() {
		if !self.stopped {
			self.reader.ask(true)
		}
	})
}

// Finds the Go apps with search in their name, their address or their agent's
// name; "" for all.
func (self *SidecarGoAppsViewController) SetSearch(search string) {
	self.do(func() {
		if self.current().search == search {
			return
		}
		self.shownCount = self.settings.PageRowCount
		sidecarViewSet(self.sidecarView, func(state *sidecarGoAppsState) {
			state.search = search
			self.show(state)
		})
	})
}

// Further down the list, near the end of the rows held.
func (self *SidecarGoAppsViewController) LoadOlder() {
	self.do(func() {
		if self.current().window.hasOlder {
			self.shownCount += self.settings.PageRowCount
			sidecarViewSet(self.sidecarView, self.show)
		}
	})
}
