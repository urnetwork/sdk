//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The Team's sessions as a test says them, counting what is asked. Safe for concurrent use.
type testTeamAgentsSource struct {
	stateLock sync.Mutex
	calls     []string
	agents    []*sidecarTeamAgentFact
	closed    bool
	page      *sidecarTeamAgentPageFact
	useNow    *sidecarTeamAgentUseFact
	useErr    error
	useCount  int
	actErr    error
	actDelay  time.Duration
	// what an act that is done changes
	acted   func(source *testTeamAgentsSource)
	changed func()
	due     func()
}

func (self *testTeamAgentsSource) set(change func(source *testTeamAgentsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

// The calls since the last time, but for the reads.
func (self *testTeamAgentsSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

// Something changed, and it is time to ask an open session again.
func (self *testTeamAgentsSource) tell() {
	self.stateLock.Lock()
	changed, due := self.changed, self.due
	self.stateLock.Unlock()
	for _, told := range []func(){changed, due} {
		if told != nil {
			told()
		}
	}
}

func (self *testTeamAgentsSource) follow(changed func()) Sub {
	self.set(func(source *testTeamAgentsSource) { source.changed = changed })
	return newSub(func() { self.set(func(source *testTeamAgentsSource) { source.changed = nil }) })
}

func (self *testTeamAgentsSource) followUse(due func()) Sub {
	self.set(func(source *testTeamAgentsSource) { source.due = due })
	return newSub(func() { self.set(func(source *testTeamAgentsSource) { source.due = nil }) })
}

func (self *testTeamAgentsSource) read(ctx context.Context, pageName string) (*sidecarTeamAgentsReading, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	reading := &sidecarTeamAgentsReading{agents: slices.Clone(self.agents), closed: self.closed}
	if pageName != "" {
		reading.page = self.page
	}
	return reading, nil
}

func (self *testTeamAgentsSource) use(ctx context.Context, key string) (*sidecarTeamAgentUseFact, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.useCount += 1
	return self.useNow, self.useErr
}

func (self *testTeamAgentsSource) act(ctx context.Context, call string) error {
	self.stateLock.Lock()
	self.calls = append(self.calls, call)
	delay, err, acted := self.actDelay, self.actErr, self.acted
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return err
		}
	}
	if err == nil && acted != nil {
		self.set(acted)
	}
	return err
}

func (self *testTeamAgentsSource) ask(ctx context.Context, asking sidecarTeamAgentAsking) error {
	return self.act(ctx, fmt.Sprintf("ask %s %s %dh $%d %q", asking.key, asking.levelId, asking.hours, asking.limitUsd, asking.reason))
}

func (self *testTeamAgentsSource) takeBack(ctx context.Context, requestId string) error {
	return self.act(ctx, "take back "+requestId)
}

func (self *testTeamAgentsSource) task(ctx context.Context, key string, text string) error {
	return self.act(ctx, fmt.Sprintf("task %s %q", key, text))
}

func (self *testTeamAgentsSource) stop(ctx context.Context, key string) error {
	return self.act(ctx, "stop "+key)
}

func (self *testTeamAgentsSource) setShown(ctx context.Context, agentId string, shown bool) error {
	return self.act(ctx, fmt.Sprintf("show %s %t", agentId, shown))
}

func (self *testTeamAgentsSource) end(ctx context.Context, accessKey string) error {
	return self.act(ctx, "end "+accessKey)
}

func (self *testTeamAgentsSource) answer(ctx context.Context, answerId string, digest string, send bool) error {
	return self.act(ctx, fmt.Sprintf("answer %s %s %t", answerId, digest, send))
}

type testTeamAgentsListener struct {
	changed func()
}

func (self *testTeamAgentsListener) TeamAgentsChanged() {
	self.changed()
}

type testTeamAgentsScreen struct {
	*SidecarTeamAgentsViewController
	t      *testing.T
	source *testTeamAgentsSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarTeamAgentsSnapshot]
}

// A session of a teammate's that takes requests.
func testTeamAgent(key string, personName string) *sidecarTeamAgentFact {
	return &sidecarTeamAgentFact{
		key: key, agentId: "id of " + key, name: "Session " + key, open: true, deviceId: "device of " + personName, deviceName: personName + "'s laptop",
		harnessName: "URnetwork", memberId: "member of " + personName, personName: personName, workId: SidecarAgentWorkWaits,
	}
}

// The session with the person's request for it in state.
func (self *sidecarTeamAgentFact) asked(state string, until time.Time) *sidecarTeamAgentFact {
	agent := *self
	agent.request = &sidecarTeamAgentRequest{
		id: "request for " + self.key, state: state, levelId: SidecarAgentLevelPrompt, limitNanoUsd: 10_000_000_000, mine: true,
		answerUntilMillis: until.UnixMilli(), accessUntilMillis: until.UnixMilli(),
	}
	return &agent
}

// The session with what the person was given of it.
func (self *sidecarTeamAgentFact) allowed(levelId string, until time.Time) *sidecarTeamAgentFact {
	agent := *self
	agent.given = &sidecarTeamAgentGiven{key: "access to " + self.key, levelId: levelId, untilMillis: until.UnixMilli()}
	if levelId == SidecarAgentLevelPrompt {
		agent.given.limitNanoUsd = 25_000_000_000
	}
	return &agent
}

