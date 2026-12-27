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

	"github.com/urnetwork/sidecar"
)

// The bot's harness as a test says it, counting what is asked. Safe for concurrent use.
type testBotRunSource struct {
	stateLock sync.Mutex
	calls     []string

	openErr    error
	agentList  []*sidecarBotRunAgent
	modelList  *sidecarBotRunModels
	active     *sidecarBotRunActivity
	nanoUsd    int64
	firstReady bool
	// what each write answers, by its first word
	errs  map[string]error
	cost  *sidecarBotRunSwitch
	delay time.Duration
	// of a read of the sessions
	readDelay time.Duration
	watch     *sidecarBotRunWatch
}

func (self *testBotRunSource) set(change func(source *testBotRunSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testBotRunSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testBotRunSource) told() *sidecarBotRunWatch {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.watch
}

// Counts a call, waits as the test says, and answers its error.
func (self *testBotRunSource) call(ctx context.Context, call string) error {
	self.stateLock.Lock()
	self.calls = append(self.calls, call)
	word, _, _ := strings.Cut(call, " ")
	err, delay := self.errs[word], self.delay
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return err
		}
	}
	return err
}

func (self *testBotRunSource) open(ctx context.Context) error {
	self.set(func(source *testBotRunSource) { source.calls = append(source.calls, "open") })
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.openErr
}

func (self *testBotRunSource) setForeground(foreground bool) {
	self.set(func(source *testBotRunSource) {
		source.calls = append(source.calls, fmt.Sprint("foreground ", foreground))
	})
}

func (self *testBotRunSource) follow(ctx context.Context, watch *sidecarBotRunWatch) {
	self.set(func(source *testBotRunSource) { source.watch = watch })
}

func (self *testBotRunSource) agents(ctx context.Context) ([]*sidecarBotRunAgent, error) {
	self.stateLock.Lock()
	self.calls = append(self.calls, "agents")
	agents, delay := self.agentList, self.readDelay
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return nil, err
		}
	}
	return agents, nil
}

func (self *testBotRunSource) models(ctx context.Context) (*sidecarBotRunModels, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "models")
	return self.modelList, nil
}

func (self *testBotRunSource) activity(ctx context.Context) (*sidecarBotRunActivity, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "activity")
	return self.active, nil
}

func (self *testBotRunSource) balance(ctx context.Context) (int64, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "balance")
	return self.nanoUsd, nil
}

func (self *testBotRunSource) firstPass(ctx context.Context, agentId string, runId string) (bool, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "first "+agentId+" "+runId)
	return self.firstReady, nil
}

func (self *testBotRunSource) start(ctx context.Context, spec *sidecarBotRunSpec, text string) (string, error) {
	call := fmt.Sprintf("start %q %s %q %t %q", spec.model, spec.task, spec.fallback, spec.singleAttempt, text)
	if err := self.call(ctx, call); err != nil {
		return "", err
	}
	self.set(func(source *testBotRunSource) {
		source.agentList = append(source.agentList, testBotRunAgent("new", true))
	})
	return "new", nil
}

func (self *testBotRunSource) send(ctx context.Context, agentId string, mode string, text string) error {
	return self.call(ctx, fmt.Sprintf("%s %s %q", mode, agentId, text))
}

func (self *testBotRunSource) stop(ctx context.Context, agentId string) error {
	return self.call(ctx, "stop "+agentId)
}

func (self *testBotRunSource) switchCost(ctx context.Context, agentId string, model string) (*sidecarBotRunSwitch, error) {
	if err := self.call(ctx, "cost "+agentId+" "+model); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.cost != nil {
		return self.cost, nil
	}
	return &sidecarBotRunSwitch{fromModel: "engy-glm-5.2-off", toModel: model, contextTokens: 12000, cachedPercent: 80, writeNanoUsd: 5, readNanoUsd: 1}, nil
}

