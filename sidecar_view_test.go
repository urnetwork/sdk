//go:build !ios_extension

package sdk

// sidecar_view_test.go -- the base of the sidecar view controllers: the view,
// the state of a read, and streamed text.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"
	"weak"
)

type sidecarTestState struct {
	read   sidecarRead
	count  int
	secret []byte
	names  []string
}

type sidecarTestSnapshot struct {
	Version int64
	Count   int
	Names   []string
}

func newSidecarTestView(ownerCtx context.Context, hooks sidecarViewHooks[sidecarTestState]) *sidecarView[sidecarTestState] {
	return newSidecarView(ownerCtx, defaultSidecarViewSettings(), sidecarTestState{}, hooks)
}

func newSidecarTestApp(t *testing.T, view *sidecarView[sidecarTestState]) *sidecarTestApp[sidecarTestSnapshot] {
	return &sidecarTestApp[sidecarTestSnapshot]{
		t: t,
		since: func(version int64) *sidecarTestSnapshot {
			state, nowVersion, _ := view.since(version)
			return &sidecarTestSnapshot{Version: nowVersion, Count: state.count, Names: state.names}
		},
		versionOf: func(snapshot *sidecarTestSnapshot) int64 { return snapshot.Version },
	}
}

// Actions run in the order made, one made before Close runs, and one made after
// does not.
func TestSidecarViewRunsActionsInOrder(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{})
		ran := []int{}
		for i := range 100 {
			view.do(func() {
				ran = append(ran, i)
				if i == 10 {
					panic("one action's panic is its own")
				}
			})
		}
		view.Close()
		view.do(func() { ran = append(ran, -1) })
		synctest.Wait()
		if len(ran) != 100 || !slices.IsSorted(ran) {
			t.Fatalf("ran %v", ran)
		}
	})
}

// The first change is told at once, and a burst after it in one call, with
// nothing lost.
func TestSidecarViewTellsABurstOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{})
		app := newSidecarTestApp(t, view)
		start := time.Now()
		var toldAfter time.Duration
		view.listen(func() {
			toldAfter = time.Since(start)
			app.changed()
		})
		view.change(func(state *sidecarTestState) { state.count = 1 })
		synctest.Wait()
		if app.calls() != 1 || toldAfter != 0 {
			t.Fatalf("the first change was told in %d calls after %s", app.calls(), toldAfter)
		}
		for range 1000 {
			view.do(func() {
				view.change(func(state *sidecarTestState) { state.count += 1 })
			})
		}
		synctest.Wait()
		if app.calls() != 1 {
			t.Fatalf("%d calls within one interval", app.calls())
		}
		time.Sleep(view.settings.PublishInterval)
		synctest.Wait()
		if last, _ := app.lastSnapshot(); app.calls() != 2 || last.Count != 1001 {
			t.Fatalf("%d calls, count %d", app.calls(), last.Count)
		}
		view.change(func(state *sidecarTestState) { state.count = 1001 })
		sidecarViewSettle()
		if app.calls() != 2 {
			t.Fatal("an equal state was told")
		}
		app.checkGiven()
		view.Close()
	})
}

// No listener is called after Close, though a change was waiting to be told.
// Close works from a listener.
func TestSidecarViewTellsNothingAfterClose(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{})
		calls := 0
		view.listen(func() {
			calls += 1
			view.do(func() {
				view.change(func(state *sidecarTestState) { state.count += 1 })
			})
			view.Close()
		})
		view.change(func(state *sidecarTestState) { state.count = 1 })
		sidecarViewSettle()
		if calls != 1 {
			t.Fatalf("%d calls", calls)
		}
		if state, _, _ := view.since(0); state.count != 2 {
			t.Fatalf("the snapshot after Close has count %d", state.count)
		}
	})
}

// A listener runs with no lock held: it can call all that an app can.
func TestSidecarViewListenerMayCallBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{})
		var sub Sub
		calls := 0
		sub = view.listen(func() {
			calls += 1
			view.since(0)
			view.Start()
			view.Stop()
			sub.Close()
		})
		for i := range 2 {
			view.change(func(state *sidecarTestState) { state.count = i + 1 })
			sidecarViewSettle()
		}
		if calls != 1 {
			t.Fatalf("%d calls", calls)
		}
		view.Close()
	})
}

