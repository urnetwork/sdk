//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// The Team's sessions, and a teammate's request on Pending approvals, over ur daemon: each call as the daemon takes it, and
// its replies as the page has them.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The sessions come with the person's own access and request, and every act goes as the person's, a read as nobody's.
func TestSidecarTeamAgentsOverADaemon(t *testing.T) {
	ref, copiedRef := sidecar.TeamAgentRef{DeviceId: sidecar.NewId(), AgentId: sidecar.NewId()}, sidecar.TeamAgentRef{DeviceId: sidecar.NewId(), AgentId: sidecar.NewId()}
	memberId, requestId, ownId, answerId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	given := sidecar.TeamAgentGiven{GrantKey: "a1", Level: sidecar.TeamAgentLevelPrompt, UntilMillis: 9, LimitNanoUsd: 10_000_000_000}
	answers := map[string]any{
		sidecar.DaemonMethodTeamAgents: &sidecar.TeamAgents{Closed: true, CanChangeRules: true, Agents: []*sidecar.TeamAgent{nil, {
			TeamAgentRef: ref, Name: "build\u202e", HarnessName: "ur", DeviceName: "Laptop", MemberId: memberId, MemberName: "ana@example.com", Open: true,
			Given: &given, Work: sidecar.TeamAgentWorks,
			Request: &sidecar.TeamAgentRequest{RequestId: requestId, State: sidecar.DirectoryRequestApproved, Level: sidecar.TeamAgentLevelPrompt, LimitNanoUsd: 5, AccessUntilMillis: 9, Mine: true},
		}, {TeamAgentRef: copiedRef, Name: "docs", HarnessName: "claude", Copied: true, DeviceName: "Desk", Open: true}}},
		sidecar.DaemonMethodTeamAgentPage: &sidecar.TeamAgentPage{
			Name: "own", AgentId: ownId, HarnessName: "claude", Here: true, Offered: true, Shown: true, NotShown: sidecar.TeamAgentNotShownClosed,
			Copied: true, Folder: "/home/me/build", Copy: &sidecar.TeamAgentCopyMade{AgentId: sidecar.NewId(), AtMillis: 5, FileCount: 7, LeftOutCount: 2},
			Access: []*sidecar.TeamAgentAccess{nil, {TeamAgentGiven: given, MemberId: memberId, MemberName: "ana@example.com", SpentNanoUsd: 1, Works: true}},
			Answers: []*sidecar.TeamAgentWaitingAnswer{
				{AnswerId: answerId, AgentName: "own", DeviceName: "Phone", Task: "fix it", Text: "Done", Digest: "d1", UntilMillis: 9},
				{AnswerId: answerId, Text: "Do\u202ene", Digest: "d2"},
				{AnswerId: answerId, Text: "long", Digest: "d3", Blocked: sidecar.TeamAgentBlockedLong},
			},
		},
		sidecar.DaemonMethodTeamAgentUse: &sidecar.TeamAgentUse{TeamAgentRef: ref, Work: sidecar.TeamAgentWaits, CanSend: true, Held: sidecar.TeamAgentHeldLimit,
			// no text before it was sent, whatever a device says
			Answer: &sidecar.TeamAgentAnswer{State: sidecar.TeamAgentAnswerWaiting, Text: "early"}},
		sidecar.DaemonMethodTeamAgentAsk: &sidecar.DaemonTeamAgentAskReply{RequestId: requestId},
	}
	refusal := ""
	sent := map[string]map[string]any{}
	owner, daemon := testProjectsOverADaemon(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if !strings.HasPrefix(request.Method, "team.agents") {
			return nil, nil, false
		}
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Error(err)
		}
		params["confirmed"] = request.UrConfirmed
		sent[request.Method] = params
		if refusal != "" {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: refusal}, true
		}
		if answer := answers[request.Method]; answer != nil {
			return answer, nil, true
		}
		return map[string]any{}, nil, true
	})
	source := &sidecarTeamAgentsCoreSource{owner: owner, settings: defaultSidecarTeamAgentsSourceSettings()}
	reading, err := source.read(t.Context(), "own")
	if err != nil || len(reading.agents) != 2 || reading.page == nil || !reading.closed || !reading.canChangeRules {
		t.Fatalf("read %+v, %v", reading, err)
	}
	if fact := reading.agents[0]; fact.key != ref.String() || fact.name != "build" || fact.harnessName != "URnetwork" || fact.personName != "ana@example.com" ||
		fact.given.key != "a1" || fact.given.limitNanoUsd != 10_000_000_000 || fact.request.id != requestId.String() || !fact.request.mine ||
		fact.stateId(time.UnixMilli(1)) != SidecarTeamAgentAllowed || fact.workId != SidecarAgentWorkWorks || fact.copied {
		t.Errorf("a session: %+v", fact)
	}
	if fact := reading.agents[1]; fact.harnessName != "Claude Code" || !fact.copied || !fact.row(&sidecarTeamAgentsState{}, time.UnixMilli(1)).IsCopied {
		t.Errorf("one of another maker's harness: %+v", fact)
	}
	page := reading.page
	if page.agentId != ownId.String() || page.harnessName != "Claude Code" || !page.here || !page.shown || !page.notOpen || !page.copied || page.folder != "/home/me/build" || page.copiedCount != 7 || page.leftOutCount != 2 || len(page.access) != 1 || len(page.answers) != 3 {
		t.Fatalf("the page: %+v", page)
	}
	if access := page.access[0]; access.Key != "a1" || access.LevelId != SidecarAgentLevelPrompt || access.SpentText != sidecarUsdText(10_000_000) || !access.IsWorking {
		t.Errorf("who has access: %+v", access)
	}
	if answer := page.answers[0]; !answer.CanSend || answer.PersonName != "Phone" || answer.Text != "Done" || answer.TaskText != "fix it" || answer.answerId != answerId.String() || answer.digest != "d1" {
		t.Errorf("an answer: %+v", answer)
	}
	if page.answers[1].CanSend || page.answers[2].CanSend || page.answers[0].Id == page.answers[1].Id {
		t.Errorf("what isn't shown to the letter, and what is too long: %+v, %+v", page.answers[1], page.answers[2])
	}
	if params := sent[sidecar.DaemonMethodTeamAgentPage]; params["name"] != "own" || params["confirmed"] != false {
		t.Errorf("the read asks %v", params)
	}
	if use, err := source.use(t.Context(), ref.String()); err != nil || use.stateId != SidecarAgentUseWaits || !use.canSend || use.canStop || use.heldId != SidecarAgentHeldLimit ||
		use.answer.StateId != SidecarAgentAnswerWaiting || use.answer.Text != "" {
		t.Errorf("it is used: %+v, %v", use, err)
	}

	began := time.Now()
	if err := source.ask(t.Context(), sidecarTeamAgentAsking{key: ref.String(), levelId: SidecarAgentLevelPrompt, hours: 1, limitUsd: 25, reason: "why"}); err != nil {
		t.Fatal(err)
	}
	asked := sent[sidecar.DaemonMethodTeamAgentAsk]
	until, _ := asked["until_millis"].(float64)
	if asked["level"] != SidecarAgentLevelPrompt || asked["limit_nano_usd"] != float64(25_000_000_000) || asked["reason"] != "why" || asked["confirmed"] != true ||
		int64(until) < began.Add(time.Hour).UnixMilli() || time.Now().Add(time.Hour+time.Minute).UnixMilli() < int64(until) {
		t.Errorf("it asks %v", asked)
	}
	// a limit without work that costs, and work without a limit
	for _, asking := range []sidecarTeamAgentAsking{
		{key: ref.String(), levelId: SidecarAgentLevelPrompt, hours: 1},
		{key: ref.String(), levelId: SidecarAgentLevelLook, hours: 1, limitUsd: 5},
		{key: ref.String(), levelId: SidecarAgentLevelLook},
		{key: "no session", levelId: SidecarAgentLevelLook, hours: 1},
	} {
		delete(sent, sidecar.DaemonMethodTeamAgentAsk)
		if err := source.ask(t.Context(), asking); err == nil || sent[sidecar.DaemonMethodTeamAgentAsk] != nil {
			t.Errorf("%+v is asked: %v", asking, err)
		}
	}
	for method, act := range map[string]func() error{
		sidecar.DaemonMethodTeamAgentCancel: func() error { return source.takeBack(t.Context(), requestId.String()) },
		sidecar.DaemonMethodTeamAgentTask:   func() error { return source.task(t.Context(), ref.String(), "fix it") },
		sidecar.DaemonMethodTeamAgentStop:   func() error { return source.stop(t.Context(), ref.String()) },
		sidecar.DaemonMethodTeamAgentShow:   func() error { return source.setShown(t.Context(), ownId.String(), true) },
		sidecar.DaemonMethodTeamAgentEnd:    func() error { return source.end(t.Context(), "a1") },
		sidecar.DaemonMethodTeamAgentAnswer: func() error { return source.answer(t.Context(), answerId.String(), "d1", true) },
	} {
		if err := act(); err != nil {
			t.Errorf("%s: %v", method, err)
		}
		if params := sent[method]; params == nil || params["confirmed"] != true {
			t.Errorf("%s was sent %v", method, params)
		}
	}
	firstTaskId := sent[sidecar.DaemonMethodTeamAgentTask]["task_id"]
	if err := source.task(t.Context(), ref.String(), "fix it"); err != nil || firstTaskId == nil || sent[sidecar.DaemonMethodTeamAgentTask]["task_id"] == firstTaskId {
		t.Errorf("a second press isn't a task of its own: %v, %v", firstTaskId, err)
	}
	if answer := sent[sidecar.DaemonMethodTeamAgentAnswer]; answer["digest"] != "d1" || answer["send"] != true || sent[sidecar.DaemonMethodTeamAgentEnd]["grant_key"] != "a1" {
		t.Errorf("sent %v", sent)
	}

	refuse := func(text string) {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		refusal = text
	}
	for text, id := range map[string]string{
		sidecar.ErrTeamAgentRules.Error():         SidecarTeamAgentErrorRules,
		sidecar.ErrTeamAgentBusy.Error():          SidecarTeamAgentErrorBusy,
		sidecar.ErrTeamAgentLevel.Error():         SidecarTeamAgentErrorLevel,
		sidecar.ErrTeamAgentRequestLimit.Error():  SidecarTeamProjectErrorLimit,
		sidecar.ErrTeamAgentClosed.Error():        SidecarTeamProjectErrorClosed,
		sidecar.ErrTeamAgentElsewhere.Error():     SidecarTeamProjectErrorElsewhere,
		sidecar.ErrTeamAgentGone.Error():          SidecarTeamProjectErrorGone,
		sidecar.ErrTeamAgentAnswerBlocked.Error(): SidecarTeamProjectErrorGone,
		sidecar.ErrTeamAgentTaskUnsure.Error():    SidecarTeamProjectErrorUnsure,
		sidecar.ErrTeamAgentsNone.Error():         SidecarTeamProjectErrorOff,
		sidecar.ErrSidecarActPending.Error():      SidecarTeamProjectErrorUnsure,
		"something else":                          SidecarTeamProjectErrorFailed,
	} {
		refuse(text)
		if err := source.end(t.Context(), "a1"); sidecarTeamProjectErrorIdOf(err) != id {
			t.Errorf("%q is %q", text, sidecarTeamProjectErrorIdOf(err))
		}
	}
	refuse(sidecar.ErrTeamAgentGone.Error())
	if use, err := source.use(t.Context(), ref.String()); err != nil || use.stateId != SidecarAgentUseEnded {
		t.Errorf("access that ended: %+v, %v", use, err)
	}
	refuse(sidecar.ErrTeamAgentsNone.Error())
	if _, err := source.read(t.Context(), ""); err != errSidecarViewUnavailable {
		t.Errorf("a Team with none of it: %v", err)
	}
	if waiting, err := owner.waitingTeamAgentAnswers(t.Context()); err != nil || len(waiting) != 0 {
		t.Errorf("a Team with none of it has answers: %v, %v", waiting, err)
	}
}

