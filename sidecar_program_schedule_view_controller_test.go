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

const (
	testReviewDisclosure = "inference:cloud"
	testReviewSchedule   = "00000000-0000-4000-8000-000000000700"
	testReviewApproval   = "00000000-0000-4000-8000-000000000701"
)

// A draft that can be reviewed, with everything a schedule may name.
func testScheduleDraft() *sidecarProgramScheduleDraft {
	draft := newSidecarProgramScheduleDraft(nil, testScheduleRunners())
	draft.zone = "UTC"
	draft.trigger.due = true
	draft.runBudget = "0.50"
	draft.monthBudget = "10"
	draft.addReach(SidecarScheduleReachTool, "read_files")
	draft.addReach(SidecarScheduleReachRecipient, "team@example.com")
	draft.allowsFinish = true
	draft.addFinish(testScheduleFinish())
	draft.cheapest = true
	return &draft
}

// The core's answer to options, as a device's daemon gives it: one agent of a
// provider with no label, checked by an independent reviewer of another.
func testScheduleReview(options sidecarJsonObject, token string) map[string]any {
	raw := func(name string) any {
		if len(options[name]) == 0 {
			return nil
		}
		return options[name]
	}
	scope := map[string]any{"calendars": []any{}, "connections": []any{}}
	for name, value := range options.object("scope") {
		scope[name] = value
	}
	schedule := map[string]any{
		"program_id": testProgramId(1), "program_entry_id": testProgramId(2), "name": "Weekly report", "manifest_sha256": strings.Repeat("0", 64),
		"trigger": raw("trigger"), "zone": raw("zone"), "runner_sidecar_id": raw("runner"), "runner_name": raw("runner_name"),
		"catch_up_minutes": raw("catch_up_minutes"), "pause_limit_minutes": raw("pause_limit_minutes"), "schedule_id": testReviewSchedule,
	}
	if options.flag("cheapest_by") {
		schedule["cheapest_by"] = true
	}
	return map[string]any{
		"review_id": token, "expires": time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339Nano),
		"timing_offer": map[string]any{"window_seconds": 3600, "saving_nano_usd": 1_000_000},
		"approval": map[string]any{
			"format": 1, "schedule": schedule, "tools": raw("tools"), "scope": scope,
			"agents": []any{map[string]any{
				"name": "writer", "model": "claude", "label": "none", "disclosure_id": testReviewDisclosure, "disclosure_version": 3,
				"reviewer": map[string]any{"choice": "auto", "model": "editor", "label": "A1", "worst_case_nano_usd": 20_000_000},
			}},
			"run_budget":   map[string]any{"period": 3, "amount": raw("run_budget_nano_usd")},
			"month_budget": map[string]any{"period": 2, "amount": raw("month_budget_nano_usd")},
			"widens":       []string{"May now mail team@example.com"},
		},
		"runners": []any{}, "candidates": []any{},
	}
}

func testReviewText(version int64) *SidecarDisclosureText {
	text := &SidecarDisclosureText{
		Version: 1, Id: testReviewDisclosure, TextVersion: version, TextRevision: 1, Locale: "en",
		Summary: "This provider can read what the agent sends.", Exposed: NewStringList(), Private: NewStringList(), Asks: true,
	}
	text.Exposed.Add("The files the agent opens")
	return text
}

// A program a test reviews. Safe for concurrent use.
type testReviewSource struct {
	stateLock sync.Mutex
	left      bool
	pageJson  map[string]any
	pageErr   error
	texts     []*SidecarDisclosureText
	reviewErr error
	// changes the core's review before it answers
	changeReview func(review map[string]any)
	delay        time.Duration
	// what each act answers, the last one again and again
	acts   []string
	actErr error

	pageCount int
	textCount int
	asked     []sidecarJsonObject
	acted     []string
}

