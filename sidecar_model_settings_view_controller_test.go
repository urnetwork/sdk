//go:build !ios_extension && !js

package sdk

// The models settings over a source that is not real. Ported from the settings
// of Android's ModelsScreenModelTest, and from its ModelsPlacementTest,
// ModelsReadRuleTest, ModelExitsTest, ModelExitsScreenModelTest and
// ModelExitsFirstPathTest, which this replaces.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

type testModelSettingsApp struct {
	*sidecarTestApp[SidecarModelSettingsSnapshot]
}

func (self *testModelSettingsApp) ModelSettingsViewChanged() {
	self.changed()
}

// The bound of allowed names is small, so a few models pass it: the three names
// of one and the one of another fill it.
func openTestModelSettings(ctx context.Context, t *testing.T, source *testModelsSource) (*SidecarModelSettingsViewController, *testModelSettingsApp) {
	t.Helper()
	settings := defaultSidecarModelSettingsViewSettings()
	settings.AllowMaxCount = 4
	vc := newSidecarModelSettingsViewController(ctx, source, settings)
	app := &testModelSettingsApp{sidecarTestApp: &sidecarTestApp[SidecarModelSettingsSnapshot]{
		t: t, since: vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarModelSettingsSnapshot) int64 { return snapshot.Version },
	}}
	sub := vc.AddListener(app)
	t.Cleanup(func() {
		sub.Close()
		vc.Close()
		app.checkGiven()
	})
	vc.Start()
	synctest.Wait()
	return vc, app
}

func testLocalModel(name string, state sidecar.InferPullFileState) *sidecar.InferModelsEntry {
	return testModelEntry(name, "local", "local", func(entry *sidecar.InferModelsEntry) {
		entry.Local = &sidecar.InferModelsLocal{ByteCount: 600_000_000, State: state}
	})
}

// Six models: two of this device, three of other companies that run, and one
// that this network has no plan for.
func newTestModelSettingsSource(settings *sidecar.InferModelsSettings) *testModelsSource {
	source := newTestModelsSource(testOwnModel(), testModelPair())
	source.listings[""] = &sidecar.InferModelsListing{Recommended: "gemma-3-4b", Entries: []*sidecar.InferModelsEntry{
		testLocalModel("gemma-3-4b", sidecar.InferPullFileAbsent),
		testLocalModel("gemma-3-1b", sidecar.InferPullFileWhole),
		testQwen(),
		testModelEntry("nearai-glm-5", "tee", "AP", func(entry *sidecar.InferModelsEntry) { entry.Provider = "nearai" }),
		testModelEntry("openrouter-kimi-k3", "direct", "none", func(entry *sidecar.InferModelsEntry) { entry.Provider = "openrouter" }),
		testModelEntry("chutes-deepseek-v4", "tee", "A2", func(entry *sidecar.InferModelsEntry) {
			entry.Provider, entry.Unavailable = "chutes", "Not on this network's plan"
		}),
	}}
	source.settingsRead = settings
	return source
}

func testSettingsOf(settings sidecar.InferModelsSettings) *sidecar.InferModelsSettings {
	settings.Placement = true
	if settings.Default == "" {
		settings.Default = "chutes-qwen3.8-27b"
	}
	return &settings
}

func TestSidecarModelSettingsOpenWithOneReadOfEach(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelSettingsSource(testSettingsOf(sidecar.InferModelsSettings{Picks: map[string]string{
			"files": "local+mentor:expert", "ops": "gone-model", "build": "google-gemini@01hx",
		}}))
		source.shares = []*sidecar.InferCacheShare{{Model: "chutes-qwen3.8-27b", InputTokens: 9_000, CachedTokens: 7_001}, {Model: "other", InputTokens: 1, CachedTokens: 2}}
		vc, _ := openTestModelSettings(ownerCtx, t, source)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.ModelsRead.State, SidecarReadContent)
		connect.AssertEqual(t, []int{source.counted("settings"), source.counted("models:"), source.counted("models:files"), source.counted("exits")}, []int{1, 1, 0, 0})
		connect.AssertEqual(t, snapshot.Picks.Len(), 7)
		chat, files, ops := snapshot.Picks.Get(0), snapshot.Picks.Get(4), snapshot.Picks.Get(5)
		connect.AssertEqual(t, []any{chat.Task, chat.Uses, chat.Worker, chat.Unavailable}, []any{"chat", SidecarModelUsesDefault, "Qwen3.8 27B", false})
		connect.AssertEqual(t, []any{files.Uses, files.Worker, files.Mentor, files.Role}, []any{SidecarModelUsesPick, "local", "expert", "mentor"})
		connect.AssertEqual(t, ops.Unavailable, true)
		connect.AssertEqual(t, snapshot.DefaultModel.Efforts.getAll(), []string{"low", "medium", "high"})
		connect.AssertEqual(t, snapshot.DefaultModel.Effort, "medium")
		// a count that can't be right is not shown
		connect.AssertEqual(t, snapshot.CacheRows.Len(), 1)
		connect.AssertEqual(t, snapshot.CacheRows.Get(0).CachedBasisPoints, int64(7_778))
		connect.AssertEqual(t, snapshot.CacheRows.Get(0).Name, "Qwen3.8 27B")
		connect.AssertEqual(t, snapshot.CacheRows.Get(0).FullNames.getAll(), []string{"chutes-qwen3.8-27b"})

		// without a pick or a default this device's own model runs
		source.update(func(source *testModelsSource) { source.settingsRead = &sidecar.InferModelsSettings{} })
		vc.Refresh()
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.DefaultModel.Uses, snapshot.DefaultModel.Name, snapshot.DefaultModel.Local}, []any{SidecarModelUsesOwn, "Gemma 3 4B", true})
		connect.AssertEqual(t, snapshot.Picks.Get(4).Uses, SidecarModelUsesOwn)
	})
}

