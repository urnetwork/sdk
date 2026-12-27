//go:build !ios_extension && !js

package sdk

// The providers' page over a source that is not real. Ported from Android's
// ProviderReviewTest, which this replaces.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

const (
	testProviderRevision      = "abababababababababababababababababababababababababababababababab"
	testProviderOtherRevision = "cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"
	// 2026-12-16T12:00:00Z
	testProviderMillis = int64(1_797_422_400_000)
)

// What the core answers while one provider waits for an answer.
const testProvidersJson = `{
	"can_answer":true,
	"verified_hardware":["Chutes"],
	"providers":[
		{"provider":"engy","state":"in_use","open":false,"revision":0,"count":0,"overrun_nano_usd":0},
		{"provider":"saygm","state":"in_use","open":true,"revision":7,"count":1,"overrun_nano_usd":1950000000,
		 "stop_preview":{"policy_revision":"` + testProviderRevision + `","models":["saygm-glm-5.2-high","saygm-glm-5.2-low"],
		 "moves":[{"model":"saygm-glm-5.2-high","destination":null},{"model":"saygm-glm-5.2-low","destination":"engy"}]}}
	],
	"overruns":[{"charge_id":"00000000-0000-4000-8000-000000000001","provider":3,"provider_slug":"saygm",
		"agent_name":{"text":"build-helper","trust":"plain"},"catalog_id":"deepseek-r2",
		"declared_id":"deepseek-v4.1-flash","binding_budget":"agent_day","amount_nano_usd":2000000000,
		"overrun_nano_usd":1950000000,"settle_time_ms":1797422400000}]
}`

type testProvidersSource struct {
	stateLock sync.Mutex
	left      bool
	counts    map[string]int
	delay     time.Duration

	// the core's answer, and why there is none
	word    string
	readErr error
	// every call past a budget, newest first, a hundred a page
	calls []*SidecarModelOverrunRow

	answers   []sidecarModelProviderAnswer
	answerErr error
	// what the answer makes of the providers
	taken func(source *testProvidersSource, answer sidecarModelProviderAnswer)

	changed func()
	overrun func(provider string)
}

func newTestProvidersSource() *testProvidersSource {
	return &testProvidersSource{counts: map[string]int{}, word: testProvidersJson}
}

func (self *testProvidersSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testProvidersSource) called(ctx context.Context, name string) error {
	self.stateLock.Lock()
	self.counts[name] += 1
	delay := self.delay
	self.stateLock.Unlock()
	return sidecarViewWait(ctx, delay)
}

func (self *testProvidersSource) counted(name string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.counts[name]
}

