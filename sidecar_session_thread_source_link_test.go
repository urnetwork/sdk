//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_session_thread_source_link_test.go -- the thread of a session on another
// device: its text is one, to the first message, however much that device let go of
// and however late the vault is.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarTestLinkDevice  = "device:e9fdc6f6-4d5a-49b4-b24c-3aa26b879a2c"
	sidecarTestLinkEnclave = "enclave:mail"
)

// The other device, as this one's daemon reaches it, and the member's vault, which
// has the first entries of the run's record that were sent to it. The thread is what
// happens there.
type sidecarTestLinkHost struct {
	sidecarBackend
	thread *sidecarTestThread

	lock      sync.Mutex
	harnessId string
	// its events up to here are gone
	goneCount int
	// its version refuses a watch from the first event once that is gone, and doesn't
	// say where events begin
	isOld bool
	// the session is not there, no more, or nothing answers
	hasNoSession bool
	isDown       bool
	// how long it takes to open a session
	openAfter   time.Duration
	reach       string
	rosterState string
	// why the enclave stopped, "" where its cards can't be read
	stopCause string

	// whose device it is, how often they were asked for the permission to open it, why they were asked in vain, and
	// whether it stands
	memberId    sidecar.Id
	askedCount  int
	permitError string
	isPermitted bool

	views map[string]*sidecarTestLinkView
	// where each watch that was served was asked to begin: "now", or after an event
	asked []string
	// "prompt <text>" and the like, and how often a session was opened
	commands  []string
	openCount int
	// what is told to the agent arrives, and the link brings no answer
	losesAnswers bool

	// the entries that the vault has, all of them when below 0, and those of them that
	// this device has read
	sentCount  int
	hereCount  int
	hasNoVault bool

	// how often the person redacted a value, by which this device's own views of the session are drawn again, and an event
	// as the list shows it then
	redactedCount int
	shown         func(event *sidecar.HarnessEvent) *sidecar.HarnessEvent
}

type sidecarTestLinkView struct {
	joined   bool
	watching bool
	next     int
	dialogs  int
	redrawn  int
}

func newSidecarTestLinkHost(t *testing.T, harnessId string) *sidecarTestLinkHost {
	return &sidecarTestLinkHost{
		thread:      newSidecarTestThread(t),
		harnessId:   harnessId,
		reach:       "allowed",
		rosterState: map[bool]string{true: "reachable", false: "running"}[strings.HasPrefix(harnessId, "device:")],
		memberId:    sidecar.NewId(),
		views:       map[string]*sidecarTestLinkView{},
		sentCount:   -1,
	}
}

func (self *sidecarTestLinkHost) set(change func(host *sidecarTestLinkHost)) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change(self)
}

func (self *sidecarTestLinkHost) network() string { return "example" }

func (self *sidecarTestLinkHost) agent() sidecar.HarnessManageAgent {
	agentId, _ := sidecar.ParseId(sidecarTestThreadAgentId)
	runId, _ := sidecar.ParseId(sidecarTestThreadRunId)
	return sidecar.HarnessManageAgent{Id: agentId, Run: runId, Status: sidecar.AgentStateWorking}
}

// The events past next, each as the link brings it.
func (self *sidecarTestLinkHost) eventsFrom(next int, view *sidecarTestLinkView) (events []json.RawMessage) {
	self.thread.lock.Lock()
	defer self.thread.lock.Unlock()
	for i := next; i < len(self.thread.events) && i < next+64; i += 1 {
		event := sidecarTestJsonObject{}
		json.Unmarshal(self.thread.events[i], &event)
		event["agent"], event["seq"], event["enclave"] = sidecarTestThreadAgentId, i+1, self.harnessId
		if event["type"] == "ui_request" {
			// each link names a dialog its own way
			view.dialogs += 1
			event["id"] = fmt.Sprintf("%v of link %d", event["id"], self.openCount)
		}
		encoded, _ := json.Marshal(event)
		events = append(events, encoded)
	}
	return events
}

