//go:build !ios_extension && !js && !sidecar_http && !ios && !android && !sdk_mobile_bind

// Check progress reports and listener delivery for a specific local run.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

func newSidecarHarnessWorkTest(t *testing.T, router sidecar.InferRouter, eventBuffer int) (*SidecarHarness, context.CancelFunc) {
	t.Helper()
	settings := sidecar.DefaultHarnessSettings()
	settings.Work = sidecar.DefaultAgentWorkSettings()
	settings.Work.ItemPageCount = 2
	settings.Work.EarlierGoalPageCount = 1
	if eventBuffer != 0 {
		settings.EventSubscriberBufferCount = eventBuffer
	}
	host := &sidecarHarnessHost{workspaceDirectory: t.TempDir(), foreground: true}
	harness, err := sidecar.NewHarness(&sidecar.HarnessArgs{
		Settings: settings, Router: router, Journal: &sidecarHarnessTestJournal{},
		Skill: sidecarHarnessTestSkill{}, Runs: newSidecarHarnessTestRuns(),
		TurnHooks: map[string]sidecar.HarnessTurnHook{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(harness.Close)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	return newSidecarHarnessOver(&sidecarComputeArgs{ctx: ctx}, harness, host, nil), cancel
}

func testSidecarHarnessWorkAgent(t *testing.T, view *SidecarHarness, name string) (sidecar.HarnessAgent, *SidecarHarnessWork) {
	t.Helper()
	agent, err := view.harness.NewAgent(t.Context(), &sidecar.HarnessAgentSpec{
		Name: name, Model: sidecarHarnessTestModel, Tools: []string{sidecar.AgentToolWorkPlan, sidecar.AgentToolWorkItems},
	})
	if err != nil {
		t.Fatal(err)
	}
	work, err := view.Work(agent.Id().String(), agent.Run().Id().String())
	if err != nil {
		t.Fatal(err)
	}
	return agent, work
}

// Send a single report on a new prompt with its own tool call id.
func testSidecarHarnessWorkReport(t *testing.T, view *SidecarHarness, router *sidecarHarnessTestRouter,
	agent sidecar.HarnessAgent, name, args string) {
	t.Helper()
	testSidecarHarnessWorkPrompt(t, view, router, agent, sidecarHarnessTestToolCall(sidecar.NewId().String(), name, args))
}

// A write needs the work_plan committed on its own prompt. Keep item
// reports in the same model exchange as the plan they update.
func testSidecarHarnessWorkPrompt(t *testing.T, view *SidecarHarness, router *sidecarHarnessTestRouter, agent sidecar.HarnessAgent, calls ...[]*sidecar.InferEvent) {
	t.Helper()
	router.script(append(calls, sidecarHarnessTestText("Reported the work."))...)
	ctx, cancel := context.WithTimeout(t.Context(), sidecarHarnessTestTimeout)
	defer cancel()
	if err := view.Prompt(agent.Id().String(), "Update the plan."); err != nil {
		t.Fatal(err)
	}
	if err := agent.WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
}

func readSidecarHarnessWorkTest[T any](t *testing.T, read func() (string, error)) T {
	t.Helper()
	state, err := read()
	if err != nil {
		t.Fatal(err)
	}
	var value T
	if err := json.Unmarshal([]byte(state), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

// Bind the work view to both the agent and the requested run.
func TestSidecarHarnessWorkReadsExactLocalRun(t *testing.T) {
	router := newSidecarHarnessTestRouter(t)
	view, cancel := newSidecarHarnessWorkTest(t, router, 0)
	agent, work := testSidecarHarnessWorkAgent(t, view, "planner")
	otherAgent, otherWork := testSidecarHarnessWorkAgent(t, view, "different")
	if wrong, err := view.Work(otherAgent.Id().String(), agent.Run().Id().String()); wrong != nil ||
		!errors.Is(err, sidecar.ErrHarnessAgentUnknown) {
		t.Fatalf("another agent's run was admitted: %v", err)
	}
	remote := &SidecarHarness{args: &sidecarComputeArgs{remote: sidecarHarnessNoBackend{}}}
	if remoteWork, err := remote.Work(agent.Id().String(), agent.Run().Id().String()); remoteWork != nil ||
		!errors.Is(err, errSidecarHarnessWorkLocal) {
		t.Fatalf("a remote Harness admitted the local work view: %v", err)
	}
	initial := readSidecarHarnessWorkTest[sidecarHarnessWorkState](t, work.State)
	if initial.Agent != agent.Id() || initial.Run != agent.Run().Id() || initial.Work != nil || initial.Revision != 0 ||
		initial.Progress == nil || initial.Progress.Kind != sidecar.AgentWorkProgressNone || initial.Activity == nil {
		t.Fatalf("the initial state did not identify the unreported local run: %+v", initial)
	}
	if err := agent.Run().Taint(t.Context(), sidecar.RunTaintUntrustedData); err != nil {
		t.Fatal(err)
	}
	const plan = `{"goal":"Review private items","done":"Review every private repository","first_pass":["review"],"deadline":"in an hour","steps":[{"id":"review","title":"Review repos","state":"doing"}]}`
	const items = `{"step":"review","total":5,"items":[
		{"id":"one","name":"Repo one","state":"done","note":"<reviewed>"},
		{"id":"three","name":"Repo three","state":"blocked","note":"Wait for operator"},
		{"id":"two","name":"Repo two","state":"failed"}]}`
	testSidecarHarnessWorkPrompt(t, view, router, agent,
		sidecarHarnessTestToolCall("review-plan", sidecar.AgentToolWorkPlan, plan),
		sidecarHarnessTestToolCall("review-items", sidecar.AgentToolWorkItems, items))
	active := readSidecarHarnessWorkTest[sidecarHarnessWorkState](t, work.State)
	if active.Revision != 2 || active.ProgressRevision == 0 || active.Work == nil || active.Work.Goal != "Review private items" ||
		len(active.Work.Steps) != 1 || active.Work.Steps[0].Items == nil || active.Work.Steps[0].Items.Known != 3 ||
		active.Progress == nil || active.Progress.Kind != sidecar.AgentWorkProgressCount || active.Progress.Failed != 1 ||
		active.Progress.Total != 5 || active.Progress.Fraction == nil || *active.Progress.Fraction != 0.4 {
		t.Fatalf("the SDK did not preserve the current work and numeric progress: %+v", active)
	}
	page := readSidecarHarnessWorkTest[sidecar.HarnessWorkItemPage](t, func() (string, error) {
		return work.Items(`{"step":"review"}`)
	})
	if len(page.Items) != 2 || page.Items[0].Note != "<reviewed>" || page.Items[1].State != sidecar.AgentWorkBlocked ||
		page.Cursor == "" || page.Summary == nil || page.Summary.Known != 3 || page.Summary.Total != 5 {
		t.Fatalf("the person did not get the first bounded page from their tainted run: %+v", page)
	}
	nextQuery := `{"step":"review","cursor":` + strconv.Quote(page.Cursor) + `}`
	next := readSidecarHarnessWorkTest[sidecar.HarnessWorkItemPage](t, func() (string, error) {
		return work.Items(nextQuery)
	})
	if len(next.Items) != 1 || next.Items[0].Id != "two" || next.Cursor != "" {
		t.Fatalf("the second page did not finish the selected list: %+v", next)
	}
	failed := readSidecarHarnessWorkTest[sidecar.HarnessWorkItemPage](t, func() (string, error) {
		return work.Items(`{"step":"review","state":"failed","search":"repo two"}`)
	})
	if len(failed.Items) != 1 || failed.Items[0].Id != "two" || failed.Summary.Total != 5 {
		t.Fatalf("search and state changed the step's overall counts: %+v", failed)
	}
	if leaked, err := work.Items(`{"step":"review","state":"failed","cursor":` + strconv.Quote(page.Cursor) + `}`); err == nil || leaked != "" {
		t.Fatal("the list accepted a cursor from another filter")
	}
	if leaked, err := work.Items(`{"step":"review","run":"` + otherAgent.Run().Id().String() + `"}`); !errors.Is(err, errSidecarHarnessRequest) || leaked != "" {
		t.Fatal("the item query accepted a replacement run")
	}
	testSidecarHarnessWorkPrompt(t, view, router, otherAgent,
		sidecarHarnessTestToolCall("other-plan", sidecar.AgentToolWorkPlan, `{"goal":"Other run","done":"Review every other repository","first_pass":["review"],"deadline":"in an hour","steps":[{"id":"review","title":"Other repos","state":"doing"}]}`),
		sidecarHarnessTestToolCall("other-items", sidecar.AgentToolWorkItems, `{"step":"review","items":[{"id":"three","name":"Other item","state":"todo"}]}`))
	// Rejecting a foreign cursor must not depend on the second list being empty.
	other := readSidecarHarnessWorkTest[sidecar.HarnessWorkItemPage](t, func() (string, error) {
		return otherWork.Items(`{"step":"review"}`)
	})
	if len(other.Items) != 1 || other.Items[0].Id != "three" || other.Items[0].Name != "Other item" {
		t.Fatalf("the second run did not publish its own same-named step: %+v", other)
	}
	if leaked, err := otherWork.Items(nextQuery); err == nil || leaked != "" {
		t.Fatal("a cursor was accepted in another run's same-named step")
	}

	testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan,
		`{"goal":"Follow-up","steps":[{"id":"response","title":"Send response","state":"todo"}]}`)
	testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan, `{"goal":null}`)
	cleared := readSidecarHarnessWorkTest[sidecarHarnessWorkState](t, work.State)
	if cleared.Revision != 4 || cleared.Work != nil || cleared.Progress == nil || cleared.Progress.Kind != sidecar.AgentWorkProgressNone {
		t.Fatalf("the clear was lost or reported as a first open: %+v", cleared)
	}
	earlier := readSidecarHarnessWorkTest[sidecar.HarnessWorkEarlierReply](t, func() (string, error) {
		return work.EarlierGoals("")
	})
	if len(earlier.Goals) != 1 || earlier.Goals[0].Goal != "Follow-up" || earlier.Goals[0].ClosedAt.IsZero() || earlier.NextBefore == 0 {
		t.Fatalf("the earlier goal or its closure was lost: %+v", earlier)
	}
	oldest := readSidecarHarnessWorkTest[sidecar.HarnessWorkEarlierReply](t, func() (string, error) {
		return work.EarlierGoals(strconv.FormatUint(earlier.NextBefore, 10))
	})
	if len(oldest.Goals) != 1 || oldest.Goals[0].Goal != "Review private items" || oldest.Goals[0].ClosedAt.IsZero() ||
		oldest.Goals[0].Counts.Doing != 1 || oldest.NextBefore != 0 {
		t.Fatalf("the retained plan changed or leaked a goal from another run: %+v", oldest)
	}

	firstClear, err := view.harness.WorkState(agent.Id(), agent.Run().Id())
	if err != nil {
		t.Fatal(err)
	}
	testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan, `{"goal":"A later report"}`)
	testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan, `{"goal":null}`)
	if older := work.snapshot(firstClear); older.Revision != 4 || older.Work != nil || older.Progress != nil {
		t.Fatal("the later no-goal measurement was attached to the previous clear")
	}

	cancel()
	if leaked, err := work.State(); !errors.Is(err, context.Canceled) || leaked != "" {
		t.Fatalf("the closed Sidecar returned work: %v", err)
	}
}

type sidecarHarnessWorkTestListener func(string)

func (self sidecarHarnessWorkTestListener) OnWorkState(state string) {
	self(state)
}

type sidecarHarnessWorkTestObserver struct {
	sidecarHarnessWorkTestListener
	detached func()
}

func (self sidecarHarnessWorkTestObserver) HarnessWorkListenerDetached() {
	self.detached()
}

func TestSidecarHarnessWorkStartsWithInitialThenLiveClear(t *testing.T) {
	router := newSidecarHarnessTestRouter(t)
	view, closeView := newSidecarHarnessWorkTest(t, router, 0)
	agent, work := testSidecarHarnessWorkAgent(t, view, "planner")
	otherAgent, _ := testSidecarHarnessWorkAgent(t, view, "different")
	testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan,
		`{"goal":"Review initial","steps":[{"id":"review","title":"Review source","state":"doing"}]}`)
	states := make(chan string, 8)
	release := make(chan struct{})
	retired := make(chan struct{}, 2)
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	var first sync.Once
	sub, err := work.Subscribe(sidecarHarnessWorkTestObserver{
		sidecarHarnessWorkTestListener: func(state string) {
			states <- state
			first.Do(func() { <-release })
		},
		detached: func() { retired <- struct{}{} },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	await := func(t *testing.T) sidecarHarnessWorkState {
		t.Helper()
		return readSidecarHarnessWorkTest[sidecarHarnessWorkState](t, func() (string, error) {
			ctx, cancel := context.WithTimeout(t.Context(), sidecarHarnessTestTimeout)
			defer cancel()
			select {
			case state := <-states:
				if strings.Contains(state, "Other run") {
					t.Fatal("a different run reached the local work subscription")
				}
				return state, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		})
	}
	initial := await(t)
	if initial.Revision != 1 || initial.Work == nil || initial.Work.Goal != "Review initial" {
		t.Fatalf("the first callback was not the initial authorized state: %+v", initial)
	}
	testSidecarHarnessWorkReport(t, view, router, otherAgent, sidecar.AgentToolWorkPlan, `{"goal":"Other run"}`)
	testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan, `{"goal":"Next report"}`)
	testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan, `{"goal":null}`)
	agent.Close()
	unblock()
	previous := initial.Revision
	for {
		state := await(t)
		if state.Agent != initial.Agent || state.Run != initial.Run || state.Revision < previous {
			t.Fatalf("a callback changed scope or reversed its work revision: %+v", state)
		}
		if state.Revision == 3 {
			if state.Work != nil {
				t.Fatal("the final work update did not clear the goal")
			}
			break
		}
		previous = state.Revision
	}
	testAwaitWorkClosed(t, states, agent, 3, true)
	awaitTestSidecarCloseValue(t, retired)
	closeView()
	if unexpected, err := work.Subscribe(sidecarHarnessWorkTestListener(func(string) {
		t.Error("a new callback ran after Sidecar close")
	})); !errors.Is(err, context.Canceled) || unexpected != nil {
		t.Fatalf("a closed scope admitted a new listener: %v", err)
	}
}

func TestSidecarHarnessWorkStopsAtPublicClose(t *testing.T) {
	t.Run("held_core_teardown", func(t *testing.T) {
		testSidecarHarnessWorkStopsAtPublicClose(t, false)
	})
	t.Run("concurrent_close", func(t *testing.T) {
		testSidecarHarnessWorkStopsAtPublicClose(t, true)
	})
}

func testSidecarHarnessWorkStopsAtPublicClose(t *testing.T, holdRemoval bool) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		settings := DefaultSidecarSettings()
		settings.HostClass = SidecarHostClassAndroid
		local := newTestSidecarWorld(t).openWith(t, settings, &sidecarLocalOptions{
			hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
		})
		owned, err := local.NewHarness("{}")
		if err != nil {
			t.Fatal(err)
		}
		if owned.ctx() != local.ctx || owned.args.harnessWorkCtx != local.events.ctx ||
			owned.args.harnessWorkClosed == nil || owned.args.harnessWorkClosed() {
			t.Fatal("the local constructor did not give Work the event lifetime alongside the ordinary Harness lifetime")
		}
		coreClosing, releaseCore := holdTestSidecarClose(t, local)
		removing, releaseRemoval := make(chan struct{}), make(chan struct{})
		unblockRemoval := sync.OnceFunc(func() { close(releaseRemoval) })
		defer unblockRemoval()
		if holdRemoval {
			local.stateLock.Lock()
			remove := local.removeEventCallback
			local.removeEventCallback = func() {
				close(removing)
				<-releaseRemoval
				remove()
			}
			local.stateLock.Unlock()
		}

		// Use the public constructor's owner arguments with the scripted
		// Harness so the run can report work without network enrollment.
		router := newSidecarHarnessTestRouter(t)
		scripted, _ := newSidecarHarnessWorkTest(t, router, 0)
		view := newSidecarHarnessOver(owned.args, scripted.harness, scripted.host, scripted.clock)
		agent, work := testSidecarHarnessWorkAgent(t, view, "planner")
		testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan, `{"goal":"Initial work"}`)

		states := make(chan string, 8)
		releaseListener := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(releaseListener) })
		defer unblock()
		queued, detached := make(chan struct{}), make(chan struct{})
		retired := make(chan struct{}, 2)
		reportQueued := sync.OnceFunc(func() { close(queued) })
		sub, err := work.subscribe(sidecarHarnessWorkTestObserver{
			sidecarHarnessWorkTestListener: func(state string) {
				states <- state
				<-releaseListener
			},
			detached: func() {
				select {
				case <-detached:
				default:
					t.Error("the observer retired before the core subscription was removed")
				}
				retired <- struct{}{}
			},
		}, func(ctx context.Context, agentId, runId sidecar.Id, listener func(*sidecar.HarnessEvent)) (*sidecar.HarnessWorkUpdate, *sidecar.HarnessWorkObservation, func(), error) {
			initial, observation, unsubscribe, err := view.harness.ObserveWork(ctx, agentId, runId, func(event *sidecar.HarnessEvent) {
				listener(event)
				if update := event.WorkUpdate(); update != nil && update.Revision == 2 {
					reportQueued()
				}
			})
			if err != nil {
				return nil, nil, nil, err
			}
			return initial, observation, func() {
				unsubscribe()
				close(detached)
			}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		testAwaitWorkRevision(t, states, 1)
		testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan, `{"goal":"Queued work"}`)
		awaitTestSidecarCloseValue(t, queued)

		closeReturned := make(chan struct{})
		go func() {
			local.Close()
			close(closeReturned)
		}()
		if holdRemoval {
			awaitTestSidecarCloseValue(t, removing)
			secondReturned := make(chan struct{})
			go func() {
				local.Close()
				close(secondReturned)
			}()
			awaitTestSidecarCloseValue(t, secondReturned)
			if work.ctx.Err() != nil {
				t.Fatal("the first closer passed event removal before the second returned")
			}
		} else {
			awaitTestSidecarCloseValue(t, closeReturned)
			awaitTestSidecarCloseValue(t, coreClosing)
		}
		if err := view.ctx().Err(); err != nil {
			t.Fatalf("the ordinary Harness lifetime ended before core teardown: %v", err)
		}
		if state, err := view.harness.WorkState(agent.Id(), agent.Run().Id()); err != nil || state == nil || state.Revision != 2 {
			t.Fatalf("the scripted run stopped supplying the queued report before owner retirement: %v", err)
		}
		for name, read := range map[string]func() (string, error){
			"state":   work.State,
			"earlier": func() (string, error) { return work.EarlierGoals("") },
			"items":   func() (string, error) { return work.Items(`{"step":"review"}`) },
		} {
			if state, err := read(); state != "" || !errors.Is(err, context.Canceled) {
				t.Fatalf("%s did not refuse at the public close boundary: %v", name, err)
			}
		}
		if reopened, err := view.Work(agent.Id().String(), agent.Run().Id().String()); reopened != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("a new Work view was admitted during owner teardown: %v", err)
		}
		if afterClose, err := work.Subscribe(sidecarHarnessWorkTestListener(func(state string) { states <- state })); afterClose != nil ||
			!errors.Is(err, context.Canceled) {
			t.Fatalf("a new subscription was admitted during owner teardown: %v", err)
		}
		if holdRemoval {
			// Hold the first closer and make the queued report eligible.
			time.Sleep(view.settings.WorkUpdateMinInterval)
		} else {
			awaitTestSidecarCloseValue(t, detached)
		}
		select {
		case <-retired:
			t.Fatal("owner close retired the observer while its admitted callback was held")
		default:
		}
		unblock()
		awaitTestSidecarCloseValue(t, retired)
		synctest.Wait()
		select {
		case <-states:
			t.Fatal("queued work reached the listener after public Close returned")
		default:
		}
		awaitTestSidecarCloseValue(t, detached)
		if holdRemoval {
			unblockRemoval()
			awaitTestSidecarCloseValue(t, closeReturned)
			awaitTestSidecarCloseValue(t, coreClosing)
		}

		releaseCore()
		ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
		defer cancel()
		if err := local.CloseAndWait(ctx); err != nil {
			t.Fatal(err)
		}
		if err := view.ctx().Err(); !errors.Is(err, context.Canceled) {
			t.Fatalf("the ordinary Harness lifetime survived completed teardown: %v", err)
		}
	})
}

