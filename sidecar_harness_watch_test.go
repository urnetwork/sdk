//go:build !ios_extension && !js

// What a listener and a watch are told (sidecar_harness_watch.go): one agent's events alone, in order, with the place of
// what was lost; and that a watch goes on where its feed ended. All data is synthetic.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// What a watch was told, in order: an event's type and seq, or "behind".
type sidecarHarnessWatchLog struct {
	stateLock sync.Mutex
	entries   []string
	changed   chan struct{}
}

func newSidecarHarnessWatchLog() *sidecarHarnessWatchLog {
	return &sidecarHarnessWatchLog{changed: make(chan struct{}, 1<<16)}
}

func (self *sidecarHarnessWatchLog) add(entry string) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.entries = append(self.entries, entry)
	}()
	self.changed <- struct{}{}
}

func (self *sidecarHarnessWatchLog) receive(event *sidecar.HarnessEvent) {
	self.add(fmt.Sprintf("%s %d", event.Type, event.Seq))
}

func (self *sidecarHarnessWatchLog) behind() {
	self.add("behind")
}

// The first count entries, waiting for them.
func (self *sidecarHarnessWatchLog) until(t *testing.T, count int) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), sidecarHarnessTestTimeout)
	defer cancel()
	for {
		entries := func() []string {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return slices.Clone(self.entries)
		}()
		if count <= len(entries) {
			return entries
		}
		select {
		case <-self.changed:
		case <-ctx.Done():
			t.Fatalf("%d of %d entries: %v", len(entries), count, entries)
		}
	}
}

// A watch of one agent hears that agent alone, without message_update where it asked for none, and nothing after Close.
func TestSidecarHarnessWatchHearsItsAgentAlone(t *testing.T) {
	harness, view := newSidecarHarnessPerfView(t, func(settings *sidecar.HarnessSettings) { settings.EventRate = 0 })
	agentId, otherId := sidecar.NewId(), sidecar.NewId()
	withDeltas, withoutDeltas, every := newSidecarHarnessWatchLog(), newSidecarHarnessWatchLog(), newSidecarHarnessWatchLog()
	sub := view.watchEvents(agentId.String(), true, withDeltas.receive, withDeltas.behind)
	defer view.watchEvents(agentId.String(), false, withoutDeltas.receive, withoutDeltas.behind).Close()
	defer view.watchEvents("", false, every.receive, every.behind).Close()
	settled := func() *sidecar.HarnessEvent { return sidecar.NewHarnessEvent(sidecar.HarnessEventAgentSettled) }
	sidecarHarnessPerfEmit(t, harness, otherId, sidecarHarnessPerfDelta("other"))
	sidecarHarnessPerfEmit(t, harness, agentId, sidecarHarnessPerfDelta("text"))
	sidecarHarnessPerfEmit(t, harness, otherId, settled())
	sidecarHarnessPerfEmit(t, harness, agentId, settled())
	for _, test := range []struct {
		log  *sidecarHarnessWatchLog
		want []string
	}{
		{withDeltas, []string{"message_update 1", "agent_settled 2"}},
		{withoutDeltas, []string{"agent_settled 2"}},
		{every, []string{"agent_settled 2", "agent_settled 2"}},
	} {
		if entries := test.log.until(t, len(test.want)); !slices.Equal(entries, test.want) {
			t.Fatalf("heard %v, not %v", entries, test.want)
		}
	}
	sub.Close()
	sidecarHarnessPerfEmit(t, harness, agentId, settled())
	withoutDeltas.until(t, 2)
	if entries := withDeltas.until(t, 0); len(entries) != 2 {
		t.Fatalf("a closed watch heard %v", entries)
	}
}

// Where the queue of a held watch fills with what cannot be joined, it is told once, before what follows, and goes on.
func TestSidecarHarnessWatchIsToldWhereItFellBehind(t *testing.T) {
	settings := sidecar.DefaultHarnessSettings()
	settings.EventSubscriberBufferCount = 4
	log := newSidecarHarnessWatchLog()
	gate := make(chan struct{})
	entered := make(chan struct{})
	watch := newSidecarHarnessWatch(settings, &sidecarHarnessWatch{
		deltas: true,
		receive: func(event *sidecar.HarnessEvent) {
			if event.Seq == 1 {
				close(entered)
				<-gate
			}
			log.receive(event)
		},
		behind: func(agentAfters map[string]uint64) { log.add(fmt.Sprintf("behind %v", agentAfters)) },
	})
	defer watch.close()
	offer := func(seq uint64, event *sidecar.HarnessEvent) {
		event.Agent, event.Seq = "a", seq
		watch.offer(event)
	}
	offer(1, sidecar.NewHarnessEvent(sidecar.HarnessEventAgentStart))
	<-entered
	for seq := range uint64(5) {
		offer(2+seq, sidecar.NewHarnessEvent(sidecar.HarnessEventAgentSettled))
	}
	// text that waits is joined, so it does not fill the queue
	for seq := range uint64(100) {
		offer(7+seq, sidecarHarnessPerfDelta("x"))
	}
	close(gate)
	want := []string{"agent_start 1", "behind map[a:1]", "agent_settled 6", "message_update 106"}
	if entries := log.until(t, len(want)); !slices.Equal(entries, want) {
		t.Fatalf("heard %v, not %v", entries, want)
	}
}

