//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// What an agent asks as a test says it, counting what is asked. Safe for concurrent use.
type testRunQuestionsSource struct {
	stateLock sync.Mutex
	calls     []string
	now       sidecarRunQuestionsRead
	readErr   error
	answerErr error
	readDelay time.Duration
	sendDelay time.Duration
	watching  *sidecarRunQuestionsWatch
}

func (self *testRunQuestionsSource) set(change func(source *testRunQuestionsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testRunQuestionsSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testRunQuestionsSource) read(ctx context.Context, agentId string) (*sidecarRunQuestionsRead, error) {
	self.stateLock.Lock()
	self.calls = append(self.calls, "read "+agentId)
	// what a slow read answers is from when it began
	read, delay, err := self.now, self.readDelay, self.readErr
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return nil, err
		}
	}
	return &read, err
}

func (self *testRunQuestionsSource) answer(ctx context.Context, agentId string, question *sidecarRunQuestionAsked, answers []sidecarRunQuestionAnswer) error {
	said := []string{}
	for _, answer := range answers {
		if answer.isOther {
			said = append(said, fmt.Sprintf("%q", answer.other))
		} else {
			said = append(said, fmt.Sprint(answer.choices))
		}
	}
	self.stateLock.Lock()
	self.calls = append(self.calls, fmt.Sprintf("answer %s %s", question.id, strings.Join(said, " ")))
	delay := self.sendDelay
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return err
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.answerErr
}

func (self *testRunQuestionsSource) watch(agentId string, watch *sidecarRunQuestionsWatch) Sub {
	self.set(func(source *testRunQuestionsSource) { source.watching = watch })
	return newSub(func() {
		self.set(func(source *testRunQuestionsSource) { source.watching = nil })
	})
}

func (self *testRunQuestionsSource) tell(tell func(watch *sidecarRunQuestionsWatch)) {
	self.stateLock.Lock()
	watch := self.watching
	self.stateLock.Unlock()
	if watch != nil {
		tell(watch)
	}
}

func testRunQuestion(id string, change func(question *sidecarRunQuestionAsked)) *sidecarRunQuestionAsked {
	question := &sidecarRunQuestionAsked{
		id: id, runId: "run", content: id, attended: true, working: true, askedAtMillis: 1000,
		parts: []sidecarRunQuestionPart{{
			header: "Format", question: "Choose a format", recommended: 1,
			options: []sidecarRunQuestionOption{{label: "Plain", description: "Plain text"}, {label: "List", description: "Bullets"}, {label: "Table", description: "Rows"}},
		}},
	}
	if change != nil {
		change(question)
	}
	return question
}

// Two parts, the second of more than one choice.
func testRunQuestionOfTwo(id string) *sidecarRunQuestionAsked {
	return testRunQuestion(id, func(question *sidecarRunQuestionAsked) {
		second := question.parts[0]
		second.header, second.multiple = "Files", true
		question.parts = append(question.parts, second)
	})
}

type testRunQuestionsListener struct {
	changed func()
}

func (self *testRunQuestionsListener) RunQuestionsChanged() {
	self.changed()
}

type testRunQuestionsScreen struct {
	*SidecarRunQuestionsViewController
	t      *testing.T
	source *testRunQuestionsSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarRunQuestionsSnapshot]
}

// A screen that shows what waits already.
func openTestRunQuestions(t *testing.T, ownerCtx context.Context, waiting ...*sidecarRunQuestionAsked) *testRunQuestionsScreen {
	source := &testRunQuestionsSource{now: sidecarRunQuestionsRead{runId: "run", waiting: waiting}}
	member := &testSessionsMember{}
	settings := defaultSidecarRunQuestionsSettings()
	settings.SettledCount = 3
	self := &testRunQuestionsScreen{
		SidecarRunQuestionsViewController: newSidecarRunQuestionsViewController(ownerCtx, source, member, settings),
		t:                                 t,
		source:                            source,
		member:                            member,
	}
	self.app = &sidecarTestApp[SidecarRunQuestionsSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarRunQuestionsSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarRunQuestionsSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(&testRunQuestionsListener{changed: self.app.changed})
	self.app.read()
	self.SetAgent("one")
	self.Start()
	self.shows("read one", testRunQuestionStates(waiting))
	return self
}

func testRunQuestionStates(waiting []*sidecarRunQuestionAsked) string {
	states := []string{}
	for _, question := range waiting {
		states = append(states, question.id+" waiting")
	}
	return strings.Join(states, ", ")
}

// Fails unless the source was asked calls and the cards are states, "<id> <state>[ <failed>]" each.
func (self *testRunQuestionsScreen) shows(calls string, states string) *SidecarRunQuestionsSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	snapshot, _ := self.app.lastSnapshot()
	shown := []string{}
	for _, card := range snapshot.Questions.getAll() {
		shown = append(shown, strings.TrimSpace(card.Key+" "+card.State+" "+card.FailedReason))
	}
	if asked := self.source.take(); asked != calls {
		self.t.Fatalf("the source was asked %q, not %q", asked, calls)
	}
	if text := strings.Join(shown, ", "); text != states {
		self.t.Fatalf("it shows %q, not %q", text, states)
	}
	return snapshot
}

