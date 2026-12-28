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

// The agents as a test says them, counting what is asked. Safe for concurrent use.
type testAgentsFeedSource struct {
	stateLock  sync.Mutex
	calls      []string
	answer     []sidecarFeedAgent
	agentsErr  error
	gone       []sidecarFeedAgent
	inbox      []sidecarFeedThread
	threadsErr error
	sendErrs   map[string]error
	delay      time.Duration

	heard   func(message sidecarFeedMessage)
	changed func()
	// ends the updates
	end context.CancelFunc
}

func (self *testAgentsFeedSource) set(change func(source *testAgentsFeedSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testAgentsFeedSource) call(ctx context.Context, call string) error {
	self.stateLock.Lock()
	self.calls = append(self.calls, call)
	delay := self.delay
	self.stateLock.Unlock()
	if 0 < delay {
		return sidecarViewWait(ctx, delay)
	}
	return nil
}

func (self *testAgentsFeedSource) follow(ctx context.Context, began func(), heard func(message sidecarFeedMessage), changed func()) error {
	followCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	self.set(func(source *testAgentsFeedSource) { source.heard, source.changed, source.end = heard, changed, cancel })
	began()
	<-followCtx.Done()
	return followCtx.Err()
}

func (self *testAgentsFeedSource) agents(ctx context.Context) (*sidecarFeedAgents, error) {
	if err := self.call(ctx, "agents"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return &sidecarFeedAgents{agents: append([]sidecarFeedAgent{}, self.answer...), personName: "me"}, self.agentsErr
}

func (self *testAgentsFeedSource) retired(ctx context.Context) ([]sidecarFeedAgent, error) {
	err := self.call(ctx, "retired")
	return self.gone, err
}

func (self *testAgentsFeedSource) threads(ctx context.Context) ([]sidecarFeedThread, error) {
	if err := self.call(ctx, "threads"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]sidecarFeedThread{}, self.inbox...), self.threadsErr
}

func (self *testAgentsFeedSource) send(ctx context.Context, toName string, body string) error {
	if err := self.call(ctx, fmt.Sprintf("send %q %q", toName, body)); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.sendErrs[toName]
}

type testAgentsFeedListener struct {
	changed func()
}

func (self *testAgentsFeedListener) AgentsFeedChanged() {
	self.changed()
}

type testAgentsFeedScreen struct {
	*SidecarAgentsFeedViewController
	t      *testing.T
	source *testAgentsFeedSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarAgentsFeedSnapshot]
	rows   sidecarTestHolder[SidecarFeedRow]
	strip  sidecarTestHolder[SidecarFeedAgent]
}

func openTestAgentsFeed(t *testing.T, ownerCtx context.Context, source *testAgentsFeedSource) *testAgentsFeedScreen {
	self := &testAgentsFeedScreen{t: t, source: source, member: &testSessionsMember{}}
	settings := defaultSidecarAgentsFeedSettings()
	self.SidecarAgentsFeedViewController = newSidecarAgentsFeedViewController(ownerCtx, source, self.member, settings)
	self.app = &sidecarTestApp[SidecarAgentsFeedSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarAgentsFeedSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarAgentsFeedSnapshot) {
			self.rows.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
			self.strip.apply(t, snapshot.AgentList, snapshot.Agents.getAll(), nil)
		},
	}
	self.AddListener(&testAgentsFeedListener{changed: self.app.changed})
	self.app.read()
	return self
}

func (self *testAgentsFeedScreen) settled() *SidecarAgentsFeedSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	snapshot, _ := self.app.lastSnapshot()
	return snapshot
}

// Fails unless the source was asked these, in order.
func (self *testAgentsFeedScreen) asked(expected string) {
	self.t.Helper()
	sidecarViewSettle()
	self.source.stateLock.Lock()
	defer self.source.stateLock.Unlock()
	// the agents and the threads are read at once
	calls := strings.ReplaceAll(strings.Join(self.source.calls, ", "), "threads, agents", "agents, threads")
	if calls != expected {
		self.t.Errorf("the source was asked %q, not %q", calls, expected)
	}
	self.source.calls = nil
}