func (self *testBotRunSource) setModel(ctx context.Context, agentId string, model string) error {
	if err := self.call(ctx, "model "+agentId+" "+model); err != nil {
		return err
	}
	self.set(func(source *testBotRunSource) {
		changed := *source.agentList[0]
		changed.model = model
		source.agentList = []*sidecarBotRunAgent{&changed}
	})
	return nil
}

func (self *testBotRunSource) compact(ctx context.Context, agentId string, focus string) error {
	return self.call(ctx, fmt.Sprintf("compact %s %q", agentId, focus))
}

func testBotRunAgent(agentId string, running bool) *sidecarBotRunAgent {
	return &sidecarBotRunAgent{
		agentId: agentId, runId: "run " + agentId, name: "Kite", model: "engy-glm-5.2-off", task: "chat",
		running: running, contextTokens: 29000, contextWindow: 32000,
	}
}

func testBotRunListed(provider string, efforts ...sidecar.InferEffort) *sidecar.InferModelsEntry {
	return &sidecar.InferModelsEntry{Provider: provider, Efforts: efforts}
}

func testBotRunModels() *sidecarBotRunModels {
	return &sidecarBotRunModels{
		entries: []*sidecarBotRunModelEntry{
			{name: "engy-glm-5.2-off", names: []string{"engy-glm-5.2-off", "engy-glm-5.2-high", "engy-glm-5.2"}, listed: testBotRunListed("engy", "off", "high"), seen: SidecarBotModelSeenProvider, usable: true},
			{name: "tinfoil-gpt-oss-120b-high", names: []string{"tinfoil-gpt-oss-120b-high"}, listed: testBotRunListed("tinfoil", "high"), seen: SidecarBotModelSeenTee, usable: true},
			{name: "qwen-4b", names: []string{"qwen-4b"}, seen: SidecarBotModelSeenDevice, usable: true, ready: true},
			{name: "harness/claude/opus", names: []string{"harness/claude/opus"}, attached: true, usable: true},
			{name: "engy-old", names: []string{"engy-old"}, listed: testBotRunListed("engy"), seen: SidecarBotModelSeenProvider},
		},
		picks:       map[string]string{"chat": "engy-glm-5.2-off", "build": "engy-glm-5.2-high+mentor:tinfoil-gpt-oss-120b-high"},
		recommended: "qwen-4b",
	}
}

type testBotRunListener struct {
	changed func()
}

func (self *testBotRunListener) BotRunChanged() {
	self.changed()
}

type testBotRunScreen struct {
	*SidecarBotRunViewController
	t      *testing.T
	source *testBotRunSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarBotRunSnapshot]
}

func openTestBotRun(t *testing.T, ownerCtx context.Context, set func(source *testBotRunSource)) *testBotRunScreen {
	source := &testBotRunSource{
		modelList: testBotRunModels(),
		active:    &sidecarBotRunActivity{agentCount: 2, wait: true},
		nanoUsd:   12_400_000_000,
		errs:      map[string]error{},
	}
	if set != nil {
		set(source)
	}
	member := &testSessionsMember{}
	self := &testBotRunScreen{
		SidecarBotRunViewController: newSidecarBotRunViewController(ownerCtx, source, member, defaultSidecarBotRunSettings()),
		t:                           t,
		source:                      source,
		member:                      member,
	}
	self.app = &sidecarTestApp[SidecarBotRunSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarBotRunSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarBotRunSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(&testBotRunListener{changed: self.app.changed})
	self.app.read()
	self.Start()
	sidecarViewSettle()
	return self
}

// Fails unless the source was asked calls since the last time, in any order of the reads made together.
func (self *testBotRunScreen) asked(calls string) *SidecarBotRunSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	// these two are read at once
	if asked := strings.ReplaceAll(self.source.take(), "balance, activity", "activity, balance"); asked != calls {
		self.t.Fatalf("the source was asked %q, not %q", asked, calls)
	}
	snapshot, _ := self.app.lastSnapshot()
	return snapshot
}

