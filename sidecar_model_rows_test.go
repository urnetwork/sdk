//go:build !ios_extension && !js

package sdk

// The rules of the model screens. Ported from Android's ModelPickerTest,
// AttachedPickerTest, ModelsJsonTest and ModelsPresentationTest, which this
// replaces. The models are not real.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

func testModelEntry(name string, kind string, label string, change ...func(entry *sidecar.InferModelsEntry)) *sidecar.InferModelsEntry {
	entry := &sidecar.InferModelsEntry{Name: name, Names: []string{name}, Kind: sidecar.InferCatalogKind(kind), Label: sidecar.ComputeLabel(label), Signed: true}
	for _, change := range change {
		change(entry)
	}
	return entry
}

func testModelRow(worker *sidecar.InferModelsEntry, change ...func(row *sidecar.InferPickerRow)) *sidecar.InferPickerRow {
	row := &sidecar.InferPickerRow{
		Id: worker.Name, Name: worker.Name, Group: "In verified hardware", Privacy: "In a TEE", Price: "per token", Worker: worker,
		Tag: sidecar.PickerTag{Status: "No tag yet"},
	}
	for _, change := range change {
		change(row)
	}
	return row
}

// This device's own model.
func testOwnModel() *sidecar.InferPickerRow {
	return testModelRow(testModelEntry("local", "local", "local"), func(row *sidecar.InferPickerRow) {
		row.Name, row.Price, row.Privacy, row.Group = "Gemma", "Local · free", "on this device", "On this device"
		row.Local, row.Free, row.Own = true, true, true
	})
}

// The same with a mentor that sees what it reviews.
func testModelPair() *sidecar.InferPickerRow {
	row := testOwnModel()
	row.Id, row.Name, row.Role = "local+mentor:expert", "local, mentored by expert", "mentor"
	row.Free, row.Own, row.Acknowledge = false, false, true
	row.Mentor = testModelEntry("expert", "direct", "none", func(entry *sidecar.InferModelsEntry) {
		entry.DisclosureLine = "OpenAI sees what it reviews"
	})
	row.Tag = sidecar.PickerTag{Display: "3.2× · projected", Projected: true, Recommended: true}
	return row
}

func testRefusedModel() *sidecar.InferPickerRow {
	return testModelRow(testModelEntry("other", "tee", "A1"), func(row *sidecar.InferPickerRow) {
		row.Disabled = "Not allowed"
	})
}

func testModelPicker(task string, rows ...*sidecar.InferPickerRow) *sidecar.InferPicker {
	picker := &sidecar.InferPicker{Task: sidecar.PickerTask(task), Title: "Recommended", Rows: rows, Recommendations: []string{}}
	for _, row := range rows {
		if row.Tag.Recommended {
			picker.Recommendations = append(picker.Recommendations, row.Id)
		}
	}
	return picker
}

func TestSidecarModelPairsHaveADeclaredRole(t *testing.T) {
	for _, test := range []struct {
		change   func(row *sidecar.InferPickerRow)
		pickable bool
	}{
		{change: func(row *sidecar.InferPickerRow) {}, pickable: true},
		{change: func(row *sidecar.InferPickerRow) { row.Id = "local+fallback:expert" }, pickable: true},
		{change: func(row *sidecar.InferPickerRow) { row.Id = "local+review:expert" }},
		{change: func(row *sidecar.InferPickerRow) { row.Id = "local+reviewer:expert" }},
		{change: func(row *sidecar.InferPickerRow) { row.Id = "local+mentor:other" }},
		{change: func(row *sidecar.InferPickerRow) { row.Mentor = nil }},
		{change: func(row *sidecar.InferPickerRow) { row.Mentor = row.Worker }},
		{change: func(row *sidecar.InferPickerRow) { row.WholeTask = true }},
		{change: func(row *sidecar.InferPickerRow) { row.Tag.Disabled = true }},
		{change: func(row *sidecar.InferPickerRow) { row.Worker = nil }},
	} {
		row := testModelPair()
		test.change(row)
		connect.AssertEqual(t, sidecarModelPickable(row), test.pickable)
	}
	managed := testModelRow(testModelEntry("google-agent", "plan", "none"), func(row *sidecar.InferPickerRow) { row.WholeTask = true })
	connect.AssertEqual(t, sidecarModelPickable(managed), true)
	managed.Id = "google-agent+review:expert"
	connect.AssertEqual(t, sidecarModelPickable(managed), false)
	lost := testOwnModel()
	lost.WholeTask, lost.Id = true, "attached+"+strings.Repeat("a", 64)
	connect.AssertEqual(t, sidecarModelPickable(lost), false)
	connect.AssertEqual(t, sidecarModelOffer(lost, time.Now()), "")
}

