//go:build !ios_extension && !js

package sdk

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
)

func testAnswerDevice(name string, admittedMillis int64) *SidecarDevice {
	return &SidecarDevice{SidecarId: NewId(), Name: name, CanApprove: true, State: SidecarDeviceLive, AdmittedMillis: admittedMillis}
}

// A request is answered on another device of the member, never by the one that asks. Each is named once, as it is safe to
// draw, the one added last first.
func TestSidecarAnswerDevicesOf(t *testing.T) {
	asks := testAnswerDevice("The one that asks", 90)
	here := testAnswerDevice("This one", 80)
	here.This = true
	page := testAnswerDevice("A page", 70)
	page.CanApprove, page.ReadOnly = false, true
	stale := testAnswerDevice("Out of its groups", 60)
	stale.State = SidecarDeviceStale
	devices := []*SidecarDevice{
		here, testAnswerDevice("Desk", 10), asks, page, nil, testAnswerDevice("Phone", 30), testAnswerDevice("Desk", 40), testAnswerDevice(" ", 50),
		testAnswerDevice("Tab\u202elet", 20), stale, testAnswerDevice("Of no known time", 0),
	}
	// more than three are two and others
	if shown := sidecarAnswerDevicesOf(devices, asks.SidecarId); !slices.Equal(shown.names, []string{"Desk", "Phone"}) || !shown.more {
		t.Errorf("they are %+v", shown)
	}
	devices = slices.DeleteFunc(devices, func(device *SidecarDevice) bool { return device != nil && device.Name == "Phone" })
	if shown := sidecarAnswerDevicesOf(devices, asks.SidecarId); !slices.Equal(shown.names, []string{"Desk", `Tab\u{202E}let`, "Of no known time"}) || shown.more {
		t.Errorf("three are %+v", shown)
	}
	if shown := sidecarAnswerDevicesOf([]*SidecarDevice{asks}, nil); !slices.Equal(shown.names, []string{"The one that asks"}) {
		t.Errorf("without one that asks they are %+v", shown)
	}
	if shown := sidecarAnswerDevicesOf(nil, nil); len(shown.names) != 0 || shown.more {
		t.Errorf("of none they are %+v", shown)
	}
}

// The agents' requests name them, and a change of them is a change of the card. A device's own approval names none.
func TestSidecarAgentApprovalsNameTheDevicesThatCanAnswer(t *testing.T) {
	request, admission := testApprovalRequest("Send it"), testApprovalRequest("")
	admission.Kind = SidecarApprovalKindAdmission
	source, backend := testApprovalsCoreSource(t, request, admission)
	desk, asks := testAnswerDevice("Desk", 5), testAnswerDevice("The one that asks", 9)
	asks.SidecarId = request.SidecarId
	backend.listed = []*SidecarDevice{asks, desk}
	cards, err := source.pending(context.Background())
	if err != nil || len(cards) != 2 {
		t.Fatalf("read %v, %v", cards, err)
	}
	if len(cards[1].answerDevices.names) != 0 {
		t.Errorf("a device's own approval names %+v", cards[1].answerDevices)
	}
	card := sidecarAgentApprovalCardOf(cards[0])
	if shown := (&sidecarAgentApprovalEntry{card: card}).shown(); shown.AnswerDevices.Len() != 1 || shown.AnswerDevices.Get(0) != "Desk" {
		t.Errorf("the request names %q", shown.AnswerDevices.getAll())
	}
	renamed := *cards[0]
	renamed.answerDevices = sidecarAnswerDevices{names: []string{"Desk at home"}}
	if card.same(sidecarAgentApprovalCardOf(&renamed)) {
		t.Error("another name is not a change")
	}
}

// A thread whose member's devices can be read.
type testThreadWithDevices struct {
	sidecarTestThreadSource
	names []string
	reads atomic.Int64
}

func (self *testThreadWithDevices) answerDevices(ctx context.Context) sidecarAnswerDevices {
	self.reads.Add(1)
	return sidecarAnswerDevices{names: self.names}
}

// A thread reads the devices once for each approval that comes to wait and that a device may answer, and names them on
// what waits alone.
func TestSidecarThreadNamesTheDevicesThatCanAnswer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.exchange(0, 1)
		source := &testThreadWithDevices{sidecarTestThreadSource: sidecarTestThreadSource{thread}, names: []string{"Desk", "Phone"}}
		app := newSidecarTestThreadAppOf(t, newSidecarSessionThreadViewController(ownerCtx, source, sidecarTestThreadAgentId, "",
			defaultSidecarThreadSettings(), defaultSidecarViewSettings(), defaultSidecarThreadListSettings(), nil))
		app.Start()
		sidecarViewSettle()
		if source.reads.Load() != 0 {
			t.Error("the devices are read while nothing waits")
		}
		thread.emit(`{"type":"approval_pending","approvalId":"p1","kind":"send","text":"send it","evidence":["presence"]}`)
		sidecarViewSettle()
		if waiting := app.GetSnapshot().Waiting; waiting.Len() != 1 || waiting.Get(0).Approval.AnswerDevices.Len() != 0 || source.reads.Load() != 0 {
			t.Error("a device is named for what no device may answer")
		}
		thread.emit(`{"type":"approval_pending","approvalId":"p2","kind":"send","text":"send it","evidence":["device","presence"]}`)
		sidecarViewSettle()
		waiting := app.GetSnapshot().Waiting
		if waiting.Len() != 2 || !slices.Equal(waiting.Get(1).Approval.AnswerDevices.getAll(), source.names) || waiting.Get(0).Approval.AnswerDevices.Len() != 0 {
			t.Fatalf("%d wait, the last names %q", waiting.Len(), waiting.Get(waiting.Len()-1).Approval.AnswerDevices.getAll())
		}
		thread.emit(`{"type":"tool_execution_start","toolCallId":"t1","toolName":"read","args":{}}`)
		sidecarViewSettle()
		if reads := source.reads.Load(); reads != 1 {
			t.Errorf("the devices were read %d times", reads)
		}
		app.Close()
	})
}
