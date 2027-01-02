//go:build !ios_extension && !js

package sdk

// The model picker over a source that is not real. Ported from Android's
// ModelPickerTest and the downloads of its ModelsScreenModelTest, which this
// replaces.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

type testModelsSource struct {
	stateLock sync.Mutex
	left      bool
	counts    map[string]int
	delay     time.Duration

	listings     map[string]*sidecar.InferModelsListing
	listingErr   error
	settingsRead *sidecar.InferModelsSettings
	settingsErr  error
	setErr       error
	fileErr      error
	changes      []*sidecar.InferModelsChange
	programPicks []string
	pullsRead    []*sidecar.InferPullStatus
	exitsRead    []sidecar.ModelEgressChoice
	exitsErr     error
	shares       []*sidecar.InferCacheShare

	changed func()
	pulled  func(status *sidecar.InferPullStatus)
}

// A source whose types all list rows.
func newTestModelsSource(rows ...*sidecar.InferPickerRow) *testModelsSource {
	source := &testModelsSource{
		counts: map[string]int{}, listings: map[string]*sidecar.InferModelsListing{},
		settingsRead: &sidecar.InferModelsSettings{Placement: true},
	}
	for _, task := range sidecarModelTasks() {
		source.listings[task] = &sidecar.InferModelsListing{Picker: testModelPicker(task, rows...)}
	}
	return source
}

func (self *testModelsSource) called(ctx context.Context, name string) error {
	self.stateLock.Lock()
	self.counts[name] += 1
	delay := self.delay
	self.stateLock.Unlock()
	return sidecarViewWait(ctx, delay)
}

func (self *testModelsSource) counted(name string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.counts[name]
}

