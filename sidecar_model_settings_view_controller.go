//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_settings_view_controller.go -- Settings > Models and the pages
// it opens (DESIGN-UI T49, T62 and T24): each task type's pick, what runs
// without one, TEE only, the longer cache, the allowed models, Reset to
// recommended, where models may run, and how a provider's calls leave.
//
// They are one controller because they show and change one thing, the person's
// models settings. A page's draft is made of small actions, and nothing of it
// is saved before its own Save.

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

type SidecarModelSettingsViewListener interface {
	// The snapshot changed. Called on a Go thread.
	ModelSettingsViewChanged()
}

// The acts an error is of (SidecarModelSettingsSnapshot.ErrorAct).
const (
	SidecarModelActDefault   = "default"
	SidecarModelActCache     = "cache"
	SidecarModelActResidency = "residency"
	SidecarModelActAllow     = "allow"
	SidecarModelActReset     = "reset"
	SidecarModelActExit      = "exit"
	SidecarModelActSearch    = "search"
)

// The longer cache (SidecarModelSettingsSnapshot.CacheLonger).
const (
	SidecarModelCacheAuto = "auto"
	SidecarModelCacheOff  = "off"
)

// Who web searches may go to (SidecarModelSettingsSnapshot.SearchEngine): Brave
// first and then Parallel, or one of them alone.
const (
	SidecarModelSearchEngineAuto     = sidecar.WebSearchEngineAuto
	SidecarModelSearchEngineBrave    = sidecar.WebSearchEngineBrave
	SidecarModelSearchEngineParallel = sidecar.WebSearchEngineParallel
)

// Why a search engine can't be chosen (SidecarModelSearchEngineRow.StateId), ""
// where it can.
const (
	// the team doesn't allow searches with it
	SidecarModelSearchEngineTeamOff = "team_off"
	// it isn't offered at this time
	SidecarModelSearchEngineNotOffered = "not_offered"
	// its privacy tier, the row's TierId, is off, by the person or the team, so no
	// search goes to it: models_search_engine_tier_off with that tier's name
	SidecarModelSearchEngineTierOff = "tier_off"
)

// The tunables of the models settings.
type sidecarModelSettingsViewSettings struct {
	view *sidecarViewSettings
	// The models shown at first where the allowed ones are chosen, and more at
	// each LoadMoreAllowed.
	PageRowCount int
	// The longest search.
	QueryMaxCharCount int
	// The most names the settings take, each effort of a model a name of its
	// own. The core refuses a longer list whole and keeps the old one.
	AllowMaxCount int
}

func defaultSidecarModelSettingsViewSettings() *sidecarModelSettingsViewSettings {
	return &sidecarModelSettingsViewSettings{
		view:              defaultSidecarViewSettings(),
		PageRowCount:      100,
		QueryMaxCharCount: 128,
		AllowMaxCount:     sidecar.DefaultModelsKeySettings().AllowMaxCount,
	}
}

// Where the settings are read and changed.
type sidecarModelSettingsSource interface {
	sidecarViewMember
	sidecarModelRulesSource
	// Every model, for "" with no task type's picker beside them.
	models(ctx context.Context, task string) (*sidecar.InferModelsListing, error)
	// The ways this device may choose for a model's calls, each refused one
	// with its reason.
	exits(ctx context.Context) ([]sidecar.ModelEgressChoice, error)
	// What each model read from a cache on this device in 30 days.
	cacheShares(ctx context.Context) []*sidecar.InferCacheShare
	listen(changed func(), pulled func(status *sidecar.InferPullStatus)) Sub
}

// The catalog without a task type. Immutable.
type sidecarModelCatalog struct {
	entries []*sidecar.InferModelsEntry
	// this device's own model, which runs without a pick or a default
	own    string
	shares []*sidecar.InferCacheShare
	// the search endpoints that are offered, with their prices
	search []sidecar.InferModelsSearchEntry
}

// The models being chosen for Allowed models. Immutable.
type sidecarModelAllow struct {
	chosen   map[string]bool
	query    string
	rowLimit int
	rows     []*SidecarModelAllowRow
	total    int
	// how many names saving it would send
	nameCount int
	// it is being saved, and does not change until it was, or was not
	saving bool
}