// A later ask of the same kind cancels the one before and drops its answer,
// even one that has come. A debounce is a wait at the top of the read.
func TestSidecarViewAskDropsStaleAnswers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{})
		var asks sidecarViewAsks
		var readCount atomic.Int32
		answers := []string{}
		for _, text := range []string{"a", "ab", "abc"} {
			view.do(func() {
				sidecarViewAsk(view, &asks, func(ctx context.Context) (string, error) {
					if err := sidecarViewWait(ctx, 200*time.Millisecond); err != nil {
						return "", err
					}
					readCount.Add(1)
					return text, nil
				}, func(answer string, err error) {
					answers = append(answers, fmt.Sprint(answer, " ", err))
				})
			})
			time.Sleep(100 * time.Millisecond)
		}
		sidecarViewSettle()
		if readCount.Load() != 1 || !slices.Equal(answers, []string{"abc <nil>"}) {
			t.Fatalf("%d reads, answers %v", readCount.Load(), answers)
		}
		// an answer already queued when the later ask is made
		answers = nil
		view.do(func() {
			answered := make(chan struct{})
			sidecarViewAsk(view, &asks, func(ctx context.Context) (string, error) {
				defer close(answered)
				return "stale", nil
			}, func(answer string, err error) {
				answers = append(answers, answer)
			})
			<-answered
			sidecarViewAsk(view, &asks, func(ctx context.Context) (string, error) {
				panic("a source's panic is an error")
			}, func(answer string, err error) {
				answers = append(answers, err.Error())
			})
		})
		sidecarViewSettle()
		if !slices.Equal(answers, []string{"a source's panic is an error"}) {
			t.Fatalf("answers %v", answers)
		}
		view.Close()
	})
}

// Stop ends the subscriptions and drops the answers that are out. Start follows
// again. Each made twice is made once.
func TestSidecarViewStopEndsWhatStartBegan(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		var view *sidecarView[sidecarTestState]
		var asks sidecarViewAsks
		starts, stops, subs, answers := 0, 0, 0, 0
		view = newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{
			start: func() {
				starts += 1
				subs += 1
				view.keep(newSub(func() { subs -= 1 }))
				sidecarViewAsk(view, &asks, func(ctx context.Context) (int, error) {
					return 1, sidecarViewWait(ctx, time.Second)
				}, func(int, error) {
					answers += 1
				})
			},
			stop: func() { stops += 1 },
		})
		view.Start()
		view.Start()
		synctest.Wait()
		if starts != 1 || subs != 1 {
			t.Fatalf("%d starts, %d subscriptions", starts, subs)
		}
		view.Stop()
		view.Stop()
		sidecarViewSettle()
		if stops != 1 || subs != 0 || answers != 0 || asks.asking() {
			t.Fatalf("%d stops, %d subscriptions, %d answers", stops, subs, answers)
		}
		view.Start()
		sidecarViewSettle()
		if starts != 2 || subs != 1 || answers != 1 {
			t.Fatalf("%d starts, %d subscriptions, %d answers", starts, subs, answers)
		}
		view.Close()
		view.Start()
		synctest.Wait()
		if starts != 2 || stops != 2 || subs != 0 {
			t.Fatalf("%d starts, %d stops, %d subscriptions", starts, stops, subs)
		}
	})
}

// Writes go one at a time in the order made, and those made before Close are
// all sent. The owner's end cancels them, and closes the view.
func TestSidecarViewSendsOutliveClose(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		owner, endOwner := context.WithCancel(ownerCtx)
		view := newSidecarTestView(owner, sidecarViewHooks[sidecarTestState]{})
		var sends sidecarViewSends
		var sending atomic.Int32
		sent := make(chan int, 100)
		told := []int{}
		for i := range 3 {
			view.do(func() {
				sidecarViewSend(view, &sends, func(ctx context.Context) (int, error) {
					if 1 < sending.Add(1) {
						t.Error("two writes at once")
					}
					defer sending.Add(-1)
					if err := sidecarViewWait(ctx, time.Second); err != nil {
						return 0, err
					}
					sent <- i
					return i, nil
				}, func(answer int, err error) {
					told = append(told, answer)
				})
			})
		}
		time.Sleep(1500 * time.Millisecond)
		view.Close()
		sidecarViewSettle()
		close(sent)
		order := []int{}
		for i := range sent {
			order = append(order, i)
		}
		if !slices.Equal(order, []int{0, 1, 2}) || !slices.Equal(told, []int{0}) {
			t.Fatalf("sent %v, told of %v", order, told)
		}

		// this view is closed by its owner's end alone
		second := newSidecarTestView(owner, sidecarViewHooks[sidecarTestState]{})
		var lastErr error
		second.do(func() {
			sidecarViewSend(second, &sends, func(ctx context.Context) (int, error) {
				lastErr = sidecarViewWait(ctx, time.Hour)
				return 0, lastErr
			}, func(int, error) {})
		})
		synctest.Wait()
		endOwner()
		synctest.Wait()
		if !errors.Is(lastErr, context.Canceled) {
			t.Fatalf("the owner's end left the write with %v", lastErr)
		}
	})
}