func newTestReviewSource() *testReviewSource {
	return &testReviewSource{
		pageJson: map[string]any{
			"program": map[string]any{"id": testProgramId(1), "name": "Weekly report", "trusted": true},
			"actions": []string{"run", "schedule"},
		},
		texts: []*SidecarDisclosureText{testReviewText(3)},
		acts:  []string{`{"state":"filed","schedule_id":"` + testReviewSchedule + `","schedule_entry_id":"` + testProgramId(9) + `"}`},
	}
}

func (self *testReviewSource) set(set func(source *testReviewSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	set(self)
}

func (self *testReviewSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testReviewSource) page(ctx context.Context) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pageCount += 1
	if self.pageErr != nil {
		return nil, self.pageErr
	}
	return json.Marshal(self.pageJson)
}

func (self *testReviewSource) runners(ctx context.Context, hosted bool) ([]*SidecarProgramRunner, error) {
	runners := testScheduleRunners()
	if hosted {
		runners[0].Unfit = SidecarRunnerFits
	}
	return runners, nil
}

func (self *testReviewSource) review(ctx context.Context, options []byte) ([]byte, error) {
	review, delay, err := func() (map[string]any, time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.asked = append(self.asked, newSidecarJsonObject(options))
		if self.reviewErr != nil {
			return nil, self.delay, self.reviewErr
		}
		review := testScheduleReview(newSidecarJsonObject(options), "review-"+testProgramId(len(self.asked)))
		if self.changeReview != nil {
			self.changeReview(review)
		}
		return review, self.delay, nil
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return nil, waitErr
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(review)
}

func (self *testReviewSource) act(ctx context.Context, token string) ([]byte, error) {
	answer, delay, err := func() (string, time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.acted = append(self.acted, token)
		return self.acts[min(len(self.acted), len(self.acts))-1], self.delay, self.actErr
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return nil, waitErr
	}
	return []byte(answer), err
}

func (self *testReviewSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.textCount += 1
	return slices.Clone(self.texts)
}

type testReviewApp struct {
	*sidecarTestApp[SidecarProgramScheduleSnapshot]
	vc *SidecarProgramScheduleViewController
}

func newTestReviewApp(t *testing.T, ownerCtx context.Context, source *testReviewSource) *testReviewApp {
	t.Helper()
	vc := newSidecarProgramScheduleViewController(ownerCtx, source, testProgramId(1), defaultSidecarViewSettings(), defaultSidecarReviewSettings())
	self := &testReviewApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarProgramScheduleSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarProgramScheduleSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarProgramScheduleSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testReviewApp) ProgramScheduleChanged() {
	self.changed()
}

func (self *testReviewApp) settle() *SidecarProgramScheduleSnapshot {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	return self.vc.GetSnapshot()
}

// Fills the form in, and asks for its review.
func (self *testReviewApp) review() *SidecarProgramScheduleSnapshot {
	self.t.Helper()
	self.vc.SetDefaultZone("UTC")
	self.vc.SetHasDue(true)
	self.vc.SetRunBudget("0.50")
	self.vc.SetMonthBudget("10")
	self.vc.AddReach(SidecarScheduleReachTool, "read_files")
	self.vc.AddReach(SidecarScheduleReachRecipient, "team@example.com")
	self.vc.SetAllowsFinish(true)
	finish := testScheduleFinish()
	self.vc.AddFinish(finish.Repository, finish.Branch, finish.Target, finish.Remote, finish.Destination, finish.Practice)
	if snapshot := self.settle(); !snapshot.Review.CanReview {
		self.t.Fatalf("the form can't be reviewed: %v", snapshot.Form.Problems.getAll())
	}
	self.vc.Review()
	return self.settle()
}

func (self *testReviewApp) acceptAll() *SidecarProgramScheduleSnapshot {
	self.t.Helper()
	snapshot := self.settle()
	for _, ask := range snapshot.Review.Asks.getAll() {
		self.vc.Accept(snapshot.Review.Version, ask.Key, true)
	}
	return self.settle()
}

// The whole text of each disclosure and each price is on the sheet before
// anything can be agreed to, and one act sends one write.
func TestProgramScheduleShowsEverythingThenActsOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewSource()
		app := newTestReviewApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReviewStageForm, snapshot.Review.Stage)
		connect.AssertEqual(t, "Weekly report", snapshot.ProgramName)
		connect.AssertEqual(t, false, snapshot.Review.CanReview)

		snapshot = app.review()
		connect.AssertEqual(t, SidecarReviewStageReview, snapshot.Review.Stage)
		connect.AssertEqual(t, false, snapshot.Review.CanAct)
		review := snapshot.Review
		connect.AssertEqual(t, []string{"May now mail team@example.com"}, snapshot.Terms.Widens.getAll())
		agent := snapshot.Terms.Agents.Get(0)
		connect.AssertEqual(t, []int64{20_000_000, 40_000_000}, []int64{agent.CheckNanoUsd, agent.HoldNanoUsd})
		terms := snapshot.Terms
		connect.AssertEqual(t, []int64{500_000_000, 10_000_000_000, 1_000_000, 3600},
			[]int64{terms.RunBudgetNanoUsd, terms.MonthBudgetNanoUsd, terms.CheapestSavesNanoUsd, terms.CheapestSeconds})
		connect.AssertEqual(t, []string{"team@example.com"}, terms.Recipients.getAll())
		connect.AssertEqual(t, 1, terms.Finishes.Len())
		connect.AssertEqual(t, 2, review.Asks.Len())
		disclosure := review.Asks.Get(0)
		connect.AssertEqual(t, SidecarReviewAskModel, disclosure.Kind)
		connect.AssertEqual(t, []string{"writer"}, disclosure.Agents.getAll())
		connect.AssertEqual(t, testReviewText(3).Summary, disclosure.Disclosure.Summary)
		connect.AssertEqual(t, SidecarReviewAskFinish, review.Asks.Get(1).Kind)

		// one of the two is not both
		app.vc.Accept(review.Version, disclosure.Key, true)
		connect.AssertEqual(t, false, app.settle().Review.CanAct)
		app.vc.Act(review.Version)
		app.settle()
		connect.AssertEqual(t, 0, len(source.acted))

		snapshot = app.acceptAll()
		connect.AssertEqual(t, true, snapshot.Review.CanAct)
		app.vc.Act(review.Version)
		app.vc.Act(review.Version)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReviewStageDone, snapshot.Review.Stage)
		connect.AssertEqual(t, 1, len(source.acted))
		// done is done
		app.vc.SetRunBudget("9")
		app.vc.Act(review.Version)
		connect.AssertEqual(t, SidecarReviewStageDone, app.settle().Review.Stage)
		connect.AssertEqual(t, 1, len(source.acted))
	})
}