func (self *testProvidersSource) update(change func(source *testProvidersSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

// Changes the core's answer.
func (self *testProvidersSource) replace(changes ...string) {
	self.update(func(source *testProvidersSource) {
		source.word = strings.NewReplacer(changes...).Replace(source.word)
	})
}

func (self *testProvidersSource) providers(ctx context.Context) (*sidecarModelProviders, error) {
	// what is true when it is asked, however long the answer takes
	word := func() string {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.word
	}()
	if err := self.called(ctx, "providers"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.readErr != nil {
		return nil, self.readErr
	}
	view := &sidecar.ComputeOverrunsView{}
	if err := json.Unmarshal([]byte(word), view); err != nil {
		return nil, err
	}
	return sidecarModelProvidersOfView(view)
}

func (self *testProvidersSource) overruns(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarModelOverrunRow], error) {
	if err := self.called(ctx, "overruns"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	start := 0
	if cursor != "" {
		start = 1 + slices.IndexFunc(self.calls, func(row *SidecarModelOverrunRow) bool { return row.Key == cursor })
	}
	end := min(start+100, len(self.calls))
	answer := &sidecarComputeAnswer[SidecarModelOverrunRow]{}
	for _, call := range self.calls[start:end] {
		row := *call
		answer.rows = append(answer.rows, &row)
	}
	if end < len(self.calls) {
		answer.nextCursor = self.calls[end-1].Key
	}
	return answer, nil
}

func (self *testProvidersSource) answer(ctx context.Context, answer sidecarModelProviderAnswer) error {
	if err := self.called(ctx, "answer"); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answers = append(self.answers, answer)
	if self.taken != nil {
		self.taken(self, answer)
	}
	return self.answerErr
}

func (self *testProvidersSource) listen(changed func(), overrun func(provider string)) Sub {
	self.changed, self.overrun = changed, overrun
	return newSub(func() {})
}

type testProvidersApp struct {
	*sidecarTestApp[SidecarModelProvidersSnapshot]
}

func (self *testProvidersApp) ModelProvidersViewChanged() {
	self.changed()
}

func openTestProviders(ctx context.Context, t *testing.T, source *testProvidersSource) (*SidecarModelProvidersViewController, *testProvidersApp) {
	t.Helper()
	vc := newSidecarModelProvidersViewController(ctx, source, defaultSidecarModelProvidersViewSettings())
	app := &testProvidersApp{sidecarTestApp: &sidecarTestApp[SidecarModelProvidersSnapshot]{
		t: t, since: vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarModelProvidersSnapshot) int64 { return snapshot.Version },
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

// Turns the question's row into an answered one.
func testProviderAnswered(state string, sinceAnswer int) []string {
	return []string{
		`"state":"in_use","open":true,"revision":7`,
		`"state":"` + state + `","open":false,"revision":8,"since_answer":` + strconv.Itoa(sinceAnswer) +
			`,"answer_time_ms":1797422390000,"answered_by_name":{"text":"Ana","trust":"plain"}`,
	}
}

// The row of the provider key, or an empty one.
func testProviderRow(snapshot *SidecarModelProvidersSnapshot, key string) *SidecarModelProviderRow {
	for _, row := range snapshot.Rows.getAll() {
		if row.Key == key {
			return row
		}
	}
	return &SidecarModelProviderRow{}
}

func TestSidecarModelProvidersShowWhatWaitsFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProvidersSource()
		vc, _ := openTestProviders(ownerCtx, t, source)
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, []any{snapshot.CanAnswer, snapshot.QuestionCount, snapshot.StoppedCount}, []any{true, 1, 0})
		connect.AssertEqual(t, snapshot.VerifiedHardware.getAll(), []string{"Chutes"})
		asks, quiet := snapshot.Rows.Get(0), snapshot.Rows.Get(1)
		connect.AssertEqual(t, []any{asks.Name, asks.Question, asks.CanKeep, asks.CanStop, asks.CanResume}, []any{"SayGM", true, true, true, false})
		// nothing was asked of the other, and there is nothing that a Stop of it
		// would be shown to do
		connect.AssertEqual(t, []any{quiet.Question, quiet.CanKeep, quiet.CanStop, quiet.StopUnknown}, []any{false, false, false, true})
		// what was charged stays whole, and the model that served hides not the
		// one asked for
		connect.AssertEqual(t, asks.Latest, &SidecarModelOverrunRow{
			Key: asks.Latest.Key, Provider: "saygm", SettleMillis: testProviderMillis, AmountNanoUsd: 2_000_000_000, OverrunNanoUsd: 1_950_000_000,
			LeftNanoUsd: 50_000_000, Budget: "agent_day", AgentName: "build-helper", Model: "DeepSeek R2", AskedModel: "DeepSeek V4.1 Flash",
		})
		connect.AssertEqual(t, source.counted("overruns"), 0)

		// a name in doubt is not said
		source.replace(`"trust":"plain"`, `"trust":"marked"`)
		vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Rows.Get(0).Latest.AgentName, "")

		// anyone else sees the states alone
		source.replace(`"can_answer":true`, `"can_answer":false`)
		vc.Refresh()
		vc.Ask("saygm", SidecarModelProviderKeep)
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.CanAnswer, snapshot.QuestionCount, snapshot.Review == nil}, []any{false, 0, true})
		for _, row := range snapshot.Rows.getAll() {
			connect.AssertEqual(t, []bool{row.CanKeep, row.CanStop, row.CanResume, row.StopUnknown}, []bool{false, false, false, false})
		}

		source.update(func(source *testProvidersSource) { source.left = true })
		connect.AssertEqual(t, vc.GetSnapshot().Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, vc.GetSnapshot().Rows.Len(), 0)
	})
}

