//go:build !ios_extension && !js

// AN-7 at the SDK boundary. The public listener opens the native Calendar observation. The worker fixtures drive
// verified revisions, authority loss, and mutation completion without a provider or real refresh timers.

package sdk

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Invalid, unadmitted and remote requests cannot start a native listener.
func TestSidecarCalendarLinksListenerRequiresNativeAdmission(t *testing.T) {
	member := sidecar.NewId().String()
	listener := newTestCalendarLinksListener()
	local := newSidecarCalendar(&sidecarComputeArgs{ctx: t.Context(), local: &sidecar.Sidecar{}}, nil)
	for _, invalid := range []string{"", "invalid", (sidecar.Id{}).String()} {
		if sub, err := local.AddListener(invalid, listener); sub != nil || !errors.Is(err, errSidecarCalendarRequest) {
			t.Fatalf("an invalid member ID returned a listener or the wrong error: %v", err)
		}
	}
	if sub, err := local.AddListener(member, nil); sub != nil || !errors.Is(err, errSidecarCalendarRequest) {
		t.Fatalf("a nil listener returned a subscription or the wrong error: %v", err)
	}
	if sub, err := local.AddListener(member, listener); sub != nil || !errors.Is(err, sidecar.ErrCalendarLinkRefused) {
		t.Fatalf("a local Core without admission returned a listener or the wrong error: %v", err)
	}
	daemon := newTestComputeDaemon(nil)
	remote := newSidecarCalendar(&sidecarComputeArgs{ctx: t.Context(), remote: daemon}, nil)
	if sub, err := remote.AddListener(member, listener); sub != nil || !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatalf("a remote request returned a listener or the wrong error: %v", err)
	}
	if len(daemon.taken()) != 0 {
		t.Fatal("a refused native subscription called the daemon")
	}
}

// A periodic read that crosses a local write cannot tell a partial state. The local completion wakes the worker
// before another timer fires, and the next unchanged read does not tell the same act again.
func TestSidecarCalendarLinksListenerDeliversLocalCommit(t *testing.T) {
	calendar, clock := newTestCalendarLinksRefresh(t)
	observation := newTestCalendarLinksObservation()
	listener := newTestCalendarLinksListener()
	addTestCalendarLinksListener(t, calendar, sidecar.NewId(), observation, listener)
	awaitTestCalendarLinks(t, observation.reads).answer(1)
	awaitTestCalendarLinks(t, listener.changes)
	tick := awaitTestCalendarLinks(t, clock)
	tick <- time.Time{}
	overlap := awaitTestCalendarLinks(t, observation.reads)

	started, commit := make(chan struct{}), make(chan struct{})
	release := make(chan error, 1)
	go func() {
		release <- calendar.linkListeners.mutate(func() error {
			close(started)
			select {
			case <-commit:
				return nil
			case <-t.Context().Done():
				return context.Canceled
			}
		})
	}()
	awaitTestCalendarLinks(t, started)
	overlap.answer(2)
	awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, listener)
	close(commit)
	if err := awaitTestCalendarLinks(t, release); err != nil {
		t.Fatal(err)
	}
	awaitTestCalendarLinks(t, observation.reads).answer(3)
	awaitTestCalendarLinks(t, listener.changes)

	next := awaitTestCalendarLinks(t, clock)
	next <- time.Time{}
	awaitTestCalendarLinks(t, observation.reads).answer(3)
	awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, listener)
}

