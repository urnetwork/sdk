//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_picker_view_controller.go -- the model picker (DESIGN-UI T4,
// T47, T48, and the quick sheet of T1): the rows of a task type with their tags,
// Show all and search, the pick with what it discloses first, one combination
// beside the reference and the device's own model, and the files of the models
// on this device.
//
// It picks for the person, for one program's entry agent, or chooses one model
// for a caller and changes nothing (SidecarModelUse*).
//
// The list of the task type shown is read first and alone, so its rows are there
// after one read. The others are read when they are chosen, or for a combination
// that is open, one after another. A download's news changes its one row and
// reads nothing.

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

type SidecarModelPickerViewListener interface {
	// The snapshot changed. Called on a Go thread.
	ModelPickerViewChanged()
}

// What is picked (OpenModelPickerViewController's use). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// the person's model for a type of task, for their next runs
	SidecarModelUsePersonal = "personal"
	// the model of a program's entry agent
	SidecarModelUseProgram = "program"
	// one model for the caller, which nothing is saved for: Chosen says which
	SidecarModelUseChoice = "choice"
)

// Why an act was not done (SidecarModelPickerSnapshot.ErrorId).
const (
	// and a SidecarVault* or SidecarStorage* value, while it can't be saved for that
	SidecarModelErrorFailed  = "failed"
	SidecarModelErrorOffline = "offline"
	// the row is not what was shown: it shows what it is now
	SidecarModelErrorChanged = "changed"
	// the models, their rules or this device don't allow it
	SidecarModelErrorRefused = "refused"
)

// The acts an error is of (SidecarModelPickerSnapshot.ErrorAct).
const (
	SidecarModelActPick      = "pick"
	SidecarModelActSeller    = "seller"
	SidecarModelActAlternate = "alternate"
	SidecarModelActDownload  = "download"
	SidecarModelActRemove    = "remove"
)

// The tunables of the model picker.
type sidecarModelPickerSettings struct {
	view *sidecarViewSettings
	// The rows shown at first, and more at each LoadOlder: more than a tall
	// screen, and few enough to cross a binding at once.
	PageRowCount int
	// The longest search. More than a model's name, and a bound on a paste.
	QueryMaxCharCount int
}

func defaultSidecarModelPickerSettings() *sidecarModelPickerSettings {
	return &sidecarModelPickerSettings{
		view:              defaultSidecarViewSettings(),
		PageRowCount:      100,
		QueryMaxCharCount: 128,
	}
}

// Where the picker reads and acts.
type sidecarModelPickerSource interface {
	sidecarViewMember
	// Every model for a task type, those that can't run with their reason.
	models(ctx context.Context, task string) (*sidecar.InferModelsListing, error)
	settings(ctx context.Context) (*sidecar.InferModelsSettings, error)
	set(ctx context.Context, change *sidecar.InferModelsChange) error
	setProgramPick(ctx context.Context, scope *sidecarModelScope, task string, id string, acknowledged bool) error
	// The downloads now, from memory.
	pulls() []*sidecar.InferPullStatus
	// Begins or resumes a model's download, whose news listen hears.
	pull(ctx context.Context, name string) error
	remove(ctx context.Context, name string) error
	// changed is called when the settings or a model's files changed, a change
	// made here among them, and pulled at each news of a download.
	listen(changed func(), pulled func(status *sidecar.InferPullStatus)) Sub
}

// A source that keeps the type a person looked at last, for their own picker alone: what a program or a caller picks for says
// its own.
type sidecarModelTaskKeeper interface {
	lastTask() string
	keepTask(task string)
}

// One task type's models. Immutable, as the answer it holds.
type sidecarModelList struct {
	read   sidecarRead
	picker *sidecar.InferPicker
	search []sidecar.InferModelsSearchEntry
	// the privacy tiers that are off
	tiersOffCount int
	// where its tags come from
	sources []*SidecarModelTagSource
	// nil for a person who has a model
	noModel *SidecarNoModel
}

// The row a pick waits for the person's yes to.
type sidecarModelConfirm struct {
	task     string
	id       string
	revision string
	// the row changed while they read it, so it shows again
	changed bool
}