// The state now, whatever was asked for it.
func (self *testBotRunScreen) now() *SidecarBotRunSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	self.source.take()
	snapshot, _ := self.app.lastSnapshot()
	return snapshot
}

func (self *testBotRunScreen) say(text string) {
	self.SetDraft(text)
	self.Send()
}

func testBotNotice(snapshot *SidecarBotRunSnapshot) string {
	if snapshot.Notice == nil {
		return ""
	}
	return strings.TrimSpace(snapshot.Notice.Id + " " + snapshot.Notice.Text)
}

func TestSidecarBotRunOpensAndFillsItsPills(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, nil)
		snapshot := screen.now()
		if snapshot.Read.State != SidecarReadContent || snapshot.Session != nil || snapshot.CanSend || snapshot.AgentCount != 2 || !snapshot.AgentsWait ||
			!snapshot.HasBalance || snapshot.BalanceNanoUsd != 12_400_000_000 {
			t.Fatalf("it is %+v", *snapshot)
		}
		if model := snapshot.Model; model.Name != "engy-glm-5.2-off" || model.ShortName != "GLM-5.2" || model.Seen != SidecarBotModelSeenProvider || model.HoldReason != "" {
			t.Fatalf("the model is %+v", *model)
		}
		// a pair is shown by the model that works
		screen.SetTask("build")
		if model := screen.asked("models").Model; model.Name != "engy-glm-5.2-high" || model.ShortName != "GLM-5.2" {
			t.Fatalf("for a build it is %+v", *model)
		}
	})
}

func TestSidecarBotRunThatCannotOpenIsTriedAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, func(source *testBotRunSource) { source.openErr = errors.New("no") })
		screen.SetDraft("hello")
		screen.Send()
		if snapshot := screen.asked("open"); snapshot.Read.State != SidecarReadFailed || !snapshot.Read.CanRetry || snapshot.CanSend {
			t.Fatalf("it is %+v", *snapshot)
		}
		screen.source.set(func(source *testBotRunSource) { source.openErr = nil })
		screen.Retry()
		if snapshot := screen.now(); snapshot.Read.State != SidecarReadContent || !snapshot.CanSend || snapshot.Draft != "hello" {
			t.Fatalf("it is %+v", *snapshot)
		}
	})
}

// The first message starts a session on what the person chose, the ones after it steer the turn, wait for all the work
// or go to an agent that is idle, and the composer empties once a message was taken.
func TestSidecarBotRunSends(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, nil)
		screen.now()
		screen.SetFallback("qwen-4b")
		screen.SetSingleAttempt(true)
		screen.source.set(func(source *testBotRunSource) { source.delay = time.Second })
		screen.say(" build it ")
		// a second tap is not a second message
		screen.Send()
		time.Sleep(time.Second / 2)
		if snapshot := screen.app.read(); snapshot.SendingMode != SidecarBotSendStart || snapshot.CanSend || snapshot.Draft != " build it " {
			t.Fatalf("while it is sent it is %+v", *snapshot)
		}
		snapshot := screen.asked(`start "" chat "qwen-4b" true "build it", agents`)
		if snapshot.Session == nil || snapshot.Session.AgentId != "new" || !snapshot.Session.Running || snapshot.Draft != "" || snapshot.DraftVersion != 1 ||
			snapshot.SendingMode != "" || !snapshot.CanStop || snapshot.Next.Fallback != "" || snapshot.Next.SingleAttempt {
			t.Fatalf("it is %+v of %+v", *snapshot, snapshot.Session)
		}
		if session := snapshot.Session; session.ContextPercent != 90 || !session.ContextNearFull {
			t.Fatalf("its context is %+v", *session)
		}
		screen.source.set(func(source *testBotRunSource) { source.delay = 0 })
		screen.say("faster")
		screen.asked(`steer new "faster", agents`)
		screen.SetDraft("then ship")
		screen.Queue()
		screen.asked(`queue new "then ship", agents`)
		screen.StopTurn()
		screen.asked("stop new, agents")
		screen.source.set(func(source *testBotRunSource) {
			source.agentList = []*sidecarBotRunAgent{testBotRunAgent("new", false)}
		})
		screen.source.told().agents()
		screen.asked("agents")
		screen.StopTurn()
		screen.SetDraft("again")
		screen.Queue()
		screen.asked(`prompt new "again", agents`)
	})
}