// Failure and panic leave no immediate work queued. Existing Calendar methods keep their refusal semantics.
func TestSidecarCalendarLinksListenerOnlyWakesOnSuccess(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calendar := newSidecarCalendar(&sidecarComputeArgs{ctx: ctx, local: &sidecar.Sidecar{}}, nil)
	listeners := calendar.linkListeners
	watch := &sidecarCalendarLinksWatch{
		ctx: ctx, cancel: cancel, scope: sidecarCalendarLinksScope{generation: make(chan struct{})}, wake: make(chan struct{}, 1),
	}
	listeners.watch = watch
	if err := calendar.SetDefault("personal"); err == nil {
		t.Fatal("the unadmitted native Core accepted a write")
	}
	if err := traceWithError(func() error {
		return listeners.mutate(func() error { panic("synthetic failed write") })
	}); err == nil {
		t.Fatal("the trace did not observe the planted panic")
	}
	if watch.completed != 0 || len(watch.wake) != 0 || len(listeners.localWrites) != 0 {
		t.Fatal("an unsuccessful write queued a link change or left a write active")
	}
	for range 2 {
		if err := listeners.mutate(func() error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if watch.completed != 2 || len(watch.wake) != 1 || len(listeners.localWrites) != 0 {
		t.Fatal("the wakes coalesced the sequence of successful acts")
	}
}

// Sharing a scope starts one worker. It tells each revision once, and a final removal cancels its pending read.
func TestSidecarCalendarLinksListenerSharesRefreshUntilLastRemoval(t *testing.T) {
	calendar, clock := newTestCalendarLinksRefresh(t)
	observation := newTestCalendarLinksObservation()
	first, last := newTestCalendarLinksListener(), newTestCalendarLinksListener()
	member := sidecar.NewId()
	firstSub := addTestCalendarLinksListener(t, calendar, member, observation, first)
	awaitTestCalendarLinks(t, observation.reads).answer(1)
	awaitTestCalendarLinks(t, first.changes)
	awaitTestCalendarLinks(t, clock)
	lastSub := addTestCalendarLinksListener(t, calendar, member, observation, last)
	awaitTestCalendarLinks(t, observation.reads).answer(1)
	awaitTestCalendarLinks(t, last.changes)
	tick := awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, first)

	tick <- time.Time{}
	awaitTestCalendarLinks(t, observation.reads).answer(2)
	awaitTestCalendarLinks(t, first.changes)
	awaitTestCalendarLinks(t, last.changes)
	tick = awaitTestCalendarLinks(t, clock)
	tick <- time.Time{}
	awaitTestCalendarLinks(t, observation.reads).answer(2)
	tick = awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, first)
	assertNoCalendarLinksChange(t, last)

	firstSub.Close()
	tick <- time.Time{}
	awaitTestCalendarLinks(t, observation.reads).answer(3)
	awaitTestCalendarLinks(t, last.changes)
	tick = awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, first)
	tick <- time.Time{}
	pending := awaitTestCalendarLinks(t, observation.reads)
	lastSub.Close()
	awaitTestCalendarLinks(t, pending.ctx.Done())
	calendar.linkListeners.stateLock.Lock()
	defer calendar.linkListeners.stateLock.Unlock()
	if calendar.linkListeners.watch != nil {
		t.Fatal("the last removal left a refresh registered")
	}
}

