//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The core of the mentor page. Safe for concurrent use.
type testMentorSource struct {
	stateLock sync.Mutex
	left      bool
	session   *sidecarMentorAgent
	default_  string
	agents    map[string]string
	rows      []*sidecar.InferPickerRow
	version   int64
	texts     bool

	pickerCount int
	saved       []string
}

func testMentorModel(name string, label string) *sidecar.InferPickerRow {
	return &sidecar.InferPickerRow{
		Id: name, Name: name, Price: "per token", Tag: sidecar.PickerTag{Measured: "2026-10-09", Source: "bench"},
		Worker: &sidecar.InferModelsEntry{Name: name, Label: sidecar.ComputeLabel(label), Signed: true, DisclosureId: testReviewDisclosure},
	}
}

func testMentorPair(worker *sidecar.InferPickerRow, mentor *sidecar.InferPickerRow, role string) *sidecar.InferPickerRow {
	return &sidecar.InferPickerRow{
		Id: worker.Id + "+" + role + ":" + mentor.Id, Worker: worker.Worker, Mentor: mentor.Worker, Role: role,
		Tag: sidecar.PickerTag{Display: "19× · projected", Projected: true},
	}
}

func newTestMentorSource() *testMentorSource {
	small, large, same := testMentorModel("small", "AP"), testMentorModel("large", "none"), testMentorModel("same", "AP")
	pair := testMentorPair(small, large, "mentor")
	small.SuggestedMentor = &sidecar.InferMentorSuggestion{Combination: pair.Id, Reason: "Improve the result", Tests: "Bench figures"}
	return &testMentorSource{
		session: &sidecarMentorAgent{name: "writer", model: "small", task: "chat"}, agents: map[string]string{},
		rows: []*sidecar.InferPickerRow{small, pair, large, same}, version: 3, texts: true,
	}
}

func (self *testMentorSource) set(set func(source *testMentorSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	set(self)
}

func (self *testMentorSource) savedNow() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.saved)
}

func (self *testMentorSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testMentorSource) agent(ctx context.Context, agentId string) (*sidecarMentorAgent, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.session == nil {
		return nil, nil
	}
	session := *self.session
	return &session, nil
}

func (self *testMentorSource) mentors(ctx context.Context) (*sidecar.HarnessMentors, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	mentors := &sidecar.HarnessMentors{Default: self.default_, Agents: map[string]string{}}
	for name, model := range self.agents {
		mentors.Agents[name] = model
	}
	return mentors, nil
}

func (self *testMentorSource) picker(ctx context.Context, task string) (*sidecar.InferPicker, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pickerCount += 1
	rows := []*sidecar.InferPickerRow{}
	for _, row := range self.rows {
		copied := *row
		rows = append(rows, &copied)
	}
	return &sidecar.InferPicker{Task: sidecar.PickerTask(task), Rows: rows}, nil
}

func (self *testMentorSource) setMentor(ctx context.Context, agent string, model string, acknowledged bool) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.saved = append(self.saved, fmt.Sprintf("%s %s %t", agent, model, acknowledged))
	if agent == "" {
		self.default_ = model
	} else {
		self.agents[agent] = model
	}
	return nil
}

func (self *testMentorSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.texts {
		return nil
	}
	return []*SidecarDisclosureText{testReviewText(self.version)}
}

type testMentorApp struct {
	*sidecarTestApp[SidecarMentorSnapshot]
	vc *SidecarMentorViewController
}

func newTestMentorApp(t *testing.T, ownerCtx context.Context, source *testMentorSource, agentId string) *testMentorApp {
	t.Helper()
	vc := newSidecarMentorViewController(ownerCtx, source, agentId, defaultSidecarViewSettings(), defaultSidecarReviewSettings())
	self := &testMentorApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarMentorSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarMentorSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarMentorSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testMentorApp) MentorChanged() {
	self.changed()
}

func (self *testMentorApp) settle() *SidecarMentorSnapshot {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	return self.vc.GetSnapshot()
}

func (self *testMentorApp) choose(model string) *SidecarMentorSnapshot {
	self.t.Helper()
	self.vc.Choose(self.vc.GetSnapshot().Revision, model)
	return self.settle()
}

// One tap pairs a model of the same label. Another label waits for its
// disclosure, whole and accepted.
func TestMentorIsOneTapUnlessItsLabelIsAnother(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestMentorSource()
		app := newTestMentorApp(t, ownerCtx, source, "a")
		defer app.vc.Close()
		app.vc.Start()
		first := app.settle()
		connect.AssertEqual(t, "writer", first.Agent)
		connect.AssertEqual(t, "", first.Mentor)
		connect.AssertEqual(t, SidecarMentorNone, first.DefaultMentor)

		paired := app.choose("same")
		connect.AssertEqual(t, "same", paired.Mentor)
		connect.AssertEqual(t, SidecarReviewStageForm, paired.Review.Stage)
		connect.AssertEqual(t, []string{"writer same false"}, source.savedNow())

		waiting := app.choose("large")
		connect.AssertEqual(t, "same", waiting.Mentor)
		connect.AssertEqual(t, SidecarReviewAskMentor, waiting.Review.Asks.Get(0).Kind)
		connect.AssertEqual(t, "none", waiting.Terms.Label)
		connect.AssertEqual(t, "AP", waiting.Terms.WorkerLabel)
		app.vc.Save(waiting.Review.Version)
		app.settle()
		connect.AssertEqual(t, 1, len(source.savedNow()))
		app.vc.Accept(waiting.Review.Version, waiting.Review.Asks.Get(0).Key, true)
		app.vc.Save(waiting.Review.Version)
		app.vc.Save(waiting.Review.Version)
		connect.AssertEqual(t, "large", app.settle().Mentor)

		connect.AssertEqual(t, SidecarMentorNone, app.choose(SidecarMentorNone).Mentor)
		connect.AssertEqual(t, []string{"writer same false", "writer large true", "writer none false"}, source.savedNow())
	})
}