// A session that the app's close cut off says so and goes on with a message of the person's, once. What the composer
// holds stays, and a session that was not cut off takes no such message.
func TestSidecarBotRunGoesOnAfterItWasCutOff(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		cut := testBotRunAgent("a1", false)
		cut.cutOff = true
		screen := openTestBotRun(t, ownerCtx, func(source *testBotRunSource) {
			source.agentList = []*sidecarBotRunAgent{cut, testBotRunAgent("a2", false)}
		})
		screen.now()
		screen.SetAgent("a2")
		if snapshot := screen.now(); snapshot.Session.CutOff || snapshot.CanGoOn {
			t.Fatalf("a session that was not cut off is %+v", *snapshot.Session)
		}
		screen.GoOn("Go on")
		screen.asked("")
		screen.SetAgent("a1")
		if snapshot := screen.now(); !snapshot.Session.CutOff || !snapshot.CanGoOn {
			t.Fatalf("the cut session is %+v, can go on %t", *snapshot.Session, snapshot.CanGoOn)
		}
		screen.SetDraft("a draft")
		screen.GoOn(" ")
		screen.source.set(func(source *testBotRunSource) {
			source.calls, source.delay = nil, time.Second
			source.agentList = []*sidecarBotRunAgent{testBotRunAgent("a1", true)}
		})
		screen.GoOn(" Go on ")
		// a second tap is not a second message
		screen.GoOn("Go on")
		time.Sleep(time.Second / 2)
		if snapshot := screen.app.read(); snapshot.SendingMode != SidecarBotSendPrompt || snapshot.CanGoOn {
			t.Fatalf("while it is sent: %q, can go on %t", snapshot.SendingMode, snapshot.CanGoOn)
		}
		snapshot := screen.asked(`prompt a1 "Go on", agents`)
		if snapshot.Session.CutOff || snapshot.CanGoOn || !snapshot.Session.Running || snapshot.Draft != "a draft" {
			t.Fatalf("once it goes on it is %+v, can go on %t, draft %q", *snapshot.Session, snapshot.CanGoOn, snapshot.Draft)
		}
	})
}

// A message that was refused stays in the composer with the reason. One whose answer was lost is said to be so, and is
// not sent again by itself.
func TestSidecarBotRunKeepsWhatWasNotTaken(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, func(source *testBotRunSource) {
			source.errs["start"] = errors.New("no credit\u202e")
			source.errs["prompt"] = errSidecarBotRunUnsure
			source.agentList = []*sidecarBotRunAgent{testBotRunAgent("a", false)}
		})
		screen.now()
		screen.say("hello")
		if snapshot := screen.asked(`start "" chat "" false "hello", agents`); testBotNotice(snapshot) != "send_failed no credit" || snapshot.Draft != "hello" || !snapshot.CanSend || snapshot.Session != nil {
			t.Fatalf("it is %+v with %q", *snapshot, testBotNotice(snapshot))
		}
		screen.SetDraft("hello there")
		if snapshot := screen.asked(""); snapshot.Notice != nil {
			t.Fatalf("after an edit it still says %q", testBotNotice(snapshot))
		}
		// a cause that the apps have words for has an id: what the core says is for a log
		for failedId, err := range map[string]error{
			SidecarBotFailedNotReady:  fmt.Errorf("%w: no config follower", sidecar.ErrHarnessConfigUnavailable),
			SidecarBotFailedNoVault:   sidecar.ErrHarnessConfigNoVault,
			SidecarBotFailedPickModel: sidecar.ErrInferPickRequired,
			"":                        errors.New("no credit"),
		} {
			screen.source.set(func(source *testBotRunSource) { source.errs["start"] = err })
			screen.Send()
			if snapshot := screen.now(); snapshot.Notice == nil || snapshot.Notice.Id != SidecarBotNoticeSendFailed || snapshot.Notice.FailedId != failedId || snapshot.Draft != "hello there" {
				t.Fatalf("%v is said as %+v", err, snapshot.Notice)
			}
		}
		screen.source.set(func(source *testBotRunSource) { source.errs["start"] = &sidecarReadError{offline: true} })
		screen.Send()
		if snapshot := screen.now(); testBotNotice(snapshot) != SidecarBotNoticeSendOffline {
			t.Fatalf("offline it says %q", testBotNotice(snapshot))
		}
		screen.SetAgent("a")
		synctest.Wait()
		screen.Send()
		if snapshot := screen.asked(`agents, prompt a "hello there", agents`); testBotNotice(snapshot) != SidecarBotNoticeSendUnsure || snapshot.Draft != "hello there" {
			t.Fatalf("it is %+v with %q", *snapshot, testBotNotice(snapshot))
		}
	})
}

