//go:build !ios_extension && (!js || sidecar_page)

package sdk

// Pending approvals over items that stand in, ported from Android's
// PendingApprovalsTest and PendingApprovalInventoryTest, with the decisions it
// did not have.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type testApprovalsSource struct {
	stateLock sync.Mutex
	changed   func()
	cards     []*sidecarApprovalCard
	err       error
	readCount int
	delay     time.Duration
	answer    sidecarApprovalAnswer
	answerErr error
	decided   []string
	selected  [][]int64
	proofs    []any
	// what the person's own sessions answered teammates
	answers    []*SidecarTeamAgentWaitingAnswer
	answersErr error
}

func (self *testApprovalsSource) waitingAnswers(ctx context.Context) (answers []*SidecarTeamAgentWaitingAnswer, err error) {
	self.set(func() { answers, err = self.answers, self.answersErr })
	return
}

func (self *testApprovalsSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testApprovalsSource) say(change func()) {
	self.set(change)
	self.changed()
}

func (self *testApprovalsSource) follow(ctx context.Context, changed func()) {
	self.set(func() { self.changed = changed })
}

func (self *testApprovalsSource) pending(ctx context.Context) (cards []*sidecarApprovalCard, err error) {
	self.set(func() {
		self.readCount += 1
		// a new value each time, as a read gives
		for _, card := range self.cards {
			read := *card
			cards = append(cards, &read)
		}
		err = self.err
	})
	return
}

func (self *testApprovalsSource) decide(ctx context.Context, card *sidecarApprovalCard, decision string, eventIndexes []int64) (answer sidecarApprovalAnswer, err error) {
	if err := sidecarViewWait(ctx, self.delay); err != nil {
		return sidecarApprovalAnswer{}, err
	}
	self.set(func() {
		self.decided = append(self.decided, card.row.Key+" "+decision)
		self.selected = append(self.selected, eventIndexes)
		self.proofs = append(self.proofs, card.proof)
		answer, err = self.answer, self.answerErr
		if answer.outcomeId == SidecarApprovalsOutcomeDone && err == nil {
			cards := []*sidecarApprovalCard{}
			for _, held := range self.cards {
				if held.row.Key != card.row.Key {
					cards = append(cards, held)
				}
			}
			self.cards = cards
		}
	})
	return
}

func testApprovalCard(key string, rank int, atMillis int64, eventCount int) *sidecarApprovalCard {
	card := &sidecarApprovalCard{
		row: SidecarApprovalRow{Key: key, KindId: "request", ActionId: "mail_send", AtMillis: atMillis, EventCount: int64(eventCount), CanDecide: true, rank: rank},
		detail: SidecarApprovalDetail{
			Key: key, KindId: "request", ActionId: "mail_send", AtMillis: atMillis, Text: "send " + key,
			Fields: NewSidecarApprovalFieldList(), Flags: NewStringList(), Events: NewSidecarApprovalEventList(), Workers: NewSidecarApprovalWorkerList(),
			CanApprove: true, CanDeny: true,
		},
		proof: "proof of " + key,
	}
	for i := range eventCount {
		index := int64(i)
		card.eventIndexes = append(card.eventIndexes, index)
		card.detail.Events.Add(&SidecarApprovalEvent{Index: index, OperationId: "add", Title: fmt.Sprintf("event %d", i), Fields: NewSidecarApprovalFieldList(), Flags: NewStringList()})
	}
	return card
}

type testApprovals struct {
	*SidecarApprovalsViewController
	source *testApprovalsSource
	member *testShownMember
	app    *sidecarTestApp[SidecarApprovalsSnapshot]
	holder sidecarTestHolder[SidecarApprovalRow]
}

func (self *testApprovals) ApprovalsViewChanged() {
	self.app.changed()
}

func (self *testApprovals) settled() *SidecarApprovalsSnapshot {
	sidecarViewSettle()
	return self.app.read()
}

func (self *testApprovals) keys() []string {
	self.settled()
	keys := []string{}
	for _, row := range self.holder.rows {
		keys = append(keys, row.Key)
	}
	return keys
}