func openTestTeamAgents(t *testing.T, ownerCtx context.Context, agents ...*sidecarTeamAgentFact) *testTeamAgentsScreen {
	source, member := &testTeamAgentsSource{agents: agents}, &testSessionsMember{}
	self := &testTeamAgentsScreen{
		SidecarTeamAgentsViewController: newSidecarTeamAgentsViewController(ownerCtx, source, member, defaultSidecarTeamAgentsSettings()),
		t:                               t,
		source:                          source,
		member:                          member,
	}
	self.app = &sidecarTestApp[SidecarTeamAgentsSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarTeamAgentsSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarTeamAgentsSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(&testTeamAgentsListener{changed: self.app.changed})
	self.app.read()
	self.Start()
	return self
}

// Fails unless the source was asked calls and the list shows agents, "<key> <state>[ ask][ open]" each.
func (self *testTeamAgentsScreen) shows(calls string, agents string) *SidecarTeamAgentsSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	if asked := self.source.take(); asked != calls {
		self.t.Fatalf("the source was asked %q, not %q", asked, calls)
	}
	snapshot := self.app.read()
	shown := []string{}
	for _, agent := range snapshot.Agents.getAll() {
		text := agent.Key + " " + agent.StateId
		if agent.CanAsk {
			text += " ask"
		}
		if agent.CanOpen {
			text += " open"
		}
		shown = append(shown, text)
	}
	if text := strings.Join(shown, ", "); text != agents {
		self.t.Fatalf("it shows %q, not %q", text, agents)
	}
	return snapshot
}

// A request asks to look for a day until the person picks more, a limit goes with the prompt level alone, and it is sent
// once however often they press.
func TestSidecarTeamAgentsAskOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestTeamAgents(t, ownerCtx, testTeamAgent("a", "Ana"))
		screen.shows("", "a none ask")
		screen.StartAsk("a")
		ask := screen.shows("", "a none ask").Ask
		if ask == nil || ask.StateId != SidecarTeamStepEdit || ask.LevelId != SidecarAgentLevelLook || ask.Hours != 24 || !ask.CanSend || ask.LevelIds.Len() != 2 ||
			ask.HourChoices.Len() != len(sidecarAccessHours) || ask.LimitChoices.Len() != 0 || ask.LimitUsd != 0 || ask.Agent.DeviceName != "Ana's laptop" || ask.Replaces {
			t.Fatalf("the sheet is %+v", ask)
		}
		// no limit to choose while they only look
		screen.SetAskLimit(ask.Id, 50)
		screen.SetAskLevel(ask.Id, "everything")
		screen.SetAskHours(ask.Id, 5)
		screen.SetAskLevel(ask.Id, SidecarAgentLevelPrompt)
		if prompts := screen.shows("", "a none ask").Ask; prompts.LevelId != SidecarAgentLevelPrompt || prompts.Hours != 24 || prompts.LimitUsd != sidecarAgentLimitUsd || prompts.LimitChoices.Len() != len(sidecarAgentLimits) {
			t.Fatalf("to give tasks: %+v", prompts)
		}
		screen.SetAskLimit(ask.Id, 7)
		screen.SetAskLimit(ask.Id, 25)
		screen.SetAskReason(ask.Id, " to fix the build ")
		screen.source.set(func(source *testTeamAgentsSource) {
			source.actDelay = 10 * time.Second
			source.acted = func(source *testTeamAgentsSource) {
				source.agents = []*sidecarTeamAgentFact{source.agents[0].asked(sidecarTeamRequestPending, time.Now().Add(24*time.Hour))}
			}
		})
		screen.SendAsk(ask.Id)
		screen.SendAsk(ask.Id)
		time.Sleep(time.Second)
		if sending := screen.GetSnapshot().Ask; sending == nil || sending.StateId != SidecarTeamStepSending || sending.CanSend {
			t.Fatalf("while it is sent: %+v", sending)
		}
		screen.StartAsk("a")
		screen.CloseAsk()
		snapshot := screen.shows(`ask a prompt 24h $25 "to fix the build"`, "a waiting")
		if snapshot.Ask != nil || snapshot.Notice == nil || snapshot.Notice.ActId != SidecarTeamAgentActAsk || snapshot.Notice.ErrorId != "" || snapshot.Notice.AnsweredOnName != "Ana's laptop" {
			t.Fatalf("once it was sent: %+v, %+v", snapshot.Ask, snapshot.Notice)
		}
		if row := snapshot.Agents.Get(0); row.LevelId != SidecarAgentLevelPrompt || row.LimitText == "" || row.AnswerUntilMillis == 0 || !row.CanTakeBack {
			t.Fatalf("while it waits: %+v", row)
		}
		screen.source.set(func(source *testTeamAgentsSource) { source.actDelay, source.acted = 0, nil })
		screen.TakeBack("a")
		screen.TakeBack("a")
		if notice := screen.shows("take back request for a", "a waiting").Notice; notice == nil || notice.ActId != SidecarTeamAgentActTakeBack || notice.ErrorId != "" {
			t.Fatalf("taken back: %+v", notice)
		}
	})
}