type sidecarModelPickerState struct {
	scope sidecarModelScope

	task    string
	showAll bool
	query   string
	// each type's models, by its id
	lists map[string]*sidecarModelList
	// the rows shown: the first rowLimit that match
	rowLimit    int
	window      sidecarWindow[SidecarModelRow]
	recommended []*SidecarModelRow
	hiddenCount int

	rules sidecarModelRules
	pulls map[string]*sidecar.InferPullStatus

	// the row whose tag says its one line, and the combination that is open
	detail string
	open   string

	confirm *sidecarModelConfirm
	// the pick that is being saved, shown as picked meanwhile
	savingTask string
	savingId   string
	// done with, for a program or a caller
	saved  bool
	chosen string

	// the models whose files are being removed
	removing map[string]bool

	errorAct string
	errorId  string
}

// The model picker of the signed-in shell. It is safe for concurrent use.
type SidecarModelPickerViewController struct {
	*sidecarView[sidecarModelPickerState]

	settings *sidecarModelPickerSettings
	source   sidecarModelPickerSource

	rules     *sidecarModelRulesEditor[sidecarModelPickerState]
	listReads map[string]*sidecarModelReads
	files     sidecarViewSends
	// the next moment that a session's row changes by its age alone
	ageAsks    sidecarViewAsks
	rowVersion int64
}

// Opens the picker. use is a SidecarModelUse* value, and task the type it opens
// on, "" for Chat. For a program, program_id and program_version are the version
// that is edited and pick is the model its entry agent has; "" for the others.
func (self *Sidecar) OpenModelPickerViewController(api *Api, use string, task string, programId string, programVersion string, pick string) *SidecarModelPickerViewController {
	programId = idTextOf(programId)
	scope := &sidecarModelScope{use: use, programId: programId, programVersion: programVersion, task: task, pick: pick}
	return newSidecarModelPickerViewController(self.ctx, newSidecarModelsSource(self, api), scope, defaultSidecarModelPickerSettings())
}

func newSidecarModelPickerViewController(ctx context.Context, source sidecarModelPickerSource, scope *sidecarModelScope, settings *sidecarModelPickerSettings) *SidecarModelPickerViewController {
	opened := *scope
	if opened.use != SidecarModelUseProgram && opened.use != SidecarModelUseChoice {
		opened = sidecarModelScope{use: SidecarModelUsePersonal, task: scope.task}
	}
	if keeper, ok := source.(sidecarModelTaskKeeper); ok && opened.use == SidecarModelUsePersonal && opened.task == "" {
		opened.task = keeper.lastTask()
	}
	if !slices.Contains(sidecarModelTasks(), opened.task) {
		opened.task = SidecarModelTaskChat
	}
	self := &SidecarModelPickerViewController{settings: settings, source: source, listReads: map[string]*sidecarModelReads{}}
	lists := map[string]*sidecarModelList{}
	for _, task := range sidecarModelTasks() {
		self.listReads[task] = &sidecarModelReads{}
		lists[task] = &sidecarModelList{}
	}
	self.sidecarView = newSidecarView(ctx, settings.view, sidecarModelPickerState{
		scope: opened, task: opened.task, rowLimit: settings.PageRowCount, lists: lists,
	}, sidecarViewHooks[sidecarModelPickerState]{
		member: source,
		left: func(state *sidecarModelPickerState) {
			list := &sidecarModelList{}
			list.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.setList(state.task, list)
		},
		start: self.start,
	})
	self.rules = &sidecarModelRulesEditor[sidecarModelPickerState]{
		view: self.sidecarView, source: source, shown: self.show,
		rulesOf: func(state *sidecarModelPickerState) *sidecarModelRules { return &state.rules },
	}
	return self
}

func (self *SidecarModelPickerViewController) AddListener(listener SidecarModelPickerViewListener) Sub {
	return self.listen(listener.ModelPickerViewChanged)
}

// Replaces one type's models: the map is shared with the states before.
func (self *sidecarModelPickerState) setList(task string, list *sidecarModelList) {
	self.lists = maps.Clone(self.lists)
	self.lists[task] = list
}

// The row of a type by its key, nil for none.
func (self *sidecarModelPickerState) entry(task string, key string) *sidecar.InferPickerRow {
	if list := self.lists[task]; list != nil && list.picker != nil && key != "" {
		return list.picker.Entry(key)
	}
	return nil
}

