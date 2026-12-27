//go:build !ios_extension && !js

package sdk

// The privacy tier on the rows of the other screens: as the core says it, and none
// where it says none. Nothing here works one out from a label or a kind.

import (
	"context"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

func testTierRow(name string, tier sidecar.ModelTier, refused sidecar.ComputeModelRule) *sidecar.InferPickerRow {
	return testModelRow(testModelEntry(name, "tee", "A1", func(entry *sidecar.InferModelsEntry) {
		entry.Tier, entry.RefusedBy = tier, refused
	}), func(row *sidecar.InferPickerRow) { row.Tier = tier })
}

// The picker's rows stand by their tier, the most private first. A model of a tier
// that is off is in no list, not even under Show all, and is counted by the line of
// the tiers alone.
func TestSidecarModelPickerStandsByTiers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelsSource(
			testTierRow("open", sidecar.ModelTierNotPrivate, ""), testTierRow("light", sidecar.ModelTierLight, sidecar.ComputeModelRuleTier),
			testTierRow("closed", sidecar.ModelTierEnterprise, ""), testTierRow("open-too", sidecar.ModelTierNotPrivate, ""),
		)
		source.listings["chat"].TiersOff = []sidecar.ModelTier{sidecar.ModelTierLight}
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("chat"))
		vc.SetShowAll(true)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		shown := []string{}
		for _, row := range snapshot.Rows.getAll() {
			shown = append(shown, row.Key+" "+row.TierId+" "+row.Group)
		}
		connect.AssertEqual(t, shown, []string{"closed enterprise enterprise", "open not_private not_private", "open-too not_private not_private"})
		connect.AssertEqual(t, []int{snapshot.TiersOffCount, snapshot.HiddenCount}, []int{1, 0})
	})
}

// An older daemon says no tier: its rows keep their order and their places, and have
// no pill, whatever their label is.
func TestSidecarModelPickerWithoutTiers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelsSource(testTierRow("b", "", ""), testTierRow("a", "", ""))
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("chat"))
		sidecarViewSettle()
		rows := vc.GetSnapshot().Rows.getAll()
		connect.AssertEqual(t, []string{rows[0].Key, rows[0].TierId, rows[0].Group}, []string{"b", "", SidecarModelGroupTee})
		connect.AssertEqual(t, sidecarModelTierIdOf("friends"), "")
	})
}

// The settings of now hold for a model that the last listing still offers.
func TestSidecarModelTierOffBySettings(t *testing.T) {
	light, older := testModelEntry("light", "tee", "AP", func(entry *sidecar.InferModelsEntry) { entry.Tier = sidecar.ModelTierLight }), testModelEntry("older", "direct", "none")
	settings := &sidecar.InferModelsSettings{}
	connect.AssertEqual(t, []bool{sidecarModelTierIsOff(light, settings), sidecarModelTierIsOff(older, settings)}, []bool{false, false})
	settings.Tiers = []sidecar.ModelTier{sidecar.ModelTierEnterprise}
	connect.AssertEqual(t, []bool{sidecarModelTierIsOff(light, settings), sidecarModelTierIsOff(older, settings)}, []bool{true, true})
	settings.Tiers, settings.NetworkTiers = nil, []sidecar.ModelTier{sidecar.ModelTierEnterprise, sidecar.ModelTierLight}
	connect.AssertEqual(t, []bool{sidecarModelTierIsOff(light, settings), sidecarModelTierIsOff(older, settings)}, []bool{false, true})
	connect.AssertEqual(t, sidecarModelTiersOffOf(settings), []string{SidecarModelTierNotPrivate})
	connect.AssertEqual(t, sidecarModelTiersOffOf(&sidecar.InferModelsSettings{Tiers: []sidecar.ModelTier{}}), []string{"enterprise", "light", "not_private"})
}

// A message to an open session is held for whose switch it is.
func TestSidecarBotRunHoldsForATier(t *testing.T) {
	for _, test := range []struct {
		change func(settings *sidecar.InferModelsSettings)
		hold   string
	}{
		{change: func(settings *sidecar.InferModelsSettings) {}, hold: SidecarBotHoldReview},
		{change: func(settings *sidecar.InferModelsSettings) {
			settings.Tiers = []sidecar.ModelTier{sidecar.ModelTierEnterprise, sidecar.ModelTierLight}
		}, hold: SidecarBotHoldTierOff},
		{change: func(settings *sidecar.InferModelsSettings) {
			settings.NetworkTiers = []sidecar.ModelTier{sidecar.ModelTierEnterprise}
		}, hold: SidecarBotHoldTeamTierOff},
		{change: func(settings *sidecar.InferModelsSettings) { settings.McpReadRule = sidecar.ComputeModelRuleTier }, hold: SidecarBotHoldTierOff},
	} {
		models := testCoreModels(func(settings *sidecar.InferModelsSettings, listing *sidecar.InferModelsListing) {
			test.change(settings)
		})
		state := &sidecarBotRunState{models: models, modelsCurrent: true}
		state.next.Model = "harness/claude/opus"
		connect.AssertEqual(t, state.holdReason(), test.hold)
	}
}