func (self *testModelsSource) update(change func(source *testModelsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testModelsSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testModelsSource) models(ctx context.Context, task string) (*sidecar.InferModelsListing, error) {
	if err := self.called(ctx, "models:"+task); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.listings[task], self.listingErr
}

func (self *testModelsSource) settings(ctx context.Context) (*sidecar.InferModelsSettings, error) {
	if err := self.called(ctx, "settings"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.settingsRead, self.settingsErr
}

// Changes the settings and the picks as the core would, and says so.
func (self *testModelsSource) set(ctx context.Context, change *sidecar.InferModelsChange) error {
	self.called(ctx, "set")
	changed, err := func() (func(), error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.changes = append(self.changes, change)
		if self.setErr != nil {
			return nil, self.setErr
		}
		settings := *self.settingsRead
		if change.AddSeller != "" {
			settings.AnySeller = append(slices.Clone(settings.AnySeller), change.AddSeller)
		}
		if change.RemoveSeller != "" {
			settings.AnySeller = sidecarWithName(settings.AnySeller, change.RemoveSeller, false)
		}
		if change.Alternates != nil {
			settings.Alternates = change.Alternates
		}
		if change.Default != nil {
			settings.Default = *change.Default
		}
		if change.Allow != nil {
			settings.Allow = *change.Allow
		}
		if change.Residency != nil {
			settings.Residency = change.Residency
		}
		if change.CacheLonger != nil {
			settings.CacheLonger = *change.CacheLonger
		}
		if change.SearchEngine != nil {
			settings.SearchEngine = *change.SearchEngine
		}
		if change.Egress != nil {
			egress := map[string]sidecar.ModelEgress{}
			maps.Copy(egress, settings.Egress)
			egress[change.Egress.Provider] = change.Egress.Choice
			settings.Egress = egress
		}
		if change.Picks != nil {
			settings.Picks = change.Picks
		}
		self.settingsRead = &settings
		for task, id := range change.Picks {
			listing := *self.listings[task]
			picker := *listing.Picker
			picker.Pick = id
			listing.Picker = &picker
			self.listings[task] = &listing
		}
		return self.changed, nil
	}()
	if changed != nil {
		changed()
	}
	return err
}

func (self *testModelsSource) exits(ctx context.Context) ([]sidecar.ModelEgressChoice, error) {
	if err := self.called(ctx, "exits"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.exitsRead, self.exitsErr
}

func (self *testModelsSource) cacheShares(ctx context.Context) []*sidecar.InferCacheShare {
	return self.shares
}

func (self *testModelsSource) setProgramPick(ctx context.Context, scope *sidecarModelScope, task string, id string, acknowledged bool) error {
	self.called(ctx, "program")
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.programPicks = append(self.programPicks, fmt.Sprintf("%s %s %s %s %v", scope.programId, scope.programVersion, task, id, acknowledged))
	return self.setErr
}

func (self *testModelsSource) pulls() []*sidecar.InferPullStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.pullsRead
}

func (self *testModelsSource) pull(ctx context.Context, name string) error {
	self.called(ctx, "pull:"+name)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.fileErr
}

func (self *testModelsSource) remove(ctx context.Context, name string) error {
	self.called(ctx, "remove:"+name)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.fileErr
}

func (self *testModelsSource) listen(changed func(), pulled func(status *sidecar.InferPullStatus)) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changed, self.pulled = changed, pulled
	return newSub(func() {})
}

type testModelPickerApp struct {
	*sidecarTestApp[SidecarModelPickerSnapshot]
}

func (self *testModelPickerApp) ModelPickerViewChanged() {
	self.changed()
}

func openTestModelPicker(ctx context.Context, t *testing.T, source *testModelsSource, scope *sidecarModelScope) (*SidecarModelPickerViewController, *testModelPickerApp) {
	t.Helper()
	vc := newSidecarModelPickerViewController(ctx, source, scope, defaultSidecarModelPickerSettings())
	app := &testModelPickerApp{sidecarTestApp: &sidecarTestApp[SidecarModelPickerSnapshot]{
		t: t, since: vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarModelPickerSnapshot) int64 { return snapshot.Version },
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

func testPersonalModels(task string) *sidecarModelScope {
	return &sidecarModelScope{use: SidecarModelUsePersonal, task: task}
}

func testModelRowOf(t *testing.T, snapshot *SidecarModelPickerSnapshot, key string) *SidecarModelRow {
	t.Helper()
	for _, row := range snapshot.Rows.getAll() {
		if row.Key == key {
			return row
		}
	}
	t.Fatalf("%s is not listed", key)
	return nil
}

// The rows are there after the one read of the type shown. The others are read
// only when they are chosen.
func TestSidecarModelPickerOpensWithOneListing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelsSource(testOwnModel(), testModelPair(), testRefusedModel())
		source.delay = 100 * time.Millisecond
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels(""))
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Task, SidecarModelTaskChat)
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadLoading)
		time.Sleep(source.delay)
		synctest.Wait()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.Rows.Len(), 2)
		connect.AssertEqual(t, snapshot.HiddenCount, 1)
		connect.AssertEqual(t, snapshot.OwnName, "Gemma")
		connect.AssertEqual(t, snapshot.Recommended.Len(), 1)
		connect.AssertEqual(t, snapshot.Recommended.Get(0).WhyId, SidecarModelWhyBest)
		sidecarViewSettle()
		total := 0
		for _, task := range sidecarModelTasks() {
			total += source.counted("models:" + task)
		}
		connect.AssertEqual(t, []int{total, source.counted("settings")}, []int{1, 1})

		vc.SetTask(SidecarModelTaskOps)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Task, SidecarModelTaskOps)
		connect.AssertEqual(t, []int{source.counted("models:ops"), source.counted("models:chat")}, []int{1, 1})
		vc.SetTask("something else")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Task, SidecarModelTaskOps)
	})
}