// A failed read keeps what is shown, and settings that contradict themselves are
// never read as no rule.
func TestSidecarModelSettingsFailures(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		private := []sidecar.ModelTier{sidecar.ModelTierEnterprise, sidecar.ModelTierLight}
		source := newTestModelSettingsSource(testSettingsOf(sidecar.InferModelsSettings{Tiers: private, McpReadRule: sidecar.ComputeModelRuleTier}))
		vc, _ := openTestModelSettings(ownerCtx, t, source)
		connect.AssertEqual(t, []any{vc.GetSnapshot().TiersOffCount, vc.GetSnapshot().TeamTeeOnly}, []any{1, false})
		for _, settings := range []*sidecar.InferModelsSettings{
			nil,
			{McpReadRule: sidecar.ComputeModelRuleTier},
			{Unreadable: true, McpReadRule: sidecar.ComputeModelRuleFloor},
			{Tiers: private, McpReadRule: "on"},
			{Placement: true, Residency: json.RawMessage(`{"allow":["US"],"deny":["DE"]}`)},
			{Placement: true, Residency: json.RawMessage(`"EU"`)},
			{Placement: true, NetworkResidency: json.RawMessage(`{"deny":[]}`)},
		} {
			source.update(func(source *testModelsSource) { source.settingsRead = settings })
			vc.Refresh()
			sidecarViewSettle()
			snapshot := vc.GetSnapshot()
			connect.AssertEqual(t, snapshot.Read.Stale, SidecarStaleRefreshFailed)
			connect.AssertEqual(t, snapshot.TiersOffCount, 1)
		}
		// what a team keeps to is its rule whatever the person's is
		source.update(func(source *testModelsSource) {
			source.settingsRead = &sidecar.InferModelsSettings{Tiers: private, McpReadRule: sidecar.ComputeModelRuleFloor}
		})
		vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().TeamTeeOnly, true)

		source.update(func(source *testModelsSource) {
			source.settingsRead = &sidecar.InferModelsSettings{Unreadable: true, Placement: true}
		})
		vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, []bool{vc.GetSnapshot().Unreadable, vc.GetSnapshot().CanChange}, []bool{true, false})
		vc.SetCacheLonger("off")
		vc.SetDefault("gemma-3-1b", "")
		vc.SetResidencyRule(SidecarModelResidencyCustodian)
		vc.SaveResidency()
		vc.EditAllowed()
		vc.AllowEvery()
		vc.OpenReset()
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("set"), 0)
		connect.AssertEqual(t, vc.GetSnapshot().Reset == nil, true)

		source.update(func(source *testModelsSource) { source.left = true })
		connect.AssertEqual(t, vc.GetSnapshot().Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, vc.GetSnapshot().Picks.Len(), 0)
	})
}

// The default is only a model this device may use: allowed, usable and whole
// here. An effort is the name of the model at it.
func TestSidecarModelSettingsDefault(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelSettingsSource(testSettingsOf(sidecar.InferModelsSettings{Allow: []string{"chutes-*", "nearai-glm-5", "gemma-*"}}))
		vc, _ := openTestModelSettings(ownerCtx, t, source)
		for _, name := range []string{"openrouter-kimi-k3", "chutes-deepseek-v4", "gemma-3-4b"} {
			vc.SetDefault(name, "")
			sidecarViewSettle()
			connect.AssertEqual(t, vc.GetSnapshot().ErrorId, SidecarModelErrorRefused)
		}
		vc.SetDefault("unknown", "")
		vc.SetDefault("chutes-qwen3.8-27b", "max")
		vc.SetDefault("chutes-qwen3.8-27b", "medium")
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("set"), 0)
		for _, test := range []struct {
			name    string
			effort  string
			chosen  string
			atLevel string
		}{
			{name: "nearai-glm-5", chosen: "nearai-glm-5"},
			{name: "gemma-3-1b", chosen: "gemma-3-1b"},
			{name: "chutes-qwen3.8-27b", effort: "high", chosen: "chutes-qwen3.8-27b-high", atLevel: "high"},
			{name: "qwen3.8-27b", effort: "medium", chosen: "chutes-qwen3.8-27b", atLevel: "medium"},
		} {
			vc.SetDefault(test.name, test.effort)
			sidecarViewSettle()
			connect.AssertEqual(t, *source.changes[len(source.changes)-1].Default, test.chosen)
			connect.AssertEqual(t, vc.GetSnapshot().DefaultModel.Effort, test.atLevel)
			connect.AssertEqual(t, vc.GetSnapshot().ErrorAct, "")
		}
		connect.AssertEqual(t, source.counted("set"), 4)
	})
}