// An answer keeps the tier that its own call had. A later call of the same model
// with another changes the answer it is of alone.
func TestSidecarThreadAnswerHasItsTier(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"attestation","model":"m","label":"AP","tier":"light","provider":"chutes","holder":"Example Hosting"}`,
		`{"type":"message_end","message":{"role":"assistant","model":"m","content":[{"type":"text","text":"one"}]}}`,
		`{"type":"message_start","message":{"role":"assistant","content":[]}}`,
		`{"type":"attestation","model":"m","label":"none","tier":"a new one"}`,
		`{"type":"message_end","message":{"role":"assistant","model":"m","content":[{"type":"text","text":"two"}]}}`,
	)
	rows := sidecarThreadRowsOf(live, SidecarThreadStatus)
	first, second := rows[0].Status, rows[1].Status
	connect.AssertEqual(t, []string{first.TierId, first.ProviderName, first.HolderText}, []string{SidecarModelTierLight, "Chutes", "Example Hosting"})
	connect.AssertEqual(t, []string{second.TierId, second.ProviderName, second.HolderText}, []string{"", "", ""})
}

// A search card has the pill of who answered it.
func TestSidecarThreadSearchHasItsTier(t *testing.T) {
	search := func(details string) *SidecarThreadSearch {
		live := foldSidecarThread(
			`{"type":"tool_execution_start","toolCallId":"s1","toolName":"web_search","args":{"objective":"a"}}`,
			`{"type":"tool_execution_end","toolCallId":"s1","toolName":"web_search","result":{"content":[],"details":{"kind":"web_search","results":[]`+details+`}},"isError":false}`,
		)
		return sidecarThreadRowsOf(live, SidecarThreadTool)[0].Tool.Search
	}
	said := search(`,"tier":"not_private","disclosure":{"id":"search:parallel","version":3}`)
	connect.AssertEqual(t, []string{said.TierId, said.ProviderName}, []string{SidecarModelTierNotPrivate, sidecarModelProviderName("parallel")})
	light := search(`,"engine":"brave","tier":"light","disclosure":{"id":"search:brave","version":1}`)
	connect.AssertEqual(t, []string{light.TierId, light.ProviderName}, []string{SidecarModelTierLight, "Brave"})
	older := search("")
	connect.AssertEqual(t, []string{older.TierId, older.ProviderName}, []string{"", ""})
}

// A run that waits for the page asks for the page, with nothing to acknowledge in
// the request itself.
func TestSidecarRunRequestOfTheTiersPage(t *testing.T) {
	request := &sidecar.HarnessUiRequest{Id: "1", Method: sidecar.HarnessUiDisclosure, DisclosureId: sidecar.ComputeDisclosureIdModelTiers, DisclosureVersion: 2}
	connect.AssertEqual(t, sidecarRunRequestAskedOf(request).kind, SidecarRunRequestModelTiers)
	request.DisclosureId = "support:urnetwork"
	connect.AssertEqual(t, sidecarRunRequestAskedOf(request).kind, SidecarRunRequestDisclosure)

	paid := sidecarRunRequestAskedOf(&sidecar.HarnessUiRequest{
		Id: "2", Method: sidecar.HarnessUiSelect, Options: []string{"a", "b"}, Purpose: sidecar.HarnessUiPurposePaidModel,
		Facts: &sidecar.HarnessUiFacts{Prices: []sidecar.HarnessUiPrice{{Option: "a", Model: "a", Tier: sidecar.ModelTierLight}, {Option: "b", Model: "b"}}},
	})
	connect.AssertEqual(t, []string{paid.options[0].TierId, paid.options[1].TierId}, []string{SidecarModelTierLight, ""})
}

// A mentor's terms name both tiers.
func TestSidecarMentorTermsHaveTheirTiers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestMentorSource()
		source.rows[0].Tier, source.rows[2].Tier = sidecar.ModelTierLight, sidecar.ModelTierNotPrivate
		vc := &SidecarMentorViewController{source: source}
		agent, _ := source.agent(ownerCtx, "")
		mentors, _ := source.mentors(ownerCtx)
		picker, _ := source.picker(ownerCtx, "chat")
		read := &sidecarMentorRead{agent: agent, mentors: mentors, picker: picker}
		review, err := vc.termsOf(ownerCtx, read, "large")
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, []string{review.shown.TierId, review.shown.WorkerTierId}, []string{SidecarModelTierNotPrivate, SidecarModelTierLight})
		connect.AssertEqual(t, read.suggestion().TierId, SidecarModelTierNotPrivate)
	})
}

// The composer's model has the pill that the list gives it, and one that the list
// says none of has none.
func TestSidecarBotRunModelHasItsTier(t *testing.T) {
	models := testCoreModels(func(settings *sidecar.InferModelsSettings, listing *sidecar.InferModelsListing) {
		for _, entry := range listing.Entries {
			if entry != nil && entry.Name == "tinfoil-gpt-oss-high" {
				entry.Tier = sidecar.ModelTierEnterprise
			}
		}
	})
	for name, tierId := range map[string]string{"tinfoil-gpt-oss-high": SidecarModelTierEnterprise, "qwen-4b": "", "trusted-high": "", "gone": ""} {
		state := &sidecarBotRunState{models: models, modelsCurrent: true}
		state.next.Model = name
		if shown := state.shownModel(); shown == nil || shown.TierId != tierId {
			t.Errorf("%s is shown as %+v", name, shown)
		}
	}
}

// A daemon from before the tiers passes over a change of them. That is a change that
// failed, never one that shows as made.
func TestSidecarModelTiersNeedTheDaemonsWord(t *testing.T) {
	daemon := newTestModelsDaemon(nil)
	tiers := []sidecar.ModelTier{sidecar.ModelTierLight, sidecar.ModelTierEnterprise}
	change := &sidecar.InferModelsChange{Tiers: &tiers}
	if err := sidecarSetModels(t.Context(), nil, daemon, change); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, daemon.key.Tiers, tiers)
	daemon.beforeTiers, daemon.key.Tiers = true, nil
	if err := sidecarSetModels(t.Context(), nil, daemon, change); err == nil {
		t.Fatal("a change that the daemon passed over was taken as made")
	}
}
