//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// The agents' requests as a test says them, counting what is asked. Safe for concurrent use.
type testAgentApprovalsSource struct {
	stateLock   sync.Mutex
	calls       []string
	cards       []*sidecarAgentApprovalCard
	readErr     error
	answer      sidecarApprovalAnswer
	answerErr   error
	decideDelay time.Duration
	readDelay   time.Duration
	changed     func()
	// see sidecarAgentApprovalsUnreadSource
	unread bool
}

func (self *testAgentApprovalsSource) requestsUnread() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.unread
}

func (self *testAgentApprovalsSource) set(change func(source *testAgentApprovalsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testAgentApprovalsSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testAgentApprovalsSource) follow(ctx context.Context, changed func()) {
	self.set(func(source *testAgentApprovalsSource) { source.changed = changed })
}

// Says that something changed.
func (self *testAgentApprovalsSource) tell() {
	self.stateLock.Lock()
	changed := self.changed
	self.stateLock.Unlock()
	changed()
}

func (self *testAgentApprovalsSource) pending(ctx context.Context) ([]*sidecarAgentApprovalCard, error) {
	self.stateLock.Lock()
	self.calls = append(self.calls, "read")
	// what a slow read answers is from when it began
	cards, err, delay := self.cards, self.readErr, self.readDelay
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return nil, err
		}
	}
	return cards, err
}

func (self *testAgentApprovalsSource) decide(ctx context.Context, card *sidecarAgentApprovalCard, decision string) (sidecarApprovalAnswer, error) {
	self.stateLock.Lock()
	self.calls = append(self.calls, fmt.Sprintf("%s %s %q", decision, card.key(), card.detail.Text))
	delay := self.decideDelay
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return sidecarApprovalAnswer{}, err
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.answer, self.answerErr
}

func testAgentApprovalCard(key string, agentId string, atMillis int64, text string) *sidecarAgentApprovalCard {
	return &sidecarAgentApprovalCard{
		sidecarApprovalCard: &sidecarApprovalCard{
			row: SidecarApprovalRow{Key: key, AtMillis: atMillis, CanDecide: true},
			detail: SidecarApprovalDetail{
				Key: key, KindId: SidecarApprovalKindRequest, ApprovalId: key, AtMillis: atMillis, Text: text, CanApprove: true, CanDeny: true,
				Fields: NewSidecarApprovalFieldList(), Flags: NewStringList(), Events: NewSidecarApprovalEventList(), Workers: NewSidecarApprovalWorkerList(),
			},
		},
		agentId: agentId,
		tainted: true,
	}
}

type testAgentApprovalsListener struct {
	changed func()
}

func (self *testAgentApprovalsListener) AgentApprovalsChanged() {
	self.changed()
}

type testAgentApprovalsScreen struct {
	*SidecarAgentApprovalsViewController
	t      *testing.T
	source *testAgentApprovalsSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarAgentApprovalsSnapshot]
}

func openTestAgentApprovals(t *testing.T, ownerCtx context.Context, cards ...*sidecarAgentApprovalCard) *testAgentApprovalsScreen {
	source := &testAgentApprovalsSource{cards: cards, answer: sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeDone}}
	member := &testSessionsMember{}
	settings := defaultSidecarAgentApprovalsSettings()
	settings.ShownCount = 3
	self := &testAgentApprovalsScreen{
		SidecarAgentApprovalsViewController: newSidecarAgentApprovalsViewController(ownerCtx, source, member, settings),
		t:                                   t,
		source:                              source,
		member:                              member,
	}
	self.app = &sidecarTestApp[SidecarAgentApprovalsSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarAgentApprovalsSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarAgentApprovalsSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(&testAgentApprovalsListener{changed: self.app.changed})
	self.app.read()
	self.Start()
	sidecarViewSettle()
	return self
}