// ur asks for this computer's unlock before the first link to a teammate's device and keeps the yes for the control session
// that asked. The app's other calls go on meanwhile, a page left while its session is asked costs no yes, and the list is
// read where the way is open. A no, and a page left while the person is asked, are told apart.
func TestSidecarTeamAgentsUseOnASessionOfItsOwn(t *testing.T) {
	ref, deniedRef := sidecar.TeamAgentRef{DeviceId: sidecar.NewId(), AgentId: sidecar.NewId()}, sidecar.TeamAgentRef{DeviceId: sidecar.NewId(), AgentId: sidecar.NewId()}
	owner, daemon := testProjectsOverADaemon(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodTeamAgents:
			return &sidecar.TeamAgents{}, nil, true
		case sidecar.DaemonMethodTeamAgentUse:
			if bytes.Contains(request.Params, []byte(deniedRef.DeviceId.String())) {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: (&sidecar.HarnessLinkRefusal{Reason: "unlock_declined"}).Error()}, true
			}
			return &sidecar.TeamAgentUse{TeamAgentRef: ref, Work: sidecar.TeamAgentWaits, CanSend: true}, nil, true
		case sidecar.DaemonMethodTeamAgentTask:
			return map[string]any{}, nil, true
		}
		return nil, nil, false
	})
	// each call's session, held where the test holds the method
	type asked struct {
		conn net.Conn
		held chan struct{}
	}
	calls := make(chan asked, 16)
	var holds atomic.Bool
	daemon.beforeAnswer = func(request testRemoteDaemonRequest, conn net.Conn) {
		if !strings.HasPrefix(request.Method, "team.agents") {
			return
		}
		call := asked{conn: conn, held: make(chan struct{})}
		held := holds.Load() && request.Method == sidecar.DaemonMethodTeamAgentUse
		calls <- call
		if held {
			select {
			case <-call.held:
			case <-t.Context().Done():
			}
		}
	}
	settings := defaultSidecarTeamAgentsSourceSettings()
	settings.ReadTimeout = testingScaled(5 * time.Second)
	source := &sidecarTeamAgentsCoreSource{owner: owner, settings: settings}
	use := func(ctx context.Context, ref sidecar.TeamAgentRef) chan error {
		ended := make(chan error, 1)
		go func() {
			fact, err := source.use(ctx, ref.String())
			if err == nil && fact.stateId != SidecarAgentUseWaits {
				err = errors.New(fact.stateId)
			}
			ended <- err
		}()
		return ended
	}

	holds.Store(true)
	first := use(t.Context(), ref)
	prompt := <-calls
	if _, err := source.read(t.Context(), ""); err != nil {
		t.Fatalf("while the person is asked, the app's other calls: %v", err)
	}
	if list := <-calls; list.conn == prompt.conn {
		t.Fatal("the app's one session waits for the person")
	}
	close(prompt.held)
	if err := <-first; err != nil {
		t.Fatalf("the way is open: %v", err)
	}

	if _, err := source.read(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if list := <-calls; list.conn != prompt.conn {
		t.Error("the list is read on another session than the one the way is open for")
	}

	// left while its session is asked
	ctx, leave := context.WithCancel(t.Context())
	left := use(ctx, ref)
	poll := <-calls
	leave()
	close(poll.held)
	if err := <-left; !errors.Is(err, context.Canceled) {
		t.Errorf("a page left: %v", err)
	}
	holds.Store(false)
	if err := source.task(t.Context(), ref.String(), "fix it"); err != nil {
		t.Error(err)
	}
	if task := <-calls; poll.conn != prompt.conn || task.conn != prompt.conn {
		t.Error("the person's yes was lost with a page they left")
	}

	if err := <-use(t.Context(), deniedRef); !errors.Is(err, errSidecarTeamAgentNotOpened) {
		t.Errorf("the person's no: %v", err)
	}
	if denied := <-calls; denied.conn != prompt.conn {
		t.Error("a no cost the yes to another device")
	}

	// left while the person is asked, which takes the prompt away
	holds.Store(true)
	ctx, leave = context.WithCancel(t.Context())
	left = use(ctx, deniedRef)
	<-calls
	leave()
	if err := <-left; err == nil || errors.Is(err, errSidecarTeamAgentNotOpened) {
		t.Errorf("a page left before the person answered: %v", err)
	}
}

