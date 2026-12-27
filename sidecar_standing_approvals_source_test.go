//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// The approvals that last over ur daemon: each call as the daemon takes it, and its replies as the page has them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

func testStandingOverADaemon(t *testing.T, answer func(method string, confirmed bool, params *sidecar.DaemonStandingApprovalsParams) (any, *sidecar.DaemonRpcError)) *sidecarStandingApprovalsCoreSource {
	t.Helper()
	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	fake.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodApprovalsStanding, sidecar.DaemonMethodApprovalsTakeBack:
			params := &sidecar.DaemonStandingApprovalsParams{}
			if err := json.Unmarshal(request.Params, params); err != nil {
				t.Error(err)
			}
			reply, refused := answer(request.Method, request.UrConfirmed, params)
			return reply, refused, true
		}
		return nil, nil, false
	}
	fake.start()
	owner, _, _ := openTestRemoteSidecar(t, socketPath)
	source := newSidecarStandingApprovalsCoreSource(owner, defaultSidecarStandingSourceSettings())
	source.agentNames = func(ctx context.Context) map[string]string { return nil }
	return source
}

func TestSidecarStandingApprovalsOverTheDaemon(t *testing.T) {
	calls := []string{}
	reply := &sidecar.DaemonStandingApprovalsReply{}
	var refused *sidecar.DaemonRpcError
	source := testStandingOverADaemon(t, func(method string, confirmed bool, params *sidecar.DaemonStandingApprovalsParams) (any, *sidecar.DaemonRpcError) {
		calls = append(calls, fmt.Sprintf("%s %t %q", method, confirmed, params.Id))
		return reply, refused
	})
	laptopId, phoneId, agentId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	approval := &sidecar.StandingApproval{
		Id: "repository:git.example/a", Kind: sidecar.StandingApprovalRepository, Name: "git.example/a\u202e", SidecarId: laptopId, SidecarName: "Laptop",
		AgentId: &agentId, ApprovedOn: &phoneId, ApprovedOnName: "Phone", ApprovedMs: 7, Channel: "device", CloudComputers: true,
	}
	reply.Reading = &sidecar.StandingApprovalsReading{Approvals: []*sidecar.StandingApproval{approval}, CanTakeBack: true, Unread: []sidecar.StandingApprovalKind{sidecar.StandingApprovalListen}}
	read, err := source.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, read.unreadKindIds, []string{SidecarStandingKindListen})
	connect.AssertEqual(t, len(read.approvals), 1)
	connect.AssertEqual(t, *read.approvals[0], SidecarStandingApproval{
		Key: "repository:git.example/a", KindId: SidecarStandingKindRepository, GroupId: SidecarStandingGroupRepositories, Name: "git.example/a", CloudComputers: true,
		DeviceId: laptopId.String(), DeviceName: "Laptop", AgentId: agentId.String(), ApprovedOnDeviceId: phoneId.String(), ApprovedOnDeviceName: "Phone", ApprovedAtMillis: 7,
	})
	for _, check := range []struct {
		reply  *sidecar.DaemonStandingApprovalsReply
		wanted string
	}{
		{&sidecar.DaemonStandingApprovalsReply{TakenBack: &sidecar.StandingApprovalTakenBack{Approval: approval}}, SidecarStandingOutcomeDone},
		{&sidecar.DaemonStandingApprovalsReply{TakenBack: &sidecar.StandingApprovalTakenBack{Approval: approval, Untold: true}}, SidecarStandingOutcomeDoneUntold},
		{&sidecar.DaemonStandingApprovalsReply{TakenBack: &sidecar.StandingApprovalTakenBack{Approval: approval, AsksId: &phoneId}}, SidecarStandingOutcomeAsks},
		{&sidecar.DaemonStandingApprovalsReply{Refused: sidecar.StandingApprovalRefusedGone}, SidecarStandingOutcomeGone},
		{&sidecar.DaemonStandingApprovalsReply{Refused: sidecar.StandingApprovalRefusedElsewhere}, SidecarStandingOutcomeElsewhere},
		{&sidecar.DaemonStandingApprovalsReply{Refused: sidecar.StandingApprovalRefusedDevice}, SidecarStandingOutcomeDevice},
		{&sidecar.DaemonStandingApprovalsReply{Refused: sidecar.StandingApprovalRefusedUnread}, SidecarStandingOutcomeUnread},
		// nothing says that it ended
		{&sidecar.DaemonStandingApprovalsReply{}, ""},
	} {
		reply = check.reply
		if outcomeId, err := source.takeBack(t.Context(), approval.Id); outcomeId != check.wanted || (err != nil) != (check.wanted == "") {
			t.Errorf("%+v is %q, %v", check.reply, outcomeId, err)
		}
	}
	// the list is asked for without a yes, and an end is the person's own
	connect.AssertEqual(t, calls[0], `approvals.standing false ""`)
	connect.AssertEqual(t, calls[1], `approvals.take_back true "repository:git.example/a"`)
	refused = &sidecar.DaemonRpcError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
	var readError *sidecarReadError
	if _, err := source.read(t.Context()); !errors.As(err, &readError) || readError.state != SidecarReadUnavailable || readError.id != SidecarViewUpdateRequired {
		t.Errorf("an earlier daemon: %v", err)
	}
	unset := newSidecarStandingApprovalsCoreSource(&Sidecar{}, defaultSidecarStandingSourceSettings())
	if _, err := unset.read(t.Context()); !errors.Is(err, errSidecarViewUnavailable) {
		t.Errorf("no backend: %v", err)
	}
}