// A row that can't be picked is under Show all with its reason, and a pick of it
// sends nothing.
func TestSidecarModelPickerShowsWhatCannotBePicked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelsSource(testOwnModel(), testRefusedModel())
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		vc.SetShowAll(true)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.CanConnectPlan, true)
		refused := testModelRowOf(t, snapshot, "other")
		connect.AssertEqual(t, refused.CanPick, false)
		connect.AssertEqual(t, []string{refused.Reason, refused.Tag.State, refused.Tag.Text}, []string{"Not allowed", SidecarModelTagDisabled, "Not allowed"})
		vc.Pick("other", refused.Revision)
		vc.Pick("gone", "")
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []string{snapshot.ErrorAct, snapshot.ErrorId}, []string{SidecarModelActPick, SidecarModelErrorChanged})
		connect.AssertEqual(t, source.counted("set"), 0)
		vc.ClearError()
		vc.SetQuery("GEM ma")
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.ErrorAct, "")
		connect.AssertEqual(t, snapshot.Rows.Len(), 1)
		vc.SetQuery("no such model")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Rows.Len(), 0)
		connect.AssertEqual(t, vc.GetSnapshot().Read.State, SidecarReadContent)
	})
}

// A pick shows at once, is sent once even while the models are being read, and
// goes back when it was not saved.
func TestSidecarModelPickerSavesAPickOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelsSource(testOwnModel(), testModelRow(testModelEntry("nearai-glm-5", "tee", "AP")))
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		source.update(func(source *testModelsSource) { source.delay = time.Second })
		vc.Refresh()
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().Read.Refreshing, true)
		vc.Pick("nearai-glm-5", testModelRowOf(t, vc.GetSnapshot(), "nearai-glm-5").Revision)
		synctest.Wait()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.PickKey, "nearai-glm-5")
		connect.AssertEqual(t, testModelRowOf(t, snapshot, "nearai-glm-5").Picked, true)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().PickKey, "nearai-glm-5")
		connect.AssertEqual(t, source.changes, []*sidecar.InferModelsChange{{Picks: map[string]string{"files": "nearai-glm-5"}}})

		source.update(func(source *testModelsSource) { source.setErr = &sidecarReadError{offline: true} })
		vc.Pick("local", testModelRowOf(t, vc.GetSnapshot(), "local").Revision)
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().PickKey, "local")
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.PickKey, "nearai-glm-5")
		connect.AssertEqual(t, []string{snapshot.ErrorAct, snapshot.ErrorId}, []string{SidecarModelActPick, SidecarModelErrorOffline})
	})
}

// A pair says what each company is told before it is saved. What was read is
// what is saved: a disclosure that changed meanwhile is shown again first.
func TestSidecarModelPickerConfirmsAPair(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelsSource(testOwnModel(), testModelPair())
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		const pair = "local+mentor:expert"
		vc.Pick(pair, testModelRowOf(t, vc.GetSnapshot(), pair).Revision)
		sidecarViewSettle()
		confirm := vc.GetSnapshot().Confirm
		connect.AssertEqual(t, confirm.Members.Get(1).Disclosure, "OpenAI sees what it reviews")
		connect.AssertEqual(t, source.counted("set"), 0)
		vc.CancelPick()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Confirm == nil, true)
		vc.ConfirmPick(confirm.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("set"), 0)

		vc.Pick(pair, confirm.Revision)
		sidecarViewSettle()
		moved := testModelPair()
		moved.Mentor.DisclosureLine = "OpenAI keeps what it reviews"
		source.update(func(source *testModelsSource) {
			source.listings["files"] = &sidecar.InferModelsListing{Picker: testModelPicker("files", testOwnModel(), moved)}
		})
		vc.Refresh()
		vc.ConfirmPick("something else")
		sidecarViewSettle()
		vc.ConfirmPick(confirm.Revision)
		sidecarViewSettle()
		again := vc.GetSnapshot().Confirm
		connect.AssertEqual(t, again.Changed, true)
		connect.AssertEqual(t, again.Members.Get(1).Disclosure, "OpenAI keeps what it reviews")
		connect.AssertEqual(t, source.counted("set"), 0)
		vc.ConfirmPick(again.Revision)
		vc.ConfirmPick(again.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, source.changes, []*sidecar.InferModelsChange{{Picks: map[string]string{"files": pair}, AcknowledgePair: true}})
		connect.AssertEqual(t, vc.GetSnapshot().Confirm == nil, true)
		connect.AssertEqual(t, vc.GetSnapshot().PickKey, pair)

		// a row that went away takes its question with it, and says so
		vc.Pick(pair, again.Revision)
		sidecarViewSettle()
		source.update(func(source *testModelsSource) {
			source.listings["files"] = &sidecar.InferModelsListing{Picker: testModelPicker("files", testOwnModel())}
		})
		vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Confirm == nil, true)
		connect.AssertEqual(t, vc.GetSnapshot().ErrorId, SidecarModelErrorChanged)
	})
}