func (self *SidecarModelPickerViewController) start() {
	self.keep(self.source.listen(func() {
		self.do(self.readAgain)
	}, func(status *sidecar.InferPullStatus) {
		self.do(func() {
			self.pulled(status)
		})
	}))
	pulls := map[string]*sidecar.InferPullStatus{}
	for _, status := range self.source.pulls() {
		pulls[status.Name] = status
	}
	self.change(func(state *sidecarModelPickerState) {
		state.pulls = pulls
	})
	self.readAgain()
}

// Reads what is shown again, and lets the other types be read when they are.
func (self *SidecarModelPickerViewController) readAgain() {
	for _, reads := range self.listReads {
		reads.stale = true
	}
	self.readList(self.current().task, false)
	self.rules.read(false)
}

// Reads one type's models. What is held of it stays meanwhile, and stays when
// the read fails.
func (self *SidecarModelPickerViewController) readList(task string, asked bool) {
	reads := self.listReads[task]
	reads.stale = false
	set := func(set func(list *sidecarModelList)) {
		self.change(func(state *sidecarModelPickerState) {
			if state.lists[task] == nil {
				return
			}
			list := *state.lists[task]
			set(&list)
			state.setList(task, &list)
		})
	}
	set(func(list *sidecarModelList) {
		list.read.begin(asked)
	})
	scope := self.current().scope
	sidecarViewAsk(self.sidecarView, &reads.asks, func(ctx context.Context) (*sidecarModelList, error) {
		listing, err := self.source.models(ctx, task)
		if err != nil {
			return nil, err
		}
		if listing == nil {
			return nil, errSidecarModelListing
		}
		if err := sidecarCheckModelPicker(listing.Picker, task); err != nil {
			return nil, err
		}
		picker := scope.picker(listing.Picker)
		return &sidecarModelList{
			picker: picker, search: listing.Search, tiersOffCount: len(listing.TiersOff), sources: sidecarModelSourcesOf(picker), noModel: sidecarNoModelOf(listing),
		}, nil
	}, func(read *sidecarModelList, err error) {
		if err != nil {
			set(func(list *sidecarModelList) {
				if list.read.fail(err, reads.answeredAt) {
					list.picker, list.search, list.tiersOffCount, list.sources, list.noModel = nil, nil, 0, nil, nil
				}
			})
		} else {
			reads.answeredAt = time.Now()
			held := self.current().lists[task]
			same := held != nil && reflect.DeepEqual(held.picker, read.picker) && reflect.DeepEqual(held.search, read.search) && reflect.DeepEqual(held.noModel, read.noModel) &&
				held.tiersOffCount == read.tiersOffCount
			set(func(list *sidecarModelList) {
				list.read.answer(len(read.picker.Rows) == 0)
				if !same {
					list.picker, list.search, list.tiersOffCount, list.sources, list.noModel = read.picker, read.search, read.tiersOffCount, read.sources, read.noModel
					list.read.updatedAtMillis = reads.answeredAt.UnixMilli()
				}
			})
		}
		self.show()
		self.readOpen()
	})
}

// Reads the types that an open combination is compared for, one after another,
// so that its page fills from the top.
func (self *SidecarModelPickerViewController) readOpen() {
	state := self.current()
	if state.open == "" {
		return
	}
	for _, task := range sidecarModelTasks() {
		if self.listReads[task].asks.asking() {
			return
		}
	}
	for _, task := range sidecarModelTasks() {
		list := state.lists[task]
		if list != nil && !list.read.failed && (list.picker == nil || self.listReads[task].stale) {
			self.readList(task, false)
			return
		}
	}
}

// A download's news. Its end changed the model's file, which the models say.
func (self *SidecarModelPickerViewController) pulled(status *sidecar.InferPullStatus) {
	self.setPull(status.Name, status)
	if status.Ended() {
		self.readAgain()
	}
}

// Sets a download's status, nil for none.
func (self *SidecarModelPickerViewController) setPull(name string, status *sidecar.InferPullStatus) {
	self.change(func(state *sidecarModelPickerState) {
		pulls := maps.Clone(state.pulls)
		if pulls == nil {
			pulls = map[string]*sidecar.InferPullStatus{}
		}
		if status == nil {
			delete(pulls, name)
		} else {
			pulls[name] = status
		}
		state.pulls = pulls
	})
	self.showFile(name)
}