func TestSidecarHarnessWorkSubCloseCancelsHeldAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router := newSidecarHarnessTestRouter(t)
		view, _ := newSidecarHarnessWorkTest(t, router, 0)
		_, work := testSidecarHarnessWorkAgent(t, view, "planner")
		entered, release := make(chan struct{}), make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		var checks atomic.Int32
		work.ownerClosed = func() bool {
			// Registration and initial JSON check the owner before the
			// first callback attempts to enter.
			if checks.Add(1) == 3 {
				close(entered)
				<-release
			}
			return false
		}
		delivered := make(chan struct{}, 1)
		retired := make(chan struct{}, 2)
		sub, err := work.Subscribe(sidecarHarnessWorkTestObserver{
			sidecarHarnessWorkTestListener: func(string) { delivered <- struct{}{} },
			detached:                       func() { retired <- struct{}{} },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		awaitTestSidecarCloseValue(t, entered)
		closed := make(chan struct{})
		go func() {
			sub.Close()
			close(closed)
		}()
		awaitTestSidecarCloseValue(t, closed)
		unblock()
		awaitTestSidecarCloseValue(t, retired)
		synctest.Wait()
		select {
		case <-delivered:
			t.Fatal("the listener started after its subscription closed during the owner check")
		default:
		}
	})
}