func testApprovalsShown(t *testing.T, cards []*sidecarApprovalCard, test func(t *testing.T, page *testApprovals)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testApprovals{
			source: &testApprovalsSource{cards: cards, answer: sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeDone}, delay: time.Second},
			member: &testShownMember{},
		}
		page.SidecarApprovalsViewController = newSidecarApprovalsViewController(ownerCtx, page.member, page.source, defaultSidecarViewSettings(), defaultSidecarListSettings())
		page.app = &sidecarTestApp[SidecarApprovalsSnapshot]{
			t:         t,
			since:     page.GetSnapshotSince,
			versionOf: func(snapshot *SidecarApprovalsSnapshot) int64 { return snapshot.Version },
			apply: func(snapshot *SidecarApprovalsSnapshot) {
				page.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
			},
		}
		page.AddListener(page)
		page.Start()
		page.settled()
		test(t, page)
		page.app.checkGiven()
	})
}

func TestSidecarApprovalsViewOrder(t *testing.T) {
	testApprovalsShown(t, []*sidecarApprovalCard{
		testApprovalCard("access", 2, 90, 0),
		testApprovalCard("request-1", 1, 10, 0), testApprovalCard("request-2", 1, 20, 0),
		testApprovalCard("device", 0, 5, 0),
	}, func(t *testing.T, page *testApprovals) {
		// who may enter first, then what an agent asks, the newest of each first
		connect.AssertEqual(t, page.keys(), []string{"device", "request-2", "request-1", "access"})
		connect.AssertEqual(t, page.settled().Read.State, SidecarReadContent)
	})
}

// What a session answered a teammate stands beside the requests, decided on its own page alone, and a read of it that fails
// takes neither it nor them from the page.
func TestSidecarApprovalsViewHasTheAnswersThatWait(t *testing.T) {
	testApprovalsShown(t, []*sidecarApprovalCard{testApprovalCard("a", 1, 2, 0)}, func(t *testing.T, page *testApprovals) {
		connect.AssertEqual(t, page.settled().Answers.Len(), 0)
		page.source.say(func() {
			page.source.answers = []*SidecarTeamAgentWaitingAnswer{{Id: "1.d", AgentName: "build", PersonName: "Ana", Text: "Done", CanSend: true}}
		})
		answers := page.settled().Answers
		if answers.Len() != 1 || answers.Get(0).AgentName != "build" || answers.Get(0).CanSend {
			t.Fatalf("the answers: %+v", answers.getAll())
		}
		page.source.say(func() { page.source.answers, page.source.answersErr = nil, errors.New("no answer") })
		connect.AssertEqual(t, page.settled().Answers.Len(), 1)
		connect.AssertEqual(t, page.keys(), []string{"a"})
		page.source.say(func() { page.source.answersErr, page.source.cards = nil, nil })
		connect.AssertEqual(t, page.settled().Answers.Len(), 0)
		connect.AssertEqual(t, page.settled().Read.State, SidecarReadEmpty)
	})
}

// A queue that could not be read is never an empty one.
func TestSidecarApprovalsViewAFailedReadIsNotEmpty(t *testing.T) {
	testApprovalsShown(t, nil, func(t *testing.T, page *testApprovals) {
		connect.AssertEqual(t, page.settled().Read.State, SidecarReadEmpty)
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testApprovalsSource{err: errors.New("no answer")}
		vc := newSidecarApprovalsViewController(ownerCtx, nil, source, defaultSidecarViewSettings(), defaultSidecarListSettings())
		vc.Start()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Read.State, SidecarReadFailed)
		connect.AssertEqual(t, vc.GetSnapshot().Read.CanRetry, true)
	})
}