// What a send asks of the person ends with the screen that it was made on, such as a passkey window; the send itself does
// not, and neither does what another screen of the same owner asks.
func TestSidecarViewSendAsksWhileItsScreenIsOpen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		views := []*sidecarView[sidecarTestState]{}
		asked := make([]error, 2)
		sent := make([]error, 2)
		for i := range 2 {
			view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{})
			views = append(views, view)
			sends := &sidecarViewSends{}
			view.do(func() {
				sidecarViewSend(view, sends, func(ctx context.Context) (int, error) {
					openCtx, cancel := sidecarViewOpenCtx(ctx)
					defer cancel()
					asked[i] = sidecarViewWait(openCtx, time.Minute)
					sent[i] = ctx.Err()
					return 0, asked[i]
				}, func(int, error) {})
			})
		}
		synctest.Wait()
		views[0].Close()
		synctest.Wait()
		if !errors.Is(asked[0], context.Canceled) || sent[0] != nil {
			t.Fatalf("the screen that closed asked until %v, and its send ended with %v", asked[0], sent[0])
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if asked[1] != nil || sent[1] != nil {
			t.Fatalf("the open screen's question ended with %v, its send with %v", asked[1], sent[1])
		}
		views[1].Close()
	})
	// outside a view there is only the caller
	ctx, end := context.WithCancel(t.Context())
	openCtx, cancel := sidecarViewOpenCtx(ctx)
	defer cancel()
	if err := openCtx.Err(); err != nil {
		t.Fatal(err)
	}
	end()
	if <-openCtx.Done(); openCtx.Err() == nil {
		t.Fatal("the question outlives its caller")
	}
	// a screen that closed before its send came to ask has asked nobody
	screen, closeScreen := context.WithCancel(t.Context())
	closeScreen()
	sent := context.WithValue(t.Context(), sidecarViewOpenKey{}, screen)
	lateCtx, cancelLate := sidecarViewOpenCtx(sent)
	defer cancelLate()
	if lateCtx.Err() == nil || sent.Err() != nil {
		t.Fatalf("a closed screen still asks: %v, and its send ended with %v", lateCtx.Err(), sent.Err())
	}
}

// What forget clears is gone when Stop returns, and again after an action made
// before it that set it.
func TestSidecarViewForgetsAtStop(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{
			forget: func(state *sidecarTestState) {
				clear(state.secret)
				state.secret = nil
			},
		})
		const cleared = "\x00\x00\x00"
		for _, end := range []func(){view.Stop, view.Close} {
			view.Start()
			secret := []byte("pin")
			view.do(func() {
				view.change(func(state *sidecarTestState) { state.secret = secret })
			})
			synctest.Wait()
			view.since(0)
			laterSecret := []byte("pin")
			release := make(chan struct{})
			view.do(func() { <-release })
			view.do(func() {
				view.change(func(state *sidecarTestState) { state.secret = laterSecret })
			})
			end()
			if view.current().secret != nil || string(secret) != cleared || len(view.held) != 0 {
				t.Fatalf("held %q after it ended", secret)
			}
			close(release)
			synctest.Wait()
			if view.current().secret != nil || string(laterSecret) != cleared {
				t.Fatalf("held %q once the actions ran", laterSecret)
			}
		}
	})
}

type sidecarTestMember struct {
	gone atomic.Bool
}

func (self *sidecarTestMember) current() bool {
	return !self.gone.Load()
}

// A view that shows a member's name and holds their secret.
type sidecarTestMemberView struct {
	*sidecarView[sidecarTestState]
	member *sidecarTestMember
	asks   sidecarViewAsks
	sends  sidecarViewSends
	secret []byte
	told   []string
}

func newSidecarTestMemberView(ownerCtx context.Context) *sidecarTestMemberView {
	self := &sidecarTestMemberView{
		member: &sidecarTestMember{},
		secret: []byte("key"),
	}
	self.sidecarView = newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{
		member: self.member,
		left: func(state *sidecarTestState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		forget: func(state *sidecarTestState) {
			clear(state.secret)
		},
	})
	self.change(func(state *sidecarTestState) {
		state.names = []string{"sam"}
		state.secret = self.secret
		state.read.answered = true
	})
	return self
}