// A completed action that began under a retired native generation cannot wake the same member under its successor.
func TestSidecarCalendarLinksListenerFencesReturningMember(t *testing.T) {
	calendar, clock := newTestCalendarLinksRefresh(t)
	original, replacement := newTestCalendarLinksObservation(), newTestCalendarLinksObservation()
	formerListener, currentListener := newTestCalendarLinksListener(), newTestCalendarLinksListener()
	member := sidecar.NewId()
	addTestCalendarLinksListener(t, calendar, member, original, formerListener)
	awaitTestCalendarLinks(t, original.reads).answer(1)
	awaitTestCalendarLinks(t, formerListener.changes)
	awaitTestCalendarLinks(t, clock)

	err := calendar.linkListeners.mutate(func() error {
		close(original.generation)
		addTestCalendarLinksListener(t, calendar, member, replacement, currentListener)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	awaitTestCalendarLinks(t, replacement.reads).answer(1)
	awaitTestCalendarLinks(t, currentListener.changes)
	tick := awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, formerListener)
	assertNoCalendarLinksChange(t, currentListener)
	tick <- time.Time{}
	awaitTestCalendarLinks(t, replacement.reads).answer(1)
	awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, currentListener)
	if err := calendar.linkListeners.mutate(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	awaitTestCalendarLinks(t, replacement.reads).answer(2)
	awaitTestCalendarLinks(t, currentListener.changes)
	assertNoCalendarLinksChange(t, formerListener)
}

// The SDK's actual wrapper teardown retires Calendar and cancels a pending native read with no callback.
func TestSidecarCalendarLinksListenerClosesWithSidecar(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	owner := &Sidecar{
		ctx: ctx, cancel: cancel, closeDone: make(chan struct{}),
		events: newSidecarEventDispatch(ctx, defaultSidecarEventSettings()),
	}
	t.Cleanup(owner.Close)
	calendar := owner.Calendar()
	observation := newTestCalendarLinksObservation()
	listener := newTestCalendarLinksListener()
	member := sidecar.NewId()
	addTestCalendarLinksListener(t, calendar, member, observation, listener)
	pending := awaitTestCalendarLinks(t, observation.reads)
	owner.Close()
	awaitTestCalendarLinks(t, pending.ctx.Done())
	awaitTestCalendarLinks(t, owner.closeDone)
	assertNoCalendarLinksChange(t, listener)
	calendar.linkListeners.stateLock.Lock()
	defer calendar.linkListeners.stateLock.Unlock()
	if !calendar.linkListeners.closed || calendar.linkListeners.watch != nil {
		t.Fatal("Sidecar.Close did not retire its Calendar wrapper")
	}
}

// A refresh that loses Core's authorization retires its watch.
func TestSidecarCalendarLinksListenerStopsOnAuthorityRefusal(t *testing.T) {
	calendar, clock := newTestCalendarLinksRefresh(t)
	observation := newTestCalendarLinksObservation()
	listener := newTestCalendarLinksListener()
	addTestCalendarLinksListener(t, calendar, sidecar.NewId(), observation, listener)
	calendar.linkListeners.stateLock.Lock()
	watch := calendar.linkListeners.watch
	calendar.linkListeners.stateLock.Unlock()
	awaitTestCalendarLinks(t, observation.reads).answer(1)
	awaitTestCalendarLinks(t, listener.changes)
	tick := awaitTestCalendarLinks(t, clock)
	tick <- time.Time{}
	awaitTestCalendarLinks(t, observation.reads).reply <- testCalendarLinksReadResult{err: sidecar.ErrCalendarLinkRefused}
	awaitTestCalendarLinks(t, watch.ctx.Done())
	assertNoCalendarLinksChange(t, listener)
}

// The screen can read old rows while attachment's first sample is pending. A later verified sample still
// invalidates those rows after a temporary failure. A listener removed during that read receives nothing.
func TestSidecarCalendarLinksListenerCatchesUpAfterTransientRead(t *testing.T) {
	calendar, clock := newTestCalendarLinksRefresh(t)
	observation := newTestCalendarLinksObservation()
	listener, retired := newTestCalendarLinksListener(), newTestCalendarLinksListener()
	member := sidecar.NewId()
	addTestCalendarLinksListener(t, calendar, member, observation, listener)
	initial := awaitTestCalendarLinks(t, observation.reads)

	screenRows := make(chan testCalendarLinksReadResult, 1)
	go func() {
		snapshot, err := observation.Read(t.Context())
		screenRows <- testCalendarLinksReadResult{snapshot: snapshot, err: err}
	}()
	awaitTestCalendarLinks(t, observation.reads).reply <- testCalendarLinksReadResult{snapshot: &sidecar.CalendarLinksSnapshot{
		Links: []*sidecar.CalendarLinkView{{Label: "old"}}, Revision: [32]byte{1},
	}}
	old := awaitTestCalendarLinks(t, screenRows)
	if old.err != nil || old.snapshot == nil || len(old.snapshot.Links) != 1 || old.snapshot.Links[0].Label != "old" {
		t.Fatal("the screen did not read the old rows")
	}
	initial.reply <- testCalendarLinksReadResult{err: sidecar.ErrCalendarLinksReadUnavailable}
	awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, listener)

	retiredSub := addTestCalendarLinksListener(t, calendar, member, observation, retired)
	retry := awaitTestCalendarLinks(t, observation.reads)
	retiredSub.Close()
	retry.reply <- testCalendarLinksReadResult{snapshot: &sidecar.CalendarLinksSnapshot{
		Links: []*sidecar.CalendarLinkView{{Label: "updated by peer"}}, Revision: [32]byte{2},
	}}
	awaitTestCalendarLinks(t, listener.changes)
	tick := awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, retired)
	tick <- time.Time{}
	awaitTestCalendarLinks(t, observation.reads).answer(2)
	awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, listener)
}