func TestSidecarHarnessWorkRetiresAfterAdmittedCallback(t *testing.T) {
	tests := []struct {
		name          string
		callbackPanic bool
	}{
		{name: "subscription_close"},
		{name: "callback_panic", callbackPanic: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				router := newSidecarHarnessTestRouter(t)
				view, _ := newSidecarHarnessWorkTest(t, router, 0)
				_, work := testSidecarHarnessWorkAgent(t, view, "planner")
				entered, release := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(release) })
				defer unblock()
				retired := make(chan struct{}, 2)
				sub, err := work.Subscribe(sidecarHarnessWorkTestObserver{
					sidecarHarnessWorkTestListener: func(string) {
						close(entered)
						<-release
						if test.callbackPanic {
							panic("private work report in callback panic")
						}
					},
					detached: func() { retired <- struct{}{} },
				})
				if err != nil {
					t.Fatal(err)
				}
				defer sub.Close()
				awaitTestSidecarCloseValue(t, entered)
				if !test.callbackPanic {
					closed := make(chan struct{})
					go func() {
						sub.Close()
						close(closed)
					}()
					awaitTestSidecarCloseValue(t, closed)
				}
				select {
				case <-retired:
					t.Fatal("the observer retired while an admitted callback was held")
				default:
				}
				unblock()
				awaitTestSidecarCloseValue(t, retired)
				sub.Close()
				synctest.Wait()
				select {
				case <-retired:
					t.Fatal("the observer retired twice")
				default:
				}
			})
		})
	}
}

