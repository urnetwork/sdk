//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_programs_view_controller.go -- the program list (DESIGN-UI T13): the
// member's programs, what each is doing now, search and filters, and the
// person's favorite and stop.
//
// The core gives the whole list and one status at a time. The controller holds
// every program, so a search answers at once and a status costs one row; the
// app holds a window of the rows (sidecar_view_list.go).
//
//   - A status heard live stands over one a read asked for before it, and a list
//     heard live over the rows of such a read.
//   - A status that was not read is loading, and one that could not be is
//     unavailable. Neither is idle.
//   - A failed refresh keeps what is shown.
//   - An action is sent once. One that failed is offered again, and never made
//     again by itself.

import (
	"context"
	"reflect"
	"slices"
	"sync"
	"time"
)

// Where the list comes from. A read or a write runs off the view's goroutine.
type sidecarProgramsSource interface {
	sidecarViewMember
	// the list with each program's status (sidecar.ProgramListView)
	list(ctx context.Context) ([]byte, error)
	// Calls listed with the list, without statuses, and heard with a program's
	// status (sidecar.ProgramStatus): as they are now, then at each change.
	follow(listed func(encoded []byte), heard func(encoded []byte)) (Sub, error)
	favorite(ctx context.Context, programId string, favorite bool) error
	stop(ctx context.Context, programId string) error
}

type SidecarProgramsChangeListener interface {
	ProgramsChanged()
}

type SidecarProgramRowList struct {
	exportedList[*SidecarProgramRow]
}

func NewSidecarProgramRowList() *SidecarProgramRowList {
	return &SidecarProgramRowList{
		exportedList: *newExportedList[*SidecarProgramRow](),
	}
}