// Fails unless the source was asked calls and the requests are shown, "<key>[ <deciding>][ <outcome>]" each.
func (self *testAgentApprovalsScreen) shows(calls string, approvals string) *SidecarAgentApprovalsSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	snapshot, _ := self.app.lastSnapshot()
	shown := []string{}
	for _, approval := range snapshot.Approvals.getAll() {
		shown = append(shown, strings.Join(strings.Fields(approval.Key+" "+approval.DecidingId+" "+approval.OutcomeId), " "))
	}
	if asked := self.source.take(); asked != calls {
		self.t.Fatalf("the source was asked %q, not %q", asked, calls)
	}
	if text := strings.Join(shown, ", "); text != approvals {
		self.t.Fatalf("it shows %q, not %q", text, approvals)
	}
	return snapshot
}

// Each request is shown whole with the mark of what its run read, and is decided once, as it was shown.
func TestSidecarAgentApprovalsDecideWhatWasShownOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		whole := strings.Repeat("a long line of what is sent\n", 1000) + "to everyone"
		screen := openTestAgentApprovals(t, ownerCtx, testAgentApprovalCard("a", "one", 1000, whole), testAgentApprovalCard("b", "two", 2000, "b"))
		snapshot := screen.shows("read", "b, a")
		a := snapshot.Approvals.Get(1)
		if a.Detail.Text != whole || !a.Tainted || a.AgentId != "one" || !a.Detail.CanApprove || snapshot.WaitingCount != 2 || snapshot.DecidableCount != 2 {
			t.Fatalf("it is %+v of %+v", *a, *snapshot)
		}
		screen.source.set(func(source *testAgentApprovalsSource) { source.decideDelay = time.Second })
		screen.Decide("a", a.Version+100, "approve")
		screen.Decide("a", a.Version, "revoke")
		screen.Decide("a", a.Version, "deny")
		screen.Decide("a", a.Version, "approve")
		time.Sleep(time.Second / 2)
		if a = screen.app.read().Approvals.Get(1); a.DecidingId != "deny" || a.Detail.CanApprove || a.Detail.CanDeny {
			t.Fatalf("while it is decided it is %+v", *a)
		}
		// the core still has it, which shows nothing again
		screen.shows(fmt.Sprintf("deny a %q, read", whole), "b")
		screen.source.set(func(source *testAgentApprovalsSource) { source.cards = source.cards[1:] })
		screen.source.tell()
		screen.shows("read", "b")
	})
}

// A request that changed under the finger is another one: it is not decided, and its card says so.
func TestSidecarAgentApprovalsAChangedRequestIsAnother(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAgentApprovals(t, ownerCtx, testAgentApprovalCard("a", "one", 1000, "to one person"))
		shown := screen.shows("read", "a").Approvals.Get(0)
		screen.source.set(func(source *testAgentApprovalsSource) {
			source.cards = []*sidecarAgentApprovalCard{testAgentApprovalCard("a", "one", 1000, "to everyone")}
		})
		screen.source.tell()
		screen.shows("read", "a changed")
		screen.Decide("a", shown.Version, "approve")
		now := screen.shows("", "a changed").Approvals.Get(0)
		if now.Detail.Text != "to everyone" || !now.Detail.CanApprove {
			t.Fatalf("it is %+v", *now.Detail)
		}
		// a read that says the same keeps the version, so a tap meets it
		screen.source.tell()
		screen.shows("read", "a changed")
		screen.Decide("a", now.Version, "approve")
		screen.shows(`approve a "to everyone", read`, "")
	})
}