// Makes again the rows of one model of this device, after news of its file. A
// download tells of it many times a second, so the other rows are not looked at.
func (self *SidecarModelPickerViewController) showFile(name string) {
	state := self.current()
	list := state.lists[state.task]
	if list == nil || list.picker == nil {
		return
	}
	now := time.Now()
	made := map[string]*SidecarModelRow{}
	remake := func(rows []*SidecarModelRow) []*SidecarModelRow {
		rows = slices.Clone(rows)
		for i, row := range rows {
			if row.OnDevice == nil {
				continue
			}
			if made[row.Key] == nil {
				entry := list.picker.Entry(row.Key)
				if entry == nil || entry.Worker == nil || entry.Worker.Name != name {
					continue
				}
				made[row.Key] = self.rowOf(state, list.picker, entry, row, now)
			}
			rows[i] = made[row.Key]
		}
		return rows
	}
	window := state.window
	window.rows = remake(window.rows)
	recommended := remake(state.recommended)
	self.change(func(state *sidecarModelPickerState) {
		state.window = window
		state.recommended = recommended
	})
}

// A row as it is now: the one before, nil for none, when nothing changed in it.
func (self *SidecarModelPickerViewController) rowOf(state *sidecarModelPickerState, picker *sidecar.InferPicker, entry *sidecar.InferPickerRow, before *SidecarModelRow, now time.Time) *SidecarModelRow {
	row := state.row(picker, entry, now)
	if before != nil {
		row.Version = before.Version
		if reflect.DeepEqual(row, before) {
			return before
		}
	}
	self.rowVersion += 1
	row.Version = self.rowVersion
	return row
}

// Makes the rows from what is held. A row that did not change stays the same
// value, so only those that did cross to the app.
func (self *SidecarModelPickerViewController) show() {
	state := self.current()
	list := state.lists[state.task]
	if list == nil {
		return
	}
	now := time.Now()
	held := map[string]*SidecarModelRow{}
	for _, rows := range [][]*SidecarModelRow{state.recommended, state.window.rows} {
		for _, row := range rows {
			held[row.Key] = row
		}
	}
	shownRow := func(entry *sidecar.InferPickerRow) *SidecarModelRow {
		row := self.rowOf(state, list.picker, entry, held[entry.Id], now)
		held[row.Key] = row
		return row
	}
	window := sidecarWindow[SidecarModelRow]{}
	recommended := []*SidecarModelRow{}
	hiddenCount := 0
	if list.picker != nil {
		entries := []*sidecar.InferPickerRow{}
		for _, entry := range list.picker.Rows {
			switch {
			case sidecarModelSession(entry) && !sidecarModelOfferListed(entry, now), !sidecarModelMatches(entry, state.query):
			case sidecarModelTierRefused(entry) && entry.Id != list.picker.Pick:
				// the line of the tiers that are off stands for it
			case state.showAll || state.shown(list.picker, entry):
				entries = append(entries, entry)
			default:
				hiddenCount += 1
			}
		}
		if slices.ContainsFunc(list.picker.Rows, func(row *sidecar.InferPickerRow) bool { return row.Tier.Valid() }) {
			// by their privacy tier, and in each as they come: an older daemon says none
			slices.SortStableFunc(entries, func(a *sidecar.InferPickerRow, b *sidecar.InferPickerRow) int {
				return cmp.Compare(sidecarModelGroupRank(a), sidecarModelGroupRank(b))
			})
		}
		if state.query == "" {
			for _, id := range list.picker.Recommendations {
				recommended = append(recommended, shownRow(list.picker.Entry(id)))
			}
		}
		for _, entry := range entries[:min(state.rowLimit, len(entries))] {
			window.rows = append(window.rows, shownRow(entry))
		}
		window.totalCount = len(entries)
		window.hasOlder = state.rowLimit < len(entries)
	}
	confirm := state.confirmNow()
	self.change(func(state *sidecarModelPickerState) {
		state.window = window
		state.recommended = recommended
		state.hiddenCount = hiddenCount
		if state.confirm != nil && confirm == nil {
			state.errorAct, state.errorId = SidecarModelActPick, SidecarModelErrorChanged
		}
		state.confirm = confirm
	})
	self.waitAge(now)
}