func TestMentorOfAnAgentThatChangedIsNotSaved(t *testing.T) {
	for name, change := range map[string]func(source *testMentorSource){
		"another name":       func(source *testMentorSource) { source.session.name = "billing" },
		"another model":      func(source *testMentorSource) { source.session.model = "same" },
		"no session":         func(source *testMentorSource) { source.session = nil },
		"another mentor":     func(source *testMentorSource) { source.agents["writer"] = "same" },
		"another price":      func(source *testMentorSource) { source.rows[2].Price = "more" },
		"another disclosure": func(source *testMentorSource) { source.version += 1 },
		"no longer allowed":  func(source *testMentorSource) { source.rows[2].Disabled = "not allowed" },
		"another account":    func(source *testMentorSource) { source.left = true },
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestMentorSource()
			app := newTestMentorApp(t, ownerCtx, source, "a")
			defer app.vc.Close()
			app.vc.Start()
			app.settle()
			waiting := app.choose("large")
			app.vc.Accept(waiting.Review.Version, waiting.Review.Asks.Get(0).Key, true)
			source.set(change)
			app.vc.Save(waiting.Review.Version)
			app.settle()
			if saved := source.savedNow(); len(saved) != 0 {
				t.Errorf("%s: saved %v", name, saved)
			}
		})
	}
}

func TestMentorChoiceIsOfThePageShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestMentorSource()
		app := newTestMentorApp(t, ownerCtx, source, "a")
		defer app.vc.Close()
		app.vc.Start()
		shown := app.settle()
		// another model of the list was measured or priced: nothing of this choice
		source.set(func(source *testMentorSource) { source.rows = append(source.rows, testMentorModel("another", "AP")) })
		app.vc.Refresh()
		connect.AssertEqual(t, shown.Revision, app.settle().Revision)
		source.set(func(source *testMentorSource) { source.session.model = "same" })
		app.vc.Refresh()
		app.settle()
		app.vc.Choose(shown.Revision, "large")
		for _, model := range []string{"same", "unlisted", "small+mentor:large", "", "a b"} {
			app.choose(model)
		}
		connect.AssertEqual(t, 0, len(source.savedNow()))

		// a disclosure that can't be read is no reason to go on without it
		source.set(func(source *testMentorSource) { source.texts = false })
		connect.AssertEqual(t, SidecarReviewProblemRefused, app.choose("large").Review.Problem)
	})
}

// The default pairs only models of one label, so it never carries a consent.
func TestMentorDefaultAsksForNoDisclosure(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestMentorSource()
		app := newTestMentorApp(t, ownerCtx, source, "")
		defer app.vc.Close()
		app.vc.Start()
		shown := app.settle()
		connect.AssertEqual(t, "", shown.Agent)
		connect.AssertEqual(t, SidecarMentorNone, shown.Mentor)
		connect.AssertEqual(t, true, shown.Suggestion == nil)
		connect.AssertEqual(t, "large", app.choose("large").DefaultMentor)
		connect.AssertEqual(t, []string{" large false"}, source.savedNow())
	})
}

// What is true of the GPUs of a mentor's machines stands beside it wherever the page
// names it: suggested, chosen, or followed as the default.
func TestMentorPageSaysWhatIsTrueOfTheGpus(t *testing.T) {
	const sentence = "Other customers may use other graphics cards in the same machine."
	source := newTestMentorSource()
	read := func(agentsOwn string, default_ string) *sidecarMentorRead {
		mentors := &sidecar.HarnessMentors{Default: default_, Agents: map[string]string{}}
		if agentsOwn != "" {
			mentors.Agents["writer"] = agentsOwn
		}
		return &sidecarMentorRead{agent: source.session, mentors: mentors, picker: &sidecar.InferPicker{Rows: source.rows}}
	}
	connect.AssertEqual(t, "", read("large", "").mentorNote())
	source.rows[2].Worker.GpuNotes = []sidecar.AttestGpuNote{{Key: sidecar.AttestGpuNoteKeyShared, Text: sentence}}

	connect.AssertEqual(t, "Improve the result · "+sentence, read("", "").suggestion().Reason)
	for _, test := range []struct {
		agentsOwn string
		default_  string
		says      string
	}{
		{agentsOwn: "large", says: sentence},
		{default_: "large", says: sentence},
		{agentsOwn: "same", default_: "large"},
		{agentsOwn: SidecarMentorNone, default_: "large"},
		{},
	} {
		connect.AssertEqual(t, test.says, read(test.agentsOwn, test.default_).mentorNote())
	}
	silent := *source.rows[2]
	silentWorker := *silent.Worker
	silentWorker.GpuNotes = nil
	silent.Worker = &silentWorker
	// a choice made before the sentence stood there is shown again
	connect.AssertEqual(t, false, sidecarMentorRowSame(source.rows[2], &silent))
}