func TestSidecarModelTagSaysTheReasonFirst(t *testing.T) {
	for _, test := range []struct {
		change func(row *sidecar.InferPickerRow)
		state  string
		text   string
	}{
		{change: func(row *sidecar.InferPickerRow) {}, state: SidecarModelTagProjected, text: "3.2×"},
		{change: func(row *sidecar.InferPickerRow) { row.Tag.Display = "3.2×" }, state: SidecarModelTagProjected, text: "3.2×"},
		{change: func(row *sidecar.InferPickerRow) { row.Tag.Display, row.Tag.Projected = "3.2×", false }, state: SidecarModelTagMeasured, text: "3.2×"},
		{change: func(row *sidecar.InferPickerRow) { row.Disabled = "Unavailable" }, state: SidecarModelTagDisabled, text: "Unavailable"},
		{change: func(row *sidecar.InferPickerRow) { row.Tag = sidecar.PickerTag{Status: "No tag yet"} }, state: SidecarModelTagStatus, text: "No tag yet"},
		{change: func(row *sidecar.InferPickerRow) { row.Tag = sidecar.PickerTag{} }, state: SidecarModelTagNone},
	} {
		row := testModelPair()
		test.change(row)
		tag := sidecarModelTagOf(row)
		connect.AssertEqual(t, []string{tag.State, tag.Text}, []string{test.state, test.text})
	}
}

// A choice of one model keeps the effort of its row and takes neither a pair, a
// managed task nor the person's own pick. A program shows its own pick for its
// own type alone.
// A model on the person's own key has a group of its own and the price that is
// known, and one that is stopped leads to its key.
func TestSidecarModelOnAnOwnKey(t *testing.T) {
	worker := testModelEntry("anthropickey-claude-opus-5-5-high", "key", "none", func(entry *sidecar.InferModelsEntry) {
		entry.Provider, entry.Signed = "anthropickey", false
		entry.Key = &sidecar.InferKeyModel{Provider: "anthropic", Name: "your Anthropic key", Reader: "Anthropic", Price: testProviderKeyPrice(4, 20)}
	})
	entry := testModelRow(worker, func(row *sidecar.InferPickerRow) { row.Group = "Your keys" })
	state := &sidecarModelPickerState{}
	row := state.row(testModelPicker("files", entry), entry, time.Now())
	connect.AssertEqual(t, []any{row.Group, row.OwnKey, row.Provider, row.ProviderName, row.InputNanoUsdPerMillion, row.OutputNanoUsdPerMillion, row.LabelSigned, row.Fix},
		[]any{SidecarModelGroupKeys, true, "anthropickey", "Anthropic", int64(4_000_000_000), int64(20_000_000_000), false, ""})

	worker.Key.Price = nil
	entry.Disabled, worker.Unavailable = "your Anthropic key was refused", "your Anthropic key was refused"
	row = state.row(testModelPicker("files", entry), entry, time.Now())
	connect.AssertEqual(t, []any{row.InputNanoUsdPerMillion, row.OutputNanoUsdPerMillion, row.Fix}, []any{int64(-1), int64(-1), SidecarModelFixKey})
	// a rule of the team or the person is not the key's to mend
	worker.RefusedBy = sidecar.ComputeModelRuleTier
	connect.AssertEqual(t, state.row(testModelPicker("files", entry), entry, time.Now()).Fix, "")
	connect.AssertEqual(t, []bool{sidecarModelExitListed("workkey", SidecarModelExitEnclave), sidecarModelExitListed("workkey", SidecarModelExitDevice), sidecarModelExitListed("chutes", SidecarModelExitEnclave)},
		[]bool{false, true, true})
}