func testRunQuestionAnswers(card *SidecarRunQuestion) string {
	answers := []string{}
	for _, answer := range card.Answers.getAll() {
		answers = append(answers, answer.Header+" · "+strings.Join(append(answer.Labels.getAll(), answer.Other), ","))
	}
	return strings.Join(answers, "; ")
}

func TestSidecarRunQuestionsOneTapSendsOnceWithTheOptionsOwnIndex(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunQuestions(t, ownerCtx, testRunQuestion("q", nil))
		card := screen.app.read().Questions.Get(0)
		options := card.Parts.Get(0).Options
		if !card.OneTap || card.CanSend || !card.CanSendRecommended || !card.Working ||
			options.Get(0).Label != "List" || options.Get(0).Option != 1 || !options.Get(0).Recommended || options.Get(1).Option != 0 || options.Get(2).Option != 2 {
			t.Fatalf("the card is %+v", *card)
		}
		screen.source.set(func(source *testRunQuestionsSource) {
			source.sendDelay = time.Second
			source.now.waiting = nil
		})
		screen.Choose("q", 0, 1, true)
		screen.Choose("q", 0, 0, true)
		screen.SendRecommended("q")
		time.Sleep(time.Second / 2)
		if card := screen.app.read().Questions.Get(0); card.State != SidecarRunQuestionSending || card.CanSend || card.CanSendRecommended || !card.Parts.Get(0).Options.Get(0).Chosen {
			t.Fatalf("while it is sent it is %+v", *card)
		}
		snapshot := screen.shows("answer q [1], read one", "q answered")
		if answers := testRunQuestionAnswers(snapshot.Questions.Get(0)); answers != "Format · List," || snapshot.WaitingCount != 0 {
			t.Fatalf("the answer is %q", answers)
		}
		// the harness's own word for it changes nothing
		screen.source.tell(func(watch *sidecarRunQuestionsWatch) {
			watch.came(&sidecarRunQuestionResult{id: "q", runId: "run", state: SidecarRunQuestionAnswered, answers: []sidecarRunQuestionAnswer{{choices: []int{0}}}})
		})
		snapshot = screen.shows("read one", "q answered")
		if answers := testRunQuestionAnswers(snapshot.Questions.Get(0)); answers != "Format · List," {
			t.Fatalf("the answer became %q", answers)
		}
	})
}

func TestSidecarRunQuestionsSeveralPartsAreChosenThenSent(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunQuestions(t, ownerCtx, testRunQuestionOfTwo("q"))
		canSend := func(expected bool, what string) *SidecarRunQuestion {
			t.Helper()
			card := screen.shows("", "q waiting").Questions.Get(0)
			if card.CanSend != expected {
				t.Fatalf("%s: it can be sent: %t", what, card.CanSend)
			}
			return card
		}
		canSend(false, "nothing chosen")
		screen.Choose("q", 0, 2, true)
		screen.Choose("q", 0, 0, true)
		canSend(false, "one part chosen")
		screen.Choose("q", 1, 2, true)
		screen.Choose("q", 1, 0, true)
		card := canSend(true, "both chosen")
		if first := card.Parts.Get(0).Options; first.Get(2).Chosen || !first.Get(1).Chosen {
			t.Fatal("a part of one choice holds two")
		}
		screen.Choose("q", 1, 2, false)
		screen.Choose("q", 1, 0, false)
		canSend(false, "all taken back")
		screen.Choose("q", 1, 9, true)
		screen.Choose("q", 4, 0, true)
		screen.Choose("other", 0, 0, true)
		screen.Send("q")
		canSend(false, "none of them")

		// the person's own words take the place of a choice, and stay when they go back to one
		for text, valid := range map[string]bool{
			"  ": false, "bad\x00answer": false, strings.Repeat("α", 1025): false, "\xff": false, strings.Repeat("α", 1024): true, "Two\nlines": true,
		} {
			screen.SetOther("q", 1, true, text)
			canSend(valid, fmt.Sprintf("%.10q", text))
		}
		screen.SetOther("q", 1, true, "Only the first")
		screen.SetOther("q", 0, true, "Different")
		screen.Choose("q", 0, 1, true)
		card = canSend(true, "a choice and words")
		if part := card.Parts.Get(0); part.OtherChosen || part.Other != "Different" || !part.Options.Get(0).Chosen {
			t.Fatalf("the first part is %+v", *part)
		}
		screen.source.set(func(source *testRunQuestionsSource) { source.now.waiting = nil })
		screen.Send("q")
		snapshot := screen.shows(`answer q [1] "Only the first", read one`, "q answered")
		if answers := testRunQuestionAnswers(snapshot.Questions.Get(0)); answers != "Format · List,; Files · Only the first" {
			t.Fatalf("the answer is %q", answers)
		}
	})
}