func (self *sidecarTestLinkHost) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if p, ok := params.(*sidecar.HarnessRemoteParams); ok && 0 < self.openAfter && (p.Operation == "join" || p.Operation == "attach") {
		time.Sleep(self.openAfter)
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	p, ok := params.(*sidecar.HarnessRemoteParams)
	refused := &sidecarControlError{Message: sidecar.ErrHarnessRpcRefused.Error()}
	if list, isList := result.(*sidecarEnclaveList); isList && method == "enclave.list" && self.stopCause != "" {
		name := strings.TrimPrefix(self.harnessId, "enclave:")
		list.Cards = []*sidecar.EnclaveSummary{{Name: "another", StopCause: "loss"}, {Name: name, StopCause: self.stopCause}}
		return nil
	}
	if !ok || method != sidecar.HarnessDaemonMethodRemote || ctx.Err() != nil {
		return refused
	}
	reply := result.(*sidecar.HarnessRemoteReply)
	if p.Operation == "list" {
		row := &sidecar.RemoteHarnessListEntry{RemoteHarnessView: sidecar.RemoteHarnessView{Id: self.harnessId, State: self.rosterState, Reach: self.reach}}
		if self.isDown {
			row.State = "not answering"
		} else if !self.hasNoSession {
			row.Agents = []sidecar.HarnessManageAgent{self.agent()}
		}
		reply.List = &sidecar.RemoteHarnessList{Harnesses: []*sidecar.RemoteHarnessListEntry{row}}
		return nil
	}
	view := self.views[p.View]
	if p.Operation == "unmanage" {
		delete(self.views, p.View)
		return nil
	}
	if p.Harness != self.harnessId || self.isDown || self.hasNoSession || self.reach != "allowed" || self.rosterState == "unavailable" {
		delete(self.views, p.View)
		return refused
	}
	agent := self.agent()
	if isDevice := strings.HasPrefix(self.harnessId, "device:"); p.View == "" && isDevice != (p.ExpectedMemberId != nil && *p.ExpectedMemberId == self.memberId) {
		return &sidecarControlError{Message: sidecar.ErrMemberTeamScopeRefused.Error()}
	} else if p.Operation == "join" && !self.isPermitted {
		return refused
	}
	switch p.Operation {
	case sidecar.HarnessRemotePermit:
		if !self.isPermitted {
			self.askedCount += 1
			if self.permitError != "" {
				return &sidecarControlError{Message: self.permitError}
			}
			self.isPermitted = true
		}
		return nil
	case "join", "attach":
		var body struct{ Session string }
		joined := p.Operation == "join"
		if json.Unmarshal(p.Body, &body) != nil || body.Session != agent.Run.String() || joined != strings.HasPrefix(self.harnessId, "device:") {
			return refused
		}
		self.openCount += 1
		handle := sidecar.NewId().String()
		self.views[handle] = &sidecarTestLinkView{joined: joined}
		reply.View, reply.Agent, reply.Agents, reply.Joined = handle, agent.Id.String(), []sidecar.HarnessManageAgent{agent}, joined
		return nil
	}
	if view == nil {
		return refused
	}
	reply.Joined = view.joined
	switch p.Operation {
	case "watch":
		options := &sidecar.HarnessWatchOptions{}
		if json.Unmarshal(p.Body, options) != nil || !slices.Equal(options.Agents, []string{agent.Id.String()}) || view.watching {
			return refused
		}
		after, asked := options.From[agent.Id.String()]
		start := int(after)
		switch {
		case !asked:
			start = func() int {
				self.thread.lock.Lock()
				defer self.thread.lock.Unlock()
				return len(self.thread.events)
			}()
		case after == 0 && !self.isOld:
			start = self.goneCount
		case after == 0 && 0 < self.goneCount && view.joined:
			return &sidecarControlError{Message: sidecar.ErrHarnessRemoteOutdated.Error()}
		case start < self.goneCount:
			return refused
		}
		if !self.isOld {
			reply.Starts = map[string]uint64{agent.Id.String(): uint64(start)}
		}
		view.watching, view.next = true, start
		if asked {
			self.asked = append(self.asked, fmt.Sprint(after))
		} else {
			self.asked = append(self.asked, "now")
		}
	case "events":
		if view.watching {
			reply.Events = self.eventsFrom(view.next, view)
			view.next += len(reply.Events)
			if view.redrawn < self.redactedCount {
				view.redrawn = self.redactedCount
				redraw, _ := json.Marshal(sidecarTestJsonObject{"type": "redaction", "state": "redacted", "agent": sidecarTestThreadAgentId,
					"seq": view.next, "enclave": self.harnessId})
				reply.Events = append(reply.Events, redraw)
			}
		}
	case "command":
		command := &sidecar.HarnessRemoteCommand{}
		if json.Unmarshal(p.Body, command) != nil || view.joined && command.Mode != sidecar.HarnessRpcPrompt {
			return refused
		}
		self.commands = append(self.commands, strings.TrimSpace(command.Mode+" "+command.Text))
		if self.losesAnswers {
			return refused
		}
	case "respond_ui":
		if view.joined || view.dialogs == 0 {
			return refused
		}
		self.commands = append(self.commands, "answer")
	default:
		return refused
	}
	return nil
}

// The vault, as this device reads it.
func (self *sidecarTestLinkHost) page(ctx context.Context, request *sidecarThreadRecordRequest) (*sidecarThreadRecordPage, error) {
	thread, err := func() (*sidecarTestThread, error) {
		self.lock.Lock()
		defer self.lock.Unlock()
		self.thread.lock.Lock()
		defer self.thread.lock.Unlock()
		if self.hasNoVault {
			return nil, errSidecarTestThreadOffline
		}
		nodes := self.thread.runNodes[sidecarTestThreadRunId]
		if !request.localOnly {
			self.hereCount = self.sentCount
			if self.sentCount < 0 {
				self.hereCount = len(nodes)
			}
		}
		thread := newSidecarTestThread(self.thread.t)
		for runId, nodes := range self.thread.runNodes {
			thread.runNodes[runId] = nodes
		}
		thread.runNodes[sidecarTestThreadRunId] = nodes[:min(self.hereCount, len(nodes))]
		thread.runEnds = self.thread.runEnds
		return thread, nil
	}()
	if err != nil {
		return nil, err
	}
	return thread.page(ctx, request)
}

func (self *sidecarTestLinkHost) part(ctx context.Context, request *sidecarThreadPartRequest) (*sidecarThreadPart, error) {
	return self.thread.part(ctx, request)
}