// A request that only lacked a disclosure's line is the same one as the line comes: its card says nothing of a change, and
// takes an approval of what it shows then. A tap on what was shown before decides nothing.
func TestSidecarAgentApprovalsADisclosureThatComesOpensTheRequest(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		request := func(disclosed bool) *sidecarAgentApprovalCard {
			card := testAgentApprovalCard("a", "one", 1000, "a cloud computer")
			testApprovalDisclosed(card.sidecarApprovalCard, disclosed)
			return card
		}
		screen := openTestAgentApprovals(t, ownerCtx, request(false))
		waiting := screen.shows("read", "a").Approvals.Get(0)
		if waiting.Detail.CanApprove || !waiting.Detail.CanDeny {
			t.Fatalf("without the line it is %+v", *waiting.Detail)
		}
		screen.source.set(func(source *testAgentApprovalsSource) { source.cards = []*sidecarAgentApprovalCard{request(true)} })
		screen.source.tell()
		now := screen.shows("read", "a").Approvals.Get(0)
		if !now.Detail.CanApprove || now.Version == waiting.Version {
			t.Fatalf("with the line it is %+v", *now.Detail)
		}
		screen.Decide("a", waiting.Version, "approve")
		screen.shows("", "a")
		screen.Decide("a", now.Version, "approve")
		screen.shows(`approve a "a cloud computer", read`, "")
	})
}

// An agent's message with a picture takes no approval until the picture was drawn, and is the same request before and after.
func TestSidecarAgentApprovalsWaitForEachFileToBeSeen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		message := func(drawn bool) *sidecarAgentApprovalCard {
			card := testAgentApprovalCard("a", "one", 1000, "to support")
			card.detail.Files = testApprovalFiles(drawn)
			return card
		}
		screen := openTestAgentApprovals(t, ownerCtx, message(false))
		waiting := screen.shows("read", "a").Approvals.Get(0)
		if !waiting.Detail.OffersApprove || waiting.Detail.CanApprove || !waiting.Detail.CanDeny {
			t.Fatalf("it is %+v", *waiting.Detail)
		}
		screen.Decide("a", waiting.Version, "approve")
		screen.shows("", "a")
		screen.source.set(func(source *testAgentApprovalsSource) { source.cards = []*sidecarAgentApprovalCard{message(true)} })
		screen.source.tell()
		now := screen.shows("read", "a").Approvals.Get(0)
		if !now.Detail.CanApprove || now.Version == waiting.Version {
			t.Fatalf("once it was drawn it is %+v", *now.Detail)
		}
		screen.Decide("a", now.Version, "approve")
		screen.shows(`approve a "to support", read`, "")
	})
}

// The run that asked ends: the request stays, says that nobody waits for it, and isn't called another one. A tap on what
// was shown before decides nothing.
func TestSidecarAgentApprovalsARequestNobodyWaitsForStays(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAgentApprovals(t, ownerCtx, testAgentApprovalCard("a", "one", 1000, "to one person"))
		shown := screen.shows("read", "a").Approvals.Get(0)
		screen.source.set(func(source *testAgentApprovalsSource) {
			card := testAgentApprovalCard("a", "one", 1000, "to one person")
			card.detail.Retired = true
			source.cards = []*sidecarAgentApprovalCard{card}
			source.answer = sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeEnded}
		})
		screen.source.tell()
		now := screen.shows("read", "a").Approvals.Get(0)
		if !now.Detail.Retired || now.Version == shown.Version || !now.Detail.CanDeny {
			t.Fatalf("it is %+v", *now.Detail)
		}
		screen.Decide("a", shown.Version, "approve")
		screen.shows("", "a")
		screen.Decide("a", now.Version, "approve")
		screen.shows(`approve a "to one person", read`, "a ended")
	})
}

// A lost answer may be a decision: nothing more is sent until a read made after it says that the request still waits.
func TestSidecarAgentApprovalsALostAnswerWaitsForARead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAgentApprovals(t, ownerCtx, testAgentApprovalCard("a", "one", 1000, "a"))
		version := screen.shows("read", "a").Approvals.Get(0).Version
		screen.source.set(func(source *testAgentApprovalsSource) {
			source.answerErr = errors.New("the connection closed")
			source.readDelay = time.Second
		})
		// a read from before the answer says nothing of it
		screen.source.tell()
		synctest.Wait()
		screen.Decide("a", version, "approve")
		time.Sleep(time.Second / 2)
		waiting := screen.app.read().Approvals.Get(0)
		if waiting.OutcomeId != SidecarApprovalsOutcomeUnknown || waiting.Detail.CanApprove {
			t.Fatalf("with no answer it is %+v", *waiting)
		}
		screen.Decide("a", waiting.Version, "approve")
		again := screen.shows(`read, approve a "a", read`, "a unknown").Approvals.Get(0)
		if !again.Detail.CanApprove {
			t.Fatal("one that still waits cannot be decided")
		}
		screen.source.set(func(source *testAgentApprovalsSource) { source.cards = nil })
		screen.Decide("a", again.Version, "deny")
		screen.shows(`deny a "a", read`, "")
	})
}

