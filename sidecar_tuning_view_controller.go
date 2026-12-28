//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_tuning_view_controller.go -- the tuning's page (the core's
// DESIGN-THIRD-PASS.md, 55.9): which models the person can tune and what pays
// for each, the tuning under way, and where their own settings are in use. A
// model opens its own page (sidecar_model_tuning_view_controller.go), and only
// there anything starts, spends or changes.

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/tuning"
)

type SidecarTuningViewListener interface {
	TuningViewChanged()
}

// The tunables of the tuning's page.
type sidecarTuningSettings struct {
	view *sidecarViewSettings
	// The rows shown at first, and more at each LoadOlder. One key can bring
	// hundreds of models.
	PageRowCount int
	// The longest search.
	QueryMaxCharCount int
}

func defaultSidecarTuningSettings() *sidecarTuningSettings {
	return &sidecarTuningSettings{
		view:              defaultSidecarViewSettings(),
		PageRowCount:      100,
		QueryMaxCharCount: 128,
	}
}

type sidecarTuningState struct {
	read  sidecarRead
	here  bool
	query string
	// where the tunings are: this device, or the other computer with this key
	source      sidecarTuningSource
	deviceKey   string
	unreachable bool
	devicesRead sidecarRead
	// by their names
	devices         []*SidecarTuningDevice
	devicesDeniedBy string
	// the models of the last answer, and how many there are with those that only a
	// tuning here knows
	models     []*tuning.ModelView
	modelCount int
	groups     []*SidecarTuningGroup
	// the rows shown: the first rowLimit that match
	rowLimit int
	window   sidecarWindow[SidecarTuningRow]
}

// The tuning's page. Safe for concurrent use.
type SidecarTuningViewController struct {
	*sidecarView[sidecarTuningState]
	settings *sidecarTuningSettings
	// this device's tunings
	source sidecarTuningSource
	reader *sidecarReader[sidecarTuningState, []*tuning.ModelView]
	// nil where the page shows this device alone
	devices       sidecarTuningDevices
	devicesReader *sidecarReader[sidecarTuningState, *sidecarTuningDevicesAnswer]
	// ends the wait for changes. For the view's goroutine alone
	unfollow func()

	// each model's newest tuning and its place among the rows, as the computer
	// told last. For the view's goroutine alone
	newest     map[string]*tuning.View
	rowVersion int64
}

// The models that can be tuned, as the member signed in to api sees them. It
// ends with Close, or with the Sidecar.
func (self *Sidecar) OpenTuningViewController(api *Api) *SidecarTuningViewController {
	source := newSidecarTuningSource(self, api)
	controller := newSidecarTuningViewController(self.ctx, source, source, defaultSidecarTuningSettings())
	controller.offerDevices(newSidecarTuningDevices(self, source))
	return controller
}

// Has the page offer the person's other computers. Before Start.
func (self *SidecarTuningViewController) offerDevices(devices sidecarTuningDevices) {
	self.devices = devices
	self.devicesReader = &sidecarReader[sidecarTuningState, *sidecarTuningDevicesAnswer]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTuningState) *sidecarRead { return &state.devicesRead },
		read:   devices.list,
		set: func(state *sidecarTuningState, answer *sidecarTuningDevicesAnswer) bool {
			state.devices, state.devicesDeniedBy = answer.devices, answer.deniedBy
			return len(answer.devices) == 0
		},
	}
}

func newSidecarTuningViewController(ownerCtx context.Context, member sidecarViewMember, source sidecarTuningSource, settings *sidecarTuningSettings) *SidecarTuningViewController {
	self := &SidecarTuningViewController{settings: settings, source: source, newest: map[string]*tuning.View{}}
	self.sidecarView = newSidecarView(ownerCtx, settings.view, sidecarTuningState{here: source.runs(), source: source, rowLimit: settings.PageRowCount}, sidecarViewHooks[sidecarTuningState]{
		member: member,
		left: func(state *sidecarTuningState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.follow,
	})
	self.reader = &sidecarReader[sidecarTuningState, []*tuning.ModelView]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTuningState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) ([]*tuning.ModelView, error) {
			return self.current().source.models(ctx)
		},
		set: func(state *sidecarTuningState, models []*tuning.ModelView) bool {
			state.models = models
			if !state.here {
				state.models = slices.DeleteFunc(slices.Clone(models), func(model *tuning.ModelView) bool {
					return model.Tuned == nil || model.Tuned.HarnessTunedRow == nil
				})
			}
			self.show(state)
			return state.modelCount == 0
		},
	}
	return self
}

func (self *SidecarTuningViewController) AddListener(listener SidecarTuningViewListener) Sub {
	return self.listen(listener.TuningViewChanged)
}

