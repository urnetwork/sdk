//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_picker_snapshot.go -- what the model picker shows, as the app
// draws it. A name, a line and a reason that the catalog or its policy wrote
// are given as they wrote them, in English, beside the ids and the figures that
// an app says in the person's language.

import (
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Why a row is recommended (SidecarModelRow.WhyId).
const (
	SidecarModelWhyBest = "best"
	// the best of those that keep the work private: this device's own model, or
	// one in verified hardware
	SidecarModelWhyPrivateDevice = "private_device"
	SidecarModelWhyPrivateTee    = "private_tee"
	SidecarModelWhyPlans         = "plans"
)

// What would let a row be picked (SidecarModelRow.Fix), "" for nothing here.
const (
	// Model providers (T60), for those who may answer
	SidecarModelFixProviders = "providers"
	// Account, Plans (A6)
	SidecarModelFixPlans = "plans"
	// the page of the provider key it is on, which Provider names
	SidecarModelFixKey = "key"
	// its file, which Download reads
	SidecarModelFixDownload = "download"
)

// What a tag says (SidecarModelTag.State).
const (
	// Text is how much finished work for the money and the time, "3.2×"
	SidecarModelTagMeasured  = "measured"
	SidecarModelTagProjected = "projected"
	// Text says why there is no figure: nothing measured, or not recommended
	SidecarModelTagStatus = "status"
	// Text says why the row can't be picked
	SidecarModelTagDisabled = "disabled"
	// there is nothing to say
	SidecarModelTagNone = "none"
)

// The file of a model of this device (SidecarModelLocal.State).
const (
	SidecarModelFileAbsent      = "absent"
	SidecarModelFilePart        = "part"
	SidecarModelFileWhole       = "whole"
	SidecarModelFileDownloading = "downloading"
	SidecarModelFileFailed      = "failed"
	SidecarModelFileRemoving    = "removing"
)

// Why this device has no model of its own to pick (SidecarModelPickerSnapshot.LocalNoneId), "" where it has one. The app
// says it where those models would stand.
const (
	// the app has no engine for a device of this kind
	SidecarModelLocalNoneUnsupported = "unsupported"
	// the engine's program isn't where the app was installed: installing the app again puts it back
	SidecarModelLocalNoneEngineMissing = "engine_missing"
	// the system can't confine the engine, so none runs
	SidecarModelLocalNoneSystem = "system"
	// what the device can run didn't read; the next read may
	SidecarModelLocalNoneUnread = "unread"
)

type SidecarModelTag struct {
	// a SidecarModelTag* value
	State string `json:"state"`
	Text  string `json:"text"`
	// the one line under the row, "" for none
	Detail string `json:"detail"`
	// the day of the measurement, "" for none
	Measured string `json:"measured"`
}

// The file and the speed of a model of this device.
type SidecarModelLocal struct {
	// a SidecarModelFile* value
	State string `json:"state"`
	// what the model takes on this device: its file, and the engine's own copy
	// of it, which is there from the first use on. While it downloads, the
	// download's size, and what is here of it
	ByteCount     int64 `json:"byte_count"`
	DoneByteCount int64 `json:"done_byte_count"`
	// -1 while the size is not known
	Percent int `json:"percent"`
	// why the last download ended: download_corrupt, download_unavailable,
	// download_absent (the network's servers don't have the file yet),
	// download_no_space, model_refused, canceled or pull_failed. A disk without
	// the room says download_no_space before any download began
	ErrorId            string `json:"error_id"`
	MinMemoryByteCount int64  `json:"min_memory_byte_count"`
	// the fastest rate the release measured, on RateDevice; 0 for none
	TokensPerSecond int64  `json:"tokens_per_second"`
	RateDevice      string `json:"rate_device"`
}

// The verified sellers that a run of one model could start at, from one read of
// the catalog. Each pair of prices is one seller's own offer, per million tokens.
type SidecarModelSellers struct {
	Count int `json:"count"`
	// the offer with the lowest input price
	FromProviderName            string `json:"from_provider_name"`
	FromInputNanoUsdPerMillion  int64  `json:"from_input_nano_usd_per_million"`
	FromOutputNanoUsdPerMillion int64  `json:"from_output_nano_usd_per_million"`
	// the offer with the highest
	ToInputNanoUsdPerMillion  int64 `json:"to_input_nano_usd_per_million"`
	ToOutputNanoUsdPerMillion int64 `json:"to_output_nano_usd_per_million"`
}

// An open session of a harness that takes a whole task.
type SidecarModelSession struct {
	// what opens its review, "" while it can't take a task
	OfferId string `json:"offer_id"`
	// a SidecarModelSession* value
	State      string `json:"state"`
	Model      string `json:"model"`
	Harness    string `json:"harness"`
	Device     string `json:"device"`
	Project    string `json:"project"`
	Effort     string `json:"effort"`
	Permission string `json:"permission"`
	Path       string `json:"path"`
}

// A model, a pair or a session of the list. Immutable.
type SidecarModelRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// what a pick names: the row as it is shown
	Revision string `json:"revision"`
	// a SidecarModelGroup* value
	Group string `json:"group"`
	Name  string `json:"name"`
	// under the title, a line each, wrapped and never cut: the catalog's name of
	// each model of the row in the order that they run, none when the title says
	// it. Privacy and the price come after them, on a line of their own
	FullNames *StringList `json:"full_names"`
	// a pair's two, and whether the second advises the first or stands in for it
	Worker string `json:"worker"`
	Mentor string `json:"mentor"`
	Role   string `json:"role"`
	// who runs it, and the label of what is known of that
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	Label        string `json:"label"`
	// a SidecarModelTier* value, a pair's the lower of its two, "" where nothing
	// says one
	TierId string `json:"tier_id"`
	// who holds the machine it runs on, as far as anyone vouches, and what is
	// true of its GPUs, "" for none
	Holder string `json:"holder"`
	// what it costs and who sees the work, in the catalog's words, and the
	// prices of a million tokens of the model, -1 for none
	Price                   string `json:"price"`
	Privacy                 string `json:"privacy"`
	InputNanoUsdPerMillion  int64  `json:"input_nano_usd_per_million"`
	OutputNanoUsdPerMillion int64  `json:"output_nano_usd_per_million"`
	Local                   bool   `json:"local"`
	Free                    bool   `json:"free"`
	Own                     bool   `json:"own"`
	// on the person's own provider key, whose slug Provider is. No signed source
	// vouches for it, and a price that is not known is -1
	OwnKey      bool `json:"own_key"`
	LabelSigned bool `json:"label_signed"`
	// a recommended row's reason, and its place among all of them, 0 for none
	WhyId   string      `json:"why_id"`
	Why     string      `json:"why"`
	Rank    int         `json:"rank"`
	Picked  bool        `json:"picked"`
	Efforts *StringList `json:"efforts"`
	// the line of each member that sees the work
	Disclosures *StringList      `json:"disclosures"`
	Tag         *SidecarModelTag `json:"tag"`
	// the tag's line is open under the row
	TagOpen bool `json:"tag_open"`
	CanPick bool `json:"can_pick"`
	// why not, "" when it can, and a SidecarModelFix* value
	Reason string `json:"reason"`
	Fix    string `json:"fix"`
	// nil for a model that is not on this device
	OnDevice *SidecarModelLocal `json:"on_device"`
	// nil for a row that is no session
	Session *SidecarModelSession `json:"session"`
	// several verified sellers serve it, and any of them may
	SellerEligible bool `json:"seller_eligible"`
	AnySeller      bool `json:"any_seller"`
	// what those sellers ask, nil while no two of them could take a run
	Sellers *SidecarModelSellers `json:"sellers"`
}