// A newcomer can use the same sample and callback as a pending local change.
func TestSidecarCalendarLinksListenerCoalescesCatchUpWithLocalCommit(t *testing.T) {
	calendar, clock := newTestCalendarLinksRefresh(t)
	observation := newTestCalendarLinksObservation()
	first, newcomer := newTestCalendarLinksListener(), newTestCalendarLinksListener()
	member := sidecar.NewId()
	addTestCalendarLinksListener(t, calendar, member, observation, first)
	awaitTestCalendarLinks(t, observation.reads).answer(1)
	awaitTestCalendarLinks(t, first.changes)
	awaitTestCalendarLinks(t, clock)
	if err := calendar.linkListeners.mutate(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	committed := awaitTestCalendarLinks(t, observation.reads)
	addTestCalendarLinksListener(t, calendar, member, observation, newcomer)
	committed.answer(2)
	awaitTestCalendarLinks(t, first.changes)
	awaitTestCalendarLinks(t, newcomer.changes)
	awaitTestCalendarLinks(t, clock)
	awaitTestCalendarLinks(t, observation.reads).answer(2)
	awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, first)
	assertNoCalendarLinksChange(t, newcomer)
}

// A SetDefault-shaped mutation can write two records. The screen starts at R0, the listener skips R1, and the
// completion wakes a verified R2 exactly once even though no listener existed when the action began.
func TestSidecarCalendarLinksListenerCatchesCommitAfterAttachment(t *testing.T) {
	calendar, clock := newTestCalendarLinksRefresh(t)
	observation := newTestCalendarLinksObservation()
	listener := newTestCalendarLinksListener()
	err := calendar.linkListeners.mutate(func() error {
		addTestCalendarLinksListener(t, calendar, sidecar.NewId(), observation, listener)
		tick := awaitCalendarLinksWaitWithoutRead(t, clock, observation)

		screenRows := make(chan testCalendarLinksReadResult, 1)
		go func() {
			snapshot, err := observation.Read(t.Context())
			screenRows <- testCalendarLinksReadResult{snapshot: snapshot, err: err}
		}()
		awaitTestCalendarLinks(t, observation.reads).answer(0)
		old := awaitTestCalendarLinks(t, screenRows)
		if old.err != nil || old.snapshot == nil || old.snapshot.Revision != ([32]byte{}) {
			t.Fatal("the screen did not establish its R0 read")
		}

		tick <- time.Time{}
		awaitCalendarLinksWaitWithoutRead(t, clock, observation)
		assertNoCalendarLinksChange(t, listener)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	awaitTestCalendarLinks(t, observation.reads).answer(2)
	awaitTestCalendarLinks(t, listener.changes)
	tick := awaitTestCalendarLinks(t, clock)
	tick <- time.Time{}
	awaitTestCalendarLinks(t, observation.reads).answer(2)
	awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, listener)
}

// A completion admitted without an observer can prompt a successor's authorized sample. It can only tell the
// successor of changes the successor's own sample establishes.
func TestSidecarCalendarLinksListenerUnboundCommitRequiresVerifiedChange(t *testing.T) {
	calendar, clock := newTestCalendarLinksRefresh(t)
	original, replacement := newTestCalendarLinksObservation(), newTestCalendarLinksObservation()
	former, current := newTestCalendarLinksListener(), newTestCalendarLinksListener()
	member := sidecar.NewId()
	err := calendar.linkListeners.mutate(func() error {
		addTestCalendarLinksListener(t, calendar, member, original, former)
		awaitCalendarLinksWaitWithoutRead(t, clock, original)
		close(original.generation)
		addTestCalendarLinksListener(t, calendar, member, replacement, current)
		awaitCalendarLinksWaitWithoutRead(t, clock, replacement)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	read := awaitTestCalendarLinks(t, replacement.reads)
	calendar.linkListeners.stateLock.Lock()
	completed := calendar.linkListeners.watch.completed
	calendar.linkListeners.stateLock.Unlock()
	if completed != 0 {
		t.Fatal("a completion without an attributed recipient was assigned to the replacement")
	}
	read.answer(2)
	awaitTestCalendarLinks(t, current.changes)
	tick := awaitTestCalendarLinks(t, clock)
	tick <- time.Time{}
	awaitTestCalendarLinks(t, replacement.reads).answer(2)
	awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, former)
	assertNoCalendarLinksChange(t, current)
}

// A refresh and a subsequent callback can both lose an enrollment lock race. The first catch-up survives either.
func TestSidecarCalendarLinksListenerRetriesBusyCatchUp(t *testing.T) {
	calendar, clock := newTestCalendarLinksRefresh(t)
	calendar.linkListeners.settings.RefreshInterval = 0
	observation := newTestCalendarLinksObservation()
	listener := newTestCalendarLinksListener()
	addTestCalendarLinksListener(t, calendar, sidecar.NewId(), observation, listener)
	awaitTestCalendarLinks(t, observation.reads).reply <- testCalendarLinksReadResult{err: sidecar.ErrCalendarLinksAuthorityBusy}
	tick := awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, listener)
	tick <- time.Time{}
	retry := awaitTestCalendarLinks(t, observation.reads)
	observation.busy.Store(true)
	retry.answer(1)
	tick = awaitTestCalendarLinks(t, clock)
	assertNoCalendarLinksChange(t, listener)
	observation.busy.Store(false)
	tick <- time.Time{}
	awaitTestCalendarLinks(t, observation.reads).answer(1)
	awaitTestCalendarLinks(t, listener.changes)
}

// Enrollment contention after one admitted callback preserves the other local delivery without replaying the first.
func TestSidecarCalendarLinksListenerRetriesOnlyUndeliveredCallbacks(t *testing.T) {
	calendar, clock := newTestCalendarLinksRefresh(t)
	observation := newTestCalendarLinksObservation()
	member := sidecar.NewId()
	calls := make(chan string, 4)
	settled := make(chan struct{})
	var hold atomic.Bool
	listener := func(name string) testCalendarLinksListenerFunc {
		return func() {
			calls <- name
			if hold.Load() {
				select {
				case <-settled:
				case <-t.Context().Done():
				}
			}
		}
	}
	addTestCalendarLinksListener(t, calendar, member, observation, listener("first"))
	awaitTestCalendarLinks(t, observation.reads).answer(1)
	if got := awaitTestCalendarLinks(t, calls); got != "first" {
		t.Fatalf("unexpected first attachment catch-up: %s", got)
	}
	awaitTestCalendarLinks(t, clock)
	addTestCalendarLinksListener(t, calendar, member, observation, listener("second"))
	awaitTestCalendarLinks(t, observation.reads).answer(1)
	if got := awaitTestCalendarLinks(t, calls); got != "second" {
		t.Fatalf("unexpected second attachment catch-up: %s", got)
	}
	awaitTestCalendarLinks(t, clock)

	hold.Store(true)
	if err := calendar.linkListeners.mutate(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	awaitTestCalendarLinks(t, observation.reads).answer(2)
	delivered := awaitTestCalendarLinks(t, calls)
	observation.busy.Store(true)
	close(settled)
	tick := awaitTestCalendarLinks(t, clock)
	select {
	case got := <-calls:
		t.Fatalf("a deferred callback ran without authority: %s", got)
	default:
	}
	observation.busy.Store(false)
	tick <- time.Time{}
	awaitTestCalendarLinks(t, observation.reads).answer(2)
	if retried := awaitTestCalendarLinks(t, calls); retried == delivered {
		t.Fatalf("the admitted callback was replayed: %s", retried)
	}
	awaitTestCalendarLinks(t, clock)
	select {
	case got := <-calls:
		t.Fatalf("the retry delivered an extra callback: %s", got)
	default:
	}
}

// The first listener can finish after it enters. Withdrawal of consent stops the rest of a local completion's
// callbacks even when the original client stays up.
func TestSidecarCalendarLinksListenerRechecksConsentBetweenCallbacks(t *testing.T) {
	calendar, clock := newTestCalendarLinksRefresh(t)
	observation := newTestCalendarLinksObservation()
	member := sidecar.NewId()
	release := make(chan struct{})
	calls := make(chan struct{}, 2)
	var held atomic.Bool
	listener := testCalendarLinksListenerFunc(func() {
		calls <- struct{}{}
		if held.Load() {
			select {
			case <-release:
			case <-t.Context().Done():
			}
		}
	})
	addTestCalendarLinksListener(t, calendar, member, observation, listener)
	awaitTestCalendarLinks(t, observation.reads).answer(1)
	awaitTestCalendarLinks(t, calls)
	awaitTestCalendarLinks(t, clock)
	addTestCalendarLinksListener(t, calendar, member, observation, listener)
	awaitTestCalendarLinks(t, observation.reads).answer(1)
	awaitTestCalendarLinks(t, calls)
	awaitTestCalendarLinks(t, clock)
	calendar.linkListeners.stateLock.Lock()
	watch := calendar.linkListeners.watch
	calendar.linkListeners.stateLock.Unlock()

	held.Store(true)
	if err := calendar.linkListeners.mutate(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	awaitTestCalendarLinks(t, observation.reads).answer(2)
	awaitTestCalendarLinks(t, calls)
	observation.refused.Store(true)
	close(release)

	timer := time.NewTimer(testSidecarTimeout)
	defer timer.Stop()
	select {
	case <-calls:
		t.Fatal("the deferred callback ran after the observation lost consent")
	case <-watch.ctx.Done():
	case <-timer.C:
		t.Fatal("the watch did not retire after the observation lost consent")
	}
	select {
	case <-calls:
		t.Fatal("a callback ran while the observation was retired")
	case <-observation.generation:
		t.Fatal("the authority fixture closed the whole client generation")
	default:
	}
}

// Controlled refresh and no production Core activity.
func newTestCalendarLinksRefresh(t *testing.T) (*SidecarCalendar, chan chan time.Time) {
	t.Helper()
	calendar := newSidecarCalendar(&sidecarComputeArgs{ctx: t.Context()}, nil)
	clock := make(chan chan time.Time, 8)
	calendar.linkListeners.after = func(time.Duration) <-chan time.Time {
		tick := make(chan time.Time, 1)
		select {
		case clock <- tick:
		case <-t.Context().Done():
		}
		return tick
	}
	t.Cleanup(calendar.close)
	return calendar, clock
}

// Registers a source in the same shared worker the native AddListener uses.
func addTestCalendarLinksListener(t *testing.T, calendar *SidecarCalendar, member sidecar.Id, observation *testCalendarLinksObservation, listener SidecarCalendarListener) Sub {
	t.Helper()
	sub, err := calendar.linkListeners.add(calendar.ctx(), member, observation.open, listener)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sub.Close)
	return sub
}

// Records callbacks without blocking the worker.
type testCalendarLinksListener struct {
	changes chan struct{}
}

// Makes a callback receiver.
func newTestCalendarLinksListener() *testCalendarLinksListener {
	return &testCalendarLinksListener{changes: make(chan struct{}, 8)}
}

// Records the callback in order.
func (self *testCalendarLinksListener) OnLinksChanged() {
	self.changes <- struct{}{}
}

// A callback with a test-controlled body.
type testCalendarLinksListenerFunc func()

// Calls the fixture body.
func (self testCalendarLinksListenerFunc) OnLinksChanged() {
	self()
}

// Checks for a callback after the worker reached the next wait.
func assertNoCalendarLinksChange(t *testing.T, listener *testCalendarLinksListener) {
	t.Helper()
	select {
	case <-listener.changes:
		t.Fatal("an unexpected link change reached the listener")
	default:
	}
}

// The same generation and read boundary as a native observation, with each revision held by the test.
type testCalendarLinksObservation struct {
	generation chan struct{}
	reads      chan *testCalendarLinksRead
	refused    atomic.Bool
	busy       atomic.Bool
}

// Makes a source for one generation.
func newTestCalendarLinksObservation() *testCalendarLinksObservation {
	return &testCalendarLinksObservation{generation: make(chan struct{}), reads: make(chan *testCalendarLinksRead)}
}

// The generation's cancellation signal.
func (self *testCalendarLinksObservation) Done() <-chan struct{} {
	return self.generation
}

// The source's current authority, independent of whether its client has stopped.
func (self *testCalendarLinksObservation) open() (sidecarCalendarLinksObservation, error) {
	if self.refused.Load() {
		return nil, sidecar.ErrCalendarLinkRefused
	}
	if self.busy.Load() {
		return nil, sidecar.ErrCalendarLinksAuthorityBusy
	}
	return self, nil
}

// Waits for the test's answer or cancellation.
func (self *testCalendarLinksObservation) Read(ctx context.Context) (*sidecar.CalendarLinksSnapshot, error) {
	read := &testCalendarLinksRead{ctx: ctx, reply: make(chan testCalendarLinksReadResult, 1)}
	select {
	case self.reads <- read:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case result := <-read.reply:
		return result.snapshot, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-self.generation:
		return nil, sidecar.ErrCalendarLinkRefused
	}
}

// One held read and its answer.
type testCalendarLinksRead struct {
	ctx   context.Context
	reply chan testCalendarLinksReadResult
}

type testCalendarLinksReadResult struct {
	snapshot *sidecar.CalendarLinksSnapshot
	err      error
}

// Provides a verified revision without retaining any link details.
func (self *testCalendarLinksRead) answer(revision byte) {
	self.reply <- testCalendarLinksReadResult{snapshot: &sidecar.CalendarLinksSnapshot{Revision: [32]byte{revision}}}
}

// Expects the watch to wait for an unobserved action instead of reading its intermediate revision.
func awaitCalendarLinksWaitWithoutRead(t *testing.T, clock <-chan chan time.Time, observation *testCalendarLinksObservation) chan time.Time {
	t.Helper()
	timer := time.NewTimer(testSidecarTimeout)
	defer timer.Stop()
	select {
	case read := <-observation.reads:
		read.answer(1)
		t.Fatal("the watch read an intermediate revision before the mutation settled")
	case tick := <-clock:
		return tick
	case <-timer.C:
		t.Fatal("the watch did not wait for the mutation to settle")
	}
	return nil
}

// Bounds an expected event without depending on scheduling or sleeping.
func awaitTestCalendarLinks[T any](t *testing.T, ready <-chan T) T {
	t.Helper()
	timer := time.NewTimer(testSidecarTimeout)
	defer timer.Stop()
	select {
	case value := <-ready:
		return value
	case <-timer.C:
		t.Fatal("the calendar listener did not reach the expected step")
		var zero T
		return zero
	}
}