// Reads the models, and hears of the tunings until the view stops.
func (self *SidecarTuningViewController) follow() {
	if self.devices != nil {
		self.devicesReader.ask(true)
		self.keep(self.devices.watch(func() {
			self.do(func() {
				if !self.stopped {
					self.devicesReader.ask(false)
				}
			})
		}))
	}
	self.followTunings()
}

// The same for the computer that the page looks at alone.
func (self *SidecarTuningViewController) followTunings() {
	source := self.current().source
	source.again()
	self.reader.ask(true)
	ctx, cancel := context.WithCancel(self.ctx)
	self.unfollow = cancel
	self.keep(newSub(cancel))
	go connect.HandleError(func() {
		source.watch(ctx, func(status *tuning.StatusView) {
			self.do(func() {
				if ctx.Err() == nil {
					self.told(status)
				}
			})
		})
	})
}

// Takes the tunings of the computer that the page looks at, which come newest
// first. Only the rows of those that changed are made again: a run ends every few
// seconds, and a page can have hundreds of models.
func (self *SidecarTuningViewController) told(status *tuning.StatusView) {
	if status == nil {
		self.change(func(state *sidecarTuningState) { state.unreachable = true })
		return
	}
	if self.current().unreachable {
		self.change(func(state *sidecarTuningState) { state.unreachable = false })
		self.reader.ask(false)
	}
	newest := map[string]*tuning.View{}
	for _, view := range status.Tunings {
		if view != nil && view.Subject != nil && newest[view.Subject.Model] == nil {
			newest[view.Subject.Model] = view
		}
	}
	before := self.newest
	self.newest = newest
	state := self.current()
	if !state.read.answered {
		// the answer shows them
		return
	}
	moved := false
	for model := range sidecarTuningKeys(before, newest) {
		was, is := before[model], newest[model]
		// settings can come into use, or a model be let go of, with a tuning's end
		moved = moved || (was == nil) != (is == nil) || sidecarTuningActive(was) != sidecarTuningActive(is)
	}
	if moved {
		self.change(func(state *sidecarTuningState) {
			self.show(state)
			state.read.empty = state.modelCount == 0
		})
		self.reader.ask(false)
		return
	}
	window := state.window
	window.rows = nil
	for i, row := range state.window.rows {
		view := newest[row.Key]
		if view == nil || view == before[row.Key] {
			continue
		}
		model := sidecarTuningGoneModel(view)
		if at := slices.IndexFunc(state.models, func(model *tuning.ModelView) bool { return model.Model == row.Key }); 0 <= at {
			model = state.models[at]
		}
		if next := self.rowOf(state, model, row); next != row {
			if window.rows == nil {
				window.rows = slices.Clone(state.window.rows)
			}
			window.rows[i] = next
		}
	}
	if window.rows != nil {
		self.change(func(state *sidecarTuningState) { state.window = window })
	}
}

// Every model that either has a tuning of.
func sidecarTuningKeys(before map[string]*tuning.View, after map[string]*tuning.View) map[string]bool {
	keys := map[string]bool{}
	for _, views := range []map[string]*tuning.View{before, after} {
		for model := range views {
			keys[model] = true
		}
	}
	return keys
}

// A row as it is now: the one before, nil for none, when nothing changed in it.
func (self *SidecarTuningViewController) rowOf(state *sidecarTuningState, model *tuning.ModelView, before *SidecarTuningRow) *SidecarTuningRow {
	row := sidecarTuningRowOf(state.here, model, self.newest[model.Model])
	if before != nil {
		row.Version = before.Version
		if *row == *before {
			return before
		}
	}
	self.rowVersion += 1
	row.Version = self.rowVersion
	return row
}