func testAwaitWorkClosed(t *testing.T, states <-chan string, agent sidecar.HarnessAgent, lastRevision uint64, finalAvailable bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), sidecarHarnessTestTimeout)
	defer cancel()
	for {
		select {
		case state := <-states:
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(state), &fields); err != nil {
				t.Fatal(err)
			}
			if string(fields["closed"]) == "true" {
				var closed sidecarHarnessWorkClosed
				if err := json.Unmarshal([]byte(state), &closed); err != nil || closed.Agent != agent.Id() ||
					closed.Run != agent.Run().Id() || len(fields) != 4 || string(fields["final_state_available"]) != strconv.FormatBool(finalAvailable) {
					t.Fatalf("unexpected close notification %s: %v", state, err)
				}
				return
			}
			if string(fields["revision"]) != strconv.FormatUint(lastRevision, 10) {
				t.Fatal("the closing view changed its last known report revision")
			}
		case <-ctx.Done():
			t.Fatal("the closed agent left its view open")
		}
	}
}

func testAwaitWorkRevision(t *testing.T, states <-chan string, revision uint64) sidecarHarnessWorkState {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), sidecarHarnessTestTimeout)
	defer cancel()
	for {
		snapshot := readSidecarHarnessWorkTest[sidecarHarnessWorkState](t, func() (string, error) {
			select {
			case state := <-states:
				return state, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		})
		if snapshot.Revision == revision {
			return snapshot
		}
		if snapshot.Revision > revision {
			t.Fatalf("work passed revision %d before delivering it", revision)
		}
	}
}