// An app that opens the session, and its harness.
func (self *sidecarTestLinkHost) app(t *testing.T, ownerCtx context.Context, change func(settings *sidecarThreadSettings, listSettings *sidecarListSettings)) (*sidecarTestThreadApp, *SidecarHarness) {
	settings, listSettings := defaultSidecarThreadSettings(), defaultSidecarThreadListSettings()
	if change != nil {
		change(settings, listSettings)
	}
	harness := newSidecarHarnessOver(&sidecarComputeArgs{ctx: ownerCtx, remote: self}, nil, &sidecarHarnessHost{}, nil)
	source := &sidecarLinkThreadSource{
		record:    self,
		harnessId: self.harnessId,
		eventWait: settings.EventWait,
		callerOf: func() (*sidecarHarnessCaller, error) {
			caller := harness.caller()
			caller.member = &sidecarHarnessMember{id: self.memberId}
			return caller, nil
		},
		shown: self.shown,
	}
	return newSidecarTestThreadAppOf(t, openSidecarLinkThread(ownerCtx, source, sidecarTestThreadAgentId, sidecarTestThreadRunId, settings, listSettings, nil)), harness
}

func sidecarTestPass(wait time.Duration) {
	time.Sleep(wait)
	sidecarViewSettle()
}

// A session whose events are all there still is shown to its first message, and goes on
// as it is written. A joined one takes a prompt and nothing else, and says so. Closing
// the thread lets go of the session.
func TestSidecarLinkThreadIsLive(t *testing.T) {
	for _, harnessId := range []string{sidecarTestLinkDevice, sidecarTestLinkEnclave} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			joined := strings.HasPrefix(harnessId, "device:")
			host := newSidecarTestLinkHost(t, harnessId)
			thread := host.thread
			for i := range 3 {
				thread.exchange(i, 1)
			}
			app, harness := host.app(t, ownerCtx, nil)
			app.Start()
			sidecarTestPass(time.Second)
			checkSidecarTestLines(t, "as it opens", app.messages(), thread.texts)
			snapshot := app.GetSnapshot()
			if snapshot.Follow != SidecarThreadLive || snapshot.LinkErrorId != "" || snapshot.Incomplete || !snapshot.Running {
				t.Errorf("%s: %s %q, incomplete %t, running %t", harnessId, snapshot.Follow, snapshot.LinkErrorId, snapshot.Incomplete, snapshot.Running)
			}
			if can := *snapshot.Can; can != (SidecarThreadCan{Prompt: true, Steer: !joined, Stop: !joined, Answer: !joined, StopJob: !joined, TakeBack: !joined}) {
				t.Errorf("%s can %+v", harnessId, can)
			}
			thread.turn()
			thread.begin()
			for _, word := range []string{"one ", "two ", "three"} {
				thread.write(word)
				sidecarTestPass(2 * sidecarThreadLinkInterval)
				if lines := app.messages(); !strings.HasSuffix(lines[len(lines)-1], word) {
					t.Fatalf("after %q: %q", word, lines[len(lines)-1])
				}
			}
			thread.finish("one two three")
			sidecarTestPass(2 * sidecarThreadLinkInterval)
			checkSidecarTestLines(t, "as it is written", app.messages(), thread.texts)

			// a screen beside the thread has the plan by the same events
			events := harness.management().threadLogOf(sidecarTestThreadAgentId)
			if events == nil || events.Work().IsKnown || !events.Work().Running {
				t.Fatalf("%s: the events of the open thread, before any plan: %+v", harnessId, events)
			}
			thread.emit(json.RawMessage(sidecarTestWork(sidecarTestThreadRunId, 1, 1, sidecarTestStep("s1", "doing"))))
			sidecarTestPass(2 * sidecarThreadLinkInterval)
			if work := events.Work(); !work.IsKnown || work.Update.Revision != 1 || work.Update.Work.Goal != "Fix the test" {
				t.Errorf("%s: the plan is %+v", harnessId, work)
			}

			if err := harness.Prompt(sidecarTestThreadAgentId, "go on"); err != nil {
				t.Error(err)
			}
			if err := harness.Steer(sidecarTestThreadAgentId, "no, that"); (err == nil) == joined {
				t.Errorf("%s: steer: %v", harnessId, err)
			}
			want := []string{"prompt go on"}
			if !joined {
				want = append(want, "steer no, that")
			}
			app.Close()
			sidecarTestPass(time.Second)
			host.set(func(host *sidecarTestLinkHost) {
				if !slices.Equal(host.commands, want) || len(host.views) != 0 || host.openCount != 1 {
					t.Errorf("%s: commands %q, %d views, opened %d times", harnessId, host.commands, len(host.views), host.openCount)
				}
			})
			if harness.management().threadLogOf(sidecarTestThreadAgentId) != nil {
				t.Errorf("%s: the events of a thread that closed are held", harnessId)
			}
			if harness.Prompt(sidecarTestThreadAgentId, "later") == nil || harness.managedId(sidecarTestThreadAgentId) == false {
				t.Error("a prompt after the thread closed went somewhere")
			}
		})
	}
}

