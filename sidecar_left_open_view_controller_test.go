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

// What is left open as a test says it, counting what is asked. Safe for concurrent use.
type testLeftOpenSource struct {
	stateLock sync.Mutex
	calls     []string
	answer    *sidecarLeftOpenAnswer
	readErr   error
	previewOf func(choice *sidecarLeftOpenChoice) (*sidecarLeftOpenPreview, error)
	applyErr  error
	delay     time.Duration
	watcher   func()

	// the folders kept, or why they can't be read, and how often that was asked, which is not among the calls
	kept      int
	keptErr   error
	keptDelay time.Duration
	keptReads int
	// a message that a run would send waits
	held     bool
	heldTold func(none bool)
}

func newTestLeftOpenSource(items ...*sidecarLeftOpenItem) *testLeftOpenSource {
	return &testLeftOpenSource{
		answer: testLeftOpenAnswer(items...),
		previewOf: func(choice *sidecarLeftOpenChoice) (*sidecarLeftOpenPreview, error) {
			return testLeftOpenPreview("digest "+choice.verb+" "+choice.itemKey, 1), nil
		},
	}
}

func testLeftOpenPreview(digest string, fileCount int) *sidecarLeftOpenPreview {
	preview := &sidecarLeftOpenPreview{digest: digest, title: "Finish work"}
	add := func(effect *SidecarLeftOpenEffect) {
		effect.place = len(preview.effects)
		effect.Key = sidecarLeftOpenEffectKey(effect.place)
		preview.effects = append(preview.effects, effect)
	}
	add(&SidecarLeftOpenEffect{Kind: SidecarLeftOpenEffectStep, Text: "work", Step: &SidecarLeftOpenStep{Repository: "app", Branch: "work"}})
	for i := range fileCount {
		add(&SidecarLeftOpenEffect{Kind: SidecarLeftOpenEffectCommitFile, Text: fmt.Sprintf("file-%d.go", i)})
	}
	return preview
}

// An item by its key: "q1" a question, "w1" work in app, "p1" a problem, "d1" one that was dropped.
func testLeftOpenItem(key string) *sidecarLeftOpenItem {
	item := &sidecarLeftOpenItem{row: SidecarLeftOpenRow{
		Key: key, Revision: key + "-1", State: SidecarLeftOpenStateOpen, WaitsOn: "person", Title: "The " + key, CanFinish: true, CanDrop: true,
		openedMillis: int64(key[1]),
	}}
	switch key[0] {
	case 'q':
		item.row.Kind = SidecarLeftOpenQuestion
		item.row.GroupKey = sidecarLeftOpenGroupKey(SidecarLeftOpenWaiting, "", "")
	case 'p':
		item.row.Kind = SidecarLeftOpenProblem
		item.row.GroupKey = sidecarLeftOpenGroupKey(SidecarLeftOpenWaiting, "", "")
		item.programId = "program"
		item.runIds = []string{"r1", "r2"}
	case 'w':
		item.row.Kind = SidecarLeftOpenWork
		item.row.Repository = "app"
		item.row.RunId = "run"
		item.row.AgentId = "agent"
		item.row.GroupKey = sidecarLeftOpenGroupKey(SidecarLeftOpenRepository, "", "app")
	case 'd':
		item.row.Kind = SidecarLeftOpenWork
		item.row.State = SidecarLeftOpenStateDropped
		item.row.CanFinish, item.row.CanDrop, item.row.CanRestore = false, false, true
		item.row.ClosedMillis = 1000
		item.row.GroupKey = sidecarLeftOpenGroupKey(SidecarLeftOpenDropped, "", "")
	}
	return item
}