// A session whose device is away answers without the device, so the person has not unlocked the way to it. Once it is back
// they are asked, and that call takes as long as they do beside the app's other calls.
func TestSidecarTeamAgentsUseOnceTheDeviceIsBack(t *testing.T) {
	ref := sidecar.TeamAgentRef{DeviceId: sidecar.NewId(), AgentId: sidecar.NewId()}
	var back atomic.Bool
	owner, daemon := testProjectsOverADaemon(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodTeamAgents:
			return &sidecar.TeamAgents{}, nil, true
		case sidecar.DaemonMethodTeamAgentUse:
			work := sidecar.TeamAgentAway
			if back.Load() {
				work = sidecar.TeamAgentWaits
			}
			return &sidecar.TeamAgentUse{TeamAgentRef: ref, Work: work}, nil, true
		}
		return nil, nil, false
	})
	prompts, answered := make(chan struct{}, 1), make(chan struct{})
	daemon.beforeAnswer = func(request testRemoteDaemonRequest, _ net.Conn) {
		if request.Method == sidecar.DaemonMethodTeamAgentUse && back.Load() {
			prompts <- struct{}{}
			select {
			case <-answered:
			case <-t.Context().Done():
			}
		}
	}
	settings := defaultSidecarTeamAgentsSourceSettings()
	settings.ReadTimeout = testingScaled(5 * time.Second)
	source := &sidecarTeamAgentsCoreSource{owner: owner, settings: settings}
	if fact, err := source.use(t.Context(), ref.String()); err != nil || fact.stateId != SidecarAgentUseAway {
		t.Fatalf("a device that is away: %+v, %v", fact, err)
	}
	back.Store(true)
	ended := make(chan error, 1)
	go func() {
		fact, err := source.use(t.Context(), ref.String())
		if err == nil && fact.stateId != SidecarAgentUseWaits {
			err = errors.New(fact.stateId)
		}
		ended <- err
	}()
	<-prompts
	if _, err := source.read(t.Context(), ""); err != nil {
		t.Errorf("while the person is asked for a device that is back, the app's other calls: %v", err)
	}
	close(answered)
	if err := <-ended; err != nil {
		t.Errorf("the way is open: %v", err)
	}
}

