//go:build !ios_extension && !js

package sdk

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A mailbox whose mail can go on, its code 123456.
type testMailForwarding struct {
	*testMailbox
	status   sidecar.MailForwardStatus
	requests []*sidecar.MailForwardRequest
	readErr  error
	writeErr error
	waiting  time.Duration
}

func newTestMailForwarding() *testMailForwarding {
	return &testMailForwarding{testMailbox: newTestMailbox(0), status: sidecar.MailForwardStatus{
		DayMaxCount: 100, DayEndMillis: 1, Sources: []*sidecar.MailForwardSource{
			{Kind: sidecar.MailForwardSourceAddress, Address: "ann@net.example"},
			{Kind: sidecar.MailForwardSourceAddress, Address: "bo@net.example"},
			{Kind: sidecar.MailForwardSourceCategory, Address: "shop@otter-4821.net.example", Label: "otter-4821"},
		},
	}}
}

// The status as it stands, its parts its own.
func (self *testMailForwarding) copied() *sidecar.MailForwardStatus {
	status := self.status
	status.Sources = nil
	for _, source := range self.status.Sources {
		one := *source
		status.Sources = append(status.Sources, &one)
	}
	return &status
}

func (self *testMailForwarding) readForwarding(ctx context.Context) (*sidecar.MailForwardStatus, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.readErr != nil {
		return nil, self.readErr
	}
	return self.copied(), nil
}

func (self *testMailForwarding) changeForwarding(ctx context.Context, request *sidecar.MailForwardRequest) (*sidecar.MailForwardStatus, error) {
	var delay time.Duration
	self.do(func() { delay = self.waiting })
	if err := sidecarViewWait(ctx, delay); err != nil {
		return nil, err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	self.requests = append(self.requests, request)
	if err := self.writeErr; err != nil {
		self.writeErr = nil
		return nil, err
	}
	sources := request.Sources
	switch request.Action {
	case sidecar.MailForwardActionSet:
		self.status.Code = &sidecar.MailForwardCode{Address: request.Address, ExpiresMillis: 1, TriesLeft: 5}
		for _, source := range sources {
			if source == "otter-4821" {
				self.status.Code.Burners = append(self.status.Code.Burners, source)
			} else {
				self.status.Code.Addresses = append(self.status.Code.Addresses, source)
			}
		}
		return self.copied(), nil
	case sidecar.MailForwardActionConfirm:
		if request.Code != "123456" {
			self.status.Code.TriesLeft -= 1
			return nil, sidecarMailRefusalOf(sidecar.ErrMailForwardCodeWrong)
		}
		sources = append(slices.Clone(self.status.Code.Burners), self.status.Code.Addresses...)
		self.status.Address, self.status.Pause, self.status.Code = self.status.Code.Address, sidecar.MailForwardRuns, nil
	case sidecar.MailForwardActionDrop:
		self.status.Code = nil
		return self.copied(), nil
	case sidecar.MailForwardActionEnd:
		self.status.Address, self.status.Code = "", nil
	}
	for _, source := range self.status.Sources {
		source.On = slices.Contains(sources, source.Label) || slices.Contains(sources, source.Address)
	}
	return self.copied(), nil
}

func openTestMailForwarding(ctx context.Context, forwarding *testMailForwarding) *SidecarMailForwardingViewController {
	desk := newSidecarMailDesk(ctx, forwarding, defaultSidecarMailDeskSettings())
	view := newSidecarMailForwardingViewController(ctx, forwarding, desk, defaultSidecarMailForwardingSettings())
	view.Start()
	sidecarViewSettle()
	return view
}

// The request asked last, and how many were.
func (self *testMailForwarding) last() (request *sidecar.MailForwardRequest, count int) {
	self.do(func() {
		if count = len(self.requests); 0 < count {
			request = self.requests[count-1]
		}
	})
	return
}

// The first address is chosen as it opens. An address that is none sends no code; one that is gets one, once. A code that
// can't be one costs no try, a wrong one costs one, and the right one turns forwarding on for what was chosen.
func TestMailForwardingTakesTheAddresssCode(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		forwarding := newTestMailForwarding()
		view := openTestMailForwarding(ctx, forwarding)
		snapshot := view.GetSnapshot()
		if snapshot.StateId != SidecarMailForwardingOff || snapshot.Sources.Len() != 3 || !snapshot.Sources.Get(0).On || snapshot.Sources.Get(1).On ||
			snapshot.OnCount != 1 || snapshot.LimitCount != 100 || snapshot.CanSendCode || snapshot.CanSave || snapshot.CanConfirm || snapshot.CanTurnOff {
			t.Fatalf("it opens as %+v", snapshot)
		}
		view.EditAddress("me at home")
		view.SendCode()
		sidecarViewSettle()
		if snapshot = view.GetSnapshot(); !snapshot.AddressInvalid || snapshot.CanSendCode {
			t.Fatalf("no address reads as %+v", snapshot)
		}
		view.EditAddress(" me@personal.example ")
		view.SetSource(SidecarMailForwardingCategory+":otter-4821", true)
		sidecarViewSettle()
		if snapshot = view.GetSnapshot(); snapshot.AddressInvalid || !snapshot.CanSendCode || snapshot.OnCount != 2 {
			t.Fatalf("an address reads as %+v", snapshot)
		}
		forwarding.do(func() { forwarding.waiting = time.Second })
		view.SendCode()
		view.SendCode()
		time.Sleep(time.Millisecond)
		if snapshot = view.GetSnapshot(); snapshot.Task == nil || snapshot.Task.State != SidecarMailTaskRunning || snapshot.CanSendCode {
			t.Fatalf("while it is sent it is %+v", snapshot)
		}
		sidecarViewSettle()
		request, count := forwarding.last()
		if count != 1 || request.Action != sidecar.MailForwardActionSet || request.Address != "me@personal.example" || !slices.Equal(request.Sources, []string{"ann@net.example", "otter-4821"}) {
			t.Fatalf("%d were asked, the last %+v", count, request)
		}
		if snapshot = view.GetSnapshot(); snapshot.CodeTo != "me@personal.example" || !snapshot.CanConfirm || snapshot.StateId != SidecarMailForwardingOff ||
			snapshot.TaskKind != SidecarMailForwardingTaskSendCode || snapshot.OnCount != 2 {
			t.Fatalf("sent it is %+v", snapshot)
		}
		view.Confirm("12345")
		sidecarViewSettle()
		if snapshot = view.GetSnapshot(); snapshot.Task.ErrorId != SidecarMailErrorForwardCode || snapshot.TriesLeft != 5 {
			t.Fatalf("what is no code comes to %+v", snapshot)
		}
		view.Confirm("654321")
		sidecarViewSettle()
		if snapshot = view.GetSnapshot(); snapshot.Task.State != SidecarMailTaskRefused || snapshot.Task.ErrorId != SidecarMailErrorForwardCode || snapshot.TriesLeft != 4 {
			t.Fatalf("a wrong code comes to %+v", snapshot)
		}
		view.Confirm(" 123 456 ")
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		if snapshot.StateId != SidecarMailForwardingOn || snapshot.To != "me@personal.example" || snapshot.CodeTo != "" || !snapshot.Sources.Get(0).Forwards ||
			snapshot.Sources.Get(1).Forwards || !snapshot.Sources.Get(2).Forwards || !snapshot.CanTurnOff || snapshot.CanSave || snapshot.CanSendCode {
			t.Fatalf("confirmed it is %+v", snapshot)
		}
	})
}

