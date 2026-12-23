//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

const testReviewerModel = "sample-model-high"

// The core of the reviewer page. Safe for concurrent use.
type testReviewerSource struct {
	stateLock sync.Mutex
	left      bool
	choices   string
	program_  string
	price     int64
	version   int64
	delay     time.Duration
	setErr    error
	// changes the quote before it is given
	change func(quote map[string]any)
	texts  bool

	quoted []string
	saved  []string
}

func newTestReviewerSource() *testReviewerSource {
	return &testReviewerSource{
		choices:  `{"default":{"on":true,"model":"auto"},"agents":{"writer":{"on":false,"model":"auto"}}}`,
		program_: `{"delivery_reviewer":{"choice":"named","model":"` + testReviewerModel + `","label":"AP"}}`,
		price:    123, version: 3, texts: true,
	}
}

func (self *testReviewerSource) set(set func(source *testReviewerSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	set(self)
}

func (self *testReviewerSource) savedNow() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.saved)
}

func (self *testReviewerSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testReviewerSource) reviewers(ctx context.Context) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return []byte(self.choices), nil
}

func (self *testReviewerSource) program(ctx context.Context, programId string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return []byte(self.program_), nil
}

func (self *testReviewerSource) quote(ctx context.Context, target sidecarReviewerTarget, model string) ([]byte, error) {
	encoded, delay := func() ([]byte, time.Duration) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.quoted = append(self.quoted, model)
		choice := map[string]any{"on": model != SidecarReviewerNone, "model": model}
		if model == SidecarReviewerNone {
			choice["model"] = SidecarReviewerAuto
		}
		quote := map[string]any{"choice": choice, "quote": strings.Repeat("a", 64), "summary": "The company sees what it reviews.", "worst_case_nano_usd": self.price}
		if target.isDraft {
			quote["template"] = true
		}
		if sidecarModelNameFits(model) {
			quote["disclosure"] = map[string]any{"model": model, "id": testReviewDisclosure, "version": self.version, "label": "AP"}
		}
		if self.change != nil {
			self.change(quote)
		}
		encoded, err := json.Marshal(quote)
		if err != nil {
			panic(err)
		}
		return encoded, self.delay
	}()
	return encoded, sidecarViewWait(ctx, delay)
}

func (self *testReviewerSource) setReviewer(ctx context.Context, target sidecarReviewerTarget, model string, quote string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.saved = append(self.saved, target.agent+target.program+" "+model+" "+quote[:1])
	return self.setErr
}

func (self *testReviewerSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.texts {
		return nil
	}
	return []*SidecarDisclosureText{testReviewText(self.version)}
}

type testReviewerApp struct {
	*sidecarTestApp[SidecarReviewerSnapshot]
	vc *SidecarReviewerViewController
}

func newTestReviewerApp(t *testing.T, ownerCtx context.Context, source *testReviewerSource, target sidecarReviewerTarget, model string) *testReviewerApp {
	t.Helper()
	vc := newSidecarReviewerViewController(ownerCtx, source, target, model, defaultSidecarViewSettings(), defaultSidecarReviewSettings())
	self := &testReviewerApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarReviewerSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarReviewerSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarReviewerSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testReviewerApp) ReviewerChanged() {
	self.changed()
}

func (self *testReviewerApp) settle() *SidecarReviewerSnapshot {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	return self.vc.GetSnapshot()
}

func (self *testReviewerApp) choose(model string) *SidecarReviewerSnapshot {
	self.t.Helper()
	self.vc.Choose(model)
	return self.settle()
}

func (self *testReviewerApp) save(snapshot *SidecarReviewerSnapshot) *SidecarReviewerSnapshot {
	self.t.Helper()
	for _, ask := range snapshot.Review.Asks.getAll() {
		self.vc.Accept(snapshot.Review.Version, ask.Key, true)
	}
	self.vc.Save(snapshot.Review.Version)
	return self.settle()
}