// Who ends a row: this device, another one, an admin, or nobody here.
func TestSidecarStandingReadingBlocks(t *testing.T) {
	deskId := sidecar.NewId()
	reading := &sidecar.StandingApprovalsReading{CanTakeBack: true, Approvals: []*sidecar.StandingApproval{
		nil, {Id: "listen:1", Kind: sidecar.StandingApprovalListen}, {Id: "listen:2", Kind: sidecar.StandingApprovalListen, EndsOn: &deskId, EndsOnName: "Desk"},
		{Id: "network_share:3", Kind: sidecar.StandingApprovalNetwork, AdminEnds: true},
		{Id: "template:4", Kind: sidecar.StandingApprovalTemplate, ApproverEnds: true},
	}}
	read := sidecarStandingReadingOf(reading, nil)
	blocked := []string{}
	for _, approval := range read.approvals {
		blocked = append(blocked, approval.BlockedId+approval.EndsOnDeviceName)
	}
	connect.AssertEqual(t, blocked, []string{"", SidecarStandingBlockedElsewhere + "Desk", SidecarStandingBlockedAdmin, SidecarStandingBlockedApprover})
	// one that can't be shown isn't left out unsaid
	connect.AssertEqual(t, read.isCut, true)
	reading.CanTakeBack = false
	for _, approval := range sidecarStandingReadingOf(reading, nil).approvals {
		connect.AssertEqual(t, approval.BlockedId, SidecarStandingBlockedDevice)
	}
}

// The page's names of the kinds are the core's.
func TestSidecarStandingKindsAreTheCores(t *testing.T) {
	for kindId, kind := range map[string]sidecar.StandingApprovalKind{
		SidecarStandingKindProgramShare: sidecar.StandingApprovalProgramShare, SidecarStandingKindProgramSchedule: sidecar.StandingApprovalProgramSchedule,
		SidecarStandingKindRepository: sidecar.StandingApprovalRepository, SidecarStandingKindAlwaysFinish: sidecar.StandingApprovalFinish,
		SidecarStandingKindTemplate: sidecar.StandingApprovalTemplate, SidecarStandingKindListen: sidecar.StandingApprovalListen,
		SidecarStandingKindPublish: sidecar.StandingApprovalPublish, SidecarStandingKindForward: sidecar.StandingApprovalForward,
		SidecarStandingKindRoute: sidecar.StandingApprovalRoute, SidecarStandingKindDevice: sidecar.StandingApprovalDevice,
		SidecarStandingKindNetwork: sidecar.StandingApprovalNetwork, SidecarStandingKindAccess: sidecar.StandingApprovalAccess,
		SidecarStandingKindExpose: sidecar.StandingApprovalExpose, SidecarStandingKindEgress: sidecar.StandingApprovalEgress,
		SidecarStandingKindGroupAddress: sidecar.StandingApprovalGroupAddress, SidecarStandingKindSpendingLimit: sidecar.StandingApprovalSpendingLimit,
		SidecarStandingKindMailServer: sidecar.StandingApprovalMailServer,
	} {
		connect.AssertEqual(t, kindId, string(kind))
	}
	connect.AssertEqual(t, []string{SidecarStandingPeriodDay, SidecarStandingPeriodMonth}, []string{sidecar.StandingApprovalPeriodDay, sidecar.StandingApprovalPeriodMonth})
	agentId := sidecar.NewId()
	limit := sidecarStandingRowOf(&sidecar.StandingApproval{Kind: sidecar.StandingApprovalSpendingLimit, Name: "$10.00", Period: sidecar.StandingApprovalPeriodDay, ForAgentId: &agentId},
		map[string]string{agentId.String(): "Tidy"})
	connect.AssertEqual(t, []string{limit.Name, limit.PeriodId, limit.ForAgentId, limit.ForAgentName, limit.AgentId}, []string{"$10.00", SidecarStandingPeriodDay, agentId.String(), "Tidy", ""})
}

// The page hears of what can change the list, until it stops.
func TestSidecarStandingFollowsTheEvents(t *testing.T) {
	heard := 0
	hears := sidecarStandingHears(func() { heard += 1 })
	for _, event := range []*SidecarEvent{nil, {Kind: "state"}, {Kind: "git_hosts"}, {Kind: "approval_pending"}, {Kind: "mail_send"}} {
		hears.SidecarEventReceived(event)
	}
	connect.AssertEqual(t, heard, 3)
}