// Fails unless the view left for good, though its member comes back.
func (self *sidecarTestMemberView) checkLeft(t *testing.T) {
	t.Helper()
	self.member.gone.Store(false)
	self.change(func(state *sidecarTestState) {
		state.names = []string{"sam"}
	})
	state, _, held := self.since(2)
	if state.names != nil || state.read.snapshot().State != SidecarReadNotAllowed || held != nil {
		t.Errorf("the view still has %+v", *state)
	}
	if string(self.secret) != "\x00\x00\x00" {
		t.Error("the secret is still held")
	}
	self.Close()
}

// Once the member the view opened for is not current, no snapshot has what was
// theirs.
func TestSidecarViewGivesNothingOfAMemberWhoLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestMemberView(ownerCtx)
		view.since(0)
		view.member.gone.Store(true)
		if state, _, _ := view.since(2); state.names != nil {
			t.Error("a snapshot of a member who left")
		}
		view.checkLeft(t)
	})
}

// Nothing is read or written for a member who left before.
func TestSidecarViewReadsNothingForAMemberWhoLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestMemberView(ownerCtx)
		view.member.gone.Store(true)
		view.do(func() {
			sidecarViewAsk(view.sidecarView, &view.asks, func(ctx context.Context) (string, error) {
				t.Error("read for a member who left")
				return "", nil
			}, func(answer string, err error) {
				t.Error("answered a member who left")
			})
			sidecarViewSend(view.sidecarView, &view.sends, func(ctx context.Context) (string, error) {
				t.Error("written for a member who left")
				return "", nil
			}, func(answer string, err error) {
				view.told = append(view.told, err.Error())
			})
		})
		synctest.Wait()
		if !slices.Equal(view.told, []string{errSidecarViewLeft.Error()}) {
			t.Errorf("a refused write answered %v", view.told)
		}
		view.checkLeft(t)
	})
}

// An answer that comes after the member left is dropped. A write already made
// still tells its answer.
func TestSidecarViewDropsTheAnswersOfAMemberWhoLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestMemberView(ownerCtx)
		view.do(func() {
			sidecarViewAsk(view.sidecarView, &view.asks, func(ctx context.Context) (string, error) {
				return "", sidecarViewWait(ctx, time.Second)
			}, func(answer string, err error) {
				t.Error("answered a member who left")
			})
			sidecarViewSend(view.sidecarView, &view.sends, func(ctx context.Context) (string, error) {
				return "written", sidecarViewWait(ctx, time.Second)
			}, func(answer string, err error) {
				view.told = append(view.told, answer)
			})
		})
		synctest.Wait()
		view.member.gone.Store(true)
		sidecarViewSettle()
		if !slices.Equal(view.told, []string{"written"}) {
			t.Errorf("a write already made answered %v", view.told)
		}
		view.checkLeft(t)
	})
}

// Two states are equal where reflect.DeepEqual says so, whatever they are made of.
func TestSidecarViewEqual(t *testing.T) {
	type row struct {
		key  string
		tags []string
	}
	type state struct {
		sidecarTestState
		rows  []*row
		row   *row
		named map[string]*row
		at    time.Time
		any   any
		share float64
		pair  [2]*row
		call  func()
	}
	first := &row{key: "first", tags: []string{"a"}}
	made := func(change func(state *state)) *state {
		made := &state{rows: []*row{first, {key: "second"}}, row: first, named: map[string]*row{"first": first}, at: time.UnixMilli(1), any: 1}
		if change != nil {
			change(made)
		}
		return made
	}
	base := made(nil)
	states := []*state{
		base,
		made(nil),
		{},
		made(func(state *state) { state.count = 1 }),
		made(func(state *state) { state.names = []string{} }),
		made(func(state *state) { state.names = []string{"name"} }),
		made(func(state *state) { state.secret = []byte("secret") }),
		made(func(state *state) { state.read.errorId = "id" }),
		made(func(state *state) { state.rows = base.rows }),
		made(func(state *state) { state.rows = nil }),
		made(func(state *state) { state.rows = []*row{} }),
		made(func(state *state) { state.rows = []*row{nil, nil} }),
		made(func(state *state) { state.rows = []*row{{key: "first", tags: []string{"a"}}, {key: "second"}} }),
		made(func(state *state) { state.rows = []*row{{key: "first", tags: []string{"b"}}, {key: "second"}} }),
		made(func(state *state) { state.rows = []*row{{key: "second"}, first} }),
		made(func(state *state) { state.row = nil }),
		made(func(state *state) { state.row = &row{key: "first", tags: []string{"a"}} }),
		made(func(state *state) { state.row = &row{key: "other"} }),
		made(func(state *state) { state.named = base.named }),
		made(func(state *state) { state.named = map[string]*row{"first": {key: "other"}} }),
		made(func(state *state) { state.at = time.UnixMilli(2) }),
		made(func(state *state) { state.any = int64(1) }),
		made(func(state *state) { state.any = nil }),
		made(func(state *state) { state.share = math.NaN() }),
		made(func(state *state) { state.pair[1] = first }),
		made(func(state *state) { state.call = func() {} }),
	}
	equalCount := 0
	for i, a := range states {
		for j, b := range states {
			equal := sidecarViewEqual(a, b)
			if equal {
				equalCount += 1
			}
			if equal != reflect.DeepEqual(a, b) && a != b {
				t.Errorf("states %d and %d: equal %v", i, j, equal)
			}
		}
	}
	if equalCount <= len(states) || equalCount == len(states)*len(states) {
		t.Errorf("%d of the pairs are equal", equalCount)
	}
}