func TestReviewerIsSavedAsItWasQuoted(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewerSource()
		app := newTestReviewerApp(t, ownerCtx, source, sidecarReviewerTarget{}, "")
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, SidecarReviewerChoice{On: true, Model: SidecarReviewerAuto}, *app.settle().Choice)
		shown := app.choose(testReviewerModel)
		connect.AssertEqual(t, int64(123), shown.Terms.CheckNanoUsd)
		connect.AssertEqual(t, "AP", shown.Terms.Label)
		connect.AssertEqual(t, "This provider can read what the agent sends.", shown.Review.Asks.Get(0).Disclosure.Summary)
		connect.AssertEqual(t, false, shown.Review.CanAct)
		// a quote is no act, and neither is a tap before its disclosure was accepted
		app.vc.Save(shown.Review.Version)
		app.settle()
		connect.AssertEqual(t, 0, len(source.savedNow()))

		source.set(func(source *testReviewerSource) {
			source.choices = `{"default":{"on":true,"model":"` + testReviewerModel + `"},"agents":{}}`
		})
		saved := app.save(shown)
		connect.AssertEqual(t, SidecarReviewStageDone, saved.Review.Stage)
		connect.AssertEqual(t, testReviewerModel, saved.Choice.Model)
		app.vc.Save(shown.Review.Version)
		app.settle()
		connect.AssertEqual(t, []string{" " + testReviewerModel + " a"}, source.savedNow())
	})
}

func TestReviewerThatChangedIsNotSaved(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewerSource()
		app := newTestReviewerApp(t, ownerCtx, source, sidecarReviewerTarget{agent: "writer"}, "")
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, false, app.settle().Choice.On)
		for name, change := range map[string]func(source *testReviewerSource){
			"the price": func(source *testReviewerSource) { source.price += 1 },
			"the quote": func(source *testReviewerSource) {
				source.change = func(quote map[string]any) { quote["quote"] = strings.Repeat("b", 64) }
			},
			"the summary": func(source *testReviewerSource) {
				source.change = func(quote map[string]any) { quote["summary"] = "Another." }
			},
			"the disclosure":    func(source *testReviewerSource) { source.version += 1 },
			"no word at all":    func(source *testReviewerSource) { source.change = func(quote map[string]any) { clear(quote) } },
			"another's account": func(source *testReviewerSource) { source.left = true },
		} {
			shown := app.choose(testReviewerModel)
			source.set(change)
			if name == "another's account" {
				app.save(shown)
				connect.AssertEqual(t, SidecarReadNotAllowed, app.vc.GetSnapshot().Read.State)
			} else if snapshot := app.save(shown); snapshot.Review.Problem != SidecarReviewProblemActFailed || snapshot.Terms != nil {
				t.Errorf("%s: %q", name, snapshot.Review.Problem)
			}
			source.set(func(source *testReviewerSource) { source.change, source.left = nil, false })
			if name == "another's account" {
				break
			}
		}
		connect.AssertEqual(t, 0, len(source.savedNow()))
	})
}

func TestReviewerQuoteThatIsNotWholeIsRefused(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewerSource()
		app := newTestReviewerApp(t, ownerCtx, source, sidecarReviewerTarget{}, "")
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		disclosure := func(change func(disclosure map[string]any)) func(quote map[string]any) {
			return func(quote map[string]any) { change(quote["disclosure"].(map[string]any)) }
		}
		for name, change := range map[string]func(quote map[string]any){
			"no quote":              func(quote map[string]any) { quote["quote"] = "no" },
			"a price below nothing": func(quote map[string]any) { quote["worst_case_nano_usd"] = -1 },
			"no price":              func(quote map[string]any) { quote["worst_case_nano_usd"] = nil },
			"hidden characters":     func(quote map[string]any) { quote["summary"] = "\u202eCompany" },
			"another choice":        func(quote map[string]any) { quote["choice"] = map[string]any{"on": true, "model": "other"} },
			"half a choice":         func(quote map[string]any) { quote["choice"] = map[string]any{"model": testReviewerModel} },
			"a template's":          func(quote map[string]any) { quote["template"] = true },
			"no version":            disclosure(func(disclosure map[string]any) { disclosure["version"] = 0 }),
			"of another model":      disclosure(func(disclosure map[string]any) { disclosure["model"] = "other" }),
			"no label":              disclosure(func(disclosure map[string]any) { disclosure["label"] = "" }),
		} {
			source.set(func(source *testReviewerSource) { source.change = change })
			if snapshot := app.choose(testReviewerModel); snapshot.Review.Problem != SidecarReviewProblemRefused || snapshot.Terms != nil {
				t.Errorf("%s: %q", name, snapshot.Review.Problem)
			}
		}
		// an older daemon that says nothing of a choice turns no review off
		source.set(func(source *testReviewerSource) {
			source.change = nil
			source.choices = `{}`
		})
		app.vc.Refresh()
		connect.AssertEqual(t, SidecarStaleRefreshFailed, app.settle().Read.Stale)
		connect.AssertEqual(t, true, app.vc.GetSnapshot().Choice.On)

		// a disclosure whose words can't be read can't be accepted
		source.set(func(source *testReviewerSource) { source.texts = false })
		shown := app.choose(testReviewerModel)
		connect.AssertEqual(t, true, shown.Review.TextsUnread)
		app.save(shown)
		connect.AssertEqual(t, 0, len(source.savedNow()))
	})
}