// A program's pick is saved for the version that was edited, and a choice
// changes nothing. Both are given once.
func TestSidecarModelPickerForAProgramAndForACaller(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelsSource(testOwnModel(), testModelPair())
		program := &sidecarModelScope{use: SidecarModelUseProgram, programId: "program", programVersion: "version", task: "files", pick: "local"}
		vc, _ := openTestModelPicker(ownerCtx, t, source, program)
		connect.AssertEqual(t, vc.GetSnapshot().PickKey, "local")
		const pair = "local+mentor:expert"
		revision := testModelRowOf(t, vc.GetSnapshot(), pair).Revision
		vc.Pick(pair, revision)
		vc.ConfirmPick(revision)
		sidecarViewSettle()
		vc.Pick("local", testModelRowOf(t, vc.GetSnapshot(), "local").Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, source.programPicks, []string{"program version files " + pair + " true"})
		connect.AssertEqual(t, source.counted("set"), 0)
		connect.AssertEqual(t, vc.GetSnapshot().Saved, true)

		choice, _ := openTestModelPicker(ownerCtx, t, source, &sidecarModelScope{use: SidecarModelUseChoice, task: "files"})
		snapshot := choice.GetSnapshot()
		connect.AssertEqual(t, snapshot.Rows.Len(), 1)
		connect.AssertEqual(t, snapshot.PickKey, "")
		choice.Pick("local", snapshot.Rows.Get(0).Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, choice.GetSnapshot().Chosen, "local")
		connect.AssertEqual(t, choice.GetSnapshot().Rows.Get(0).CanPick, false)
		connect.AssertEqual(t, source.counted("set"), 0)
		connect.AssertEqual(t, len(source.programPicks), 1)
	})
}

// A refresh that failed takes away nothing. A first read that failed offers
// Retry, and nothing of a member who left stays.
func TestSidecarModelPickerFailures(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelsSource(testOwnModel())
		source.listingErr = &sidecarReadError{offline: true}
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Read.State, snapshot.Read.Stale, snapshot.Read.CanRetry}, []any{SidecarReadFailed, SidecarStaleOffline, true})
		source.update(func(source *testModelsSource) { source.listingErr = nil })
		vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Rows.Len(), 1)
		// an answer for another type is not shown for this one
		source.update(func(source *testModelsSource) { source.listings["files"] = source.listings["ops"] })
		vc.Refresh()
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Rows.Len(), 1)
		connect.AssertEqual(t, snapshot.Read.Stale, SidecarStaleRefreshFailed)
		source.update(func(source *testModelsSource) { source.left = true })
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Rows.Len(), 0)
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		vc.Pick("local", "")
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("set"), 0)
	})
}

// The settings that don't read say so, and the network's own floor is told apart
// from a privacy tier that is off.
func TestSidecarModelPickerSettings(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelsSource(testOwnModel())
		source.settingsRead = &sidecar.InferModelsSettings{Unreadable: true}
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		connect.AssertEqual(t, vc.GetSnapshot().SettingsUnreadable, true)

		source.update(func(source *testModelsSource) {
			source.settingsRead = &sidecar.InferModelsSettings{McpReadRule: sidecar.ComputeModelRuleFloor}
		})
		vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, []bool{vc.GetSnapshot().SettingsUnreadable, vc.GetSnapshot().TeamTeeOnly}, []bool{false, true})
	})
}

