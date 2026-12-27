//go:build !ios_extension && !js

package sdk

// sidecar_run_acts_test.go -- the two acts on one thing of a run that goes on,
// in the bot's own run: each is sent once, a message that comes back is in the
// composer above what was written since, and what did nothing says why.

import (
	"context"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

type testRunActSource struct {
	*testBotRunSource
	reply *sidecar.HarnessRunActReply
}

func (self *testRunActSource) runAct(ctx context.Context, agentId string, act string, ofId string) (*sidecar.HarnessRunActReply, error) {
	if err := self.call(ctx, fmt.Sprintf("act %s %s %s", agentId, act, ofId)); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.reply, nil
}

func TestBotRunStopsAJobAndTakesAMessageBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testRunActSource{testBotRunSource: &testBotRunSource{
			modelList: testBotRunModels(), active: &sidecarBotRunActivity{agentCount: 1}, errs: map[string]error{},
			agentList: []*sidecarBotRunAgent{testBotRunAgent("one", true)},
		}}
		answer := func(state string, text string, err error) {
			source.set(func(base *testBotRunSource) {
				source.reply = &sidecar.HarnessRunActReply{State: state, Text: text}
				base.errs["act"] = err
				base.calls = nil
			})
		}
		sent := func() (acts []string) {
			source.set(func(base *testBotRunSource) {
				for _, call := range base.calls {
					if len(call) > 4 && call[:4] == "act " {
						acts = append(acts, call)
					}
				}
			})
			return
		}
		view := newSidecarBotRunViewController(ownerCtx, source, &testSessionsMember{}, defaultSidecarBotRunSettings())
		view.Start()
		sidecarViewSettle()
		view.SetAgent("one")
		sidecarViewSettle()

		answer(sidecar.HarnessRunActStopping, "", nil)
		view.StopJob("")
		view.StopJob("j1")
		view.StopJob("j1")
		sidecarViewSettle()
		if acts := view.GetSnapshot().Acts; len(sent()) != 1 || sent()[0] != "act one stop_job j1" || !acts.IsStopping("j1") || acts.IsStopping("j2") || acts.Failed != "" {
			t.Fatalf("sent %q: %+v", sent(), acts)
		}

		view.SetDraft("written since")
		sidecarViewSettle()
		version := view.GetSnapshot().DraftVersion
		answer(sidecar.HarnessRunActReturned, "the message", nil)
		view.TakeBack("m1")
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Draft != "the message\n\nwritten since" || snapshot.DraftVersion <= version || snapshot.Acts.ReturnedCount != 1 || snapshot.Acts.IsTakingBack("m1") {
			t.Fatalf("it came back as %q, %+v", snapshot.Draft, snapshot.Acts)
		}

		for _, test := range []struct {
			state    string
			err      error
			failedId string
		}{
			{state: sidecar.HarnessRunActTaken, failedId: SidecarRunActTaken},
			{err: sidecar.ErrHarnessRunActOutdated, failedId: SidecarRunActOlder},
			{err: sidecar.ErrHarnessRunActRefused, failedId: SidecarRunActRefused},
			{err: errSidecarHarnessAgent, failedId: SidecarRunActNotSent},
			{err: context.DeadlineExceeded, failedId: SidecarRunActUnsure},
		} {
			answer(test.state, "", test.err)
			view.TakeBack("m2")
			sidecarViewSettle()
			after := view.GetSnapshot()
			if after.Acts.Failed != SidecarRunActTakeBack || after.Acts.FailedId != test.failedId || after.Acts.OfId != "m2" || after.Draft != snapshot.Draft || after.Acts.ReturnedCount != 1 {
				t.Fatalf("%s %v: %q, %+v", test.state, test.err, after.Draft, after.Acts)
			}
		}
	})
}

// The message was written first, so it stands first.
func TestSidecarReturnedDraft(t *testing.T) {
	for _, test := range [][3]string{{"a", "", "a"}, {"a", " \n", "a"}, {"", "b", "b"}, {"a", "b", "a\n\nb"}} {
		if draft := SidecarReturnedDraft(test[0], test[1]); draft != test[2] {
			t.Errorf("%q over %q is %q", test[0], test[1], draft)
		}
	}
}