// The person's yes opened the way to a teammate's device that is away. Leaving its session, or asking anew, while its device
// is asked costs no yes, neither that one nor the one to another device.
func TestSidecarTeamAgentsUseOfADeviceThatIsAwayKeepsTheYes(t *testing.T) {
	near, away := sidecar.TeamAgentRef{DeviceId: sidecar.NewId(), AgentId: sidecar.NewId()}, sidecar.TeamAgentRef{DeviceId: sidecar.NewId(), AgentId: sidecar.NewId()}
	owner, daemon := testProjectsOverADaemon(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecar.DaemonMethodTeamAgentUse {
			return nil, nil, false
		}
		if bytes.Contains(request.Params, []byte(away.DeviceId.String())) {
			return &sidecar.TeamAgentUse{TeamAgentRef: away, Work: sidecar.TeamAgentAway, Opened: true}, nil, true
		}
		return &sidecar.TeamAgentUse{TeamAgentRef: near, Work: sidecar.TeamAgentWaits, Opened: true}, nil, true
	})
	conns, answers := make(chan net.Conn, 16), make(chan struct{})
	var holds atomic.Bool
	daemon.beforeAnswer = func(request testRemoteDaemonRequest, conn net.Conn) {
		if request.Method != sidecar.DaemonMethodTeamAgentUse {
			return
		}
		held := holds.Load()
		conns <- conn
		if held {
			select {
			case <-answers:
			case <-t.Context().Done():
			}
		}
	}
	source := &sidecarTeamAgentsCoreSource{owner: owner, settings: defaultSidecarTeamAgentsSourceSettings()}
	use := func(ctx context.Context, ref sidecar.TeamAgentRef, want string) net.Conn {
		t.Helper()
		if fact, err := source.use(ctx, ref.String()); err != nil || fact.stateId != want {
			t.Fatalf("%s: %+v, %v", want, fact, err)
		}
		return <-conns
	}
	opened := use(t.Context(), near, SidecarAgentUseWaits)
	if conn := use(t.Context(), away, SidecarAgentUseAway); conn != opened {
		t.Fatal("a second device is asked for on another session")
	}
	holds.Store(true)
	ctx, leave := context.WithCancel(t.Context())
	left := make(chan error, 1)
	go func() {
		_, err := source.use(ctx, away.String())
		left <- err
	}()
	<-conns
	leave()
	holds.Store(false)
	select {
	case err := <-left:
		t.Errorf("a page left while a device that is away is asked, which ends the session with the person's yes: %v", err)
	case <-time.After(testingScaled(100 * time.Millisecond)):
		// the call goes on until the daemon answers
		close(answers)
		if err := <-left; !errors.Is(err, context.Canceled) {
			t.Errorf("a page left: %v", err)
		}
	}
	for _, again := range []struct {
		ref  sidecar.TeamAgentRef
		want string
	}{{ref: away, want: SidecarAgentUseAway}, {ref: near, want: SidecarAgentUseWaits}} {
		if conn := use(t.Context(), again.ref, again.want); conn != opened {
			t.Errorf("%s: the person's yes was lost with the page of a session whose device is away", again.want)
		}
	}
}

