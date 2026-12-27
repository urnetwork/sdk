//go:build !ios_extension && !js

// Holds native subscription/remote poll generation boundaries independently of the Work tool.
package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The sender is a fixture. The receiving build does not register native Work.
const sidecarReceiverWorkFixtureType sidecar.HarnessEventType = "work_update"

// A last detach or bounded overflow retires the entire old delivery
// generation. Its timer, in-flight input and out callback cannot reach a new listener.
func TestSidecarHarnessReopensWorkListenerGeneration(t *testing.T) {
	for _, name := range []string{"detach", "overflow"} {
		t.Run(name, func(t *testing.T) {
			clock := &sidecarHarnessTestClock{}
			view := newSidecarHarnessOver(nil, nil, nil, clock)
			view.settings.EventSubscriberBufferCount = 1
			current := func() *sidecarHarnessListening {
				view.stateLock.Lock()
				defer view.stateLock.Unlock()
				return view.listening
			}
			oldSink := newSidecarHarnessTestListener()
			oldSub := view.AddListener(oldSink)
			defer oldSub.Close()
			old := current()
			if old == nil {
				t.Fatal("the first listener did not open a feed")
			}
			agent, stranger := sidecar.NewId().String(), sidecar.NewId().String()
			work := func(seq uint64, goal string) *sidecar.HarnessEvent {
				t.Helper()
				event := sidecar.NewHarnessEvent(sidecarReceiverWorkFixtureType)
				event.Agent, event.Seq = agent, seq
				if err := event.SetField("work", map[string]string{"goal": goal}); err != nil {
					t.Fatal(err)
				}
				return event
			}
			lifecycle := func(seq uint64, eventType sidecar.HarnessEventType) *sidecar.HarnessEvent {
				event := sidecar.NewHarnessEvent(eventType)
				event.Agent, event.Seq = agent, seq
				return event
			}
			dialog := func(seq uint64, owner string) *sidecar.HarnessEvent {
				event := sidecar.NewHarnessUiRequestEvent(&sidecar.HarnessUiRequest{
					Id: "same-dialog", Method: sidecar.HarnessUiConfirm, Message: "Continue the fixture?",
				})
				event.Agent, event.Seq = owner, seq
				return event
			}

			view.acceptEvent(old, work(1, "Old delivered"))
			oldEvents, _ := oldSink.until(t, sidecarReceiverWorkFixtureType)
			if len(oldEvents) != 1 || oldEvents[0].Seq != 1 {
				t.Fatal("the fixture did not consume the old feed's first emitted plan")
			}
			view.acceptEvent(old, work(2, "Old delayed"))
			view.acceptEvent(old, lifecycle(3, sidecar.HarnessEventAgentEnd))
			if name == "overflow" {
				view.acceptEvent(old, lifecycle(4, sidecar.HarnessEventAgentStart))
			} else {
				oldSub.Close()
			}
			if current() != nil {
				t.Fatal("the old listener generation did not end")
			}

			// the bound of one, which ended the old feed, is each listener's queue's as well
			view.settings.EventSubscriberBufferCount = 16
			freshSink := newSidecarHarnessTestListener()
			freshSub := view.AddListener(freshSink)
			defer freshSub.Close()
			fresh := current()
			if fresh == nil || old == fresh || old.batcher == fresh.batcher {
				t.Fatal("reopen reused a retired batcher")
			}
			oldSub.Close()
			view.acceptEvent(fresh, work(5, "New"))
			view.acceptEvent(fresh, dialog(6, agent))

			// A poll that is late to observe cancellation and a callback
			// already on its way out both keep the old generation.
			view.acceptEvent(old, work(7, "Late old input"))
			view.deliver(old, dialog(8, stranger))
			clock.advance(500 * time.Millisecond)
			view.acceptEvent(fresh, lifecycle(9, sidecar.HarnessEventAgentSettled))
			events, _ := freshSink.until(t, sidecar.HarnessEventAgentSettled)
			var sequences []uint64
			for _, event := range events {
				if event.Agent != agent {
					t.Fatal("a stale callback routed another agent into the fresh listener")
				}
				sequences = append(sequences, event.Seq)
			}
			if !slices.Equal(sequences, []uint64{5, 6, 9}) {
				t.Fatalf("the fresh SDK feed included stale Work/lifecycle or missed a fresh event: %v", sequences)
			}
			view.stateLock.Lock()
			owner := view.requestIdAgents["same-dialog"]
			view.stateLock.Unlock()
			if owner != agent || current() != fresh {
				t.Fatal("a late old callback changed live request routing or stopped the fresh feed")
			}
		})
	}
}