func TestSidecarAgentApprovalsRefusedSaysWhy(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAgentApprovals(t, ownerCtx, testAgentApprovalCard("a", "one", 1000, "a"))
		version := screen.shows("read", "a").Approvals.Get(0).Version
		screen.source.set(func(source *testAgentApprovalsSource) {
			source.answer = sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeRefused, support: "why"}
		})
		screen.Decide("a", version, "approve")
		if a := screen.shows(`approve a "a", read`, "a refused").Approvals.Get(0); a.OutcomeText != "" || a.OutcomeSupportText != "why" || !a.Detail.CanApprove {
			t.Fatalf("it is %+v", *a)
		}
	})
}

// An answer that has not gone out keeps its request in the list, which says so and takes no other, whether it was given on
// this page or elsewhere on this device. It leaves once the answer went.
func TestSidecarAgentApprovalsAnUnsentAnswerStays(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		unsent := func(key string, atMillis int64) *sidecarAgentApprovalCard {
			card := testAgentApprovalCard(key, "one", atMillis, key)
			card.detail.showUnsent(true)
			card.row.CanDecide = false
			return card
		}
		a, b := testAgentApprovalCard("a", "one", 1000, "a"), testAgentApprovalCard("b", "one", 2000, "b")
		screen := openTestAgentApprovals(t, ownerCtx, a, b)
		version := screen.shows("read", "b, a").Approvals.Get(1).Version
		screen.source.set(func(source *testAgentApprovalsSource) {
			source.cards = []*sidecarAgentApprovalCard{unsent("a", 1000), b}
		})
		screen.Decide("a", version, "approve")
		snapshot := screen.shows(`approve a "a", read`, "b, a unsent")
		shown := snapshot.Approvals.Get(1)
		if !shown.Detail.AnswerUnsent || shown.Detail.CanApprove || shown.Detail.CanDeny || snapshot.DecidableCount != 1 {
			t.Fatalf("it is %+v", *shown)
		}
		screen.Decide("a", shown.Version, "deny")
		screen.shows("", "b, a unsent")

		// b was answered elsewhere on this device: it is the same request, not one that changed
		screen.source.set(func(source *testAgentApprovalsSource) {
			source.cards = []*sidecarAgentApprovalCard{unsent("a", 1000), unsent("b", 2000)}
		})
		screen.source.tell()
		if snapshot = screen.shows("read", "b unsent, a unsent"); snapshot.DecidableCount != 0 {
			t.Fatalf("%d can be decided", snapshot.DecidableCount)
		}
		screen.source.set(func(source *testAgentApprovalsSource) { source.cards = []*sidecarAgentApprovalCard{unsent("a", 1000)} })
		screen.source.tell()
		screen.shows("read", "a unsent")
		screen.source.set(func(source *testAgentApprovalsSource) { source.cards = nil })
		screen.source.tell()
		screen.shows("read", "")
	})
}