// A lock of the daemon's keys ends the person's yes, so the next call asks them anew. Leaving the page takes that prompt off
// their screen as it does the first one, also where the app hears of the lock only once they are asked.
func TestSidecarTeamAgentsPromptAfterALockGoesWithItsPage(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("late=%t", late), func(t *testing.T) {
			ref := sidecar.TeamAgentRef{DeviceId: sidecar.NewId(), AgentId: sidecar.NewId()}
			owner, daemon := testProjectsOverADaemon(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
				if request.Method != sidecar.DaemonMethodTeamAgentUse {
					return nil, nil, false
				}
				return &sidecar.TeamAgentUse{TeamAgentRef: ref, Work: sidecar.TeamAgentWaits, Opened: true}, nil, true
			})
			var asks atomic.Bool
			prompts, answered := make(chan struct{}, 1), make(chan struct{})
			daemon.beforeAnswer = func(request testRemoteDaemonRequest, _ net.Conn) {
				if request.Method == sidecar.DaemonMethodTeamAgentUse && asks.Load() {
					prompts <- struct{}{}
					select {
					case <-answered:
					case <-t.Context().Done():
					}
				}
			}
			source := &sidecarTeamAgentsCoreSource{owner: owner, settings: defaultSidecarTeamAgentsSourceSettings()}
			if fact, err := source.use(t.Context(), ref.String()); err != nil || fact.stateId != SidecarAgentUseWaits {
				t.Fatalf("a session that waits: %+v, %v", fact, err)
			}
			backend := owner.remote.(*sidecarRemoteBackend)
			lock := func() {
				backend.stateLock.Lock()
				defer backend.stateLock.Unlock()
				backend.noteIdleWithLock(sidecarRemoteStateLocked, true)
			}
			if !late {
				lock()
			}
			asks.Store(true)
			ctx, leave := context.WithCancel(t.Context())
			left := make(chan error, 1)
			go func() {
				_, err := source.use(ctx, ref.String())
				left <- err
			}()
			<-prompts
			if late {
				lock()
			}
			leave()
			select {
			case err := <-left:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("a page left: %v", err)
				}
			case <-time.After(testingScaled(5 * time.Second)):
				t.Error("the prompt stands after its page was left")
				close(answered)
				<-left
			}
		})
	}
}

