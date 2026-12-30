//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A daemon's queue of private questions, over a session in memory.
type testHumanDaemon struct {
	t *testing.T

	stateLock sync.Mutex
	version   int
	changed   chan struct{}
	requests  []*sidecarControlHumanRequest
	// how the next submits end; none left is submitted
	outcomes []string
	submits  []*sidecarControlHumanSubmitParams
	declines []sidecar.Id
}

// Changes the queue and wakes its waits.
func (self *testHumanDaemon) change(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
	self.version += 1
	close(self.changed)
	self.changed = make(chan struct{})
}

func (self *testHumanDaemon) remove(requestId sidecar.Id) {
	self.requests = slices.DeleteFunc(slices.Clone(self.requests), func(request *sidecarControlHumanRequest) bool { return request.Request.RequestId == requestId })
}

func (self *testHumanDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	reply := func(value any) error {
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		return json.Unmarshal(encoded, result)
	}
	switch method {
	case sidecarControlMethodHumanPending:
		if quiet, _ := ctx.Value(sidecarQuietKey{}).(bool); !quiet || confirmed {
			self.t.Error("the wait counts as the person's use")
		}
		after := params.(*sidecarControlHumanPendingParams).After
		for {
			self.stateLock.Lock()
			cursor, changed, requests := strconv.Itoa(self.version), self.changed, slices.Clone(self.requests)
			self.stateLock.Unlock()
			if cursor != after {
				return reply(&sidecarControlHumanPendingReply{Cursor: cursor, Requests: requests})
			}
			select {
			case <-changed:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	case sidecarControlMethodHumanSubmit:
		given := params.(*sidecarControlHumanSubmitParams)
		kept := *given
		kept.Values = nil
		for _, value := range given.Values {
			kept.Values = append(kept.Values, slices.Clone(value))
		}
		outcome := "submitted"
		self.change(func() {
			self.submits = append(self.submits, &kept)
			if len(self.outcomes) != 0 {
				outcome, self.outcomes = self.outcomes[0], self.outcomes[1:]
			}
			if outcome == "submitted" {
				self.remove(given.Shown.RequestId)
			}
		})
		return reply(&sidecarControlHumanSubmitReply{Outcome: outcome})
	case sidecarControlMethodHumanDecline:
		requestId := params.(*sidecarControlHumanDeclineParams).RequestId
		self.change(func() {
			self.declines = append(self.declines, requestId)
			self.remove(requestId)
		})
		return reply(map[string]bool{"declined": true})
	}
	return &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}
}

func (self *testHumanDaemon) close() {}

// A desktop app shows what the daemon's queue holds for the person, hands one answer back with its uses, shows the
// request again where it was not confirmed, and says nothing ended where a terminal answers it.
func TestSidecarDesktopAnswersTheDaemonsPrivateQuestions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	daemon := &testHumanDaemon{t: t, changed: make(chan struct{}), outcomes: []string{sidecarControlHumanUnverified}}
	question := func(label string) *sidecarControlHumanRequest {
		return &sidecarControlHumanRequest{AgentName: "build-helper", Once: true, Request: sidecar.HumanInputRequest{
			RequestId: sidecar.NewId(), RunId: sidecar.NewId(), NotAfterMs: time.Now().Add(time.Hour).UnixMilli(), Call: "stand-in",
			Destination: sidecar.HumanDestination{Origin: "https://demo.example:443"}, Fields: []sidecar.HumanInputField{{Kind: "password", Label: label}},
		}}
	}
	first, second, third := question("first"), question("second"), question("third")
	backend := &sidecarRemoteBackend{ctx: ctx, cancel: cancel, settings: defaultSidecarRemoteSettings(), dial: func(context.Context) (sidecarControlChannel, error) {
		return daemon, nil
	}}
	owner := &Sidecar{ctx: ctx, remote: backend}
	view := owner.OpenHumanInputViewController()
	if view == nil {
		t.Fatal("a desktop app has no dialog for its daemon")
	}
	defer view.Close()
	view.Start()
	await := func(what string, done func(shown *SidecarHumanInputSnapshot) bool) *SidecarHumanInputSnapshot {
		t.Helper()
		for {
			if shown := view.GetSnapshot(); done(shown) {
				return shown
			}
			select {
			case <-ctx.Done():
				t.Fatalf("%s: %+v", what, view.GetSnapshot())
			case <-time.After(time.Millisecond):
			}
		}
	}
	of := func(request *sidecarControlHumanRequest) func(shown *SidecarHumanInputSnapshot) bool {
		return func(shown *SidecarHumanInputSnapshot) bool {
			return shown.RequestId == request.Request.RequestId.String()
		}
	}
	submit := func(shown *SidecarHumanInputSnapshot, value string) {
		t.Helper()
		inputs := NewSidecarPrivateInputs()
		if err := inputs.Add([]byte(value), false, false); err != nil {
			t.Fatal(err)
		}
		connect.AssertEqual(t, view.Submit(shown.RequestVersion, inputs), nil)
	}

	daemon.change(func() { daemon.requests = append(daemon.requests, first) })
	shown := await("the first question", of(first))
	connect.AssertEqual(t, shown.CanSubmit, true)
	connect.AssertEqual(t, shown.Agent, "build-helper")
	connect.AssertEqual(t, shown.Fields.Get(0).CanSave, false)
	connect.AssertEqual(t, shown.Fields.Get(0).CanUseForRun, false)
	submit(shown, "synthetic plum")
	shown = await("the question once more", func(shown *SidecarHumanInputSnapshot) bool { return of(first)(shown) && shown.Unverified })
	submit(shown, "synthetic pear")
	given := func() []*sidecarControlHumanSubmitParams {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		return slices.Clone(daemon.submits)
	}
	// the dialog closes as the person answers, which is before the daemon has the answer
	await("the end", func(shown *SidecarHumanInputSnapshot) bool {
		return 2 <= len(given()) && shown.RequestId == "" && shown.EndedReason == ""
	})
	submits := given()
	if len(submits) != 2 || string(submits[0].Values[0]) != "synthetic plum" || string(submits[1].Values[0]) != "synthetic pear" ||
		submits[1].Shown.RequestId != first.Request.RequestId || !slices.Equal(submits[1].Uses, []string{""}) {
		t.Fatalf("the daemon was given %d answers", len(submits))
	}

	// a terminal answers the second one, unconfirmed, and then the person declines it here
	daemon.change(func() { daemon.requests = append(daemon.requests, second) })
	await("the second question", of(second))
	answering := *second
	answering.Answering = true
	daemon.change(func() { daemon.requests = []*sidecarControlHumanRequest{&answering} })
	await("the question at a terminal", func(shown *SidecarHumanInputSnapshot) bool { return shown.RequestId == "" && shown.EndedReason == "" })
	daemon.change(func() { daemon.requests = []*sidecarControlHumanRequest{second} })
	shown = await("the second question again", of(second))
	connect.AssertEqual(t, view.Decline(shown.RequestVersion), nil)
	await("the declined question gone", func(shown *SidecarHumanInputSnapshot) bool {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		return shown.RequestId == "" && slices.Equal(daemon.declines, []sidecar.Id{second.Request.RequestId})
	})

	// one that its run took back says so
	daemon.change(func() { daemon.requests = append(daemon.requests, third) })
	await("the third question", of(third))
	daemon.change(func() { daemon.remove(third.Request.RequestId) })
	await("the end of the third", func(shown *SidecarHumanInputSnapshot) bool {
		return shown.RequestId == "" && shown.EndedReason == SidecarHumanInputWithdrawn
	})
}