func TestSidecarModelSettingsSwitches(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelSettingsSource(testSettingsOf(sidecar.InferModelsSettings{CacheLonger: "auto", CacheLongerLine: "Where it pays"}))
		vc, _ := openTestModelSettings(ownerCtx, t, source)
		connect.AssertEqual(t, vc.GetSnapshot().CanSetCache, true)
		vc.SetCacheLonger("always")
		vc.SetCacheLonger("auto")
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("set"), 0)
		// the choice shows as it was set at once
		source.update(func(source *testModelsSource) { source.delay = time.Second })
		vc.SetCacheLonger("off")
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().CacheLonger, "off")
		sidecarViewSettle()
		off := "off"
		connect.AssertEqual(t, source.changes, []*sidecar.InferModelsChange{{CacheLonger: &off}})
		// and goes back when it was not saved
		source.update(func(source *testModelsSource) { source.setErr = errors.New("refused") })
		vc.SetCacheLonger("auto")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().CacheLonger, "off")
		connect.AssertEqual(t, vc.GetSnapshot().ErrorAct, SidecarModelActCache)

		// an older daemon says neither the choice nor what it does
		for _, settings := range []*sidecar.InferModelsSettings{{}, {CacheLonger: "off"}, {CacheLonger: "maybe", CacheLongerLine: "Something"}} {
			source.update(func(source *testModelsSource) { source.settingsRead, source.setErr = settings, nil })
			vc.Refresh()
			sidecarViewSettle()
			vc.SetCacheLonger("auto")
			vc.SetResidencyRule(SidecarModelResidencyCustodian)
			vc.SaveResidency()
			sidecarViewSettle()
			connect.AssertEqual(t, vc.GetSnapshot().CanSetCache, false)
			connect.AssertEqual(t, vc.GetSnapshot().Residency == nil, true)
		}
		connect.AssertEqual(t, len(source.changes), 2)
	})
}

// Who web searches may go to (decision 1498): the row's choices with their prices, those of the team's rule and of the
// catalog that can't be chosen, a choice sent at once, and no row from an older daemon or where nothing is offered.
func TestSidecarModelSettingsSearchEngine(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		both := []sidecar.InferModelsSearchEntry{
			{Name: "search/brave/context", Provider: "brave", UsdPerSearch: "0.006", Tier: sidecar.ModelTierLight},
			{Name: "search/parallel/fast", Provider: "parallel", UsdPerSearch: "0.012", Tier: sidecar.ModelTierNotPrivate}, {Name: "search/parallel/turbo", Provider: "parallel", UsdPerSearch: "0.024", Tier: sidecar.ModelTierNotPrivate},
		}
		source := newTestModelSettingsSource(testSettingsOf(sidecar.InferModelsSettings{SearchEngine: "auto"}))
		source.listings[""].Search = both
		vc, _ := openTestModelSettings(ownerCtx, t, source)
		sidecarViewSettle()
		rows := func() []string {
			lines := []string{}
			for _, row := range vc.GetSnapshot().SearchEngines.getAll() {
				lines = append(lines, strings.Join([]string{row.Id, row.Name, row.UsdPerSearch, row.TierId, row.StateId}, "|"))
			}
			return lines
		}
		connect.AssertEqual(t, vc.GetSnapshot().SearchEngine, SidecarModelSearchEngineAuto)
		connect.AssertEqual(t, rows(), []string{"auto||||", "brave|Brave|0.006|light|", "parallel|Parallel|0.012|not_private|"})
		vc.SetSearchEngine("auto")
		vc.SetSearchEngine("other")
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("set"), 0)
		vc.SetSearchEngine(SidecarModelSearchEngineParallel)
		sidecarViewSettle()
		parallel := "parallel"
		connect.AssertEqual(t, source.changes, []*sidecar.InferModelsChange{{SearchEngine: &parallel}})
		connect.AssertEqual(t, vc.GetSnapshot().SearchEngine, SidecarModelSearchEngineParallel)
		// and goes back when it was not saved
		source.update(func(source *testModelsSource) { source.setErr = errors.New("refused") })
		vc.SetSearchEngine(SidecarModelSearchEngineAuto)
		sidecarViewSettle()
		connect.AssertEqual(t, []any{vc.GetSnapshot().SearchEngine, vc.GetSnapshot().ErrorAct}, []any{SidecarModelSearchEngineParallel, SidecarModelActSearch})

		for _, c := range []struct {
			settings sidecar.InferModelsSettings
			search   []sidecar.InferModelsSearchEntry
			rows     []string
			// Brave can't be chosen
			held bool
		}{
			{settings: sidecar.InferModelsSettings{SearchEngine: "auto", NetworkSearchEngines: []string{"parallel"}}, search: both,
				rows: []string{"auto||||", "brave|Brave|0.006|light|team_off", "parallel|Parallel|0.012|not_private|"}, held: true},
			{settings: sidecar.InferModelsSettings{SearchEngine: "parallel"}, search: both[1:],
				rows: []string{"auto||||", "brave|Brave|||not_offered", "parallel|Parallel|0.012|not_private|"}, held: true},
			// one that a newer app chose stays shown
			{settings: sidecar.InferModelsSettings{SearchEngine: "other"}, search: both,
				rows: []string{"auto||||", "brave|Brave|0.006|light|", "parallel|Parallel|0.012|not_private|", "other|other|||not_offered"}},
			// each company goes by its own privacy tier (decision 1557): Parallel is out with Not private off, and Brave with
			// Privacy light off
			{settings: sidecar.InferModelsSettings{SearchEngine: "parallel", SearchEnginesOff: map[string]sidecar.ModelTier{"parallel": sidecar.ModelTierNotPrivate}}, search: both,
				rows: []string{"auto||||", "brave|Brave|0.006|light|", "parallel|Parallel|0.012|not_private|tier_off"}},
			{settings: sidecar.InferModelsSettings{SearchEngine: "auto", SearchEnginesOff: map[string]sidecar.ModelTier{"brave": sidecar.ModelTierLight, "parallel": sidecar.ModelTierNotPrivate}}, search: both,
				rows: []string{"auto||||", "brave|Brave|0.006|light|tier_off", "parallel|Parallel|0.012|not_private|tier_off"}, held: true},
			{settings: sidecar.InferModelsSettings{SearchEngine: "auto"}, rows: []string{}, held: true},
			{settings: sidecar.InferModelsSettings{}, search: both, rows: []string{}, held: true},
		} {
			count := source.counted("set")
			source.update(func(source *testModelsSource) {
				listing := *source.listings[""]
				listing.Search = c.search
				source.listings[""], source.settingsRead, source.setErr = &listing, testSettingsOf(c.settings), nil
			})
			vc.Refresh()
			sidecarViewSettle()
			connect.AssertEqual(t, rows(), c.rows)
			if c.held {
				vc.SetSearchEngine(SidecarModelSearchEngineBrave)
				sidecarViewSettle()
				connect.AssertEqual(t, source.counted("set"), count)
			}
		}
	})
}