// A state this build does not know, or one that contradicts itself, is never
// shown as another.
func TestSidecarModelProvidersRefuseWhatContradictsItself(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProvidersSource()
		vc, _ := openTestProviders(ownerCtx, t, source)
		for _, change := range [][]string{
			{`"state":"in_use","open":true`, `"state":"waiting","open":true`},
			{`"state":"in_use","open":true`, `"state":"paused","open":false`},
			{`"state":"in_use","open":true`, `"state":"kept","open":true`},
			{`"state":"in_use","open":true`, `"state":"stopped","open":true`},
			{`"provider":"engy"`, `"provider":"saygm"`},
			{`"revision":7`, `"revision":-1`},
		} {
			source.update(func(source *testProvidersSource) { source.word = testProvidersJson })
			source.replace(change...)
			vc.Refresh()
			sidecarViewSettle()
			connect.AssertEqual(t, vc.GetSnapshot().Read.Stale, SidecarStaleRefreshFailed)
			connect.AssertEqual(t, vc.GetSnapshot().Rows.Len(), 2)
		}
	})
}

// Without every model's outcome a provider can be kept, never stopped.
func TestSidecarModelProvidersStopNeedsEveryOutcome(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProvidersSource()
		vc, _ := openTestProviders(ownerCtx, t, source)
		for _, change := range [][]string{
			{"stop_preview", "other_preview"},
			{testProviderRevision, ""},
			{testProviderRevision, strings.Repeat("xz", 32)},
			{testProviderRevision, testProviderRevision[1:]},
			{`"saygm-glm-5.2-high","saygm-glm-5.2-low"`, `"saygm-glm-5.2-low","saygm-glm-5.2-high"`},
			{`"destination":"engy"`, `"destination":"unknown"`},
			{`"destination":"engy"`, `"destination":"saygm"`},
			{"saygm-glm-5.2-low", "saygm-glm-5.2-high"},
			{"saygm-glm-5.2-low", "engy-glm-5.2-low"},
			{"saygm-glm-5.2-low", "saygm-glm-5.2"},
			{`"model":"saygm-glm-5.2-low"`, `"model":"saygm-glm-5.2-high"`},
			{`"moves":[{"model":"saygm-glm-5.2-high","destination":null},`, `"moves":[`},
		} {
			source.update(func(source *testProvidersSource) { source.word = testProvidersJson })
			source.replace(change...)
			vc.Refresh()
			vc.Ask("saygm", SidecarModelProviderStop)
			sidecarViewSettle()
			row := vc.GetSnapshot().Rows.Get(0)
			connect.AssertEqual(t, []bool{row.CanKeep, row.CanStop, row.StopUnknown}, []bool{true, false, true})
			vc.Ask("saygm", SidecarModelProviderStop)
			sidecarViewSettle()
			connect.AssertEqual(t, vc.GetSnapshot().Review == nil, true)
		}
		connect.AssertEqual(t, source.counted("answer"), 0)
	})
}