// Whether a row is shown without Show all. A session goes by the settings of
// now, which may refuse it before the models say so.
func (self *sidecarModelPickerState) shown(picker *sidecar.InferPicker, entry *sidecar.InferPickerRow) bool {
	return sidecarModelShown(entry, picker.Pick) && (!sidecarModelSession(entry) || self.rules.now() == nil || sidecarModelSessionAllowed(entry, self.rules.now()))
}

// The question of a pick as it stands: gone with its row, and asked again when
// what it discloses changed.
func (self *sidecarModelPickerState) confirmNow() *sidecarModelConfirm {
	if self.confirm == nil {
		return nil
	}
	entry := self.entry(self.confirm.task, self.confirm.id)
	if entry == nil || !sidecarModelPickable(entry) {
		return nil
	}
	revision := sidecarModelRevision(entry)
	if revision == self.confirm.revision {
		return self.confirm
	}
	return &sidecarModelConfirm{task: self.confirm.task, id: self.confirm.id, revision: revision, changed: true}
}

// Makes the rows again when the next session is too old to take a task, or to
// be listed.
func (self *SidecarModelPickerViewController) waitAge(now time.Time) {
	next := time.Time{}
	state := self.current()
	if list := state.lists[state.task]; list != nil && list.picker != nil {
		for _, entry := range list.picker.Rows {
			if entry.Worker == nil || entry.Worker.Attached == nil {
				continue
			}
			updated := time.UnixMilli(entry.Worker.Attached.UpdatedMs)
			for _, at := range []time.Time{updated.Add(sidecarModelOfferLifetime), updated.Add(sidecarModelOfferShown)} {
				if at.After(now) && (next.IsZero() || at.Before(next)) {
					next = at
				}
			}
		}
	}
	if next.IsZero() {
		self.ageAsks.drop()
		return
	}
	sidecarViewAsk(self.sidecarView, &self.ageAsks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, time.Until(next))
	}, func(bool, error) {
		self.show()
	})
}

// Whether a row's names or its companies hold every word of a search.
func sidecarModelMatches(entry *sidecar.InferPickerRow, query string) bool {
	if query == "" {
		return true
	}
	said := []string{entry.Name, entry.Id}
	for _, member := range []*sidecar.InferModelsEntry{entry.Worker, entry.Mentor} {
		if member != nil {
			said = append(said, member.Alias, member.Provider, sidecarModelProviderNameOf(member.Provider), sidecarModelShownName(member, ""))
		}
	}
	text := strings.ToLower(strings.Join(said, "\n"))
	for _, word := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}

// -- the page

// Reads what is shown again, for the person's Retry or pull.
func (self *SidecarModelPickerViewController) Refresh() {
	self.do(func() {
		state := self.current()
		self.readList(state.task, true)
		self.rules.read(true)
		for _, task := range sidecarModelTasks() {
			if list := state.lists[task]; task != state.task && state.open != "" && list != nil && list.read.failed {
				self.readList(task, true)
			}
		}
	})
}

// Shows another type's models (SidecarModelTask*). The person's own picker opens
// on the last one that they chose, where it is opened with no task.
func (self *SidecarModelPickerViewController) SetTask(task string) {
	self.do(func() {
		if !slices.Contains(sidecarModelTasks(), task) || self.current().task == task {
			return
		}
		if keeper, ok := self.source.(sidecarModelTaskKeeper); ok && self.current().scope.use == SidecarModelUsePersonal {
			keeper.keepTask(task)
		}
		self.change(func(state *sidecarModelPickerState) {
			state.task = task
			state.rowLimit = self.settings.PageRowCount
			state.detail, state.confirm = "", nil
			state.clearError()
		})
		self.show()
		self.readList(task, false)
	})
}

// Also lists the rows that can't be picked, each with its reason.
func (self *SidecarModelPickerViewController) SetShowAll(showAll bool) {
	self.do(func() {
		self.change(func(state *sidecarModelPickerState) {
			state.showAll = showAll
			state.rowLimit = self.settings.PageRowCount
		})
		self.show()
	})
}

