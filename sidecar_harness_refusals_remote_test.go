//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// What ur daemon refuses on the bot tab's screens: a refusal crosses the control socket as its text, and each screen
// says of it what it says where the core refuses in this process.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A daemon that refuses each of the screens' calls with one error of the core's.
type testHarnessRefusals struct {
	stateLock sync.Mutex
	refusal   error
	callCount int
}

func (self *testHarnessRefusals) refuse(err error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.refusal = err
	self.callCount = 0
}

func (self *testHarnessRefusals) wasCalled() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return 0 < self.callCount
}

func (self *testHarnessRefusals) methods(names ...string) []*sidecar.DaemonMethod {
	methods := []*sidecar.DaemonMethod{}
	for _, name := range names {
		methods = append(methods, &sidecar.DaemonMethod{Name: name, Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.callCount += 1
			// the core puts words of its own around its error
			return nil, fmt.Errorf("around: %w: and more", self.refusal)
		}})
	}
	return methods
}

func TestSidecarHarnessRefusalsKeepTheirMeaningOverTheDaemon(t *testing.T) {
	refusals := &testHarnessRefusals{}
	owner, _ := newTestDaemonPair(t, newTestEnrolledSidecar(t).Core(), refusals.methods(
		sidecar.HarnessDaemonMethodDeadline,
		sidecar.HarnessDaemonMethodRespondQuestion,
		sidecar.HarnessDaemonMethodInstructionsSet,
		sidecar.HarnessDaemonMethodContinuePlan,
		sidecar.HarnessDaemonMethodContinue,
		sidecar.DaemonMethodAgentsGraph,
	))
	harness, err := owner.NewHarness("{}")
	if err != nil {
		t.Fatal(err)
	}
	agentId, runId := sidecar.NewId().String(), sidecar.NewId().String()

	deadline := newSidecarRunDeadlineSource(owner)
	readCard := func() error {
		card, err := deadline.read(t.Context(), agentId)
		if err == nil && card != nil {
			return errors.New("there is a card")
		}
		return err
	}
	agents := &sidecarAgentCoreSource{calls: newSidecarAgentsCalls(owner), history: sidecarAgentHistoryOf(owner)}
	readAgent := func() error {
		card, err := agents.card(t.Context(), "reader")
		if err == nil && card != nil {
			return errors.New("there is an agent")
		}
		return err
	}
	instructions := newSidecarAgentInstructionsSource(owner)
	writeInstructions := func() error {
		return instructions.write(t.Context(), sidecar.NewId().String(), "before", "after")
	}
	sessions := newSidecarSessionsSource(owner, nil)
	planSession := func() error {
		_, err := sessions.plan(t.Context(), sidecarSessionStart{runId: runId}, "")
		return err
	}
	continueSession := func() error {
		_, err := sessions.continueRun(t.Context(), sidecarSessionStart{runId: runId}, "")
		return err
	}
	answerQuestion := func() error {
		return harness.RespondQuestion(agentId, runId,
			fmt.Sprintf(`{"id":%q,"answers":[{"question":0,"choices":[0]}]}`, sidecar.NewId()))
	}

	isNil := func(err error) bool { return err == nil }
	is := func(expected error) func(err error) bool {
		return func(err error) bool { return errors.Is(err, expected) }
	}
	hasId := func(id string) func(err error) bool {
		return func(err error) bool { return err != nil && sidecarErrorIdOf(err) == id }
	}
	for _, test := range []struct {
		name    string
		refusal error
		call    func() error
		says    func(err error) bool
	}{
		{name: "a session never prompted has no deadline", refusal: sidecar.ErrHarnessNotPrompted, call: readCard, says: isNil},
		{name: "an agent that closed has no deadline", refusal: sidecar.ErrHarnessAgentUnknown, call: readCard, says: isNil},
		{name: "a deadline that cannot be read", refusal: sidecar.ErrHarnessPersonOnly, call: readCard, says: hasId("")},
		{name: "a question answered elsewhere", refusal: sidecar.ErrHarnessQuestionNotPending, call: answerQuestion,
			says: is(sidecar.ErrHarnessQuestionNotPending)},
		{name: "instructions changed elsewhere", refusal: sidecar.ErrHarnessInstructionsChanged, call: writeInstructions,
			says: is(errSidecarAgentInstructionsChanged)},
		{name: "a config that keeps changing", refusal: sidecar.ErrHarnessConfigConflict, call: writeInstructions,
			says: is(errSidecarAgentInstructionsChanged)},
		{name: "the plan of a live session", refusal: sidecar.ErrSessionContinueLive, call: planSession, says: hasId(SidecarSessionErrorLive)},
		{name: "the plan of a session not held here", refusal: sidecar.ErrSessionContinueUnheld, call: planSession,
			says: hasId(SidecarSessionErrorNotHeld)},
		{name: "a session that went live", refusal: sidecar.ErrSessionContinueLive, call: continueSession, says: hasId(SidecarSessionErrorLive)},
		{name: "a session whose context cannot go on", refusal: sidecar.ErrSessionContinueRefused, call: continueSession,
			says: hasId(SidecarSessionErrorContext)},
		{name: "an agent of no such name", refusal: sidecar.ErrAgentCardAbsent, call: readAgent, says: isNil},
	} {
		refusals.refuse(test.refusal)
		if err := test.call(); !test.says(err) {
			t.Errorf("%s: %v", test.name, err)
		}
		if !refusals.wasCalled() {
			t.Errorf("%s: the daemon was not asked", test.name)
		}
	}
}