// An app's listener is told of a gap, and of its feed's end, by the sdk's own event.
func TestSidecarHarnessListenerIsToldOfAGap(t *testing.T) {
	listener := newSidecarHarnessTestListener()
	watch := newSidecarHarnessListenerWatch(sidecar.DefaultHarnessSettings(), listener)
	defer watch.close()
	agentId := sidecar.NewId().String()
	watch.lose(agentId, 7)
	if raw := <-listener.events; !sidecarHarnessTestSameJson(t, raw, map[string]any{"type": "view_gap", "agent": agentId, "after": 7.0}) {
		t.Fatalf("the gap: %s", raw)
	}
	watch.end()
	if raw := <-listener.events; !strings.Contains(raw, `"view_gap"`) || !strings.Contains(raw, `"ended":true`) {
		t.Fatalf("the feed's end: %s", raw)
	}
}

// Whether raw holds want's members, whatever else it holds.
func sidecarHarnessTestSameJson(t *testing.T, raw string, want map[string]any) bool {
	t.Helper()
	held := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &held); err != nil {
		t.Fatal(err)
	}
	for name, value := range want {
		if held[name] != value {
			return false
		}
	}
	return true
}

// A feed that overran ends the app's listener and not a watch of the sdk, which is told and hears the next feed.
func TestSidecarHarnessWatchGoesOnAfterAnOverflow(t *testing.T) {
	harness, view := newSidecarHarnessPerfView(t, nil)
	listener, log := newSidecarHarnessTestListener(), newSidecarHarnessWatchLog()
	defer view.AddListener(listener).Close()
	defer view.watchEvents("", false, log.receive, log.behind).Close()
	current := func() *sidecarHarnessListening {
		view.stateLock.Lock()
		defer view.stateLock.Unlock()
		return view.listening
	}
	old := current()
	view.overflowed(old, errors.New("a test's overflow"))
	if raw := <-listener.events; !strings.Contains(raw, `"ended":true`) {
		t.Fatalf("the listener heard %s", raw)
	}
	if fresh := current(); fresh == nil || fresh == old {
		t.Fatal("the watch has no new feed")
	}
	sidecarHarnessPerfEmit(t, harness, sidecar.NewId(), sidecar.NewHarnessEvent(sidecar.HarnessEventAgentSettled))
	if entries := log.until(t, 2); !slices.Equal(entries, []string{"behind", "agent_settled 1"}) {
		t.Fatalf("the watch heard %v", entries)
	}
	// a late word of the old feed changes nothing
	fresh := current()
	view.overflowed(old, errors.New("a test's overflow"))
	view.feedFellBehind(old)
	if current() != fresh {
		t.Fatal("an ended feed ended the one after it")
	}
}

// A subscription that fell behind is made again under the same feed, and who listens is told first.
func TestSidecarHarnessFeedThatFellBehindGoesOn(t *testing.T) {
	harness, view := newSidecarHarnessPerfView(t, nil)
	log := newSidecarHarnessWatchLog()
	defer view.watchEvents("", false, log.receive, log.behind).Close()
	view.stateLock.Lock()
	generation, unsubscribe := view.listening, view.unsubscribe
	view.stateLock.Unlock()
	// as the core does it: the subscriber is removed, then its owner is told
	unsubscribe()
	view.feedFellBehind(generation)
	sidecarHarnessPerfEmit(t, harness, sidecar.NewId(), sidecar.NewHarnessEvent(sidecar.HarnessEventAgentSettled))
	if entries := log.until(t, 2); !slices.Equal(entries, []string{"behind", "agent_settled 1"}) {
		t.Fatalf("the watch heard %v", entries)
	}
}

// The daemon no longer holds what followed the last read: the app is told where, after what it was told before and before
// what follows, and the next read goes on from the daemon's place.
func TestSidecarHarnessListenerIsToldOfADaemonsGap(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), sidecarHarnessTestTimeout)
	defer cancel()
	daemon := &sidecarHarnessWorkDaemon{lifetime: ctx, agent: sidecar.NewId().String(), run: sidecar.NewId().String(),
		polls: make(chan *sidecarHarnessWorkPoll, 3)}
	view, err := newSidecarHarness(&sidecarComputeArgs{ctx: ctx, remote: daemon}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := view.NewAgent(`{"name":"poll-fixture","model":"fixture/test"}`); err != nil {
		t.Fatal(err)
	}
	listener := newSidecarHarnessTestListener()
	defer view.AddListener(listener).Close()
	answer := func(after uint64, gap bool, seq uint64, eventType sidecar.HarnessEventType) {
		t.Helper()
		event := sidecar.NewHarnessEvent(eventType)
		event.Agent, event.Seq = daemon.agent, seq
		encoded, err := event.Json()
		if err != nil {
			t.Fatal(err)
		}
		select {
		case poll := <-daemon.polls:
			if poll.args.After != after {
				t.Fatalf("a read from %d, not %d", poll.args.After, after)
			}
			poll.reply <- sidecarControlHarnessEventsReply{Events: []json.RawMessage{encoded}, Next: seq, Gap: gap}
		case <-ctx.Done():
			t.Fatal("no read")
		}
	}
	answer(0, false, 1, sidecar.HarnessEventAgentStart)
	// heard, or it would be among what was lost
	listener.until(t, sidecar.HarnessEventAgentStart)
	answer(1, true, 40, sidecar.HarnessEventAgentSettled)
	answer(40, false, 41, sidecar.HarnessEventAgentStart)
	events, raws := listener.until(t, sidecar.HarnessEventAgentSettled)
	if len(events) != 2 || events[1].Seq != 40 ||
		!sidecarHarnessTestSameJson(t, raws[0], map[string]any{"type": "view_gap", "agent": daemon.agent, "after": 1.0}) {
		t.Fatalf("the app heard %v", raws)
	}
}