func testLeftOpenAnswer(items ...*sidecarLeftOpenItem) *sidecarLeftOpenAnswer {
	answer := &sidecarLeftOpenAnswer{items: items}
	for _, item := range items {
		if item.isOpen() {
			switch item.row.Kind {
			case SidecarLeftOpenQuestion:
				answer.questionCount += 1
			case SidecarLeftOpenWork:
				answer.workCount += 1
			case SidecarLeftOpenProblem:
				answer.problemCount += 1
			}
		}
		group := answer.group(item.row.GroupKey)
		if group == nil {
			kind, _, _ := strings.Cut(item.row.GroupKey, "/")
			group = &SidecarLeftOpenGroup{Key: item.row.GroupKey, Kind: kind, Repository: item.row.Repository}
			answer.groups = append(answer.groups, group)
		}
		group.RowCount += 1
		if item.finishesInBatch() {
			group.FinishCount += 1
		}
	}
	return answer
}

func (self *testLeftOpenSource) set(change func(source *testLeftOpenSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testLeftOpenSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testLeftOpenSource) called(ctx context.Context, call string) error {
	delay := func() time.Duration {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.calls = append(self.calls, call)
		return self.delay
	}()
	if 0 < delay {
		return sidecarViewWait(ctx, delay)
	}
	return nil
}

func (self *testLeftOpenSource) watch(changed func()) Sub {
	self.set(func(source *testLeftOpenSource) { source.watcher = changed })
	changed()
	return newSub(func() {
		self.set(func(source *testLeftOpenSource) { source.watcher = nil })
	})
}

// The device says that what is left open is items now.
func (self *testLeftOpenSource) changes(items ...*sidecarLeftOpenItem) {
	self.stateLock.Lock()
	self.answer = testLeftOpenAnswer(items...)
	watcher := self.watcher
	self.stateLock.Unlock()
	if watcher != nil {
		watcher()
	}
}

func (self *testLeftOpenSource) read(ctx context.Context) (*sidecarLeftOpenAnswer, error) {
	if err := self.called(ctx, "read"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.readErr != nil {
		return nil, self.readErr
	}
	answer := *self.answer
	return &answer, nil
}

func (self *testLeftOpenSource) keptCount(ctx context.Context) (int, error) {
	self.stateLock.Lock()
	self.keptReads += 1
	delay := self.keptDelay
	self.stateLock.Unlock()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return 0, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.kept, self.keptErr
}

func (self *testLeftOpenSource) watchNoneHeld(told func(none bool)) Sub {
	self.stateLock.Lock()
	self.heldTold = told
	held := self.held
	self.stateLock.Unlock()
	told(!held)
	return newSub(func() {
		self.set(func(source *testLeftOpenSource) { source.heldTold = nil })
	})
}

// A message that a run would send waits for the person, or no more.
func (self *testLeftOpenSource) holds(held bool) {
	self.stateLock.Lock()
	self.held = held
	told := self.heldTold
	self.stateLock.Unlock()
	if told != nil {
		told(!held)
	}
}

func (self *testLeftOpenSource) acknowledge(ctx context.Context, notice string) error {
	return self.called(ctx, "seen "+notice)
}

func (self *testLeftOpenSource) preview(ctx context.Context, choice *sidecarLeftOpenChoice) (*sidecarLeftOpenPreview, error) {
	if err := self.called(ctx, "preview "+choice.verb+" "+choice.itemKey+choice.repository+choice.backlog); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.previewOf(choice)
}

func (self *testLeftOpenSource) apply(ctx context.Context, choice *sidecarLeftOpenChoice, digest string) error {
	if err := self.called(ctx, "apply "+choice.verb+" "+choice.itemKey+" with "+digest); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.applyErr
}

type testLeftOpenScreen struct {
	*SidecarLeftOpenViewController
	t      *testing.T
	source *testLeftOpenSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarLeftOpenSnapshot]
	rows   sidecarTestHolder[SidecarLeftOpenRow]
}

type testLeftOpenListener struct {
	changed func()
}

func (self *testLeftOpenListener) LeftOpenChanged() {
	self.changed()
}

func openTestLeftOpen(t *testing.T, ownerCtx context.Context, source *testLeftOpenSource) *testLeftOpenScreen {
	member := &testSessionsMember{}
	self := &testLeftOpenScreen{
		SidecarLeftOpenViewController: newSidecarLeftOpenViewController(ownerCtx, source, member, defaultSidecarLeftOpenSettings()),
		t:                             t,
		source:                        source,
		member:                        member,
	}
	self.app = &sidecarTestApp[SidecarLeftOpenSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarLeftOpenSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarLeftOpenSnapshot) {
			self.rows.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
		},
	}
	self.AddListener(&testLeftOpenListener{changed: self.app.changed})
	self.app.read()
	self.Start()
	return self
}