// What the sellers ask stands beside the switch as the catalog gave it, a pair
// from one seller. Nothing stands there when a price or the count can't be true,
// or the policy vouches for no such choice.
func TestSidecarModelPickerSellerPrices(t *testing.T) {
	asked := func(change func(entry *sidecar.InferModelsEntry)) *SidecarModelSellers {
		return sidecarModelSellersOf(testModelEntry("ptest-model-27b", "tee", "AP", func(entry *sidecar.InferModelsEntry) {
			entry.SellerEligible = true
			entry.Sellers = &sidecar.InferModelsSellers{
				Count:   3,
				Lowest:  sidecar.InferModelsSellerPrice{Name: "nearai-model-27b", Provider: "nearai", InputNanoUsdPerMillion: 30_000_000, OutputNanoUsdPerMillion: 1_250_000_000},
				Highest: sidecar.InferModelsSellerPrice{Name: "ptest-model-27b", Provider: "ptest", InputNanoUsdPerMillion: 100_000_000, OutputNanoUsdPerMillion: 900_000_000},
			}
			change(entry)
		}))
	}
	connect.AssertEqual(t, asked(func(entry *sidecar.InferModelsEntry) {}), &SidecarModelSellers{
		Count: 3, FromProviderName: sidecarModelProviderName("nearai"),
		FromInputNanoUsdPerMillion: 30_000_000, FromOutputNanoUsdPerMillion: 1_250_000_000,
		ToInputNanoUsdPerMillion: 100_000_000, ToOutputNanoUsdPerMillion: 900_000_000,
	})
	for name, change := range map[string]func(entry *sidecar.InferModelsEntry){
		"no sellers":         func(entry *sidecar.InferModelsEntry) { entry.Sellers = nil },
		"one seller":         func(entry *sidecar.InferModelsEntry) { entry.Sellers.Count = 1 },
		"no price":           func(entry *sidecar.InferModelsEntry) { entry.Sellers.Lowest.InputNanoUsdPerMillion = 0 },
		"a price below zero": func(entry *sidecar.InferModelsEntry) { entry.Sellers.Highest.OutputNanoUsdPerMillion = -1 },
		"no choice":          func(entry *sidecar.InferModelsEntry) { entry.SellerEligible = false },
		"unsigned":           func(entry *sidecar.InferModelsEntry) { entry.Signed = false },
		"not in a TEE":       func(entry *sidecar.InferModelsEntry) { entry.Kind = sidecar.InferCatalogKindDirect },
		"refused":            func(entry *sidecar.InferModelsEntry) { entry.Unavailable = "not allowed" },
	} {
		if sellers := asked(change); sellers != nil {
			t.Errorf("%s shows %+v", name, sellers)
		}
	}
}

// A daemon that knows no placement offers no sellers. Any seller is only for a
// signed model in a TEE that several serve, and can always be taken back.
func TestSidecarModelPickerSellers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		eligible := testModelRow(testModelEntry("chutes-qwen3.8-27b", "tee", "A1", func(entry *sidecar.InferModelsEntry) { entry.SellerEligible = true }))
		one := testModelRow(testModelEntry("nearai-glm-5", "tee", "AP"))
		lost := testRefusedModel()
		source := newTestModelsSource(eligible, one, lost)
		source.settingsRead = &sidecar.InferModelsSettings{}
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		connect.AssertEqual(t, vc.GetSnapshot().Rows.Get(0).SellerEligible, false)
		vc.SetAnySeller(eligible.Id, true)
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("set"), 0)

		source.update(func(source *testModelsSource) {
			source.settingsRead = &sidecar.InferModelsSettings{Placement: true, AnySeller: []string{lost.Id}}
		})
		vc.Refresh()
		vc.SetShowAll(true)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, testModelRowOf(t, snapshot, eligible.Id).SellerEligible, true)
		connect.AssertEqual(t, testModelRowOf(t, snapshot, one.Id).SellerEligible, false)
		connect.AssertEqual(t, testModelRowOf(t, snapshot, lost.Id).AnySeller, true)
		vc.SetAnySeller(one.Id, true)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().ErrorId, SidecarModelErrorRefused)
		vc.SetAnySeller(eligible.Id, true)
		vc.SetAnySeller(lost.Id, false)
		sidecarViewSettle()
		connect.AssertEqual(t, source.changes, []*sidecar.InferModelsChange{{AddSeller: eligible.Id}, {RemoveSeller: lost.Id}})
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, testModelRowOf(t, snapshot, eligible.Id).AnySeller, true)
		connect.AssertEqual(t, testModelRowOf(t, snapshot, lost.Id).AnySeller, false)
	})
}