// A genuine SDK poll through the control backend. The fixture can withhold
// a reply even after its call context was canceled, as for a racing daemon.
type sidecarHarnessWorkPoll struct {
	ctx   context.Context
	args  sidecarControlHarnessEventsParams
	reply chan sidecarControlHarnessEventsReply
}

// The daemon control boundary, with no host network or real clock involved.
type sidecarHarnessWorkDaemon struct {
	sidecarHarnessNoBackend
	lifetime context.Context
	agent    string
	run      string
	polls    chan *sidecarHarnessWorkPoll
}

// Takes the SDK's real launch, poll and response calls.
func (self *sidecarHarnessWorkDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if !confirmed {
		return fmt.Errorf("unconfirmed fixture Harness call %s", method)
	}
	switch method {
	case sidecarControlMethodHarnessAgent:
		*result.(*sidecarControlHarnessAgentReply) = sidecarControlHarnessAgentReply{
			Agent: self.agent, Run: self.run, Name: "poll-fixture", Created: true,
		}
		return nil
	case sidecarControlMethodHarnessEvents:
		poll := &sidecarHarnessWorkPoll{
			ctx: ctx, args: *params.(*sidecarControlHarnessEventsParams), reply: make(chan sidecarControlHarnessEventsReply, 1),
		}
		select {
		case self.polls <- poll:
		case <-self.lifetime.Done():
			return self.lifetime.Err()
		}
		select {
		case reply := <-poll.reply:
			*result.(*sidecarControlHarnessEventsReply) = reply
			return nil
		case <-self.lifetime.Done():
			return self.lifetime.Err()
		}
	case sidecarControlMethodHarnessRespondUi:
		response := params.(*sidecarControlHarnessRespondUiParams)
		if response.Agent != self.agent || response.Response.Id != "same-dialog" ||
			response.Response.Confirmed == nil || !*response.Response.Confirmed {
			return fmt.Errorf("dialog answer did not travel to the fresh feed's agent")
		}
		return nil
	default:
		return fmt.Errorf("unexpected fixture Harness method %s", method)
	}
}