// A Stop names each model that moves or stops, and is sent once, for exactly
// what was shown.
func TestSidecarModelProvidersAnswerWhatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProvidersSource()
		vc, _ := openTestProviders(ownerCtx, t, source)
		vc.Answer("")
		vc.Ask("unknown", SidecarModelProviderStop)
		vc.Ask("saygm", SidecarModelProviderResume)
		vc.Ask("saygm", "forget")
		vc.Ask("engy", SidecarModelProviderKeep)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Review == nil, true)

		vc.Ask("saygm", SidecarModelProviderStop)
		sidecarViewSettle()
		review := vc.GetSnapshot().Review
		connect.AssertEqual(t, []any{review.Name, review.Answer, review.MoveCount, review.StopCount}, []any{"SayGM", SidecarModelProviderStop, 1, 1})
		connect.AssertEqual(t, []SidecarModelProviderMove{*review.Moves.Get(0), *review.Moves.Get(1)}, []SidecarModelProviderMove{
			{Model: "GLM-5.2 · low", Destination: "Engy"}, {Model: "GLM-5.2 · high"},
		})

		// the network's rules changed while it was read
		source.replace(testProviderRevision, testProviderOtherRevision)
		source.changed()
		sidecarViewSettle()
		vc.Answer(review.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("answer"), 0)
		again := vc.GetSnapshot().Review
		connect.AssertEqual(t, []bool{again.Changed, again.Revision != review.Revision}, []bool{true, true})

		source.update(func(source *testProvidersSource) {
			source.taken = func(source *testProvidersSource, answer sidecarModelProviderAnswer) {
				source.word = strings.NewReplacer(testProviderAnswered("stopped", 0)...).Replace(source.word)
			}
		})
		vc.Answer(again.Revision)
		vc.Answer(again.Revision)
		vc.CancelAnswer()
		sidecarViewSettle()
		vc.Answer(again.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, source.answers, []sidecarModelProviderAnswer{
			{provider: "saygm", answer: SidecarModelProviderStop, revision: 7, policyRevision: testProviderOtherRevision},
		})
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Review == nil, snapshot.ErrorId, snapshot.StoppedCount}, []any{true, "", 1})
		row := snapshot.Rows.Get(0)
		connect.AssertEqual(t, []any{row.State, row.AnsweredBy, row.CanResume, row.CanStop, row.StopUnknown}, []any{SidecarModelProviderStopped, "Ana", true, false, false})

		// and used again
		source.update(func(source *testProvidersSource) { source.taken = nil })
		vc.Ask("saygm", SidecarModelProviderResume)
		sidecarViewSettle()
		vc.Answer(vc.GetSnapshot().Review.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, source.answers[1], sidecarModelProviderAnswer{provider: "saygm", answer: SidecarModelProviderResume, revision: 8})
	})
}

// An answer that did not come through says what the provider is now, and one
// that did without a reply is taken as given. Nothing is sent a second time.
func TestSidecarModelProvidersAnswerFailures(t *testing.T) {
	for _, test := range []struct {
		name string
		// SidecarModelProviderKeep when "", which nothing reviews
		answer string
		err    error
		// what the provider becomes, "" for as it was
		state    string
		change   []string
		readErr  error
		errorId  string
		reviewed bool
	}{
		{name: "lost reply", err: errors.New("closed"), state: "kept"},
		{name: "lost reply to a stop", answer: SidecarModelProviderStop, err: errors.New("closed"), state: "stopped"},
		{name: "another admin stopped it", err: &sidecarComputeActError{id: SidecarModelProviderErrorChanged, refused: true}, state: "stopped", errorId: SidecarModelProviderErrorAnswered},
		{name: "offline", err: &sidecarReadError{offline: true}, errorId: SidecarComputeErrorOffline},
		{name: "offline, a stop", answer: SidecarModelProviderStop, err: &sidecarReadError{offline: true}, errorId: SidecarComputeErrorOffline, reviewed: true},
		{name: "offline, and no read", err: &sidecarReadError{offline: true}, readErr: &sidecarReadError{offline: true}, errorId: SidecarComputeErrorOffline},
		{
			name: "offline, a stop, and no read", answer: SidecarModelProviderStop, err: &sidecarReadError{offline: true},
			readErr: &sidecarReadError{offline: true}, errorId: SidecarComputeErrorOffline, reviewed: true,
		},
		{name: "refused", err: &sidecarComputeActError{id: "forbidden", refused: true}, errorId: "forbidden"},
		{name: "a refused stop", answer: SidecarModelProviderStop, err: &sidecarComputeActError{id: "forbidden", refused: true}, errorId: "forbidden", reviewed: true},
		{name: "a stop that the browser's key didn't confirm", answer: SidecarModelProviderStop, err: &sidecarComputeActError{id: SidecarSaveNotConfirmed, refused: true}, errorId: SidecarSaveNotConfirmed, reviewed: true},
		{
			name: "a new question", err: &sidecarComputeActError{id: SidecarModelProviderErrorChanged, refused: true},
			change: []string{`"revision":7`, `"revision":9`}, errorId: SidecarModelProviderErrorChanged,
		},
		{
			name: "a new question before a stop", answer: SidecarModelProviderStop, err: &sidecarComputeActError{id: SidecarModelProviderErrorChanged, refused: true},
			change: []string{`"revision":7`, `"revision":9`}, errorId: SidecarModelProviderErrorChanged, reviewed: true,
		},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestProvidersSource()
			vc, _ := openTestProviders(ownerCtx, t, source)
			source.update(func(source *testProvidersSource) {
				source.answerErr = test.err
				source.taken = func(source *testProvidersSource, answer sidecarModelProviderAnswer) {
					changes := test.change
					if test.state != "" {
						changes = testProviderAnswered(test.state, 0)
					}
					source.word = strings.NewReplacer(changes...).Replace(source.word)
					source.readErr = test.readErr
				}
			})
			if test.answer == "" {
				vc.Ask("saygm", SidecarModelProviderKeep)
			} else {
				vc.Ask("saygm", test.answer)
				sidecarViewSettle()
				vc.Answer(vc.GetSnapshot().Review.Revision)
			}
			sidecarViewSettle()
			snapshot := vc.GetSnapshot()
			if snapshot.ErrorId != test.errorId || (snapshot.Review != nil) != test.reviewed || len(source.answers) != 1 {
				t.Fatalf("%s: %q, reviewed %t, %d answers", test.name, snapshot.ErrorId, snapshot.Review != nil, len(source.answers))
			}
			if snapshot.Review != nil {
				connect.AssertEqual(t, []bool{snapshot.Review.Sending, snapshot.Review.Changed}, []bool{false, test.change != nil})
			}
			vc.ClearError()
			sidecarViewSettle()
			connect.AssertEqual(t, vc.GetSnapshot().ErrorId, "")
		})
	}
}