// Holds one scripted request open after the model actually starts working.
type sidecarHarnessWorkHeldRouter struct {
	*sidecarHarnessTestRouter
	held chan sidecarHarnessWorkHeldCall
}

type sidecarHarnessWorkHeldCall struct {
	started chan struct{}
	release chan struct{}
	events  []*sidecar.InferEvent
}

func (self *sidecarHarnessWorkHeldRouter) Infer(ctx context.Context, request *sidecar.InferRequest) (<-chan *sidecar.InferEvent, error) {
	var call sidecarHarnessWorkHeldCall
	select {
	case call = <-self.held:
	default:
		return self.sidecarHarnessTestRouter.Infer(ctx, request)
	}
	stream := make(chan *sidecar.InferEvent, len(call.events)+1)
	stream <- &sidecar.InferEvent{Kind: sidecar.InferEventStart}
	close(call.started)
	go func() {
		defer close(stream)
		select {
		case <-call.release:
			for _, event := range call.events {
				stream <- event
			}
		case <-ctx.Done():
		}
	}()
	return stream, nil
}

// Sample queued progress when the listener can receive it.
func TestSidecarHarnessWorkSamplesQueuedProgressAtDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router := &sidecarHarnessWorkHeldRouter{sidecarHarnessTestRouter: newSidecarHarnessTestRouter(t),
			held: make(chan sidecarHarnessWorkHeldCall, 4)}
		view, _ := newSidecarHarnessWorkTest(t, router, 0)
		agent, work := testSidecarHarnessWorkAgent(t, view, "planner")
		// Reach the third inference with a committed plan and live item
		// list. No new prompt can replace the first-write receipt.
		released := make(chan struct{})
		close(released)
		router.held <- sidecarHarnessWorkHeldCall{started: make(chan struct{}), release: released,
			events: sidecarHarnessTestToolCall("review-plan", sidecar.AgentToolWorkPlan, `{"goal":"Review repos","done":"Review every repository","first_pass":["review"],"deadline":"in an hour","steps":[{"id":"review","title":"Review","state":"doing"}]}`)[1:]}
		router.held <- sidecarHarnessWorkHeldCall{started: make(chan struct{}), release: released,
			events: sidecarHarnessTestToolCall("review-items", sidecar.AgentToolWorkItems, `{"step":"review","total":10,"items":[{"id":"one","name":"One","state":"doing"}]}`)[1:]}
		first := sidecarHarnessWorkHeldCall{started: make(chan struct{}), release: make(chan struct{}),
			events: sidecarHarnessTestToolCall("finish-one", sidecar.AgentToolWorkItems,
				`{"step":"review","items":[{"id":"one","name":"One","state":"done"}]}`)[1:]}
		second := sidecarHarnessWorkHeldCall{started: make(chan struct{}), release: make(chan struct{}),
			events: sidecarHarnessTestText("Reported the work.")[1:]}
		router.held <- first
		router.held <- second
		if err := view.Prompt(agent.Id().String(), "Continue the review."); err != nil {
			t.Fatal(err)
		}
		<-first.started
		states := make(chan string, 16)
		releaseListener := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(releaseListener) })
		defer unblock()
		sub, err := work.Subscribe(sidecarHarnessWorkTestListener(func(state string) {
			states <- state
			<-releaseListener
		}))
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		testAwaitWorkRevision(t, states, 2)
		time.Sleep(45 * time.Second)
		close(first.release)
		<-second.started
		beforeMinute := readSidecarHarnessWorkTest[sidecarHarnessWorkState](t, work.State)
		if beforeMinute.Revision != 3 || beforeMinute.Progress == nil || beforeMinute.Progress.TimeLeftS != nil {
			t.Fatal("the fixture did not queue the report before its estimate became eligible")
		}
		time.Sleep(20 * time.Second)
		synctest.Wait()
		deliveryAt := time.Now()
		unblock()
		next := testAwaitWorkRevision(t, states, 3)
		if next.Progress == nil || next.Progress.Ended != nil || next.Progress.Done != 1 || next.Progress.Total != 10 ||
			next.Progress.TimeLeftS == nil || next.Progress.SampledAt.Before(deliveryAt) ||
			next.Activity == nil || next.Activity.Busy != sidecar.AgentStateWorking {
			t.Fatalf("the held callback received an older sample of the active list: %+v", next.Progress)
		}
		close(second.release)
	})
}