// Lists the rows with every word of the query in their names or companies, ""
// for all.
func (self *SidecarModelPickerViewController) SetQuery(query string) {
	self.do(func() {
		text := []rune(query)
		self.change(func(state *sidecarModelPickerState) {
			state.query = string(text[:min(len(text), self.settings.QueryMaxCharCount)])
			state.rowLimit = self.settings.PageRowCount
		})
		self.show()
	})
}

// Shows more rows: the app is near the end of those it has.
func (self *SidecarModelPickerViewController) LoadOlder() {
	self.do(func() {
		if !self.current().window.hasOlder {
			return
		}
		self.change(func(state *sidecarModelPickerState) {
			state.rowLimit += self.settings.PageRowCount
		})
		self.show()
	})
}

// Shows the one line of a row's tag under it, or hides it.
func (self *SidecarModelPickerViewController) ToggleDetail(key string) {
	self.do(func() {
		self.change(func(state *sidecarModelPickerState) {
			if state.detail == key {
				key = ""
			}
			state.detail = key
		})
		self.show()
	})
}

// Opens a row's combination, which is compared for each type of task.
func (self *SidecarModelPickerViewController) OpenCombination(key string) {
	self.do(func() {
		if state := self.current(); state.entry(state.task, key) == nil {
			return
		}
		self.change(func(state *sidecarModelPickerState) {
			state.open = key
		})
		self.readOpen()
	})
}

func (self *SidecarModelPickerViewController) CloseCombination() {
	self.do(func() {
		self.change(func(state *sidecarModelPickerState) {
			state.open = ""
		})
	})
}

func (self *sidecarModelPickerState) clearError() {
	self.errorAct, self.errorId = "", ""
}

// Takes back what the last act said.
func (self *SidecarModelPickerViewController) ClearError() {
	self.do(func() {
		self.change(func(state *sidecarModelPickerState) {
			state.clearError()
		})
	})
}

func (self *SidecarModelPickerViewController) failed(act string, errorId string) {
	self.change(func(state *sidecarModelPickerState) {
		state.errorAct, state.errorId = act, errorId
	})
}

// -- acts

// Picks a row for the type shown, as it was shown (SidecarModelRow.Revision). A
// row whose members see the work is not picked yet: Confirm says what they are
// told, for ConfirmPick.
func (self *SidecarModelPickerViewController) Pick(key string, revision string) {
	self.do(func() {
		state := self.current()
		entry := state.entry(state.task, key)
		switch {
		case state.done():
			return
		case entry == nil || !sidecarModelPickable(entry) || sidecarModelRevision(entry) != revision:
			self.failed(SidecarModelActPick, SidecarModelErrorChanged)
			return
		case entry.Acknowledge:
			self.change(func(state *sidecarModelPickerState) {
				state.clearError()
				state.confirm = &sidecarModelConfirm{task: state.task, id: key, revision: revision}
			})
			return
		}
		self.save(state.task, entry)
	})
}

// Saves the pick whose question was shown, by its revision. One that changed
// while it was read is asked again.
func (self *SidecarModelPickerViewController) ConfirmPick(revision string) {
	self.do(func() {
		state := self.current()
		confirm := state.confirmNow()
		if state.done() || confirm == nil || confirm.revision != revision {
			self.show()
			return
		}
		self.save(confirm.task, state.entry(confirm.task, confirm.id))
	})
}

func (self *SidecarModelPickerViewController) CancelPick() {
	self.do(func() {
		self.change(func(state *sidecarModelPickerState) {
			state.confirm = nil
		})
	})
}

// Whether the picker is done with: a choice was given, or a program's saved.
func (self *sidecarModelPickerState) done() bool {
	return self.saved || self.chosen != ""
}