// A request to look carries no limit, and one that a refusal or no answer came to says so.
func TestSidecarTeamAgentsSayWhyNothingWasAsked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestTeamAgents(t, ownerCtx, testTeamAgent("a", "Ana"))
		screen.shows("", "a none ask")
		screen.StartAsk("a")
		ask := screen.shows("", "a none ask").Ask
		screen.SetAskReason(ask.Id, strings.Repeat("a", int(ask.ReasonMaxByteCount)+1))
		screen.SendAsk(ask.Id)
		if long := screen.shows("", "a none ask").Ask; !long.ReasonTooLong || long.CanSend {
			t.Fatalf("a reason that is too long: %+v", long)
		}
		screen.SetAskReason(ask.Id, "")
		screen.source.set(func(source *testTeamAgentsSource) {
			source.actErr = &sidecarTeamProjectError{id: SidecarTeamAgentErrorRules}
		})
		screen.SendAsk(ask.Id)
		if refused := screen.shows(`ask a look 24h $0 ""`, "a none ask").Ask; refused == nil || refused.StateId != SidecarTeamStepFailed || refused.ErrorId != SidecarTeamAgentErrorRules || !refused.CanSend {
			t.Fatalf("the rules allow none: %+v", refused)
		}
		screen.source.set(func(source *testTeamAgentsSource) {
			source.actErr = &sidecarTeamProjectError{id: SidecarTeamProjectErrorUnsure}
		})
		screen.SendAsk(ask.Id)
		if snapshot := screen.shows(`ask a look 24h $0 ""`, "a none ask"); snapshot.Ask != nil || snapshot.Notice.ErrorId != SidecarTeamProjectErrorUnsure {
			t.Fatalf("no answer came: %+v, %+v", snapshot.Ask, snapshot.Notice)
		}
	})
}

// What can't be had is not offered: an own session, one that takes no requests, and any while the rules allow none. Who
// only looks, or has a limit that is used up, can ask to give tasks, which replaces what they have.
func TestSidecarTeamAgentsOfferOnlyWhatCanBeAsked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		until := time.Now().Add(24 * time.Hour)
		own, closed := testTeamAgent("own", "Me"), testTeamAgent("closed", "Ana")
		own.own, closed.open = true, false
		looks, prompts := testTeamAgent("looks", "Ana").allowed(SidecarAgentLevelLook, until), testTeamAgent("prompts", "Ana").allowed(SidecarAgentLevelPrompt, until)
		screen := openTestTeamAgents(t, ownerCtx, own, prompts, looks, closed)
		rows := "closed none, looks allowed ask open, prompts allowed ask open, own own"
		snapshot := screen.shows("", rows)
		if row := snapshot.Agents.Get(2); row.LevelId != SidecarAgentLevelPrompt || row.LimitText != sidecarUsdText(25_000_000_000) || row.UntilMillis != until.UnixMilli() || row.WorkId != SidecarAgentWorkWaits {
			t.Errorf("what was given: %+v", row)
		}
		if row := snapshot.Agents.Get(0); !row.Closed || row.WorkId != "" {
			t.Errorf("one that takes no requests: %+v", row)
		}
		for _, key := range []string{"own", "closed", "no such"} {
			screen.StartAsk(key)
			if ask := screen.shows("", rows).Ask; ask != nil {
				t.Fatalf("%s is asked for: %+v", key, ask)
			}
		}
		screen.StartAsk("looks")
		if ask := screen.shows("", rows).Ask; ask == nil || ask.LevelId != SidecarAgentLevelPrompt || ask.LevelIds.Len() != 1 || !ask.Replaces || ask.ReplacesUntilMillis != until.UnixMilli() {
			t.Fatalf("more than to look: %+v", ask)
		}
		screen.source.set(func(source *testTeamAgentsSource) { source.closed = true })
		screen.source.tell()
		snapshot = screen.shows("", "closed none, looks allowed open, prompts allowed open, own own")
		if snapshot.RulesId != SidecarTeamAgentRulesClosed || snapshot.Ask.CanSend {
			t.Fatalf("the rules allow none: %q, %+v", snapshot.RulesId, snapshot.Ask)
		}
		screen.SendAsk(snapshot.Ask.Id)
		screen.shows("", "closed none, looks allowed open, prompts allowed open, own own")
	})
}

// While a request for more waits, the row and the open session say what was given, not what is asked for. A request that was
// made after an earlier access ended says what became of it, and one from before is older than the end.
func TestSidecarTeamAgentsSayWhatWasGivenWhileMoreIsAsked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		now := time.Now()
		given := testTeamAgent("a", "Ana").allowed(SidecarAgentLevelLook, now.Add(24*time.Hour))
		asked := given.asked(sidecarTeamRequestPending, now.Add(48*time.Hour))
		screen := openTestTeamAgents(t, ownerCtx, asked)
		screen.source.set(func(source *testTeamAgentsSource) {
			source.useNow = &sidecarTeamAgentUseFact{stateId: SidecarAgentUseWaits, canSend: true}
		})
		screen.shows("", "a waiting open")
		screen.OpenUse("a")
		snapshot := screen.shows("", "a waiting open")
		for _, row := range []*SidecarTeamAgent{snapshot.Agents.Get(0), snapshot.Use.Agent} {
			if row.LevelId != SidecarAgentLevelLook || row.LimitText != "" || row.UntilMillis != given.given.untilMillis || !row.CanTakeBack || row.AnswerUntilMillis == 0 {
				t.Errorf("it says %+v", row)
			}
		}
		if snapshot.Use.CanSend {
			t.Error("who may only look can give tasks")
		}
		for _, c := range []struct {
			askedAt time.Time
			shown   string
		}{{now.Add(-time.Hour), "a denied ask"}, {now.Add(-3 * time.Hour), "a ended ask"}} {
			over := testTeamAgent("a", "Ana").allowed(SidecarAgentLevelLook, now.Add(-2*time.Hour)).asked(sidecarTeamRequestDenied, now.Add(time.Hour))
			over.request.atMillis = c.askedAt.UnixMilli()
			screen.source.set(func(source *testTeamAgentsSource) { source.agents = []*sidecarTeamAgentFact{over} })
			screen.source.tell()
			screen.shows("", c.shown)
		}
	})
}