func TestSidecarRunQuestionsAFailedAnswerIsKeptAndNotSentAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunQuestions(t, ownerCtx, testRunQuestionOfTwo("q"))
		screen.Choose("q", 0, 0, true)
		screen.SetOther("q", 1, true, "Both")
		for _, c := range []struct {
			err    error
			reason string
		}{
			{errors.New("no"), SidecarRunQuestionFailed},
			{&sidecarReadError{offline: true}, SidecarRunQuestionOffline},
		} {
			screen.source.set(func(source *testRunQuestionsSource) { source.answerErr = c.err })
			screen.Send("q")
			card := screen.shows(`answer q [0] "Both", read one`, "q waiting "+c.reason).Questions.Get(0)
			if !card.CanSend || card.Parts.Get(1).Other != "Both" {
				t.Fatalf("%s: what was chosen is gone", c.reason)
			}
		}
		// another question under its id: it is shown, with nothing of the last one's answer
		screen.source.set(func(source *testRunQuestionsSource) {
			source.answerErr = errSidecarRunQuestionChanged
			source.now.waiting = []*sidecarRunQuestionAsked{testRunQuestion("q", func(question *sidecarRunQuestionAsked) { question.content = "new" })}
		})
		screen.Send("q")
		card := screen.shows(`answer q [0] "Both", read one`, "q waiting changed").Questions.Get(0)
		if card.CanSend || card.Parts.Len() != 1 || card.Parts.Get(0).Options.Get(1).Chosen {
			t.Fatalf("the new question is %+v", *card)
		}
	})
}

// The harness's word that a question is settled holds against a read made before it and a tap made after it.
func TestSidecarRunQuestionsSettledStaysSettled(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunQuestions(t, ownerCtx, testRunQuestion("q", nil))
		screen.source.set(func(source *testRunQuestionsSource) { source.readDelay = time.Second })
		screen.source.tell(func(watch *sidecarRunQuestionsWatch) { watch.changed() })
		time.Sleep(time.Second / 2)
		withdrawn := &sidecarRunQuestionResult{id: "q", runId: "run", state: SidecarRunQuestionWithdrawn, why: "Found a preference"}
		screen.source.tell(func(watch *sidecarRunQuestionsWatch) { watch.came(withdrawn) })
		screen.Choose("q", 0, 1, true)
		card := screen.shows("read one, read one", "q withdrawn").Questions.Get(0)
		if card.Why != "Found a preference" || card.CanSendRecommended || card.CanSend || card.Answers.Len() != 0 {
			t.Fatalf("the card is %+v", *card)
		}

		// told before the question is known
		screen.source.set(func(source *testRunQuestionsSource) { source.readDelay = 0 })
		first := &sidecarRunQuestionResult{id: "early", runId: "run", state: SidecarRunQuestionAnswered, answers: []sidecarRunQuestionAnswer{{choices: []int{0}}}}
		screen.source.tell(func(watch *sidecarRunQuestionsWatch) { watch.came(first) })
		screen.shows("read one", "q withdrawn")
		screen.source.tell(func(watch *sidecarRunQuestionsWatch) {
			watch.asked(testRunQuestion("early", func(question *sidecarRunQuestionAsked) { question.askedAtMillis = 2000 }))
		})
		card = screen.shows("read one", "q withdrawn, early answered").Questions.Get(1)
		if answers := testRunQuestionAnswers(card); answers != "Format · Plain," {
			t.Fatalf("the answer is %q", answers)
		}
	})
}