func TestSidecarApprovalsViewDecides(t *testing.T) {
	cards := []*sidecarApprovalCard{testApprovalCard("a", 1, 2, 0), testApprovalCard("b", 1, 1, 0)}
	testApprovalsShown(t, cards, func(t *testing.T, page *testApprovals) {
		// nothing is decided from the list
		page.Decide(0, "approve")
		page.Open("a")
		detail := page.settled().Detail
		connect.AssertEqual(t, detail.Text, "send a")
		// a decision the item does not offer, or on another version of it
		page.Decide(detail.Version, "revoke")
		page.Decide(detail.Version+1, "approve")
		page.settled()
		connect.AssertEqual(t, len(page.source.decided), 0)

		// two touches decide once, and what the app does to its copy decides nothing
		held := page.GetSnapshot().Detail
		held.Text = "send something else"
		held.CanRevoke = true
		page.Decide(detail.Version, "approve")
		page.Decide(detail.Version, "deny")
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().DecidingId, "approve")
		snapshot := page.settled()
		connect.AssertEqual(t, page.source.decided, []string{"a approve"})
		connect.AssertEqual(t, page.source.proofs, []any{"proof of a"})
		connect.AssertEqual(t, snapshot.OutcomeId, SidecarApprovalsOutcomeDone)
		connect.AssertEqual(t, snapshot.Detail == nil, true)
		connect.AssertEqual(t, page.keys(), []string{"b"})
		page.DismissOutcome()
		connect.AssertEqual(t, page.settled().OutcomeId, SidecarApprovalsOutcomeNone)
	})
}

// A notice's tap opens its approval as soon as it is read, over whatever was open, and decides nothing. One that waits no
// more leaves the list.
func TestSidecarApprovalsViewOpensTheApprovalOfANotice(t *testing.T) {
	a, b := testApprovalCard("a", 1, 2, 0), testApprovalCard("b", 1, 1, 0)
	a.detail.ApprovalId, b.detail.ApprovalId = "id-a", "id-b"
	testApprovalsShown(t, []*sidecarApprovalCard{a}, func(t *testing.T, page *testApprovals) {
		page.OpenApproval("id-a")
		detail := page.settled().Detail
		connect.AssertEqual(t, detail.Key, "a")
		// the same notice again changes nothing of what the person reads
		page.OpenApproval("id-a")
		connect.AssertEqual(t, page.settled().Detail.Version, detail.Version)

		// not read yet: nothing else stands open meanwhile
		page.OpenApproval("id-b")
		connect.AssertEqual(t, page.settled().Detail == nil, true)
		page.source.say(func() { page.source.cards = []*sidecarApprovalCard{a, b} })
		connect.AssertEqual(t, page.settled().Detail.Key, "b")
		page.CloseDetail()
		connect.AssertEqual(t, page.settled().Detail == nil, true)

		// the person went on by hand before it came
		for _, leave := range []func(){func() { page.Open("a") }, page.CloseDetail} {
			page.source.say(func() { page.source.cards = []*sidecarApprovalCard{a} })
			page.settled()
			page.OpenApproval("id-b")
			leave()
			want := page.settled().Detail
			page.source.say(func() { page.source.cards = []*sidecarApprovalCard{a, b} })
			got := page.settled().Detail
			connect.AssertEqual(t, got == nil, want == nil)
			connect.AssertEqual(t, got == nil || got.Key == "a", true)
		}
		connect.AssertEqual(t, len(page.source.decided), 0)
	})
}

// A notice may spell an approval's id with dashes or without: it is one approval, decided once.
func TestSidecarApprovalsViewAnApprovalIsOneInEitherSpelling(t *testing.T) {
	const dashed, digits = "0a9f1c22-3b4d-4e5f-8a6b-7c8d9e0f1a2b", "0a9f1c223b4d4e5f8a6b7c8d9e0f1a2b"
	a, b := testApprovalCard("a", 1, 2, 0), testApprovalCard("b", 1, 1, 0)
	a.detail.ApprovalId, b.detail.ApprovalId = dashed, "1b9f1c22-3b4d-4e5f-8a6b-7c8d9e0f1a2b"
	testApprovalsShown(t, []*sidecarApprovalCard{a, b}, func(t *testing.T, page *testApprovals) {
		page.OpenApproval(digits)
		detail := page.settled().Detail
		connect.AssertEqual(t, detail.Key, "a")
		page.OpenApproval(dashed)
		connect.AssertEqual(t, page.settled().Detail.Version, detail.Version)
		page.Decide(detail.Version, "approve")
		page.settled()
		page.DismissOutcome()
		// it is decided, under either spelling
		for _, spelling := range []string{digits, dashed} {
			page.OpenApproval(spelling)
			connect.AssertEqual(t, page.settled().Detail == nil, true)
		}
		connect.AssertEqual(t, page.source.decided, []string{"a approve"})
	})
}