// A screen tells the agent something without waiting for it, and shows what became of it: that it arrived, that nothing was
// sent, or that nobody knows. What failed is never sent again by itself.
func TestSidecarLinkThreadTellsTheAgent(t *testing.T) {
	for _, harnessId := range []string{sidecarTestLinkDevice, sidecarTestLinkEnclave} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			joined := strings.HasPrefix(harnessId, "device:")
			host := newSidecarTestLinkHost(t, harnessId)
			host.thread.exchange(0, 1)
			if !joined {
				host.thread.emit(sidecarTestJsonObject{"type": "ui_request", "id": "ask", "method": "input", "title": "Name?"})
			}
			app, _ := host.app(t, ownerCtx, nil)
			app.source.(*sidecarLinkThreadSource).filesElsewhere = func() bool { return true }
			told := func(what string, want SidecarThreadTold, commands ...string) {
				t.Helper()
				sidecarTestPass(100 * time.Millisecond)
				if told := *app.GetSnapshot().Told; told != want {
					t.Errorf("%s, %s: %+v", harnessId, what, told)
				}
				host.set(func(host *sidecarTestLinkHost) {
					if !slices.Equal(host.commands, commands) {
						t.Errorf("%s, %s: the agent has %q", harnessId, what, host.commands)
					}
					host.commands = nil
				})
			}
			app.Start()
			sidecarTestPass(time.Second)
			told("before anything", SidecarThreadTold{})
			if app.GetSnapshot().FilesElsewhere != joined {
				t.Errorf("%s: files elsewhere %t", harnessId, !joined)
			}
			app.Say(SidecarThreadSayPrompt, " ")
			told("no text", SidecarThreadTold{})
			app.Say(SidecarThreadSayPrompt, "go on")
			synctest.Wait()
			if told := app.GetSnapshot().Told; !told.Sending && told.SentCount == 0 {
				t.Errorf("%s: as it is sent: %+v", harnessId, *told)
			}
			told("a prompt", SidecarThreadTold{SentCount: 1}, "prompt go on")

			// a joined session takes a prompt and nothing else
			app.Say(SidecarThreadSaySteer, "no, that")
			app.StopTurn()
			if joined {
				told("a steer and a stop", SidecarThreadTold{SentCount: 1, Failed: SidecarThreadToldStop, FailedId: SidecarThreadTellNotSent})
			} else {
				sidecarTestPass(100 * time.Millisecond)
				host.set(func(host *sidecarTestLinkHost) { slices.Sort(host.commands) })
				told("a steer and a stop", SidecarThreadTold{SentCount: 2}, "abort", "steer no, that")
				app.AnswerDialog("ask of link 9", `{"value":"Ada"}`)
				told("a dialog that does not wait", SidecarThreadTold{
					SentCount: 2, Failed: SidecarThreadToldAnswer, FailedId: SidecarThreadTellNotSent, RequestId: "ask of link 9"})
				app.AnswerDialog("ask of link 1", `{"value":"Ada"}`)
				told("a dialog", SidecarThreadTold{SentCount: 2}, "answer")
			}
			sentCount := app.GetSnapshot().Told.SentCount

			host.set(func(host *sidecarTestLinkHost) { host.losesAnswers = true })
			app.Say(SidecarThreadSayPrompt, "and then")
			unsure := SidecarThreadTold{SentCount: sentCount, Failed: SidecarThreadToldSay, FailedId: SidecarThreadTellUnsure}
			told("an answer that was lost", unsure, "prompt and then")
			sidecarTestPass(time.Minute)
			told("a minute later", unsure)

			host.set(func(host *sidecarTestLinkHost) { host.losesAnswers, host.isDown = false, true })
			sidecarTestPass(2 * time.Second)
			app.Say(SidecarThreadSayPrompt, "still there?")
			told("no link", SidecarThreadTold{SentCount: sentCount, Failed: SidecarThreadToldSay, FailedId: SidecarThreadTellNotSent})
			app.Close()
		})
	}
}

// A session that is longer than the other device keeps begins at what it has, and goes
// back to the first message once the vault has the rest. Until then the thread says
// that some is not here, and nothing is shown twice when it comes.
func TestSidecarLinkThreadMeetsTheVault(t *testing.T) {
	for _, harnessId := range []string{sidecarTestLinkDevice, sidecarTestLinkEnclave} {
		for _, goneCount := range []int{100, 103, 107, 111} {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				host := newSidecarTestLinkHost(t, harnessId)
				thread := host.thread
				thread.before(sidecarTestThreadRunId, 60)
				for i := range 30 {
					thread.exchange(i, i%3)
				}
				host.goneCount = goneCount
				host.sentCount = 20
				app, _ := host.app(t, ownerCtx, smallSidecarThread)
				app.Start()
				sidecarTestPass(time.Second)
				checkSidecarTestTail(t, "the first page", app, thread)
				lines, _ := app.scrollBack(t)
				if len(thread.texts) <= len(lines) || !app.GetSnapshot().Incomplete {
					t.Fatalf("%d of %d lines with the vault behind, incomplete %t", len(lines), len(thread.texts), app.GetSnapshot().Incomplete)
				}
				checkSidecarTestLines(t, "with the vault behind", lines, thread.newest(len(lines)))
				host.set(func(host *sidecarTestLinkHost) { host.sentCount = -1 })
				sidecarTestPass(2 * sidecarThreadVaultIntervalMax)
				app.GoToNewest()
				sidecarTestPass(time.Second)
				thread.exchange(30, 1)
				sidecarTestPass(time.Second)
				checkSidecarTestTail(t, "after the vault came", app, thread)
				lines, _ = app.scrollBack(t)
				checkSidecarTestLines(t, "the whole session", lines, thread.texts)
				if app.GetSnapshot().Incomplete {
					t.Error("still incomplete")
				}
				app.Close()
			})
		}
	}
}