// Every state that a request can come to while the screen is open, and access that ends while it is shown.
func TestSidecarTeamAgentsSayWhatBecameOfARequest(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		agent := testTeamAgent("a", "Ana")
		now := time.Now()
		screen := openTestTeamAgents(t, ownerCtx, agent.asked(sidecarTeamRequestPending, now.Add(time.Hour)))
		screen.shows("", "a waiting")
		say := func(fact *sidecarTeamAgentFact, shown string) {
			t.Helper()
			screen.source.set(func(source *testTeamAgentsSource) { source.agents = []*sidecarTeamAgentFact{fact} })
			screen.source.tell()
			screen.shows("", shown)
		}
		landing := agent.asked(sidecarTeamRequestApproved, now.Add(24*time.Hour))
		landing.request.landing = true
		say(landing, "a approved")
		say(agent.asked(sidecarTeamRequestApproved, now.Add(24*time.Hour)).allowed(SidecarAgentLevelPrompt, now.Add(24*time.Hour)), "a allowed ask open")
		say(agent.asked(sidecarTeamRequestApproved, now.Add(24*time.Hour)), "a ended ask")
		say(agent.asked(sidecarTeamRequestDenied, now.Add(24*time.Hour)), "a denied ask")
		say(agent.asked(sidecarTeamRequestExpired, now.Add(-time.Hour)), "a expired ask")
		// both run out while the screen shows them, before their state is read
		say(agent.asked(sidecarTeamRequestPending, now.Add(20*time.Minute)), "a waiting")
		time.Sleep(20 * time.Minute)
		screen.shows("", "a expired ask")
		say(agent.allowed(SidecarAgentLevelLook, time.Now().Add(20*time.Minute)), "a allowed ask open")
		time.Sleep(20 * time.Minute)
		screen.shows("", "a ended ask")
	})
}

// A teammate's session: a task goes once, nothing sends it again after no answer came, and the text of an answer is there
// once it was sent.
func TestSidecarTeamAgentsUse(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		until := time.Now().Add(24 * time.Hour)
		agent := testTeamAgent("a", "Ana").allowed(SidecarAgentLevelPrompt, until)
		const row = "a allowed ask open"
		screen := openTestTeamAgents(t, ownerCtx, agent, testTeamAgent("b", "Ana"))
		const rows = row + ", b none ask"
		screen.shows("", rows)
		screen.OpenUse("b")
		if screen.shows("", rows).Use != nil {
			t.Fatal("a session that wasn't given is open")
		}
		screen.source.set(func(source *testTeamAgentsSource) {
			source.useNow = &sidecarTeamAgentUseFact{stateId: SidecarAgentUseWaits, canSend: true}
		})
		screen.OpenUse("a")
		use := screen.shows("", rows).Use
		if use == nil || use.StateId != SidecarAgentUseWaits || !use.CanSend || use.CanStop || use.Answer != nil || use.Agent.PersonName != "Ana" {
			t.Fatalf("it is open: %+v", use)
		}
		screen.source.set(func(source *testTeamAgentsSource) {
			source.actDelay = 10 * time.Second
			source.acted = func(source *testTeamAgentsSource) {
				source.useNow = &sidecarTeamAgentUseFact{stateId: SidecarAgentUseWorks, canStop: true, answer: &SidecarTeamAgentAnswer{StateId: SidecarAgentAnswerWorking}}
			}
		})
		screen.SendTask(use.Id, "  ")
		screen.SendTask(use.Id+1, "for another opening")
		screen.SendTask(use.Id, " fix the build\n")
		screen.SendTask(use.Id, " fix the build\n")
		time.Sleep(time.Second)
		if sending := screen.GetSnapshot().Use; !sending.IsSending || sending.CanSend || sending.SentCount != 0 {
			t.Fatalf("while it is sent: %+v", sending)
		}
		taken := screen.shows(`task a "fix the build"`, rows)
		if use := taken.Use; use.SentCount != 1 || use.CanSend || !use.CanStop || use.StateId != SidecarAgentUseWorks || taken.Notice != nil {
			t.Fatalf("it was taken: %+v, %+v", use, taken.Notice)
		}
		screen.source.set(func(source *testTeamAgentsSource) { source.actDelay, source.acted = 0, nil })
		screen.StopTask(use.Id)
		screen.shows("stop a", rows)

		// its person reads the answer first: the page has none of it until it was sent
		for _, stateId := range []string{SidecarAgentAnswerWaiting, SidecarAgentAnswerNotSent, SidecarAgentAnswerSent} {
			answer := &SidecarTeamAgentAnswer{StateId: stateId}
			if stateId == SidecarAgentAnswerSent {
				answer.Text = "Fixed."
			}
			screen.source.set(func(source *testTeamAgentsSource) {
				source.useNow = &sidecarTeamAgentUseFact{stateId: SidecarAgentUseWaits, canSend: true, answer: answer}
			})
			screen.source.tell()
			if use := screen.shows("", rows).Use; use.Answer.StateId != stateId || use.Answer.Text != answer.Text {
				t.Fatalf("the answer: %+v", use.Answer)
			}
		}

		screen.source.set(func(source *testTeamAgentsSource) {
			source.actErr = &sidecarTeamProjectError{id: SidecarTeamProjectErrorUnsure}
		})
		screen.SendTask(use.Id, "again")
		unsure := screen.shows(`task a "again"`, rows)
		if unsure.Use.SentCount != 1 || unsure.Notice == nil || unsure.Notice.ActId != SidecarTeamAgentActTask || unsure.Notice.ErrorId != SidecarTeamProjectErrorUnsure {
			t.Fatalf("no answer came: %+v, %+v", unsure.Use, unsure.Notice)
		}
		time.Sleep(time.Hour)
		screen.shows("", rows)

		// its device doesn't answer, so nobody knows what it does
		screen.source.set(func(source *testTeamAgentsSource) { source.actErr, source.useErr = nil, context.DeadlineExceeded })
		screen.source.tell()
		if away := screen.shows("", rows).Use; away.StateId != SidecarAgentUseAway || away.CanSend {
			t.Fatalf("its device is away: %+v", away)
		}
		screen.SendTask(use.Id, "while it is away")
		screen.shows("", rows)
		// it is taken back meanwhile, and no longer in the list
		screen.source.set(func(source *testTeamAgentsSource) {
			source.useErr, source.agents = nil, []*sidecarTeamAgentFact{testTeamAgent("b", "Ana")}
		})
		screen.source.tell()
		screen.shows("", "b none ask")
		screen.SendTask(use.Id, "after the end")
		if over := screen.shows("", "b none ask").Use; over == nil || over.StateId != SidecarAgentUseEnded || over.CanSend || over.CanStop || over.Agent.Name != "Session a" {
			t.Fatalf("it is over: %+v", over)
		}
		screen.CloseUse()
		if screen.shows("", "b none ask").Use != nil {
			t.Fatal("it is still open")
		}
	})
}

