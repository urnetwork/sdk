//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_provider_keys_snapshot.go -- what the page of the person's own
// provider keys draws. Nothing here can hold a key.

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// Another program that may spend from a key, on one of the person's computers.
type SidecarProviderKeyAppRow struct {
	Key string `json:"key"`
	// "" for a computer this device can't name: "another of your computers".
	DeviceName string `json:"device_name"`
	// This computer. Its switch is here (SetAllowed), another's is only shown,
	// and only while it is on.
	Here    bool   `json:"here"`
	Harness string `json:"harness"`
	Name    string `json:"name"`
	Allowed bool   `json:"allowed"`
	// The switch can be turned on: the key has a limit.
	CanAllow bool `json:"can_allow"`
}

type SidecarProviderKeyAppRowList struct {
	exportedList[*SidecarProviderKeyAppRow]
}

func NewSidecarProviderKeyAppRowList() *SidecarProviderKeyAppRowList {
	return &SidecarProviderKeyAppRowList{exportedList: *newExportedList[*SidecarProviderKeyAppRow]()}
}

// A model of a key, or of its provider's list in a step.
type SidecarProviderKeyModelRow struct {
	// The provider's own id.
	Key string `json:"key"`
	// The name the provider shows, else its id.
	Title string `json:"title"`
	// How many tokens it takes. Assumed where nobody said.
	WindowTokenCount int64 `json:"window_token_count"`
	WindowAssumed    bool  `json:"window_assumed"`
	// The price for a million tokens. Not known is not 0.
	PriceKnown     bool  `json:"price_known"`
	InputNanoUsd   int64 `json:"input_nano_usd"`
	OutputNanoUsd  int64 `json:"output_nano_usd"`
	PriceIsPersons bool  `json:"price_is_persons"`
	// What the price's fields begin with, "" while it is not known.
	InputText  string `json:"input_text"`
	OutputText string `json:"output_text"`

	// In a step: whether it is taken, and whether it can be (SetModel). One
	// that can't takes no tools.
	Chosen    bool `json:"chosen"`
	CanChoose bool `json:"can_choose"`
}

type SidecarProviderKeyModelRowList struct {
	exportedList[*SidecarProviderKeyModelRow]
}

func NewSidecarProviderKeyModelRowList() *SidecarProviderKeyModelRowList {
	return &SidecarProviderKeyModelRowList{exportedList: *newExportedList[*SidecarProviderKeyModelRow]()}
}

// What one model of a key was used for. The amounts are about what it cost.
type SidecarProviderKeyUsageRow struct {
	Key                  string `json:"key"`
	Name                 string `json:"name"`
	MonthNanoUsd         int64  `json:"month_nano_usd"`
	MonthInputTokens     int64  `json:"month_input_tokens"`
	MonthOutputTokens    int64  `json:"month_output_tokens"`
	AllTimeNanoUsd       int64  `json:"all_time_nano_usd"`
	AllTimeInputTokens   int64  `json:"all_time_input_tokens"`
	AllTimeOutputTokens  int64  `json:"all_time_output_tokens"`
	NotReportedCallCount int64  `json:"not_reported_call_count"`
}

type SidecarProviderKeyUsageRowList struct {
	exportedList[*SidecarProviderKeyUsageRow]
}

func NewSidecarProviderKeyUsageRowList() *SidecarProviderKeyUsageRowList {
	return &SidecarProviderKeyUsageRowList{exportedList: *newExportedList[*SidecarProviderKeyUsageRow]()}
}