// Fails unless the feed is these items, "<kind> <agent or you>: <text>" each, the first one shown first.
func (self *testAgentsFeedScreen) shows(expected ...string) *SidecarAgentsFeedSnapshot {
	self.t.Helper()
	snapshot := self.settled()
	found := []string{}
	for _, row := range self.rows.rows {
		name := row.AgentName
		if row.Person {
			name = "you"
		}
		found = append(found, fmt.Sprintf("%s %s: %s", row.Kind, name, row.Text))
	}
	if strings.Join(found, "|") != strings.Join(expected, "|") {
		self.t.Errorf("the feed is\n%s\nnot\n%s", strings.Join(found, "\n"), strings.Join(expected, "\n"))
	}
	return snapshot
}

func TestSidecarAgentsFeedShowsWhatIsReadAndHeard(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testAgentsFeedSource{
			answer: []sidecarFeedAgent{testFeedAgent("fix", SidecarAgentStateWorking, func(agent *sidecarFeedAgent) { agent.updatedMillis = 5000 })},
			inbox:  []sidecarFeedThread{{id: "t", messages: []sidecarFeedMessage{testFeedMessage("t", 1, "", "", "hello")}}},
		}
		screen := openTestAgentsFeed(t, ownerCtx, source)
		if snapshot := screen.settled(); snapshot.Read.State != SidecarReadLoading {
			t.Errorf("before it shows it is %s", snapshot.Read.State)
		}
		screen.asked("")
		screen.Start()
		snapshot := screen.shows("status fix: tests", "thread you: hello")
		if snapshot.Read.State != SidecarReadContent || snapshot.ActiveCount != 1 || snapshot.AgentsRead.State != SidecarReadContent || len(screen.strip.rows) != 1 {
			t.Errorf("read: %s", sidecarTestJson(t, snapshot))
		}
		// heard live, and again
		source.heard(testFeedMessage("t", 2, "fix", "me", "on it"))
		source.heard(testFeedMessage("t", 2, "fix", "me", "on it"))
		screen.shows("status fix: tests", "thread you: hello")
		if row := screen.rows.rows[1]; row.ReplyCount != 1 || row.Replies.Get(0).Text != "on it" || row.AtMillis != 2000 {
			t.Errorf("the thread: %s", sidecarTestJson(t, row))
		}
		// the same state written again is no item, and another is, beside what was heard
		screen.source.set(func(source *testAgentsFeedSource) { source.answer[0].updatedMillis = 6000 })
		source.changed()
		screen.shows("status fix: tests", "thread you: hello")
		screen.source.set(func(source *testAgentsFeedSource) {
			source.answer[0].state, source.answer[0].updatedMillis = SidecarAgentStateBlocked, 7000
		})
		source.changed()
		if screen.shows("status fix: tests", "status fix: tests", "thread you: hello"); screen.rows.rows[0].State != SidecarAgentStateBlocked {
			t.Errorf("the newest state is %s", screen.rows.rows[0].State)
		}
		screen.Close()
	})
}

func TestSidecarAgentsFeedReadsAMessageAgainUntilItsSenderIsRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testAgentsFeedSource{answer: []sidecarFeedAgent{testFeedAgent("lint", SidecarAgentStateWorking)}}
		screen := openTestAgentsFeed(t, ownerCtx, source)
		screen.Start()
		screen.asked("agents, threads")
		verified := testFeedMessage("t", 1, "lint", "", "Holding.")
		unread := verified
		unread.fromName, unread.trust, unread.verified, unread.senderUnread = "", SidecarAgentTrustUntrusted, false, true
		source.heard(unread)
		// it came in the same millisecond as its sender's state, which the feed shows after it
		if screen.settled(); len(screen.rows.rows) != 2 || screen.rows.rows[0].Kind != SidecarFeedKindThread || screen.rows.rows[0].Verified {
			t.Errorf("before its sender is read: %s", sidecarTestJson(t, screen.rows.rows))
		}
		source.set(func(source *testAgentsFeedSource) {
			source.inbox = []sidecarFeedThread{{id: "t", messages: []sidecarFeedMessage{verified}}}
		})
		source.changed()
		screen.asked("agents, threads")
		if screen.settled(); len(screen.rows.rows) != 2 || screen.rows.rows[0].Kind != SidecarFeedKindThread || !screen.rows.rows[0].Verified || screen.rows.rows[0].AgentName != "lint" {
			t.Errorf("once its sender is read: %s", sidecarTestJson(t, screen.rows.rows))
		}
		// with every sender known a change of the agents reads no message again
		source.changed()
		screen.asked("agents")
		screen.Close()
	})
}