// The hours chosen for one request's access are never another's, whether a touch or a notice opens the next.
func TestSidecarApprovalsViewTheNextRequestStartsWithNoHoursChosen(t *testing.T) {
	for _, open := range []func(page *testApprovals){
		func(page *testApprovals) { page.Open("b") },
		func(page *testApprovals) { page.OpenApproval("id-b") },
	} {
		cards := []*sidecarApprovalCard{}
		for _, key := range []string{"a", "b"} {
			card := testApprovalCard(key, 1, 1, 0)
			card.detail.ApprovalId = "id-" + key
			card.detail.Access = &SidecarApprovalAccess{}
			cards = append(cards, card)
		}
		testApprovalsShown(t, cards, func(t *testing.T, page *testApprovals) {
			page.Open("a")
			page.SetAccessHours(page.settled().Detail.Version, 1)
			connect.AssertEqual(t, page.settled().Detail.Access.Hours, int64(1))
			open(page)
			detail := page.settled().Detail
			connect.AssertEqual(t, detail.Key, "b")
			connect.AssertEqual(t, detail.Access.Hours, int64(0))
		})
	}
}

// An item that changed or left while it was read closes, and is not decided.
func TestSidecarApprovalsViewAnItemThatChangedCloses(t *testing.T) {
	testApprovalsShown(t, []*sidecarApprovalCard{testApprovalCard("a", 1, 1, 0)}, func(t *testing.T, page *testApprovals) {
		page.Open("a")
		version := page.settled().Detail.Version
		// read again and the same: it stays
		page.source.say(func() {})
		connect.AssertEqual(t, page.settled().Detail.Version, version)

		page.source.say(func() {
			changed := testApprovalCard("a", 1, 1, 0)
			changed.detail.Text = "send something else"
			page.source.cards = []*sidecarApprovalCard{changed}
		})
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Detail == nil, true)
		connect.AssertEqual(t, snapshot.ClosedId, SidecarApprovalsClosedChanged)
		page.Decide(version, "approve")
		page.settled()
		connect.AssertEqual(t, len(page.source.decided), 0)

		page.Open("a")
		connect.AssertEqual(t, page.settled().ClosedId, SidecarApprovalsClosedNone)
		page.source.say(func() { page.source.cards = nil })
		connect.AssertEqual(t, page.settled().ClosedId, SidecarApprovalsClosedChanged)
		page.Open("a")
		connect.AssertEqual(t, page.settled().Detail == nil, true)
	})
}

// The run that asked ends while the person reads: the item stays open and says so, its row too, and a tap on what was
// shown before decides nothing.
func TestSidecarApprovalsViewARequestNobodyWaitsForStaysOpen(t *testing.T) {
	testApprovalsShown(t, []*sidecarApprovalCard{testApprovalCard("a", 1, 1, 0)}, func(t *testing.T, page *testApprovals) {
		page.Open("a")
		shown := page.settled().Detail
		connect.AssertEqual(t, shown.Retired, false)
		page.source.say(func() {
			retired := testApprovalCard("a", 1, 1, 0)
			retired.detail.Retired, retired.row.Retired = true, true
			page.source.cards = []*sidecarApprovalCard{retired}
			page.source.answer = sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeEnded}
		})
		snapshot := page.settled()
		if snapshot.Detail == nil {
			t.Fatal("the item closed")
		}
		connect.AssertEqual(t, snapshot.Detail.Retired, true)
		connect.AssertEqual(t, page.holder.rows[0].Retired, true)
		page.Decide(shown.Version, "approve")
		page.settled()
		connect.AssertEqual(t, len(page.source.decided), 0)
		page.Decide(snapshot.Detail.Version, "approve")
		connect.AssertEqual(t, page.settled().OutcomeId, SidecarApprovalsOutcomeEnded)
		connect.AssertEqual(t, page.keys(), []string{"a"})
	})
}