func testModelFile(state sidecar.InferPullFileState) *sidecar.InferPickerRow {
	row := testOwnModel()
	row.Worker.Local = &sidecar.InferModelsLocal{ByteCount: 2_500_000_000, State: state}
	return row
}

// A device that can run no model of its own says which reason that is, and one
// without the room for a file says so before anything is downloaded.
func TestSidecarModelPickerSaysWhyNoLocalModel(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		full := testModelFile(sidecar.InferPullFileAbsent)
		full.Worker.Local.NoSpace = true
		source := newTestModelsSource(full)
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		snapshot := vc.GetSnapshot()
		local := snapshot.Rows.Get(0).OnDevice
		connect.AssertEqual(t, []string{snapshot.LocalNoneId, local.State, local.ErrorId}, []string{"", SidecarModelFileFailed, "download_no_space"})
		connect.AssertEqual(t, snapshot.Rows.Get(0).Fix, SidecarModelFixDownload)
		connect.AssertEqual(t, source.counted("pull:local"), 0)

		reasons := map[sidecar.InferLocalNone]string{
			sidecar.InferLocalNoneUnsupported:   SidecarModelLocalNoneUnsupported,
			sidecar.InferLocalNoneEngineMissing: SidecarModelLocalNoneEngineMissing,
			sidecar.InferLocalNoneSystem:        SidecarModelLocalNoneSystem,
			sidecar.InferLocalNoneUnread:        SidecarModelLocalNoneUnread,
		}
		for none, id := range reasons {
			picker := testModelPicker("files")
			picker.LocalNone = none
			bare := newTestModelsSource()
			bare.update(func(source *testModelsSource) {
				source.listings["files"] = &sidecar.InferModelsListing{Picker: picker, LocalNone: none}
			})
			bareVc, _ := openTestModelPicker(ownerCtx, t, bare, testPersonalModels("files"))
			connect.AssertEqual(t, bareVc.GetSnapshot().LocalNoneId, id)
		}
	})
}

// A model's size on this device counts the engine's own copy of it, whether it is there already or comes with the first use.
// A download tells its own size.
func TestSidecarModelPickerCountsTheEnginesCopy(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, packed := range []bool{false, true} {
			file := testModelFile(sidecar.InferPullFileAbsent)
			file.Worker.Local.PackedByteCount, file.Worker.Local.Packed = 800_000_000, packed
			source := newTestModelsSource(file)
			vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
			connect.AssertEqual(t, vc.GetSnapshot().Rows.Get(0).OnDevice.ByteCount, int64(3_300_000_000))
			source.pulled(&sidecar.InferPullStatus{Name: "local", State: sidecar.InferPullRunning, Progress: &sidecar.InferPullProgress{DoneByteCount: 1_000_000_000, ByteCount: 2_500_000_000}})
			sidecarViewSettle()
			connect.AssertEqual(t, vc.GetSnapshot().Rows.Get(0).OnDevice.ByteCount, int64(2_500_000_000))
		}
	})
}