// The person didn't give this computer's unlock before the session's device was reached. The page asks for it again as they
// press Retry or open the session again, and never by itself: ur asks for a few unlocks alone before it asks for none, the
// approvals' among them. Another failure is asked again as it was.
func TestSidecarTeamAgentsUseNotOpened(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		agent := testTeamAgent("a", "Ana").allowed(SidecarAgentLevelPrompt, time.Now().Add(24*time.Hour))
		const rows = "a allowed ask open"
		screen := openTestTeamAgents(t, ownerCtx, agent)
		screen.shows("", rows)
		// how often its device was asked for while an interval came up count times
		asked := func(count int) int {
			screen.source.set(func(source *testTeamAgentsSource) { source.useCount = 0 })
			for range count {
				screen.source.tell()
				screen.shows("", rows)
			}
			asked := 0
			screen.source.set(func(source *testTeamAgentsSource) { asked = source.useCount })
			return asked
		}
		screen.source.set(func(source *testTeamAgentsSource) {
			source.useErr = errors.Join(errSidecarTeamAgentNotOpened, errors.New("declined"))
		})
		screen.OpenUse("a")
		if use := screen.shows("", rows).Use; use == nil || use.StateId != SidecarAgentUseAway || use.CanSend {
			t.Fatalf("the person said no: %+v", use)
		}
		if count := asked(3); count != 0 {
			t.Fatalf("after their no the person was asked %d times more", count)
		}
		screen.source.set(func(source *testTeamAgentsSource) { source.useCount = 0 })
		screen.Refresh()
		screen.shows("", rows)
		screen.CloseUse()
		screen.OpenUse("a")
		screen.shows("", rows)
		screen.source.set(func(source *testTeamAgentsSource) {
			if source.useCount != 2 {
				t.Errorf("a Retry and an opening asked %d times", source.useCount)
			}
			source.useNow, source.useErr = &sidecarTeamAgentUseFact{stateId: SidecarAgentUseWaits, canSend: true}, nil
		})
		screen.Refresh()
		if use := screen.shows("", rows).Use; use.StateId != SidecarAgentUseWaits || !use.CanSend {
			t.Fatalf("the person said yes: %+v", use)
		}
		if count := asked(3); count != 3 {
			t.Errorf("the open session was asked %d times in 3 intervals", count)
		}
		screen.source.set(func(source *testTeamAgentsSource) { source.useErr = context.DeadlineExceeded })
		if count := asked(3); count != 3 {
			t.Errorf("a device that doesn't answer was asked %d times in 3 intervals", count)
		}
	})
}

// The person's yes ran out while the session was open, and what they press next is the first to ask for this computer's
// unlock anew. Their no to it is one to the page too, which else asks for the same at once as it reads the session again.
func TestSidecarTeamAgentsUseNotOpenedByAnAct(t *testing.T) {
	for _, act := range []struct {
		name  string
		press func(screen *testTeamAgentsScreen, useId int64)
		call  string
	}{
		{name: "a task", press: func(screen *testTeamAgentsScreen, useId int64) { screen.SendTask(useId, "fix it") }, call: `task a "fix it"`},
		{name: "a stop", press: func(screen *testTeamAgentsScreen, useId int64) { screen.StopTask(useId) }, call: "stop a"},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			agent := testTeamAgent("a", "Ana").allowed(SidecarAgentLevelPrompt, time.Now().Add(24*time.Hour))
			const rows = "a allowed ask open"
			screen := openTestTeamAgents(t, ownerCtx, agent)
			screen.source.set(func(source *testTeamAgentsSource) {
				source.useNow = &sidecarTeamAgentUseFact{stateId: SidecarAgentUseWorks, canSend: true, canStop: true}
				source.actErr = &sidecarTeamProjectError{id: SidecarTeamProjectErrorFailed, cause: errors.Join(errSidecarTeamAgentNotOpened, errors.New("declined"))}
			})
			screen.shows("", rows)
			screen.OpenUse("a")
			use := screen.shows("", rows).Use
			screen.source.set(func(source *testTeamAgentsSource) { source.useCount = 0 })
			act.press(screen, use.Id)
			refused := screen.shows(act.call, rows)
			for range 3 {
				screen.source.tell()
				screen.shows("", rows)
			}
			screen.source.set(func(source *testTeamAgentsSource) {
				if source.useCount != 0 {
					t.Errorf("after their no to %s the page asked %d times more", act.name, source.useCount)
				}
			})
			if refused.Notice == nil || refused.Notice.ErrorId != SidecarTeamProjectErrorFailed || refused.Use.StateId != SidecarAgentUseAway || refused.Use.CanSend {
				t.Errorf("their no to %s: %+v, %+v", act.name, refused.Notice, refused.Use)
			}
			screen.Refresh()
			if use := screen.shows("", rows).Use; use.StateId != SidecarAgentUseWorks || !use.CanSend || !use.CanStop {
				t.Errorf("after a Retry: %+v", use)
			}
		})
	}
}