func TestMentorSuggestionIsAWholeSignedPair(t *testing.T) {
	suggested := func(change func(source *testMentorSource)) *SidecarMentorSuggestion {
		source := newTestMentorSource()
		change(source)
		return (&sidecarMentorRead{agent: source.session, mentors: &sidecar.HarnessMentors{}, picker: &sidecar.InferPicker{Rows: source.rows}}).suggestion()
	}
	projected := suggested(func(source *testMentorSource) {})
	connect.AssertEqual(t, SidecarMentorSuggestion{Model: "large", Tag: "19×", Projected: true, Reason: "Improve the result", Price: "per token"}, *projected)

	// figures only where both the pair and the model alone were measured, by one bench
	measure := func(source *testMentorSource) {
		source.rows[1].Tag = sidecar.PickerTag{Display: "11×", Measured: "2026-10-09", Source: "bench"}
	}
	connect.AssertEqual(t, "Bench figures", suggested(measure).Tests)
	connect.AssertEqual(t, "", suggested(func(source *testMentorSource) {
		measure(source)
		source.rows[1].Tag.Source = "another"
	}).Tests)
	connect.AssertEqual(t, "", suggested(func(source *testMentorSource) {
		measure(source)
		source.rows[0].Tag.Measured = ""
	}).Tests)

	unsigned := testMentorModel("large", "none")
	unsigned.Worker.Signed = false
	for name, change := range map[string]func(source *testMentorSource){
		"another role": func(source *testMentorSource) {
			source.rows[1] = testMentorPair(source.rows[0], source.rows[2], "fallback")
			source.rows[0].SuggestedMentor.Combination = source.rows[1].Id
		},
		"a review's role": func(source *testMentorSource) {
			source.rows[1] = testMentorPair(source.rows[0], source.rows[2], "review")
			source.rows[0].SuggestedMentor.Combination = source.rows[1].Id
		},
		"of another model":    func(source *testMentorSource) { source.rows[0].SuggestedMentor.Combination = "other+mentor:large" },
		"of itself":           func(source *testMentorSource) { source.rows[0].SuggestedMentor.Combination = "small+mentor:small" },
		"of three":            func(source *testMentorSource) { source.rows[0].SuggestedMentor.Combination += "+fallback:same" },
		"a pair not listed":   func(source *testMentorSource) { source.rows = slices.Delete(source.rows, 1, 2) },
		"an unsigned mentor":  func(source *testMentorSource) { source.rows[1].Mentor = unsigned.Worker },
		"a pair refused":      func(source *testMentorSource) { source.rows[1].Disabled = "unavailable" },
		"another worker":      func(source *testMentorSource) { source.rows[1].Worker = source.rows[3].Worker },
		"a mentor of no list": func(source *testMentorSource) { source.rows = slices.Delete(source.rows, 2, 3) },
	} {
		if suggestion := suggested(change); suggestion != nil {
			t.Errorf("%s was suggested: %+v", name, suggestion)
		}
	}
}

// A page over a catalog of thousands costs an app the same as one over ten.
func TestMentorPageHasNoListOfModels(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestMentorSource()
		small := newTestMentorApp(t, ownerCtx, source, "a")
		small.vc.Start()
		cost := sidecarBindingCostOf(t, small.settle())
		small.vc.Close()
		source.set(func(source *testMentorSource) {
			for i := range 2000 {
				source.rows = append(source.rows, testMentorModel(fmt.Sprintf("model-%d", i), "AP"))
			}
		})
		large := newTestMentorApp(t, ownerCtx, source, "a")
		defer large.vc.Close()
		large.vc.Start()
		snapshot := large.settle()
		connect.AssertEqual(t, "large", snapshot.Suggestion.Model)
		connect.AssertEqual(t, cost, sidecarBindingCostOf(t, snapshot))
		connect.AssertEqual(t, "model-1999", large.choose("model-1999").Mentor)
		time.Sleep(time.Minute)
		connect.AssertEqual(t, 4, source.pickerCount)
	})
}

// Opening reads the models once, however many there are, and none of them
// reaches the page.
func TestMentorCostsLittle(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestMentorSource()
		for i := range 2000 {
			source.rows = append(source.rows, testMentorModel(fmt.Sprintf("model-%d", i), "AP"))
		}
		app := newTestMentorApp(t, ownerCtx, source, "a")
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		connect.AssertEqual(t, 1, source.pickerCount)
		if _, byteCount := app.lastSnapshot(); 4*1024 < byteCount {
			t.Fatalf("%d bytes", byteCount)
		}
	})
}