// An edit, another review and a review the app no longer shows leave nothing to
// act on.
func TestProgramScheduleAnEditGivesTheReviewUp(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewSource()
		app := newTestReviewApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.review()
		first := app.acceptAll().Review.Version
		app.vc.SetMonthBudget("20")
		app.vc.Act(first)
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReviewStageForm, snapshot.Review.Stage)
		if snapshot.Terms != nil || len(source.acted) != 0 {
			t.Fatal("the review of the form before was kept")
		}

		app.vc.Review()
		snapshot = app.settle()
		// nothing accepted before counts for another review
		connect.AssertEqual(t, false, snapshot.Review.Asks.Get(0).Accepted)
		app.acceptAll()
		app.vc.Act(first)
		app.settle()
		connect.AssertEqual(t, 0, len(source.acted))
		// an edit that changes nothing keeps it
		app.vc.SetMonthBudget("20")
		connect.AssertEqual(t, true, app.settle().Review.CanAct)
	})
}

// Waiting for a cheaper price is another agreement: reviewed again, accepted
// again.
func TestProgramScheduleAnotherTimingIsReviewedAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewSource()
		app := newTestReviewApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.review()
		snapshot := app.acceptAll()
		first := snapshot.Review
		connect.AssertEqual(t, false, snapshot.Terms.Cheapest)
		app.vc.SetCheapest(first.Version, true)
		snapshot = app.settle()
		connect.AssertEqual(t, 2, len(source.asked))
		connect.AssertEqual(t, true, source.asked[1].flag("cheapest_by"))
		connect.AssertEqual(t, true, snapshot.Terms.Cheapest)
		connect.AssertEqual(t, false, snapshot.Review.CanAct)
		// a switch of the sheet before it does nothing
		app.vc.SetCheapest(first.Version, false)
		app.settle()
		connect.AssertEqual(t, 2, len(source.asked))
	})
}