// A refusal for an entry that nobody checked crosses with what the screen says of it: the device, and the last entry
// before it that was checked.
func TestSidecarSessionNotCheckedKeepsItsOfferOverTheDaemon(t *testing.T) {
	refusals := &testHarnessRefusals{}
	owner, _ := newTestDaemonPair(t, newTestEnrolledSidecar(t).Core(), refusals.methods(sidecar.HarnessDaemonMethodContinuePlan, sidecar.HarnessDaemonMethodContinue))
	// the bot's own, which the sessions are asked of
	if _, err := owner.NewHarness("{}"); err != nil {
		t.Fatal(err)
	}
	sessions := newSidecarSessionsSource(owner, nil)
	unchecked := &sidecar.SessionUncheckedError{RunId: sidecar.NewId(), NodeId: sidecar.NewId(), WriterSidecarId: sidecar.NewId(), TimeMillis: 1_700_000_100_000}
	last := &sidecar.SessionCheckedNode{RunId: unchecked.RunId, NodeId: sidecar.NewId(), TimeMillis: 1_700_000_000_000}
	start := sidecarSessionStart{runId: unchecked.RunId.String()}
	for name, call := range map[string]func() error{
		"the plan": func() error { _, err := sessions.plan(t.Context(), start, ""); return err },
		"the send": func() error { _, err := sessions.continueRun(t.Context(), start, ""); return err },
	} {
		for _, checked := range []*sidecar.SessionCheckedNode{last, nil} {
			refusal := *unchecked
			refusal.Last = checked
			refusals.refuse(&refusal)
			err := call()
			var notChecked *sidecarSessionNotCheckedError
			if !errors.As(err, &notChecked) || notChecked.deviceId != unchecked.WriterSidecarId.String() || sidecarErrorIdOf(err) != SidecarSessionErrorNotChecked {
				t.Fatalf("%s: %v", name, err)
			}
			switch {
			case checked == nil:
				if notChecked.last != nil {
					t.Errorf("%s offers %+v where nothing was checked", name, *notChecked.last)
				}
			case notChecked.last == nil, notChecked.last.TimeMillis != last.TimeMillis,
				notChecked.last.start != sidecarSessionStart{runId: last.RunId.String(), nodeId: last.NodeId.String()}:
				t.Errorf("%s offers %+v", name, notChecked.last)
			}
		}
	}
}