// What is typed while a message is on its way is not lost with it, and an answer for a session that is not shown any
// more changes nothing of the one that is.
func TestSidecarBotRunAnAnswerIsForWhatWasSent(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, func(source *testBotRunSource) {
			source.delay = time.Second
			source.errs["prompt"] = errors.New("no")
			source.agentList = []*sidecarBotRunAgent{testBotRunAgent("a", false), testBotRunAgent("b", false)}
		})
		screen.SetAgent("a")
		screen.now()
		screen.say("one")
		time.Sleep(time.Second / 2)
		screen.SetDraft("one more")
		screen.SetAgent("b")
		if snapshot := screen.now(); snapshot.Notice != nil || snapshot.Draft != "one more" || snapshot.Session.AgentId != "b" || !snapshot.CanSend {
			t.Fatalf("it is %+v with %q", *snapshot, testBotNotice(snapshot))
		}
	})
}

func TestSidecarBotRunAMessageThatIsTooLongIsKeptAndNotSent(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, nil)
		screen.now()
		text := strings.Repeat("a", 16*1024+7)
		screen.say(text)
		if snapshot := screen.asked(""); snapshot.DraftOverByteCount != 7 || snapshot.CanSend || snapshot.Draft != text {
			t.Fatalf("it is %d over", snapshot.DraftOverByteCount)
		}
	})
}

