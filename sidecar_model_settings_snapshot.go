//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_settings_snapshot.go -- what Settings > Models and its pages
// show, as the app draws it.

import (
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// What runs for a type of task (SidecarModelPickRow.Uses).
const (
	// the person's pick for the type
	SidecarModelUsesPick = "pick"
	// their default model, where the type has no pick
	SidecarModelUsesDefault = "default"
	// this device's own model, where they have no default
	SidecarModelUsesOwn = "own"
	// nothing: a run asks for a model
	SidecarModelUsesNone = "none"
)

type SidecarModelPickRow struct {
	Task string `json:"task"`
	// a SidecarModelUses* value
	Uses string `json:"uses"`
	Key  string `json:"key"`
	// the model, and a pair's second in its role
	Worker string `json:"worker"`
	Mentor string `json:"mentor"`
	Role   string `json:"role"`
	Local  bool   `json:"local"`
	// a SidecarModelTier* value, a pair's the lower of its two, "" where nothing
	// says one
	TierId string `json:"tier_id"`
	// it can't run now, so the type needs another
	Unavailable bool `json:"unavailable"`
}

type SidecarModelPickRowList struct {
	exportedList[*SidecarModelPickRow]
}

func NewSidecarModelPickRowList() *SidecarModelPickRowList {
	return &SidecarModelPickRowList{exportedList: *newExportedList[*SidecarModelPickRow]()}
}

// What runs without a pick.
type SidecarModelDefault struct {
	// a SidecarModelUses* value other than pick
	Uses  string `json:"uses"`
	Key   string `json:"key"`
	Name  string `json:"name"`
	Local bool   `json:"local"`
	// as SidecarModelPickRow's
	TierId string `json:"tier_id"`
	Effort string `json:"effort"`
	// the efforts to choose from, none where it has one
	Efforts     *StringList `json:"efforts"`
	Unavailable bool        `json:"unavailable"`
}

// Where models may run.
type SidecarModelResidency struct {
	// a SidecarModelResidency* value
	Rule   string      `json:"rule"`
	Places *StringList `json:"places"`
}

func newSidecarModelResidency(residency *sidecarModelResidency) *SidecarModelResidency {
	view := &SidecarModelResidency{Rule: residency.rule, Places: NewStringList()}
	if residency.placed() {
		view.Places.addAll(residency.places...)
	}
	return view
}

// How the calls of a provider's models leave.
type SidecarModelExit struct {
	// "" for every provider together
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	// every model of it is the person's own plan's
	Plan bool `json:"plan"`
	// it is a provider key of the person's, which Provider names
	OwnKey bool `json:"own_key"`
	// every model of it is in a TEE: URnetwork's broker calls it, and it never
	// sees the person's address
	Tee bool   `json:"tee"`
	Key string `json:"key"`
	// a SidecarModelExit* value, and the country or the name after it
	Kind   string `json:"kind"`
	Target string `json:"target"`
	// the person chose it for this provider. Else it goes by the choice for
	// every provider, or by what a call does without one
	Own bool `json:"own"`
}

type SidecarModelExitList struct {
	exportedList[*SidecarModelExit]
}

func NewSidecarModelExitList() *SidecarModelExitList {
	return &SidecarModelExitList{exportedList: *newExportedList[*SidecarModelExit]()}
}

// A way the calls can leave, on the page that chooses it.
type SidecarModelExitRow struct {
	Key    string `json:"key"`
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Chosen bool   `json:"chosen"`
	// a run just found it away
	Away      bool `json:"away"`
	CanChoose bool `json:"can_choose"`
	// why not: page, policy or egress_mode, "" when it can or for another
	// reason, which Refusal says in the core's words
	RefusedBy string `json:"refused_by"`
	Refusal   string `json:"refusal"`
}

type SidecarModelExitRowList struct {
	exportedList[*SidecarModelExitRow]
}

func NewSidecarModelExitRowList() *SidecarModelExitRowList {
	return &SidecarModelExitRowList{exportedList: *newExportedList[*SidecarModelExitRow]()}
}

// The page that chooses how calls leave (T24).
type SidecarModelExitsPage struct {
	Read *SidecarReadState `json:"read"`
	// the provider it is open for, as it is now
	Now  *SidecarModelExit        `json:"now"`
	Rows *SidecarModelExitRowList `json:"rows"`
}

// A model on the page of the allowed ones. Immutable.
type SidecarModelAllowRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	Name    string `json:"name"`
	// as SidecarModelRow's
	FullNames    *StringList `json:"full_names"`
	Provider     string      `json:"provider"`
	ProviderName string      `json:"provider_name"`
	Label        string      `json:"label"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId  string `json:"tier_id"`
	Local   bool   `json:"local"`
	Allowed bool   `json:"allowed"`
	// how many names of the limit it takes: one for each effort
	NameCount int `json:"name_count"`
}

func (self *SidecarModelAllowRow) rowKey() string {
	return self.Key
}

func (self *SidecarModelAllowRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarModelAllowRowList struct {
	exportedList[*SidecarModelAllowRow]
}

func NewSidecarModelAllowRowList() *SidecarModelAllowRowList {
	return &SidecarModelAllowRowList{exportedList: *newExportedList[*SidecarModelAllowRow]()}
}

// The page that chooses the allowed models.
type SidecarModelAllowPage struct {
	Query string                    `json:"query"`
	List  *SidecarListWindow        `json:"list"`
	Rows  *SidecarModelAllowRowList `json:"rows"`
	// the models chosen, and the names they take of the most there may be. Over
	// it nothing is saved
	AllowedCount int  `json:"allowed_count"`
	NameCount    int  `json:"name_count"`
	NameMaxCount int  `json:"name_max_count"`
	CanSave      bool `json:"can_save"`
	Saving       bool `json:"saving"`
}

// What Reset picks for a type of task, "" for no model: none is recommended.
type SidecarModelResetRow struct {
	Task    string `json:"task"`
	Key     string `json:"key"`
	Name    string `json:"name"`
	Price   string `json:"price"`
	Privacy string `json:"privacy"`
	// as SidecarModelPickRow's
	TierId string `json:"tier_id"`
	Local  bool   `json:"local"`
	Free   bool   `json:"free"`
	// the line of each company that sees the work
	Disclosures *StringList `json:"disclosures"`
}

type SidecarModelResetRowList struct {
	exportedList[*SidecarModelResetRow]
}

func NewSidecarModelResetRowList() *SidecarModelResetRowList {
	return &SidecarModelResetRowList{exportedList: *newExportedList[*SidecarModelResetRow]()}
}

// The question of Reset to recommended.
type SidecarModelResetReview struct {
	Read *SidecarReadState         `json:"read"`
	Rows *SidecarModelResetRowList `json:"rows"`
	// what the confirmation names, "" while there is nothing to confirm
	Revision string `json:"revision"`
	// the recommendations changed while they were shown, so it is asked again
	Changed bool `json:"changed"`
	Saving  bool `json:"saving"`
}

// How much of a model's input came from a cache on this device in 30 days.
type SidecarModelCacheRow struct {
	Name string `json:"name"`
	// as SidecarModelRow's
	FullNames *StringList `json:"full_names"`
	// of 10,000, rounded down
	CachedBasisPoints int64 `json:"cached_basis_points"`
}

type SidecarModelCacheRowList struct {
	exportedList[*SidecarModelCacheRow]
}

func NewSidecarModelCacheRowList() *SidecarModelCacheRowList {
	return &SidecarModelCacheRowList{exportedList: *newExportedList[*SidecarModelCacheRow]()}
}

// A choice of who web searches may go to. Immutable.
type SidecarModelSearchEngineRow struct {
	// a SidecarModelSearchEngine* value, or the name of one that a newer app chose
	Id string `json:"id"`
	// the company's own name, "" for SidecarModelSearchEngineAuto
	Name string `json:"name"`
	// the lowest price of a search in USD, an exact decimal number, "" for not known
	UsdPerSearch string `json:"usd_per_search"`
	// its privacy tier, a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
	// why it can't be chosen, a SidecarModelSearchEngineTeamOff, NotOffered or TierOff; "" where it can
	StateId string `json:"state_id"`
}

type SidecarModelSearchEngineRowList struct {
	exportedList[*SidecarModelSearchEngineRow]
}

func NewSidecarModelSearchEngineRowList() *SidecarModelSearchEngineRowList {
	return &SidecarModelSearchEngineRowList{exportedList: *newExportedList[*SidecarModelSearchEngineRow]()}
}

// What the models settings show. Immutable.
type SidecarModelSettingsSnapshot struct {
	Version int64 `json:"version"`
	// the settings, and the models they name
	Read       *SidecarReadState `json:"read"`
	ModelsRead *SidecarReadState `json:"models_read"`
	// the settings can be changed
	CanChange bool `json:"can_change"`
	// they do not read, so no model may run, and why in the core's words
	Unreadable       bool   `json:"unreadable"`
	UnreadableReason string `json:"unreadable_reason"`

	// one for each type of task, in the order shown
	Picks        *SidecarModelPickRowList `json:"picks"`
	DefaultModel *SidecarModelDefault     `json:"default_model"`

	// how many privacy tiers are off, by the person or the network, beside the row
	// that opens their page
	TiersOffCount int `json:"tiers_off_count"`

	// the team keeps its work to models in a TEE or on a device
	TeamTeeOnly bool `json:"team_tee_only"`

	// the longer cache can be chosen, a SidecarModelCache* value, and what it
	// does in the core's words
	CanSetCache bool                      `json:"can_set_cache"`
	CacheLonger string                    `json:"cache_longer"`
	CacheLine   string                    `json:"cache_line"`
	CacheRows   *SidecarModelCacheRowList `json:"cache_rows"`

	// who web searches may go to, and the choices, none where there is nothing to
	// choose: then no row
	SearchEngine  string                           `json:"search_engine"`
	SearchEngines *SidecarModelSearchEngineRowList `json:"search_engines"`

	// every model is allowed, or how many are and who made the rule
	AllowsEvery  bool `json:"allows_every"`
	AllowedCount int  `json:"allowed_count"`
	ModelCount   int  `json:"model_count"`
	// the page of the allowed models, nil while it is closed
	Allow *SidecarModelAllowPage `json:"allow"`

	// where models may run: as it is chosen on the page and as it is saved, nil
	// before it was read or where this device can't change it
	Residency      *SidecarModelResidency `json:"residency"`
	ResidencySaved *SidecarModelResidency `json:"residency_saved"`
	// the choice is not saved, and can be
	ResidencyChanged bool `json:"residency_changed"`
	CanSaveResidency bool `json:"can_save_residency"`
	// every place to choose from, empty while there is no Residency: EU/EEA, then
	// the countries by their two letters, which an app names and searches in the
	// person's language. Last a code that the rule already has and that is no
	// country of today ("SU"), to be seen and taken off: an app shows the code
	// where it has no name for it.
	Places *StringList `json:"places"`
	// the team's own rule, which holds beside the person's, nil for none
	TeamResidency *SidecarModelResidency `json:"team_residency"`
	// what any rule but anywhere turns off: the providers whose machines no
	// company is named to hold, and those without a TEE
	UnnamedHolders *StringList `json:"unnamed_holders"`
	NoTeeProviders *StringList `json:"no_tee_providers"`

	// how calls leave: for every provider first, then for each one
	Exits     *SidecarModelExitList  `json:"exits"`
	ExitsPage *SidecarModelExitsPage `json:"exits_page"`

	// the question of Reset, nil while it is not asked
	Reset *SidecarModelResetReview `json:"reset"`

	// the last act that was not done, and a SidecarModelError* value
	ErrorAct string `json:"error_act"`
	ErrorId  string `json:"error_id"`
}

func (self *SidecarModelSettingsViewController) GetSnapshot() *SidecarModelSettingsSnapshot {
	return self.GetSnapshotSince(0)
}

// What the settings show now, the models of the allowed ones' page as what
// changed since the version the app holds, 0 for none.
func (self *SidecarModelSettingsViewController) GetSnapshotSince(heldVersion int64) *SidecarModelSettingsSnapshot {
	now, version, held := self.since(heldVersion)
	return now.snapshot(version, held, self.settings.AllowMaxCount)
}

func (self *sidecarModelSettingsState) snapshot(version int64, held *sidecarModelSettingsState, allowMaxCount int) *SidecarModelSettingsSnapshot {
	snapshot := &SidecarModelSettingsSnapshot{
		Version: version, Read: self.rules.read.snapshot(), ModelsRead: self.catalogRead.snapshot(), Picks: NewSidecarModelPickRowList(),
		CacheRows: NewSidecarModelCacheRowList(), SearchEngines: NewSidecarModelSearchEngineRowList(), Places: NewStringList(), UnnamedHolders: NewStringList(), NoTeeProviders: NewStringList(), Exits: NewSidecarModelExitList(),
		ErrorAct: self.errorAct, ErrorId: self.errorId,
	}
	rules := self.rules.now()
	if rules == nil {
		return snapshot
	}
	snapshot.CanChange = !rules.Unreadable
	snapshot.Unreadable, snapshot.UnreadableReason = rules.Unreadable, sidecarShownText(rules.Reason)
	snapshot.TiersOffCount = len(sidecarModelTiersOffOf(rules))
	snapshot.TeamTeeOnly = rules.McpReadRule == sidecar.ComputeModelRuleFloor
	if sidecarModelCacheOpen(rules) {
		snapshot.CanSetCache, snapshot.CacheLonger, snapshot.CacheLine = true, rules.CacheLonger, sidecarShownText(rules.CacheLongerLine)
	}
	if engines := self.searchEngines(rules); 0 < len(engines) {
		snapshot.SearchEngine = rules.SearchEngine
		snapshot.SearchEngines.addAll(engines...)
	}
	for _, task := range sidecarModelTasks() {
		snapshot.Picks.Add(self.pickRow(rules, task))
	}
	snapshot.DefaultModel = self.defaultRow(rules)
	snapshot.AllowsEvery = sidecarModelAllowsEvery(rules.Allow)
	self.showResidency(rules, snapshot)
	self.showCatalog(rules, snapshot)
	if allow := self.allow; allow != nil {
		page := &SidecarModelAllowPage{
			Query: allow.query, Rows: NewSidecarModelAllowRowList(), AllowedCount: len(allow.chosen), NameCount: allow.nameCount, NameMaxCount: allowMaxCount,
			CanSave: allow.nameCount <= allowMaxCount && !allow.saving && !rules.Unreadable, Saving: allow.saving,
		}
		var heldWindow *sidecarWindow[SidecarModelAllowRow]
		if held != nil && held.allow != nil {
			heldWindow = held.allow.window()
		}
		page.List = sidecarListWindowOf(allow.window(), heldWindow, page.Rows.Add)
		snapshot.Allow = page
	}
	if self.exitsOpen {
		snapshot.ExitsPage = self.exitsPage(rules)
	}
	if self.resetOpen {
		review := &SidecarModelResetReview{Read: self.resetRead.snapshot(), Rows: NewSidecarModelResetRowList(), Changed: self.resetChanged, Saving: self.resetting}
		if self.reset != nil {
			review.Rows.addAll(self.reset.rows...)
			review.Revision = self.reset.revision
		}
		snapshot.Reset = review
	}
	return snapshot
}

func (self *sidecarModelAllow) window() *sidecarWindow[SidecarModelAllowRow] {
	return &sidecarWindow[SidecarModelAllowRow]{rows: self.rows, hasOlder: len(self.rows) < self.total, totalCount: self.total}
}

// Whether a model by its name can't run now, as far as the catalog says.
func (self *sidecarModelSettingsState) gone(name string) bool {
	if self.catalog == nil || name == "" {
		return false
	}
	entry := self.entry(name)
	return entry == nil || entry.Unavailable != ""
}

func (self *sidecarModelSettingsState) local(name string) bool {
	entry := self.entry(name)
	return entry != nil && entry.Kind == sidecar.InferCatalogKindLocal
}

// The privacy tier of a model by its name, "" where the catalog says none.
func (self *sidecarModelSettingsState) tierId(name string) string {
	if entry := self.entry(name); entry != nil {
		return sidecarModelTierIdOf(entry.Tier)
	}
	return ""
}

// The model that runs where a type has no pick.
func (self *sidecarModelSettingsState) fallback(rules *sidecar.InferModelsSettings) (uses string, name string) {
	switch {
	case rules.Default != "":
		return SidecarModelUsesDefault, rules.Default
	case self.catalog != nil && self.catalog.own != "":
		return SidecarModelUsesOwn, self.catalog.own
	}
	return SidecarModelUsesNone, ""
}

func (self *sidecarModelSettingsState) pickRow(rules *sidecar.InferModelsSettings, task string) *SidecarModelPickRow {
	row := &SidecarModelPickRow{Task: task, Uses: SidecarModelUsesPick, Key: rules.Picks[task]}
	if row.Key == "" {
		uses, name := self.fallback(rules)
		row.Uses, row.Key, row.Worker = uses, name, self.shownName(name)
		row.Local, row.Unavailable, row.TierId = self.local(name), self.gone(name), self.tierId(name)
		return row
	}
	// a managed plan's task is a model on a machine, and is not in a pair
	name, _, _ := strings.Cut(row.Key, "@")
	pair, ok := sidecar.ParsePickerCombination(name)
	if !ok {
		row.Worker, row.Unavailable = sidecarModelShownName(nil, row.Key), true
		return row
	}
	row.Worker, row.Mentor, row.Role = self.shownNameAndEffort(pair.Worker), self.shownNameAndEffort(pair.Mentor), pair.Role
	row.Local = self.local(pair.Worker) && pair.Mentor == ""
	row.Unavailable = self.gone(pair.Worker) || self.gone(pair.Mentor)
	row.TierId = self.tierId(pair.Worker)
	if pair.Mentor != "" {
		row.TierId = sidecarModelTierLower(row.TierId, self.tierId(pair.Mentor))
	}
	return row
}

func (self *sidecarModelSettingsState) shownName(name string) string {
	return sidecarModelShownName(self.entry(name), name)
}

func (self *sidecarModelSettingsState) shownNameAndEffort(name string) string {
	return sidecarModelNameAndEffort(self.entry(name), name)
}

func (self *sidecarModelSettingsState) defaultRow(rules *sidecar.InferModelsSettings) *SidecarModelDefault {
	uses, name := self.fallback(rules)
	row := &SidecarModelDefault{Uses: uses, Key: name, Name: self.shownName(name), Local: self.local(name), TierId: self.tierId(name), Unavailable: self.gone(name), Efforts: NewStringList()}
	if entry := self.entry(name); entry != nil {
		row.Key = entry.Name
		row.Effort = sidecarModelEffortOf(entry, name)
		if 1 < len(entry.Efforts) {
			for _, effort := range entry.Efforts {
				row.Efforts.Add(string(effort))
			}
		}
	}
	return row
}

func (self *sidecarModelSettingsState) showResidency(rules *sidecar.InferModelsSettings, snapshot *SidecarModelSettingsSnapshot) {
	if team, err := sidecarModelResidencyOf(rules.NetworkResidency); err == nil && team.rule != SidecarModelResidencyAnywhere {
		snapshot.TeamResidency = newSidecarModelResidency(team)
	}
	saved := self.savedResidency()
	if saved == nil {
		return
	}
	snapshot.Places.addAll(sidecarModelPlacesWith(saved, self.residency)...)
	snapshot.ResidencySaved = newSidecarModelResidency(saved)
	snapshot.Residency = snapshot.ResidencySaved
	if draft := self.residency; draft != nil {
		snapshot.Residency = newSidecarModelResidency(draft)
		snapshot.ResidencyChanged = !draft.equal(saved)
		snapshot.CanSaveResidency = snapshot.ResidencyChanged && draft.json() != nil
	}
}

func (self *sidecarModelSettingsState) showCatalog(rules *sidecar.InferModelsSettings, snapshot *SidecarModelSettingsSnapshot) {
	var entries []*sidecar.InferModelsEntry
	if self.catalog != nil {
		entries = self.catalog.entries
		for _, share := range self.catalog.shares {
			points := sidecarModelCachedBasisPoints(share)
			if 0 <= points {
				name := self.shownName(share.Model)
				snapshot.CacheRows.Add(&SidecarModelCacheRow{Name: name, FullNames: sidecarModelFullNames(name, share.Model), CachedBasisPoints: points})
			}
		}
	}
	snapshot.ModelCount = len(entries)
	unnamed, noTee := []string{}, []string{}
	add := func(names []string, entry *sidecar.InferModelsEntry) []string {
		name := sidecarShownText(sidecarModelProviderNameOf(entry.Provider))
		if name == "" || slices.Contains(names, name) {
			return names
		}
		return append(names, name)
	}
	for _, entry := range entries {
		if sidecarModelAllowed(entry, rules.Allow) {
			snapshot.AllowedCount += 1
		}
		switch {
		case entry.Kind == sidecar.InferCatalogKindLocal:
		case !sidecarModelTeeAllowed(entry):
			noTee = add(noTee, entry)
		case !strings.Contains(entry.HolderLine, "custodian: "):
			unnamed = add(unnamed, entry)
		}
	}
	snapshot.UnnamedHolders.addAll(unnamed...)
	snapshot.NoTeeProviders.addAll(noTee...)

	snapshot.Exits.Add(self.exit(rules, &sidecarModelExitProvider{}))
	for _, provider := range sidecarModelExitProvidersOf(entries) {
		snapshot.Exits.Add(self.exit(rules, provider))
	}
}

func sidecarModelCachedBasisPoints(share *sidecar.InferCacheShare) int64 {
	const most = 1<<63 - 1
	if share == nil || most < share.InputTokens || most < share.CachedTokens || most < share.CacheWriteTokens {
		return -1
	}
	return sidecarComputeFigures{
		inputTokens: int64(share.InputTokens), cachedTokens: int64(share.CachedTokens), cacheWriteTokens: int64(share.CacheWriteTokens),
	}.cachedBasisPoints()
}

func (self *sidecarModelSettingsState) exit(rules *sidecar.InferModelsSettings, provider *sidecarModelExitProvider) *SidecarModelExit {
	// a key's calls leave as a plan's do: from this device until the person says
	egress, own := sidecarModelExitFor(rules, provider.provider, provider.plan || provider.key)
	kind, target := sidecarModelExitOf(egress)
	return &SidecarModelExit{
		Provider: provider.provider, ProviderName: sidecarShownText(sidecarModelProviderNameOf(provider.provider)), Plan: provider.plan, OwnKey: provider.key, Tee: provider.tee,
		Key: egress, Kind: kind, Target: sidecarShownText(target), Own: own,
	}
}

func (self *sidecarModelSettingsState) exitsPage(rules *sidecar.InferModelsSettings) *SidecarModelExitsPage {
	page := &SidecarModelExitsPage{Read: self.exitsRead.snapshot(), Rows: NewSidecarModelExitRowList()}
	// a key's page opens it for a key that has no model that can be called
	provider := &sidecarModelExitProvider{provider: self.exitsProvider, key: sidecar.ProviderKeySlug(self.exitsProvider)}
	if self.catalog != nil {
		for _, listed := range sidecarModelExitProvidersOf(self.catalog.entries) {
			if listed.provider == self.exitsProvider {
				provider = listed
			}
		}
	}
	page.Now = self.exit(rules, provider)
	if self.exitsRead.hidden != "" {
		return page
	}
	for _, choice := range self.exits {
		key := string(choice.Egress)
		kind, target := sidecarModelExitOf(key)
		if key == "" || !sidecarModelExitListed(self.exitsProvider, kind) {
			continue
		}
		row := &SidecarModelExitRow{
			Key: key, Kind: kind, Target: sidecarShownText(target), Chosen: key == page.Now.Key, Away: key == self.exitsAway,
			CanChoose: self.exitOpen(choice) && !rules.Unreadable, Refusal: sidecarShownText(choice.Refusal),
		}
		switch choice.RefusedBy {
		case sidecar.ModelEgressRefusedPage, sidecar.ModelEgressRefusedPolicy, sidecar.ModelEgressRefusedEgressMode:
			row.RefusedBy = string(choice.RefusedBy)
		}
		page.Rows.Add(row)
	}
	return page
}