func TestSidecarHarnessWorkSharesDeliveryCadenceAcrossReadsAndEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router := newSidecarHarnessTestRouter(t)
		view, _ := newSidecarHarnessWorkTest(t, router, 0)
		agent, work := testSidecarHarnessWorkAgent(t, view, "planner")
		states := make(chan string, 16)
		nativeEvent := make(chan time.Time, 1)
		sub, err := work.subscribe(sidecarHarnessWorkTestListener(func(state string) { states <- state }),
			func(ctx context.Context, agentId, runId sidecar.Id, listener func(*sidecar.HarnessEvent)) (*sidecar.HarnessWorkUpdate, *sidecar.HarnessWorkObservation, func(), error) {
				return view.harness.ObserveWork(ctx, agentId, runId, func(event *sidecar.HarnessEvent) {
					listener(event)
					if update := event.WorkUpdate(); update != nil && update.Revision == 3 {
						select {
						case nativeEvent <- time.Now():
						default:
						}
					}
				})
			})
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		testAwaitWorkRevision(t, states, 0)
		interval := view.settings.WorkUpdateMinInterval
		time.Sleep(interval / 10)
		testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan, `{"goal":"First report"}`)
		time.Sleep(4 * interval / 5)
		testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan, `{"goal":"Read before delivery"}`)
		time.Sleep(interval / 10)
		testAwaitWorkRevision(t, states, 2)
		readAt := time.Now()
		time.Sleep(interval / 20)
		testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan, `{"goal":"Native delivery"}`)
		select {
		case at := <-nativeEvent:
			if !at.After(readAt) || !at.Before(readAt.Add(interval)) {
				t.Fatal("the native wake did not land inside the read's delivery interval")
			}
		case <-time.After(interval):
			t.Fatal("the native wake did not reach the SDK queue")
		}
		synctest.Wait()
		select {
		case <-states:
			t.Fatal("a native wake published a second plan inside the delivery interval")
		default:
		}
		testAwaitWorkRevision(t, states, 3)
		if time.Now().Before(readAt.Add(interval)) {
			t.Fatal("the latest report did not share the prior read's delivery interval")
		}
	})
}