func TestReviewerQuoteIsDroppedWithThePage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewerSource()
		app := newTestReviewerApp(t, ownerCtx, source, sidecarReviewerTarget{program: testProgramId(1)}, "")
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, testReviewerModel, app.settle().Choice.Model)
		shown := app.choose(SidecarReviewerNone)
		connect.AssertEqual(t, false, shown.Terms.Choice.On)
		connect.AssertEqual(t, true, shown.Review.CanAct)
		app.vc.Stop()
		app.vc.Start()
		connect.AssertEqual(t, true, app.settle().Terms == nil)
		app.vc.Save(shown.Review.Version)
		app.settle()
		connect.AssertEqual(t, 0, len(source.savedNow()))

		// a choice in place of one that is on its way: the first answer is no one's
		source.set(func(source *testReviewerSource) { source.delay = 5 * time.Second })
		app.vc.Choose(SidecarReviewerAuto)
		app.settle()
		app.vc.Choose(SidecarReviewerNone)
		time.Sleep(time.Minute)
		last := app.settle()
		connect.AssertEqual(t, false, last.Terms.Choice.On)

		// an answer that never came is not sent again
		source.set(func(source *testReviewerSource) { source.setErr = errors.New("the connection was lost") })
		app.vc.Save(last.Review.Version)
		time.Sleep(time.Minute)
		connect.AssertEqual(t, SidecarReviewProblemActFailed, app.settle().Review.Problem)
		connect.AssertEqual(t, []string{testProgramId(1) + " none a"}, source.savedNow())
	})
}

// The choice of a template is accepted here and saved nowhere.
func TestReviewerOfATemplateGoesToTheTemplate(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewerSource()
		app := newTestReviewerApp(t, ownerCtx, source, sidecarReviewerTarget{isDraft: true}, SidecarReviewerNone)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, false, app.settle().Choice.On)
		shown := app.choose(testReviewerModel)
		connect.AssertEqual(t, "", shown.AcceptedQuote)
		done := app.save(shown)
		connect.AssertEqual(t, testReviewerModel, done.AcceptedModel)
		connect.AssertEqual(t, strings.Repeat("a", 64), done.AcceptedQuote)
		// the choice after it takes its place
		connect.AssertEqual(t, "", app.choose(SidecarReviewerAuto).AcceptedQuote)
		connect.AssertEqual(t, 0, len(source.savedNow()))

		// a quote of the member's own setting is none of a template
		source.set(func(source *testReviewerSource) {
			source.change = func(quote map[string]any) { delete(quote, "template") }
		})
		connect.AssertEqual(t, SidecarReviewProblemRefused, app.choose(SidecarReviewerNone).Review.Problem)
	})
}

// Going over the choices quotes the last one alone, in a handful of calls, and
// what is shown stays small.
func TestReviewerCostsLittle(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewerSource()
		source.delay = 100 * time.Millisecond
		app := newTestReviewerApp(t, ownerCtx, source, sidecarReviewerTarget{}, "")
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		before := app.calls()
		for range 500 {
			app.vc.Choose(SidecarReviewerAuto)
			app.vc.Choose(testReviewerModel)
		}
		app.settle()
		if calls := app.calls() - before; 10 < calls {
			t.Fatalf("%d calls", calls)
		}
		connect.AssertEqual(t, testReviewerModel, app.vc.GetSnapshot().Terms.Choice.Model)
		if _, byteCount := app.lastSnapshot(); 8*1024 < byteCount {
			t.Fatalf("%d bytes", byteCount)
		}
	})
}