// Keep using acts at once and once, opens no review, and says that it is on its
// way until it is answered.
func TestSidecarModelProvidersKeepActsAtOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProvidersSource()
		vc, _ := openTestProviders(ownerCtx, t, source)
		source.update(func(source *testProvidersSource) {
			source.delay = 200 * time.Millisecond
			source.taken = func(source *testProvidersSource, answer sidecarModelProviderAnswer) {
				source.word = strings.NewReplacer(testProviderAnswered("kept", 0)...).Replace(source.word)
			}
		})
		vc.Ask("saygm", SidecarModelProviderKeep)
		vc.Ask("saygm", SidecarModelProviderKeep)
		vc.Ask("saygm", SidecarModelProviderStop)
		time.Sleep(100 * time.Millisecond)
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Review == nil, snapshot.Rows.Get(0).Sending, snapshot.Rows.Get(1).Sending}, []any{true, true, false})
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		row := snapshot.Rows.Get(0)
		connect.AssertEqual(t, []any{snapshot.Review == nil, snapshot.ErrorId, row.State, row.Sending}, []any{true, "", SidecarModelProviderKept, false})
		connect.AssertEqual(t, source.answers, []sidecarModelProviderAnswer{{provider: "saygm", answer: SidecarModelProviderKeep, revision: 7}})
	})
}

// A Stop that another admin gave closes the review of one, and says so. After
// their Keep it can still be given, to what the provider is now.
func TestSidecarModelProvidersAnsweredElsewhere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProvidersSource()
		vc, _ := openTestProviders(ownerCtx, t, source)
		vc.Ask("saygm", SidecarModelProviderStop)
		sidecarViewSettle()
		source.replace(testProviderAnswered("stopped", 0)...)
		source.changed()
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Review == nil, snapshot.ErrorProvider, snapshot.ErrorId}, []any{true, "saygm", SidecarModelProviderErrorAnswered})
		row := testProviderRow(snapshot, "saygm")
		connect.AssertEqual(t, []any{row.State, row.Question, row.CanStop, row.CanKeep, row.CanResume}, []any{SidecarModelProviderStopped, false, false, false, true})
		vc.Ask("saygm", SidecarModelProviderResume)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().ErrorId, "")
		vc.CancelAnswer()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Review == nil, true)
		connect.AssertEqual(t, source.counted("answer"), 0)
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProvidersSource()
		vc, _ := openTestProviders(ownerCtx, t, source)
		vc.Ask("saygm", SidecarModelProviderStop)
		sidecarViewSettle()
		source.replace(testProviderAnswered("kept", 0)...)
		source.changed()
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Review != nil && snapshot.Review.Changed, snapshot.ErrorId}, []any{true, ""})
		row := testProviderRow(snapshot, "saygm")
		connect.AssertEqual(t, []any{row.State, row.Question, row.CanStop, row.CanKeep}, []any{SidecarModelProviderKept, false, true, false})
		connect.AssertEqual(t, source.counted("answer"), 0)
	})
}