// Who only looks sends nothing, and gives their access up after a question.
func TestSidecarTeamAgentsGiveUp(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		agent := testTeamAgent("a", "Ana").allowed(SidecarAgentLevelLook, time.Now().Add(24*time.Hour))
		screen := openTestTeamAgents(t, ownerCtx, agent)
		screen.source.set(func(source *testTeamAgentsSource) {
			// more than was given, as a device of another version might say
			source.useNow = &sidecarTeamAgentUseFact{stateId: SidecarAgentUseWorks, canSend: true, canStop: true}
		})
		screen.shows("", "a allowed ask open")
		screen.OpenUse("a")
		use := screen.shows("", "a allowed ask open").Use
		if use.CanSend || use.CanStop {
			t.Fatalf("who looks can give tasks: %+v", use)
		}
		screen.SendTask(use.Id, "do this")
		screen.StopTask(use.Id)
		screen.shows("", "a allowed ask open")
		screen.AskGiveUp("a")
		end := screen.shows("", "a allowed ask open").End
		if end == nil || !end.IsOwnAccess || end.PersonName != "Ana" {
			t.Fatalf("the question is %+v", end)
		}
		screen.source.set(func(source *testTeamAgentsSource) {
			source.acted = func(source *testTeamAgentsSource) { source.agents = []*sidecarTeamAgentFact{testTeamAgent("a", "Ana")} }
		})
		screen.ConfirmEnd(end.Id + 1)
		screen.ConfirmEnd(end.Id)
		screen.ConfirmEnd(end.Id)
		done := screen.shows("end access to a", "a none ask")
		if done.End != nil || done.Notice.ActId != SidecarTeamAgentActGiveUp || done.Notice.ErrorId != "" || done.Use.StateId != SidecarAgentUseEnded {
			t.Fatalf("given up: %+v, %+v", done.Notice, done.Use)
		}
	})
}

// An own session on this device, with ana's access to it.
func testTeamAgentPage(access ...*SidecarTeamAgentAccess) *sidecarTeamAgentPageFact {
	return &sidecarTeamAgentPageFact{name: "build", agentId: "b", harnessName: "URnetwork", here: true, offered: true, deviceName: "Laptop", access: access}
}