func TestSidecarModelScopes(t *testing.T) {
	names := []string{"engy-worker-low", "engy-worker-high"}
	worker := testModelEntry(names[1], "tee", "A1", func(entry *sidecar.InferModelsEntry) { entry.Names = names })
	low := testModelRow(worker, func(row *sidecar.InferPickerRow) { row.Id = names[0] })
	invalid := testModelRow(worker, func(row *sidecar.InferPickerRow) { row.Id = "engy-worker" })
	managed := testModelRow(testModelEntry("google-agent", "plan", "none"), func(row *sidecar.InferPickerRow) { row.WholeTask = true })
	picker := testModelPicker("files", low, invalid, testModelPair(), managed)
	picker.Pick = "local+mentor:expert"

	choice := (&sidecarModelScope{use: SidecarModelUseChoice}).picker(picker)
	connect.AssertEqual(t, choice.Rows, []*sidecar.InferPickerRow{low})
	connect.AssertEqual(t, choice.Pick, "")
	connect.AssertEqual(t, len(choice.Recommendations), 0)

	program := &sidecarModelScope{use: SidecarModelUseProgram, task: "files", pick: names[0]}
	connect.AssertEqual(t, program.picker(picker).Pick, names[0])
	connect.AssertEqual(t, len(program.picker(picker).Rows), 4)
	program.task = "chat"
	connect.AssertEqual(t, program.picker(picker).Pick, "")
	connect.AssertEqual(t, picker.Pick, "local+mentor:expert")
}

func TestSidecarModelListingThatNamesSomethingElseIsNotShown(t *testing.T) {
	for _, change := range []func(picker *sidecar.InferPicker){
		func(picker *sidecar.InferPicker) { picker.Task = "ops" },
		func(picker *sidecar.InferPicker) { picker.Rows[0].Id = "" },
		func(picker *sidecar.InferPicker) { picker.Rows[0].Id = picker.Rows[1].Id },
		func(picker *sidecar.InferPicker) { picker.Pick = "gone" },
		func(picker *sidecar.InferPicker) { picker.Recommendations = []string{"gone"} },
		func(picker *sidecar.InferPicker) { picker.Recommendations = []string{"local"} },
		func(picker *sidecar.InferPicker) { picker.Rows[1].Disabled = "Not allowed" },
		func(picker *sidecar.InferPicker) { picker.Rows[1].Mentor.Signed = false },
		func(picker *sidecar.InferPicker) { picker.Rows = append(picker.Rows, nil) },
	} {
		picker := testModelPicker("files", testOwnModel(), testModelPair())
		connect.AssertEqual(t, sidecarCheckModelPicker(picker, "files"), nil)
		change(picker)
		connect.AssertEqual(t, sidecarCheckModelPicker(picker, "files") != nil, true)
	}
}

// Millis of 2027-01-15, when the session below was heard.
const testModelSessionMillis = int64(1_800_000_000_000)

