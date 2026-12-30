//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_access_test.go -- asking for access at a blocked endpoint
// (sidecar_bridge_access.go): the people are named before anything is asked, the ask
// goes to them as they were shown, and a request is followed until it is answered.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

// A page of a blocked endpoint whose rule isn't this person's to add, and the answers
// about access to it, which are the test's.
type testBridgeAccessView struct {
	*testBridgeView
	answer *sidecar.ListenersAccess
	err    error
}

func testBridgeAccessAnswer() *sidecar.ListenersAccess {
	return &sidecar.ListenersAccess{
		V: sidecar.ListenersAccessVersion, State: sidecar.ListenersAccessNone, MayAsk: true, Key: "k1", Count: 1,
		Deciders: []*sidecar.ListenersAccessDecider{{MemberId: sidecar.NewId(), Name: "dana@acme.example\nand more", For: sidecar.ListenersAccessForOwner}},
		Roles:    []string{}, DeciderCount: 1,
		DefaultMs: time.Hour.Milliseconds(), MaxMs: (30 * 24 * time.Hour).Milliseconds(),
	}
}

func openTestBridgeAccessView(t *testing.T, ownerCtx context.Context) *testBridgeAccessView {
	t.Helper()
	source := newTestBridgeSource(testBridgeList(testBridgeOwn(""), `{"sidecar":"other","whose":"member","online":true,"entries":[`+
		testBridgeEntry("socket", 5432, `,"badge":"blocked","ask":true`)+`,`+testBridgeEntry("socket", 80, `,"badge":"reachable"`)+`]}`))
	source.planJson = `{"v":1,"plan_id":"plan","rule":"{}","opens_also":[],"may_edit":false}`
	self := &testBridgeAccessView{answer: testBridgeAccessAnswer()}
	source.access = func(act string) (*sidecar.ListenersAccess, error) {
		answer := *self.answer
		return &answer, self.err
	}
	self.testBridgeView = openTestBridgeView(t, ownerCtx, source)
	self.OpenEndpoints("")
	sidecarViewSettle()
	self.OpenEntry(self.endpoint(5432).Key)
	sidecarViewSettle()
	return self
}

// Changes what is answered from now on.
func (self *testBridgeAccessView) answers(change func(answer *sidecar.ListenersAccess), err error) {
	self.source.set(false, func(source *testBridgeSource) {
		answer := *self.answer
		if change != nil {
			change(&answer)
		}
		self.answer, self.err = &answer, err
	})
}

// The calls about access since the last time.
func (self *testBridgeAccessView) asked() string {
	self.source.stateLock.Lock()
	defer self.source.stateLock.Unlock()
	acts := self.source.accessActs
	self.source.accessActs = nil
	return strings.Join(acts, " ")
}