// An event shows nothing to answer: only a read does.
func TestSidecarRunQuestionsAnEventAloneOffersNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunQuestions(t, ownerCtx)
		inEnclave := testRunQuestion("q", func(question *sidecarRunQuestionAsked) { question.enclave = "host.example" })
		screen.source.tell(func(watch *sidecarRunQuestionsWatch) { watch.asked(inEnclave) })
		screen.Choose("q", 0, 1, true)
		screen.shows("read one", "")
		screen.source.set(func(source *testRunQuestionsSource) {
			source.now.waiting = []*sidecarRunQuestionAsked{testRunQuestion("q", nil)}
		})
		screen.source.tell(func(watch *sidecarRunQuestionsWatch) { watch.changed() })
		if card := screen.shows("read one", "q waiting").Questions.Get(0); card.Enclave != "host.example" {
			t.Fatalf("its enclave is %q", card.Enclave)
		}
		// of another run
		screen.source.tell(func(watch *sidecarRunQuestionsWatch) {
			watch.asked(testRunQuestion("old", func(question *sidecarRunQuestionAsked) { question.runId = "before" }))
			watch.came(&sidecarRunQuestionResult{id: "old", runId: "before", state: SidecarRunQuestionCanceled})
		})
		screen.shows("read one, read one", "q waiting")
		// and the next run of the agent begins with none of this one's
		screen.source.set(func(source *testRunQuestionsSource) { source.now = sidecarRunQuestionsRead{runId: "next"} })
		screen.source.tell(func(watch *sidecarRunQuestionsWatch) { watch.changed() })
		if snapshot := screen.shows("read one", ""); snapshot.RunId != "next" || snapshot.Read.State != SidecarReadEmpty {
			t.Fatalf("the next run shows %+v", *snapshot.Read)
		}
	})
}

func TestSidecarRunQuestionDecidedForYouIsWhatWasRecommended(t *testing.T) {
	unattended := testRunQuestion("q", func(question *sidecarRunQuestionAsked) { question.attended = false })
	noDefault := testRunQuestion("q", func(question *sidecarRunQuestionAsked) {
		question.attended = false
		question.parts[0].recommended = -1
	})
	attended := testRunQuestion("q", nil)
	decided := func(timedOut bool, choices ...int) *sidecarRunQuestionResult {
		return &sidecarRunQuestionResult{id: "q", runId: "run", state: SidecarRunQuestionDecided, timedOut: timedOut, answers: []sidecarRunQuestionAnswer{{choices: choices}}}
	}
	for _, c := range []struct {
		what     string
		question *sidecarRunQuestionAsked
		result   *sidecarRunQuestionResult
		came     bool
	}{
		{"nobody there", unattended, decided(false, 1), true},
		{"nobody there, but somebody was", attended, decided(false, 1), false},
		{"nobody there, another choice", unattended, decided(false, 0), false},
		{"nobody in time", attended, decided(true, 1), true},
		{"nobody in time, though nobody was there", unattended, decided(true, 1), false},
		{"a choice with none recommended", noDefault, decided(false, 1), false},
		{"no choice with none recommended", noDefault, decided(false), true},
		{"a person who was not there", unattended, &sidecarRunQuestionResult{id: "q", runId: "run", state: SidecarRunQuestionAnswered, answers: []sidecarRunQuestionAnswer{{choices: []int{1}}}}, false},
		{"withdrawn with no reason", attended, &sidecarRunQuestionResult{id: "q", runId: "run", state: SidecarRunQuestionWithdrawn}, false},
		{"canceled", attended, &sidecarRunQuestionResult{id: "q", runId: "run", state: SidecarRunQuestionCanceled}, true},
		{"canceled with a reason", attended, &sidecarRunQuestionResult{id: "q", runId: "run", state: SidecarRunQuestionCanceled, why: "x"}, false},
		{"another run's", attended, &sidecarRunQuestionResult{id: "q", runId: "other", state: SidecarRunQuestionCanceled}, false},
	} {
		if came := c.question.came(c.result); came != c.came {
			t.Errorf("%s: it is taken: %t", c.what, came)
		}
	}
	entry := newSidecarRunQuestionEntry(noDefault)
	entry.result = decided(false)
	if card := entry.card(); card.State != SidecarRunQuestionDecided || card.Answers.Len() != 0 {
		t.Errorf("with nothing recommended it shows %+v", *card)
	}
}