func TestSidecarModelResidencyReadsAsTheCoreWritesIt(t *testing.T) {
	for _, test := range []struct {
		raw    string
		rule   string
		places []string
	}{
		{raw: "", rule: SidecarModelResidencyAnywhere}, {raw: `"anywhere"`, rule: SidecarModelResidencyAnywhere},
		{raw: `"custodian"`, rule: SidecarModelResidencyCustodian},
		{raw: `{"allow":["US","EU/EEA"]}`, rule: SidecarModelResidencyAllow, places: []string{"EU/EEA", "US"}},
		{raw: `{"deny":["DE"]}`, rule: SidecarModelResidencyDeny, places: []string{"DE"}},
	} {
		residency, err := sidecarModelResidencyOf(json.RawMessage(test.raw))
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, residency, &sidecarModelResidency{rule: test.rule, places: test.places})
	}
	for _, raw := range []string{`{"allow":["US"],"deny":["DE"]}`, `{"deny":[]}`, `"EU"`, `{"allow":[1]}`, `{"allow":["US","US"]}`, `{"allow":["us"]}`, `{"allow":["U.S."]}`, `[]`} {
		if _, err := sidecarModelResidencyOf(json.RawMessage(raw)); err == nil {
			t.Fatalf("%s read as a rule", raw)
		}
	}
	places := sidecarModelPlaces()
	connect.AssertEqual(t, places[0], SidecarModelPlaceEurope)
	connect.AssertEqual(t, 200 < len(places), true)
	for _, place := range []string{"US", "DE", "NZ"} {
		connect.AssertEqual(t, slices.Contains(places, place), true)
	}
	connect.AssertEqual(t, slices.Contains(places, "UK"), false)
}