// A message whose beginning is gone is not shown as if it were whole: it comes with its
// end, which has all of it.
func TestSidecarLinkThreadShowsNoHalfMessage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		host := newSidecarTestLinkHost(t, sidecarTestLinkEnclave)
		thread := host.thread
		thread.before(sidecarTestThreadRunId, 9)
		thread.turn()
		thread.begin()
		for i := range 10 {
			thread.write(fmt.Sprintf("part %d ", i))
		}
		host.goneCount = 6
		app, _ := host.app(t, ownerCtx, nil)
		app.Start()
		sidecarTestPass(time.Second)
		checkSidecarTestLines(t, "in the middle of a message", app.messages(), thread.texts)
		if !app.GetSnapshot().Running {
			t.Error("the agent is at work")
		}
		thread.write("part 10")
		sidecarTestPass(time.Second)
		checkSidecarTestLines(t, "more of the message", app.messages(), thread.texts)
		thread.finish("part 0 to 10, whole")
		sidecarTestPass(time.Second)
		checkSidecarTestLines(t, "its end", app.messages(), thread.texts)
		thread.exchange(1, 1)
		sidecarTestPass(2 * sidecarThreadVaultIntervalMax)
		lines, _ := app.scrollBack(t)
		checkSidecarTestLines(t, "after the next turn", lines, thread.texts)
		if app.GetSnapshot().Incomplete {
			t.Error("still incomplete")
		}
		app.Close()
	})
}

// A device of an earlier version is joined only as long as it has the first event, and
// says no more than that it needs an update. One that is managed is followed from now
// on.
func TestSidecarLinkThreadOfAnOlderDevice(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		host := newSidecarTestLinkHost(t, sidecarTestLinkDevice)
		host.isOld = true
		host.thread.exchange(0, 1)
		app, _ := host.app(t, ownerCtx, nil)
		app.Start()
		sidecarTestPass(time.Second)
		checkSidecarTestLines(t, "a short session", app.messages(), host.thread.texts)
		app.Close()
		host.goneCount = 3
		app, _ = host.app(t, ownerCtx, nil)
		app.Start()
		sidecarTestPass(time.Second)
		checkSidecarTestLines(t, "its record", app.messages(), host.thread.texts)
		if snapshot := app.GetSnapshot(); snapshot.LinkErrorId != SidecarThreadLinkOlder || snapshot.Follow != SidecarThreadRecorded || *snapshot.Can != (SidecarThreadCan{}) {
			t.Errorf("a longer one: %q %s %+v", snapshot.LinkErrorId, snapshot.Follow, *snapshot.Can)
		}
		app.Close()

		host = newSidecarTestLinkHost(t, sidecarTestLinkEnclave)
		host.isOld = true
		host.thread.exchange(0, 1)
		host.goneCount = 3
		app, _ = host.app(t, ownerCtx, nil)
		app.Start()
		sidecarTestPass(time.Second)
		host.thread.exchange(1, 1)
		sidecarTestPass(2 * sidecarThreadVaultIntervalMax)
		host.thread.exchange(2, 1)
		sidecarTestPass(time.Second)
		lines, _ := app.scrollBack(t)
		checkSidecarTestLines(t, "a managed one", lines, host.thread.texts)
		app.Close()
	})
}

// A joined session whose link is lost stays as it is and says so, and the person's
// Refresh goes on from there. One in an enclave is opened again by itself. Neither shows
// anything twice or leaves anything out, and a dialog can be answered on the new link.
func TestSidecarLinkThreadAfterTheLink(t *testing.T) {
	for _, harnessId := range []string{sidecarTestLinkDevice, sidecarTestLinkEnclave} {
		for _, goneCount := range []int{0, 60} {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				joined := strings.HasPrefix(harnessId, "device:")
				host := newSidecarTestLinkHost(t, harnessId)
				thread := host.thread
				for i := range 4 {
					thread.exchange(i, 1)
				}
				if !joined {
					thread.emit(sidecarTestJsonObject{"type": "ui_request", "id": "failure", "method": "select", "options": []string{"retry"}})
				}
				app, harness := host.app(t, ownerCtx, nil)
				app.Start()
				sidecarTestPass(time.Second)
				host.set(func(host *sidecarTestLinkHost) { host.isDown = true })
				sidecarTestPass(2 * time.Second)
				snapshot := app.GetSnapshot()
				follow, linkErrorId := SidecarThreadReconnecting, ""
				if joined {
					follow, linkErrorId = SidecarThreadEnded, SidecarThreadLinkNotAnswering
				}
				if snapshot.Follow != follow || snapshot.LinkErrorId != linkErrorId || *snapshot.Can != (SidecarThreadCan{}) {
					t.Fatalf("%s lost: %s %q %+v", harnessId, snapshot.Follow, snapshot.LinkErrorId, *snapshot.Can)
				}
				checkSidecarTestLines(t, "with no link", app.messages(), thread.texts)
				for i := range 6 {
					thread.exchange(4+i, 1)
				}
				host.set(func(host *sidecarTestLinkHost) { host.isDown, host.goneCount = false, goneCount })
				sidecarTestPass(20 * time.Second)
				if joined {
					if app.GetSnapshot().Follow != SidecarThreadEnded {
						t.Fatal("a joined session was joined again with nobody asking")
					}
					app.Refresh()
					sidecarTestPass(2 * sidecarThreadVaultIntervalMax)
				}
				if snapshot := app.GetSnapshot(); snapshot.Follow != SidecarThreadLive || snapshot.LinkErrorId != "" || snapshot.Incomplete {
					t.Fatalf("%s again: %s %q, incomplete %t", harnessId, snapshot.Follow, snapshot.LinkErrorId, snapshot.Incomplete)
				}
				lines, _ := app.scrollBack(t)
				lines = slices.DeleteFunc(lines, func(line string) bool { return strings.HasPrefix(line, "request ") })
				checkSidecarTestLines(t, "after the link", lines, thread.texts)
				if waiting := app.GetSnapshot().Waiting.getAll(); !joined && goneCount == 0 {
					if len(waiting) != 1 || waiting[0].Request.RequestId != "failure of link 2" {
						t.Fatalf("%d rows wait", len(waiting))
					}
					if err := harness.RespondUi("failure of link 2", `{"value":"retry"}`); err != nil {
						t.Fatal(err)
					}
					if harness.RespondUi("failure of link 1", `{"value":"retry"}`) == nil {
						t.Fatal("a dialog of the lost link was answered")
					}
				}
				app.Close()
			})
		}
	}
}