func (self *testLeftOpenScreen) settled() *SidecarLeftOpenSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	last, _ := self.app.lastSnapshot()
	return last
}

func (self *testLeftOpenScreen) keys() string {
	keys := []string{}
	for _, row := range self.rows.rows {
		keys = append(keys, row.Key)
	}
	return strings.Join(keys, " ")
}

// The counts are the core's, what waits on the person comes first, and one read answers for each change.
func TestSidecarLeftOpenCountsAndOrder(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestLeftOpenSource(testLeftOpenItem("w2"), testLeftOpenItem("d1"), testLeftOpenItem("p1"), testLeftOpenItem("q2"), testLeftOpenItem("w1"), testLeftOpenItem("q1"))
		screen := openTestLeftOpen(t, ownerCtx, source)
		snapshot := screen.settled()
		if screen.keys() != "q1 q2 p1 w1 w2 d1" || snapshot.Read.State != SidecarReadContent {
			t.Fatalf("it shows %s, %s", screen.keys(), snapshot.Read.State)
		}
		if snapshot.OpenCount != 5 || snapshot.QuestionCount != 2 || snapshot.WorkCount != 2 || snapshot.ProblemCount != 1 || snapshot.WaitingCount != 5 ||
			snapshot.DroppedCount != 1 || snapshot.FinishCount != 2 || snapshot.CanSearch || snapshot.Review != nil || snapshot.Item != nil {
			t.Fatalf("it counts %+v", *snapshot)
		}
		if calls := source.take(); calls != "read" {
			t.Fatalf("the source was asked %q", calls)
		}

		// only what changed crosses
		crossed := screen.rows.addedRowCount
		source.changes(testLeftOpenItem("w1"), testLeftOpenItem("d1"), testLeftOpenItem("q1"), testLeftOpenItem("q3"))
		if snapshot = screen.settled(); screen.keys() != "q1 q3 w1 d1" || screen.rows.addedRowCount-crossed != 1 || snapshot.OpenCount != 3 {
			t.Fatalf("after a change it shows %s, %d open, and %d rows crossed", screen.keys(), snapshot.OpenCount, screen.rows.addedRowCount-crossed)
		}
		source.changes()
		if snapshot = screen.settled(); snapshot.Read.State != SidecarReadEmpty || snapshot.OpenCount != 0 {
			t.Fatalf("with nothing left it is %+v", *snapshot.Read)
		}
		source.set(func(source *testLeftOpenSource) { source.readErr = errors.New("away") })
		screen.Retry()
		if snapshot = screen.settled(); snapshot.Read.State != SidecarReadEmpty || snapshot.Read.Stale != SidecarStaleRefreshFailed || !snapshot.Read.CanRetry {
			t.Fatalf("a refresh that failed shows %+v", *snapshot.Read)
		}
	})
}

// The reminder is seen by who looks at the list, not at the indicator, and is said once.
func TestSidecarLeftOpenReminder(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestLeftOpenSource(testLeftOpenItem("q1"))
		source.answer.notice = "n1"
		screen := openTestLeftOpen(t, ownerCtx, source)
		if snapshot := screen.settled(); !snapshot.HasReminder || source.take() != "read" {
			t.Fatal("the indicator said that the reminder was seen, or does not show it")
		}
		screen.SetLooking(true)
		screen.settled()
		screen.Retry()
		screen.settled()
		if calls := source.take(); calls != "seen n1, read" {
			t.Fatalf("the source was asked %q", calls)
		}
	})
}