// Nothing is read while the view is stopped, whatever asks for it: the next start
// reads.
func TestSidecarViewReadsNothingWhileStopped(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		readCount := 0
		var reader *sidecarReader[sidecarTestState, int]
		view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{
			start: func() { reader.ask(false) },
		})
		reader = &sidecarReader[sidecarTestState, int]{
			view:   view,
			readOf: func(state *sidecarTestState) *sidecarRead { return &state.read },
			read: func(ctx context.Context) (int, error) {
				readCount += 1
				return readCount, nil
			},
			set: func(state *sidecarTestState, answer int) bool {
				state.count = answer
				return false
			},
		}
		check := func(what string, count int) {
			t.Helper()
			sidecarViewSettle()
			if readCount != count {
				t.Fatalf("%d reads after %s, not %d", readCount, what, count)
			}
		}
		view.do(func() { reader.ask(false) })
		check("an ask before the first start", 1)
		view.Start()
		check("a start", 2)
		view.Stop()
		view.do(func() { reader.ask(false) })
		check("a quiet ask while stopped", 2)
		view.do(func() { reader.ask(true) })
		check("the person's ask while stopped", 2)
		view.Start()
		check("another start", 3)
	})
}

// A refusal that hides what is held is one change with its clearing.
func TestSidecarViewHidesAndClearsInOneChange(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		var readErr error
		view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{
			forget: func(state *sidecarTestState) {
				if state.read.hidden != "" {
					state.names = nil
				}
			},
		})
		reader := &sidecarReader[sidecarTestState, []string]{
			view:   view,
			readOf: func(state *sidecarTestState) *sidecarRead { return &state.read },
			read:   func(ctx context.Context) ([]string, error) { return []string{"name"}, readErr },
			set: func(state *sidecarTestState, answer []string) bool {
				state.names = answer
				return false
			},
		}
		view.do(func() { reader.ask(false) })
		sidecarViewSettle()
		before, version, _ := view.since(0)
		if len(before.names) != 1 {
			t.Fatalf("%+v", *before)
		}
		readErr = &sidecarReadError{state: SidecarReadLocked}
		view.do(func() { reader.ask(false) })
		sidecarViewSettle()
		now, nowVersion, held := view.since(version)
		if now.read.hidden != SidecarReadLocked || now.names != nil || nowVersion != version+1 || held != nil {
			t.Fatalf("%+v at %d after %d, held %v", *now, nowVersion, version, held)
		}
	})
}

// A read that was dropped and is asked no more is let go of once it ended, with
// what asked it: a screen that opens one list after another keeps the last.
func TestSidecarViewLetsGoOfWhatIsAskedNoMore(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{})
		view.do(func() {
			for i := range 10 {
				asks := &sidecarViewAsks{}
				sidecarViewAsk(view, asks, func(ctx context.Context) (bool, error) {
					return true, sidecarViewWait(ctx, time.Second)
				}, func(answered bool, err error) {
					if i < 9 {
						t.Error("answered a read that was dropped")
					}
				})
				if i < 9 {
					asks.drop()
				}
			}
		})
		synctest.Wait()
		count := 0
		view.do(func() {
			count = len(view.asks)
		})
		synctest.Wait()
		if count != 1 {
			t.Errorf("%d reads are remembered with one out", count)
		}
		sidecarViewSettle()
		view.do(func() {
			count = len(view.asks)
		})
		synctest.Wait()
		if count != 0 {
			t.Errorf("%d reads are remembered with none out", count)
		}
	})
}