// The thread's source, and what the thread asks of it.
type sidecarTestCountedSource struct {
	sidecarThreadSource
	openCount atomic.Int64
	readCount atomic.Int64
}

func (self *sidecarTestCountedSource) open(ctx context.Context, agentId string, runId string) (*sidecarThreadStart, func(), error) {
	self.openCount.Add(1)
	return self.sidecarThreadSource.open(ctx, agentId, runId)
}

func (self *sidecarTestCountedSource) events(ctx context.Context, agentId string, after uint64, wait bool) (*sidecarThreadEvents, error) {
	self.readCount.Add(1)
	return self.sidecarThreadSource.events(ctx, agentId, after, wait)
}

// Two openings of a thread at once, as when it is hidden and shown again before the first answer came, have one link. No
// other one is left to follow the session.
func TestSidecarLinkThreadOpenedTwiceAtOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		host := newSidecarTestLinkHost(t, sidecarTestLinkEnclave)
		host.openAfter = time.Second
		host.thread.exchange(0, 1)
		app, harness := host.app(t, ownerCtx, nil)
		source := app.source
		releases := make(chan func(), 2)
		for range 2 {
			go func() {
				_, release, err := source.open(ownerCtx, sidecarTestThreadAgentId, sidecarTestThreadRunId)
				if err != nil {
					t.Error(err)
				}
				releases <- release
			}()
		}
		// a third is given up while it waits for its turn
		givenUp, cancel := context.WithTimeout(ownerCtx, host.openAfter/2)
		defer cancel()
		time.Sleep(time.Millisecond)
		if _, _, err := source.open(givenUp, sidecarTestThreadAgentId, sidecarTestThreadRunId); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("an opening that was given up: %v", err)
		}
		for range 2 {
			if release := <-releases; release != nil {
				defer release()
			}
		}
		sidecarTestPass(time.Second)
		host.set(func(host *sidecarTestLinkHost) {
			if len(host.views) != 1 || host.openCount != 1 {
				t.Errorf("%d links, opened %d times", len(host.views), host.openCount)
			}
		})
		if threads := harness.management().threads[sidecarTestThreadAgentId]; len(threads) != 1 {
			t.Errorf("%d threads follow the session", len(threads))
		}
		app.Close()
		sidecarTestPass(time.Second)
		host.set(func(host *sidecarTestLinkHost) {
			if len(host.views) != 0 {
				t.Errorf("%d links are left", len(host.views))
			}
		})
	})
}

// A thread that is to start again does so once for each time: the log answers every
// read at once until it has, so a thread that only read on would never rest.
func TestSidecarLinkThreadStartsAgainOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		host := newSidecarTestLinkHost(t, sidecarTestLinkEnclave)
		for i := range 4 {
			host.thread.exchange(i, 1)
		}
		app, harness := host.app(t, ownerCtx, nil)
		counted := &sidecarTestCountedSource{sidecarThreadSource: app.source}
		app.source = counted
		app.Start()
		sidecarTestPass(time.Second)
		log := harness.management().threadLogOf(sidecarTestThreadAgentId)
		if log == nil || counted.openCount.Load() != 1 {
			t.Fatalf("opened %d times", counted.openCount.Load())
		}
		for i := range 3 {
			openCount, readCount := counted.openCount.Load(), counted.readCount.Load()
			log.Restart()
			// shorter than a read waits for an event
			time.Sleep(time.Second)
			synctest.Wait()
			opened, read := counted.openCount.Load()-openCount, counted.readCount.Load()-readCount
			if opened != 1 || 4 < read {
				t.Errorf("restart %d: opened %d times, %d reads", i, opened, read)
			}
			checkSidecarTestLines(t, "after it started again", app.messages(), host.thread.texts)
		}
		app.Close()
	})
}