// A review that is not of what was asked, or says what this version can't show,
// is refused whole.
func TestProgramScheduleRefusesWhatWasNotAsked(t *testing.T) {
	schedule := func(review map[string]any) map[string]any {
		return review["approval"].(map[string]any)["schedule"].(map[string]any)
	}
	approval := func(review map[string]any) map[string]any { return review["approval"].(map[string]any) }
	scope := func(review map[string]any) map[string]any { return approval(review)["scope"].(map[string]any) }
	agent := func(review map[string]any) map[string]any {
		return approval(review)["agents"].([]any)[0].(map[string]any)
	}
	reviewer := func(review map[string]any) map[string]any { return agent(review)["reviewer"].(map[string]any) }
	for name, change := range map[string]func(review map[string]any){
		"another program":              func(review map[string]any) { schedule(review)["program_id"] = testProgramId(5) },
		"another time":                 func(review map[string]any) { schedule(review)["trigger"] = "daily 09:00" },
		"another zone":                 func(review map[string]any) { schedule(review)["zone"] = "Europe/Paris" },
		"another runner":               func(review map[string]any) { schedule(review)["runner_sidecar_id"] = testProgramId(90) },
		"waiting that was not asked":   func(review map[string]any) { schedule(review)["cheapest_by"] = true },
		"an unknown term":              func(review map[string]any) { schedule(review)["weekends"] = true },
		"an unknown reach":             func(review map[string]any) { scope(review)["phone_numbers"] = []string{} },
		"an unknown permission":        func(review map[string]any) { approval(review)["voice"] = true },
		"another branch":               func(review map[string]any) { scope(review)["finish_threads"] = []any{} },
		"a reach that is not a list":   func(review map[string]any) { scope(review)["fetch_hosts"] = "example.com" },
		"a hole in a list":             func(review map[string]any) { scope(review)["mail_domains"] = []any{nil} },
		"no agents":                    func(review map[string]any) { approval(review)["agents"] = []any{} },
		"an agent that can't be read":  func(review map[string]any) { approval(review)["agents"] = []any{agent(review), 1} },
		"an agent twice":               func(review map[string]any) { approval(review)["agents"] = []any{agent(review), agent(review)} },
		"an undisclosed provider":      func(review map[string]any) { delete(agent(review), "disclosure_id") },
		"a disclosure of no version":   func(review map[string]any) { agent(review)["disclosure_version"] = 0 },
		"an unknown label":             func(review map[string]any) { agent(review)["label"] = "private" },
		"no reviewer choice":           func(review map[string]any) { delete(agent(review), "reviewer") },
		"an unknown reviewer choice":   func(review map[string]any) { reviewer(review)["choice"] = "replaced" },
		"a reviewer with no price":     func(review map[string]any) { reviewer(review)["worst_case_nano_usd"] = nil },
		"a reviewer that overflows":    func(review map[string]any) { reviewer(review)["worst_case_nano_usd"] = int64(1) << 62 },
		"checks the run can't pay for": func(review map[string]any) { reviewer(review)["worst_case_nano_usd"] = 260_000_000 },
		"no budget":                    func(review map[string]any) { approval(review)["run_budget"] = nil },
		"an offer that saves nothing": func(review map[string]any) {
			review["timing_offer"] = map[string]any{"window_seconds": 60, "saving_nano_usd": 0}
		},
		"no handle":          func(review map[string]any) { delete(review, "review_id") },
		"one that is over":   func(review map[string]any) { review["expires"] = "1999-01-01T00:00:00Z" },
		"an unread drafting": func(review map[string]any) { approval(review)["template"] = map[string]any{"id": "evals", "drafts": 1} },
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestReviewSource()
				source.changeReview = change
				app := newTestReviewApp(t, ownerCtx, source)
				defer app.vc.Close()
				app.vc.Start()
				app.settle()
				snapshot := app.review()
				connect.AssertEqual(t, SidecarReviewStageForm, snapshot.Review.Stage)
				connect.AssertEqual(t, SidecarReviewProblemRefused, snapshot.Review.Problem)
				if snapshot.Terms != nil {
					t.Fatal("a review was shown")
				}
			})
		})
	}
}