// The states given to apps are remembered as far as the settings say, and those
// an app has moved on from are let go.
func TestSidecarViewRemembersWhatAnAppHolds(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{})
		step := func() {
			view.change(func(state *sidecarTestState) { state.count += 1 })
		}
		_, version, held := view.since(0)
		if version != 1 || held != nil {
			t.Fatalf("version %d, held %v", version, held)
		}
		for range 10 {
			// a version no app reads is not remembered
			step()
			step()
			before := version
			var now *sidecarTestState
			now, version, held = view.since(version)
			if held == nil || held.count != now.count-2 || version != before+2 {
				t.Fatalf("version %d after %d, held %v", version, before, held)
			}
			if len(view.held) != 2 {
				t.Fatalf("%d states are remembered for one app", len(view.held))
			}
		}
		// apps that only ever read whole
		for range 10 {
			step()
			view.since(0)
		}
		if len(view.held) != view.settings.HeldVersionCount {
			t.Fatalf("%d states are remembered", len(view.held))
		}
		if _, _, held := view.since(version); held != nil {
			t.Fatal("a version past the count is still remembered")
		}
		if _, now, held := view.since(9999); held != nil || now <= 0 {
			t.Fatal("a version never given was found")
		}
		view.Close()
	})
}

// What a screen shows for a read, after each run of steps.
func TestSidecarReadShowsWhatIsTrue(t *testing.T) {
	answeredAt := time.UnixMilli(1000)
	failure := errors.New("no")
	offline := &sidecarReadError{offline: true, id: "OFFLINE"}
	type step func(read *sidecarRead)
	answer := func(empty bool) step {
		return func(read *sidecarRead) {
			read.answer(empty)
			read.updatedAtMillis = answeredAt.UnixMilli()
		}
	}
	fail := func(err error) step {
		return func(read *sidecarRead) {
			at := time.Time{}
			if read.answered {
				at = answeredAt
			}
			read.fail(err, at)
		}
	}
	begin := func(asked bool) step {
		return func(read *sidecarRead) { read.begin(asked) }
	}
	for _, c := range []struct {
		why   string
		steps []step
		want  SidecarReadState
	}{
		{"before the first answer", nil,
			SidecarReadState{State: SidecarReadLoading}},
		{"an answer", []step{answer(false)},
			SidecarReadState{State: SidecarReadContent, UpdatedAtMillis: 1000}},
		{"an answer with nothing in it", []step{answer(true)},
			SidecarReadState{State: SidecarReadEmpty, UpdatedAtMillis: 1000}},
		{"a first read that failed is not empty", []step{fail(failure)},
			SidecarReadState{State: SidecarReadFailed, CanRetry: true}},
		{"a first read offline is not empty and not loading", []step{fail(offline)},
			SidecarReadState{State: SidecarReadFailed, Stale: SidecarStaleOffline, CanRetry: true, ErrorId: "OFFLINE"}},
		{"the person retries a failed first read", []step{fail(failure), begin(true)},
			SidecarReadState{State: SidecarReadLoading}},
		{"a quiet retry does not flicker", []step{fail(failure), begin(false)},
			SidecarReadState{State: SidecarReadFailed, CanRetry: true}},
		{"a failed refresh keeps the content", []step{answer(false), fail(failure)},
			SidecarReadState{State: SidecarReadContent, Stale: SidecarStaleRefreshFailed, CanRetry: true, UpdatedAtMillis: 1000}},
		{"offline keeps the content, and there is nothing to retry", []step{answer(false), fail(offline)},
			SidecarReadState{State: SidecarReadContent, Stale: SidecarStaleOffline, UpdatedAtMillis: 1000, ErrorId: "OFFLINE"}},
		{"offline over an empty answer says it is old", []step{answer(true), fail(offline)},
			SidecarReadState{State: SidecarReadEmpty, Stale: SidecarStaleOffline, UpdatedAtMillis: 1000, ErrorId: "OFFLINE"}},
		{"a refresh the person asked for", []step{answer(false), begin(true)},
			SidecarReadState{State: SidecarReadContent, Refreshing: true, UpdatedAtMillis: 1000}},
		{"a quiet refresh", []step{answer(false), begin(false)},
			SidecarReadState{State: SidecarReadContent, UpdatedAtMillis: 1000}},
		{"a missing surface hides an old answer", []step{answer(false), fail(&sidecarReadError{state: SidecarReadUnavailable})},
			SidecarReadState{State: SidecarReadUnavailable, UpdatedAtMillis: 1000}},
		{"a missing permission hides an old answer and is not empty", []step{answer(false), fail(&sidecarReadError{state: SidecarReadNotAllowed, offline: true})},
			SidecarReadState{State: SidecarReadNotAllowed, UpdatedAtMillis: 1000}},
	} {
		read := sidecarRead{}
		for _, step := range c.steps {
			step(&read)
		}
		if c.want.Stale == "" {
			c.want.Stale = SidecarStaleNone
		}
		if got := *read.snapshot(); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.why, got, c.want)
		}
	}
}

