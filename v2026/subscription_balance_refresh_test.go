//go:build !ios_extension

package sdk

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Step-driven tests of the controller's polling, without its run loop: each
// step() is one turn of the machine on a fixed clock, and the fake fetch holds
// each fetch's callback until the test answers it. Nothing here waits on time.

// A fetch the controller launched and the test has not answered yet.
type heldBalanceFetches struct {
	callbacks []SubscriptionBalanceCallback
}

func (self *heldBalanceFetches) fetch(storefrontCountry string, callback SubscriptionBalanceCallback) {
	self.callbacks = append(self.callbacks, callback)
}

// Answers the oldest held fetch.
func (self *heldBalanceFetches) answer(t *testing.T, result *SubscriptionBalanceResult, err error) {
	t.Helper()
	if len(self.callbacks) == 0 {
		t.Fatal("no fetch to answer")
	}
	callback := self.callbacks[0]
	self.callbacks = self.callbacks[1:]
	callback.Result(result, err)
}

// A controller without its run loop, on a clock that moves only when the test
// moves it (advance), whose fetches the test answers.
func newSteppedSubscriptionBalanceVc(t *testing.T, byJwt string) (vc *SubscriptionBalanceViewController, fetches *heldBalanceFetches, advance func(time.Duration)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	clientStrategy := connect.NewClientStrategyWithDefaults(ctx)
	api := NewApi(ctx, clientStrategy, "http://127.0.0.1:0")
	api.SetByJwt(byJwt)
	vc = newSubscriptionBalanceViewControllerWithoutRun(ctx, api)
	fetches = &heldBalanceFetches{}
	vc.fetchFunc = fetches.fetch
	now := time.Unix(1_800_000_000, 0)
	vc.nowFunc = func() time.Time { return now }
	advance = func(d time.Duration) { now = now.Add(d) }
	t.Cleanup(func() {
		vc.Close()
		api.Close()
		cancel()
		_ = api.CloseAndWait(context.Background())
		clientStrategy.Close()
	})
	return vc, fetches, advance
}

// What a RefreshThen caller was told, in order.
type refreshAnswers struct {
	oks []bool
}

func (self *refreshAnswers) BalanceRefreshed(ok bool) {
	self.oks = append(self.oks, ok)
}

// A RefreshThen caller is told only once a fetch launched after its call has
// settled: an answer to a fetch already in flight may predate what it waits
// for (a sign-in method added, a redeem).
func TestRefreshThenWaitsForAFetchLaunchedAfterTheCall(t *testing.T) {
	vc, fetches, _ := newSteppedSubscriptionBalanceVc(t, testSubscriptionJwt(t, false, false))
	vc.Start()
	vc.step()
	if len(fetches.callbacks) != 1 {
		t.Fatalf("Start launched %d fetches, want 1", len(fetches.callbacks))
	}

	answers := &refreshAnswers{}
	vc.RefreshThen(answers)
	// the fetch in flight answers: not the caller's
	fetches.answer(t, testBalanceResult(100, 50, 0, ""), nil)
	if len(answers.oks) != 0 {
		t.Fatalf("told %v by a fetch launched before the call", answers.oks)
	}
	// the forced fetch launches and answers
	vc.step()
	if len(fetches.callbacks) != 1 {
		t.Fatalf("RefreshThen launched %d fetches, want 1", len(fetches.callbacks))
	}
	fetches.answer(t, testBalanceResult(100, 40, 0, ""), nil)
	if len(answers.oks) != 1 || !answers.oks[0] {
		t.Fatalf("told %v, want one true", answers.oks)
	}
	// and the caller reads that answer
	if got := vc.GetAvailableByteCount(); got != 40 {
		t.Errorf("available = %d, want the refreshed 40", got)
	}
}

// A failed fetch, a sign-out and no session at all each tell the caller false.
func TestRefreshThenFailureStopAndNoSession(t *testing.T) {
	vc, fetches, _ := newSteppedSubscriptionBalanceVc(t, testSubscriptionJwt(t, false, false))

	// no session: told at once
	notStarted := &refreshAnswers{}
	vc.RefreshThen(notStarted)
	if len(notStarted.oks) != 1 || notStarted.oks[0] {
		t.Fatalf("before Start: told %v, want one false", notStarted.oks)
	}

	vc.Start()
	failed := &refreshAnswers{}
	vc.RefreshThen(failed)
	vc.step()
	fetches.answer(t, nil, errors.New("503 Service Unavailable"))
	if len(failed.oks) != 1 || failed.oks[0] {
		t.Fatalf("a failed fetch: told %v, want one false", failed.oks)
	}

	stopped := &refreshAnswers{}
	vc.RefreshThen(stopped)
	vc.Stop()
	if len(stopped.oks) != 1 || stopped.oks[0] {
		t.Fatalf("a sign-out: told %v, want one false", stopped.oks)
	}
}