// The commands are the composer's alone: none reaches a model.
func TestSidecarBotRunCommands(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, func(source *testBotRunSource) {
			source.agentList = []*sidecarBotRunAgent{testBotRunAgent("a", false)}
		})
		screen.now()
		for text, commands := range map[string]string{
			"/": "new compact model open skills templates", "/s": "skills", " /MO": "model", "/x": "", "hello /": "", "/model ": "", "": "",
		} {
			screen.SetDraft(text)
			if shown := strings.Join(screen.now().Commands.getAll(), " "); shown != commands {
				t.Fatalf("for %q the commands are %q", text, shown)
			}
		}
		screen.say("/deploy now")
		if snapshot := screen.asked(""); testBotNotice(snapshot) != "unknown_command /deploy" || snapshot.Draft != "/deploy now" {
			t.Fatalf("it is %q with %q", snapshot.Draft, testBotNotice(snapshot))
		}
		screen.say("/open the plan")
		if snapshot := screen.asked(""); snapshot.Open == nil || *snapshot.Open != (SidecarBotRunOpen{Id: SidecarBotOpenFile, Text: "the plan"}) || snapshot.Draft != "" {
			t.Fatalf("it opens %+v", snapshot.Open)
		}
		screen.ScreenOpened()
		screen.say("/open")
		if snapshot := screen.asked(""); snapshot.Open == nil || *snapshot.Open != (SidecarBotRunOpen{Id: SidecarBotCommandOpen}) {
			t.Fatalf("alone it opens %+v", snapshot.Open)
		}
		screen.ScreenOpened()
		screen.SetDraft("/mod")
		screen.RunCommand(SidecarBotCommandModel)
		if snapshot := screen.asked(""); snapshot.Open == nil || snapshot.Open.Id != SidecarBotCommandModel || snapshot.Draft != "" || snapshot.Commands.Len() != 0 {
			t.Fatalf("it opens %+v", snapshot.Open)
		}
		screen.ScreenOpened()
		screen.say("/compact")
		if snapshot := screen.asked(""); testBotNotice(snapshot) != SidecarBotNoticeNoSession || snapshot.Open != nil {
			t.Fatalf("with no session it says %q", testBotNotice(snapshot))
		}
		screen.say("/model tinfoil-gpt-oss-120b-high")
		if snapshot := screen.asked(""); testBotNotice(snapshot) != "next_model tinfoil-gpt-oss-120b-high" || snapshot.Model.ShortName != "gpt-oss-120b" {
			t.Fatalf("it says %q", testBotNotice(snapshot))
		}
		screen.say("/model engy-old")
		if snapshot := screen.asked(""); testBotNotice(snapshot) != "unknown_model engy-old" {
			t.Fatalf("it says %q", testBotNotice(snapshot))
		}
		screen.SetAgent("a")
		screen.asked("agents")
		screen.say("/NEW")
		if snapshot := screen.asked(""); snapshot.Session != nil {
			t.Fatalf("it is still %+v", *snapshot.Session)
		}
	})
}

// A session's model changes only at the cost that was shown for exactly that change.
func TestSidecarBotRunAModelChangeShowsItsCostFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, func(source *testBotRunSource) {
			source.agentList = []*sidecarBotRunAgent{testBotRunAgent("a", false)}
		})
		screen.SetAgent("a")
		screen.now()
		screen.ChooseModel("qwen-4b")
		change := screen.asked("cost a qwen-4b").ModelChange
		if change.State != SidecarBotModelChangeReady || change.WriteNanoUsd != 5 || change.ReadNanoUsd != 1 || change.CachedPercent != 80 || change.ContextTokens != 12000 {
			t.Fatalf("it is %+v", *change)
		}
		screen.ConfirmModel(change.Version - 1)
		screen.asked("")
		screen.CancelModel()
		screen.ConfirmModel(change.Version)
		if snapshot := screen.asked(""); snapshot.ModelChange != nil {
			t.Fatalf("it is still %+v", *snapshot.ModelChange)
		}
		// the price of another change is none
		screen.source.set(func(source *testBotRunSource) { source.cost = &sidecarBotRunSwitch{toModel: "engy-old"} })
		screen.ChooseModel("qwen-4b")
		if change = screen.asked("cost a qwen-4b").ModelChange; change.State != SidecarBotModelChangeFailed {
			t.Fatalf("it is %+v", *change)
		}
		screen.source.set(func(source *testBotRunSource) { source.cost = nil })
		screen.ChooseModel("qwen-4b")
		change = screen.asked("cost a qwen-4b").ModelChange
		screen.ConfirmModel(change.Version)
		screen.ConfirmModel(change.Version)
		if snapshot := screen.asked("model a qwen-4b, agents"); snapshot.ModelChange != nil || snapshot.Model.Name != "qwen-4b" || snapshot.Model.Seen != SidecarBotModelSeenDevice {
			t.Fatalf("it is %+v with %+v", *snapshot.Model, snapshot.ModelChange)
		}
	})
}