// Where models may run is a draft until Save, which sends the one rule.
func TestSidecarModelSettingsResidency(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelSettingsSource(testSettingsOf(sidecar.InferModelsSettings{NetworkResidency: json.RawMessage(`"custodian"`)}))
		vc, _ := openTestModelSettings(ownerCtx, t, source)
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Residency.Rule, SidecarModelResidencyAnywhere)
		connect.AssertEqual(t, snapshot.TeamResidency.Rule, SidecarModelResidencyCustodian)
		// what a rule turns off, each company once
		connect.AssertEqual(t, snapshot.UnnamedHolders.getAll(), []string{"Chutes", "nearai"})
		connect.AssertEqual(t, snapshot.NoTeeProviders.getAll(), []string{"openrouter"})
		connect.AssertEqual(t, snapshot.Places.getAll(), sidecarModelPlaces())

		vc.SetResidencyRule(SidecarModelResidencyAllow)
		vc.SaveResidency()
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []bool{snapshot.ResidencyChanged, snapshot.CanSaveResidency}, []bool{true, false})
		for _, place := range []string{"US", "EU/EEA", "UK", "US", "DE"} {
			vc.SetResidencyPlace(place, true)
		}
		vc.SetResidencyPlace("DE", false)
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Residency.Places.getAll(), []string{"EU/EEA", "US"})
		connect.AssertEqual(t, snapshot.ResidencySaved.Rule, SidecarModelResidencyAnywhere)
		connect.AssertEqual(t, []any{snapshot.CanSaveResidency, source.counted("set")}, []any{true, 0})

		source.update(func(source *testModelsSource) { source.setErr = &sidecarReadError{offline: true} })
		vc.SaveResidency()
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []string{snapshot.ErrorAct, snapshot.ErrorId}, []string{SidecarModelActResidency, SidecarModelErrorOffline})
		connect.AssertEqual(t, snapshot.CanSaveResidency, true)
		source.update(func(source *testModelsSource) { source.setErr = nil })
		vc.SaveResidency()
		vc.SaveResidency()
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.changes), 2)
		connect.AssertEqual(t, string(source.changes[1].Residency), `{"allow":["EU/EEA","US"]}`)
		connect.AssertEqual(t, vc.GetSnapshot().ResidencyChanged, false)

		vc.SetResidencyRule("everywhere")
		vc.SaveResidency()
		vc.CancelResidency()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Residency.Rule, SidecarModelResidencyAllow)
		vc.SetResidencyRule(SidecarModelResidencyAnywhere)
		vc.SaveResidency()
		sidecarViewSettle()
		connect.AssertEqual(t, string(source.changes[2].Residency), `"anywhere"`)
		connect.AssertEqual(t, len(source.changes), 3)
	})
}

// A rule can name codes that aren't offered to choose ("SU"). It reads as it is,
// each code is shown and can be taken off, and the rule can be changed and saved
// in every other way with them in it.
func TestSidecarModelSettingsResidencyKeepsAPlaceThatIsNotOffered(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		count := len(sidecarModelPlaces())
		for _, code := range []string{
			"AC", "AN", "CP", "CQ", "CS", "DG", "EA", "EZ", "FQ", "IC", "NT", "PC", "SU", "TA", "UN", "YU",
			// one that stands for another country was never offered
			"UK",
		} {
			connect.AssertEqual(t, slices.Contains(sidecarModelPlaces(), code), false)
			for _, rule := range []string{SidecarModelResidencyAllow, SidecarModelResidencyDeny} {
				ruleOf := func(places ...string) string {
					slices.Sort(places)
					raw, err := json.Marshal(map[string][]string{rule: places})
					connect.AssertEqual(t, err, nil)
					return string(raw)
				}
				source := newTestModelSettingsSource(testSettingsOf(sidecar.InferModelsSettings{Residency: json.RawMessage(ruleOf("US", code))}))
				vc, _ := openTestModelSettings(ownerCtx, t, source)
				snapshot := vc.GetSnapshot()
				connect.AssertEqual(t, snapshot.Residency.Rule, rule)
				connect.AssertEqual(t, snapshot.Residency.Places.Contains(code), true)
				connect.AssertEqual(t, []any{snapshot.Places.Len(), snapshot.Places.Get(count)}, []any{count + 1, code})

				// another place joins it
				vc.SetResidencyPlace("FR", true)
				sidecarViewSettle()
				connect.AssertEqual(t, vc.GetSnapshot().CanSaveResidency, true)
				vc.SaveResidency()
				sidecarViewSettle()
				connect.AssertEqual(t, string(source.changes[0].Residency), ruleOf("FR", "US", code))

				// taken off, put back and taken off again before it is saved
				for _, on := range []bool{false, true, false} {
					vc.SetResidencyPlace(code, on)
					sidecarViewSettle()
					snapshot = vc.GetSnapshot()
					connect.AssertEqual(t, snapshot.Residency.Places.Contains(code), on)
					connect.AssertEqual(t, snapshot.Places.Len(), count+1)
				}
				vc.SaveResidency()
				sidecarViewSettle()
				snapshot = vc.GetSnapshot()
				connect.AssertEqual(t, string(source.changes[1].Residency), ruleOf("FR", "US"))
				connect.AssertEqual(t, []any{len(source.changes), snapshot.ErrorId, snapshot.ResidencyChanged}, []any{2, "", false})

				// it is gone from the list with the rule that named it
				connect.AssertEqual(t, snapshot.Places.getAll(), sidecarModelPlaces())
				vc.SetResidencyPlace(code, true)
				sidecarViewSettle()
				connect.AssertEqual(t, vc.GetSnapshot().Residency.Places.Contains(code), false)
				vc.Close()
			}
		}
		connect.AssertEqual(t, len(sidecarModelPlaces()), count)
	})
}