// A decision is made on what its review showed, once.
func TestSidecarLeftOpenConfirmsWhatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestLeftOpenSource(testLeftOpenItem("w1"), testLeftOpenItem("q1"), testLeftOpenItem("d1"))
		screen := openTestLeftOpen(t, ownerCtx, source)
		screen.settled()
		source.take()

		screen.Finish("w1", "w1-0")
		screen.Restore("w1", "w1-1")
		screen.Drop("d1", "d1-1")
		screen.FinishRecommended("w1", "w1-1")
		if snapshot := screen.settled(); snapshot.Review != nil || source.take() != "" {
			t.Fatal("it reviews an item as it was before, or what the item does not offer")
		}

		screen.OpenItem("w1")
		screen.Finish("w1", "w1-1")
		snapshot := screen.settled()
		review := snapshot.Review
		if snapshot.Item == nil || review == nil || !review.CanConfirm || review.Title != "Finish work" || review.StepCount != 1 || review.CommitFileCount != 1 ||
			review.Rows.Len() != 2 && review.List.Count != 2 {
			t.Fatalf("the review is %+v", review)
		}
		screen.Confirm(review.Version + 1)
		screen.settled()
		if calls := source.take(); calls != "preview finish w1" {
			t.Fatalf("the source was asked %q", calls)
		}
		source.set(func(source *testLeftOpenSource) { source.delay = time.Second })
		screen.Confirm(review.Version)
		screen.Confirm(review.Version)
		time.Sleep(time.Second / 2)
		if during := screen.app.read().Review; !during.Confirming || during.CanConfirm {
			t.Fatalf("while it is made it is %+v", during)
		}
		snapshot = screen.settled()
		if calls := source.take(); calls != "apply finish w1 with digest finish w1, read" {
			t.Fatalf("the source was asked %q", calls)
		}
		if snapshot.Review != nil || snapshot.Item != nil || snapshot.Outcome == nil || snapshot.Outcome.OutcomeId != SidecarLeftOpenOutcomeDone || snapshot.Outcome.Verb != SidecarLeftOpenFinish {
			t.Fatalf("after it was made it is %+v", *snapshot)
		}

		screen.Restore("d1", "d1-1")
		screen.Confirm(screen.settled().Review.Version)
		screen.settled()
		if calls := source.take(); calls != "preview restore d1, apply restore d1 with digest restore d1, read" {
			t.Fatalf("the source was asked %q", calls)
		}
	})
}

// What came of a decision that was not made says whether it can be sent again. One that may have been made is not.
// Leaving the page ends the read of a review, which is read again once the page is back.
func TestSidecarLeftOpenReviewIsReadAgainAfterThePageWasLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestLeftOpenSource(testLeftOpenItem("w1"))
		screen := openTestLeftOpen(t, ownerCtx, source)
		screen.settled()
		source.set(func(source *testLeftOpenSource) { source.delay = time.Second })
		screen.Drop("w1", "w1-1")
		time.Sleep(time.Second / 2)
		screen.Stop()
		time.Sleep(time.Minute)
		source.take()
		screen.Start()
		if review := screen.settled().Review; review == nil || !review.CanConfirm || strings.Count(source.take(), "preview drop w1") != 1 {
			t.Fatalf("the review is %+v", review)
		}
		// one that was read stays as it was shown
		screen.Stop()
		screen.settled()
		source.take()
		screen.Start()
		if review := screen.settled().Review; review == nil || !review.CanConfirm || strings.Contains(source.take(), "preview") {
			t.Fatalf("the review is %+v", review)
		}
	})
}