// An event is a hint: what the person is told is read, once for each call, and
// taken back when it is no longer so.
func TestSidecarModelProvidersNotices(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProvidersSource()
		vc, _ := openTestProviders(ownerCtx, t, source)
		connect.AssertEqual(t, vc.GetSnapshot().Notices.Len(), 0)
		source.overrun("unknown")
		source.overrun("engy")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Notices.Len(), 0)
		source.overrun("saygm")
		sidecarViewSettle()
		notice := vc.GetSnapshot().Notices.Get(0)
		connect.AssertEqual(t, []any{notice.Name, notice.Again, notice.CanStop, notice.CanAnswer, notice.Overrun.LeftNanoUsd}, []any{"SayGM", false, false, true, int64(50_000_000)})
		// the same call again is the notice there is
		source.overrun("saygm")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Notices.Get(0).Key, notice.Key)

		vc.OpenNotice("another", false)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Notices.Len(), 1)
		// a tap opens the provider, and never answers
		vc.OpenNotice(notice.Key, true)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Notices.Len(), snapshot.Open.Key, snapshot.Review == nil}, []any{0, "saygm", true})
		vc.OpenNotice(notice.Key, true)
		source.overrun("saygm")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Notices.Len(), 0)

		// after a Keep, once for each UTC day, and with a Stop
		source.replace(testProviderAnswered("kept", 1)...)
		source.overrun("saygm")
		sidecarViewSettle()
		again := vc.GetSnapshot().Notices.Get(0)
		connect.AssertEqual(t, []bool{again.Again, again.CanStop}, []bool{true, true})
		source.replace("000000000001", "000000000002", "1797422400000", "1797422401000")
		source.overrun("saygm")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Notices.Get(0).Key, again.Key)
		source.replace("000000000002", "000000000003", "1797422401000", strconv.FormatInt(testProviderMillis+86_400_000, 10))
		source.overrun("saygm")
		sidecarViewSettle()
		next := vc.GetSnapshot().Notices.Get(0)
		connect.AssertEqual(t, next.Key == again.Key, false)
		vc.OpenNotice(again.Key, true)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Review == nil, true)
		vc.OpenNotice(next.Key, true)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Review.Answer, SidecarModelProviderStop)
		vc.CancelAnswer()

		// a stopped provider tells nothing more
		source.replace("000000000003", "000000000004", strconv.FormatInt(testProviderMillis+86_400_000, 10), strconv.FormatInt(testProviderMillis+2*86_400_000, 10))
		source.overrun("saygm")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Notices.Len(), 1)
		source.replace(`"state":"kept"`, `"state":"stopped"`)
		source.changed()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Notices.Len(), 0)
		connect.AssertEqual(t, source.counted("answer"), 0)
	})
}

// A member is told of their own call, with nothing to answer.
func TestSidecarModelProvidersNoticeOfAMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProvidersSource()
		source.replace(`"can_answer":true`, `"can_answer":false`)
		vc, _ := openTestProviders(ownerCtx, t, source)
		// the event comes while a read fails: it is told once one answers
		source.update(func(source *testProvidersSource) { source.readErr = errors.New("closed") })
		source.overrun("saygm")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Notices.Len(), 0)
		source.update(func(source *testProvidersSource) { source.readErr = nil })
		source.changed()
		sidecarViewSettle()
		notice := vc.GetSnapshot().Notices.Get(0)
		connect.AssertEqual(t, []bool{notice.CanAnswer, notice.CanStop, notice.Again}, []bool{false, false, false})
		source.replace(testProviderAnswered("kept", 1)...)
		source.overrun("saygm")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Notices.Len(), 0)
	})
}