// The allowed models save each chosen one's every name, or every model. A list
// past the bound is said before Save and is never sent.
func TestSidecarModelSettingsAllowed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelSettingsSource(testSettingsOf(sidecar.InferModelsSettings{Allow: []string{"chutes-qwen3.8-27b", "nearai-glm-5"}}))
		vc, _ := openTestModelSettings(ownerCtx, t, source)
		connect.AssertEqual(t, []any{vc.GetSnapshot().AllowsEvery, vc.GetSnapshot().AllowedCount, vc.GetSnapshot().ModelCount}, []any{false, 2, 6})
		allowed := func() []string {
			names := []string{}
			for _, row := range vc.GetSnapshot().Allow.Rows.getAll() {
				if row.Allowed {
					names = append(names, row.Key)
				}
			}
			return names
		}
		vc.SaveAllowed()
		vc.EditAllowed()
		sidecarViewSettle()
		connect.AssertEqual(t, allowed(), []string{"chutes-qwen3.8-27b", "nearai-glm-5"})
		connect.AssertEqual(t, vc.GetSnapshot().Allow.CanSave, true)
		vc.SetAllowed("gemma-3-1b", true)
		vc.SetAllowed("unknown-model", true)
		vc.SaveAllowed()
		sidecarViewSettle()
		page := vc.GetSnapshot().Allow
		connect.AssertEqual(t, []any{page.NameCount, page.NameMaxCount, page.CanSave}, []any{5, 4, false})
		connect.AssertEqual(t, source.counted("set"), 0)

		// the catalog may give a model more names while it is chosen
		vc.SetAllowed("gemma-3-1b", false)
		wider := testQwen()
		wider.Names = append(slices.Clone(wider.Names), "chutes-qwen3.8-27b-max", "chutes-qwen3.8-27b-min")
		before := source.listings[""]
		source.update(func(source *testModelsSource) {
			source.listings[""] = &sidecar.InferModelsListing{Entries: []*sidecar.InferModelsEntry{wider, before.Entries[3]}}
		})
		vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Allow.NameCount, 6)
		source.update(func(source *testModelsSource) { source.listings[""] = before })
		vc.Refresh()
		sidecarViewSettle()

		source.update(func(source *testModelsSource) { source.setErr = errors.New("refused") })
		vc.SaveAllowed()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().ErrorAct, SidecarModelActAllow)
		connect.AssertEqual(t, allowed(), []string{"chutes-qwen3.8-27b", "nearai-glm-5"})
		source.update(func(source *testModelsSource) { source.setErr = nil })
		vc.SaveAllowed()
		vc.SaveAllowed()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Allow == nil, true)
		connect.AssertEqual(t, *source.changes[1].Allow, []string{"chutes-qwen3.8-27b-low", "chutes-qwen3.8-27b", "chutes-qwen3.8-27b-high", "nearai-glm-5"})
		connect.AssertEqual(t, len(source.changes), 2)

		vc.AllowEvery()
		sidecarViewSettle()
		vc.AllowEvery()
		sidecarViewSettle()
		connect.AssertEqual(t, *source.changes[2].Allow, []string{"*"})
		connect.AssertEqual(t, []any{len(source.changes), vc.GetSnapshot().AllowsEvery, vc.GetSnapshot().AllowedCount}, []any{3, true, 6})
		vc.EditAllowed()
		vc.SetAllowedQuery("chutes qwen")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Allow.Rows.Len(), 1)
		connect.AssertEqual(t, vc.GetSnapshot().Allow.AllowedCount, 6)
		vc.CancelAllowed()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Allow == nil, true)
	})
	connect.AssertEqual(t, defaultSidecarModelSettingsViewSettings().AllowMaxCount, 64)
}