// The picks that Reset would make. Immutable.
type sidecarModelReset struct {
	rows     []*SidecarModelResetRow
	picks    map[string]string
	revision string
}

type sidecarModelSettingsState struct {
	rules sidecarModelRules

	catalogRead sidecarRead
	catalog     *sidecarModelCatalog

	// the drafts, nil while their page is as saved or closed
	residency *sidecarModelResidency
	allow     *sidecarModelAllow

	resetOpen    bool
	resetRead    sidecarRead
	reset        *sidecarModelReset
	resetChanged bool
	resetting    bool

	exitsOpen bool
	// "" for every provider together
	exitsProvider string
	// the way a run found that it could not take, "" for none
	exitsAway string
	exitsRead sidecarRead
	exits     []sidecar.ModelEgressChoice

	errorAct string
	errorId  string
}

// The models settings of the signed-in shell. It is safe for concurrent use.
type SidecarModelSettingsViewController struct {
	*sidecarView[sidecarModelSettingsState]

	settings *sidecarModelSettingsViewSettings
	source   sidecarModelSettingsSource

	rules         *sidecarModelRulesEditor[sidecarModelSettingsState]
	catalogReader sidecarReader[sidecarModelSettingsState, *sidecarModelCatalog]
	exitsReader   sidecarReader[sidecarModelSettingsState, []sidecar.ModelEgressChoice]
	resetReads    sidecarModelReads
	rowVersion    int64
}

func (self *Sidecar) OpenModelSettingsViewController(api *Api) *SidecarModelSettingsViewController {
	return newSidecarModelSettingsViewController(self.ctx, newSidecarModelsSource(self, api), defaultSidecarModelSettingsViewSettings())
}