// A yes that ended is asked for anew on a way that was open. The list and the answers on Pending approvals are read meanwhile
// on the app's own session, and after a no the way isn't open any more.
func TestSidecarTeamAgentsReadBesideAPromptAskedAnew(t *testing.T) {
	ref := sidecar.TeamAgentRef{DeviceId: sidecar.NewId(), AgentId: sidecar.NewId()}
	var ended atomic.Bool
	owner, daemon := testProjectsOverADaemon(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodTeamAgents:
			return &sidecar.TeamAgents{}, nil, true
		case sidecar.DaemonMethodTeamAgentAnswers:
			return &sidecar.DaemonTeamAgentAnswersReply{}, nil, true
		case sidecar.DaemonMethodTeamAgentUse:
			if ended.Load() {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: (&sidecar.HarnessLinkRefusal{Reason: "unlock_declined"}).Error()}, true
			}
			return &sidecar.TeamAgentUse{TeamAgentRef: ref, Work: sidecar.TeamAgentWaits, Opened: true}, nil, true
		}
		return nil, nil, false
	})
	prompts, answered := make(chan struct{}, 1), make(chan struct{})
	daemon.beforeAnswer = func(request testRemoteDaemonRequest, _ net.Conn) {
		if request.Method == sidecar.DaemonMethodTeamAgentUse && ended.Load() {
			prompts <- struct{}{}
			select {
			case <-answered:
			case <-t.Context().Done():
			}
		}
	}
	settings := defaultSidecarTeamAgentsSourceSettings()
	settings.TurnWait = time.Millisecond
	source := &sidecarTeamAgentsCoreSource{owner: owner, settings: settings}
	if fact, err := source.use(t.Context(), ref.String()); err != nil || fact.stateId != SidecarAgentUseWaits {
		t.Fatalf("a session that waits: %+v, %v", fact, err)
	}
	_, remote := owner.viewBackends()
	if !owner.teamAgentsLinkHears(remote) {
		t.Fatal("after an answer the way isn't open")
	}
	ended.Store(true)
	refused := make(chan error, 1)
	go func() {
		_, err := source.use(t.Context(), ref.String())
		refused <- err
	}()
	<-prompts
	ctx, cancel := context.WithTimeout(t.Context(), testingScaled(5*time.Second))
	defer cancel()
	if _, err := source.read(ctx, ""); err != nil {
		t.Errorf("the list while the person is asked anew: %v", err)
	}
	if _, err := owner.waitingTeamAgentAnswers(ctx); err != nil {
		t.Errorf("the answers on Pending approvals while the person is asked anew: %v", err)
	}
	close(answered)
	if err := <-refused; !errors.Is(err, errSidecarTeamAgentNotOpened) {
		t.Errorf("the person's no: %v", err)
	}
	if owner.teamAgentsLinkHears(remote) {
		t.Error("after the person's no the way is still taken for open")
	}
}