func TestSidecarLeftOpenOutcomes(t *testing.T) {
	for _, test := range []struct {
		err       error
		outcomeId string
		again     bool
	}{
		{errSidecarLeftOpenChanged, SidecarLeftOpenOutcomeChanged, false},
		{errors.Join(errSidecarLeftOpenUnsure, errors.New("the line went")), SidecarLeftOpenOutcomeUnknown, false},
		{&sidecarReadError{offline: true}, SidecarLeftOpenOutcomeOffline, true},
		{errors.New("no"), SidecarLeftOpenOutcomeRefused, false},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestLeftOpenSource(testLeftOpenItem("w1"))
			source.applyErr = test.err
			screen := openTestLeftOpen(t, ownerCtx, source)
			screen.settled()
			screen.Drop("w1", "w1-1")
			shown := screen.settled().Review
			screen.Confirm(shown.Version)
			review := screen.settled().Review
			if review == nil || review.OutcomeId != test.outcomeId || review.CanConfirm != test.again || review.Confirming {
				t.Fatalf("after %v it is %+v", test.err, review)
			}
			source.take()
			screen.Confirm(shown.Version)
			screen.settled()
			if sent := strings.Contains(source.take(), "apply"); sent != test.again {
				t.Fatalf("after %v it was sent again: %t", test.err, sent)
			}
			// read again it can be decided anew
			source.set(func(source *testLeftOpenSource) { source.applyErr = nil })
			screen.RetryReview()
			if review = screen.settled().Review; !review.CanConfirm || review.OutcomeId != "" || review.Version == shown.Version {
				t.Fatalf("read again after %v it is %+v", test.err, review)
			}
		})
	}
}

// What changes under a review takes its Confirm away until it is read again, and another member sees none of it.
func TestSidecarLeftOpenReviewOfWhatChanged(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestLeftOpenSource(testLeftOpenItem("w1"), testLeftOpenItem("w2"), testLeftOpenItem("q1"))
		screen := openTestLeftOpen(t, ownerCtx, source)
		screen.settled()
		groupKey := testLeftOpenItem("w1").row.GroupKey

		screen.FinishAll(groupKey)
		if review := screen.settled().Review; review == nil || !review.CanConfirm || review.GroupKey != groupKey {
			t.Fatalf("the group's review is %+v", review)
		}
		// another item does not touch it
		source.changes(testLeftOpenItem("w1"), testLeftOpenItem("w2"), testLeftOpenItem("q2"))
		if review := screen.settled().Review; !review.CanConfirm {
			t.Fatal("a question took the review of other work away")
		}
		changed := testLeftOpenItem("w2")
		changed.row.Revision = "w2-2"
		source.changes(testLeftOpenItem("w1"), changed, testLeftOpenItem("q2"))
		review := screen.settled().Review
		if review.CanConfirm || review.OutcomeId != SidecarLeftOpenOutcomeChanged {
			t.Fatalf("the review of work that changed is %+v", review)
		}
		source.take()
		screen.Confirm(review.Version)
		if screen.settled(); source.take() != "" {
			t.Fatal("work that changed was finished")
		}
		screen.RetryReview()
		if review = screen.settled().Review; !review.CanConfirm {
			t.Fatalf("read again it is %+v", review)
		}

		// Back leaves the review, then the item
		screen.OpenItem("w1")
		screen.Drop("w1", "w1-1")
		screen.Back()
		if snapshot := screen.settled(); snapshot.Review != nil || snapshot.Item == nil {
			t.Fatal("Back did not leave the review alone")
		}
		source.changes(changed)
		if snapshot := screen.settled(); snapshot.Item != nil || !snapshot.Gone {
			t.Fatal("an item that went is still open")
		}

		screen.FinishAll("")
		screen.settled()
		screen.member.leave()
		if snapshot := screen.GetSnapshot(); snapshot.Read.State != SidecarReadNotAllowed || snapshot.Review != nil || snapshot.OpenCount != 0 || snapshot.Rows.Len() != 0 {
			t.Fatalf("another member sees %+v", *snapshot)
		}
	})
}