// The access part of an own session's page: it is shown and hidden, one person's access ends after a question, and any
// other device is told where.
func TestSidecarTeamAgentsPage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestTeamAgents(t, ownerCtx)
		ana := &SidecarTeamAgentAccess{Key: "ana's", PersonName: "Ana", DeviceName: "Phone", LevelId: SidecarAgentLevelPrompt, UntilMillis: 9, IsWorking: true}
		page := testTeamAgentPage(ana)
		screen.source.set(func(source *testTeamAgentsSource) { source.page = page })
		screen.shows("", "")
		screen.OpenPage("build")
		shown := screen.shows("", "").Page
		if shown.ReadId != SidecarReadContent || shown.Name != "build" || shown.AgentId != "b" || !shown.CanManage || !shown.CanShow || shown.Shown || shown.Access.Len() != 1 || !shown.Access.Get(0).IsWorking {
			t.Fatalf("the page is %+v", shown)
		}
		screen.SetShown(false)
		screen.shows("", "")
		screen.source.set(func(source *testTeamAgentsSource) {
			source.acted = func(source *testTeamAgentsSource) {
				now := *page
				now.shown = true
				source.page = &now
			}
		})
		screen.SetShown(true)
		screen.SetShown(true)
		if snapshot := screen.shows("show b true", ""); !snapshot.Page.Shown || snapshot.Page.IsChanging || snapshot.Notice.ActId != SidecarTeamAgentActShow {
			t.Fatalf("shown to the Team: %+v, %+v", snapshot.Page, snapshot.Notice)
		}

		screen.AskEnd("nobody's")
		screen.AskEnd("ana's")
		end := screen.shows("", "").End
		if end == nil || end.IsOwnAccess || end.PersonName != "Ana" || end.DeviceName != "Phone" {
			t.Fatalf("the question is %+v", end)
		}
		screen.CancelEnd()
		screen.ConfirmEnd(end.Id)
		screen.shows("", "")
		// no answer came: the access stands there until a reading says that it ended
		screen.source.set(func(source *testTeamAgentsSource) {
			source.acted, source.actErr = nil, &sidecarTeamProjectError{id: SidecarTeamProjectErrorUnsure}
		})
		screen.AskEnd("ana's")
		screen.ConfirmEnd(screen.shows("", "").End.Id)
		if unsure := screen.shows("end ana's", ""); unsure.Page.Access.Len() != 1 || unsure.Page.Access.Get(0).IsEnding || unsure.Notice.ErrorId != SidecarTeamProjectErrorUnsure {
			t.Fatalf("nobody answered: %+v, %+v", unsure.Page, unsure.Notice)
		}
		screen.source.set(func(source *testTeamAgentsSource) { source.page, source.actErr = testTeamAgentPage(), nil })
		screen.source.tell()
		if ended := screen.shows("", ""); ended.Page.Access.Len() != 0 || ended.Notice.ErrorId != "" || ended.Notice.PersonName != "Ana" {
			t.Fatalf("it had ended: %+v, %+v", ended.Page, ended.Notice)
		}

		// another maker's harness: a copy is worked on, which is said before it is shown, with the folder whose files it
		// gets, and what it got once it is
		screen.source.set(func(source *testTeamAgentsSource) {
			other := testTeamAgentPage()
			other.harnessName, other.copied, other.folder, other.copiedCount, other.leftOutCount = "Claude Code", true, "/work/docs", 7, 2
			source.page = other
			source.acted = func(source *testTeamAgentsSource) {
				now := *other
				now.shown = true
				source.page = &now
			}
		})
		screen.source.tell()
		if other := screen.shows("", "").Page; !other.CanShow || !other.IsCopied || other.HarnessName != "Claude Code" || other.Folder != "/work/docs" || other.CopiedFileCount != 0 || other.LeftOutFileCount != 0 {
			t.Fatalf("a session of another harness: %+v", other)
		}
		screen.SetShown(true)
		if other := screen.shows("show b true", "").Page; !other.Shown || !other.IsCopied || other.CopiedFileCount != 7 || other.LeftOutFileCount != 2 {
			t.Fatalf("its copy is shown: %+v", other)
		}
		// on another device of its person's nothing says where its files are
		screen.source.set(func(source *testTeamAgentsSource) {
			elsewhere := *source.page
			elsewhere.here = false
			source.page, source.acted = &elsewhere, nil
		})
		screen.source.tell()
		if other := screen.shows("", "").Page; !other.IsCopied || other.CanManage || other.Folder != "" {
			t.Fatalf("a session of another device: %+v", other)
		}
		// one that isn't open now can't be shown, and nothing is said of it; one that the rules let nobody ask for says so
		for reasonId, change := range map[string]func(source *testTeamAgentsSource){
			"":                     func(source *testTeamAgentsSource) { source.page.notOpen = true },
			SidecarAgentShowClosed: func(source *testTeamAgentsSource) { source.closed = true },
		} {
			screen.source.set(func(source *testTeamAgentsSource) {
				source.page, source.closed = testTeamAgentPage(ana), false
				change(source)
			})
			screen.source.tell()
			if other := screen.shows("", "").Page; other.CanShow || other.ShowReasonId != reasonId || other.Access.Len() != 1 {
				t.Fatalf("one that can't be shown now, %q: %+v", reasonId, other)
			}
			screen.SetShown(true)
			screen.shows("", "")
		}
		screen.source.set(func(source *testTeamAgentsSource) { source.closed = false })
		screen.source.set(func(source *testTeamAgentsSource) {
			elsewhere := testTeamAgentPage(ana)
			elsewhere.name, elsewhere.here = "far", false
			source.page = elsewhere
		})
		screen.OpenPage("far")
		if other := screen.shows("", "").Page; other.CanManage || other.CanShow || other.AnsweredOnName != "Laptop" || other.Access.Len() != 0 {
			t.Fatalf("another device's: %+v", other)
		}
		screen.source.set(func(source *testTeamAgentsSource) { source.page = nil })
		screen.OpenPage("none")
		if none := screen.shows("", "").Page; none.ReadId != SidecarReadUnavailable {
			t.Fatalf("nothing to say of it: %+v", none)
		}
		screen.OpenPage("")
		if screen.shows("", "").Page != nil {
			t.Fatal("the page is still open")
		}
	})
}