// card of a request that a disclosure opens, as a device shows it without the disclosure's line, or with it.
func testApprovalDisclosed(card *sidecarApprovalCard, disclosed bool) *sidecarApprovalCard {
	card.requestSha256 = "the request " + card.detail.Key
	card.detail.Reasons = NewSidecarApprovalNoteList()
	card.detail.CanApprove = disclosed
	if !disclosed {
		card.detail.Reasons.Add(&SidecarApprovalNote{Id: SidecarApprovalNoteDisclosureMissing, Text: "no disclosure yet"})
		card.detail.Text += ", no disclosure yet"
	}
	return card
}

// A request that only lacked a disclosure's line stays open as the line comes, and then takes an approval. A tap on what was
// shown before decides nothing. Another request under the same key closes it, as any item that changed.
func TestSidecarApprovalsViewADisclosureThatComesOpensTheRequest(t *testing.T) {
	card := func(disclosed bool) *sidecarApprovalCard {
		return testApprovalDisclosed(testApprovalCard("a", 1, 1, 0), disclosed)
	}
	testApprovalsShown(t, []*sidecarApprovalCard{card(false)}, func(t *testing.T, page *testApprovals) {
		page.Open("a")
		waiting := page.settled().Detail
		connect.AssertEqual(t, []bool{waiting.CanApprove, waiting.CanDeny}, []bool{false, true})
		page.Decide(waiting.Version, "approve")
		page.settled()
		connect.AssertEqual(t, len(page.source.decided), 0)

		page.source.say(func() { page.source.cards = []*sidecarApprovalCard{card(true)} })
		snapshot := page.settled()
		if snapshot.Detail == nil || snapshot.ClosedId != SidecarApprovalsClosedNone {
			t.Fatalf("the item closed: %+v", snapshot)
		}
		connect.AssertEqual(t, []bool{snapshot.Detail.CanApprove, snapshot.Detail.Version != waiting.Version}, []bool{true, true})
		page.Decide(waiting.Version, "approve")
		page.settled()
		connect.AssertEqual(t, len(page.source.decided), 0)
		page.Decide(snapshot.Detail.Version, "approve")
		connect.AssertEqual(t, page.settled().OutcomeId, SidecarApprovalsOutcomeDone)
		connect.AssertEqual(t, page.source.decided, []string{"a approve"})
	})
	testApprovalsShown(t, []*sidecarApprovalCard{card(false)}, func(t *testing.T, page *testApprovals) {
		page.Open("a")
		page.settled()
		page.source.say(func() {
			other := card(true)
			other.requestSha256 = "another request"
			page.source.cards = []*sidecarApprovalCard{other}
		})
		snapshot := page.settled()
		if snapshot.Detail != nil {
			t.Fatal("another request took the open one's place")
		}
		connect.AssertEqual(t, snapshot.ClosedId, SidecarApprovalsClosedChanged)
	})
}

// The files of a message to support, the second one a picture that the app drew or didn't.
func testApprovalFiles(drawn bool) *SidecarApprovalFiles {
	files := sidecarApprovalFilesOf(&sidecar.SupportFileCards{Files: []*sidecar.SupportFileCard{
		{Index: 0, Name: "notes.txt", Type: sidecar.ApprovalFileText, Bytes: 6, Sha256: "a", InText: true},
		{Index: 1, Name: "screen.png", Type: sidecar.ApprovalFilePng, Bytes: 3, Sha256: "b"},
	}})
	files.Files.Get(1).Shown = drawn
	return files
}