// A link of another screen opens the very item it names, after a read, and nothing else.
func TestSidecarLeftOpenLinks(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestLeftOpenSource(testLeftOpenItem("w1"), testLeftOpenItem("p1"))
		screen := openTestLeftOpen(t, ownerCtx, source)
		screen.settled()
		for _, test := range []struct {
			open func()
			key  string
		}{
			{func() { screen.OpenProblem("program", "p1") }, "p1"},
			{func() { screen.OpenProblem("another", "p1") }, ""},
			{func() { screen.OpenProblem("program", "w1") }, ""},
			{func() { screen.OpenWork("run", "agent", "w1") }, "w1"},
			{func() { screen.OpenWork("run", "another", "w1") }, ""},
			{func() { screen.OpenWork("run", "agent", "p1") }, ""},
		} {
			source.take()
			test.open()
			snapshot := screen.settled()
			key := ""
			if snapshot.Item != nil {
				key = snapshot.Item.Row.Key
			}
			if key != test.key || snapshot.Gone != (test.key == "") || snapshot.Opening || source.take() != "read" {
				t.Fatalf("a link to %q opened %q", test.key, key)
			}
			screen.Back()
		}
	})
}

// A question is answered with what the person chose or wrote, shown whole before it is sent.
func TestSidecarLeftOpenAnswers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestLeftOpenSource(testLeftOpenItem("q1"))
		var chosen *sidecarLeftOpenChoice
		source.previewOf = func(choice *sidecarLeftOpenChoice) (*sidecarLeftOpenPreview, error) {
			chosen = choice
			if choice.answers != nil {
				return testLeftOpenPreview("answered", 0), nil
			}
			return &sidecarLeftOpenPreview{needId: SidecarLeftOpenNeedAnswers, blockedId: "answer", question: &sidecarRunQuestionAsked{
				attended: true,
				parts: []sidecarRunQuestionPart{
					{question: "Which?", options: []sidecarRunQuestionOption{{label: "A"}, {label: "B"}}, recommended: -1},
					{question: "How?", options: []sidecarRunQuestionOption{{label: "C"}, {label: "D"}}, recommended: 0, multiple: true},
				},
			}}, nil
		}
		screen := openTestLeftOpen(t, ownerCtx, source)
		screen.settled()
		screen.Finish("q1", "q1-1")
		review := screen.settled().Review
		if review.CanConfirm || review.CanReviewAnswer || review.Question == nil || review.Question.Parts.Len() != 2 {
			t.Fatalf("a question with no answer is %+v", review)
		}
		screen.Choose(0, 1, true)
		screen.ReviewAnswer(review.Version)
		screen.SetOther(1, true, "Both ways")
		review = screen.settled().Review
		if !review.CanReviewAnswer || chosen.answers != nil {
			t.Fatalf("a part of an answer was shown, or a whole one cannot be: %+v", review)
		}
		screen.ReviewAnswer(review.Version)
		review = screen.settled().Review
		if !review.CanConfirm || len(chosen.answers) != 2 || chosen.answers[0].choices[0] != 1 || chosen.answers[1].other != "Both ways" {
			t.Fatalf("the answer is %+v, of %+v", review, chosen)
		}
	})
}