// The open page asks the session's device again every few seconds, so one such question waits behind the prompt that a task
// brings once the yes ran out. The person's no is its answer too: they aren't asked twice for one press.
func TestSidecarTeamAgentsNoAnswersWhatWaitsBehindThePrompt(t *testing.T) {
	ref := sidecar.TeamAgentRef{DeviceId: sidecar.NewId(), AgentId: sidecar.NewId()}
	var ended atomic.Bool
	var asked atomic.Int64
	refusal := func() *sidecar.DaemonRpcError {
		return &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: (&sidecar.HarnessLinkRefusal{Reason: "unlock_declined"}).Error()}
	}
	owner, daemon := testProjectsOverADaemon(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodTeamAgentTask:
			return nil, refusal(), true
		case sidecar.DaemonMethodTeamAgentUse:
			if ended.Load() {
				asked.Add(1)
				return nil, refusal(), true
			}
			return &sidecar.TeamAgentUse{TeamAgentRef: ref, Work: sidecar.TeamAgentWaits, CanSend: true, Opened: true}, nil, true
		}
		return nil, nil, false
	})
	prompts, answered := make(chan struct{}, 1), make(chan struct{})
	daemon.beforeAnswer = func(request testRemoteDaemonRequest, _ net.Conn) {
		if request.Method == sidecar.DaemonMethodTeamAgentTask {
			prompts <- struct{}{}
			select {
			case <-answered:
			case <-t.Context().Done():
			}
		}
	}
	source := &sidecarTeamAgentsCoreSource{owner: owner, settings: defaultSidecarTeamAgentsSourceSettings()}
	if fact, err := source.use(t.Context(), ref.String()); err != nil || !fact.canSend {
		t.Fatalf("a session that waits: %+v, %v", fact, err)
	}
	ended.Store(true)
	sent, polled := make(chan error, 1), make(chan error, 1)
	go func() { sent <- source.task(t.Context(), ref.String(), "fix it") }()
	<-prompts
	go func() {
		_, err := source.use(t.Context(), ref.String())
		polled <- err
	}()
	_, remote := owner.viewBackends()
	link := owner.teamAgentsLinkOf(remote)
	testingForwardDirectoryUntil(t, "the page's question to wait behind the prompt", func() bool {
		link.stateLock.Lock()
		defer link.stateLock.Unlock()
		return len(link.waiting) == 1
	})
	close(answered)
	if err := <-sent; !errors.Is(err, errSidecarTeamAgentNotOpened) {
		t.Errorf("the task that the person said no to: %v", err)
	}
	if err := <-polled; !errors.Is(err, errSidecarTeamAgentNotOpened) || asked.Load() != 0 {
		t.Errorf("after the person's no the question that waited asked them %d times more: %v", asked.Load(), err)
	}
	if _, err := source.use(t.Context(), ref.String()); !errors.Is(err, errSidecarTeamAgentNotOpened) || asked.Load() != 1 {
		t.Errorf("a question after the no was asked %d times: %v", asked.Load(), err)
	}
}

// The person's no to this computer's unlock is told as what it is and not as a failure, for which they would try again: the
// task was not sent. A way that stayed shut for another reason is none of their doing.
func TestSidecarTeamAgentsNoToThePromptIsToldAsOne(t *testing.T) {
	ref := sidecar.TeamAgentRef{DeviceId: sidecar.NewId(), AgentId: sidecar.NewId()}
	for reason, want := range map[string]string{
		"unlock_declined":    SidecarTeamProjectErrorNotConfirmed,
		"unlock_timed_out":   SidecarTeamProjectErrorNotConfirmed,
		"unlock_unsupported": SidecarTeamProjectErrorFailed,
		"personal":           SidecarTeamProjectErrorFailed,
	} {
		owner, _ := testProjectsOverADaemon(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
			if request.Method != sidecar.DaemonMethodTeamAgentTask && request.Method != sidecar.DaemonMethodTeamAgentStop {
				return nil, nil, false
			}
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: (&sidecar.HarnessLinkRefusal{Reason: reason}).Error()}, true
		})
		source := &sidecarTeamAgentsCoreSource{owner: owner, settings: defaultSidecarTeamAgentsSourceSettings()}
		for act, err := range map[string]error{"a task": source.task(t.Context(), ref.String(), "fix it"), "a stop": source.stop(t.Context(), ref.String())} {
			if id := sidecarTeamProjectErrorIdOf(err); id != want || !errors.Is(err, errSidecarTeamAgentNotOpened) {
				t.Errorf("%s, %s: told as %q, not %q: %v", reason, act, id, want, err)
			}
		}
	}
}

// ur daemon as calls about teammates' sessions reach it: a session waits, and every act is done.
type testTeamAgentsWaits struct {
	sidecarBackend
	// how long each call was to be waited for
	waits []time.Duration
}

// See sidecarBackend.
func (self *testTeamAgentsWaits) call(ctx context.Context, _ string, _ any, _ bool, result any) error {
	until, ok := ctx.Deadline()
	if !ok {
		return errors.New("the call has no end")
	}
	self.waits = append(self.waits, time.Until(until))
	if use, ok := result.(*sidecar.TeamAgentUse); ok {
		use.Work = sidecar.TeamAgentWaits
	}
	return nil
}