// Approve stays off until the person has seen every file of the message, and Deny doesn't wait. The item stays open as a
// file is seen, and a tap on what was shown before decides nothing.
func TestSidecarApprovalsViewWaitsForEachFileToBeSeen(t *testing.T) {
	message := func(drawn bool) []*sidecarApprovalCard {
		card := testApprovalCard("a", 1, 1, 0)
		card.detail.Files = testApprovalFiles(drawn)
		return []*sidecarApprovalCard{card}
	}
	testApprovalsShown(t, message(false), func(t *testing.T, page *testApprovals) {
		page.Open("a")
		waiting := page.settled().Detail
		connect.AssertEqual(t, []bool{waiting.OffersApprove, waiting.CanApprove, waiting.CanDeny}, []bool{true, false, true})
		page.Decide(waiting.Version, "approve")
		page.settled()
		connect.AssertEqual(t, len(page.source.decided), 0)

		page.source.say(func() { page.source.cards = message(true) })
		snapshot := page.settled()
		if snapshot.Detail == nil || snapshot.ClosedId != SidecarApprovalsClosedNone {
			t.Fatalf("the item closed: %+v", snapshot)
		}
		connect.AssertEqual(t, []bool{snapshot.Detail.CanApprove, snapshot.Detail.Files.Files.Get(1).Shown}, []bool{true, true})
		page.Decide(waiting.Version, "approve")
		page.settled()
		connect.AssertEqual(t, len(page.source.decided), 0)
		page.Decide(snapshot.Detail.Version, "approve")
		connect.AssertEqual(t, page.settled().OutcomeId, SidecarApprovalsOutcomeDone)
		connect.AssertEqual(t, page.source.decided, []string{"a approve"})
	})
}

// An answer that has not gone out keeps its request in the list: the page says so, and it takes no other. One that was open
// as this device's person answered it elsewhere stays open and says the same.
func TestSidecarApprovalsViewAnUnsentAnswerStays(t *testing.T) {
	testApprovalsShown(t, []*sidecarApprovalCard{testApprovalCard("a", 1, 1, 0)}, func(t *testing.T, page *testApprovals) {
		page.Open("a")
		before := page.settled()
		page.source.say(func() {
			card := testApprovalCard("a", 1, 1, 0)
			card.detail.showUnsent(true)
			card.row.AnswerUnsent, card.row.CanDecide = true, false
			page.source.cards = []*sidecarApprovalCard{card}
		})
		now := page.settled()
		if now.Detail == nil || now.Detail.Version == before.Detail.Version || !now.Detail.AnswerUnsent || now.Detail.CanApprove || now.Detail.CanDeny ||
			now.OutcomeId != SidecarApprovalsOutcomeUnsent {
			t.Fatalf("it is %+v", *now)
		}
		page.Decide(now.Detail.Version, sidecarApprovalDeny)
		page.settled()
		connect.AssertEqual(t, len(page.source.decided), 0)
		connect.AssertEqual(t, page.keys(), []string{"a"})
		if row := page.holder.rows[0]; !row.AnswerUnsent || row.CanDecide {
			t.Fatalf("its row is %+v", *row)
		}
		page.CloseDetail()
		connect.AssertEqual(t, page.settled().OutcomeId, SidecarApprovalsOutcomeNone)
	})
}

func TestSidecarApprovalsViewOutcomes(t *testing.T) {
	for _, test := range []struct {
		answer    sidecarApprovalAnswer
		err       error
		outcomeId string
		stays     bool
	}{
		{answer: sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeCosign}, outcomeId: SidecarApprovalsOutcomeCosign},
		{answer: sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeChanged}, outcomeId: SidecarApprovalsOutcomeChanged},
		// the person can try again
		{answer: sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomePresence}, outcomeId: SidecarApprovalsOutcomePresence, stays: true},
		{answer: sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeNotHere}, outcomeId: SidecarApprovalsOutcomeNotHere, stays: true},
		// nobody waits for it, and it can still be denied
		{answer: sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeEnded}, outcomeId: SidecarApprovalsOutcomeEnded, stays: true},
		{answer: sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeRefused, support: "why"}, outcomeId: SidecarApprovalsOutcomeRefused, stays: true},
		// a lost answer is not asked again
		{err: errors.New("the answer was lost"), outcomeId: SidecarApprovalsOutcomeUnknown},
	} {
		t.Run(test.outcomeId, func(t *testing.T) {
			testApprovalsShown(t, []*sidecarApprovalCard{testApprovalCard("a", 1, 1, 0)}, func(t *testing.T, page *testApprovals) {
				page.source.set(func() { page.source.answer, page.source.answerErr = test.answer, test.err })
				page.Open("a")
				page.Decide(page.settled().Detail.Version, "deny")
				snapshot := page.settled()
				connect.AssertEqual(t, snapshot.OutcomeId, test.outcomeId)
				connect.AssertEqual(t, snapshot.OutcomeText, "")
				connect.AssertEqual(t, snapshot.OutcomeSupportText, test.answer.support)
				connect.AssertEqual(t, snapshot.Detail != nil, test.stays)
				connect.AssertEqual(t, snapshot.DecidingId, "")
				connect.AssertEqual(t, len(page.source.decided), 1)
			})
		})
	}
}