// A Pro network with data left stops the background poll, and coming back to
// the foreground reads the balance again anyway: a plan bought or lapsed on
// the web lands on the next foreground. Apple polled only while not Pro, so a
// Pro network stayed stale until Account opened or the app relaunched.
func TestForegroundRefetchesForAProNetworkWithBalance(t *testing.T) {
	vc, fetches, _ := newSteppedSubscriptionBalanceVc(t, testSubscriptionJwt(t, true, false))
	vc.Start()
	vc.step()
	fetches.answer(t, testBalanceResult(100, 50, 0, "stripe"), nil)
	if !vc.GetIsPro() {
		t.Fatal("the Pro answer did not load")
	}
	// the background poll has stopped: no fetch is due
	vc.step()
	if len(fetches.callbacks) != 0 {
		t.Fatalf("a Pro network with data left still polls: %d fetches", len(fetches.callbacks))
	}

	vc.SetForeground(false)
	vc.step()
	if len(fetches.callbacks) != 0 {
		t.Fatal("polled while in the background")
	}
	vc.SetForeground(true)
	vc.step()
	if len(fetches.callbacks) != 1 {
		t.Fatalf("the foreground launched %d fetches, want 1", len(fetches.callbacks))
	}
	// a lapse on the web shows on that read
	fetches.answer(t, testBalanceResult(100, 50, 0, ""), nil)
	if vc.GetIsPro() {
		t.Error("the lapse did not show after the foreground read")
	}
}

// The confirmation states a listener heard, in order.
type confirmationStates struct {
	states []string
}

func (self *confirmationStates) PurchaseConfirmationStateChanged(state string) {
	self.states = append(self.states, state)
}

func (self *confirmationStates) last() string {
	if len(self.states) == 0 {
		return ""
	}
	return self.states[len(self.states)-1]
}

// A plan purchase on a network that is already Pro (a store renewal, a
// restore, a purchase on another device) confirms at the next read. The
// baseline rule waits for Pro to flip or data to grow, which never happens
// there, so the poll would run out its budget and the app would say the
// purchase could not be confirmed.
func TestPlanPurchaseConfirmationOfAProNetworkConfirmsAtTheNextRead(t *testing.T) {
	for _, plan := range []bool{true, false} {
		vc, fetches, _ := newSteppedSubscriptionBalanceVc(t, testSubscriptionJwt(t, true, false))
		states := &confirmationStates{}
		vc.AddPurchaseConfirmationListener(states)
		vc.Start()
		vc.step()
		fetches.answer(t, testBalanceResult(100, 50, 0, "apple"), nil)

		if plan {
			vc.StartPlanPurchaseConfirmation()
		} else {
			vc.StartPurchaseConfirmation()
		}
		vc.step()
		fetches.answer(t, testBalanceResult(100, 50, 0, "apple"), nil)
		if plan && states.last() != PurchaseConfirmationStateConfirmed {
			t.Errorf("plan confirmation of a Pro network: %v, want confirmed", states.states)
		}
		// the baseline rule, for a purchase that may add data, keeps waiting
		if !plan && states.last() != PurchaseConfirmationStateWaitingForConfirmation {
			t.Errorf("baseline confirmation of an unchanged Pro network: %v, want still waiting", states.states)
		}
	}
}

// A plan purchase on a Free network waits for the server's Pro.
func TestPlanPurchaseConfirmationWaitsForPro(t *testing.T) {
	vc, fetches, advance := newSteppedSubscriptionBalanceVc(t, testSubscriptionJwt(t, false, false))
	states := &confirmationStates{}
	vc.AddPurchaseConfirmationListener(states)
	vc.Start()
	vc.step()
	fetches.answer(t, testBalanceResult(100, 50, 0, ""), nil)

	vc.StartPlanPurchaseConfirmation()
	vc.step()
	fetches.answer(t, testBalanceResult(100, 50, 0, ""), nil)
	if states.last() != PurchaseConfirmationStateWaitingForConfirmation {
		t.Fatalf("confirmed before Pro: %v", states.states)
	}
	// the next confirmation poll
	advance(vc.settings.ConfirmationPollInterval)
	vc.step()
	fetches.answer(t, testBalanceResult(1000, 1000, 0, "apple"), nil)
	if states.last() != PurchaseConfirmationStateConfirmed {
		t.Errorf("Pro landed: %v, want confirmed", states.states)
	}
}

// A refused card ends its confirmation at once, idle and with no give-up,
// while the controller keeps its session poll.
func TestCancelPurchaseConfirmationEndsItWithoutGivingUp(t *testing.T) {
	vc, fetches, _ := newSteppedSubscriptionBalanceVc(t, testSubscriptionJwt(t, false, false))
	states := &confirmationStates{}
	vc.AddPurchaseConfirmationListener(states)
	vc.Start()
	vc.step()
	fetches.answer(t, testBalanceResult(100, 50, 0, ""), nil)

	vc.StartPlanPurchaseConfirmation()
	vc.CancelPurchaseConfirmation()
	if states.last() != PurchaseConfirmationStateIdle || vc.GetPurchaseConfirmationState() != PurchaseConfirmationStateIdle {
		t.Fatalf("after the cancel: %v", states.states)
	}
	for _, state := range states.states {
		if state == PurchaseConfirmationStateConfirmationGaveUp {
			t.Fatalf("the cancel gave up: %v", states.states)
		}
	}
	// still started: an explicit refresh reads the balance
	vc.Refresh()
	vc.step()
	if len(fetches.callbacks) == 0 {
		t.Error("the session poll stopped with the cancel")
	}
}