// What is sent is the very text that the person read: a press on a text that the session added to meanwhile sends nothing,
// one that can't be sent can only be kept, and each is decided once.
func TestSidecarTeamAgentsAnswerGoesOutByThePersonsWordAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		answerOf := func(text string) *SidecarTeamAgentWaitingAnswer {
			return &SidecarTeamAgentWaitingAnswer{
				Id: "1." + text, answerId: "1", digest: "digest of " + text, AgentName: "build", PersonName: "Ana", TaskText: "fix it", Text: text,
				UntilMillis: time.Now().Add(time.Hour).UnixMilli(), CanSend: true,
			}
		}
		answers := func(answers ...*SidecarTeamAgentWaitingAnswer) func(source *testTeamAgentsSource) {
			page := testTeamAgentPage()
			page.answers = answers
			return func(source *testTeamAgentsSource) { source.page = page }
		}
		screen := openTestTeamAgents(t, ownerCtx)
		screen.source.set(answers(answerOf("Done")))
		screen.OpenPage("build")
		read := screen.shows("", "").Page.Answers.Get(0)
		if read.Text != "Done" || read.TaskText != "fix it" || !read.CanSend || read.IsSending {
			t.Fatalf("it waits: %+v", read)
		}
		screen.source.set(answers(answerOf("Done, and more")))
		screen.source.tell()
		screen.shows("", "")
		screen.SendAnswer(read.Id)
		stale := screen.shows("", "")
		if stale.Notice == nil || stale.Notice.ErrorId != SidecarTeamProjectErrorGone || stale.Page.Answers.Get(0).Text != "Done, and more" {
			t.Fatalf("a press on the earlier text: %+v", stale.Notice)
		}
		// once it was sent, the page's next reading is without it
		screen.source.set(func(source *testTeamAgentsSource) { source.actDelay, source.acted = 10*time.Second, answers() })
		now := stale.Page.Answers.Get(0).Id
		screen.SendAnswer(now)
		screen.SendAnswer(now)
		screen.KeepAnswer(now)
		time.Sleep(time.Second)
		if sending := screen.GetSnapshot().Page.Answers.Get(0); !sending.IsSending || sending.CanSend {
			t.Fatalf("while it is sent: %+v", sending)
		}
		sent := screen.shows("answer 1 digest of Done, and more true", "")
		if sent.Page.Answers.Len() != 0 || sent.Notice.ActId != SidecarTeamAgentActAnswerSend || sent.Notice.ErrorId != "" || sent.Notice.PersonName != "Ana" {
			t.Fatalf("it was sent: %+v", sent.Notice)
		}

		long, late := answerOf("too long"), answerOf("late")
		long.BlockedId, long.CanSend = SidecarAgentBlockedLong, false
		late.answerId, late.UntilMillis = "2", time.Now().Add(-time.Minute).UnixMilli()
		screen.source.set(func(source *testTeamAgentsSource) { source.actDelay, source.acted = 0, nil })
		screen.source.set(answers(long, late))
		screen.source.tell()
		page := screen.shows("", "").Page
		if page.Answers.Get(0).CanSend || page.Answers.Get(1).CanSend || page.Answers.Get(1).BlockedId != SidecarAgentBlockedEnded {
			t.Fatalf("neither can be sent: %+v, %+v", page.Answers.Get(0), page.Answers.Get(1))
		}
		screen.SendAnswer(long.Id)
		screen.SendAnswer(late.Id)
		screen.shows("", "")
		screen.KeepAnswer(long.Id)
		if kept := screen.shows("answer 1 digest of too long false", ""); kept.Notice.ActId != SidecarTeamAgentActAnswerKeep {
			t.Fatalf("it is kept: %+v", kept.Notice)
		}
	})
}

// A person who left, or signed in to another Team, reads nothing of this one and does nothing in it.
func TestSidecarTeamAgentsAreOfOneTeam(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestTeamAgents(t, ownerCtx, testTeamAgent("a", "Ana").allowed(SidecarAgentLevelPrompt, time.Now().Add(time.Hour)))
		screen.source.set(func(source *testTeamAgentsSource) {
			source.useNow = &sidecarTeamAgentUseFact{stateId: SidecarAgentUseWaits, canSend: true}
		})
		screen.shows("", "a allowed ask open")
		screen.StartAsk("a")
		screen.OpenUse("a")
		opened := screen.shows("", "a allowed ask open")
		screen.member.leave()
		screen.SendAsk(opened.Ask.Id)
		screen.SendTask(opened.Use.Id, "do this")
		snapshot := screen.shows("", "")
		if snapshot.Ask != nil || snapshot.Use != nil || snapshot.Read.State != SidecarReadNotAllowed {
			t.Fatalf("after they left: %+v", snapshot)
		}
	})
}

// The list with nothing, one, a hundred and thousands, searched and by person; what one harness has stands together.
func TestSidecarTeamAgentsAtEverySize(t *testing.T) {
	for _, size := range []int{0, 1, 100, 10000} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			agents := []*sidecarTeamAgentFact{}
			for i := range size {
				agent := testTeamAgent(fmt.Sprintf("%05d", i), fmt.Sprintf("Person %d", i%10))
				if i/10%2 == 1 {
					agent.harnessName = "Another"
				}
				agents = append(agents, agent)
			}
			screen := openTestTeamAgents(t, ownerCtx, agents...)
			sidecarViewSettle()
			snapshot := screen.app.read()
			pageCount := defaultSidecarTeamAgentsSettings().PageCount
			if snapshot.AgentCount != int64(size) || snapshot.Agents.Len() != min(size, pageCount) || snapshot.MoreAgents != (pageCount < size) || (snapshot.Read.State == SidecarReadEmpty) != (size == 0) {
				t.Fatalf("%d sessions: %d shown, %+v", size, snapshot.Agents.Len(), snapshot.Read)
			}
			if size < 100 {
				return
			}
			groups := []string{}
			for _, agent := range snapshot.Agents.getAll() {
				if len(groups) == 0 || groups[len(groups)-1] != agent.GroupKey {
					groups = append(groups, agent.GroupKey)
				}
			}
			if apart := slices.Clone(groups); len(slices.Compact(slices.Sorted(slices.Values(apart)))) != len(groups) {
				t.Fatalf("a harness has two headings: %q", groups)
			}
			screen.SetMember("member of Person 3")
			screen.SetQuery("another SESSION 00013")
			sidecarViewSettle()
			if snapshot := screen.app.read(); snapshot.MatchCount != 1 || snapshot.Agents.Get(0).Key != "00013" {
				t.Fatalf("searched: %d", snapshot.MatchCount)
			}
			screen.SetMember("")
			screen.SetQuery("")
			screen.LoadMore()
			sidecarViewSettle()
			if snapshot := screen.app.read(); snapshot.Agents.Len() != min(size, 2*pageCount) {
				t.Fatalf("more of them: %d", snapshot.Agents.Len())
			}
		})
	}
}