// Who decides, and for how long, is on the page before the person asks; the request
// goes to those people, for the time and with the words the person gave, once; and it
// is followed until it is answered.
func TestSidecarBridgeAccessNamesWhoDecidesAndAsksThem(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := openTestBridgeAccessView(t, ownerCtx)
		access := view.GetSnapshot().Access
		if access == nil || view.asked() != "plan:tcp/5432:0" || access.StateId != SidecarBridgeAccessNone || !access.CanAsk || access.CanCancel ||
			access.Deciders.Len() != 1 || access.DeciderCount != 1 || access.Count != 1 || access.AdminToo || access.RoleIds.Len() != 0 {
			t.Fatalf("before asking: %+v", access)
		}
		if decider := access.Deciders.Get(0); strings.Contains(decider.Name, "\n") || !strings.HasPrefix(decider.Name, "dana@acme.example") || decider.ForId != SidecarBridgeAccessForOwner {
			t.Errorf("the owner: %+v", decider)
		}
		if !slices.Equal(access.HourChoices.getAll(), []int64{1, 24, 7 * 24, 30 * 24}) || access.Hours != 1 || access.ForMillis != time.Hour.Milliseconds() {
			t.Errorf("for %d of %v, %d ms", access.Hours, access.HourChoices.getAll(), access.ForMillis)
		}
		// a longer time is planned for before it is asked, and one that is no choice isn't
		view.SetAccessHours(5)
		view.SetAccessHours(1)
		view.SetAccessHours(24)
		sidecarViewSettle()
		if access := view.GetSnapshot().Access; view.asked() != "plan:tcp/5432:86400000" || access.Hours != 24 || access.ForMillis != (24*time.Hour).Milliseconds() {
			t.Fatalf("for a day: %+v", access)
		}
		view.answers(func(answer *sidecar.ListenersAccess) {
			answer.State, answer.MayAsk = sidecar.ListenersAccessWaiting, false
			answer.AskedMs, answer.UntilMs = 1_700_000_000_000, 1_700_086_400_000
		}, nil)
		view.AskAccess("the shop's database")
		view.AskAccess("again")
		synctest.Wait()
		if access := view.GetSnapshot().Access; view.asked() != "ask:tcp/5432:86400000:k1:the shop's database" || access.StateId != SidecarBridgeAccessWaiting ||
			access.CanAsk || !access.CanCancel || access.StepId != "" || access.UntilMillis != 1_700_086_400_000 {
			t.Fatalf("asked: %+v", access)
		}
		time.Sleep(defaultSidecarBridgeSettings().AccessInterval)
		synctest.Wait()
		if asked := view.asked(); asked != "plan:tcp/5432:86400000" {
			t.Errorf("a request that waits was followed by %q", asked)
		}
		view.answers(func(answer *sidecar.ListenersAccess) { answer.State = sidecar.ListenersAccessGranted }, nil)
		time.Sleep(defaultSidecarBridgeSettings().AccessInterval)
		synctest.Wait()
		if access := view.GetSnapshot().Access; access.StateId != SidecarBridgeAccessGranted || access.CanAsk || access.CanCancel {
			t.Fatalf("granted: %+v", access)
		}
		view.asked()
		time.Sleep(10 * defaultSidecarBridgeSettings().AccessInterval)
		synctest.Wait()
		if asked := view.asked(); asked != "" {
			t.Errorf("an answered request is still asked about: %q", asked)
		}
	})
}

// A request is taken back by a press, and one that is gone by then is no failure.
func TestSidecarBridgeAccessIsTakenBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := openTestBridgeAccessView(t, ownerCtx)
		view.CancelAccess()
		sidecarViewSettle()
		if asked := view.asked(); asked != "plan:tcp/5432:0" {
			t.Fatalf("nothing waits, and it was taken back by %q", asked)
		}
		view.answers(func(answer *sidecar.ListenersAccess) {
			answer.State, answer.MayAsk = sidecar.ListenersAccessWaiting, false
		}, nil)
		view.RetryRule()
		sidecarViewSettle()
		view.asked()
		view.answers(func(answer *sidecar.ListenersAccess) { answer.State, answer.MayAsk = sidecar.ListenersAccessNone, true }, nil)
		view.CancelAccess()
		sidecarViewSettle()
		if access := view.GetSnapshot().Access; view.asked() != "cancel:tcp/5432" || access.StateId != SidecarBridgeAccessNone || !access.CanAsk {
			t.Fatalf("taken back: %+v", access)
		}
	})
}

// What was refused by the core says so, asks nobody, and shows who decides now.
func TestSidecarBridgeAccessThatWasNotAsked(t *testing.T) {
	for _, test := range []struct {
		err  error
		step string
	}{
		{err: sidecar.ErrListenersAccessStale, step: SidecarBridgeAccessChanged},
		{err: sidecar.ErrListenersAccessTooMany, step: SidecarBridgeAccessTooMany},
		{err: sidecar.ErrListenersAccessNoRule},
		{err: errors.New("no answer"), step: SidecarBridgeStepFailed},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			view := openTestBridgeAccessView(t, ownerCtx)
			view.asked()
			view.source.set(false, func(source *testBridgeSource) {
				source.access = func(act string) (*sidecar.ListenersAccess, error) {
					if strings.HasPrefix(act, "ask:") {
						return nil, test.err
					}
					answer := testBridgeAccessAnswer()
					answer.Key, answer.Roles = "k2", []string{"admin"}
					return answer, nil
				}
			})
			view.AskAccess("")
			sidecarViewSettle()
			access := view.GetSnapshot().Access
			if access.StepId != test.step || !access.CanAsk || access.StateId != SidecarBridgeAccessNone || access.RoleIds.Len() != 1 {
				t.Errorf("%v: %+v", test.err, access)
			}
			if asked := view.asked(); asked != "ask:tcp/5432:0:k1: plan:tcp/5432:0" {
				t.Errorf("%v: %q", test.err, asked)
			}
			// the next press asks the people who are shown now
			view.AskAccess("")
			sidecarViewSettle()
			if asked := view.asked(); !strings.HasPrefix(asked, "ask:tcp/5432:0:k2:") {
				t.Errorf("%v: asked again by %q", test.err, asked)
			}
		})
	}
}

