//go:build !ios_extension && !js

package sdk

import (
	"context"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// Why URnetwork offers no model, by whose rules, and the ways in the core's order. A reason or a way that this version
// does not know never becomes another one.
func TestSidecarNoModelOfTheCore(t *testing.T) {
	if sidecarNoModelOf(nil) != nil || sidecarNoModelOf(&sidecar.InferModelsListing{}) != nil {
		t.Fatal("a person with a model has none")
	}
	for _, test := range []struct {
		why   string
		rules string
		whyId string
	}{
		{sidecar.InferNoModelNoneYet, "", SidecarNoModelNoneYet},
		{sidecar.InferNoModelRules, sidecar.InferNoModelRulesNetwork, SidecarNoModelNetworkRules},
		{sidecar.InferNoModelRules, sidecar.InferNoModelRulesPerson, SidecarNoModelOwnSettings},
		{sidecar.InferNoModelUnread, "", SidecarNoModelUnread},
		{"a later reason", "", SidecarNoModelUnread},
	} {
		shown := sidecarNoModelOf(&sidecar.InferModelsListing{NoModel: &sidecar.InferNoModel{Why: test.why, Rules: test.rules}})
		if shown.WhyId != test.whyId || shown.Ways.Len() != 0 {
			t.Errorf("%s %s: %+v", test.why, test.rules, shown)
		}
	}

	shown := sidecarNoModelOf(&sidecar.InferModelsListing{
		Entries: []*sidecar.InferModelsEntry{{Name: "qwen-4b-q4", Names: []string{"qwen-4b-q4"}, Alias: "qwen-4b", Kind: sidecar.InferCatalogKindLocal}},
		NoModel: &sidecar.InferNoModel{Why: sidecar.InferNoModelNoneYet, Ways: []*sidecar.InferNoModelWay{
			{Way: sidecar.InferNoModelWayDownload, Model: "qwen-4b-q4", ByteCount: 2_500_000_000, PackedByteCount: 800_000_000, Started: true},
			{Way: "a later way"}, nil,
			{Way: sidecar.InferNoModelWayPlans}, {Way: sidecar.InferNoModelWayComputer},
		}},
	})
	if shown.Ways.Len() != 3 {
		t.Fatalf("%d ways", shown.Ways.Len())
	}
	download := shown.Ways.Get(0)
	connect.AssertEqual(t, *download, SidecarNoModelWay{
		WayId: SidecarNoModelWayDownload, Model: "qwen-4b-q4", ModelName: sidecarModelShownName(nil, "qwen-4b"), ByteCount: 3_300_000_000, Started: true,
	})
	connect.AssertEqual(t, []string{shown.Ways.Get(1).WayId, shown.Ways.Get(2).WayId}, []string{SidecarNoModelWayPlans, SidecarNoModelWayComputer})
}

// The picker says it for as long as its last answer does, and the composer only where no session is open.
func TestSidecarNoModelIsShown(t *testing.T) {
	none := &sidecar.InferNoModel{Why: sidecar.InferNoModelNoneYet, Ways: []*sidecar.InferNoModelWay{{Way: sidecar.InferNoModelWayPlans}}}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelsSource()
		source.listings["files"] = &sidecar.InferModelsListing{Picker: testModelPicker("files"), NoModel: none}
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		connect.AssertEqual(t, vc.GetSnapshot().NoModel.WhyId, SidecarNoModelNoneYet)
		source.update(func(source *testModelsSource) {
			source.listings["files"] = &sidecar.InferModelsListing{Picker: testModelPicker("files", testOwnModel())}
		})
		source.changed()
		sidecarViewSettle()
		if vc.GetSnapshot().NoModel != nil {
			t.Fatal("a person who got a model reads that there is none")
		}
	})

	state := &sidecarBotRunState{}
	if state.shownNoModel() != nil {
		t.Fatal("says there is no model before the models were read")
	}
	state.models = testCoreModels(func(settings *sidecar.InferModelsSettings, listing *sidecar.InferModelsListing) {
		listing.Entries, listing.NoModel = nil, none
	})
	if shown := state.shownNoModel(); shown == nil || shown.Ways.Get(0).WayId != SidecarNoModelWayPlans {
		t.Fatalf("the composer shows %+v", shown)
	}
	state.session = &sidecarBotRunAgent{runId: "run"}
	if state.shownNoModel() != nil {
		t.Fatal("an open session says that the person has no model")
	}
}