func TestSidecarHarnessWorkHandlesDroppedCoreSubscription(t *testing.T) {
	t.Run("live_clear", func(t *testing.T) {
		testSidecarHarnessWorkDroppedCore(t, false)
	})
	t.Run("close_before_read", func(t *testing.T) {
		testSidecarHarnessWorkDroppedCore(t, true)
	})
}

func testSidecarHarnessWorkDroppedCore(t *testing.T, closeBeforeRead bool) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		router := newSidecarHarnessTestRouter(t)
		view, _ := newSidecarHarnessWorkTest(t, router, 1)
		agent, work := testSidecarHarnessWorkAgent(t, view, "planner")
		testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan, `{"goal":"Initial work"}`)
		states := make(chan string, 16)
		entered, releaseCore, detached := make(chan struct{}), make(chan struct{}), make(chan struct{})
		unblock := sync.OnceFunc(func() { close(releaseCore) })
		defer unblock()
		var coreCalls atomic.Int32
		sub, err := work.subscribe(sidecarHarnessWorkTestListener(func(state string) { states <- state }),
			func(ctx context.Context, agentId, runId sidecar.Id, listener func(*sidecar.HarnessEvent)) (*sidecar.HarnessWorkUpdate, *sidecar.HarnessWorkObservation, func(), error) {
				initial, observation, stop, err := view.harness.ObserveWork(ctx, agentId, runId, func(event *sidecar.HarnessEvent) {
					if coreCalls.Add(1) == 1 {
						close(entered)
						<-releaseCore
					}
					listener(event)
				})
				if err != nil {
					return nil, nil, nil, err
				}
				return initial, observation, func() {
					stop()
					close(detached)
				}, err
			})
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		testAwaitWorkRevision(t, states, 1)
		initialAt := time.Now()
		current, err := view.harness.WorkState(agent.Id(), agent.Run().Id())
		if err != nil {
			t.Fatal(err)
		}
		if err := view.harness.Emit(agent.Id(), sidecar.NewHarnessWorkUpdateEvent(current)); err != nil {
			t.Fatal(err)
		}
		<-entered
		// The real agent listener is blocked. Two non-Work events for
		// that agent overflow its queue before the SDK sees the clear.
		for range 2 {
			if err := view.harness.Emit(agent.Id(), sidecar.NewHarnessEvent(sidecar.HarnessEventTurnStart)); err != nil {
				t.Fatal(err)
			}
		}
		unblock()
		synctest.Wait()
		clearingAt := time.Now()
		testSidecarHarnessWorkReport(t, view, router, agent, sidecar.AgentToolWorkPlan, `{"goal":null}`)
		var finalDeliveredAt time.Time
		if closeBeforeRead {
			agent.Close()
			if !time.Now().Equal(clearingAt) {
				t.Fatal("the fixture advanced the resampling clock before agent close")
			}
			if cleared := testAwaitWorkRevision(t, states, 2); cleared.Work != nil {
				t.Fatal("the final observer did not recover the accepted clear")
			}
			finalDeliveredAt = time.Now()
			if finalDeliveredAt.Before(initialAt.Add(view.settings.WorkUpdateMinInterval)) {
				t.Fatal("the final clear bypassed the live delivery cadence")
			}
		} else {
			if cleared := testAwaitWorkRevision(t, states, 2); cleared.Work != nil {
				t.Fatal("the live view missed the clear after the subscription was dropped")
			}
			time.Sleep(2 * view.settings.WorkUpdateMinInterval)
			synctest.Wait()
			select {
			case <-states:
				t.Fatal("a newer sample time alone produced another no-goal callback")
			default:
			}
			agent.Close()
		}
		testAwaitWorkClosed(t, states, agent, 2, true)
		if closeBeforeRead && time.Now().Before(finalDeliveredAt.Add(view.settings.WorkUpdateMinInterval)) {
			t.Fatal("the close notification bypassed the final delivery cadence")
		}
		if coreCalls.Load() != 1 {
			t.Fatal("the retired core listener unexpectedly received another update")
		}
		select {
		case <-detached:
		case <-time.After(4 * view.settings.WorkUpdateMinInterval):
			t.Fatal("the SDK observer stayed subscribed after the exact agent closed")
		}
	})
}