func (self *SidecarModelRow) rowKey() string {
	return self.Key
}

func (self *SidecarModelRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarModelRowList struct {
	exportedList[*SidecarModelRow]
}

func NewSidecarModelRowList() *SidecarModelRowList {
	return &SidecarModelRowList{exportedList: *newExportedList[*SidecarModelRow]()}
}

// One model of a combination, with what the person is told of it.
type SidecarModelMember struct {
	Name string `json:"name"`
	// the catalog's name whole, on a line of its own with its own Copy: what `ur
	// models set` and the gateway take. "" only for a session, which has none
	FullName     string `json:"full_name"`
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	Label        string `json:"label"`
	LabelSigned  bool   `json:"label_signed"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId     string `json:"tier_id"`
	Disclosure string `json:"disclosure"`
	// strong, weak or "", measured on a day or by default
	Harness           string `json:"harness"`
	HarnessMeasured   bool   `json:"harness_measured"`
	HarnessMeasuredOn string `json:"harness_measured_on"`
}

type SidecarModelMemberList struct {
	exportedList[*SidecarModelMember]
}

func NewSidecarModelMemberList() *SidecarModelMemberList {
	return &SidecarModelMemberList{exportedList: *newExportedList[*SidecarModelMember]()}
}

// What a pick is confirmed with: all that its members' companies are told.
type SidecarModelReview struct {
	Key string `json:"key"`
	// what the confirmation names
	Revision string `json:"revision"`
	// it changed while it was shown, so it is asked again
	Changed bool   `json:"changed"`
	Name    string `json:"name"`
	Price   string `json:"price"`
	Privacy string `json:"privacy"`
	// as SidecarModelRow's
	TierId  string                  `json:"tier_id"`
	Members *SidecarModelMemberList `json:"members"`
}

// What a type's work costs with a combination or the reference.
type SidecarModelFigures struct {
	// of its tasks, 0 to 1
	Success        float64 `json:"success"`
	NanoUsdPerTask int64   `json:"nano_usd_per_task"`
	MinutesPerTask float64 `json:"minutes_per_task"`
}

// A combination's tag for one type of task, beside the device's own model.
type SidecarModelCell struct {
	Task string `json:"task"`
	// loading, content or failed
	State string `json:"state"`
	// the combination is no choice for the type
	Absent bool `json:"absent"`
	// nil while it is read, or absent
	Tag *SidecarModelTag `json:"tag"`
	// "" when this device has no model of its own, or it is the combination
	OwnName string           `json:"own_name"`
	OwnTag  *SidecarModelTag `json:"own_tag"`
}

type SidecarModelCellList struct {
	exportedList[*SidecarModelCell]
}

func NewSidecarModelCellList() *SidecarModelCellList {
	return &SidecarModelCellList{exportedList: *newExportedList[*SidecarModelCell]()}
}

// Another provider's same model, which the calls may go to.
type SidecarModelAlternate struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// as SidecarModelRow's. The provider is the row's title: the model is the same
	FullNames    *StringList `json:"full_names"`
	ProviderName string      `json:"provider_name"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId     string `json:"tier_id"`
	Price      string `json:"price"`
	Disclosure string `json:"disclosure"`
	On         bool   `json:"on"`
}

type SidecarModelAlternateList struct {
	exportedList[*SidecarModelAlternate]
}

func NewSidecarModelAlternateList() *SidecarModelAlternateList {
	return &SidecarModelAlternateList{exportedList: *newExportedList[*SidecarModelAlternate]()}
}

// The combination that is open (T48).
type SidecarModelCombination struct {
	// the row as the list has it, for Pick
	Row     *SidecarModelRow        `json:"row"`
	Members *SidecarModelMemberList `json:"members"`
	Cells   *SidecarModelCellList   `json:"cells"`
	// for the type shown: nil without figures
	Figures    *SidecarModelFigures       `json:"figures"`
	Reference  *SidecarModelFigures       `json:"reference"`
	Source     string                     `json:"source"`
	PriceDate  string                     `json:"price_date"`
	Alternates *SidecarModelAlternateList `json:"alternates"`
}

// Where the tags come from (T47).
type SidecarModelTagSource struct {
	Source    string `json:"source"`
	PriceDate string `json:"price_date"`
	// an address of ur.io that a browser may open. Any other is shown as text
	Opens bool `json:"opens"`
}

type SidecarModelTagSourceList struct {
	exportedList[*SidecarModelTagSource]
}

func NewSidecarModelTagSourceList() *SidecarModelTagSourceList {
	return &SidecarModelTagSourceList{exportedList: *newExportedList[*SidecarModelTagSource]()}
}

// A web search the network's policy offers.
type SidecarModelSearchRow struct {
	Key          string `json:"key"`
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	Label        string `json:"label"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
	// an exact decimal number
	UsdPerSearch string `json:"usd_per_search"`
	Disclosure   string `json:"disclosure"`
}

type SidecarModelSearchRowList struct {
	exportedList[*SidecarModelSearchRow]
}

func NewSidecarModelSearchRowList() *SidecarModelSearchRowList {
	return &SidecarModelSearchRowList{exportedList: *newExportedList[*SidecarModelSearchRow]()}
}

// What the picker shows. Immutable.
type SidecarModelPickerSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarModelUse* and a SidecarModelTask* value
	Use     string `json:"use"`
	Task    string `json:"task"`
	ShowAll bool   `json:"show_all"`
	Query   string `json:"query"`

	// the models of the type shown
	Read *SidecarReadState `json:"read"`
	// what the tags compare with, in the catalog's words
	Baseline string `json:"baseline"`
	// the pick, "" for none, and what a run uses without one: this device's own
	// model, "" for none
	PickKey  string `json:"pick_key"`
	PickName string `json:"pick_name"`
	OwnName  string `json:"own_name"`
	// a SidecarModelLocalNone* value, "" where this device has a model of its own
	LocalNoneId string `json:"local_none_id"`
	// nil for a person who has a model. Where it is there, the page shows it in place
	// of the empty list
	NoModel *SidecarNoModel `json:"no_model"`
	// none while a search is on
	Recommended *SidecarModelRowList `json:"recommended"`
	List        *SidecarListWindow   `json:"list"`
	Rows        *SidecarModelRowList `json:"rows"`
	// the rows that Show all would add
	HiddenCount int `json:"hidden_count"`
	// how many privacy tiers are off, by the person or the network, whose models no
	// list has: the line at its end opens the page of the tiers
	TiersOffCount int                        `json:"tiers_off_count"`
	Search        *SidecarModelSearchRowList `json:"search"`
	Sources       *SidecarModelTagSourceList `json:"sources"`
	// Under Show all, the way to the page of the person's own plans (A6): a ChatGPT
	// or Grok plan they already pay for.
	CanConnectPlan bool `json:"can_connect_plan"`

	SettingsRead *SidecarReadState `json:"settings_read"`
	// the team keeps its work to models in a TEE or on a device
	TeamTeeOnly bool `json:"team_tee_only"`
	// the settings do not read, so no model may run
	SettingsUnreadable bool `json:"settings_unreadable"`

	// the question of a pick, nil for none
	Confirm *SidecarModelReview `json:"confirm"`
	// the combination that is open, nil for none
	Combination *SidecarModelCombination `json:"combination"`

	// a program's pick was saved, or the caller's model chosen: close the picker
	Saved  bool   `json:"saved"`
	Chosen string `json:"chosen"`

	// the last act that was not done, and a SidecarModelError* value
	ErrorAct string `json:"error_act"`
	ErrorId  string `json:"error_id"`
}

func (self *SidecarModelPickerViewController) GetSnapshot() *SidecarModelPickerSnapshot {
	return self.GetSnapshotSince(0)
}

// What the picker shows now, its rows as what changed since the version the app
// holds, 0 for none.
func (self *SidecarModelPickerViewController) GetSnapshotSince(heldVersion int64) *SidecarModelPickerSnapshot {
	now, version, held := self.since(heldVersion)
	return now.snapshot(version, held)
}

func (self *sidecarModelPickerState) snapshot(version int64, held *sidecarModelPickerState) *SidecarModelPickerSnapshot {
	snapshot := &SidecarModelPickerSnapshot{
		Version: version, Use: self.scope.use, Task: self.task, ShowAll: self.showAll, Query: self.query,
		Recommended: NewSidecarModelRowList(), Rows: NewSidecarModelRowList(), HiddenCount: self.hiddenCount,
		Search: NewSidecarModelSearchRowList(), Sources: self.sources(), SettingsRead: self.rules.read.snapshot(),
		Saved: self.saved, Chosen: self.chosen, ErrorAct: self.errorAct, ErrorId: self.errorId,
	}
	var heldWindow *sidecarWindow[SidecarModelRow]
	if held != nil {
		heldWindow = &held.window
	}
	snapshot.List = sidecarListWindowOf(&self.window, heldWindow, snapshot.Rows.Add)
	snapshot.Recommended.addAll(self.recommended...)
	if rules := self.rules.now(); rules != nil {
		snapshot.TeamTeeOnly = rules.McpReadRule == sidecar.ComputeModelRuleFloor
		snapshot.SettingsUnreadable = rules.Unreadable
	}
	list := self.lists[self.task]
	if list == nil {
		list = &sidecarModelList{}
	}
	snapshot.Read, snapshot.TiersOffCount = list.read.snapshot(), list.tiersOffCount
	if list.picker == nil {
		return snapshot
	}
	snapshot.CanConnectPlan = self.scope.use == SidecarModelUsePersonal && self.showAll
	snapshot.Baseline = sidecarShownText(list.picker.Baseline)
	snapshot.LocalNoneId, snapshot.NoModel = string(list.picker.LocalNone), list.noModel
	snapshot.PickKey = self.pick(list.picker)
	if entry := list.picker.Entry(snapshot.PickKey); entry != nil {
		snapshot.PickName = sidecarModelRowName(entry)
	}
	if own := sidecarModelOwn(list.picker); own != nil {
		snapshot.OwnName = sidecarModelRowName(own)
	}
	for _, search := range list.search {
		snapshot.Search.Add(&SidecarModelSearchRow{
			Key: search.Name, Provider: search.Provider, ProviderName: sidecarShownText(sidecarModelProviderName(search.Provider)),
			Label: string(search.Label), TierId: sidecarModelTierIdOf(search.Tier), UsdPerSearch: search.UsdPerSearch.String(), Disclosure: sidecarShownText(search.Disclosure),
		})
	}
	if confirm := self.confirm; confirm != nil {
		if entry := self.entry(confirm.task, confirm.id); entry != nil {
			snapshot.Confirm = &SidecarModelReview{
				Key: confirm.id, Revision: confirm.revision, Changed: confirm.changed, Name: sidecarModelRowName(entry),
				Price: sidecarShownText(entry.Price), Privacy: sidecarShownText(entry.Privacy), TierId: sidecarModelTierIdOf(entry.Tier), Members: sidecarModelMembersOf(entry),
			}
		}
	}
	if entry := self.entry(self.task, self.open); entry != nil {
		snapshot.Combination = self.combination(list.picker, entry)
	}
	return snapshot
}

// The pick of the type shown, a pick that is being saved as made.
func (self *sidecarModelPickerState) pick(picker *sidecar.InferPicker) string {
	if self.savingId != "" && self.savingTask == string(picker.Task) {
		return self.savingId
	}
	return picker.Pick
}

// This device's own model, nil for none.
func sidecarModelOwn(picker *sidecar.InferPicker) *sidecar.InferPickerRow {
	index := slices.IndexFunc(picker.Rows, func(row *sidecar.InferPickerRow) bool { return row.Own })
	if index < 0 {
		return nil
	}
	return picker.Rows[index]
}

// Each source of a tag of an answer, once.
func sidecarModelSourcesOf(picker *sidecar.InferPicker) []*SidecarModelTagSource {
	sources := []*SidecarModelTagSource{}
	for _, row := range picker.Rows {
		if row.Tag.Source == "" || slices.ContainsFunc(sources, func(source *SidecarModelTagSource) bool {
			return source.Source == sidecarShownText(row.Tag.Source) && source.PriceDate == sidecarShownText(row.Tag.PriceDate)
		}) {
			continue
		}
		sources = append(sources, &SidecarModelTagSource{
			Source: sidecarShownText(row.Tag.Source), PriceDate: sidecarShownText(row.Tag.PriceDate), Opens: strings.HasPrefix(row.Tag.Source, "https://ur.io/"),
		})
	}
	return sources
}

// Those of every type that was read, once.
func (self *sidecarModelPickerState) sources() *SidecarModelTagSourceList {
	sources := NewSidecarModelTagSourceList()
	seen := map[SidecarModelTagSource]bool{}
	for _, task := range sidecarModelTasks() {
		if list := self.lists[task]; list != nil {
			for _, source := range list.sources {
				if !seen[*source] {
					seen[*source] = true
					sources.Add(source)
				}
			}
		}
	}
	return sources
}

// A row as the app draws it, without its version.
func (self *sidecarModelPickerState) row(picker *sidecar.InferPicker, entry *sidecar.InferPickerRow, now time.Time) *SidecarModelRow {
	row := &SidecarModelRow{
		Key: entry.Id, Revision: sidecarModelRevision(entry), Group: sidecarModelGroupOf(entry), TierId: sidecarModelTierIdOf(entry.Tier), Name: sidecarModelRowName(entry), FullNames: sidecarModelRowFullNames(entry), Role: entry.Role,
		Price: sidecarShownText(entry.Price), Privacy: sidecarShownText(entry.Privacy), InputNanoUsdPerMillion: -1, OutputNanoUsdPerMillion: -1,
		Local: entry.Local, Free: entry.Free, Own: entry.Own, LabelSigned: sidecarModelSigned(entry),
		Why: sidecarShownText(entry.Why), WhyId: sidecarModelWhyOf(picker, entry), Rank: entry.Rank, Picked: entry.Id == self.pick(picker),
		Efforts: NewStringList(), Disclosures: NewStringList(), Tag: sidecarModelTagOf(entry), TagOpen: self.detail == entry.Id,
		CanPick: sidecarModelPickable(entry) && !self.done(), Reason: sidecarShownText(entry.Disabled),
	}
	if entry.Mentor != nil {
		row.Mentor = sidecarModelShownName(entry.Mentor, "")
	}
	for _, member := range []*sidecar.InferModelsEntry{entry.Worker, entry.Mentor} {
		if member != nil && member.DisclosureLine != "" {
			row.Disclosures.Add(sidecarShownText(member.DisclosureLine))
		}
	}
	worker := entry.Worker
	if worker == nil {
		return row
	}
	row.Worker, row.Holder = sidecarModelShownName(worker, ""), sidecarShownText(sidecarModelFacts(worker.HolderLine, sidecar.AttestGpuNotesText(entry.GpuNotes())))
	row.Provider, row.ProviderName, row.Label = worker.Provider, sidecarShownText(sidecarModelProviderNameOf(worker.Provider)), string(worker.Label)
	if 1 < len(worker.Efforts) {
		for _, effort := range worker.Efforts {
			row.Efforts.Add(string(effort))
		}
	}
	if worker.Remote != nil && worker.Signed {
		row.InputNanoUsdPerMillion, row.OutputNanoUsdPerMillion = worker.Remote.InputNanoUsdPerMillion, worker.Remote.OutputNanoUsdPerMillion
	}
	if worker.Kind == sidecar.InferCatalogKindKey {
		row.OwnKey = true
		if worker.Key != nil && worker.Key.Price != nil {
			row.InputNanoUsdPerMillion, row.OutputNanoUsdPerMillion = worker.Key.Price.InputNanoUsdPerMillion, worker.Key.Price.OutputNanoUsdPerMillion
		}
	}
	if worker.Local != nil && entry.Mentor == nil {
		row.OnDevice = self.onDevice(worker)
	}
	if worker.Attached != nil {
		row.Session = self.session(entry, now)
	}
	if rules := self.rules.open(); rules != nil && rules.Placement && sidecarModelSingle(entry) {
		row.AnySeller = slices.Contains(rules.AnySeller, entry.Id)
		row.SellerEligible = row.AnySeller || worker.SellerEligible && worker.Signed && worker.Kind == sidecar.InferCatalogKindTee && row.CanPick
		row.Sellers = sidecarModelSellersOf(worker)
	}
	row.Fix = sidecarModelFixOf(entry, row.OnDevice)
	return row
}

// What the sellers of a signed model in a TEE ask. A count or a price that no
// catalog of sellers can have says nothing.
func sidecarModelSellersOf(worker *sidecar.InferModelsEntry) *SidecarModelSellers {
	sellers := worker.Sellers
	if sellers == nil || !worker.SellerEligible || !worker.Signed || worker.Kind != sidecar.InferCatalogKindTee || worker.Unavailable != "" || sellers.Count < 2 {
		return nil
	}
	for _, price := range []sidecar.InferModelsSellerPrice{sellers.Lowest, sellers.Highest} {
		if price.InputNanoUsdPerMillion <= 0 || price.OutputNanoUsdPerMillion <= 0 {
			return nil
		}
	}
	return &SidecarModelSellers{
		Count:                       sellers.Count,
		FromProviderName:            sidecarShownText(sidecarModelProviderName(sellers.Lowest.Provider)),
		FromInputNanoUsdPerMillion:  sellers.Lowest.InputNanoUsdPerMillion,
		FromOutputNanoUsdPerMillion: sellers.Lowest.OutputNanoUsdPerMillion,
		ToInputNanoUsdPerMillion:    sellers.Highest.InputNanoUsdPerMillion,
		ToOutputNanoUsdPerMillion:   sellers.Highest.OutputNanoUsdPerMillion,
	}
}

// The group of a row: its privacy tier, or by an older daemon's answer, which says
// none, where it runs.
func sidecarModelGroupOf(entry *sidecar.InferPickerRow) string {
	place := sidecarModelPlaceOf(entry)
	if tier := sidecarModelTierIdOf(entry.Tier); tier != "" && place != SidecarModelGroupGone {
		return tier
	}
	return place
}

// Where a row's group is in the list.
func sidecarModelGroupRank(entry *sidecar.InferPickerRow) int {
	switch sidecarModelGroupOf(entry) {
	case SidecarModelGroupEnterprise:
		return 0
	case SidecarModelGroupLight:
		return 1
	case SidecarModelGroupGone:
		return 3
	}
	return 2
}

// Where a model runs, and with whose account.
func sidecarModelPlaceOf(entry *sidecar.InferPickerRow) string {
	switch {
	case sidecarModelSession(entry):
		return SidecarModelGroupSessions
	case sidecarModelGroups[entry.Group] != "":
		return sidecarModelGroups[entry.Group]
	}
	// one this version does not know sees the work until it says that it doesn't
	return SidecarModelGroupProviders
}

func sidecarModelWhyOf(picker *sidecar.InferPicker, entry *sidecar.InferPickerRow) string {
	switch index := slices.Index(picker.Recommendations, entry.Id); {
	case index < 0:
		return ""
	case index == 0:
		return SidecarModelWhyBest
	case entry.Own:
		return SidecarModelWhyPrivateDevice
	case sidecarModelPlaceOf(entry) == SidecarModelGroupTee || entry.Tier == sidecar.ModelTierEnterprise && !entry.Local:
		return SidecarModelWhyPrivateTee
	}
	return SidecarModelWhyPlans
}

func sidecarModelFixOf(entry *sidecar.InferPickerRow, onDevice *SidecarModelLocal) string {
	worker := entry.Worker
	switch {
	case onDevice != nil && (onDevice.State == SidecarModelFileAbsent || onDevice.State == SidecarModelFilePart || onDevice.State == SidecarModelFileFailed) && !entry.Tag.Disabled:
		return SidecarModelFixDownload
	case entry.Disabled == "" || sidecarModelSession(entry):
		return ""
	case worker.RefusedBy == sidecar.ComputeModelRuleProviderStopped || worker.RefusedBy == sidecar.ComputeModelRuleProviderPaused:
		return SidecarModelFixProviders
	case worker.RefusedBy == "" && worker.Kind == sidecar.InferCatalogKindKey && worker.Unavailable != "":
		return SidecarModelFixKey
	case worker.RefusedBy != "" || worker.Kind != sidecar.InferCatalogKindPlan || worker.Unavailable == "":
		return ""
	}
	return SidecarModelFixPlans
}

// A row's tag: why it can't be picked comes before its figure.
func sidecarModelTagOf(entry *sidecar.InferPickerRow) *SidecarModelTag {
	tag := &SidecarModelTag{Detail: sidecarShownText(entry.Tag.Detail), Measured: sidecarShownText(entry.Tag.Measured)}
	switch {
	case entry.Disabled != "":
		tag.State, tag.Text = SidecarModelTagDisabled, sidecarShownText(entry.Disabled)
	case entry.Tag.Display == "" && entry.Tag.Status == "":
		tag.State = SidecarModelTagNone
	case entry.Tag.Display == "":
		tag.State, tag.Text = SidecarModelTagStatus, sidecarShownText(entry.Tag.Status)
	default:
		tag.State = SidecarModelTagMeasured
		if entry.Tag.Projected {
			tag.State = SidecarModelTagProjected
		}
		tag.Text = sidecarShownText(strings.TrimSuffix(entry.Tag.Display, " · projected"))
	}
	return tag
}

// What a model takes on this device: its file and the engine's own copy of it.
func sidecarModelByteCount(fileByteCount int64, packedByteCount int64) int64 {
	return max(fileByteCount, 0) + max(packedByteCount, 0)
}

func (self *sidecarModelPickerState) onDevice(worker *sidecar.InferModelsEntry) *SidecarModelLocal {
	local := &SidecarModelLocal{
		State: SidecarModelFileAbsent, ByteCount: sidecarModelByteCount(worker.Local.ByteCount, worker.Local.PackedByteCount), MinMemoryByteCount: max(worker.Local.MinMemoryByteCount, 0), Percent: -1,
	}
	switch worker.Local.State {
	case sidecar.InferPullFileWhole:
		local.State = SidecarModelFileWhole
	case sidecar.InferPullFilePart:
		local.State = SidecarModelFilePart
	}
	if rate := sidecarModelFastestRate(worker.Local); rate != nil {
		local.TokensPerSecond, local.RateDevice = max(int64(rate.TokensPerSecond), 1), sidecarShownText(rate.Device)
	}
	pull := self.pulls[worker.Name]
	switch {
	case self.removing[worker.Name]:
		local.State = SidecarModelFileRemoving
	case pull != nil && !pull.Ended():
		local.State = SidecarModelFileDownloading
		local.Percent = sidecarModelPullPercent(pull.Progress)
		if pull.Progress != nil {
			local.DoneByteCount = max(pull.Progress.DoneByteCount, 0)
			if 0 < pull.Progress.ByteCount {
				local.ByteCount = pull.Progress.ByteCount
			}
		}
	case pull != nil && pull.State == sidecar.InferPullFailed && local.State != SidecarModelFileWhole:
		local.State = SidecarModelFileFailed
		local.ErrorId = "pull_failed"
		if pull.Error != nil && pull.Error.Code != "" {
			local.ErrorId = pull.Error.Code
		}
	case worker.Local.NoSpace && local.State != SidecarModelFileWhole:
		local.State = SidecarModelFileFailed
		local.ErrorId = string(sidecar.InferDownloadErrorNoSpace)
	}
	return local
}

func (self *sidecarModelPickerState) session(entry *sidecar.InferPickerRow, now time.Time) *SidecarModelSession {
	offer := entry.Worker.Attached
	session := &SidecarModelSession{
		State: sidecarModelSessionState(entry, self.rules.now(), now), Model: sidecarShownText(offer.Model), Harness: sidecarShownText(offer.Harness),
		Device: sidecarShownText(offer.Device), Project: sidecarShownText(offer.Project), Effort: offer.Effort,
		Permission: sidecarShownText(offer.Permission), Path: sidecarShownText(offer.Path),
	}
	if self.scope.use == SidecarModelUsePersonal && (session.State == SidecarModelSessionIdle || session.State == SidecarModelSessionBusy) {
		session.OfferId = offer.Id
	}
	return session
}

func sidecarModelMembersOf(entry *sidecar.InferPickerRow) *SidecarModelMemberList {
	members := NewSidecarModelMemberList()
	for _, member := range []*sidecar.InferModelsEntry{entry.Worker, entry.Mentor} {
		if member != nil {
			fullName := ""
			if member.Attached == nil {
				fullName = sidecarShownText(member.Name)
			}
			members.Add(&SidecarModelMember{
				Name: sidecarModelShownName(member, ""), FullName: fullName, Provider: member.Provider, ProviderName: sidecarShownText(sidecarModelProviderNameOf(member.Provider)),
				Label: string(member.Label), LabelSigned: member.Signed, TierId: sidecarModelTierIdOf(member.Tier), Disclosure: sidecarShownText(member.DisclosureLine),
				Harness: string(member.HarnessStrength), HarnessMeasured: member.Measured, HarnessMeasuredOn: sidecarShownText(member.MeasuredOn),
			})
		}
	}
	return members
}

func sidecarModelFiguresOf(metrics sidecar.PickerMetrics) *SidecarModelFigures {
	return &SidecarModelFigures{Success: metrics.Success, NanoUsdPerTask: int64(metrics.NanoUsdPerPass), MinutesPerTask: metrics.MinutesPerPass}
}

func (self *sidecarModelPickerState) combination(picker *sidecar.InferPicker, entry *sidecar.InferPickerRow) *SidecarModelCombination {
	combination := &SidecarModelCombination{
		Row: self.row(picker, entry, time.Now()), Members: sidecarModelMembersOf(entry), Cells: NewSidecarModelCellList(),
		Alternates: NewSidecarModelAlternateList(),
	}
	if entry.Tag.Source != "" {
		combination.Figures, combination.Reference = sidecarModelFiguresOf(entry.Tag.Worker), sidecarModelFiguresOf(entry.Tag.Reference)
		combination.Source, combination.PriceDate = sidecarShownText(entry.Tag.Source), sidecarShownText(entry.Tag.PriceDate)
	}
	for _, task := range sidecarModelTasks() {
		cell := &SidecarModelCell{Task: task, State: SidecarReadLoading}
		list := self.lists[task]
		switch {
		case list != nil && list.picker != nil:
			cell.State = SidecarReadContent
			if row := list.picker.Entry(entry.Id); row != nil {
				cell.Tag = sidecarModelTagOf(row)
			} else {
				cell.Absent = true
			}
			if own := sidecarModelOwn(list.picker); own != nil && own.Id != entry.Id {
				cell.OwnName, cell.OwnTag = sidecarModelRowName(own), sidecarModelTagOf(own)
			}
		case list != nil && list.read.failed:
			cell.State = SidecarReadFailed
		}
		combination.Cells.Add(cell)
	}
	var named []string
	if rules := self.rules.now(); rules != nil {
		named = rules.Alternates[entry.Id]
	}
	for _, other := range self.alternates(entry) {
		combination.Alternates.Add(&SidecarModelAlternate{
			Key: other.Id, Name: sidecarModelRowName(other), FullNames: sidecarModelRowFullNames(other), ProviderName: sidecarShownText(sidecarModelProviderNameOf(other.Worker.Provider)),
			TierId: sidecarModelTierIdOf(other.Tier), Price: sidecarShownText(other.Price), Disclosure: sidecarShownText(sidecarModelFacts(other.Worker.DisclosureLine, sidecar.AttestGpuNotesText(other.GpuNotes()))), On: slices.Contains(named, other.Id),
		})
	}
	return combination
}