// The events the person left on are the ones that go, by their own indexes.
func TestSidecarApprovalsViewCalendarEvents(t *testing.T) {
	testApprovalsShown(t, []*sidecarApprovalCard{testApprovalCard("a", 1, 1, 3), testApprovalCard("b", 1, 2, 2)}, func(t *testing.T, page *testApprovals) {
		page.Open("a")
		detail := page.settled().Detail
		connect.AssertEqual(t, detail.OnCount, int64(3))
		page.SetEventOn(1, false)
		page.SetEventOn(9, false)
		next := page.settled().Detail
		connect.AssertEqual(t, next.OnCount, int64(2))
		connect.AssertEqual(t, next.Events.Get(1).On, false)
		connect.AssertEqual(t, next.Version > detail.Version, true)
		// the switches moved since that version was shown
		page.Decide(detail.Version, "approve")
		page.settled()
		connect.AssertEqual(t, len(page.source.decided), 0)

		page.SetEventOn(0, false)
		page.SetEventOn(2, false)
		detail = page.settled().Detail
		connect.AssertEqual(t, detail.CanApprove, false)
		connect.AssertEqual(t, detail.OffersApprove, true)
		connect.AssertEqual(t, detail.CanDeny, true)
		page.SetEventOn(2, true)
		page.SetEventOn(0, true)
		page.Decide(page.settled().Detail.Version, "approve")
		page.settled()
		connect.AssertEqual(t, page.source.selected[0], []int64{0, 2})

		// all of them is the whole of it
		page.Open("b")
		page.Decide(page.settled().Detail.Version, "approve")
		page.settled()
		connect.AssertEqual(t, page.source.selected[1] == nil, true)
	})
}

// A name that a waiting device gave itself may come after its number was
// compared: it is shown, and what was compared stays so. A number that changed
// closes the item.
func TestSidecarApprovalsViewShowsANameThatCameLater(t *testing.T) {
	card := testApprovalCard("a", 0, 1, 0)
	card.detail.KindId = SidecarApprovalKindAdmission
	card.detail.SafetyNumber = "12345 67890"
	testApprovalsShown(t, []*sidecarApprovalCard{card}, func(t *testing.T, page *testApprovals) {
		page.Open("a")
		page.SetCompared(page.settled().Detail.Version, true)
		compared := page.settled().Detail
		connect.AssertEqual(t, compared.Compared, true)
		connect.AssertEqual(t, compared.ClaimedDeviceName, "")

		named := *card
		named.detail.ClaimedDeviceName = "Studio Mac"
		page.source.say(func() { page.source.cards = []*sidecarApprovalCard{&named} })
		detail := page.settled().Detail
		if detail == nil {
			t.Fatal("the item closed")
		}
		connect.AssertEqual(t, detail.ClaimedDeviceName, "Studio Mac")
		connect.AssertEqual(t, detail.Compared, true)
		connect.AssertEqual(t, detail.Version, compared.Version)

		other := named
		other.detail.SafetyNumber = "67890 12345"
		page.source.say(func() { page.source.cards = []*sidecarApprovalCard{&other} })
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Detail == nil, true)
		connect.AssertEqual(t, snapshot.ClosedId, SidecarApprovalsClosedChanged)
	})
}