// A message heard before this device had its sender's card is read again with the agents, and is then the sender's, or
// is gone where it isn't theirs. Nothing is read again for the others.
func TestSidecarAgentsFeedReadsAMessageAgainOnceItsSenderIsKnown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testAgentsFeedSource{answer: []sidecarFeedAgent{}}
		screen := openTestAgentsFeed(t, ownerCtx, source)
		screen.Start()
		screen.asked("agents, threads")
		unread := func(threadId string) sidecarFeedMessage {
			message := testFeedMessage(threadId, 1, "fix", "me", "on it")
			message.trust, message.verified, message.senderUnread = SidecarAgentTrustUntrusted, false, true
			return message
		}
		source.heard(unread("t"))
		source.heard(unread("u"))
		screen.shows("thread fix: on it", "thread fix: on it")
		for _, row := range screen.rows.rows {
			if row.Verified {
				t.Errorf("shown as its sender's: %s", sidecarTestJson(t, row))
			}
		}
		source.set(func(source *testAgentsFeedSource) {
			source.inbox = []sidecarFeedThread{{id: "t", messages: []sidecarFeedMessage{testFeedMessage("t", 1, "fix", "me", "on it")}}, {id: "u", refusedIds: []string{"u-1"}}}
		})
		source.changed()
		screen.shows("thread fix: on it")
		if row := screen.rows.rows[0]; !row.Verified || row.Trust != SidecarAgentTrustMember {
			t.Errorf("once its sender is known: %s", sidecarTestJson(t, row))
		}
		screen.asked("agents, threads")
		time.Sleep(time.Minute)
		source.changed()
		screen.asked("agents")
		screen.Close()
	})
}

func TestSidecarAgentsFeedReadsAgainWhenTheUpdatesEnd(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testAgentsFeedSource{}
		screen := openTestAgentsFeed(t, ownerCtx, source)
		screen.Start()
		screen.asked("agents, threads")
		if snapshot := screen.settled(); snapshot.LiveEnded || snapshot.Read.State != SidecarReadEmpty || snapshot.AgentsRead.State != SidecarReadEmpty {
			t.Errorf("no agents: %s", sidecarTestJson(t, snapshot))
		}
		source.set(func(source *testAgentsFeedSource) { source.end() })
		time.Sleep(5 * time.Second)
		if snapshot, _ := screen.app.lastSnapshot(); !snapshot.LiveEnded {
			t.Error("the end of the updates is not said")
		}
		time.Sleep(15 * time.Second)
		if snapshot := screen.settled(); snapshot.LiveEnded {
			t.Error("the updates are not begun again")
		}
		screen.asked("agents, threads")
		screen.Close()
	})
}

func TestSidecarAgentsFeedKeepsWhatItHasThroughAFailure(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testAgentsFeedSource{agentsErr: errors.New("no"), threadsErr: errSidecarRemoteOffline}
		screen := openTestAgentsFeed(t, ownerCtx, source)
		screen.Start()
		if snapshot := screen.settled(); snapshot.AgentsRead.State != SidecarReadFailed || !snapshot.Read.CanRetry || snapshot.Read.Stale != SidecarStaleOffline {
			t.Errorf("the first read failed: %s", sidecarTestJson(t, snapshot))
		}
		source.set(func(source *testAgentsFeedSource) {
			source.agentsErr, source.threadsErr = nil, nil
			source.answer = []sidecarFeedAgent{testFeedAgent("fix", SidecarAgentStateWorking)}
		})
		screen.Retry()
		screen.shows("status fix: tests")
		source.set(func(source *testAgentsFeedSource) { source.agentsErr = errSidecarRemoteOffline })
		source.changed()
		snapshot := screen.shows("status fix: tests")
		if snapshot.AgentsRead.State != SidecarReadContent || snapshot.AgentsRead.Stale != SidecarStaleOffline {
			t.Errorf("offline: %s", sidecarTestJson(t, snapshot.AgentsRead))
		}
		// nothing is sent offline, and the words stay
		screen.SetDraft("go on", 5)
		if snapshot := screen.settled(); snapshot.CanSend || snapshot.Draft != "go on" {
			t.Errorf("offline it can send %t of %q", snapshot.CanSend, snapshot.Draft)
		}
		screen.Close()
	})
}

func TestSidecarAgentsFeedSendsOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testAgentsFeedSource{answer: []sidecarFeedAgent{
			testFeedAgent("fix", SidecarAgentStateWorking), testFeedAgent("docs", SidecarAgentStateIdle), testFeedAgent("old", SidecarAgentStateOffline),
		}}
		screen := openTestAgentsFeed(t, ownerCtx, source)
		screen.Start()
		screen.asked("agents, threads")

		screen.SetDraft("  go on ", 3)
		screen.Send()
		screen.Send()
		screen.asked(`send "" "go on", threads`)
		if snapshot := screen.settled(); snapshot.Draft != "" || snapshot.DraftVersion == 0 || snapshot.SendOutcome != SidecarFeedSendNone || snapshot.CanSend {
			t.Errorf("after it was sent: %s", sidecarTestJson(t, snapshot))
		}

		// one each, and one that was not reached is named: the words go, so that a second Send repeats none
		source.set(func(source *testAgentsFeedSource) { source.sendErrs = map[string]error{"docs": errors.New("no")} })
		screen.SetDraft("@fix @docs go", 0)
		if snapshot := screen.settled(); snapshot.Recipients.Kind != SidecarFeedToNamed || sidecarTestJson(t, snapshot.Recipients.Names.getAll()) != `["fix","docs"]` {
			t.Errorf("it goes to %s", sidecarTestJson(t, snapshot.Recipients))
		}
		screen.Send()
		screen.asked(`send "fix" "@fix @docs go", send "docs" "@fix @docs go", threads`)
		if snapshot := screen.settled(); snapshot.Draft != "" || snapshot.SendOutcome != SidecarFeedSendFailed || !snapshot.SendReached || snapshot.SendNames.Get(0) != "docs" {
			t.Errorf("one was not reached: %s", sidecarTestJson(t, snapshot))
		}

		// it reached no one: the words stay
		screen.SetDraft("@docs go", 8)
		screen.Send()
		screen.asked(`send "docs" "@docs go", threads`)
		if snapshot := screen.settled(); snapshot.Draft != "@docs go" || snapshot.SendReached || !snapshot.CanSend {
			t.Errorf("no one was reached: %s", sidecarTestJson(t, snapshot))
		}

		// whether it arrived is not known: it is not offered again
		source.set(func(source *testAgentsFeedSource) {
			source.sendErrs = map[string]error{"docs": errSidecarFeedSendUnsure}
		})
		screen.Send()
		screen.asked(`send "docs" "@docs go", threads`)
		if snapshot := screen.settled(); snapshot.Draft != "" || snapshot.SendOutcome != SidecarFeedSendUnsure {
			t.Errorf("an answer was lost: %s", sidecarTestJson(t, snapshot))
		}
		screen.DismissSendOutcome()

		for _, test := range []struct{ draft, kind string }{{"@nobody go", SidecarFeedToUnknown}, {"@old go", SidecarFeedToOffline}, {" ", SidecarFeedToAll}} {
			screen.SetDraft(test.draft, 0)
			screen.Send()
			if snapshot := screen.settled(); snapshot.Recipients.Kind != test.kind || snapshot.CanSend || snapshot.SendOutcome != "" {
				t.Errorf("%q: %s", test.draft, sidecarTestJson(t, snapshot))
			}
		}
		screen.SetDraft(strings.Repeat("é", 16*1024+1), 0)
		screen.Send()
		if snapshot := screen.settled(); snapshot.DraftOverByteCount != 2 || snapshot.CanSend {
			t.Errorf("a long message is %d bytes over", snapshot.DraftOverByteCount)
		}
		screen.asked("")
		screen.Close()
	})
}

