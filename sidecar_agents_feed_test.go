//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func testFeedAgent(name string, state string, change ...func(agent *sidecarFeedAgent)) sidecarFeedAgent {
	agent := sidecarFeedAgent{name: name, state: state, hostName: "build1", activity: "tests", updatedMillis: 1000, trusted: true}
	for _, change := range change {
		change(&agent)
	}
	return agent
}

func testFeedMessage(threadId string, sequence int64, fromName string, toName string, body string) sidecarFeedMessage {
	return sidecarFeedMessage{
		threadId: threadId, id: fmt.Sprintf("%s-%d", threadId, sequence), sequence: sequence, kind: "message",
		fromName: fromName, person: fromName == "", trust: SidecarAgentTrustMember, verified: true, toName: toName,
		body: body, createdMillis: 1000 * sequence,
	}
}

func testFeedNames(agents []sidecarFeedAgent) string {
	names := []string{}
	for _, agent := range agents {
		names = append(names, agent.name)
	}
	return strings.Join(names, " ")
}

func TestSidecarFeedStripHasTheActiveAgents(t *testing.T) {
	retired := func(agent *sidecarFeedAgent) { agent.retired = true }
	agents := []sidecarFeedAgent{
		testFeedAgent("w", SidecarAgentStateWorking), testFeedAgent("a", SidecarAgentStateIdle), testFeedAgent("b", SidecarAgentStateBlocked),
		testFeedAgent("o", SidecarAgentStateOffline), testFeedAgent("u", SidecarAgentStateUnknown), testFeedAgent("v", SidecarAgentStateWorking),
		testFeedAgent("q", SidecarAgentStateWaiting),
	}
	gone := []sidecarFeedAgent{testFeedAgent("r", SidecarAgentStateWorking, retired), testFeedAgent("w", SidecarAgentStateWorking, retired)}
	for _, test := range []struct {
		all      bool
		expected string
	}{{false, "b q v w a"}, {true, "b q v w a u o r"}} {
		strip := sidecarFeedStrip(agents, gone, test.all)
		slices.Reverse(strip)
		if names := testFeedNames(strip); names != test.expected {
			t.Errorf("all %t: the strip is %q", test.all, names)
		}
	}
	if agent := gone[0]; agent.active() {
		t.Error("a retired agent counts as active")
	}
}

func TestSidecarFeedHeardIsWhatAReadSays(t *testing.T) {
	agent := testFeedAgent("fix", SidecarAgentStateWorking, func(agent *sidecarFeedAgent) {
		agent.parentName, agent.startedMillis, agent.task = "lead", 500, "fix it"
		agent.summary, agent.summaryAtMillis = "half done", 700
	})
	kinds := func(personName string) string {
		found := []string{}
		for _, item := range sidecarFeedHeard(&agent, personName) {
			found = append(found, fmt.Sprintf("%s@%d %s", item.kind, item.atMillis, item.text))
		}
		return strings.Join(found, ", ")
	}
	if found := kinds("me"); found != "status@1000 tests, summary@700 half done, launch@500 fix it" {
		t.Errorf("heard: %s", found)
	}
	// the person did it themselves
	if found := kinds("lead"); found != "status@1000 tests, summary@700 half done" {
		t.Errorf("heard of one the person started: %s", found)
	}
	// its state says how old it is, not what it does
	agent.state = SidecarAgentStateOffline
	if found := kinds("me"); found != "summary@700 half done, launch@500 fix it" {
		t.Errorf("heard of an offline one: %s", found)
	}
}

func TestSidecarFeedShowsAMessageVerifiedOnceItsSenderIsRead(t *testing.T) {
	thread := &sidecarFeedThread{id: "t"}
	unread := testFeedMessage("t", 1, "", "", "Holding.")
	unread.trust, unread.verified, unread.senderUnread = SidecarAgentTrustUntrusted, false, true
	verified := testFeedMessage("t", 1, "lint", "", "Holding.")
	verified.id, verified.trust, verified.verified = unread.id, SidecarAgentTrustMember, true
	later := testFeedMessage("t", 1, "other", "", "Another text")
	later.id = unread.id
	for i, one := range []struct {
		message  sidecarFeedMessage
		changes  bool
		verified bool
	}{
		{unread, true, false}, {unread, false, false}, {verified, true, true},
		// one that was verified stays as it was shown, whatever a later read says
		{unread, false, true}, {later, false, true},
	} {
		if changes := thread.add(one.message, 3); changes != one.changes || len(thread.messages) != 1 || thread.messages[0].verified != one.verified || thread.messages[0].body != "Holding." {
			t.Errorf("message %d changes the thread: %t, and it holds %+v", i, changes, thread.messages)
		}
	}
}