// A schedule that is saved again as it is, as a paused one is to go on, takes
// nothing away and says nothing of it.
func TestProgramScheduleSavedAsItIsNarrowsNothing(t *testing.T) {
	options, ok := testScheduleDraft().options()
	if !ok {
		t.Fatal("the form isn't whole")
	}
	for _, test := range []struct{ narrows, unchanged, shown bool }{
		{}, {narrows: true, shown: true}, {narrows: true, unchanged: true},
	} {
		review := testScheduleReview(options, "handle")
		review["narrows"], review["unchanged"] = test.narrows, test.unchanged
		encoded, err := json.Marshal(review)
		if err != nil {
			t.Fatal(err)
		}
		held, err := newSidecarProgramScheduleReview(encoded, testProgramId(1), options, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		connect.AssertEqual(t, test.shown, held.shown.Narrows)
	}
}

// A disclosure is accepted only in the version the review names, once its text
// is there to read.
func TestProgramScheduleNeedsTheTextOfTheVersionNamed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewSource()
		source.texts = []*SidecarDisclosureText{testReviewText(2)}
		app := newTestReviewApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		snapshot := app.review()
		connect.AssertEqual(t, true, snapshot.Review.TextsUnread)
		snapshot = app.acceptAll()
		connect.AssertEqual(t, true, snapshot.Review.Asks.Get(0).Unread)
		connect.AssertEqual(t, false, snapshot.Review.Asks.Get(0).Accepted)
		connect.AssertEqual(t, false, snapshot.Review.CanAct)
		app.vc.Act(snapshot.Review.Version)
		app.settle()
		connect.AssertEqual(t, 0, len(source.acted))

		source.set(func(source *testReviewSource) { source.texts = []*SidecarDisclosureText{testReviewText(3)} })
		app.vc.Refresh()
		snapshot = app.settle()
		connect.AssertEqual(t, false, snapshot.Review.TextsUnread)
		connect.AssertEqual(t, true, app.acceptAll().Review.CanAct)

	})
}

// A review too old to act on is given up by itself, and the form stands.
func TestProgramScheduleExpires(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewSource()
		app := newTestReviewApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.review()
		version := app.acceptAll().Review.Version
		time.Sleep(10 * time.Minute)
		app.vc.Act(version)
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReviewStageForm, snapshot.Review.Stage)
		connect.AssertEqual(t, SidecarReviewProblemExpired, snapshot.Review.Problem)
		connect.AssertEqual(t, "0.50", snapshot.Form.RunBudget)
		connect.AssertEqual(t, 0, len(source.acted))
	})
}

// An act whose answer never came may have been done: it is not sent again.
func TestProgramScheduleAFailedActIsNotRepeated(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewSource()
		source.actErr = errors.New("the connection was lost")
		app := newTestReviewApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.review()
		version := app.acceptAll().Review.Version
		app.vc.Act(version)
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReviewProblemActFailed, snapshot.Review.Problem)
		connect.AssertEqual(t, SidecarReviewStageForm, snapshot.Review.Stage)
		app.vc.Act(version)
		time.Sleep(time.Hour)
		app.settle()
		connect.AssertEqual(t, 1, len(source.acted))
	})
}