// A review that is limited to a part shows all of it before it can be confirmed.
func TestSidecarLeftOpenReviewSearch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestLeftOpenSource(testLeftOpenItem("w1"))
		source.previewOf = func(choice *sidecarLeftOpenChoice) (*sidecarLeftOpenPreview, error) {
			return testLeftOpenPreview("many", 5000), nil
		}
		screen := openTestLeftOpen(t, ownerCtx, source)
		screen.settled()
		screen.Finish("w1", "w1-1")
		review := screen.settled().Review
		if !review.CanSearch || review.RowCount != 5001 || review.CommitFileCount != 5000 || 200 < review.List.Count || !review.List.HasOlder || !review.CanConfirm {
			t.Fatalf("a large review is %+v", review)
		}
		screen.SearchReview("", "FILE-499")
		limited := screen.settled().Review
		if limited.CanConfirm || limited.List.Count != 11 || limited.RowCount != 5001 {
			t.Fatalf("a part of it is %d rows, and can be confirmed: %t", limited.List.Count, limited.CanConfirm)
		}
		screen.Confirm(limited.Version)
		screen.SearchReview("", "")
		if review = screen.settled().Review; !review.CanConfirm {
			t.Fatal("all of it cannot be confirmed")
		}
		if calls := source.take(); calls != "read, preview finish w1" {
			t.Fatalf("a search asked the source again: %q", calls)
		}

		// one that got short meanwhile keeps what clears the search
		screen.SearchReview("", "FILE-499")
		source.set(func(source *testLeftOpenSource) {
			source.previewOf = func(choice *sidecarLeftOpenChoice) (*sidecarLeftOpenPreview, error) {
				return testLeftOpenPreview("few", 3), nil
			}
		})
		screen.RetryReview()
		if limited = screen.settled().Review; limited.RowCount != 4 || limited.List.Count != 0 || !limited.CanSearch || limited.CanConfirm {
			t.Fatalf("a short review that is limited is %+v", limited)
		}
		screen.SearchReview("", "")
		if review = screen.settled().Review; review.List.Count != 4 || review.CanSearch || !review.CanConfirm {
			t.Fatalf("all of a short review is %+v", review)
		}
	})
}

// A list that gets short while it is limited keeps what clears the search.
func TestSidecarLeftOpenShortListKeepsItsSearch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		items := []*sidecarLeftOpenItem{}
		for i := range defaultSidecarLeftOpenSettings().SearchRowCount {
			item := testLeftOpenItem("w1")
			item.row.Key = fmt.Sprintf("w%05d", i)
			item.row.Branch = fmt.Sprintf("branch-%05d", i)
			items = append(items, item)
		}
		source := newTestLeftOpenSource(items...)
		screen := openTestLeftOpen(t, ownerCtx, source)
		screen.settled()
		screen.Search("", "branch-00000")
		if snapshot := screen.settled(); !snapshot.CanSearch || screen.keys() != "w00000" {
			t.Fatalf("the search found %q", screen.keys())
		}
		source.changes(items[1:]...)
		if snapshot := screen.settled(); !snapshot.CanSearch || !snapshot.NoMatch {
			t.Fatalf("with one less it can be searched %t, no match %t", snapshot.CanSearch, snapshot.NoMatch)
		}
		screen.Search(items[1].row.GroupKey, "")
		if snapshot := screen.settled(); !snapshot.CanSearch {
			t.Fatal("a group has nothing that shows the others again")
		}
		screen.Search("", "")
		if snapshot := screen.settled(); snapshot.CanSearch || len(screen.rows.rows) != len(items)-1 {
			t.Fatalf("all of it is %d rows, searched %t", len(screen.rows.rows), snapshot.CanSearch)
		}
	})
}

// A long list is windowed, and its search looks at every item, not at the window.
func TestSidecarLeftOpenLargeListIsWindowed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		items := []*sidecarLeftOpenItem{testLeftOpenItem("q1")}
		for i := range 3000 {
			item := testLeftOpenItem("w1")
			item.row.Key = fmt.Sprintf("w%05d", i)
			item.row.openedMillis = int64(i)
			item.row.Branch = fmt.Sprintf("branch-%05d", i)
			items = append(items, item)
		}
		source := newTestLeftOpenSource(items...)
		screen := openTestLeftOpen(t, ownerCtx, source)
		snapshot := screen.settled()
		if len(screen.rows.rows) != defaultSidecarListSettings().PageRowCount || snapshot.WorkCount != 3000 || !snapshot.CanSearch || screen.rows.rows[0].Key != "q1" {
			t.Fatalf("it holds %d rows of %d", len(screen.rows.rows), snapshot.WorkCount)
		}
		screen.Search("", "Branch-02999")
		if snapshot = screen.settled(); screen.keys() != "w02999" || snapshot.FinishCount != 0 {
			t.Fatalf("the search found %q, and offers to finish %d", screen.keys(), snapshot.FinishCount)
		}
		for _, group := range snapshot.Groups.getAll() {
			if group.FinishCount != 0 || group.Kind == SidecarLeftOpenRepository && (group.MatchCount != 1 || group.RowCount != 3000) {
				t.Fatalf("a group of the search is %+v", *group)
			}
		}
		screen.Search(testLeftOpenItem("q1").row.GroupKey, "")
		if screen.settled(); screen.keys() != "q1" {
			t.Fatalf("the group shows %q", screen.keys())
		}
		if calls := source.take(); calls != "read" {
			t.Fatalf("a search asked the source again: %q", calls)
		}
		screen.Search("", "")
		for range 100 {
			screen.LoadOlder()
			sidecarViewSettle()
		}
		if screen.settled(); defaultSidecarListSettings().RowLimit < len(screen.rows.rows) || screen.rows.rows[len(screen.rows.rows)-1].Key != "w02999" {
			t.Fatalf("at the end it holds %d rows", len(screen.rows.rows))
		}
	})
}