// A link that carries less than the agent says falls behind what the other side keeps,
// and ends. The second such link begins at the oldest event again, and any after it at
// the newest, so that the thread reaches the present, with the rest from the record. One
// that goes on where the last ended is not behind.
func TestSidecarLinkThreadOnASlowLink(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		host := newSidecarTestLinkHost(t, sidecarTestLinkEnclave)
		thread := host.thread
		thread.exchange(0, 1)
		app, _ := host.app(t, ownerCtx, nil)
		app.Start()
		sidecarTestPass(time.Second)
		next := 1
		lose := func(isBehind bool) {
			// what is said while no link is there, and is gone where it fell behind
			host.set(func(host *sidecarTestLinkHost) { host.isDown = true })
			sidecarTestPass(time.Second)
			for range 5 {
				thread.exchange(next, 1)
				next += 1
			}
			eventCount := func() int {
				thread.lock.Lock()
				defer thread.lock.Unlock()
				return len(thread.events)
			}()
			host.set(func(host *sidecarTestLinkHost) {
				host.isDown = false
				if isBehind {
					host.goneCount = eventCount - 2
				}
			})
			sidecarTestPass(2 * sidecarThreadVaultIntervalMax)
			// the next turn says where the events and the record meet
			thread.exchange(next, 1)
			next += 1
			sidecarTestPass(2 * sidecarThreadVaultIntervalMax)
			lines, _ := app.scrollBack(t)
			checkSidecarTestLines(t, fmt.Sprintf("after exchange %d", next-1), lines, thread.texts)
			app.GoToNewest()
			sidecarTestPass(time.Second)
		}
		for _, isBehind := range []bool{true, true, true, false, true, true} {
			lose(isBehind)
		}
		host.set(func(host *sidecarTestLinkHost) {
			for i, asked := range host.asked {
				if asked != "0" && asked != "now" {
					host.asked[i] = "on"
				}
			}
			if want := []string{"0", "0", "now", "now", "on", "0", "now"}; !slices.Equal(host.asked, want) {
				t.Errorf("the links began at %q, want %q", host.asked, want)
			}
		})
		app.Close()
	})
}

// Why there is no session to follow is told, beside its record where this device has
// one, and alone where it does not.
func TestSidecarLinkThreadSaysWhyThereIsNoLink(t *testing.T) {
	for want, change := range map[string]func(host *sidecarTestLinkHost){
		SidecarThreadLinkNotAnswering: func(host *sidecarTestLinkHost) { host.isDown = true },
		SidecarThreadLinkDenied:       func(host *sidecarTestLinkHost) { host.reach = "denied" },
		// its cards can't be read
		SidecarThreadLinkStopped: func(host *sidecarTestLinkHost) { host.rosterState = "unavailable" },
		SidecarThreadLinkStoppedCredit: func(host *sidecarTestLinkHost) {
			host.rosterState, host.stopCause = "unavailable", string(sidecar.EnclaveStopBalance)
		},
		SidecarThreadLinkStoppedHold: func(host *sidecarTestLinkHost) {
			host.rosterState, host.stopCause = "unavailable", SidecarBridgeStopHold
		},
		SidecarThreadLinkSessionEnded: func(host *sidecarTestLinkHost) { host.hasNoSession = true },
	} {
		for _, hasRecord := range []bool{true, false} {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				host := newSidecarTestLinkHost(t, sidecarTestLinkEnclave)
				host.thread.exchange(0, 1)
				host.hasNoVault = !hasRecord
				change(host)
				app, _ := host.app(t, ownerCtx, nil)
				app.Start()
				sidecarTestPass(time.Second)
				snapshot := app.GetSnapshot()
				if snapshot.LinkErrorId != want || *snapshot.Can != (SidecarThreadCan{}) {
					t.Errorf("%s: %q %+v", want, snapshot.LinkErrorId, *snapshot.Can)
				}
				if hasRecord {
					checkSidecarTestLines(t, want, app.messages(), host.thread.texts)
					if snapshot.Read.State != SidecarReadContent || snapshot.Follow != SidecarThreadRecorded {
						t.Errorf("%s: %s %s", want, snapshot.Read.State, snapshot.Follow)
					}
				} else if snapshot.Read.State != SidecarReadUnavailable || snapshot.Read.ErrorId != want || snapshot.List.Count != 0 {
					t.Errorf("%s with no record: %s %q", want, snapshot.Read.State, snapshot.Read.ErrorId)
				}
				host.set(func(host *sidecarTestLinkHost) {
					host.isDown, host.hasNoSession, host.reach, host.rosterState, host.hasNoVault = false, false, "allowed", "running", false
				})
				app.Refresh()
				sidecarTestPass(time.Second)
				checkSidecarTestLines(t, want+", then there", app.messages(), host.thread.texts)
				if snapshot := app.GetSnapshot(); snapshot.Follow != SidecarThreadLive || snapshot.LinkErrorId != "" {
					t.Errorf("%s, then there: %s %q", want, snapshot.Follow, snapshot.LinkErrorId)
				}
				app.Close()
			})
		}
	}
}