// Another choice of sources is saved without a code, none of them can't be; a pause says why and takes a new code to the
// same address; and it is turned off.
func TestMailForwardingIsChangedPausedAndEnded(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		forwarding := newTestMailForwarding()
		forwarding.status.Address = "me@personal.example"
		forwarding.status.Sources[0].On = true
		view := openTestMailForwarding(ctx, forwarding)
		view.SetSource(SidecarMailForwardingAddress+":ann@net.example", false)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.OnCount != 0 || snapshot.CanSave {
			t.Fatalf("with no source it is %+v", snapshot)
		}
		view.SetSource(SidecarMailForwardingAddress+":bo@net.example", true)
		view.Save()
		sidecarViewSettle()
		request, count := forwarding.last()
		if count != 1 || request.Action != sidecar.MailForwardActionChange || request.Address != "" || !slices.Equal(request.Sources, []string{"bo@net.example"}) {
			t.Fatalf("%d were asked, the last %+v", count, request)
		}
		if snapshot := view.GetSnapshot(); snapshot.CanSave || !snapshot.Sources.Get(1).Forwards || snapshot.Task.State != SidecarMailTaskDone {
			t.Fatalf("saved it is %+v", snapshot)
		}
		forwarding.do(func() { forwarding.status.Pause = sidecar.MailForwardPausedStopped })
		view.Refresh()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.StateId != SidecarMailForwardingPaused || snapshot.PausedReasonId != SidecarMailForwardingStopped || !snapshot.CanSendCode || snapshot.CanSave {
			t.Fatalf("paused it is %+v", snapshot)
		}
		view.TurnOff()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.StateId != SidecarMailForwardingOff || snapshot.To != "" || snapshot.CanTurnOff {
			t.Fatalf("off it is %+v", snapshot)
		}
	})
}

// A code whose message waits for an approval says which, and is sent at the next press. With the receiver away nothing can
// be changed.
func TestMailForwardingWaitsForAnApproval(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		forwarding := newTestMailForwarding()
		view := openTestMailForwarding(ctx, forwarding)
		view.EditAddress("me@personal.example")
		approvalId := sidecar.NewId()
		forwarding.do(func() {
			forwarding.writeErr = sidecarMailRefusalOf(&sidecar.ApprovalPendingError{ApprovalId: approvalId})
		})
		view.SendCode()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Task.State != SidecarMailTaskWaiting || snapshot.Task.ApprovalId != approvalId.String() || !snapshot.CanSendCode ||
			snapshot.Address != "me@personal.example" {
			t.Fatalf("it waits as %+v", snapshot)
		}
		view.SendCode()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.CodeTo != "me@personal.example" {
			t.Fatalf("approved it is %+v", snapshot)
		}
		forwarding.do(func() { forwarding.readErr = sidecarMailReadErrorOf(sidecar.ErrEvsHolderOffline) })
		view.Refresh()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.CanConfirm || snapshot.CanSendCode || snapshot.StateId != SidecarMailForwardingOff {
			t.Fatalf("with the receiver away it is %+v", snapshot)
		}
	})
}