func TestSidecarAgentsFeedOffersMentions(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testAgentsFeedSource{answer: []sidecarFeedAgent{testFeedAgent("fix", SidecarAgentStateWorking), testFeedAgent("old", SidecarAgentStateOffline)}}
		screen := openTestAgentsFeed(t, ownerCtx, source)
		screen.Start()
		screen.SetDraft("😀 @f now", 5)
		snapshot := screen.settled()
		if !snapshot.Mentioning || snapshot.MentionCount != 1 || snapshot.Mentions.Get(0).Key != "fix" || snapshot.MentionAll {
			t.Fatalf("the mention: %s", sidecarTestJson(t, snapshot))
		}
		screen.ChooseMention("fix")
		snapshot = screen.settled()
		if snapshot.Draft != "😀 @fix now" || snapshot.DraftCursor != 8 || snapshot.Mentioning || snapshot.Recipients.Kind != SidecarFeedToNamed {
			t.Errorf("chosen: %s", sidecarTestJson(t, snapshot))
		}
		screen.SetDraft("@", 1)
		if snapshot = screen.settled(); !snapshot.MentionAll || snapshot.MentionCount != 2 {
			t.Errorf("every mention: %s", sidecarTestJson(t, snapshot))
		}
		version := snapshot.DraftVersion
		screen.ChooseMention("old")
		if snapshot = screen.settled(); snapshot.DraftVersion != version {
			t.Error("an offline agent is chosen")
		}
		screen.ChooseMention("")
		if snapshot = screen.settled(); snapshot.Draft != "@all " || snapshot.Recipients.Kind != SidecarFeedToAll {
			t.Errorf("everyone: %s", sidecarTestJson(t, snapshot))
		}
		screen.SetDraft("look", 4)
		screen.MessageAgent("fix")
		screen.MessageAgent("fix")
		if snapshot = screen.settled(); snapshot.Draft != "@fix look" {
			t.Errorf("addressed: %q", snapshot.Draft)
		}
		screen.Close()
	})
}

func TestSidecarAgentsFeedNarrowsAndOpens(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		long := strings.Repeat("word ", 1000)
		source := &testAgentsFeedSource{
			answer: []sidecarFeedAgent{
				testFeedAgent("fix", SidecarAgentStateWorking), testFeedAgent("docs", SidecarAgentStateIdle, func(agent *sidecarFeedAgent) {
					agent.hostName, agent.activity, agent.updatedMillis = "studio", "writing", 900
				}), testFeedAgent("old", SidecarAgentStateOffline),
			},
			gone:  []sidecarFeedAgent{testFeedAgent("gone", SidecarAgentStateOffline, func(agent *sidecarFeedAgent) { agent.retired = true })},
			inbox: []sidecarFeedThread{{id: "t", messages: []sidecarFeedMessage{testFeedMessage("t", 5, "", "docs", long)}}},
		}
		for sequence := range int64(5) {
			source.inbox[0].messages = append(source.inbox[0].messages, testFeedMessage("t", 6+sequence, "docs", "me", "reply"))
		}
		screen := openTestAgentsFeed(t, ownerCtx, source)
		screen.Start()
		snapshot := screen.settled()
		if len(screen.rows.rows) != 3 || snapshot.ItemCount != 3 || snapshot.Hosts.Len() != 2 || snapshot.Hosts.Get(0).Name != "studio" || snapshot.Hosts.Get(0).Count != 2 {
			t.Fatalf("all of it: %s", sidecarTestJson(t, snapshot))
		}
		if row := screen.rows.rows[0]; len(row.Text) != 2000 || !row.TextCut || row.Replies.Len() != 2 || row.ReplyCount != 5 {
			t.Errorf("the thread in the feed: %s", sidecarTestJson(t, row))
		}
		screen.OpenItem("thread:t")
		if open := screen.settled().Open; open == nil || open.Text != long || open.TextCut || open.Replies.Len() != 5 {
			t.Errorf("the thread open: %s", sidecarTestJson(t, open))
		}
		screen.CloseItem()
		if screen.settled().Open != nil {
			t.Error("a closed thread shows")
		}
		screen.SetHost("build1")
		if snapshot = screen.shows("status fix: tests"); snapshot.ItemCount != 3 || snapshot.HostName != "build1" {
			t.Errorf("one host: %s", sidecarTestJson(t, snapshot))
		}
		screen.SetHost("")
		screen.SetQuery(" WRIT")
		screen.shows("status docs: writing")
		screen.SetQuery("reply")
		if screen.settled(); len(screen.rows.rows) != 1 || screen.rows.rows[0].Key != "thread:t" {
			t.Errorf("a reply is not found")
		}
		screen.SetQuery("nothing like it")
		if snapshot = screen.shows(); snapshot.Read.State != SidecarReadContent || snapshot.ItemCount != 3 {
			t.Errorf("nothing matches: %s", sidecarTestJson(t, snapshot.Read))
		}
		screen.source.take()
		screen.SetShowAll(true)
		screen.asked("retired")
		if snapshot = screen.settled(); len(screen.strip.rows) != 4 || !screen.strip.rows[3].Retired || snapshot.ActiveCount != 2 {
			t.Errorf("all the agents: %s", sidecarTestJson(t, screen.strip.rows))
		}
		screen.SetShowAll(false)
		if screen.settled(); len(screen.strip.rows) != 2 {
			t.Errorf("%d agents are active", len(screen.strip.rows))
		}
		screen.Close()
	})
}