// The old actual daemon poll returns only after the public AddListener
// removal/reopen. Neither that result nor previous held events cross over.
func TestSidecarHarnessReopensAfterLateWorkPoll(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), sidecarHarnessTestTimeout)
	defer cancel()
	daemon := &sidecarHarnessWorkDaemon{
		lifetime: ctx, agent: sidecar.NewId().String(), run: sidecar.NewId().String(), polls: make(chan *sidecarHarnessWorkPoll, 5),
	}
	clock := &sidecarHarnessTestClock{}
	view, err := newSidecarHarness(&sidecarComputeArgs{ctx: ctx, remote: daemon}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	view.clock = clock
	if agent, err := view.NewAgent(`{"name":"poll-fixture","model":"fixture/test"}`); err != nil || agent != daemon.agent {
		t.Fatalf("the actual SDK did not create its fixture daemon agent: %q, %v", agent, err)
	}

	awaitPoll := func(after uint64) *sidecarHarnessWorkPoll {
		t.Helper()
		select {
		case poll := <-daemon.polls:
			if poll.args.Agent != daemon.agent || poll.args.After != after {
				t.Fatalf("unexpected daemon poll of %q from %d", poll.args.Agent, poll.args.After)
			}
			return poll
		case <-ctx.Done():
			t.Fatal("the SDK did not issue its next daemon poll")
			return nil
		}
	}
	wire := func(seq uint64, event *sidecar.HarnessEvent, agent string) json.RawMessage {
		t.Helper()
		event.Agent, event.Seq = agent, seq
		encoded, err := event.Json()
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	work := func(goal string) *sidecar.HarnessEvent {
		t.Helper()
		event := sidecar.NewHarnessEvent(sidecarReceiverWorkFixtureType)
		if err := event.SetField("run", daemon.run); err != nil {
			t.Fatal(err)
		}
		if err := event.SetField("work", map[string]string{"goal": goal}); err != nil {
			t.Fatal(err)
		}
		return event
	}
	dialog := func() *sidecar.HarnessEvent {
		return sidecar.NewHarnessUiRequestEvent(&sidecar.HarnessUiRequest{
			Id: "same-dialog", Method: sidecar.HarnessUiConfirm, Message: "Continue the fixture?",
		})
	}

	oldListener := newSidecarHarnessTestListener()
	oldSub := view.AddListener(oldListener)
	defer oldSub.Close()
	view.stateLock.Lock()
	oldGeneration := view.listening
	view.stateLock.Unlock()
	oldFirst := awaitPoll(0)
	oldFirst.reply <- sidecarControlHarnessEventsReply{
		Events: []json.RawMessage{
			wire(1, work("Former visible plan"), daemon.agent),
			wire(2, work("Former held plan"), daemon.agent),
			wire(3, sidecar.NewHarnessEvent(sidecar.HarnessEventAgentEnd), daemon.agent),
		},
		Next: 3,
	}
	oldHeld := awaitPoll(3)
	first, _ := oldListener.until(t, sidecarReceiverWorkFixtureType)
	if len(first) != 1 || first[0].Seq != 1 {
		t.Fatal("the first actual poll did not set up the old pending plan")
	}
	oldSub.Close()
	if oldHeld.ctx.Err() == nil {
		t.Fatal("last public unsubscribe did not cancel the in-flight daemon poll")
	}

	freshListener := newSidecarHarnessTestListener()
	freshSub := view.AddListener(freshListener)
	defer freshSub.Close()
	freshFirst := awaitPoll(0)
	freshFirst.reply <- sidecarControlHarnessEventsReply{
		Events: []json.RawMessage{
			wire(4, work("Fresh plan"), daemon.agent),
			wire(5, dialog(), daemon.agent),
			wire(6, sidecar.NewHarnessEvent(sidecar.HarnessEventTurnStart), daemon.agent),
		},
		Next: 6,
	}
	freshHeld := awaitPoll(6)
	oldHeld.reply <- sidecarControlHarnessEventsReply{
		Events: []json.RawMessage{
			wire(7, work("Canceled poll plan"), daemon.agent),
			wire(8, dialog(), sidecar.NewId().String()),
			wire(9, sidecar.NewHarnessEvent(sidecar.HarnessEventAgentEnd), daemon.agent),
		},
		Next: 9, Closed: true,
	}
	oldExited := make(chan struct{})
	go func() {
		oldGeneration.remotePolls.Wait()
		close(oldExited)
	}()
	select {
	case <-oldExited:
	case <-ctx.Done():
		t.Fatal("the old poll did not return and leave its generation")
	}
	clock.advance(500 * time.Millisecond)
	freshHeld.reply <- sidecarControlHarnessEventsReply{
		Events: []json.RawMessage{wire(10, sidecar.NewHarnessEvent(sidecar.HarnessEventAgentSettled), daemon.agent)},
		Next:   10, Closed: true,
	}
	events, _ := freshListener.until(t, sidecar.HarnessEventAgentSettled)
	var sequences []uint64
	for _, event := range events {
		if event.Agent != daemon.agent {
			t.Fatal("a canceled daemon reply reached the next listener with foreign routing")
		}
		sequences = append(sequences, event.Seq)
	}
	if !slices.Equal(sequences, []uint64{4, 5, 6, 10}) {
		t.Fatalf("the fresh SDK callback got stale pending or late-poll frames: %v", sequences)
	}
	if err := view.RespondUi("same-dialog", `{"confirmed":true}`); err != nil {
		t.Fatal(err)
	}
}

// A private dedicated daemon channel with an observable disconnect. The
// SDK opens and owns it through the same dialOwn path as a paired daemon.
type sidecarHarnessWorkOwnChannel struct {
	daemon *sidecarHarnessWorkDaemon
	closed chan struct{}
}

func (self *sidecarHarnessWorkOwnChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	return self.daemon.call(ctx, method, params, confirmed, result)
}

func (self *sidecarHarnessWorkOwnChannel) close() {
	close(self.closed)
}

type sidecarHarnessWorkOwnedDaemon struct {
	*sidecarHarnessWorkDaemon
	dials chan *sidecarHarnessWorkOwnChannel
}

func (self *sidecarHarnessWorkOwnedDaemon) dialOwn(ctx context.Context) (sidecarControlChannel, error) {
	channel := &sidecarHarnessWorkOwnChannel{daemon: self.sidecarHarnessWorkDaemon, closed: make(chan struct{})}
	select {
	case self.dials <- channel:
		return channel, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// The generation must not join a poll from inside that poll. On the actual
// owned-channel path, overflow closes the owner, retires the listener, and
// still allows a separate listener and daemon poll to open normally.
func TestSidecarHarnessClosesOwnedPollBeforeWorkOverflowRetiresFeed(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	daemon := &sidecarHarnessWorkOwnedDaemon{
		sidecarHarnessWorkDaemon: &sidecarHarnessWorkDaemon{
			lifetime: ctx, agent: sidecar.NewId().String(), run: sidecar.NewId().String(),
			polls: make(chan *sidecarHarnessWorkPoll, 4),
		},
		dials: make(chan *sidecarHarnessWorkOwnChannel, 2),
	}
	clock := &sidecarHarnessTestClock{}
	view, err := newSidecarHarness(&sidecarComputeArgs{ctx: ctx, remote: daemon}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	view.clock = clock
	view.settings.EventSubscriberBufferCount = 1
	if _, err := view.NewAgent(`{"name":"owned-poll-fixture","model":"fixture/test"}`); err != nil {
		t.Fatal(err)
	}
	awaitPoll := func(after uint64) *sidecarHarnessWorkPoll {
		t.Helper()
		select {
		case poll := <-daemon.polls:
			if poll.args.Agent != daemon.agent || poll.args.After != after {
				t.Fatal("the fixture did not drive the ordered daemon event cursor")
			}
			return poll
		case <-ctx.Done():
			t.Fatal("the owned daemon poll did not arrive")
			return nil
		}
	}
	awaitDial := func() *sidecarHarnessWorkOwnChannel {
		t.Helper()
		select {
		case dial := <-daemon.dials:
			return dial
		case <-ctx.Done():
			t.Fatal("the view fell back to a shared poll instead of owning a channel")
			return nil
		}
	}
	// the agent was opened on a session of its own, which ended with the answer
	select {
	case <-awaitDial().closed:
	default:
		t.Fatal("the agent's opening kept its session")
	}
	current := func() *sidecarHarnessListening {
		view.stateLock.Lock()
		defer view.stateLock.Unlock()
		return view.listening
	}
	wire := func(seq uint64, kind sidecar.HarnessEventType) json.RawMessage {
		t.Helper()
		event := sidecar.NewHarnessEvent(kind)
		event.Agent, event.Seq = daemon.agent, seq
		if kind == sidecarReceiverWorkFixtureType {
			if err := event.SetField("work", map[string]string{"goal": "Receive fixture work"}); err != nil {
				t.Fatal(err)
			}
		}
		wire, err := event.Json()
		if err != nil {
			t.Fatal(err)
		}
		return wire
	}

	oldListener := newSidecarHarnessTestListener()
	oldSub := view.AddListener(oldListener)
	old := current()
	channel := awaitDial()
	start := awaitPoll(0)
	start.reply <- sidecarControlHarnessEventsReply{
		Events: []json.RawMessage{wire(1, sidecarReceiverWorkFixtureType), wire(2, sidecarReceiverWorkFixtureType)}, Next: 2,
	}
	next := awaitPoll(2)
	first, _ := oldListener.until(t, sidecarReceiverWorkFixtureType)
	if len(first) != 1 || first[0].Seq != 1 {
		t.Fatal("the owned fixture did not stage a pending second Work snapshot")
	}
	next.reply <- sidecarControlHarnessEventsReply{
		Events: []json.RawMessage{wire(3, sidecar.HarnessEventAgentStart), wire(4, sidecar.HarnessEventAgentEnd)}, Next: 4,
	}

	ended := make(chan struct{})
	go func() {
		old.remotePolls.Wait()
		close(ended)
	}()
	select {
	case <-ended:
	case <-ctx.Done():
		// A broken self-join holds the listener lock. Do not try to
		// reacquire it during failure cleanup and hide this diagnosis.
		t.Fatal("the overloaded owned poll joined itself instead of closing its channel first")
	}
	select {
	case <-channel.closed:
	default:
		t.Fatal("the terminated listener kept its owned daemon channel")
	}
	if current() != nil {
		t.Fatal("the irreducible overflow did not retire the old listening generation")
	}

	freshListener := newSidecarHarnessTestListener()
	freshSub := view.AddListener(freshListener)
	defer freshSub.Close()
	oldSub.Close()
	if current() == old || current() == nil || awaitDial() == channel {
		t.Fatal("the new listener reused the ended feed or owned channel")
	}
	clock.advance(time.Second)
	fresh := awaitPoll(0)
	fresh.reply <- sidecarControlHarnessEventsReply{
		Events: []json.RawMessage{wire(5, sidecar.HarnessEventAgentSettled)}, Next: 5, Closed: true,
	}
	events, _ := freshListener.until(t, sidecar.HarnessEventAgentSettled)
	if len(events) != 1 || events[0].Seq != 5 {
		t.Fatal("the new owned poll inherited earlier Work or ordinary frames")
	}
}