// Requests that were not all read are said to be still reading, beside those that are known, until they were.
func TestSidecarAgentApprovalsUnreadRequestsAreSaid(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAgentApprovals(t, ownerCtx, testAgentApprovalCard("a", "one", 1000, "a"))
		if snapshot := screen.shows("read", "a"); snapshot.RequestsUnread {
			t.Fatal("all were read")
		}
		screen.source.set(func(source *testAgentApprovalsSource) { source.unread = true })
		screen.source.tell()
		if snapshot := screen.shows("read", "a"); !snapshot.RequestsUnread || snapshot.Read.State != SidecarReadContent {
			t.Fatalf("it is %+v", *snapshot)
		}
		// a read that brings none at all keeps what is known, and still says so
		screen.source.set(func(source *testAgentApprovalsSource) {
			source.readErr = errors.New("synthetic: the requests weren't read")
		})
		screen.source.tell()
		if snapshot := screen.shows("read", "a"); !snapshot.RequestsUnread {
			t.Fatalf("it is %+v", *snapshot)
		}
		screen.source.set(func(source *testAgentApprovalsSource) { source.unread, source.readErr = false, nil })
		screen.source.tell()
		if snapshot := screen.shows("read", "a"); snapshot.RequestsUnread {
			t.Fatal("all were read again")
		}
	})
}

// One agent's requests, all that wait counted, and a result that did not pass review left to its own page.
func TestSidecarAgentApprovalsOfOneAgent(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		cards := []*sidecarAgentApprovalCard{}
		for i := range 5 {
			cards = append(cards, testAgentApprovalCard(fmt.Sprint("a", i), "one", int64(1000+i), "a"))
		}
		review := testAgentApprovalCard("b", "two", 3000, "b")
		review.reviewRunId, review.review = "run", &SidecarDeliveryReview{Severity: "major"}
		screen := openTestAgentApprovals(t, ownerCtx, append(cards, review)...)
		snapshot := screen.shows("read", "b, a4, a3")
		if b := snapshot.Approvals.Get(0); snapshot.WaitingCount != 6 || b.Detail.CanApprove || b.Detail.CanDeny || b.ReviewRunId != "run" || b.Review == nil || b.Review.Severity != "major" {
			t.Fatalf("it is %+v", *snapshot)
		}
		screen.SetAgent("one")
		if snapshot = screen.shows("", "a4, a3, a2"); snapshot.WaitingCount != 5 {
			t.Fatalf("%d wait", snapshot.WaitingCount)
		}
		screen.SetAgent("three")
		if snapshot = screen.shows("", ""); snapshot.Read.State != SidecarReadEmpty {
			t.Fatalf("with none it is %q", snapshot.Read.State)
		}
	})
}

func TestSidecarAgentApprovalsAFailedReadKeepsWhatWaits(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAgentApprovals(t, ownerCtx, testAgentApprovalCard("a", "one", 1000, "a"))
		screen.shows("read", "a")
		screen.source.set(func(source *testAgentApprovalsSource) { source.readErr = &sidecarReadError{offline: true} })
		screen.source.tell()
		if snapshot := screen.shows("read", "a"); snapshot.Read.State != SidecarReadContent || snapshot.Read.Stale == "" {
			t.Fatalf("offline it is %+v", *snapshot.Read)
		}
		screen.member.leave()
		screen.source.tell()
		if snapshot := screen.shows("", ""); snapshot.Read.State != SidecarReadNotAllowed {
			t.Fatalf("after the member left it is %+v", *snapshot.Read)
		}
	})
}

// A thousand changes are a read at a time, and an update costs the same however many wait.
func TestSidecarAgentApprovalsCosts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		cards := []*sidecarAgentApprovalCard{}
		for i := range 1000 {
			cards = append(cards, testAgentApprovalCard(fmt.Sprintf("a%04d", i), "one", int64(1000+i), strings.Repeat("a", 1000)))
		}
		screen := openTestAgentApprovals(t, ownerCtx, cards...)
		snapshot := screen.shows("read", "a0999, a0998, a0997")
		if _, byteCount := screen.app.lastSnapshot(); 20000 < byteCount || snapshot.WaitingCount != 1000 {
			t.Fatalf("the snapshot is %d bytes", byteCount)
		}
		screen.source.set(func(source *testAgentApprovalsSource) { source.readDelay = time.Second })
		calls := screen.app.calls()
		for range 1000 {
			screen.source.tell()
		}
		screen.shows("read, read", "a0999, a0998, a0997")
		if told := screen.app.calls() - calls; told != 0 {
			t.Fatalf("the listener was called %d times for nothing new", told)
		}
	})
}