func (self *testAgentsFeedSource) take() {
	self.set(func(source *testAgentsFeedSource) { source.calls = nil })
}

func TestSidecarAgentsFeedForgetsAMemberWhoLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testAgentsFeedSource{answer: []sidecarFeedAgent{testFeedAgent("fix", SidecarAgentStateWorking)}}
		screen := openTestAgentsFeed(t, ownerCtx, source)
		screen.Start()
		screen.SetDraft("secret", 6)
		screen.settled()
		source.take()
		screen.member.leave()
		screen.Send()
		screen.Retry()
		source.heard(testFeedMessage("t", 1, "fix", "me", "late"))
		sidecarViewSettle()
		snapshot := screen.app.read()
		if snapshot.Read.State != SidecarReadNotAllowed || snapshot.AgentsRead.State != SidecarReadNotAllowed || snapshot.Draft != "" || len(screen.rows.rows) != 0 || len(screen.strip.rows) != 0 {
			t.Errorf("after the member left: %s", sidecarTestJson(t, snapshot))
		}
		screen.asked("")
		screen.Close()
	})
}

// One more message costs the same behind ten agents and behind ten thousand, and a flood is a few calls.
func TestSidecarAgentsFeedCostIsTheSameAtEverySize(t *testing.T) {
	costs := map[int]sidecarUpdateCost{}
	for _, count := range []int{10, 10_000} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := &testAgentsFeedSource{}
			for i := range count {
				source.answer = append(source.answer, testFeedAgent(fmt.Sprintf("agent-%05d", i), SidecarAgentStateWorking, func(agent *sidecarFeedAgent) {
					agent.updatedMillis = int64(1 + i)
				}))
			}
			// the feed is as long behind both
			for i := range int64(1200) {
				source.inbox = append(source.inbox, sidecarFeedThread{id: fmt.Sprintf("t%04d", i), messages: []sidecarFeedMessage{testFeedMessage(fmt.Sprintf("t%04d", i), 100+i, "agent-00001", "me", "hello")}})
			}
			screen := openTestAgentsFeed(t, ownerCtx, source)
			defer screen.Close()
			screen.Start()
			snapshot := screen.settled()
			// a page, and one more once the agents are known too
			if snapshot.ItemCount != 1000 || len(screen.rows.rows) < 50 || 100 < len(screen.rows.rows) || 50 < len(screen.strip.rows) {
				t.Fatalf("it opens with %d of %d items and %d agents", len(screen.rows.rows), snapshot.ItemCount, len(screen.strip.rows))
			}
			// each reply reads what is shown again and a page more, until the window is full
			for i := range int64(4) {
				source.heard(testFeedMessage("t1199", 1900+i, "agent-00001", "me", "more"))
				screen.settled()
			}
			added := screen.rows.addedRowCount
			source.heard(testFeedMessage("t1199", 2000, "agent-00001", "me", "one more"))
			if screen.settled(); 1 < screen.rows.addedRowCount-added {
				t.Errorf("one reply sent %d rows", screen.rows.addedRowCount-added)
			}
			if _, byteCount := screen.app.lastSnapshot(); 4*1024 < byteCount {
				t.Errorf("one reply sent %d bytes", byteCount)
			}
			screen.app.keepNone = true
			costs[count] = measureSidecarUpdate(t, func(i int) {
				source.heard(testFeedMessage("t1199", int64(2001+i), "agent-00001", "me", "more"))
				sidecarViewSettle()
			})
			screen.app.keepNone = false
			calls := screen.app.calls()
			for i := range int64(1000) {
				source.heard(testFeedMessage("t1198", 5000+i, "agent-00001", "me", "flood"))
			}
			screen.settled()
			if n := screen.app.calls() - calls; n < 1 || 8 < n {
				t.Errorf("a flood told the app %d times", n)
			}
			if row := screen.rows.rows[0]; row.Key != "thread:t1198" || row.ReplyCount != 1000 || row.Replies.Len() != 2 {
				t.Errorf("after the flood: %s", sidecarTestJson(t, row))
			}
		})
	}
	checkSidecarUpdateCost(t, "one more message", costs[10], costs[10_000])
}