// Reset makes the picks that were shown, in one write. One that changed while
// they were shown is shown again, and nothing is saved.
func TestSidecarModelSettingsReset(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelSettingsSource(testSettingsOf(sidecar.InferModelsSettings{}))
		best := testOwnModel()
		best.Tag = sidecar.PickerTag{Display: "3.2×", Recommended: true}
		chat := &sidecar.InferModelsListing{Picker: testModelPicker("chat", best)}
		source.listings["chat"] = chat
		source.listings["ops"] = &sidecar.InferModelsListing{Picker: testModelPicker("ops", testOwnModel())}
		vc, _ := openTestModelSettings(ownerCtx, t, source)
		vc.OpenReset()
		sidecarViewSettle()
		review := vc.GetSnapshot().Reset
		connect.AssertEqual(t, review.Rows.Len(), 7)
		connect.AssertEqual(t, []string{review.Rows.Get(0).Key, review.Rows.Get(4).Key, review.Rows.Get(5).Key}, []string{"local", "local+mentor:expert", ""})
		connect.AssertEqual(t, review.Rows.Get(4).Disclosures.getAll(), []string{"OpenAI sees what it reviews"})
		vc.ConfirmReset("something else")
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("set"), 0)

		source.update(func(source *testModelsSource) {
			source.listings["files"] = &sidecar.InferModelsListing{Picker: testModelPicker("files", testOwnModel())}
		})
		vc.ConfirmReset(review.Revision)
		sidecarViewSettle()
		again := vc.GetSnapshot().Reset
		connect.AssertEqual(t, []any{again.Changed, again.Rows.Get(4).Key, source.counted("set")}, []any{true, "", 0})
		vc.ConfirmReset(again.Revision)
		vc.ConfirmReset(again.Revision)
		sidecarViewSettle()
		const pair = "local+mentor:expert"
		connect.AssertEqual(t, source.changes, []*sidecar.InferModelsChange{{AcknowledgePair: true, Picks: map[string]string{
			"chat": "local", "quick_fix": pair, "hard_bug": pair, "build": pair, "files": "", "ops": "", "research": pair,
		}}})
		connect.AssertEqual(t, vc.GetSnapshot().Reset == nil, true)
		connect.AssertEqual(t, vc.GetSnapshot().Picks.Get(1).Mentor, "expert")

		// no type is reset when one of them does not read
		source.update(func(source *testModelsSource) { source.listings["ops"] = nil })
		vc.OpenReset()
		sidecarViewSettle()
		review = vc.GetSnapshot().Reset
		connect.AssertEqual(t, []any{review.Read.State, review.Read.CanRetry, review.Revision}, []any{SidecarReadFailed, true, ""})
		vc.CancelReset()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Reset == nil, true)
	})
}

func TestSidecarModelExitsReadAsTheCoreSpellsThem(t *testing.T) {
	for _, test := range []struct {
		egress string
		kind   string
		target string
	}{
		{egress: "device", kind: SidecarModelExitDevice}, {egress: "auto", kind: SidecarModelExitAuto},
		{egress: "auto:de", kind: SidecarModelExitAuto, target: "de"}, {egress: "exit:office", kind: SidecarModelExitNamed, target: "office"},
		{egress: "enclave:dana's box", kind: SidecarModelExitEnclave, target: "dana's box"},
	} {
		kind, target := sidecarModelExitOf(test.egress)
		connect.AssertEqual(t, []string{kind, target}, []string{test.kind, test.target})
	}
	for _, egress := range []string{"", "Device", "device:", "auto:", "auto:DE", "auto:deu", "exit:", "exit:a b", "enclave: x", "enclave:a:b", "tunnel:x"} {
		kind, target := sidecarModelExitOf(egress)
		connect.AssertEqual(t, []string{kind, target}, []string{SidecarModelExitUnknown, egress})
	}
}

// The way in force follows the core's order: the provider's own choice, the one
// for every provider, then this device for a plan and an exit for the rest.
func TestSidecarModelSettingsExitsInForce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelSettingsSource(testSettingsOf(sidecar.InferModelsSettings{}))
		source.listings[""].Entries = append(source.listings[""].Entries,
			testModelEntry("chatgpt-gpt-6-high", "plan", "none", func(entry *sidecar.InferModelsEntry) { entry.Provider = "chatgpt" }),
			testModelEntry("google-gemini", "plan", "none", func(entry *sidecar.InferModelsEntry) { entry.Provider = "google" }),
			testModelEntry("workkey-model-7", "key", "none", func(entry *sidecar.InferModelsEntry) { entry.Provider = "workkey" }))
		vc, _ := openTestModelSettings(ownerCtx, t, source)
		exits := func() map[string][]any {
			shown := map[string][]any{}
			for _, exit := range vc.GetSnapshot().Exits.getAll() {
				shown[exit.Provider] = []any{exit.Kind, exit.Target, exit.Own, exit.Plan, exit.Tee}
			}
			return shown
		}
		connect.AssertEqual(t, exits(), map[string][]any{
			"":           {SidecarModelExitAuto, "", false, false, false},
			"chutes":     {SidecarModelExitAuto, "", false, false, true},
			"nearai":     {SidecarModelExitAuto, "", false, false, true},
			"openrouter": {SidecarModelExitAuto, "", false, false, false},
			"chatgpt":    {SidecarModelExitDevice, "", false, true, false},
			"google":     {SidecarModelExitDevice, "", false, true, false},
			// a person's own key as their plan
			"workkey": {SidecarModelExitDevice, "", false, false, false},
		})
		for _, exit := range vc.GetSnapshot().Exits.getAll() {
			connect.AssertEqual(t, []any{exit.Provider, exit.OwnKey, exit.ProviderName == "work"}, []any{exit.Provider, exit.Provider == "workkey", exit.Provider == "workkey"})
		}
		source.update(func(source *testModelsSource) {
			source.settingsRead = testSettingsOf(sidecar.InferModelsSettings{Egress: map[string]sidecar.ModelEgress{"default": "auto:de", "openrouter": "exit:office"}})
		})
		vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, exits(), map[string][]any{
			"":           {SidecarModelExitAuto, "de", true, false, false},
			"chutes":     {SidecarModelExitAuto, "de", false, false, true},
			"nearai":     {SidecarModelExitAuto, "de", false, false, true},
			"openrouter": {SidecarModelExitNamed, "office", true, false, false},
			"chatgpt":    {SidecarModelExitAuto, "de", false, true, false},
			// a Google AI plan calls from the machine it runs on alone
			"google":  {SidecarModelExitDevice, "", false, true, false},
			"workkey": {SidecarModelExitAuto, "de", false, false, false},
		})
	})
}