// Saves a pick that was confirmed where it needs it. It shows as picked at once,
// and goes back when it was not saved.
func (self *SidecarModelPickerViewController) save(task string, entry *sidecar.InferPickerRow) {
	scope := self.current().scope
	if scope.use == SidecarModelUseChoice {
		self.change(func(state *sidecarModelPickerState) {
			state.confirm, state.chosen = nil, entry.Id
			state.clearError()
		})
		self.show()
		return
	}
	self.change(func(state *sidecarModelPickerState) {
		state.confirm = nil
		state.clearError()
		state.savingTask, state.savingId = task, entry.Id
	})
	self.show()
	sidecarViewSend(self.sidecarView, &self.rules.sends, func(ctx context.Context) (bool, error) {
		if scope.use == SidecarModelUseProgram {
			return true, self.source.setProgramPick(ctx, &scope, task, entry.Id, entry.Acknowledge)
		}
		return true, self.source.set(ctx, &sidecar.InferModelsChange{Picks: map[string]string{task: entry.Id}, AcknowledgePair: entry.Acknowledge})
	}, func(_ bool, err error) {
		if err != nil {
			self.failed(SidecarModelActPick, sidecarModelErrorOf(err))
		}
		self.change(func(state *sidecarModelPickerState) {
			if state.savingTask == task && state.savingId == entry.Id {
				state.savingTask, state.savingId = "", ""
			}
			if err != nil {
				return
			}
			state.saved = scope.use == SidecarModelUseProgram
			if list := state.lists[task]; list != nil && list.picker != nil {
				// it is the pick until the models are read again
				picked, picker := *list, *list.picker
				picker.Pick = entry.Id
				picked.picker = &picker
				state.setList(task, &picked)
			}
		})
		self.show()
		if err != nil {
			self.readList(task, false)
		}
	})
}

// Lets a model be served by any seller that the network verified, for its lowest
// price now, or takes that back.
func (self *SidecarModelPickerViewController) SetAnySeller(key string, anySeller bool) {
	self.do(func() {
		state := self.current()
		entry := state.entry(state.task, key)
		rules := state.rules.open()
		if entry == nil || !sidecarModelSingle(entry) || rules == nil || !rules.Placement ||
			slices.Contains(rules.AnySeller, entry.Id) == anySeller {
			return
		}
		if anySeller && (!sidecarModelPickable(entry) || !entry.Worker.Signed || entry.Worker.Kind != sidecar.InferCatalogKindTee || !entry.Worker.SellerEligible) {
			self.failed(SidecarModelActSeller, SidecarModelErrorRefused)
			return
		}
		change := &sidecar.InferModelsChange{RemoveSeller: entry.Id}
		if anySeller {
			change = &sidecar.InferModelsChange{AddSeller: entry.Id}
		}
		self.set(SidecarModelActSeller, change, func(settings *sidecar.InferModelsSettings) {
			settings.AnySeller = sidecarWithName(settings.AnySeller, entry.Id, anySeller)
		})
	})
}

// Names another provider's same model that calls may go to when this one is
// busy, or takes it back. name is a SidecarModelAlternate.Key of the
// combination that is open.
func (self *SidecarModelPickerViewController) SetAlternate(name string, on bool) {
	self.do(func() {
		state := self.current()
		entry := state.entry(state.task, state.open)
		rules := state.rules.open()
		if entry == nil || rules == nil || !slices.ContainsFunc(state.alternates(entry), func(other *sidecar.InferPickerRow) bool {
			return other.Id == name
		}) {
			return
		}
		if slices.Contains(rules.Alternates[entry.Id], name) == on {
			return
		}
		names := sidecarWithName(rules.Alternates[entry.Id], name, on)
		self.set(SidecarModelActAlternate, &sidecar.InferModelsChange{Alternates: map[string][]string{entry.Id: names}}, func(settings *sidecar.InferModelsSettings) {
			alternates := map[string][]string{}
			maps.Copy(alternates, settings.Alternates)
			alternates[entry.Id] = names
			settings.Alternates = alternates
		})
	})
}

// The names with one at their end, or without it.
func sidecarWithName(names []string, name string, on bool) []string {
	with := slices.DeleteFunc(slices.Clone(names), func(other string) bool {
		return other == name
	})
	if on {
		with = append(with, name)
	}
	return with
}