// A burst of calls past a budget makes two reads at most, and what the last one
// says is told although it came while a read was out.
func TestSidecarModelProvidersReadABurstOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProvidersSource()
		source.replace(`"state":"in_use","open":true,"revision":7`, `"state":"in_use","open":false,"revision":7`)
		vc, app := openTestProviders(ownerCtx, t, source)
		source.update(func(source *testProvidersSource) { source.delay = 200 * time.Millisecond })
		reads, calls := source.counted("providers"), app.calls()
		for i := range 50 {
			if i == 25 {
				// the read that is out answers from before this
				time.Sleep(100 * time.Millisecond)
				source.replace(`"state":"in_use","open":false,"revision":7`, `"state":"in_use","open":true,"revision":7`)
			}
			source.overrun("saygm")
			source.changed()
		}
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("providers")-reads <= 2, true)
		connect.AssertEqual(t, app.calls()-calls <= 2, true)
		connect.AssertEqual(t, vc.GetSnapshot().Notices.Len(), 1)
	})
}

// Ten thousand calls: opening a provider reads what its rows need, a change that
// brings no call reads no calls, and an answer is one write and one read.
func TestSidecarModelProvidersCosts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProvidersSource()
		for i := range 10_000 {
			provider := "saygm"
			if i%2 == 0 {
				provider = "engy"
			}
			source.calls = append(source.calls, &SidecarModelOverrunRow{
				Key: fmt.Sprintf("call-%05d", 99_999-i), Provider: provider, SettleMillis: testProviderMillis - int64(i)*1_000,
				AmountNanoUsd: 2_000, OverrunNanoUsd: 1_000, LeftNanoUsd: 1_000,
			})
		}
		vc, app := openTestProviders(ownerCtx, t, source)
		connect.AssertEqual(t, []int{source.counted("providers"), source.counted("overruns")}, []int{1, 0})
		vc.OpenProvider("saygm")
		sidecarViewSettle()
		settings := defaultSidecarModelProvidersViewSettings().list
		connect.AssertEqual(t, vc.GetSnapshot().Overruns.Len(), settings.PageRowCount)
		connect.AssertEqual(t, source.counted("overruns"), 1)
		for range 8 {
			vc.LoadOlder()
			sidecarViewSettle()
		}
		rows := vc.GetSnapshot().Overruns.getAll()
		connect.AssertEqual(t, len(rows), settings.RowLimit)
		for i, row := range rows {
			connect.AssertEqual(t, row.Provider, "saygm")
			connect.AssertEqual(t, i == 0 || row.SettleMillis == rows[i-1].SettleMillis-2_000, true)
		}
		connect.AssertEqual(t, source.counted("overruns"), 9)
		app.read()
		calls := app.calls()
		for range 20 {
			source.changed()
		}
		sidecarViewSettle()
		// nothing changed, so no app is woken and no call is read
		connect.AssertEqual(t, app.calls(), calls)
		connect.AssertEqual(t, source.counted("overruns"), 9)

		reads := source.counted("providers")
		vc.Ask("saygm", SidecarModelProviderKeep)
		sidecarViewSettle()
		connect.AssertEqual(t, []int{source.counted("answer"), source.counted("providers") - reads}, []int{1, 1})

		vc.OpenProvider("engy")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Overruns.Get(0).Provider, "engy")
		vc.CloseProvider()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{vc.GetSnapshot().Open == nil, vc.GetSnapshot().Overruns.Len()}, []any{true, 0})
	})
}

// The calls behind the source, answering every answer with err.
type testProvidersCalls struct {
	sidecarModelProvidersCalls
	err error
}

func (self *testProvidersCalls) answerOverrun(ctx context.Context, decision sidecar.ComputeProviderDecision) error {
	return self.err
}

// What the core refused for want of the browser's key says so, and neither that the provider changed nor that it failed.
func TestSidecarModelProvidersAnswerWithoutTheKey(t *testing.T) {
	for want, err := range map[string]error{
		SidecarSaveNoKey:                 fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, errSidecarPresenceNoSigner),
		SidecarSaveNotConfirmed:          fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, context.Canceled),
		SidecarModelProviderErrorChanged: sidecar.ErrComputeProviderChoice,
		SidecarComputeErrorFailed:        errors.New("closed"),
	} {
		source := &sidecarModelProvidersCoreSource{calls: &testProvidersCalls{err: err}}
		id, refused := sidecarComputeActErrorOf(source.answer(t.Context(), sidecarModelProviderAnswer{provider: "saygm", answer: SidecarModelProviderStop}))
		connect.AssertEqual(t, id, want)
		connect.AssertEqual(t, refused, want != SidecarComputeErrorFailed)
	}
}