// An agent that never reported Work closes without sending an invented clear.
func TestSidecarHarnessWorkClosesWithoutReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router := newSidecarHarnessTestRouter(t)
		view, _ := newSidecarHarnessWorkTest(t, router, 0)
		agent, work := testSidecarHarnessWorkAgent(t, view, "planner")
		states := make(chan string, 4)
		sub, err := work.Subscribe(sidecarHarnessWorkTestListener(func(state string) { states <- state }))
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		if initial := testAwaitWorkRevision(t, states, 0); initial.Work != nil {
			t.Fatalf("unreported agent supplied an initial plan: %+v", initial)
		}
		agent.Close()
		closeJson := awaitTestSidecarCloseValue(t, states)
		var closed sidecarHarnessWorkClosed
		if err := json.Unmarshal([]byte(closeJson), &closed); err != nil || !closed.Closed || closed.FinalStateAvailable ||
			closed.Agent != agent.Id() || closed.Run != agent.Run().Id() {
			t.Fatalf("unexpected unreported close %s: %v", closeJson, err)
		}
		synctest.Wait()
		select {
		case state := <-states:
			t.Fatalf("the observer delivered a state after close: %s", state)
		default:
		}
	})
}

func TestSidecarHarnessWorkKeepsNewestPendingSnapshot(t *testing.T) {
	pending := &sidecarHarnessWorkUpdates{wake: make(chan struct{}, 1)}
	sample := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.UTC)
	makeUpdate := func(planRevision, progressRevision uint64, sample time.Time) *sidecar.HarnessWorkUpdate {
		return &sidecar.HarnessWorkUpdate{
			Revision: planRevision, ProgressRevision: progressRevision,
			Work: &sidecar.AgentWorkSnapshot{Revision: planRevision, Progress: &sidecar.AgentWorkProgress{SampledAt: sample}},
		}
	}
	earlier := makeUpdate(6, 20, sample.Add(time.Hour))
	accepted := makeUpdate(7, 1, sample)
	fresherEstimate := makeUpdate(7, 1, sample.Add(time.Second))
	newProgress := makeUpdate(7, 2, sample)
	pending.offer(accepted)
	pending.offer(earlier)
	pending.offer(fresherEstimate)
	pending.offer(accepted)
	if wake := len(pending.wake); wake != 1 || pending.take(false) != fresherEstimate {
		t.Fatal("the mailbox did not retain only the latest estimate of the latest plan")
	}
	pending.offer(newProgress)
	pending.offer(fresherEstimate)
	if pending.take(false) != newProgress {
		t.Fatal("a later ETA displaced a newer progress revision")
	}
	clear := &sidecar.HarnessWorkUpdate{Revision: 8}
	pending.offer(clear)
	pending.offer(newProgress)
	if pending.take(false) != clear {
		t.Fatal("a queued plan displaced the newer clear")
	}

	// The ordinary read has drained the slot, but a callback can offer a
	// final snapshot before registry retirement seals it.
	final := &sidecar.HarnessWorkUpdate{Revision: 9}
	offered, sealed, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		pending.offer(final)
		close(offered)
		<-sealed
		pending.offer(&sidecar.HarnessWorkUpdate{Revision: 10})
		close(done)
	}()
	<-offered
	drained := pending.take(true)
	close(sealed)
	<-done
	if drained != final || pending.take(false) != nil {
		t.Fatal("retirement lost the admitted final snapshot or accepted an offer after sealing")
	}
}