// The other providers' rows of the same model under the same label, which a
// row's calls may go to.
func (self *sidecarModelPickerState) alternates(entry *sidecar.InferPickerRow) []*sidecar.InferPickerRow {
	list := self.lists[self.task]
	others := []*sidecar.InferPickerRow{}
	if self.scope.use != SidecarModelUsePersonal || list == nil || list.picker == nil || !sidecarModelSingle(entry) || entry.Worker.Family == "" {
		return others
	}
	for _, other := range list.picker.Rows {
		if sidecarModelSingle(other) && sidecarModelPickable(other) && other.Worker.Family == entry.Worker.Family &&
			other.Worker.Label == entry.Worker.Label && other.Worker.Provider != entry.Worker.Provider {
			others = append(others, other)
		}
	}
	return others
}

// Makes a change of the settings, and says so when it was not saved.
func (self *SidecarModelPickerViewController) set(act string, change *sidecar.InferModelsChange, apply func(settings *sidecar.InferModelsSettings)) {
	self.change(func(state *sidecarModelPickerState) {
		state.clearError()
	})
	self.rules.set(change, apply, func(err error) {
		if err != nil {
			self.failed(act, sidecarModelErrorOf(err))
			self.readAgain()
		}
	})
}

// Downloads a model of this device, or goes on from the part it has.
func (self *SidecarModelPickerViewController) Download(key string) {
	self.do(func() {
		state := self.current()
		entry := state.entry(state.task, key)
		if entry == nil || entry.Worker == nil || entry.Worker.Local == nil {
			return
		}
		name := entry.Worker.Name
		if held := state.pulls[name]; entry.Worker.Local.State == sidecar.InferPullFileWhole || held != nil && !held.Ended() {
			return
		}
		self.change(func(state *sidecarModelPickerState) {
			state.clearError()
		})
		self.setPull(name, &sidecar.InferPullStatus{
			Name: name, State: sidecar.InferPullRunning, Progress: &sidecar.InferPullProgress{ByteCount: entry.Worker.Local.ByteCount},
		})
		sidecarViewSend(self.sidecarView, &self.files, func(ctx context.Context) (bool, error) {
			return true, self.source.pull(ctx, name)
		}, func(_ bool, err error) {
			if err != nil {
				self.setPull(name, nil)
				self.failed(SidecarModelActDownload, sidecarModelErrorOf(err))
			}
		})
	})
}

// Removes a model's files from this device, once the person said yes: its
// download starts from the beginning after it.
func (self *SidecarModelPickerViewController) Remove(key string) {
	self.do(func() {
		state := self.current()
		entry := state.entry(state.task, key)
		if entry == nil || entry.Worker == nil || entry.Worker.Local == nil {
			return
		}
		name := entry.Worker.Name
		if held := state.pulls[name]; entry.Worker.Local.State == sidecar.InferPullFileAbsent || held != nil && !held.Ended() || state.removing[name] {
			return
		}
		self.setRemoving(name, true)
		sidecarViewSend(self.sidecarView, &self.files, func(ctx context.Context) (bool, error) {
			return true, self.source.remove(ctx, name)
		}, func(_ bool, err error) {
			self.setRemoving(name, false)
			if err != nil {
				self.failed(SidecarModelActRemove, sidecarModelErrorOf(err))
				self.readList(self.current().task, false)
				return
			}
			self.setPull(name, nil)
		})
	})
}

func (self *SidecarModelPickerViewController) setRemoving(name string, on bool) {
	self.change(func(state *sidecarModelPickerState) {
		removing := maps.Clone(state.removing)
		if removing == nil {
			removing = map[string]bool{}
		}
		if on {
			removing[name] = true
			state.clearError()
		} else {
			delete(removing, name)
		}
		state.removing = removing
	})
	self.showFile(name)
}

// What an act's error says. A rule refuses before anything changed.
func sidecarModelErrorOf(err error) string {
	if reason := sidecarSaveKeyReason(err); reason != "" {
		return reason
	}
	switch {
	case sidecarVaultWaiting(err) != "":
		return sidecarVaultWaiting(err)
	case sidecarIsOffline(err):
		return SidecarModelErrorOffline
	case errors.Is(err, sidecar.ErrInferPickRequired), errors.Is(err, sidecar.ErrModelsKeyInvalid), errors.Is(err, sidecar.ErrComputeModelRefused),
		errors.Is(err, sidecar.ErrHarnessPersonOnly), errors.Is(err, errSidecarModelsRequest):
		return SidecarModelErrorRefused
	}
	return SidecarModelErrorFailed
}