// Makes the groups and the rows from what is held. A row that did not change
// stays the same value.
func (self *SidecarTuningViewController) show(state *sidecarTuningState) {
	models := slices.Clone(state.models)
	if state.here {
		listed := map[string]bool{}
		for _, model := range models {
			listed[model.Model] = true
		}
		for _, name := range slices.Sorted(maps.Keys(self.newest)) {
			if !listed[name] {
				models = append(models, sidecarTuningGoneModel(self.newest[name]))
			}
		}
	}
	type placed struct {
		model *tuning.ModelView
		id    string
		plan  string
		name  string
		shown *tuning.View
	}
	words := strings.Fields(strings.ToLower(state.query))
	rows := []*placed{}
	for _, model := range models {
		if model == nil || !sidecarTuningMatches(model, words) {
			continue
		}
		shown := self.newest[model.Model]
		row := &placed{model: model, shown: shown, name: sidecarModelNameOf(model.Provider, model.Model)}
		row.id, row.plan = sidecarTuningGroupOf(state.here, model, shown)
		rows = append(rows, row)
	}
	place := func(row *placed) int {
		if at, known := sidecarTuningGroupPlaces[row.id]; known {
			return at
		}
		// a payer that a newer ur names stands before what can't be tuned
		return sidecarTuningGroupPlaces[SidecarTuningGroupCannot] - 1
	}
	running := func(row *placed) int {
		if row.shown != nil && row.shown.State == tuning.StateRunning {
			return 0
		}
		return 1
	}
	slices.SortFunc(rows, func(a *placed, b *placed) int {
		return cmp.Or(cmp.Compare(place(a), place(b)), cmp.Compare(a.id, b.id), cmp.Compare(running(a), running(b)), cmp.Compare(a.plan, b.plan),
			cmp.Compare(strings.ToLower(a.name), strings.ToLower(b.name)), cmp.Compare(a.model.Model, b.model.Model))
	})
	held := map[string]*SidecarTuningRow{}
	for _, row := range state.window.rows {
		held[row.Key] = row
	}
	window := sidecarWindow[SidecarTuningRow]{totalCount: len(rows), hasOlder: state.rowLimit < len(rows)}
	groups := []*SidecarTuningGroup{}
	for i, row := range rows {
		if len(groups) == 0 || groups[len(groups)-1].GroupId != row.id || groups[len(groups)-1].PlanName != row.plan {
			group := &SidecarTuningGroup{Key: row.id, GroupId: row.id, PlanName: row.plan}
			if row.plan != "" {
				group.Key += ":" + row.plan
			}
			groups = append(groups, group)
		}
		groups[len(groups)-1].Count += 1
		if i < state.rowLimit {
			window.rows = append(window.rows, self.rowOf(state, row.model, held[row.model.Model]))
		}
	}
	state.modelCount, state.window, state.groups = len(models), window, groups
}

// Stands in for a model that no list has any more, for its tuning that is still
// on this device.
func sidecarTuningGoneModel(view *tuning.View) *tuning.ModelView {
	model := &tuning.ModelView{Model: view.Subject.Model, Provider: view.Subject.Provider, WhyId: SidecarTuningWhyNotGone, Why: "it isn't in the list of models any more"}
	switch view.Subject.Kind {
	case sidecar.InferCatalogKindPlan:
		model.Pays = SidecarTuningPaysPlan
	case sidecar.InferCatalogKindLocal:
		model.Pays = SidecarTuningPaysComputer
	case sidecar.InferCatalogKindTee, sidecar.InferCatalogKindDirect:
		model.Pays = SidecarTuningPaysBalance
	default:
		model.Pays = SidecarTuningPaysKey
	}
	return model
}

// Reads the models again, for the person's Retry or pull.
func (self *SidecarTuningViewController) Refresh() {
	self.do(func() {
		self.current().source.again()
		if self.devicesReader != nil {
			self.devicesReader.ask(true)
		}
		self.reader.ask(true)
	})
}

// Shows the tunings of another computer of the person, by its Key in Devices, or
// this device's for "". Their settings are the same on all of them.
func (self *SidecarTuningViewController) SetDevice(deviceKey string) {
	self.do(func() {
		state := self.current()
		if state.deviceKey == deviceKey || deviceKey != "" && !slices.ContainsFunc(state.devices, func(device *SidecarTuningDevice) bool { return device.Key == deviceKey }) {
			return
		}
		source := self.source
		if deviceKey != "" {
			source = self.devices.source(deviceKey)
		}
		if self.unfollow != nil {
			self.unfollow()
		}
		self.reader.drop()
		self.newest = map[string]*tuning.View{}
		self.change(func(state *sidecarTuningState) {
			state.source, state.deviceKey, state.here, state.unreachable = source, deviceKey, source.runs(), false
			state.read, state.models, state.rowLimit = sidecarRead{}, nil, self.settings.PageRowCount
			self.show(state)
		})
		if self.unfollow != nil && !self.stopped {
			self.followTunings()
		}
	})
}

// Shows the models whose names hold every word of query, "" for all of them.
func (self *SidecarTuningViewController) SetQuery(query string) {
	self.do(func() {
		query := string([]rune(query)[:min(len([]rune(query)), self.settings.QueryMaxCharCount)])
		if self.current().query == query {
			return
		}
		self.change(func(state *sidecarTuningState) {
			state.query, state.rowLimit = query, self.settings.PageRowCount
			self.show(state)
		})
	})
}

// Shows more rows, as the last one comes near.
func (self *SidecarTuningViewController) LoadOlder() {
	self.do(func() {
		if !self.current().window.hasOlder {
			return
		}
		self.change(func(state *sidecarTuningState) {
			state.rowLimit += self.settings.PageRowCount
			self.show(state)
		})
	})
}