// Each way is listed with its reason, and only one that is offered is sent, once
// and for its provider.
func TestSidecarModelSettingsChooseExit(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelSettingsSource(testSettingsOf(sidecar.InferModelsSettings{}))
		source.exitsErr = &sidecarReadError{offline: true}
		vc, _ := openTestModelSettings(ownerCtx, t, source)
		vc.ChooseExit("device")
		vc.OpenExits("", "exit:office")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().ExitsPage.Read.State, SidecarReadFailed)
		source.update(func(source *testModelsSource) {
			source.exitsErr = nil
			source.exitsRead = []sidecar.ModelEgressChoice{
				{Egress: "device", AddressKind: "device"},
				{Egress: "auto", AddressKind: "network_exit", RefusedBy: "egress_mode", Refusal: "the network's egress mode does not allow automatic exits"},
				{Egress: "exit:office"}, {Egress: "enclave:box", RefusedBy: "something_new", Refusal: "later"}, {Egress: "tunnel:x"}, {Egress: "auto:de"},
			}
		})
		vc.Refresh()
		sidecarViewSettle()
		rows := vc.GetSnapshot().ExitsPage.Rows
		shown := [][]any{}
		for _, row := range rows.getAll() {
			shown = append(shown, []any{row.Key, row.CanChoose, row.Away, row.RefusedBy, row.Chosen})
		}
		connect.AssertEqual(t, shown, [][]any{
			{"device", true, false, "", false}, {"auto", false, false, "egress_mode", true}, {"exit:office", false, true, "", false},
			{"enclave:box", false, false, "", false}, {"tunnel:x", false, false, "", false}, {"auto:de", true, false, "", false},
		})
		connect.AssertEqual(t, rows.Get(3).Refusal, "later")
		for _, key := range []string{"auto", "exit:office", "enclave:box", "tunnel:x", "exit:elsewhere"} {
			vc.ChooseExit(key)
		}
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("set"), 0)

		source.update(func(source *testModelsSource) { source.setErr = errors.New("refused") })
		vc.ChooseExit("device")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().ErrorAct, SidecarModelActExit)
		connect.AssertEqual(t, vc.GetSnapshot().ExitsPage == nil, false)
		source.update(func(source *testModelsSource) { source.setErr = nil })
		vc.ChooseExit("device")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().ExitsPage == nil, true)
		vc.OpenExits("openrouter", "")
		vc.ChooseExit("auto:de")
		sidecarViewSettle()
		connect.AssertEqual(t, source.settingsRead.Egress, map[string]sidecar.ModelEgress{"default": "device", "openrouter": "auto:de"})
		connect.AssertEqual(t, len(source.changes), 3)

		// a Google AI plan is not offered an exit it can't take
		vc.OpenExits("google", "")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().ExitsPage.Rows.Len(), 2)
		vc.ChooseExit("auto:de")
		vc.CloseExits()
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.changes), 3)
		connect.AssertEqual(t, vc.GetSnapshot().ExitsPage == nil, true)
	})
}

// A thousand models: a change is one write and one read of the settings, and a
// search among the allowed ones reads nothing.
func TestSidecarModelSettingsCosts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelSettingsSource(testSettingsOf(sidecar.InferModelsSettings{CacheLonger: "auto", CacheLongerLine: "Where it pays"}))
		entries := []*sidecar.InferModelsEntry{}
		for _, row := range testManyModels(1_000) {
			entries = append(entries, row.Worker)
		}
		source.listings[""] = &sidecar.InferModelsListing{Entries: entries}
		vc, app := openTestModelSettings(ownerCtx, t, source)
		vc.SetCacheLonger("off")
		sidecarViewSettle()
		connect.AssertEqual(t, []int{source.counted("set"), source.counted("settings"), source.counted("models:")}, []int{1, 2, 2})
		vc.EditAllowed()
		sidecarViewSettle()
		page := defaultSidecarModelSettingsViewSettings().PageRowCount
		connect.AssertEqual(t, vc.GetSnapshot().Allow.Rows.Len(), page)
		app.read()
		vc.SetAllowed(entries[3].Name, false)
		sidecarViewSettle()
		// one model changed, so one row crosses
		last, _ := app.lastSnapshot()
		connect.AssertEqual(t, last.Allow.Rows.Len(), 1)
		for _, query := range []string{"p", "pr", "provider-model-00999"} {
			vc.SetAllowedQuery(query)
		}
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Allow.Rows.Len(), 1)
		connect.AssertEqual(t, []int{source.counted("settings"), source.counted("models:")}, []int{2, 2})
	})
}