func newSidecarModelSettingsViewController(ctx context.Context, source sidecarModelSettingsSource, settings *sidecarModelSettingsViewSettings) *SidecarModelSettingsViewController {
	self := &SidecarModelSettingsViewController{settings: settings, source: source}
	self.sidecarView = newSidecarView(ctx, settings.view, sidecarModelSettingsState{}, sidecarViewHooks[sidecarModelSettingsState]{
		member: source,
		left: func(state *sidecarModelSettingsState) {
			state.rules.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.catalogRead.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
	})
	self.rules = &sidecarModelRulesEditor[sidecarModelSettingsState]{
		view: self.sidecarView, source: source, shown: func() {},
		rulesOf: func(state *sidecarModelSettingsState) *sidecarModelRules { return &state.rules },
	}
	self.catalogReader = sidecarReader[sidecarModelSettingsState, *sidecarModelCatalog]{
		view:   self.sidecarView,
		readOf: func(state *sidecarModelSettingsState) *sidecarRead { return &state.catalogRead },
		read: func(ctx context.Context) (*sidecarModelCatalog, error) {
			listing, err := source.models(ctx, "")
			if err != nil {
				return nil, err
			}
			if listing == nil {
				return nil, errSidecarModelListing
			}
			return &sidecarModelCatalog{entries: sidecarModelEntries(listing.Entries), own: listing.Recommended, shares: source.cacheShares(ctx), search: listing.Search}, nil
		},
		set: func(state *sidecarModelSettingsState, catalog *sidecarModelCatalog) bool {
			state.catalog = catalog
			// the names a model runs by may have changed under the ones chosen
			self.do(self.showAllow)
			return len(catalog.entries) == 0
		},
	}
	self.exitsReader = sidecarReader[sidecarModelSettingsState, []sidecar.ModelEgressChoice]{
		view:   self.sidecarView,
		readOf: func(state *sidecarModelSettingsState) *sidecarRead { return &state.exitsRead },
		read:   source.exits,
		set: func(state *sidecarModelSettingsState, exits []sidecar.ModelEgressChoice) bool {
			state.exits = exits
			return len(exits) == 0
		},
	}
	return self
}

func (self *SidecarModelSettingsViewController) AddListener(listener SidecarModelSettingsViewListener) Sub {
	return self.listen(listener.ModelSettingsViewChanged)
}

func (self *SidecarModelSettingsViewController) start() {
	self.keep(self.source.listen(func() {
		self.do(func() {
			self.read(false)
		})
	}, func(status *sidecar.InferPullStatus) {
		if status.Ended() {
			// a model that is whole here now can be the default
			self.do(func() {
				self.catalogReader.ask(false)
			})
		}
	}))
	self.read(false)
}

func (self *SidecarModelSettingsViewController) read(asked bool) {
	self.rules.read(asked)
	self.catalogReader.ask(asked)
	if self.current().exitsOpen {
		self.exitsReader.ask(asked)
	}
}

// Reads what is shown again, for the person's Retry or pull.
func (self *SidecarModelSettingsViewController) Refresh() {
	self.do(func() {
		self.read(true)
		if state := self.current(); state.resetOpen && state.reset == nil {
			self.readReset(true)
		}
	})
}

func (self *sidecarModelSettingsState) clearError() {
	self.errorAct, self.errorId = "", ""
}

// Takes back what the last act said.
func (self *SidecarModelSettingsViewController) ClearError() {
	self.do(func() {
		self.change(func(state *sidecarModelSettingsState) {
			state.clearError()
		})
	})
}

func (self *SidecarModelSettingsViewController) failed(act string, errorId string) {
	self.change(func(state *sidecarModelSettingsState) {
		state.errorAct, state.errorId = act, errorId
	})
}

// Makes a change of the settings. done, nil for nothing, runs in the state once
// it was saved, or was not: then the settings are read again too.
func (self *SidecarModelSettingsViewController) set(
	act string,
	change *sidecar.InferModelsChange,
	apply func(settings *sidecar.InferModelsSettings),
	done func(state *sidecarModelSettingsState, err error),
) {
	self.change(func(state *sidecarModelSettingsState) {
		state.clearError()
	})
	self.rules.set(change, apply, func(err error) {
		self.change(func(state *sidecarModelSettingsState) {
			if err != nil {
				state.errorAct, state.errorId = act, sidecarModelErrorOf(err)
			}
			if done != nil {
				done(state, err)
			}
		})
		if err != nil {
			self.rules.read(false)
		}
	})
}

// The model a name is of, nil for one the catalog has not.
func (self *sidecarModelSettingsState) entry(name string) *sidecar.InferModelsEntry {
	if self.catalog == nil {
		return nil
	}
	return sidecarModelEntryOf(self.catalog.entries, name)
}

// Whether a model may be the default now: one this device can run, that every
// rule of the person allows, and whose file is whole.
func (self *sidecarModelSettingsState) defaultable(entry *sidecar.InferModelsEntry) bool {
	rules := self.rules.open()
	return rules != nil && entry.Unavailable == "" && sidecarModelAllowed(entry, rules.Allow) &&
		!sidecarModelTierIsOff(entry, rules) &&
		(entry.Kind != sidecar.InferCatalogKindLocal || entry.Local != nil && entry.Local.State == sidecar.InferPullFileWhole)
}

// -- the switches

// Sets what runs where a type has no pick: a model by its name, at an effort,
// "" for the model's own.
func (self *SidecarModelSettingsViewController) SetDefault(name string, effort string) {
	self.do(func() {
		state := self.current()
		entry := state.entry(name)
		if entry == nil || state.rules.open() == nil {
			return
		}
		if !state.defaultable(entry) {
			self.failed(SidecarModelActDefault, SidecarModelErrorRefused)
			return
		}
		if effort == "" {
			effort = string(entry.DefaultEffort)
		}
		chosen := sidecarModelNameAt(entry, effort)
		if chosen == "" || chosen == state.rules.now().Default {
			return
		}
		self.set(SidecarModelActDefault, &sidecar.InferModelsChange{Default: &chosen}, func(settings *sidecar.InferModelsSettings) {
			settings.Default = chosen
		}, nil)
	})
}

// Whether the longer cache can be chosen: an older daemon says neither the
// choice nor what it does, and neither is guessed.
func sidecarModelCacheOpen(rules *sidecar.InferModelsSettings) bool {
	return rules != nil && !rules.Unreadable && strings.TrimSpace(rules.CacheLongerLine) != "" &&
		(rules.CacheLonger == SidecarModelCacheAuto || rules.CacheLonger == SidecarModelCacheOff)
}

// Sets the longer cache, SidecarModelCacheAuto or SidecarModelCacheOff.
func (self *SidecarModelSettingsViewController) SetCacheLonger(mode string) {
	self.do(func() {
		rules := self.current().rules.open()
		if !sidecarModelCacheOpen(rules) || mode == rules.CacheLonger || mode != SidecarModelCacheAuto && mode != SidecarModelCacheOff {
			return
		}
		self.set(SidecarModelActCache, &sidecar.InferModelsChange{CacheLonger: &mode}, func(settings *sidecar.InferModelsSettings) {
			settings.CacheLonger = mode
		}, nil)
	})
}

// Sets who web searches may go to, a SidecarModelSearchEngine* value of the
// snapshot's SearchEngines.
func (self *SidecarModelSettingsViewController) SetSearchEngine(engine string) {
	self.do(func() {
		state := self.current()
		rules := state.rules.open()
		if rules == nil || engine == rules.SearchEngine || !slices.ContainsFunc(state.searchEngines(rules), func(row *SidecarModelSearchEngineRow) bool {
			return row.Id == engine && row.StateId == ""
		}) {
			return
		}
		self.set(SidecarModelActSearch, &sidecar.InferModelsChange{SearchEngine: &engine}, func(settings *sidecar.InferModelsSettings) {
			settings.SearchEngine = engine
		}, nil)
	})
}

// The choices of the search engine, none where an older daemon says no choice, or
// where nothing is offered and nothing was chosen.
func (self *sidecarModelSettingsState) searchEngines(rules *sidecar.InferModelsSettings) []*SidecarModelSearchEngineRow {
	chosen := rules.SearchEngine
	if chosen == "" || rules.Unreadable {
		return nil
	}
	prices, tierIds := map[string]string{}, map[string]string{}
	if self.catalog != nil {
		for _, entry := range self.catalog.search {
			if _, ok := prices[entry.Provider]; !ok {
				prices[entry.Provider], tierIds[entry.Provider] = entry.UsdPerSearch.String(), sidecarModelTierIdOf(entry.Tier)
			}
		}
		if len(prices) == 0 && chosen == SidecarModelSearchEngineAuto {
			return nil
		}
	}
	engines := slices.Clone(sidecar.WebSearchEngines)
	if chosen != SidecarModelSearchEngineAuto && !slices.Contains(engines, chosen) {
		// one that a newer app chose
		engines = append(engines, chosen)
	}
	rows := []*SidecarModelSearchEngineRow{{Id: SidecarModelSearchEngineAuto}}
	for _, engine := range engines {
		row := &SidecarModelSearchEngineRow{Id: engine, Name: sidecarShownText(sidecarModelProviderName(engine)), UsdPerSearch: prices[engine], TierId: tierIds[engine]}
		_, offered := prices[engine]
		tier, off := rules.SearchEnginesOff[engine]
		if off {
			// the tier whose switch it is, also where no price was read
			row.TierId = sidecarModelTierIdOf(tier)
		}
		switch {
		case rules.NetworkSearchEngines != nil && !slices.Contains(rules.NetworkSearchEngines, engine):
			row.StateId = SidecarModelSearchEngineTeamOff
		case self.catalog != nil && !offered:
			row.StateId = SidecarModelSearchEngineNotOffered
		case off:
			row.StateId = SidecarModelSearchEngineTierOff
		}
		rows = append(rows, row)
	}
	return rows
}

// -- where models may run (T62)

// The person's rule as it is saved, nil before it was read or where this device
// can't change it.
func (self *sidecarModelSettingsState) savedResidency() *sidecarModelResidency {
	rules := self.rules.open()
	if rules == nil || !rules.Placement {
		return nil
	}
	residency, err := sidecarModelResidencyOf(rules.Residency)
	if err != nil {
		return nil
	}
	return residency
}

func (self *SidecarModelSettingsViewController) draftResidency(change func(draft *sidecarModelResidency)) {
	self.do(func() {
		state := self.current()
		draft := state.residency
		if draft == nil {
			draft = state.savedResidency()
		}
		if draft == nil {
			return
		}
		next := *draft
		change(&next)
		self.change(func(state *sidecarModelSettingsState) {
			state.residency = &next
		})
	})
}

// Chooses where models may run (SidecarModelResidency*), for SaveResidency. The
// places chosen stay when Allow and Deny are swapped.
func (self *SidecarModelSettingsViewController) SetResidencyRule(rule string) {
	self.draftResidency(func(draft *sidecarModelResidency) {
		draft.rule = rule
	})
}

// Adds a place of the snapshot's Places to the rule, or takes it off, for
// SaveResidency.
func (self *SidecarModelSettingsViewController) SetResidencyPlace(place string, on bool) {
	self.draftResidency(func(draft *sidecarModelResidency) {
		// a code of the saved rule that was taken off can be put back
		offered := sidecarModelPlacesWith(self.current().savedResidency())
		if slices.Contains(draft.places, place) != on && (!on || slices.Contains(offered, place)) {
			draft.places = sidecarWithName(draft.places, place, on)
			slices.Sort(draft.places)
		}
	})
}

func (self *SidecarModelSettingsViewController) CancelResidency() {
	self.do(func() {
		self.change(func(state *sidecarModelSettingsState) {
			state.residency = nil
		})
	})
}

func (self *SidecarModelSettingsViewController) SaveResidency() {
	self.do(func() {
		state := self.current()
		draft, saved := state.residency, state.savedResidency()
		if draft == nil || saved == nil {
			return
		}
		raw := draft.json()
		if raw == nil {
			return
		}
		if draft.equal(saved) {
			// as it is, or being saved
			if state.rules.changing == nil {
				self.change(func(state *sidecarModelSettingsState) {
					state.residency = nil
				})
			}
			return
		}
		self.set(SidecarModelActResidency, &sidecar.InferModelsChange{Residency: raw}, func(settings *sidecar.InferModelsSettings) {
			settings.Residency = raw
		}, func(state *sidecarModelSettingsState, err error) {
			if err == nil && state.residency == draft {
				state.residency = nil
			}
		})
	})
}

// -- the allowed models

// Opens the allowed models to choose from, those allowed now chosen.
func (self *SidecarModelSettingsViewController) EditAllowed() {
	self.do(func() {
		state := self.current()
		rules := state.rules.open()
		if rules == nil || state.catalog == nil || state.allow != nil {
			return
		}
		chosen := map[string]bool{}
		for _, entry := range state.catalog.entries {
			if sidecarModelAllowed(entry, rules.Allow) {
				chosen[entry.Name] = true
			}
		}
		self.setAllow(&sidecarModelAllow{chosen: chosen, rowLimit: self.settings.PageRowCount})
	})
}

func (self *SidecarModelSettingsViewController) CancelAllowed() {
	self.do(func() {
		self.change(func(state *sidecarModelSettingsState) {
			state.allow = nil
		})
	})
}

// Changes the models being chosen; nothing while they are not.
func (self *SidecarModelSettingsViewController) editAllow(change func(state *sidecarModelSettingsState, allow *sidecarModelAllow)) {
	self.do(func() {
		state := self.current()
		if state.allow == nil || state.allow.saving {
			return
		}
		next := *state.allow
		change(state, &next)
		self.setAllow(&next)
	})
}

// Allows a model by its name at every effort, or does not.
func (self *SidecarModelSettingsViewController) SetAllowed(name string, allowed bool) {
	self.editAllow(func(state *sidecarModelSettingsState, allow *sidecarModelAllow) {
		entry := state.entry(name)
		if entry == nil {
			return
		}
		allow.chosen = maps.Clone(allow.chosen)
		if allowed {
			allow.chosen[entry.Name] = true
		} else {
			delete(allow.chosen, entry.Name)
		}
	})
}

// Lists the models with every word of the query in their names or companies.
func (self *SidecarModelSettingsViewController) SetAllowedQuery(query string) {
	self.editAllow(func(state *sidecarModelSettingsState, allow *sidecarModelAllow) {
		text := []rune(query)
		allow.query = string(text[:min(len(text), self.settings.QueryMaxCharCount)])
		allow.rowLimit = self.settings.PageRowCount
	})
}

// Shows more models to choose: the app is near the end of those it has.
func (self *SidecarModelSettingsViewController) LoadMoreAllowed() {
	self.editAllow(func(state *sidecarModelSettingsState, allow *sidecarModelAllow) {
		if allow.rowLimit < allow.total {
			allow.rowLimit += self.settings.PageRowCount
		}
	})
}

// Makes the rows of the models being chosen again.
func (self *SidecarModelSettingsViewController) showAllow() {
	if allow := self.current().allow; allow != nil {
		next := *allow
		self.setAllow(&next)
	}
}

func (self *SidecarModelSettingsViewController) setAllow(allow *sidecarModelAllow) {
	catalog := self.current().catalog
	held := map[string]*SidecarModelAllowRow{}
	for _, row := range allow.rows {
		held[row.Key] = row
	}
	allow.rows, allow.total = nil, 0
	for _, entry := range catalog.entries {
		if !sidecarModelMatches(&sidecar.InferPickerRow{Id: entry.Name, Name: entry.Name, Worker: entry}, allow.query) {
			continue
		}
		allow.total += 1
		if allow.rowLimit < allow.total {
			continue
		}
		name := sidecarModelShownName(entry, "")
		row := &SidecarModelAllowRow{
			Key: entry.Name, Name: name, FullNames: sidecarModelFullNames(name, entry.Name), Provider: entry.Provider, ProviderName: sidecarShownText(sidecarModelProviderNameOf(entry.Provider)),
			Label: string(entry.Label), TierId: sidecarModelTierIdOf(entry.Tier), Local: entry.Kind == sidecar.InferCatalogKindLocal, Allowed: allow.chosen[entry.Name], NameCount: len(sidecarModelNames(entry)),
		}
		if before := held[row.Key]; before != nil {
			row.Version = before.Version
			if reflect.DeepEqual(row, before) {
				row = before
			}
		}
		if row != held[row.Key] {
			self.rowVersion += 1
			row.Version = self.rowVersion
		}
		allow.rows = append(allow.rows, row)
	}
	allow.nameCount = len(sidecarModelAllowOf(catalog.entries, allow.chosen))
	self.change(func(state *sidecarModelSettingsState) {
		state.allow = allow
	})
}

// Allows only the models chosen. More names than the settings take are not
// sent, which the snapshot says before: the core would refuse them all and keep
// the old list.
func (self *SidecarModelSettingsViewController) SaveAllowed() {
	self.do(func() {
		state := self.current()
		if state.allow == nil || state.catalog == nil || state.rules.open() == nil || state.allow.saving || self.settings.AllowMaxCount < state.allow.nameCount {
			return
		}
		self.saveAllow(sidecarModelAllowOf(state.catalog.entries, state.allow.chosen))
	})
}

// Allows every model, those that are listed later included.
func (self *SidecarModelSettingsViewController) AllowEvery() {
	self.do(func() {
		state := self.current()
		rules := state.rules.open()
		if rules == nil || state.allow == nil && sidecarModelAllowsEvery(rules.Allow) || state.allow != nil && state.allow.saving {
			return
		}
		self.saveAllow([]string{"*"})
	})
}

func (self *SidecarModelSettingsViewController) saveAllow(names []string) {
	setSaving := func(state *sidecarModelSettingsState, saving bool) {
		if state.allow != nil {
			allow := *state.allow
			allow.saving = saving
			state.allow = &allow
		}
	}
	self.change(func(state *sidecarModelSettingsState) {
		setSaving(state, true)
	})
	self.set(SidecarModelActAllow, &sidecar.InferModelsChange{Allow: &names}, func(settings *sidecar.InferModelsSettings) {
		settings.Allow = names
	}, func(state *sidecarModelSettingsState, err error) {
		if err != nil {
			// the models chosen stay, to try again
			setSaving(state, false)
		} else if state.allow != nil && state.allow.saving {
			state.allow = nil
		}
	})
}

func sidecarModelAllowsEvery(allow []string) bool {
	return allow == nil || slices.Contains(allow, "*")
}

// -- Reset to recommended

// Opens Reset: the pick it makes for each type, for ConfirmReset.
func (self *SidecarModelSettingsViewController) OpenReset() {
	self.do(func() {
		if self.current().rules.open() == nil {
			return
		}
		self.change(func(state *sidecarModelSettingsState) {
			state.resetOpen, state.reset, state.resetChanged = true, nil, false
			state.resetRead = sidecarRead{}
			state.clearError()
		})
		self.readReset(true)
	})
}

func (self *SidecarModelSettingsViewController) CancelReset() {
	self.do(func() {
		self.resetReads.asks.drop()
		self.change(func(state *sidecarModelSettingsState) {
			state.closeReset()
		})
	})
}

func (self *sidecarModelSettingsState) closeReset() {
	self.resetOpen, self.reset, self.resetChanged = false, nil, false
	self.resetRead = sidecarRead{}
}

func (self *SidecarModelSettingsViewController) readReset(asked bool) {
	self.change(func(state *sidecarModelSettingsState) {
		state.resetRead.begin(asked)
	})
	sidecarViewAsk(self.sidecarView, &self.resetReads.asks, func(ctx context.Context) (*sidecarModelReset, error) {
		return sidecarModelResetOf(ctx, self.source)
	}, func(reset *sidecarModelReset, err error) {
		self.change(func(state *sidecarModelSettingsState) {
			if err != nil {
				state.resetRead.fail(err, time.Time{})
				return
			}
			state.resetRead.answer(false)
			state.reset = reset
		})
	})
}

var errSidecarModelResetChanged = errors.New("models: the recommendations changed since they were shown")

// Reads what is recommended for every type, one after another. A type with
// nothing recommended loses its pick.
func sidecarModelResetOf(ctx context.Context, source sidecarModelSettingsSource) (*sidecarModelReset, error) {
	reset := &sidecarModelReset{picks: map[string]string{}}
	parts := []any{"reset"}
	for _, task := range sidecarModelTasks() {
		listing, err := source.models(ctx, task)
		if err != nil {
			return nil, err
		}
		if listing == nil {
			return nil, errSidecarModelListing
		}
		if err := sidecarCheckModelPicker(listing.Picker, task); err != nil {
			return nil, err
		}
		row := &SidecarModelResetRow{Task: task, Disclosures: NewStringList()}
		reset.picks[task] = ""
		if ids := listing.Picker.Recommendations; 0 < len(ids) {
			entry := listing.Picker.Entry(ids[0])
			if pair, ok := sidecar.ParsePickerCombination(entry.Id); entry.WholeTask || !ok || pair.Mentor != "" && task == SidecarModelTaskChat {
				return nil, errSidecarModelsRequest
			}
			reset.picks[task] = entry.Id
			row.Key, row.Name = entry.Id, sidecarModelRowName(entry)
			row.Price, row.Privacy, row.Local, row.Free = sidecarShownText(entry.Price), sidecarShownText(entry.Privacy), entry.Local, entry.Free
			row.TierId = sidecarModelTierIdOf(entry.Tier)
			for _, member := range []*sidecar.InferModelsEntry{entry.Worker, entry.Mentor} {
				if member != nil && member.DisclosureLine != "" {
					row.Disclosures.Add(sidecarShownText(member.DisclosureLine))
				}
			}
			parts = append(parts, task, sidecarModelRevision(entry))
		}
		reset.rows = append(reset.rows, row)
	}
	reset.revision = sidecarDigestOf(parts...)
	return reset, nil
}

// Makes the picks that were shown (SidecarModelResetReview.Revision). They are
// read once more first: when one changed, nothing is saved and the review shows
// what they are now.
func (self *SidecarModelSettingsViewController) ConfirmReset(revision string) {
	self.do(func() {
		state := self.current()
		if state.reset == nil || state.reset.revision != revision || state.resetting || state.rules.open() == nil {
			return
		}
		self.change(func(state *sidecarModelSettingsState) {
			state.resetting = true
			state.clearError()
		})
		sidecarViewSend(self.sidecarView, &self.rules.sends, func(ctx context.Context) (*sidecarModelReset, error) {
			reset, err := sidecarModelResetOf(ctx, self.source)
			if err != nil {
				return nil, err
			}
			if reset.revision != revision {
				return reset, errSidecarModelResetChanged
			}
			return reset, self.source.set(ctx, &sidecar.InferModelsChange{Picks: reset.picks, AcknowledgePair: true})
		}, func(reset *sidecarModelReset, err error) {
			self.change(func(state *sidecarModelSettingsState) {
				state.resetting = false
				switch {
				case errors.Is(err, errSidecarModelResetChanged):
					if state.resetOpen {
						state.reset, state.resetChanged = reset, true
					}
				case err != nil:
					state.errorAct, state.errorId = SidecarModelActReset, sidecarModelErrorOf(err)
				default:
					if state.rules.settings != nil {
						settings := *state.rules.settings
						settings.Picks = reset.picks
						state.rules.settings = &settings
					}
					state.closeReset()
				}
			})
		})
	})
}

// -- how calls leave (T24)

// Opens how the calls of a provider's models leave, "" for every provider. away
// is the way a run just found that it could not take, as the run names it, ""
// for none: it is marked and is not offered, and nothing is chosen for the
// person.
func (self *SidecarModelSettingsViewController) OpenExits(provider string, away string) {
	self.do(func() {
		self.change(func(state *sidecarModelSettingsState) {
			state.exitsOpen, state.exitsProvider, state.exitsAway = true, provider, away
			state.clearError()
			if state.exitsRead.failed {
				state.exitsRead = sidecarRead{}
			}
		})
		self.exitsReader.ask(false)
	})
}

func (self *SidecarModelSettingsViewController) CloseExits() {
	self.do(func() {
		self.exitsReader.asks.drop()
		self.change(func(state *sidecarModelSettingsState) {
			state.closeExits()
		})
	})
}

func (self *sidecarModelSettingsState) closeExits() {
	self.exitsOpen, self.exitsProvider, self.exitsAway = false, "", ""
}

// Whether a listed way can be chosen: offered with no reason against it, known
// to this version, and not the one a run found away.
func (self *sidecarModelSettingsState) exitOpen(choice sidecar.ModelEgressChoice) bool {
	kind, _ := sidecarModelExitOf(string(choice.Egress))
	return choice.RefusedBy == "" && choice.Refusal == "" && kind != SidecarModelExitUnknown && string(choice.Egress) != self.exitsAway &&
		sidecarModelExitListed(self.exitsProvider, kind)
}

// Whether a way is one of a provider's: a Google AI plan calls from the machine
// it runs on, this device or an enclave, and a provider key from no enclave.
func sidecarModelExitListed(provider string, kind string) bool {
	if sidecar.ProviderKeySlug(provider) {
		return kind != SidecarModelExitEnclave
	}
	return provider != sidecarModelGooglePlan || kind == SidecarModelExitDevice || kind == SidecarModelExitEnclave
}

// Chooses how the calls leave, by a SidecarModelExitRow.Key of the open page.
func (self *SidecarModelSettingsViewController) ChooseExit(key string) {
	self.do(func() {
		state := self.current()
		if !state.exitsOpen || state.rules.open() == nil || state.exitsRead.hidden != "" {
			return
		}
		index := slices.IndexFunc(state.exits, func(choice sidecar.ModelEgressChoice) bool {
			return string(choice.Egress) == key
		})
		if index < 0 || !state.exitOpen(state.exits[index]) {
			return
		}
		name := state.exitsProvider
		if name == "" {
			name = sidecarModelEveryProvider
		}
		egress := state.exits[index].Egress
		if state.rules.now().Egress[name] == egress {
			self.change(func(state *sidecarModelSettingsState) {
				state.closeExits()
			})
			return
		}
		provider := state.exitsProvider
		change := &sidecar.InferModelsChange{Egress: &sidecar.InferModelEgressChange{Provider: name, Choice: egress}}
		self.set(SidecarModelActExit, change, func(settings *sidecar.InferModelsSettings) {
			egresses := map[string]sidecar.ModelEgress{}
			maps.Copy(egresses, settings.Egress)
			egresses[name] = egress
			settings.Egress = egresses
		}, func(state *sidecarModelSettingsState, err error) {
			if err == nil && state.exitsProvider == provider {
				state.closeExits()
			}
		})
	})
}