func TestSidecarFeedThreadKeepsEachMessageOnce(t *testing.T) {
	thread := &sidecarFeedThread{id: "t"}
	for i, sequence := range []int64{3, 1, 2, 2, 1} {
		if isNew := thread.add(testFeedMessage("t", sequence, "fix", "", "x"), 3); isNew != (i < 3) {
			t.Errorf("message %d, the %dth, is new: %t", sequence, i, isNew)
		}
	}
	sequences := func() string {
		found := []string{}
		for _, message := range thread.messages {
			found = append(found, fmt.Sprint(message.sequence))
		}
		return strings.Join(found, " ")
	}
	if held := sequences(); held != "1 2 3" {
		t.Errorf("it holds %s", held)
	}
	closing := testFeedMessage("t", 4, "fix", "", "")
	closing.kind = sidecarFeedMessageClose
	if thread.add(closing, 3); !thread.closed || sequences() != "1 3 4" || thread.droppedCount != 1 {
		t.Errorf("past its size it holds %s, %d dropped", sequences(), thread.droppedCount)
	}
	// the read that comes after has the one it let go of
	if thread.add(testFeedMessage("t", 2, "fix", "", "x"), 3); sequences() != "1 3 4" || thread.droppedCount != 1 {
		t.Errorf("after a read it holds %s, %d dropped", sequences(), thread.droppedCount)
	}
}

func TestSidecarFeedThreadsJoinTheMessageToSeveral(t *testing.T) {
	settings := defaultSidecarAgentsFeedSettings()
	threads := map[string]*sidecarFeedThread{}
	add := func(messages ...sidecarFeedMessage) {
		for _, message := range messages {
			thread := threads[message.threadId]
			if thread == nil {
				thread = &sidecarFeedThread{id: message.threadId}
				threads[message.threadId] = thread
			}
			thread.add(message, settings.MessageCount)
		}
	}
	at := func(message sidecarFeedMessage, atMillis int64) sidecarFeedMessage {
		message.createdMillis = atMillis
		return message
	}
	add(at(testFeedMessage("a", 1, "", "one", "go"), 1000), at(testFeedMessage("b", 1, "", "two", "go"), 2000))
	add(at(testFeedMessage("b", 2, "two", "me", "ok"), 9000), at(testFeedMessage("a", 2, "one", "me", "fine"), 8000), at(testFeedMessage("a", 3, "one", "me", "done"), 9500))
	// other words, the same agent again, one too late, one to all, and an agent's own
	add(at(testFeedMessage("c", 1, "", "two", "stop"), 2100), at(testFeedMessage("d", 1, "", "two", "go"), 2200))
	add(at(testFeedMessage("e", 1, "", "three", "go"), 99_000), at(testFeedMessage("f", 1, "", "", "go"), 1500), at(testFeedMessage("g", 1, "one", "two", "go"), 1500))
	found := map[string]*sidecarFeedItem{}
	for _, item := range sidecarFeedThreads(threads, settings) {
		found[item.key] = item
	}
	if len(found) != 6 {
		t.Fatalf("%d items: %v", len(found), found)
	}
	joined := found["thread:a"]
	if strings.Join(joined.toNames, " ") != "one two" || joined.atMillis != 9500 || joined.repliesCount != 3 || !joined.person || joined.closed {
		t.Fatalf("the message to two: %+v", joined)
	}
	if len(joined.replies) != 2 || joined.replies[0].body != "ok" || joined.replies[1].body != "done" {
		t.Errorf("its newest replies: %+v", joined.replies)
	}
	if toAll := found["thread:f"]; len(toAll.toNames) != 0 || toAll.repliesCount != 0 {
		t.Errorf("the message to all: %+v", toAll)
	}
	if agents := found["thread:g"]; agents.person || agents.agentName != "one" {
		t.Errorf("one agent to another: %+v", agents)
	}
}