// Nothing is asked where nobody can be: no rule lets anyone, or it was refused a moment
// ago. A rule of less than an hour has no choice of hours.
func TestSidecarBridgeAccessThatCantBeAsked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := openTestBridgeAccessView(t, ownerCtx)
		for _, test := range []struct {
			name   string
			change func(answer *sidecar.ListenersAccess)
			state  string
			again  int64
		}{
			{name: "no rule", change: func(answer *sidecar.ListenersAccess) {
				answer.State, answer.MayAsk, answer.Key, answer.Deciders = sidecar.ListenersAccessNoRule, false, "", nil
			}, state: SidecarBridgeAccessNoRule},
			{name: "refused", change: func(answer *sidecar.ListenersAccess) {
				answer.State, answer.MayAsk, answer.Key, answer.AgainMs = sidecar.ListenersAccessRefused, false, "k1", 1_700_003_600_000
			}, state: SidecarBridgeAccessRefused, again: 1_700_003_600_000},
			{name: "not judged yet", change: func(answer *sidecar.ListenersAccess) {
				answer.State, answer.MayAsk, answer.AgainMs = sidecar.ListenersAccessNone, false, 0
			}, state: SidecarBridgeAccessNone},
		} {
			view.answers(test.change, nil)
			view.RetryRule()
			sidecarViewSettle()
			view.asked()
			view.AskAccess("please")
			sidecarViewSettle()
			access := view.GetSnapshot().Access
			if access.StateId != test.state || access.CanAsk || access.CanCancel || access.AgainMillis != test.again || access.Read.State != SidecarReadContent || view.asked() != "" {
				t.Errorf("%s: %+v", test.name, access)
			}
		}
		view.answers(func(answer *sidecar.ListenersAccess) {
			answer.MayAsk, answer.DefaultMs, answer.MaxMs = true, (30 * time.Minute).Milliseconds(), (30 * time.Minute).Milliseconds()
		}, nil)
		view.RetryRule()
		sidecarViewSettle()
		if access := view.GetSnapshot().Access; access.HourChoices.Len() != 0 || access.Hours != 0 || access.ForMillis != (30*time.Minute).Milliseconds() || !access.CanAsk {
			t.Errorf("a rule of half an hour: %+v", access)
		}
	})
}

// The part is drawn only where the person can't open the endpoint themselves: not for
// one that is reached, not for one whose rule is theirs to add, and not where the app
// can't ask, as on ur.io.
func TestSidecarBridgeAccessIsForWhoMayNotAddTheRule(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := openTestBridgeAccessView(t, ownerCtx)
		view.OpenEntry(view.endpoint(80).Key)
		sidecarViewSettle()
		view.asked()
		if access := view.GetSnapshot().Access; access != nil {
			t.Errorf("a reachable endpoint: %+v", access)
		}
		view.source.set(false, func(source *testBridgeSource) {
			source.planJson = `{"v":1,"plan_id":"plan","rule":"{}","opens_also":[],"may_edit":true}`
		})
		view.OpenEntry(view.endpoint(5432).Key)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Access != nil || !snapshot.Rule.CanAdd || view.asked() != "" {
			t.Errorf("one whose rule the person adds: %+v", snapshot.Access)
		}
		view.source.set(false, func(source *testBridgeSource) {
			source.access = nil
			source.planJson = `{"v":1,"plan_id":"plan","rule":"{}","opens_also":[],"may_edit":false}`
		})
		view.RetryRule()
		sidecarViewSettle()
		if access := view.GetSnapshot().Access; access != nil {
			t.Errorf("an app that can't ask: %+v", access)
		}
	})
}