// A download's news changes its one row and reads nothing. Its end reads the
// models once, which then say that the file is whole.
func TestSidecarModelPickerDownloads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelsSource(testModelFile(sidecar.InferPullFileAbsent), testModelPair())
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		connect.AssertEqual(t, vc.GetSnapshot().Rows.Get(0).OnDevice.State, SidecarModelFileAbsent)
		connect.AssertEqual(t, vc.GetSnapshot().Rows.Get(0).Fix, SidecarModelFixDownload)
		vc.Remove("local")
		vc.Download("local")
		vc.Download("local")
		sidecarViewSettle()
		connect.AssertEqual(t, []int{source.counted("pull:local"), source.counted("remove:local")}, []int{1, 0})
		pair := testModelRowOf(t, vc.GetSnapshot(), "local+mentor:expert")
		source.pulled(&sidecar.InferPullStatus{Name: "local", State: sidecar.InferPullRunning, Progress: &sidecar.InferPullProgress{DoneByteCount: 1_000_000_000, ByteCount: 2_500_000_000}})
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		local := testModelRowOf(t, snapshot, "local").OnDevice
		connect.AssertEqual(t, []any{local.State, local.Percent, local.DoneByteCount}, []any{SidecarModelFileDownloading, 40, int64(1_000_000_000)})
		connect.AssertEqual(t, testModelRowOf(t, snapshot, "local+mentor:expert") == pair, true)
		connect.AssertEqual(t, source.counted("models:files"), 1)

		source.update(func(source *testModelsSource) {
			source.listings["files"] = &sidecar.InferModelsListing{Picker: testModelPicker("files", testModelFile(sidecar.InferPullFileWhole))}
		})
		source.pulled(&sidecar.InferPullStatus{Name: "local", State: sidecar.InferPullDone})
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Rows.Get(0).OnDevice.State, SidecarModelFileWhole)
		connect.AssertEqual(t, source.counted("models:files"), 2)
		vc.Download("local")
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("pull:local"), 1)
	})
}

func TestSidecarModelPickerDownloadFailures(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelsSource(testModelFile(sidecar.InferPullFileAbsent))
		// one that another screen started is shown as the page opens
		source.pullsRead = []*sidecar.InferPullStatus{{Name: "local", State: sidecar.InferPullRunning, Progress: &sidecar.InferPullProgress{DoneByteCount: 25, ByteCount: 100}}}
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		connect.AssertEqual(t, vc.GetSnapshot().Rows.Get(0).OnDevice.Percent, 25)
		source.pulled(&sidecar.InferPullStatus{Name: "local", State: sidecar.InferPullFailed, Error: &sidecar.InferPullError{Code: "download_no_space"}})
		sidecarViewSettle()
		local := vc.GetSnapshot().Rows.Get(0).OnDevice
		connect.AssertEqual(t, []string{local.State, local.ErrorId}, []string{SidecarModelFileFailed, "download_no_space"})
		// one that could not start says so, and can be tried again
		source.update(func(source *testModelsSource) { source.fileErr = errors.New("no engine") })
		vc.Download("local")
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Rows.Get(0).OnDevice.State, SidecarModelFileAbsent)
		connect.AssertEqual(t, []string{snapshot.ErrorAct, snapshot.ErrorId}, []string{SidecarModelActDownload, SidecarModelErrorFailed})

		source.update(func(source *testModelsSource) {
			source.listings["files"] = &sidecar.InferModelsListing{Picker: testModelPicker("files", testModelFile(sidecar.InferPullFileWhole))}
			source.delay = time.Second
		})
		vc.Refresh()
		sidecarViewSettle()
		vc.Remove("local")
		vc.Remove("local")
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().Rows.Get(0).OnDevice.State, SidecarModelFileRemoving)
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Rows.Get(0).OnDevice.State, SidecarModelFileWhole)
		connect.AssertEqual(t, snapshot.ErrorAct, SidecarModelActRemove)
		connect.AssertEqual(t, source.counted("remove:local"), 1)
	})
}