// A listener that closes the controller is the last one told, though a change
// has others to tell.
func TestSidecarViewTellsNoOneOnceClosed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{})
		var calls atomic.Int64
		for range 3 {
			view.listen(func() {
				calls.Add(1)
				view.Close()
			})
		}
		view.change(func(state *sidecarTestState) { state.count += 1 })
		sidecarViewSettle()
		if calls := calls.Load(); calls != 1 {
			t.Fatalf("%d calls, of which the first closed", calls)
		}
	})
}

// One read shown whole: a refresh that found nothing new is no change, a failed
// one keeps what is shown, and a refusal that hides it clears it.
func TestSidecarReaderKeepsWhatIsShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{
			forget: func(state *sidecarTestState) { state.names = nil },
		})
		names := []string{"sam"}
		var err error
		reader := &sidecarReader[sidecarTestState, []string]{
			view:   view,
			readOf: func(state *sidecarTestState) *sidecarRead { return &state.read },
			read: func(ctx context.Context) ([]string, error) {
				return slices.Clone(names), err
			},
			set: func(state *sidecarTestState, answer []string) bool {
				state.names = answer
				return len(answer) == 0
			},
		}
		read := func(asked bool) (sidecarTestState, SidecarReadState) {
			view.do(func() { reader.ask(asked) })
			sidecarViewSettle()
			return *view.current(), *view.current().read.snapshot()
		}
		state, shown := read(false)
		firstMillis := shown.UpdatedAtMillis
		if shown.State != SidecarReadContent || firstMillis == 0 || !slices.Equal(state.names, names) {
			t.Fatalf("%+v %+v", state, shown)
		}
		_, version, _ := view.since(0)
		if _, shown = read(false); shown.UpdatedAtMillis != firstMillis {
			t.Fatal("a refresh with nothing new moved the time")
		}
		if _, now, _ := view.since(0); now != version {
			t.Fatalf("a refresh with nothing new is version %d after %d", now, version)
		}
		err = errors.New("no")
		if state, shown = read(true); shown.Stale != SidecarStaleRefreshFailed || !slices.Equal(state.names, names) {
			t.Fatalf("%+v %+v", state, shown)
		}
		if shown.UpdatedAtMillis <= firstMillis {
			t.Fatalf("known right until %d, though it was read again after %d", shown.UpdatedAtMillis, firstMillis)
		}
		err = &sidecarReadError{state: SidecarReadLocked}
		if state, shown = read(false); shown.State != SidecarReadLocked || state.names != nil {
			t.Fatalf("%+v %+v", state, shown)
		}
		err = nil
		if state, shown = read(false); shown.State != SidecarReadContent || !slices.Equal(state.names, names) {
			t.Fatalf("%+v %+v", state, shown)
		}
		view.Close()
	})
}

// A source that changes faster than it answers is shown all the same: the read
// that is out answers, and one more has the last change. The person's own ask
// does not wait for it.
func TestSidecarReaderFollowsAFastSource(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{})
		var changeCount, readCount atomic.Int64
		reader := &sidecarReader[sidecarTestState, int64]{
			view:   view,
			readOf: func(state *sidecarTestState) *sidecarRead { return &state.read },
			read: func(ctx context.Context) (int64, error) {
				readCount.Add(1)
				count := changeCount.Load()
				return count, sidecarViewWait(ctx, 30*time.Millisecond)
			},
			set: func(state *sidecarTestState, answer int64) bool {
				state.count = int(answer)
				return false
			},
		}
		for range 100 {
			changeCount.Add(1)
			view.do(func() { reader.ask(false) })
			time.Sleep(10 * time.Millisecond)
			if 40 < changeCount.Load() && view.current().count == 0 {
				t.Fatal("nothing is shown while the source changes")
			}
		}
		sidecarViewSettle()
		if count := view.current().count; count != 100 {
			t.Errorf("change %d of 100 is shown", count)
		}
		if reads := readCount.Load(); 36 < reads {
			t.Errorf("%d reads of 30ms in a second", reads)
		}
		reads := readCount.Load()
		view.do(func() { reader.ask(false) })
		view.do(func() { reader.ask(true) })
		view.do(func() { reader.ask(true) })
		sidecarViewSettle()
		if now := readCount.Load(); now != reads+3 {
			t.Errorf("%d reads for three asks, of which the last counts", now-reads)
		}
		// what is dropped is neither shown nor read again
		dones := 0
		reader.done = func(err error) { dones += 1 }
		changeCount.Add(1)
		reads = readCount.Load()
		view.do(func() {
			reader.ask(true)
			reader.ask(false)
		})
		view.do(reader.drop)
		sidecarViewSettle()
		if now := readCount.Load(); 1 < now-reads || dones != 0 || view.current().count != 100 || view.current().read.refreshing {
			t.Errorf("%d reads and %d answers after a drop, %+v", now-reads, dones, *view.current())
		}
		view.do(func() {
			reader.ask(false)
			reader.ask(false)
		})
		sidecarViewSettle()
		if dones != 2 || view.current().count != 101 {
			t.Errorf("%d answers for two asks, change %d", dones, view.current().count)
		}
		view.Close()
	})
}