// A session attached from another harness takes no message, and a model of this device is offered only while the models
// say that it can run. Choosing it sends nothing.
func TestSidecarBotRunAnAttachedSessionIsNoModel(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, func(source *testBotRunSource) {
			source.modelList.picks = map[string]string{"chat": "harness/claude/opus"}
		})
		screen.now()
		screen.say("a secret")
		snapshot := screen.asked("")
		if snapshot.Model.HoldReason != SidecarBotHoldReview || snapshot.Model.LocalModel != "qwen-4b" || snapshot.CanSend || snapshot.Draft != "a secret" {
			t.Fatalf("it is %+v", *snapshot.Model)
		}
		screen.ChooseModel("harness/claude/opus")
		screen.ChooseModel("attached+abc")
		if snapshot = screen.asked(""); testBotNotice(snapshot) != "unknown_model attached+abc" {
			t.Fatalf("it says %q", testBotNotice(snapshot))
		}
		// the file went meanwhile
		screen.source.set(func(source *testBotRunSource) {
			models := testBotRunModels()
			models.picks = map[string]string{"chat": "harness/claude/opus"}
			models.entries[2].ready = false
			models.tierOff = true
			source.modelList = models
		})
		screen.ChooseLocalModel("qwen-4b")
		if snapshot = screen.asked("models"); snapshot.Model.HoldReason != SidecarBotHoldTierOff || snapshot.Model.LocalModel != "" {
			t.Fatalf("it is %+v", *snapshot.Model)
		}
		screen.source.set(func(source *testBotRunSource) {
			models := testBotRunModels()
			models.picks = map[string]string{"chat": "harness/claude/opus"}
			source.modelList = models
		})
		screen.source.told().models()
		screen.asked("models")
		screen.ChooseLocalModel("qwen-4b")
		if snapshot = screen.asked("models"); snapshot.Model.Name != "qwen-4b" || snapshot.Model.HoldReason != "" || snapshot.Draft != "a secret" || !snapshot.CanSend {
			t.Fatalf("it is %+v", *snapshot.Model)
		}
	})
}

func TestSidecarBotRunCompacts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, func(source *testBotRunSource) {
			source.agentList = []*sidecarBotRunAgent{testBotRunAgent("a", true)}
			source.errs["compact"] = sidecar.ErrHarnessNothingToCompact
			source.delay = time.Second
		})
		screen.SetAgent("a")
		screen.now()
		screen.say("/compact the plan")
		if compact := screen.asked("agents").Compact; compact.State != SidecarBotCompactBusy || compact.Focus != "the plan" || compact.ContextTokens != 29000 {
			t.Fatalf("while it works it is %+v", *compact)
		}
		screen.Compact("the plan")
		screen.source.set(func(source *testBotRunSource) { source.agentList = []*sidecarBotRunAgent{testBotRunAgent("a", false)} })
		screen.source.told().agents()
		screen.asked("agents")
		screen.Compact("the plan ")
		screen.Compact("the plan ")
		time.Sleep(time.Second / 2)
		if compact := screen.app.read().Compact; compact.State != SidecarBotCompactCompacting {
			t.Fatalf("it is %+v", *compact)
		}
		if compact := screen.asked(`compact a "the plan", agents`).Compact; compact.State != SidecarBotCompactReady || !compact.Failed || compact.FailedId != SidecarBotFailedNothingToCompact {
			t.Fatalf("it is %+v", *compact)
		}
		screen.source.set(func(source *testBotRunSource) { delete(source.errs, "compact") })
		screen.Compact("")
		if snapshot := screen.asked(`compact a "", agents`); snapshot.Compact != nil {
			t.Fatalf("it is still %+v", *snapshot.Compact)
		}
		empty := testBotRunAgent("a", false)
		empty.contextTokens = 0
		screen.source.set(func(source *testBotRunSource) { source.agentList = []*sidecarBotRunAgent{empty} })
		screen.OpenCompact()
		if compact := screen.asked("agents").Compact; compact.State != SidecarBotCompactEmpty {
			t.Fatalf("with nothing in it it is %+v", *compact)
		}
	})
}