// One provider, or one address of the person's own.
type SidecarProviderKeyRow struct {
	// The key's slug, also while none is connected.
	Key string `json:"key"`
	// For Connect. SidecarProviderKeyCustom for an address.
	Provider string `json:"provider"`
	// The company, or the address's name as the person wrote it.
	Name string `json:"name"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
	// "" for a listed provider, and for an address that has to be typed again.
	Address string `json:"address"`
	// SidecarProviderKeyNotConnected and the others.
	State string `json:"state"`
	// SidecarProviderKeyNotice* values, the most urgent first.
	Notices *StringList `json:"notices"`
	// how many of them ask for the person, and don't only tell of something: a key with one has the mark for attention
	AsksCount int `json:"asks_count"`
	// For AnswerChoices and KeepKey.
	Revision string `json:"revision"`

	// The limit for a calendar month, or none by the person's choice.
	NoLimit      bool  `json:"no_limit"`
	LimitNanoUsd int64 `json:"limit_nano_usd"`
	// About what this month cost on all the person's devices. Not known is not
	// 0.
	SpentKnown   bool  `json:"spent_known"`
	SpentNanoUsd int64 `json:"spent_nano_usd"`
	// How much of the limit it is, 10000 at most.
	SpentBasisPoints int64 `json:"spent_basis_points"`
	// How much of it is not confirmed yet, 0 for none.
	UnsettledNanoUsd int64 `json:"unsettled_nano_usd"`
	EndsMillis       int64 `json:"ends_millis"`

	ModelCount int `json:"model_count"`
	// The models that a limit keeps from being used, since they have no price.
	UnpricedCount int `json:"unpriced_count"`

	// What a removed device wrote, under the notice "choices".
	UnconfirmedNoLimit      bool  `json:"unconfirmed_no_limit"`
	UnconfirmedLimitNanoUsd int64 `json:"unconfirmed_limit_nano_usd"`
	UnconfirmedModelCount   int   `json:"unconfirmed_model_count"`
	// How many removed devices had the key, under the notice "former".
	FormerDeviceCount int `json:"former_device_count"`

	// The provider's page for its keys, "" for an address. Never a price page.
	KeyPageUrl string `json:"key_page_url"`

	CanConnect bool `json:"can_connect"`
	CanReplace bool `json:"can_replace"`
	CanRemove  bool `json:"can_remove"`
	CanChoose  bool `json:"can_choose"`
	CanCheck   bool `json:"can_check"`
}

type SidecarProviderKeyRowList struct {
	exportedList[*SidecarProviderKeyRow]
}

func NewSidecarProviderKeyRowList() *SidecarProviderKeyRowList {
	return &SidecarProviderKeyRowList{exportedList: *newExportedList[*SidecarProviderKeyRow]()}
}

// The page of one key.
type SidecarProviderKeyPage struct {
	Row    *SidecarProviderKeyRow          `json:"row"`
	Models *SidecarProviderKeyModelRowList `json:"models"`
	Apps   *SidecarProviderKeyAppRowList   `json:"apps"`
	// This month and all time, by model, from the person's own record. A read
	// that failed is not "no use".
	UsageRead *SidecarReadState               `json:"usage_read"`
	Usage     *SidecarProviderKeyUsageRowList `json:"usage"`
}

// The step that is open.
type SidecarProviderKeyStep struct {
	// For Proceed. "" while it does not answer this step.
	Revision string `json:"revision"`
	Kind     string `json:"kind"`
	Act      string `json:"act"`
	Provider string `json:"provider"`
	// The company, or the address's name; "" for an address that has none yet.
	Name    string `json:"name"`
	Address string `json:"address"`
	// The address's host, for "Whoever runs {host} can read everything".
	Host string `json:"host"`
	// It shows something else than it did: ask again.
	Changed bool `json:"changed"`

	// The text of the terms, the warning and the lines of the terms.
	Text         string      `json:"text"`
	ExposedLines *StringList `json:"exposed_lines"`
	PrivateLines *StringList `json:"private_lines"`

	// The key's field: where a key is made, whether a workspace is asked for
	// too, and whether the key was typed before and has to be typed again.
	KeyPageUrl     string `json:"key_page_url"`
	NeedsWorkspace bool   `json:"needs_workspace"`
	KeyAgain       bool   `json:"key_again"`

	// The choices.
	ListState     string                          `json:"list_state"`
	Models        *SidecarProviderKeyModelRowList `json:"models"`
	ModelCount    int                             `json:"model_count"`
	MoreModels    bool                            `json:"more_models"`
	ChosenCount   int                             `json:"chosen_count"`
	UnpricedCount int                             `json:"unpriced_count"`
	NoLimit       bool                            `json:"no_limit"`
	LimitNanoUsd  int64                           `json:"limit_nano_usd"`
	// What the limit's field begins with, "" for no limit.
	LimitText string `json:"limit_text"`
	// False while no model is chosen, or an amount that was typed is none.
	CanSave bool `json:"can_save"`
	// Saved though the provider gave no word on it, or its answer said nothing
	// of the key.
	Unchecked bool `json:"unchecked"`
	Open      bool `json:"open"`

	// What was not taken, "" for nothing, and the provider's own words for it: a
	// quotation, never ours and never a link.
	ErrorId      string `json:"error_id"`
	OtherName    string `json:"other_name"`
	ProviderText string `json:"provider_text"`
}

// What the page draws.
type SidecarProviderKeysSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// Every listed provider, connected or not, then the addresses by name.
	Keys          *SidecarProviderKeyRowList `json:"keys"`
	CanAddAddress bool                       `json:"can_add_address"`
	// The most addresses, and the most models of one key.
	AddressMaxCount int `json:"address_max_count"`
	ModelMaxCount   int `json:"model_max_count"`
	// The key whose page is open, nil for none.
	Page *SidecarProviderKeyPage `json:"page"`
	// Nil for none.
	Step *SidecarProviderKeyStep `json:"step"`

	// What the last act came to, "" for nothing wrong.
	ErrorAct     string `json:"error_act"`
	ErrorKey     string `json:"error_key"`
	ErrorId      string `json:"error_id"`
	ProviderText string `json:"provider_text"`
	// The key that was just removed: it still works until the person deletes it
	// at its provider.
	RemovedName       string `json:"removed_name"`
	RemovedKeyPageUrl string `json:"removed_key_page_url"`
}

func (self *SidecarProviderKeysViewController) GetSnapshot() *SidecarProviderKeysSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot, nil while the app holds it: heldVersion is the last one's.
func (self *SidecarProviderKeysViewController) GetSnapshotSince(heldVersion int64) *SidecarProviderKeysSnapshot {
	state, version, _ := self.since(heldVersion)
	if version == heldVersion {
		return nil
	}
	return state.snapshot(version, self.settings)
}

func (self *sidecarProviderKeysState) snapshot(version int64, settings *sidecarProviderKeysViewSettings) *SidecarProviderKeysSnapshot {
	snapshot := &SidecarProviderKeysSnapshot{
		Version: version, Read: self.read.snapshot(), Keys: NewSidecarProviderKeyRowList(),
		AddressMaxCount: settings.keys.AddressMaxCount, ModelMaxCount: settings.keys.ModelMaxCount,
		ErrorAct: self.errorAct, ErrorKey: self.errorSlug, ErrorId: self.errorId, ProviderText: sidecarShownText(self.ProviderText.Shown()),
	}
	if self.keys == nil || self.read.hidden != "" {
		return snapshot
	}
	for _, definition := range sidecar.ProviderKeyDefinitions() {
		if definition.Id == sidecar.ProviderKeyCustom {
			continue
		}
		if key := self.key(definition.Slug("")); key != nil {
			snapshot.Keys.Add(sidecarProviderKeyRowOf(key, self.keys.tierId))
			continue
		}
		snapshot.Keys.Add(&SidecarProviderKeyRow{
			Key: definition.Slug(""), Provider: definition.Id, Name: definition.Name, TierId: self.keys.tierId, State: SidecarProviderKeyNotConnected, Notices: NewStringList(),
			KeyPageUrl: definition.KeyPageUrl, CanConnect: true,
		})
	}
	addresses := []*sidecar.ProviderKeyView{}
	for _, key := range self.keys.keys {
		if key.Provider == sidecar.ProviderKeyCustom {
			addresses = append(addresses, key)
		}
	}
	slices.SortFunc(addresses, func(a *sidecar.ProviderKeyView, b *sidecar.ProviderKeyView) int { return cmp.Compare(a.Slug, b.Slug) })
	for _, key := range addresses {
		snapshot.Keys.Add(sidecarProviderKeyRowOf(key, self.keys.tierId))
	}
	snapshot.CanAddAddress = self.takesAddress(settings)
	if key := self.key(self.openSlug); key != nil {
		snapshot.Page = self.page(key, settings)
	}
	if self.step != nil {
		snapshot.Step = self.stepSnapshot(settings)
	}
	if self.removed != nil {
		snapshot.RemovedName, snapshot.RemovedKeyPageUrl = sidecarProviderKeyName(self.removed), self.removed.KeyPageUrl
	}
	return snapshot
}

// The company, or the name the person gave an address: its slug's, where the
// device that typed it was removed.
func sidecarProviderKeyName(key *sidecar.ProviderKeyView) string {
	return sidecarShownText(cmp.Or(key.Company, key.Label, strings.TrimSuffix(key.Slug, "key")))
}

func sidecarProviderKeyRowOf(key *sidecar.ProviderKeyView, tierId string) *SidecarProviderKeyRow {
	row := &SidecarProviderKeyRow{
		Key: key.Slug, Provider: key.Provider, Name: sidecarProviderKeyName(key), TierId: tierId, Address: sidecarShownText(key.Address), State: key.State,
		Notices: NewStringList(), Revision: sidecarProviderKeyRowRevision(key),
		NoLimit: key.NoLimit, LimitNanoUsd: key.LimitNanoUsd, UnsettledNanoUsd: key.UnsettledNanoUsd, EndsMillis: key.EndsMs,
		ModelCount: len(key.Models), FormerDeviceCount: len(key.FormerSidecarIds), KeyPageUrl: key.KeyPageUrl,
		CanReplace: sidecarProviderKeyTakes(key, SidecarProviderKeyActReplace), CanRemove: sidecarProviderKeyTakes(key, SidecarProviderKeyActRemove),
		CanChoose: sidecarProviderKeyTakes(key, SidecarProviderKeyActChoose), CanCheck: sidecarProviderKeyTakes(key, SidecarProviderKeyActCheck),
	}
	if spent := key.SpentNanoUsd; spent != nil {
		row.SpentKnown, row.SpentNanoUsd = true, *spent
		if !key.NoLimit && 0 < key.LimitNanoUsd {
			row.SpentBasisPoints = int64(min(10000, 10000*float64(*spent)/float64(key.LimitNanoUsd)))
		}
	}
	if !key.NoLimit {
		for _, model := range key.Models {
			if model.Price == nil {
				row.UnpricedCount += 1
			}
		}
	}
	if waits := key.Unconfirmed; waits != nil {
		row.UnconfirmedNoLimit, row.UnconfirmedLimitNanoUsd, row.UnconfirmedModelCount = waits.NoLimit, waits.LimitNanoUsd, len(waits.Models)
	}
	for _, notice := range []struct {
		id string
		is bool
	}{
		{id: SidecarProviderKeyNoticeTypeAgain, is: key.State == sidecar.ProviderKeyViewTypeAgain},
		{id: SidecarProviderKeyNoticeRefused, is: key.State == sidecar.ProviderKeyViewRefused},
		{id: SidecarProviderKeyNoticeChoices, is: key.Unconfirmed != nil},
		// a key that has to be typed again is replaced by that
		{id: SidecarProviderKeyNoticeFormer, is: 0 < len(key.FormerSidecarIds) && key.State != sidecar.ProviderKeyViewTypeAgain},
		{id: SidecarProviderKeyNoticeWaiting, is: key.State == sidecar.ProviderKeyViewWaiting},
		{id: SidecarProviderKeyNoticeUnchecked, is: key.State == sidecar.ProviderKeyViewActive && key.Check == sidecar.ProviderKeyCheckUnchecked},
		{id: SidecarProviderKeyNoticeOpen, is: key.State == sidecar.ProviderKeyViewActive && key.Check == sidecar.ProviderKeyCheckOpen},
		{id: SidecarProviderKeyNoticeUnpriced, is: 0 < row.UnpricedCount},
	} {
		if notice.is {
			row.Notices.Add(notice.id)
			switch notice.id {
			case SidecarProviderKeyNoticeTypeAgain, SidecarProviderKeyNoticeRefused, SidecarProviderKeyNoticeChoices, SidecarProviderKeyNoticeFormer:
				row.AsksCount += 1
			}
		}
	}
	return row
}

func (self *sidecarProviderKeysState) page(key *sidecar.ProviderKeyView, settings *sidecarProviderKeysViewSettings) *SidecarProviderKeyPage {
	page := &SidecarProviderKeyPage{
		Row: sidecarProviderKeyRowOf(key, self.keys.tierId), Models: NewSidecarProviderKeyModelRowList(), Apps: NewSidecarProviderKeyAppRowList(),
		UsageRead: self.usageRead.snapshot(), Usage: NewSidecarProviderKeyUsageRowList(),
	}
	names := map[string]string{}
	for _, model := range key.Models {
		row := &SidecarProviderKeyModelRow{Key: model.Id, Title: sidecarShownText(cmp.Or(model.Title, model.Id)), WindowTokenCount: model.Window, WindowAssumed: model.WindowAssumed}
		row.setPrice(model.Price)
		page.Models.Add(row)
		names[strings.TrimPrefix(model.Name, key.Slug+"-")] = row.Title
	}
	for _, app := range key.Apps {
		row := &SidecarProviderKeyAppRow{
			Key: app.SidecarId.String() + "/" + app.Harness, Here: app.Here, Harness: app.Harness, Name: sidecarProviderKeyAppName(app.Harness),
			Allowed: app.Allowed, CanAllow: app.Here && !key.NoLimit,
		}
		if !app.Here {
			row.DeviceName = self.keys.deviceNames[app.SidecarId.String()]
		}
		page.Apps.Add(row)
	}
	if self.usageRead.hidden != "" {
		return page
	}
	for _, use := range self.usage {
		if use.slug != key.Slug {
			continue
		}
		page.Usage.Add(&SidecarProviderKeyUsageRow{
			Key: use.model, Name: cmp.Or(names[use.model], sidecarShownText(use.model)),
			MonthNanoUsd: use.month.nanoUsd, MonthInputTokens: use.month.inputTokens, MonthOutputTokens: use.month.outputTokens,
			AllTimeNanoUsd: use.allTime.nanoUsd, AllTimeInputTokens: use.allTime.inputTokens, AllTimeOutputTokens: use.allTime.outputTokens,
			NotReportedCallCount: use.allTime.notReported,
		})
	}
	return page
}

// A count as the apps hold one.
func sidecarCountOf(count uint64) int64 {
	return int64(min(count, math.MaxInt64))
}

// A program as the person knows it.
func sidecarProviderKeyAppName(harness string) string {
	for _, app := range sidecarProviderKeyApps {
		if app.harness == harness {
			return app.name
		}
	}
	return sidecarShownText(harness)
}

// The programs that a computer's gateway serves.
var sidecarProviderKeyApps = []struct {
	harness string
	name    string
}{
	{harness: sidecar.HarnessModelsCodex, name: "Codex"},
	{harness: sidecar.HarnessModelsClaudeCode, name: "Claude Code"},
}

func (self *SidecarProviderKeyModelRow) setPrice(price *sidecar.ProviderKeyPrice) {
	if price == nil {
		return
	}
	self.PriceKnown, self.InputNanoUsd, self.OutputNanoUsd = true, price.InputNanoUsdPerMillion, price.OutputNanoUsdPerMillion
	self.PriceIsPersons = price.Source == sidecar.ProviderKeyPricePerson
}

func (self *sidecarProviderKeysState) stepSnapshot(settings *sidecarProviderKeysViewSettings) *SidecarProviderKeyStep {
	step := self.step
	shown := &SidecarProviderKeyStep{
		Revision: step.revision(), Kind: step.kind, Act: step.act, Provider: step.provider, Name: sidecarShownText(step.label), Address: sidecarShownText(step.address),
		Changed: step.changed, ExposedLines: NewStringList(), PrivateLines: NewStringList(), Models: NewSidecarProviderKeyModelRowList(),
		NeedsWorkspace: step.needsWorkspace, KeyAgain: step.keyAgain, Unchecked: step.unchecked, Open: step.open,
		ErrorId: step.errorId, OtherName: step.otherName, ProviderText: sidecarShownText(step.ProviderText.Shown()),
	}
	if definition := sidecar.ProviderKeyDefinitionOf(step.provider); definition != nil && definition.Id != sidecar.ProviderKeyCustom {
		shown.Name, shown.KeyPageUrl = definition.Name, definition.KeyPageUrl
	}
	if address, err := sidecar.ParseProviderKeyAddress(step.address, nil); step.address != "" && err == nil {
		shown.Host = address.Host
	}
	switch step.kind {
	case SidecarProviderKeyStepTerms:
		shown.Text = step.terms.Summary
		shown.ExposedLines.addAll(step.terms.Exposed...)
		shown.PrivateLines.addAll(step.terms.Private...)
	case SidecarProviderKeyStepWarning:
		shown.Text = step.warning
	case SidecarProviderKeyStepChoices:
		self.addChoices(shown, settings)
	}
	return shown
}

func (self *sidecarProviderKeysState) addChoices(shown *SidecarProviderKeyStep, settings *sidecarProviderKeysViewSettings) {
	step := self.step
	shown.ListState, shown.ChosenCount, shown.CanSave = step.listState, len(step.chosen), 0 < len(step.chosen) && !step.amountWrong()
	shown.NoLimit, shown.LimitNanoUsd = step.limit.NoLimit, step.limit.LimitNanoUsd
	if 0 < step.limit.LimitNanoUsd {
		shown.LimitText = sidecarUsdText(step.limit.LimitNanoUsd)
	}
	chosen := make(map[string]*sidecarProviderKeyChosen, len(step.chosen))
	for i := range step.chosen {
		chosen[step.chosen[i].id] = &step.chosen[i]
	}
	held := make(map[string]*sidecar.ProviderKeyModelView, len(step.held))
	for _, model := range step.held {
		held[model.Id] = model
	}
	words := strings.Fields(strings.ToLower(self.modelQuery))
	for _, model := range step.models {
		taken, price, window, assumed := chosen[model.Id], model.Price, model.Window, model.Window <= 0
		if held := held[model.Id]; held != nil {
			// as the key has it, with what the person entered then
			price, window, assumed = held.Price, held.Window, held.WindowAssumed
		} else if assumed {
			window = settings.keys.WindowAssumed
		}
		if taken != nil && taken.price == nil && price == nil && !step.limit.NoLimit {
			shown.UnpricedCount += 1
		}
		if !sidecarProviderKeyModelHas(model, words) {
			continue
		}
		shown.ModelCount += 1
		if self.modelsShown < shown.ModelCount {
			continue
		}
		row := &SidecarProviderKeyModelRow{
			Key: model.Id, Title: sidecarShownText(cmp.Or(model.Title, model.Id)), WindowTokenCount: window, WindowAssumed: assumed,
			Chosen: taken != nil, CanChoose: model.Fit != sidecar.ProviderKeyFitNo,
		}
		row.setPrice(price)
		if taken != nil && 0 < taken.window {
			row.WindowTokenCount, row.WindowAssumed = taken.window, false
		}
		if taken != nil && taken.price != nil {
			row.PriceKnown, row.PriceIsPersons = true, true
			row.InputNanoUsd, row.OutputNanoUsd = taken.price.InputNanoUsdPerMillion, taken.price.OutputNanoUsdPerMillion
		}
		if row.PriceKnown {
			row.InputText, row.OutputText = sidecarUsdText(row.InputNanoUsd), sidecarUsdText(row.OutputNanoUsd)
		}
		shown.Models.Add(row)
	}
	shown.MoreModels = self.modelsShown < shown.ModelCount
}

func sidecarProviderKeyModelHas(model *sidecar.ProviderKeyListed, words []string) bool {
	if len(words) == 0 {
		return true
	}
	said := strings.ToLower(model.Id + "\n" + model.Title)
	return !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(said, word) })
}