func TestSidecarRunQuestionTakesOneAnswerForEachPart(t *testing.T) {
	question := testRunQuestionOfTwo("q")
	first := sidecarRunQuestionAnswer{isOther: true, other: "Different"}
	last := sidecarRunQuestionAnswer{choices: []int{1, 0}}
	for what, c := range map[string]struct {
		answers []sidecarRunQuestionAnswer
		takes   bool
	}{
		"both":             {[]sidecarRunQuestionAnswer{first, last}, true},
		"one":              {[]sidecarRunQuestionAnswer{first}, false},
		"a choice twice":   {[]sidecarRunQuestionAnswer{first, {choices: []int{1, 1}}}, false},
		"no such choice":   {[]sidecarRunQuestionAnswer{first, {choices: []int{3}}}, false},
		"words and choice": {[]sidecarRunQuestionAnswer{first, {choices: []int{1}, other: "x"}}, false},
		"two of one":       {[]sidecarRunQuestionAnswer{last, last}, false},
		"no choice":        {[]sidecarRunQuestionAnswer{first, {}}, false},
	} {
		if takes := question.takes(c.answers); takes != c.takes {
			t.Errorf("%s: it is taken: %t", what, takes)
		}
	}
	question.attended = false
	if question.takes([]sidecarRunQuestionAnswer{first, last}) {
		t.Error("a question nobody is asked takes an answer")
	}
}

// What was chosen for one agent, or by one member, is never sent for another. What was sent goes on.
func TestSidecarRunQuestionsAreTheAgentsAndTheMembers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		question := testRunQuestionOfTwo("q")
		screen := openTestRunQuestions(t, ownerCtx, question)
		screen.Choose("q", 0, 0, true)
		screen.SetOther("q", 1, true, "private draft")
		screen.SetAgent("two")
		card := screen.shows("read two", "q waiting").Questions.Get(0)
		if card.CanSend || card.Parts.Get(1).Other != "" {
			t.Fatal("another agent's question holds the last one's draft")
		}
		screen.Choose("q", 0, 0, true)
		screen.SetOther("q", 1, true, "private draft")
		screen.source.set(func(source *testRunQuestionsSource) { source.sendDelay = time.Second })
		screen.Send("q")
		screen.Stop()
		screen.shows(`answer q [0] "private draft"`, "q answered")
		screen.source.set(func(source *testRunQuestionsSource) { source.readDelay = time.Second })
		screen.Start()
		time.Sleep(time.Second / 2)
		screen.member.leave()
		snapshot := screen.shows("read two", "")
		if snapshot.Read.State != SidecarReadNotAllowed || snapshot.AgentId != "" {
			t.Fatalf("after a sign-out it shows %+v", *snapshot)
		}
		screen.SendRecommended("q")
		screen.shows("", "")
	})
}

// A long run's settled questions do not pile up, and those that wait all stay.
func TestSidecarRunQuestionsKeepTheNewestSettled(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunQuestions(t, ownerCtx, testRunQuestion("waits", nil))
		for i := range 100 {
			id := fmt.Sprintf("q%02d", i)
			screen.source.tell(func(watch *sidecarRunQuestionsWatch) {
				watch.asked(testRunQuestion(id, func(question *sidecarRunQuestionAsked) { question.askedAtMillis = int64(2000 + i) }))
				watch.came(&sidecarRunQuestionResult{id: id, runId: "run", state: SidecarRunQuestionCanceled})
			})
			sidecarViewSettle()
		}
		screen.source.take()
		screen.shows("", "waits waiting, q97 canceled, q98 canceled, q99 canceled")
		if len(screen.early) != 0 {
			t.Errorf("%d results are held for questions that are known", len(screen.early))
		}
	})
}

// A burst of news is one read more, and few calls of the app.
func TestSidecarRunQuestionsManyChangesAreFewReads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunQuestions(t, ownerCtx, testRunQuestion("q", nil))
		calls := screen.app.calls()
		for range 1000 {
			screen.source.tell(func(watch *sidecarRunQuestionsWatch) { watch.changed() })
		}
		sidecarViewSettle()
		if reads := strings.Count(screen.source.take(), "read"); reads < 1 || 3 < reads || 0 < screen.app.calls()-calls {
			t.Errorf("1000 changes of nothing are %d reads, and told the app %d times", reads, screen.app.calls()-calls)
		}
		screen.Close()
		screen.source.tell(func(watch *sidecarRunQuestionsWatch) { watch.changed() })
		screen.shows("", "q waiting")
	})
}