// A save that failed because the storage is moving says so, with the device it waits
// for, until the person asks again.
func TestProgramScheduleNamesTheDeviceTheStorageWaitsFor(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewSource()
		source.actErr = &sidecarStorageDeviceError{err: &sidecarControlError{Reason: SidecarStorageSwitchingWaits}, name: "Studio"}
		app := newTestReviewApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.review()
		app.vc.Act(app.acceptAll().Review.Version)
		review := app.settle().Review
		connect.AssertEqual(t, []string{SidecarReviewStageForm, SidecarStorageSwitchingWaits, "Studio"}, []string{review.Stage, review.Problem, review.ProblemDeviceName})
		app.review()
		review = app.settle().Review
		connect.AssertEqual(t, []string{SidecarReviewStageReview, "", ""}, []string{review.Stage, review.Problem, review.ProblemDeviceName})
	})
}

// A schedule that waits for another device is asked after with the same review
// until it is filed; a hidden sheet does not ask.
func TestProgramScheduleWaitsForTheOtherDevice(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewSource()
		filed := source.acts[0]
		pending := `{"state":"pending","approval_id":"` + testReviewApproval + `"}`
		source.acts = []string{pending, pending, filed}
		app := newTestReviewApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.review()
		app.vc.Act(app.acceptAll().Review.Version)
		connect.AssertEqual(t, SidecarReviewStagePending, app.settle().Review.Stage)
		app.vc.Stop()
		app.settle()
		acted := len(source.acted)
		time.Sleep(time.Minute)
		connect.AssertEqual(t, acted, len(source.acted))
		app.vc.Start()
		time.Sleep(time.Minute)
		connect.AssertEqual(t, SidecarReviewStageDone, app.settle().Review.Stage)
		connect.AssertEqual(t, 3, len(source.acted))
		connect.AssertEqual(t, 1, len(slices.Compact(slices.Clone(source.acted))))
	})
}

// The answer of a review the person left is dropped, and one the sheet was
// hidden over is asked for again.
func TestProgramScheduleDropsAnAnswerItNoLongerWaitsFor(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewSource()
		source.delay = time.Minute
		app := newTestReviewApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		connect.AssertEqual(t, true, app.review().Review.Reviewing)
		app.vc.SetRunBudget("0.75")
		time.Sleep(2 * time.Minute)
		snapshot := app.settle()
		connect.AssertEqual(t, false, snapshot.Review.Reviewing)
		connect.AssertEqual(t, SidecarReviewStageForm, snapshot.Review.Stage)

		app.vc.Review()
		app.settle()
		app.vc.Stop()
		app.settle()
		app.vc.Start()
		time.Sleep(2 * time.Minute)
		connect.AssertEqual(t, SidecarReviewStageReview, app.settle().Review.Stage)
	})
}

func TestProgramScheduleIsOfAProgramThatMayBeScheduled(t *testing.T) {
	for name, one := range map[string]struct {
		state string
		set   func(source *testReviewSource)
	}{
		"not trusted": {SidecarReadNotAllowed, func(source *testReviewSource) {
			source.pageJson["program"] = map[string]any{"id": testProgramId(1), "name": "Weekly report", "trusted": false}
		}},
		"not offered":     {SidecarReadNotAllowed, func(source *testReviewSource) { source.pageJson["actions"] = []string{"run"} }},
		"another program": {SidecarReadFailed, func(source *testReviewSource) { source.pageJson["program"].(map[string]any)["id"] = testProgramId(2) }},
		"no surface":      {SidecarReadUnavailable, func(source *testReviewSource) { source.pageErr = &sidecarReadError{state: SidecarReadUnavailable} }},
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestReviewSource()
				one.set(source)
				app := newTestReviewApp(t, ownerCtx, source)
				defer app.vc.Close()
				app.vc.Start()
				snapshot := app.settle()
				connect.AssertEqual(t, one.state, snapshot.Read.State)
				if snapshot.Form != nil {
					t.Fatal("a form was shown")
				}
			})
		})
	}
}

// The person signs out while the sheet is open: nothing of it is left, and
// nothing is sent.
func TestProgramScheduleEndsWithTheMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewSource()
		app := newTestReviewApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.review()
		version := app.acceptAll().Review.Version
		source.set(func(source *testReviewSource) { source.left = true })
		app.vc.Act(version)
		snapshot := app.settle()
		if len(source.acted) != 0 || snapshot.Terms != nil || snapshot.Form != nil || snapshot.ProgramName != "" {
			t.Fatalf("%d acts, %+v", len(source.acted), snapshot)
		}
	})
}