// A device is let in only once the person says they compared its number, and each
// opening asks again.
func TestSidecarApprovalsViewComparesFirst(t *testing.T) {
	card := testApprovalCard("a", 0, 1, 0)
	card.detail.KindId = SidecarApprovalKindAdmission
	card.detail.SafetyNumber = "12345 67890"
	testApprovalsShown(t, []*sidecarApprovalCard{card, testApprovalCard("b", 1, 1, 0)}, func(t *testing.T, page *testApprovals) {
		page.Open("a")
		detail := page.settled().Detail
		connect.AssertEqual(t, detail.AsksCompare, true)
		connect.AssertEqual(t, detail.OffersApprove, true)
		connect.AssertEqual(t, detail.CanApprove, false)
		connect.AssertEqual(t, detail.CanDeny, true)
		page.Decide(detail.Version, "approve")
		// said of another version of it
		page.SetCompared(detail.Version+1, true)
		connect.AssertEqual(t, page.settled().Detail.Compared, false)

		page.SetCompared(detail.Version, true)
		compared := page.settled().Detail
		connect.AssertEqual(t, compared.Compared, true)
		connect.AssertEqual(t, compared.CanApprove, true)
		page.CloseDetail()
		page.Open("a")
		detail = page.settled().Detail
		connect.AssertEqual(t, detail.CanApprove, false)
		connect.AssertEqual(t, len(page.source.decided), 0)

		page.SetCompared(detail.Version, true)
		page.Decide(page.settled().Detail.Version, "approve")
		page.settled()
		connect.AssertEqual(t, page.source.decided, []string{"a approve"})

		page.Open("b")
		detail = page.settled().Detail
		connect.AssertEqual(t, detail.AsksCompare, false)
		connect.AssertEqual(t, detail.CanApprove, true)
	})
}

func TestSidecarApprovalsViewDropsEverythingOnceThePersonLeft(t *testing.T) {
	testApprovalsShown(t, []*sidecarApprovalCard{testApprovalCard("a", 1, 1, 0)}, func(t *testing.T, page *testApprovals) {
		page.Open("a")
		version := page.settled().Detail.Version
		page.member.left.Store(true)
		page.Decide(version, "approve")
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.Detail == nil, true)
		connect.AssertEqual(t, len(page.holder.rows), 0)
		connect.AssertEqual(t, len(page.source.decided), 0)
	})
}

func TestSidecarSafetyNumberLines(t *testing.T) {
	number := strings.Repeat("12345", 12)
	line := "12345 12345 12345 12345"
	connect.AssertEqual(t, sidecarSafetyNumberLines(number), line+"\n"+line+"\n"+line)
	for _, digits := range []string{"", number[1:], number + "1", strings.Replace(number, "1", "x", 1)} {
		connect.AssertEqual(t, sidecarSafetyNumberLines(digits), "")
	}
}

// 1,000 items are held as a window and given as what changed.
func TestSidecarApprovalsViewPerf(t *testing.T) {
	cards := []*sidecarApprovalCard{}
	for i := range 1000 {
		cards = append(cards, testApprovalCard(fmt.Sprintf("item-%04d", i), 1, int64(i), 0))
	}
	testApprovalsShown(t, cards, func(t *testing.T, page *testApprovals) {
		connect.AssertEqual(t, len(page.holder.rows), defaultSidecarListSettings().PageRowCount)
		connect.AssertEqual(t, page.source.readCount, 1)
		testWindowGrown(func() int { return len(page.keys()) }, func() { page.source.say(func() {}) })
		firstReadCount, callCount, rowCount := page.source.readCount, page.app.calls(), page.holder.addedRowCount
		for i := range 1000 {
			page.source.say(func() {
				changed := *cards[999]
				changed.row.DeviceName = fmt.Sprintf("device %d", i)
				page.source.cards = append(append([]*sidecarApprovalCard{}, cards[:999]...), &changed)
			})
			time.Sleep(time.Millisecond)
		}
		page.settled()
		connect.AssertEqual(t, page.holder.rows[0].DeviceName, "device 999")
		readCount := page.source.readCount - firstReadCount
		callCount, rowCount = page.app.calls()-callCount, page.holder.addedRowCount-rowCount
		t.Logf("1,000 changes: %d reads, %d calls, %d rows given", readCount, callCount, rowCount)
		if 8 < readCount || 16 < callCount || 20 < rowCount {
			t.Errorf("1,000 changes were %d reads, %d calls and %d rows", readCount, callCount, rowCount)
		}
	})
}