// What T13 draws. Immutable.
type SidecarProgramsSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`

	// how many programs there are, and the form that gives the list, a
	// SidecarSize* value: neither moves with a search
	Count int    `json:"count"`
	Size  string `json:"size"`
	// what the groups are, a SidecarProgramGrouping* value, and the groups that
	// hold any, in the order of the rows
	Grouping string                   `json:"grouping"`
	Groups   *SidecarProgramGroupList `json:"groups"`

	// offer search and filters: the list is large, or one is set
	CanSearch bool `json:"can_search"`
	// what the person looks for: words, a SidecarProgram* activity group, a
	// SidecarProgramKind* and a SidecarProgramPlace* value, "" for any
	Search        string `json:"search"`
	ActivityGroup string `json:"activity_group"`
	Kind          string `json:"kind"`
	Place         string `json:"place"`
	// how many programs that finds. None while Read is content: say so, and
	// offer Clear
	Found int `json:"found"`

	// the programs found. The first shown is the newest end
	List *SidecarListWindow     `json:"list"`
	Rows *SidecarProgramRowList `json:"rows"`

	// the member's agents of no program
	External *SidecarProgramExternalList `json:"external"`
	// a part of the list could not be read, so a program may be missing
	Partial bool `json:"partial"`
	// the live statuses could not start: every status is unavailable until
	// Refresh
	StatusFailed bool `json:"status_failed"`
}

// The snapshot's state. Immutable.
type sidecarProgramsState struct {
	read       sidecarRead
	window     sidecarWindow[SidecarProgramRow]
	windowRead sidecarRead

	count    int
	size     string
	grouping string
	groups   *SidecarProgramGroupList
	query    sidecarProgramQuery
	found    int

	external     []*SidecarProgramExternal
	partial      bool
	statusFailed bool
}

// The programs found, in order: what the window is a part of. The rows are never
// given out, a page has copies. Safe for concurrent use.
type sidecarProgramsHeld struct {
	stateLock sync.Mutex
	rows      []*SidecarProgramRow
}

// The place of row, or where it would stand.
func (self *sidecarProgramsHeld) indexWithLock(row *SidecarProgramRow) (int, bool) {
	return slices.BinarySearchFunc(self.rows, row, compareSidecarProgramRows)
}

func (self *sidecarProgramsHeld) readPage(ctx context.Context, request *sidecarPageRequest[SidecarProgramRow]) (*sidecarPage[SidecarProgramRow], error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	// the first shown is the newest, so older is further down
	start := 0
	end := len(self.rows)
	if request.from != nil {
		i, ok := self.indexWithLock(request.from)
		after := i
		if ok {
			after = i + 1
		}
		switch {
		case request.older && request.inclusive:
			start = i
		case request.older:
			start = after
		case request.inclusive:
			end = after
		default:
			end = i
		}
	}
	page := &sidecarPage[SidecarProgramRow]{totalCount: len(self.rows)}
	// a list that is not large comes whole, as a narrow window folds its groups
	if sidecarSizeMediumCount < len(self.rows) && request.rowCount < end-start {
		page.more = true
		if request.older {
			end = start + request.rowCount
		} else {
			start = end - request.rowCount
		}
	}
	for _, row := range self.rows[start:end] {
		page.rows = append(page.rows, row.copy())
	}
	return page, nil
}

func (self *sidecarProgramsHeld) set(rows []*SidecarProgramRow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.rows = rows
}

// Puts after in place of before, either of which may be none.
func (self *sidecarProgramsHeld) replace(before *SidecarProgramRow, after *SidecarProgramRow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if before != nil {
		if i, ok := self.indexWithLock(before); ok {
			self.rows = slices.Delete(self.rows, i, i+1)
		}
	}
	if after != nil {
		i, _ := self.indexWithLock(after)
		self.rows = slices.Insert(self.rows, i, after)
	}
}

func (self *sidecarProgramsHeld) count() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.rows)
}

func (self *SidecarProgramRow) copy() *SidecarProgramRow {
	row := *self
	return &row
}

// A status, and when it was heard, by the count of those heard.
type sidecarProgramHeard struct {
	status *sidecarProgramStatus
	at     int64
}

// The person's action on a program.
type sidecarProgramAct struct {
	kind string
	// what a favorite sets
	favorite bool
	// it failed, else it is being made
	failed bool
	// it was made. What it did shows in the next list, and until then it still
	// shows as being made
	made bool
}

type SidecarProgramsViewController struct {
	*sidecarView[sidecarProgramsState]
	source sidecarProgramsSource
	list   *sidecarList[sidecarProgramsState, SidecarProgramRow]
	held   *sidecarProgramsHeld

	showing bool
	// each program as the list has it, by id, and what is known beside
	programs   map[string]*SidecarProgramRow
	statuses   map[string]*sidecarProgramHeard
	acts       map[string]*sidecarProgramAct
	heardCount int64
	// how many lists were heard live
	listedCount int64

	// what is shown of them: the row of each program found, by id, and how many
	// each group holds of those the search and the other filters find
	query       sidecarProgramQuery
	grouping    string
	shown       map[string]*SidecarProgramRow
	groupOf     map[string]string
	groupCounts map[string]int

	asks       sidecarViewAsks
	answeredAt time.Time
	follows    Sub
	// the next time a status changes with no word from the core
	ticks   sidecarViewAsks
	ticksAt time.Time
	// apart, so that no stop waits for a favorite
	favorites sidecarViewSends
	stops     sidecarViewSends
}

// Opens the program list of the member signed in to api.
func (self *Sidecar) OpenProgramsViewController(api *Api) *SidecarProgramsViewController {
	return newSidecarProgramsViewController(self.ctx, newSidecarProgramsSource(self, api), defaultSidecarViewSettings(), defaultSidecarListSettings())
}

func newSidecarProgramsViewController(
	ownerCtx context.Context,
	source sidecarProgramsSource,
	settings *sidecarViewSettings,
	listSettings *sidecarListSettings,
) *SidecarProgramsViewController {
	self := &SidecarProgramsViewController{
		source:      source,
		held:        &sidecarProgramsHeld{},
		programs:    map[string]*SidecarProgramRow{},
		statuses:    map[string]*sidecarProgramHeard{},
		acts:        map[string]*sidecarProgramAct{},
		grouping:    SidecarProgramGroupingSection,
		shown:       map[string]*SidecarProgramRow{},
		groupOf:     map[string]string{},
		groupCounts: map[string]int{},
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarProgramsState{
		size:     SidecarSizeSmall,
		grouping: SidecarProgramGroupingSection,
		groups:   NewSidecarProgramGroupList(),
	}, sidecarViewHooks[sidecarProgramsState]{
		member: source,
		left: func(state *sidecarProgramsState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		stop: func() {
			self.showing = false
			self.follows = nil
		},
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarProgramsState, SidecarProgramRow]{
		source:   self.held,
		settings: listSettings,
		windowOf: func(state *sidecarProgramsState) *sidecarWindow[SidecarProgramRow] { return &state.window },
		readOf:   func(state *sidecarProgramsState) *sidecarRead { return &state.windowRead },
		compare: func(a *SidecarProgramRow, b *SidecarProgramRow) int {
			return compareSidecarProgramRows(b, a)
		},
		newestFirst: true,
	})
	return self
}

func (self *SidecarProgramsViewController) AddListener(listener SidecarProgramsChangeListener) Sub {
	return self.listen(listener.ProgramsChanged)
}

func (self *SidecarProgramsViewController) GetSnapshot() *SidecarProgramsSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot, its rows as what changed since the version the app holds.
func (self *SidecarProgramsViewController) GetSnapshotSince(version int64) *SidecarProgramsSnapshot {
	state, nowVersion, held := self.since(version)
	snapshot := &SidecarProgramsSnapshot{
		Version:       nowVersion,
		Read:          state.read.snapshot(),
		Count:         state.count,
		Size:          state.size,
		Grouping:      state.grouping,
		Groups:        state.groups,
		CanSearch:     state.size == SidecarSizeLarge || state.query != sidecarProgramQuery{},
		Search:        state.query.search,
		ActivityGroup: state.query.activityGroup,
		Kind:          state.query.kind,
		Place:         state.query.place,
		Found:         state.found,
		Rows:          NewSidecarProgramRowList(),
		External:      NewSidecarProgramExternalList(),
		Partial:       state.partial,
		StatusFailed:  state.statusFailed,
	}
	if snapshot.Read.State == SidecarReadContent && 0 < state.found && len(state.window.rows) == 0 {
		// the first page is on its way
		snapshot.Read.State = SidecarReadLoading
	}
	snapshot.External.addAll(state.external...)
	var heldWindow *sidecarWindow[SidecarProgramRow]
	if held != nil {
		heldWindow = &held.window
	}
	snapshot.List = sidecarListWindowOf(&state.window, heldWindow, func(row *SidecarProgramRow) {
		snapshot.Rows.Add(row)
	})
	return snapshot
}

// The view shows: the live feeds, and a read for what they may have missed.
func (self *SidecarProgramsViewController) start() {
	self.showing = true
	if self.list.opened {
		// a page that was being read as the view was hidden never came
		self.list.refresh(false)
	}
	self.follow()
	self.tick()
	self.ask(false)
}

func (self *SidecarProgramsViewController) follow() {
	if self.follows != nil || !self.checkMember() {
		return
	}
	sub, err := self.source.follow(func(encoded []byte) {
		if list, ok := newSidecarProgramList(encoded, false, time.Now()); ok {
			self.do(func() {
				self.listedCount += 1
				self.setList(list)
			})
		}
	}, func(encoded []byte) {
		if status := newSidecarProgramStatus(newSidecarJsonObject(encoded), time.Now()); status != nil {
			self.do(func() {
				self.setStatus(status)
			})
		}
	})
	if err == nil {
		self.follows = sub
		self.keep(sub)
	}
	failed := err != nil
	if failed != self.current().statusFailed {
		self.change(func(state *sidecarProgramsState) {
			state.statusFailed = failed
		})
		self.rebuild()
	}
}

// Reads the list again, and starts the live statuses where they could not: the
// person's pull or Retry.
func (self *SidecarProgramsViewController) Refresh() {
	self.do(func() {
		if self.showing {
			self.follow()
			self.ask(true)
		}
	})
}

func (self *SidecarProgramsViewController) ask(asked bool) {
	if !self.showing {
		return
	}
	heardCount := self.heardCount
	listedCount := self.listedCount
	self.change(func(state *sidecarProgramsState) {
		state.read.begin(asked)
	})
	sidecarViewAskShown(self.sidecarView, &self.asks, func(ctx context.Context) (*sidecarProgramList, error) {
		encoded, err := self.source.list(ctx)
		if err != nil {
			return nil, err
		}
		list, ok := newSidecarProgramList(encoded, true, time.Now())
		if !ok {
			return nil, &sidecarReadError{}
		}
		return list, nil
	}, func(list *sidecarProgramList, err error) {
		if err != nil {
			self.failed(err)
			return
		}
		for programId, status := range list.statuses {
			if held := self.statuses[programId]; held == nil || held.at <= heardCount {
				self.statuses[programId] = &sidecarProgramHeard{status: status, at: heardCount}
				self.wakeAt(status.changesAt)
			}
		}
		if listedCount == self.listedCount {
			self.setList(list)
		} else {
			// the list heard since is newer
			self.rebuild()
			self.answered(func(state *sidecarProgramsState) {
				state.partial = list.partial
			})
		}
	})
}

func (self *SidecarProgramsViewController) failed(err error) {
	self.settleActs()
	hidden := false
	self.change(func(state *sidecarProgramsState) {
		hidden = state.read.fail(err, self.answeredAt)
	})
	if hidden {
		clear(self.programs)
		clear(self.statuses)
		self.rebuild()
		self.change(func(state *sidecarProgramsState) {
			state.external = nil
			state.partial = false
			state.window = sidecarWindow[SidecarProgramRow]{}
		})
	}
}

func (self *SidecarProgramsViewController) answered(set func(state *sidecarProgramsState)) {
	self.answeredAt = time.Now()
	self.change(func(state *sidecarProgramsState) {
		sidecarReadAnswered(state, func(state *sidecarProgramsState) *sidecarRead { return &state.read }, self.answeredAt, func() bool {
			set(state)
			return state.count == 0 && len(state.external) == 0
		})
	})
}

// A list from the core. Every row keeps what was last read of its status.
func (self *SidecarProgramsViewController) setList(list *sidecarProgramList) {
	programs := map[string]*SidecarProgramRow{}
	for _, row := range list.rows {
		programs[row.Key] = row
	}
	for programId := range self.programs {
		if programs[programId] == nil {
			delete(self.statuses, programId)
			delete(self.acts, programId)
		}
	}
	self.programs = programs
	self.settleActs()
	self.rebuild()
	self.answered(func(state *sidecarProgramsState) {
		state.external = list.external
		state.partial = list.partial
	})
}

// Ends the actions whose list came, or will not.
func (self *SidecarProgramsViewController) settleActs() {
	for programId, act := range self.acts {
		if act.made {
			delete(self.acts, programId)
			self.update(programId)
		}
	}
}

func (self *SidecarProgramsViewController) setStatus(status *sidecarProgramStatus) {
	self.heardCount += 1
	self.statuses[status.programId] = &sidecarProgramHeard{status: status, at: self.heardCount}
	self.wakeAt(status.changesAt)
	self.update(status.programId)
}

// Looks again at a time when a status changes by itself.
func (self *SidecarProgramsViewController) wakeAt(at time.Time) {
	if at.IsZero() || self.ticks.asking() && !at.Before(self.ticksAt) {
		return
	}
	self.ticksAt = at
	sidecarViewAsk(self.sidecarView, &self.ticks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, time.Until(at))
	}, func(_ bool, err error) {
		if err == nil {
			self.tick()
		}
	})
}

func (self *SidecarProgramsViewController) tick() {
	now := time.Now()
	for programId, heard := range self.statuses {
		if at := heard.status.changesAt; !at.IsZero() && !now.Before(at) {
			heard.status = heard.status.at(now)
			self.update(programId)
		}
		self.wakeAt(heard.status.changesAt)
	}
}

// The row a program shows now.
func (self *SidecarProgramsViewController) rowOf(program *SidecarProgramRow) *SidecarProgramRow {
	var status *sidecarProgramStatus
	if heard := self.statuses[program.Key]; heard != nil {
		status = heard.status
	}
	if self.current().statusFailed {
		// what was read of it stops being so
		status = newSidecarProgramStatusUnavailable(program.Key)
	}
	row := program.shown(status, self.grouping)
	if act := self.acts[program.Key]; act != nil {
		switch {
		case !act.failed:
			row.Making = act.kind
			if act.kind == SidecarProgramActFavorite {
				row.Favorite = act.favorite
			}
		case act.kind != SidecarProgramActStop || row.CanStop:
			row.Failed = act.kind
		}
	}
	return row
}

// Whether a row is found, and whether its group counts it: a filter by group
// leaves the other groups their counts.
func (self *SidecarProgramsViewController) finds(row *SidecarProgramRow) (found bool, counted bool) {
	query := self.query
	query.activityGroup = ""
	counted = query.matches(row)
	return counted && (self.query.activityGroup == "" || self.query.activityGroup == row.activityGroup), counted
}

func (self *SidecarProgramsViewController) countIn(programId string, group string) (moved bool) {
	before := self.groupOf[programId]
	if before == group {
		return false
	}
	if before != "" {
		self.groupCounts[before] -= 1
	}
	if group != "" {
		self.groupCounts[group] += 1
		self.groupOf[programId] = group
	} else {
		delete(self.groupOf, programId)
	}
	return true
}

// Shows what changed of one program.
func (self *SidecarProgramsViewController) update(programId string) {
	program := self.programs[programId]
	if program == nil {
		return
	}
	before := self.shown[programId]
	after := self.rowOf(program)
	group := after.Group
	found, counted := self.finds(after)
	if !counted {
		group = ""
	}
	if !found {
		after = nil
	}
	if self.countIn(programId, group) {
		self.setCounts()
	}
	if before == nil && after == nil || before != nil && after != nil && reflect.DeepEqual(before, after) {
		return
	}
	self.held.replace(before, after)
	if after == nil {
		delete(self.shown, programId)
		self.list.remove(programId)
	} else {
		self.shown[programId] = after
		self.list.put(after.copy())
	}
	if (before == nil) != (after == nil) {
		self.setCounts()
	}
}

// Shows what changed of every program: after a list, and as the search or the
// form of the list changes, which goes to its top.
func (self *SidecarProgramsViewController) rebuild() {
	grouping := SidecarProgramGroupingSection
	if sidecarSizeOf(len(self.programs)) != SidecarSizeSmall {
		grouping = SidecarProgramGroupingActivity
	}
	reopen := !self.list.opened || grouping != self.grouping || self.query != self.current().query
	self.grouping = grouping

	before := self.shown
	self.shown = map[string]*SidecarProgramRow{}
	clear(self.groupOf)
	clear(self.groupCounts)
	rows := []*SidecarProgramRow{}
	changed := []*SidecarProgramRow{}
	gone := []string{}
	for programId, program := range self.programs {
		row := self.rowOf(program)
		found, counted := self.finds(row)
		if counted {
			self.countIn(programId, row.Group)
		}
		if !found {
			continue
		}
		if held := before[programId]; held != nil && reflect.DeepEqual(held, row) {
			row = held
		} else {
			changed = append(changed, row.copy())
		}
		self.shown[programId] = row
		rows = append(rows, row)
	}
	for programId := range before {
		if self.shown[programId] == nil {
			gone = append(gone, programId)
		}
	}
	slices.SortFunc(rows, compareSidecarProgramRows)
	self.held.set(rows)
	self.setCounts()
	if reopen {
		self.list.openNewest()
		return
	}
	if 0 < len(gone) {
		self.list.remove(gone...)
	}
	if 0 < len(changed) {
		self.list.put(changed...)
	}
}

func (self *SidecarProgramsViewController) setCounts() {
	ids := sidecarProgramActivityGroups
	if self.grouping == SidecarProgramGroupingSection {
		ids = nil
		for _, section := range sidecarProgramSections {
			ids = append(ids, section.id)
		}
	}
	groups := NewSidecarProgramGroupList()
	for _, id := range ids {
		if count := self.groupCounts[id]; 0 < count {
			groups.Add(&SidecarProgramGroup{Id: id, Count: count, Urgent: id == SidecarProgramNeedsYou})
		}
	}
	found := self.held.count()
	self.change(func(state *sidecarProgramsState) {
		state.count = len(self.programs)
		state.size = sidecarSizeOf(len(self.programs))
		state.grouping = self.grouping
		state.groups = groups
		state.query = self.query
		state.found = found
	})
}

// Finds the programs with search in their name or goal; "" for all.
func (self *SidecarProgramsViewController) SetSearch(search string) {
	self.do(func() {
		self.query.search = search
		self.setQuery()
	})
}

// Finds the programs of an activity group, a kind and a place, a SidecarProgram*
// value or "" for any of each.
func (self *SidecarProgramsViewController) SetFilter(activityGroup string, kind string, place string) {
	self.do(func() {
		self.query.activityGroup = activityGroup
		self.query.kind = kind
		self.query.place = place
		self.setQuery()
	})
}

func (self *SidecarProgramsViewController) setQuery() {
	if self.query != self.current().query {
		self.rebuild()
	}
}

// Further down the list, near the end of the rows held.
func (self *SidecarProgramsViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

// Further up.
func (self *SidecarProgramsViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Whether the person is at the top of the list.
func (self *SidecarProgramsViewController) SetAtNewest(atNewest bool) {
	self.do(func() {
		self.list.setAtNewest(atNewest)
	})
}

// Stars a program, or takes its star away. The star shows at once, and goes back
// if that fails.
func (self *SidecarProgramsViewController) SetFavorite(programId string, favorite bool) {
	programId = idTextOf(programId)
	self.do(func() {
		if program := self.programs[programId]; program != nil && program.Favorite != favorite {
			self.act(program, &sidecarProgramAct{kind: SidecarProgramActFavorite, favorite: favorite}, &self.favorites, func(ctx context.Context) error {
				return self.source.favorite(ctx, programId, favorite)
			})
		}
	})
}

// Stops the program's agents, after the person confirmed it.
func (self *SidecarProgramsViewController) StopProgram(programId string) {
	programId = idTextOf(programId)
	self.do(func() {
		if program := self.programs[programId]; program != nil && program.CanStop {
			self.act(program, &sidecarProgramAct{kind: SidecarProgramActStop}, &self.stops, func(ctx context.Context) error {
				return self.source.stop(ctx, programId)
			})
		}
	})
}

// Sends one action of a program, unless one is being made.
func (self *SidecarProgramsViewController) act(program *SidecarProgramRow, act *sidecarProgramAct, sends *sidecarViewSends, write func(ctx context.Context) error) {
	programId := program.Key
	if making := self.acts[programId]; making != nil && !making.failed {
		return
	}
	self.acts[programId] = act
	self.update(programId)
	sidecarViewSend(self.sidecarView, sends, func(ctx context.Context) (bool, error) {
		return true, write(ctx)
	}, func(_ bool, err error) {
		if self.acts[programId] != act {
			// the program went
			return
		}
		if err != nil {
			self.acts[programId] = &sidecarProgramAct{kind: act.kind, favorite: act.favorite, failed: true}
			self.update(programId)
			return
		}
		if act.kind == SidecarProgramActFavorite {
			delete(self.acts, programId)
			row := self.programs[programId].copy()
			row.Favorite = act.favorite
			self.programs[programId] = row
			self.update(programId)
		} else {
			act.made = true
		}
		self.ask(false)
	})
}