// The person is told of a first result once, and only as the run's own card says.
func TestSidecarBotRunTellsOfAFirstResultOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, nil)
		screen.now()
		screen.source.told().firstPass("a", "run")
		if snapshot := screen.asked("first a run"); snapshot.FirstPass != nil {
			t.Fatalf("it tells of %+v", *snapshot.FirstPass)
		}
		screen.source.set(func(source *testBotRunSource) { source.firstReady = true })
		screen.source.told().firstPass("a", "run")
		screen.source.told().firstPass("a", "run")
		if snapshot := screen.asked("first a run"); snapshot.FirstPass == nil || *snapshot.FirstPass != (SidecarBotRunFirstPass{AgentId: "a", RunId: "run"}) {
			t.Fatal("it does not tell")
		}
		screen.FirstPassTold("a", "run")
		screen.source.told().firstPass("a", "run")
		if snapshot := screen.asked(""); snapshot.FirstPass != nil {
			t.Fatal("it tells again")
		}
	})
}

func TestSidecarBotRunASessionThatClosedEnds(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, func(source *testBotRunSource) {
			source.agentList = []*sidecarBotRunAgent{testBotRunAgent("a", true)}
		})
		screen.SetAgent("a")
		screen.now()
		screen.source.set(func(source *testBotRunSource) { source.agentList = nil })
		screen.source.told().agents()
		screen.asked("agents")
		screen.say("hello")
		if snapshot := screen.asked(""); snapshot.Session.State != SidecarBotSessionEnded || snapshot.Session.Name != "Kite" || snapshot.Session.Running || snapshot.CanSend || snapshot.Draft != "hello" {
			t.Fatalf("it is %+v", *snapshot.Session)
		}
		screen.SetForeground(false)
		screen.SetForeground(true)
		screen.asked("foreground false, foreground true, activity, balance")
	})
}

// Another person's sign-in leaves nothing of this one's, the message that was being written among it.
func TestSidecarBotRunForgetsWhenTheMemberLeaves(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, func(source *testBotRunSource) {
			source.agentList = []*sidecarBotRunAgent{testBotRunAgent("a", false)}
		})
		screen.SetAgent("a")
		screen.SetDraft("a secret")
		screen.now()
		screen.member.leave()
		screen.Send()
		screen.source.told().agents()
		if snapshot := screen.asked(""); snapshot.Read.State != SidecarReadNotAllowed || snapshot.Session != nil || snapshot.Draft != "" || snapshot.HasBalance || snapshot.CanSend {
			t.Fatalf("it is %+v", *snapshot)
		}
		screen.SetDraft("another")
		if snapshot := screen.asked(""); snapshot.Draft != "" {
			t.Fatalf("it holds %q", snapshot.Draft)
		}
	})
}

// Typing draws nothing but what it means, and a burst of news is one read of each kind at a time.
func TestSidecarBotRunCosts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestBotRun(t, ownerCtx, func(source *testBotRunSource) {
			source.agentList = []*sidecarBotRunAgent{testBotRunAgent("a", true)}
		})
		screen.SetAgent("a")
		screen.now()
		calls := screen.app.calls()
		for i := range 1000 {
			screen.SetDraft(strings.Repeat("a", i+1))
			sidecarViewSettle()
		}
		if told := screen.app.calls() - calls; told != 1 {
			t.Fatalf("a thousand letters are %d changes", told)
		}
		calls = screen.app.calls()
		screen.source.set(func(source *testBotRunSource) { source.readDelay = time.Second })
		for range 1000 {
			screen.source.told().agents()
		}
		screen.asked("agents, agents")
		if told := screen.app.calls() - calls; told != 0 {
			t.Fatalf("a thousand events that change nothing are %d changes", told)
		}
		if _, byteCount := screen.app.lastSnapshot(); 4096 < byteCount {
			t.Fatalf("the snapshot is %d bytes", byteCount)
		}
	})
}