// Opening is one read of the page; typing is a handful of calls with the form
// alone in each; and a review with every kind of term stays small.
func TestProgramScheduleCostsLittle(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestReviewSource()
		app := newTestReviewApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		connect.AssertEqual(t, 1, source.pageCount)
		before := app.calls()
		for i := range 1000 {
			app.vc.SetRunBudget("0." + strings.Repeat("1", i%9+1))
		}
		app.settle()
		if calls := app.calls() - before; 10 < calls {
			t.Fatalf("%d calls", calls)
		}
		connect.AssertEqual(t, "0.1", app.vc.GetSnapshot().Form.RunBudget)
		app.review()
		if _, byteCount := app.lastSnapshot(); 8*1024 < byteCount {
			t.Fatalf("%d bytes", byteCount)
		}
		connect.AssertEqual(t, []int{1, 1, 1}, []int{source.pageCount, len(source.asked), source.textCount})
	})
}

// The device in hand is offered where the sidecar that answers for the program says
// that it starts schedules, not where one is only there.
func TestScheduleFormAsksWhetherThisDeviceRunsSchedules(t *testing.T) {
	for hosted, unfit := range map[any]string{nil: SidecarRunnerThisDevice, false: SidecarRunnerThisDevice, true: SidecarRunnerFits} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestReviewSource()
			if hosted != nil {
				source.pageJson["runs_schedules"] = hosted
			}
			app := newTestReviewApp(t, ownerCtx, source)
			defer app.vc.Close()
			app.vc.Start()
			connect.AssertEqual(t, unfit, app.settle().Form.Runners.Get(0).Unfit)
		})
	}
	for goos, unfit := range map[string]string{
		"android": SidecarRunnerThisDevice, "ios": SidecarRunnerThisDevice, "js": SidecarRunnerThisDevice,
		"darwin": SidecarRunnerNotStarting, "linux": SidecarRunnerNotStarting, "windows": SidecarRunnerNotStarting,
	} {
		connect.AssertEqual(t, unfit, sidecarRunnerUnhosted(goos))
	}
}

func TestProgramRunnersSayWhyTheyCannotRun(t *testing.T) {
	id := newId([16]byte{15: 1})
	for unfit, device := range map[string]*SidecarDevice{
		SidecarRunnerFits:       {State: SidecarDeviceLive},
		SidecarRunnerThisDevice: {State: SidecarDeviceLive, This: true},
		SidecarRunnerReadOnly:   {State: SidecarDeviceLive, ReadOnly: true},
		SidecarRunnerTemporary:  {State: SidecarDeviceLive, Ephemeral: true},
		SidecarRunnerNotLive:    {State: SidecarDeviceParked},
	} {
		device.SidecarId = id
		device.Name = "studio\u202e"
		runner := newSidecarProgramRunner(device, SidecarRunnerThisDevice)
		connect.AssertEqual(t, []string{unfit, "studio", id.IdStr}, []string{runner.Unfit, runner.Name, runner.Key})
		connect.AssertEqual(t, device.This, runner.This)
	}

	// a computer's own daemon runs it, unless the device is unfit for another reason
	for unfit, device := range map[string]*SidecarDevice{
		SidecarRunnerFits:      {State: SidecarDeviceLive, This: true},
		SidecarRunnerReadOnly:  {State: SidecarDeviceLive, This: true, ReadOnly: true},
		SidecarRunnerTemporary: {State: SidecarDeviceLive, This: true, Ephemeral: true},
		SidecarRunnerNotLive:   {State: SidecarDeviceParked, This: true},
	} {
		device.SidecarId = id
		runner := newSidecarProgramRunner(device, SidecarRunnerFits)
		connect.AssertEqual(t, unfit, runner.Unfit)
		connect.AssertEqual(t, true, runner.This)
	}
}