// The person is asked before a device's session is opened, once, and why it was not is told as that device's own reason
// and not as one that doesn't answer. Nobody is asked again until they try again.
func TestSidecarLinkThreadAsksForADevice(t *testing.T) {
	for want, permitError := range map[string]string{
		SidecarUnlockDeclined:        (&sidecar.HarnessLinkRefusal{Reason: sidecar.HarnessLinkUnlockPrefix + "declined"}).Error(),
		SidecarHarnessDeniedByPolicy: (&sidecar.HarnessLinkRefusal{Reason: sidecar.RemoteHarnessDeniedByPolicy}).Error(),
		SidecarReadNotAllowed:        sidecar.ErrMemberTeamScopeRefused.Error(),
		SidecarErrorUnsupported:      "harness.remote: the params do not decode",
	} {
		for _, hasRecord := range []bool{true, false} {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				host := newSidecarTestLinkHost(t, sidecarTestLinkDevice)
				host.thread.exchange(0, 1)
				host.hasNoVault, host.permitError = !hasRecord, permitError
				app, _ := host.app(t, ownerCtx, nil)
				app.Start()
				sidecarTestPass(time.Minute)
				snapshot := app.GetSnapshot()
				if snapshot.LinkErrorId != want || *snapshot.Can != (SidecarThreadCan{}) {
					t.Errorf("%s: %q %+v", want, snapshot.LinkErrorId, *snapshot.Can)
				}
				if hasRecord {
					checkSidecarTestLines(t, want, app.messages(), host.thread.texts)
				} else if snapshot.Read.State != SidecarReadUnavailable || snapshot.Read.ErrorId != want {
					t.Errorf("%s with no record: %s %q", want, snapshot.Read.State, snapshot.Read.ErrorId)
				}
				host.set(func(host *sidecarTestLinkHost) {
					if host.askedCount != 1 || host.openCount != 0 {
						t.Errorf("%s: asked %d times, opened %d times", want, host.askedCount, host.openCount)
					}
					host.hasNoVault, host.permitError = false, ""
				})
				app.Refresh()
				sidecarTestPass(time.Second)
				checkSidecarTestLines(t, want+", then permitted", app.messages(), host.thread.texts)
				if snapshot := app.GetSnapshot(); snapshot.Follow != SidecarThreadLive || snapshot.LinkErrorId != "" {
					t.Errorf("%s, then permitted: %s %q", want, snapshot.Follow, snapshot.LinkErrorId)
				}
				app.Stop()
				sidecarTestPass(2 * sidecarThreadLinkKeep)
				app.Start()
				sidecarTestPass(time.Second)
				host.set(func(host *sidecarTestLinkHost) {
					if host.askedCount != 2 || host.openCount != 2 {
						t.Errorf("%s, shown again: asked %d times, opened %d times", want, host.askedCount, host.openCount)
					}
				})
				app.Close()
			})
		}
	}
}

// A thread that is hidden for a moment keeps its link, and one that stays hidden lets go
// of it. Shown again it has all that happened meanwhile.
func TestSidecarLinkThreadWhileHidden(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		host := newSidecarTestLinkHost(t, sidecarTestLinkDevice)
		thread := host.thread
		app, _ := host.app(t, ownerCtx, nil)
		for i, hidden := range []time.Duration{sidecarThreadLinkKeep / 2, 2 * sidecarThreadLinkKeep} {
			thread.exchange(2*i, 1)
			app.Start()
			sidecarTestPass(2 * sidecarThreadLinkKeep)
			checkSidecarTestLines(t, "shown", app.messages(), thread.texts)
			app.Stop()
			thread.exchange(2*i+1, 1)
			time.Sleep(hidden)
			synctest.Wait()
			host.set(func(host *sidecarTestLinkHost) {
				if viewCount := 1 - i; len(host.views) != viewCount || host.openCount != 1 {
					t.Errorf("hidden for %s: %d views, opened %d times", hidden, len(host.views), host.openCount)
				}
			})
		}
		app.Start()
		sidecarTestPass(time.Second)
		checkSidecarTestLines(t, "shown again", app.messages(), thread.texts)
		app.Close()
		sidecarTestPass(time.Second)
		if host.set(func(host *sidecarTestLinkHost) { host.openCount = cmp.Or(len(host.views), host.openCount) }); host.openCount != 2 {
			t.Errorf("opened %d times", host.openCount)
		}
	})
}

// The plan opens over the thread of a session elsewhere, which is hidden then. As long as
// it reads what the link brings, the link stays and the plan goes on with the run. Once it
// is closed too, the link goes, and a thread that was read once doesn't stay for it.
func TestSidecarLinkThreadUnderAPlan(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		host := newSidecarTestLinkHost(t, sidecarTestLinkEnclave)
		thread := host.thread
		thread.exchange(0, 1)
		app, harness := host.app(t, ownerCtx, nil)
		read := func() *sidecar.HarnessLinkLog { return harness.management().threadLogOf(sidecarTestThreadAgentId) }
		check := func(what string, viewCount int, openCount int) {
			t.Helper()
			synctest.Wait()
			host.set(func(host *sidecarTestLinkHost) {
				if len(host.views) != viewCount || host.openCount != openCount {
					t.Errorf("%s: %d views, opened %d times", what, len(host.views), host.openCount)
				}
			})
		}
		app.Start()
		sidecarTestPass(time.Second)
		if read() == nil {
			t.Fatal("no events of the open thread")
		}
		app.Stop()
		// the plan asks twice a second, for longer than a thread that nothing reads is kept
		for range 5 * int(sidecarThreadLinkKeep/time.Second) * 2 {
			if read() == nil {
				t.Fatal("the link went while the plan was open")
			}
			time.Sleep(500 * time.Millisecond)
		}
		thread.emit(json.RawMessage(sidecarTestWork(sidecarTestThreadRunId, 1, 1, sidecarTestStep("s1", "doing"))))
		time.Sleep(5 * time.Second)
		if log := read(); log == nil || !log.Work().IsKnown {
			t.Fatal("the plan did not go on with the run")
		}
		check("while the plan is open", 1, 1)
		time.Sleep(2*sidecarThreadLinkKeep + time.Second)
		check("after the plan closed", 0, 1)
		if read() != nil {
			t.Error("the events of a link that went are held")
		}

		// read as it was shown, and by nothing since
		app.Start()
		sidecarTestPass(time.Second)
		read()
		app.Stop()
		time.Sleep(sidecarThreadLinkKeep + time.Second)
		check("hidden with no plan", 0, 2)
		app.Close()
	})
}