// A yes to the computer's unlock ends after some hours, which the app doesn't hear, and with a lock, which it can hear of too
// late. So every call about a teammate's session leaves the person the time to answer, one on a way that was open too.
func TestSidecarTeamAgentsUseLeavesTimeToAnswerAgain(t *testing.T) {
	ref := sidecar.TeamAgentRef{DeviceId: sidecar.NewId(), AgentId: sidecar.NewId()}
	remote := &testTeamAgentsWaits{}
	settings := defaultSidecarTeamAgentsSourceSettings()
	settings.AskTimeout = 2 * time.Hour
	source := &sidecarTeamAgentsCoreSource{owner: &Sidecar{ctx: t.Context(), remote: remote}, settings: settings}
	for range 2 {
		if fact, err := source.use(t.Context(), ref.String()); err != nil || fact.stateId != SidecarAgentUseWaits {
			t.Fatalf("a session that waits: %+v, %v", fact, err)
		}
	}
	if err := errors.Join(source.task(t.Context(), ref.String(), "fix it"), source.stop(t.Context(), ref.String())); err != nil {
		t.Fatal(err)
	}
	if len(remote.waits) != 4 {
		t.Fatalf("%d calls, want 4", len(remote.waits))
	}
	for i, wait := range remote.waits {
		if wait < time.Hour {
			t.Errorf("call %d is waited for %v, which is no time to answer in", i, wait.Round(time.Second))
		}
	}
}

// A teammate's request on Pending approvals says who asks, for which session, at which level and limit and what a yes
// replaces, and is decided as it was asked. An answer that waits stands beside the requests, and a daemon that can't say
// them takes nothing from the list.
func TestSidecarAgentRequestOverADaemon(t *testing.T) {
	approvalId, memberId := sidecar.NewId(), sidecar.NewId()
	facts := &sidecar.TeamAgentRequestFacts{
		AgentId: sidecar.NewId(), AgentName: "build", MemberId: memberId, MemberName: "ana@example.com", DeviceId: sidecar.NewId(), DeviceName: "Ana's laptop",
		TeamAgentGiven: sidecar.TeamAgentGiven{Level: sidecar.TeamAgentLevelPrompt, UntilMillis: 90, LimitNanoUsd: 25_000_000_000}, Reason: "to fix\u202e it",
		Replaces: &sidecar.TeamAgentGiven{Level: sidecar.TeamAgentLevelLook, UntilMillis: 9},
	}
	answersErr := &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "something else"}
	owner, daemon := testProjectsOverADaemon(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodApprovalsAppRequests:
			return map[string]any{"items": []any{map[string]any{
				"approval_id": approvalId, "entry_id": sidecar.NewId(), "sidecar_id": facts.DeviceId, "kind": "agent_access", "channel": "device",
				"text": "ana@example.com asks for build", "request_sha256": testShownSha256, "decisions": []string{SidecarDecisionApprove, SidecarDecisionDeny}, "team_agent": facts,
			}}}, nil, true
		case sidecarControlMethodApprovalsList:
			return map[string]any{"items": []any{}}, nil, true
		case sidecarControlMethodDirectoryRequests:
			return map[string]any{"requests": []any{}}, nil, true
		case sidecar.DaemonMethodTeamAgentAnswers:
			if answersErr != nil {
				return nil, answersErr, true
			}
			return &sidecar.DaemonTeamAgentAnswersReply{Answers: []*sidecar.TeamAgentWaitingAnswer{{AnswerId: sidecar.NewId(), AgentName: "build", Text: "Done", Digest: "d"}}}, nil, true
		}
		return nil, nil, false
	})
	source := &sidecarApprovalsCoreSource{owner: owner}
	cards, err := source.pending(t.Context())
	if err != nil || len(cards) != 1 {
		t.Fatalf("%d cards, %v", len(cards), err)
	}
	detail := cards[0].detail
	if detail.KindId != SidecarApprovalKindAgentRequest || detail.ActionId != SidecarApprovalKindAgentRequest || detail.Agent == nil {
		t.Fatalf("it is shown as %+v", detail)
	}
	if agent := detail.Agent; agent.AgentName != "build" || agent.PersonName != "ana@example.com" || agent.DeviceName != "Ana's laptop" || agent.LevelId != SidecarAgentLevelPrompt ||
		agent.LimitText != sidecarUsdText(25_000_000_000) || agent.UntilMillis != 90 || agent.Reason != "to fix it" ||
		!agent.Replaces || agent.ReplacesLevelId != SidecarAgentLevelLook || agent.ReplacesUntilMillis != 9 {
		t.Errorf("it says %+v", agent)
	}
	if _, err := source.waitingAnswers(t.Context()); err == nil {
		t.Error("answers that can't be read are none")
	}
	func() {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		answersErr = nil
	}()
	if answers, err := source.waitingAnswers(t.Context()); err != nil || len(answers) != 1 || answers[0].AgentName != "build" {
		t.Errorf("the answers: %v, %v", answers, err)
	}
}