func testModelSession(t *testing.T, change ...func(row *sidecar.InferPickerRow)) *sidecar.InferPickerRow {
	t.Helper()
	id := strings.Repeat("ab", 32)
	row := &sidecar.InferPickerRow{}
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{
		"id":"attached+%s","name":"Opus · Claude Code · work on laptop","group":"In your harnesses",
		"price":"Your plan","privacy":"The harness provider sees the task","local":false,"free":false,
		"whole_task":true,"tag":{},"worker":{
			"kind":"attached","name":"harness/claude/opus","label":"none","provider":"harness:claude",
			"signed":false,"efforts":["low","max"],
			"attached":{
				"id":"%s","name":"harness/claude/opus","binary":"claude","harness":"Claude Code",
				"model":"Opus","device":"laptop","project":"work","session":"session","permission":"read",
				"effort":"max","path":"hook","when_busy":"auto","updated_ms":%d,"closed":false,"busy":false,
				"disclosure":{"id":"harness:claude","version":1,"text":"Current review"}
			}
		}
	}`, id, id, testModelSessionMillis)), row); err != nil {
		t.Fatal(err)
	}
	for _, change := range change {
		change(row)
	}
	return row
}

// The core names the group of every row it lists, and each of its names is one of
// this map's: a name it changes would put its rows among the providers.
func TestSidecarModelGroupsAreTheCoresOwn(t *testing.T) {
	session := testModelSession(t).Worker
	session.DefaultEffort = session.Efforts[len(session.Efforts)-1]
	picker, err := sidecar.BuildInferPicker(&sidecar.InferModelsListing{Entries: []*sidecar.InferModelsEntry{
		testModelEntry("local", "local", "local"),
		testModelEntry("tee", "tee", "A1"),
		testModelEntry("plan", "plan", "none"),
		testModelEntry("key", "key", "none"),
		testModelEntry("direct", "direct", "none"),
		// a kind of a later catalog, which the core lists with the harnesses
		testModelEntry("later", "later", "none"),
		session,
	}}, nil, sidecar.PickerChat, true, "gone")
	if err != nil {
		t.Fatal(err)
	}
	groups := map[string]string{
		"local":  SidecarModelGroupDevice,
		"tee":    SidecarModelGroupTee,
		"plan":   SidecarModelGroupPlans,
		"key":    SidecarModelGroupKeys,
		"direct": SidecarModelGroupProviders,
		"later":  SidecarModelGroupSessions,
		"gone":   SidecarModelGroupGone,
		sidecarModelOfferPrefix + session.Attached.Id: SidecarModelGroupSessions,
	}
	connect.AssertEqual(t, len(picker.Rows), len(groups))
	for _, row := range picker.Rows {
		connect.AssertEqual(t, sidecarModelGroups[row.Group], groups[row.Id])
		connect.AssertEqual(t, sidecarModelPlaceOf(row), groups[row.Id])
	}
}

func TestSidecarModelSessionTakesATaskOnlyAsItWasOffered(t *testing.T) {
	now := time.UnixMilli(testModelSessionMillis)
	offered := testModelSession(t)
	id := offered.Worker.Attached.Id
	connect.AssertEqual(t, sidecarModelOffer(offered, now), id)
	connect.AssertEqual(t, sidecarModelPickable(offered), false)
	connect.AssertEqual(t, sidecarModelSingle(offered), false)
	connect.AssertEqual(t, sidecarModelOffer(offered, now.Add(-time.Millisecond)), "")
	connect.AssertEqual(t, sidecarModelOffer(offered, now.Add(sidecarModelOfferLifetime)), "")
	connect.AssertEqual(t, sidecarModelOfferListed(offered, now.Add(sidecarModelOfferShown)), false)
	for _, change := range []func(row *sidecar.InferPickerRow){
		func(row *sidecar.InferPickerRow) { row.Id = "attached+" + strings.Repeat("cd", 32) },
		func(row *sidecar.InferPickerRow) { row.Worker.Signed = true },
		func(row *sidecar.InferPickerRow) { row.Worker.Attached.Disclosure = nil },
		func(row *sidecar.InferPickerRow) { row.Worker.Attached.Closed = true },
		func(row *sidecar.InferPickerRow) { row.Worker.Attached.Permission = " " },
		func(row *sidecar.InferPickerRow) { row.Worker.Attached.WhenBusy = "never" },
		func(row *sidecar.InferPickerRow) { row.Worker.Efforts = row.Worker.Efforts[:1] },
		func(row *sidecar.InferPickerRow) { row.Tag.Recommended = true },
		func(row *sidecar.InferPickerRow) { row.WholeTask = false },
	} {
		connect.AssertEqual(t, sidecarModelOffer(testModelSession(t, change), now), "")
	}
	// two offers of one session are not one choice
	twice := testModelPicker("chat", offered, testModelSession(t, func(row *sidecar.InferPickerRow) { row.Id += "b" }))
	connect.AssertEqual(t, sidecarCheckModelPicker(twice, "chat") != nil, true)
	picked := testModelPicker("chat", offered)
	picked.Pick = offered.Id
	connect.AssertEqual(t, sidecarCheckModelPicker(picked, "chat") != nil, true)
}

func TestSidecarModelSessionRules(t *testing.T) {
	now := time.UnixMilli(testModelSessionMillis)
	for _, test := range []struct {
		settings *sidecar.InferModelsSettings
		state    string
	}{
		{settings: &sidecar.InferModelsSettings{}, state: SidecarModelSessionIdle},
		{settings: &sidecar.InferModelsSettings{Allow: []string{"harness:*"}}, state: SidecarModelSessionIdle},
		{settings: &sidecar.InferModelsSettings{Allow: []string{"harness:claude"}}, state: SidecarModelSessionIdle},
		{settings: &sidecar.InferModelsSettings{Allow: []string{"*"}}, state: SidecarModelSessionIdle},
		{settings: &sidecar.InferModelsSettings{Allow: []string{"claude"}}, state: SidecarModelSessionNotAllowed},
		{settings: &sidecar.InferModelsSettings{Allow: []string{}}, state: SidecarModelSessionNotAllowed},
		{settings: &sidecar.InferModelsSettings{Tiers: []sidecar.ModelTier{sidecar.ModelTierEnterprise}}, state: SidecarModelSessionTierOff},
		{settings: &sidecar.InferModelsSettings{NetworkTiers: []sidecar.ModelTier{sidecar.ModelTierLight}}, state: SidecarModelSessionTeamTierOff},
		{settings: &sidecar.InferModelsSettings{McpReadRule: sidecar.ComputeModelRuleFloor}, state: SidecarModelSessionTeamTeeOnly},
		{settings: &sidecar.InferModelsSettings{Unreadable: true}, state: SidecarModelSessionNotAllowed},
		{state: SidecarModelSessionUnavailable},
	} {
		row := testModelSession(t)
		connect.AssertEqual(t, sidecarModelSessionState(row, test.settings, now), test.state)
		connect.AssertEqual(t, sidecarModelSessionAllowed(row, test.settings), test.state == SidecarModelSessionIdle)
	}
	busy := testModelSession(t, func(row *sidecar.InferPickerRow) { row.Worker.Attached.Busy = true })
	connect.AssertEqual(t, sidecarModelSessionState(busy, &sidecar.InferModelsSettings{}, now), SidecarModelSessionBusy)

	closed := testModelSession(t, func(row *sidecar.InferPickerRow) { row.Worker.Attached.Closed, row.Disabled = true, "Session closed" })
	connect.AssertEqual(t, sidecarModelShown(closed, ""), true)
	connect.AssertEqual(t, sidecarModelSessionState(closed, &sidecar.InferModelsSettings{}, now), SidecarModelSessionClosed)
	// a rule hides a session, closed or not, whether or not it is named
	for _, rule := range []string{"tier", "floor", "provider", "allow", "unknown", ""} {
		for _, isClosed := range []bool{false, true} {
			refused := testModelSession(t, func(row *sidecar.InferPickerRow) {
				row.Worker.Unavailable, row.Worker.RefusedBy, row.Disabled = "model_refused", sidecar.ComputeModelRule(rule), "Unavailable"
				row.Worker.Attached.Closed = isClosed
			})
			connect.AssertEqual(t, sidecarModelShown(refused, ""), false)
			connect.AssertEqual(t, sidecarModelOffer(refused, now), "")
			connect.AssertEqual(t, sidecarModelSessionAllowed(refused, &sidecar.InferModelsSettings{}), false)
		}
	}
}

func TestSidecarModelGlobs(t *testing.T) {
	for _, test := range []struct {
		glob    string
		name    string
		matches bool
	}{
		{glob: "*", name: "", matches: true},
		{glob: "*", name: "chutes-qwen3.8-27b", matches: true},
		{glob: "chutes-*", name: "chutes-qwen3.8-27b", matches: true},
		{glob: "chutes-*", name: "nearai-glm-5"},
		{glob: "*-high", name: "chutes-qwen3.8-27b-high", matches: true},
		{glob: "a*b*c", name: "aXXbYc", matches: true},
		{glob: "a*b*c", name: "acb"},
		// the two ends do not share a character
		{glob: "ab*ba", name: "aba"},
		{glob: "ab*ba", name: "abba", matches: true},
		{glob: "gemma-3-1b", name: "gemma-3-1b", matches: true},
		{glob: "gemma-3-1b", name: "gemma-3-1b-it"},
		// no other character is special
		{glob: "gemma-3-?b", name: "gemma-3-1b"},
		{glob: "qwen3.8", name: "qwen3x8"},
	} {
		connect.AssertEqual(t, sidecarModelGlob(test.glob, test.name), test.matches)
	}
}

func testQwen() *sidecar.InferModelsEntry {
	return testModelEntry("chutes-qwen3.8-27b", "tee", "A1", func(entry *sidecar.InferModelsEntry) {
		entry.Names = []string{"chutes-qwen3.8-27b-low", "chutes-qwen3.8-27b", "chutes-qwen3.8-27b-high"}
		entry.Alias, entry.Provider = "qwen3.8-27b", "chutes"
		entry.Efforts, entry.DefaultEffort = []sidecar.InferEffort{"low", "medium", "high"}, "medium"
	})
}

func TestSidecarModelAllowAndTheTee(t *testing.T) {
	kimi, qwen := testModelEntry("openrouter-kimi-k3", "direct", "none"), testQwen()
	connect.AssertEqual(t, sidecarModelAllowed(kimi, nil), true)
	connect.AssertEqual(t, sidecarModelAllowed(kimi, []string{}), false)
	connect.AssertEqual(t, sidecarModelAllowed(qwen, []string{"chutes-qwen3.8-27b-high"}), true)
	connect.AssertEqual(t, sidecarModelAllowed(qwen, []string{"*-low"}), true)
	connect.AssertEqual(t, sidecarModelAllowed(qwen, []string{"qwen3.8-27b"}), false)
	for _, test := range []struct {
		kind    string
		label   string
		allowed bool
	}{
		{kind: "local", label: "local", allowed: true}, {kind: "tee", label: "AP", allowed: true}, {kind: "tee", label: "A1", allowed: true},
		{kind: "tee", label: "A2", allowed: true}, {kind: "tee", label: "none"}, {kind: "direct", label: "none"}, {kind: "plan", label: "none"},
	} {
		connect.AssertEqual(t, sidecarModelTeeAllowed(testModelEntry("m", test.kind, test.label)), test.allowed)
	}
}

func TestSidecarModelNamesAndEfforts(t *testing.T) {
	qwen, glm := testQwen(), testModelEntry("nearai-glm-5", "tee", "AP")
	entries := []*sidecar.InferModelsEntry{glm, qwen}
	connect.AssertEqual(t, sidecarModelEntryOf(entries, "chutes-qwen3.8-27b-low"), qwen)
	connect.AssertEqual(t, sidecarModelEntryOf(entries, "qwen3.8-27b"), qwen)
	connect.AssertEqual(t, sidecarModelEntryOf(entries, "") == nil, true)
	connect.AssertEqual(t, sidecarModelEntryOf(entries, "unknown") == nil, true)
	connect.AssertEqual(t, sidecarModelNameAt(qwen, "medium"), "chutes-qwen3.8-27b")
	connect.AssertEqual(t, sidecarModelNameAt(qwen, "low"), "chutes-qwen3.8-27b-low")
	connect.AssertEqual(t, sidecarModelNameAt(qwen, "max"), "")
	aliased := testQwen()
	aliased.Names = []string{"chutes-qwen3.8-27b", "x-qwen3.8-27b-high", "qwen3.8-27b-high"}
	connect.AssertEqual(t, sidecarModelNameAt(aliased, "high"), "qwen3.8-27b-high")
	connect.AssertEqual(t, sidecarModelEffortOf(qwen, "chutes-qwen3.8-27b-high"), "high")
	// a name that says no effort runs at the default
	connect.AssertEqual(t, sidecarModelEffortOf(qwen, "qwen3.8-27b"), "medium")

	connect.AssertEqual(t, sidecarModelAllowOf(entries, map[string]bool{"nearai-glm-5": true, "chutes-qwen3.8-27b": true, "gone": true}),
		[]string{"nearai-glm-5", "chutes-qwen3.8-27b-low", "chutes-qwen3.8-27b", "chutes-qwen3.8-27b-high"})
	connect.AssertEqual(t, sidecarModelAllowOf(entries, nil), []string{})
	// a session is no model to allow or default to
	session := testModelSession(t).Worker
	connect.AssertEqual(t, sidecarModelEntries([]*sidecar.InferModelsEntry{nil, session, qwen, testModelEntry("", "tee", "A1")}), []*sidecar.InferModelsEntry{qwen})
}

func TestSidecarModelPullsAndRates(t *testing.T) {
	for _, test := range []struct {
		done    int64
		size    int64
		percent int
	}{
		{done: 400, size: 1_000, percent: 40}, {done: 29, size: 100, percent: 29}, {done: 5_000, size: 1_000, percent: 100},
		{done: -5, size: 1_000, percent: 0}, {done: 0, size: 0, percent: -1}, {done: 99_999_999_999, size: 100_000_000_000, percent: 99},
	} {
		connect.AssertEqual(t, sidecarModelPullPercent(&sidecar.InferPullProgress{DoneByteCount: test.done, ByteCount: test.size}), test.percent)
	}
	connect.AssertEqual(t, sidecarModelPullPercent(nil), -1)
	local := &sidecar.InferModelsLocal{DecodeRates: []*sidecar.InferDecodeRate{
		nil, {Device: "Pixel 9", TokensPerSecond: 6}, {Device: "Pixel 9 Pro", TokensPerSecond: 18.9}, {Device: "none", TokensPerSecond: -1},
	}}
	connect.AssertEqual(t, sidecarModelFastestRate(local).Device, "Pixel 9 Pro")
	connect.AssertEqual(t, sidecarModelFastestRate(&sidecar.InferModelsLocal{}) == nil, true)
}

// A row says its models' shown names, and an effort only where it is not the
// model's own.
func TestSidecarModelRowNames(t *testing.T) {
	expert := testModelEntry("chatgpt-gpt-6.2-sol-high", "plan", "none")
	attached := &sidecar.InferModelsEntry{Name: "harness/claude/claude-opus-5-5", Attached: &sidecar.AttachedModelChoice{Model: "Opus 5.5"}}
	for _, test := range []struct {
		row  sidecar.InferPickerRow
		name string
		// a line each, in the order that they run
		fullNames []string
	}{
		{
			row:  sidecar.InferPickerRow{Id: "chutes-qwen3.8-27b", Name: "chutes-qwen3.8-27b", Worker: testQwen()},
			name: "Qwen3.8 27B", fullNames: []string{"chutes-qwen3.8-27b"},
		},
		{
			row:  sidecar.InferPickerRow{Id: "chutes-qwen3.8-27b-high", Name: "chutes-qwen3.8-27b-high", Worker: testQwen()},
			name: "Qwen3.8 27B · high", fullNames: []string{"chutes-qwen3.8-27b-high"},
		},
		{
			row: sidecar.InferPickerRow{
				Id: "chutes-qwen3.8-27b+fallback:chatgpt-gpt-6.2-sol-high", Name: "chutes-qwen3.8-27b with chatgpt-gpt-6.2-sol-high as backup",
				Worker: testQwen(), Mentor: expert, Role: "fallback",
			},
			name: "Qwen3.8 27B with GPT-6.2 Sol as backup", fullNames: []string{"chutes-qwen3.8-27b", "chatgpt-gpt-6.2-sol-high"},
		},
		{row: sidecar.InferPickerRow{Id: "engy-glm-5.2-low", Name: "engy-glm-5.2-low"}, name: "GLM-5.2 · low", fullNames: []string{"engy-glm-5.2-low"}},
		// a title that says it is not said twice, and a session has no such name
		{row: sidecar.InferPickerRow{Id: "house-7b", Name: "house-7b"}, name: "house-7b", fullNames: []string{}},
		{row: sidecar.InferPickerRow{Id: "attached+1", Name: "Opus 5.5 · Claude Code", Worker: attached}, name: "Opus 5.5 · Claude Code", fullNames: []string{}},
	} {
		connect.AssertEqual(t, sidecarModelRowName(&test.row), test.name)
		connect.AssertEqual(t, append([]string{}, sidecarModelRowFullNames(&test.row).getAll()...), test.fullNames)
	}
}