// One item that changes among thousands crosses alone, a read that finds nothing new wakes no app, and what is typed in
// a hurry is a few looks.
func TestSidecarLeftOpenOneChangeCrossesAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		itemsAt := func(revision int) []*sidecarLeftOpenItem {
			items := []*sidecarLeftOpenItem{}
			for i := range 3000 {
				item := testLeftOpenItem("w1")
				item.row.Key = fmt.Sprintf("w%05d", i)
				item.row.openedMillis = int64(i)
				if i == 7 {
					item.row.Revision = fmt.Sprintf("w7-%d", revision)
					item.row.Title = fmt.Sprintf("Take %d", revision)
				}
				items = append(items, item)
			}
			return items
		}
		source := newTestLeftOpenSource(itemsAt(0)...)
		screen := openTestLeftOpen(t, ownerCtx, source)
		screen.settled()
		if byteCount := len(sidecarTestJson(t, screen.GetSnapshotSince(0))); 64*1024 < byteCount {
			t.Errorf("the first page is %d bytes", byteCount)
		}
		// a read again takes in a page more, until the window is full
		for len(screen.rows.rows) < defaultSidecarListSettings().RowLimit {
			rowCount := len(screen.rows.rows)
			source.changes(itemsAt(0)...)
			if screen.settled(); len(screen.rows.rows) == rowCount {
				t.Fatalf("the window stays at %d rows", rowCount)
			}
		}
		for revision := range 10 {
			added := screen.rows.addedRowCount
			source.changes(itemsAt(1 + revision)...)
			screen.settled()
			if count := screen.rows.addedRowCount - added; count != 1 || screen.rows.rows[7].Title != fmt.Sprintf("Take %d", 1+revision) {
				t.Fatalf("one change sent %d rows, and the row reads %q", count, screen.rows.rows[7].Title)
			}
			if _, byteCount := screen.app.lastSnapshot(); 4*1024 < byteCount {
				t.Errorf("one change sent %d bytes", byteCount)
			}
		}
		calls := screen.app.calls()
		source.changes(itemsAt(10)...)
		if screen.settled(); screen.app.calls() != calls {
			t.Errorf("a read that found nothing new told the app")
		}
		// each read is of the whole, so a thousand changes at once are a few reads
		source.take()
		watcher := func() {}
		source.set(func(source *testLeftOpenSource) { watcher = source.watcher })
		for range 1000 {
			watcher()
		}
		screen.settled()
		if count := strings.Count(source.take(), "read"); count < 1 || 4 < count {
			t.Errorf("a thousand changes were read %d times", count)
		}
		calls = screen.app.calls()
		for i := range 1000 {
			screen.Search("", fmt.Sprintf("take %d", i))
		}
		screen.settled()
		if n := screen.app.calls() - calls; 8 < n {
			t.Errorf("typing told the app %d times", n)
		}
	})
}