// A text shares what it has with the values before it: what is read out is what
// was added, however it was cut, and never half a character.
func TestSidecarTextAppends(t *testing.T) {
	whole := strings.Repeat("h\u00e9llo \U0001f642 ", 5000)
	for _, cut := range []int{1, 2, 3, 5, 7, 1000, len(whole)} {
		text := sidecarText{}
		values := []sidecarText{}
		read := strings.Builder{}
		for rest := whole; rest != ""; {
			n := min(cut, len(rest))
			next := text.appended(rest[:n])
			rest = rest[n:]
			if !next.extends(&text) {
				t.Fatalf("cut %d: a text does not extend the one before", cut)
			}
			added := next.from(text.byteCount)
			if strings.ToValidUTF8(added, "") != added {
				t.Fatalf("cut %d: %q is cut inside a character", cut, added)
			}
			read.WriteString(added)
			if len(values) < 100 {
				values = append(values, next)
			}
			text = next
		}
		if read.String() != whole || text.from(0) != whole {
			t.Fatalf("cut %d: the text read out differs", cut)
		}
		for i, value := range values {
			if got := value.from(0); got != whole[:len(got)] || len(got) != value.byteCount {
				t.Fatalf("cut %d: value %d changed", cut, i)
			}
		}
	}
	if !reflect.DeepEqual(sidecarTextOf(""), sidecarText{}) {
		t.Fatal("no text is not the empty text")
	}
}

// A text copies what it is given and keeps none of it: a row held until its
// window moves on would keep the whole message it was cut from.
func TestSidecarTextLetsGoOfWhatItWasGiven(t *testing.T) {
	texts := []sidecarText{}
	given := []weak.Pointer[byte]{}
	for _, end := range []string{"", "\u00e9", "\u00e9"[:1]} {
		piece := strings.Repeat("x", 100000) + end
		given = append(given, weak.Make(unsafe.StringData(piece)))
		texts = append(texts, sidecarTextOf(piece))
	}
	if held := sidecarHeldCount(given); held != 0 {
		t.Errorf("%d of %d strings are held by their texts", held, len(given))
	}
	if last := texts[2]; last.byteCount != 100000 || last.end() != 100001 {
		t.Errorf("%d of %d bytes are whole", last.byteCount, last.end())
	}
}

// Two texts that go on from one value do not meet.
func TestSidecarTextsPart(t *testing.T) {
	begin := sidecarTextOf("begin")
	first := begin.appended(" first")
	second := begin.appended(" second")
	if begin.from(0) != "begin" || first.from(0) != "begin first" || second.from(0) != "begin second" {
		t.Fatalf("%q %q %q", begin.from(0), first.from(0), second.from(0))
	}
	if second.extends(&first) || first.extends(&second) {
		t.Fatal("two texts are taken for one")
	}
}

// A text given whole again goes on from the one held when it begins with it.
func TestSidecarTextFollows(t *testing.T) {
	held := sidecarTextOf("held").appended(" text")
	again := sidecarTextOf("held text and more").following(&held)
	if !again.extends(&held) || again.from(held.byteCount) != " and more" || again.from(0) != "held text and more" {
		t.Fatalf("%q was not followed", again.from(0))
	}
	same := sidecarTextOf("held text")
	if same = same.following(&held); !same.extends(&held) || same.byteCount != held.byteCount {
		t.Fatal("the same text is another")
	}
	for _, text := range []string{"held", "other text that is longer", ""} {
		other := sidecarTextOf(text)
		if other = other.following(&held); other.extends(&held) || other.from(0) != text {
			t.Fatalf("%q was taken for the text held", text)
		}
	}
}