// A combination is compared for each type of task beside this device's own
// model, one read of each type and none twice.
func TestSidecarModelPickerCombination(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		pair := testModelPair()
		pair.Tag.Source, pair.Tag.PriceDate = "https://ur.io/bench/2027-01", "2027-01-10"
		pair.Tag.Worker = sidecar.PickerMetrics{Success: 0.82, NanoUsdPerPass: 41_000_000, MinutesPerPass: 6}
		source := newTestModelsSource(testOwnModel(), pair)
		// the combination is no choice for operations
		source.listings["ops"] = &sidecar.InferModelsListing{Picker: testModelPicker("ops", testOwnModel())}
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		vc.OpenCombination(pair.Id)
		sidecarViewSettle()
		combination := vc.GetSnapshot().Combination
		connect.AssertEqual(t, combination.Cells.Len(), len(sidecarModelTasks()))
		for i, task := range sidecarModelTasks() {
			cell := combination.Cells.Get(i)
			connect.AssertEqual(t, []any{cell.Task, cell.State, cell.Absent, cell.OwnName}, []any{task, SidecarReadContent, task == "ops", "Gemma"})
			connect.AssertEqual(t, source.counted("models:"+task), 1)
		}
		connect.AssertEqual(t, combination.Figures.NanoUsdPerTask, int64(41_000_000))
		connect.AssertEqual(t, combination.Members.Len(), 2)
		sources := vc.GetSnapshot().Sources
		connect.AssertEqual(t, sources.Len(), 1)
		connect.AssertEqual(t, sources.Get(0).Opens, true)
		vc.CloseCombination()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Combination == nil, true)
	})
}

// A session takes no pick. It closes on the row by its age alone, a day later it
// is not listed, and only the person's own list opens its review.
func TestSidecarModelPickerSessions(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		session := testModelSession(t, func(row *sidecar.InferPickerRow) { row.Worker.Attached.UpdatedMs = time.Now().UnixMilli() })
		source := newTestModelsSource(testOwnModel(), session)
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("chat"))
		row := testModelRowOf(t, vc.GetSnapshot(), session.Id)
		connect.AssertEqual(t, []any{row.CanPick, row.Session.State, row.Session.OfferId}, []any{false, SidecarModelSessionIdle, session.Worker.Attached.Id})
		vc.Pick(session.Id, row.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("set"), 0)
		time.Sleep(sidecarModelOfferLifetime)
		synctest.Wait()
		row = testModelRowOf(t, vc.GetSnapshot(), session.Id)
		connect.AssertEqual(t, []any{row.Session.State, row.Session.OfferId}, []any{SidecarModelSessionClosed, ""})
		time.Sleep(sidecarModelOfferShown)
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().Rows.Len(), 1)
		connect.AssertEqual(t, source.counted("models:chat"), 1)
	})
}

// Another provider's same model under the same label may be named to go to.
func TestSidecarModelPickerAlternates(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		rows := []*sidecar.InferPickerRow{}
		for _, provider := range []string{"chutes", "nearai", "other"} {
			label := "A1"
			if provider == "other" {
				label = "none"
			}
			rows = append(rows, testModelRow(testModelEntry(provider+"-qwen", "tee", label, func(entry *sidecar.InferModelsEntry) {
				entry.Family, entry.Provider = "qwen3.8-27b", provider
			})))
		}
		source := newTestModelsSource(rows...)
		vc, _ := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		vc.OpenCombination("chutes-qwen")
		sidecarViewSettle()
		alternates := vc.GetSnapshot().Combination.Alternates
		connect.AssertEqual(t, alternates.Len(), 1)
		connect.AssertEqual(t, []any{alternates.Get(0).Key, alternates.Get(0).On}, []any{"nearai-qwen", false})
		connect.AssertEqual(t, len(alternates.Get(0).FullNames.getAll()), 1)
		vc.SetAlternate("other-qwen", true)
		vc.SetAlternate("nearai-qwen", true)
		vc.SetAlternate("nearai-qwen", true)
		sidecarViewSettle()
		connect.AssertEqual(t, source.changes, []*sidecar.InferModelsChange{{Alternates: map[string][]string{"chutes-qwen": {"nearai-qwen"}}}})
		connect.AssertEqual(t, vc.GetSnapshot().Combination.Alternates.Get(0).On, true)
	})
}