func TestSidecarFeedMentionIsTheWordAtTheCursor(t *testing.T) {
	for _, test := range []struct {
		text     string
		cursor   int
		expected string
	}{
		{"@fix", 4, "0 4 fix"}, {"@fix", 2, "0 4 f"}, {"@", 1, "0 1 "}, {"to @fi now", 6, "3 6 fi"}, {"a\n@fi", 5, "2 5 fi"},
		{"me@fix", 6, "none"}, {"fix", 3, "none"}, {"@fix ", 5, "none"}, {"@Fix", 4, "none"}, {"", 0, "none"}, {"@fix", 9, "none"}, {"\u00a0@fi", 5, "2 5 fi"},
	} {
		found := "none"
		if typed := sidecarFeedMentionOf(test.text, test.cursor); typed != nil {
			found = fmt.Sprintf("%d %d %s", typed.start, typed.end, typed.prefix)
		}
		if found != test.expected {
			t.Errorf("%q at %d: %q, not %q", test.text, test.cursor, found, test.expected)
		}
	}
}

func TestSidecarFeedRecipientsAreWhoIsNamed(t *testing.T) {
	agents := &sidecarFeedAgents{agents: []sidecarFeedAgent{
		testFeedAgent("fix", SidecarAgentStateWorking), testFeedAgent("docs", SidecarAgentStateIdle), testFeedAgent("old", SidecarAgentStateOffline),
	}}
	for _, test := range []struct{ text, expected string }{
		{"go on", "all "}, {"@all go on", "all "}, {"@fix and @all", "all "}, {"@fix go on", "named fix"}, {"@fix and @docs, @fix", "named fix docs"},
		{"mail me@fix", "all "}, {"@nobody", "unknown nobody"}, {"@fix @nobody", "unknown nobody"}, {"@old", "offline old"}, {"@ and @-x", "all "},
	} {
		kind, names := sidecarFeedRecipientsOf(test.text, agents)
		if found := kind + " " + strings.Join(names, " "); found != test.expected {
			t.Errorf("%q goes to %q, not %q", test.text, found, test.expected)
		}
	}
	if kind, _ := sidecarFeedRecipientsOf("@fix", nil); kind != SidecarFeedToUnknown {
		t.Errorf("before the agents are read a mention is %s", kind)
	}
}

func TestSidecarFeedMentionMatchesTheNameFirst(t *testing.T) {
	agents := &sidecarFeedAgents{agents: []sidecarFeedAgent{
		testFeedAgent("docs", SidecarAgentStateOffline), testFeedAgent("deploy", SidecarAgentStateWorking), testFeedAgent("fix", SidecarAgentStateWorking, func(agent *sidecarFeedAgent) {
			agent.task = "The Docs index"
		}), testFeedAgent("dead", SidecarAgentStateIdle, func(agent *sidecarFeedAgent) { agent.retired = true }),
	}}
	for _, test := range []struct{ prefix, expected string }{{"", "deploy fix docs"}, {"d", "deploy docs fix"}, {"docs", "docs fix"}, {"build", "deploy fix docs"}, {"zz", ""}} {
		if names := testFeedNames(sidecarFeedMentionMatches(agents, test.prefix)); names != test.expected {
			t.Errorf("%q may mean %q, not %q", test.prefix, names, test.expected)
		}
	}
}

func TestSidecarFeedByteAtCountsAsTheAppsDo(t *testing.T) {
	text := "é😀x"
	for cursor, expected := range []int{0, 2, 6, 6, 7, 7} {
		if at := sidecarFeedByteAt(text, cursor); at != expected {
			t.Errorf("%d units are %d bytes, not %d", cursor, at, expected)
		}
	}
	if cut, isCut := sidecarFeedCut(text, 4); cut != "é" || !isCut {
		t.Errorf("cut to %q", cut)
	}
	if defaultSidecarAgentsFeedSettings().TogetherInterval != time.Minute {
		t.Error("a message to several is no longer one item for a minute")
	}
}
